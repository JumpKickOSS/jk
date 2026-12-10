package graph

import (
	"hash/maphash"
	"slices"
	"strings"
	"unsafe"
)

// strtab interns every string the linker holds (symbol ids, names, relations,
// contexts, paths) as a uint32, so the linker's facts and indices are flat
// records of integers. It only grows: an id, once given, names its string for
// the linker's life, which is what lets a background compaction read a
// snapshot of the table (a [strView]) while the linker appends to it.
//
// The strings' bytes live in large chunks and the index is an open-addressing
// table of ids, so a table of a million strings is a few large allocations
// (about 50 MB for jk's Java tree, against 87 MB as a map of separately
// allocated strings) and leaves no small objects behind when it is dropped.
//
// A frozen linker's table (see frozen.go) has a base: ids below base are the
// frozen file's, read from it (mapped), and only later ones are in the heap.
//
// Id 0 is "".
type strtab struct {
	fz    *frozenStrs // ids below base; nil: none
	base  uint32
	strs  []string // ids base+i, views into chunks (strs[0] is "" without a base)
	slots []uint32 // heap index+1 by hash, 0 empty; a power of two, at most 3/4 full
	chunk []byte   // where the next strings are copied
	held  int64    // the bytes of every chunk and long string copied (Footprint)
}

// strChunk is the size of one chunk of string bytes; a longer string gets its own.
const strChunk = 1 << 20

var strSeed = maphash.MakeSeed()

func newStrtab() *strtab {
	return &strtab{strs: []string{""}, slots: make([]uint32, 1024)}
}

// id interns s. The table keeps its own copy, so a string sliced out of a
// large buffer (a decoded fragment) does not pin the buffer.
func (t *strtab) id(s string) uint32 {
	if s == "" {
		return 0
	}
	if t.fz != nil {
		if id, ok := t.fz.find(s); ok {
			return id
		}
	}
	i, found := t.find(s)
	if found {
		return t.base + t.slots[i] - 1
	}
	idx := uint32(len(t.strs))
	t.strs = append(t.strs, t.copy(s))
	t.slots[i] = idx + 1
	if len(t.strs)*4 > len(t.slots)*3 {
		t.grow()
	}
	return t.base + idx
}

// find is the heap slot holding s, or the empty slot where it would go.
func (t *strtab) find(s string) (int, bool) {
	mask := len(t.slots) - 1
	for i := int(maphash.String(strSeed, s)) & mask; ; i = (i + 1) & mask {
		v := t.slots[i]
		if v == 0 {
			return i, false
		}
		if t.strs[v-1] == s {
			return i, true
		}
	}
}

func (t *strtab) grow() {
	slots := make([]uint32, 2*len(t.slots))
	mask := len(slots) - 1
	for idx := range t.strs {
		if idx == 0 && t.base == 0 {
			continue // ""
		}
		i := int(maphash.String(strSeed, t.strs[idx])) & mask
		for slots[i] != 0 {
			i = (i + 1) & mask
		}
		slots[i] = uint32(idx + 1)
	}
	t.slots = slots
}

func (t *strtab) copy(s string) string {
	if len(s) > strChunk/8 {
		t.held += int64(len(s))
		return strings.Clone(s)
	}
	if cap(t.chunk)-len(t.chunk) < len(s) {
		t.chunk = make([]byte, 0, strChunk)
		t.held += strChunk
	}
	n := len(t.chunk)
	t.chunk = append(t.chunk, s...)
	return unsafe.String(&t.chunk[n], len(s))
}

// lookup is s's id, and false when s was never interned.
func (t *strtab) lookup(s string) (uint32, bool) {
	if s == "" {
		return 0, true
	}
	if t.fz != nil {
		if id, ok := t.fz.find(s); ok {
			return id, true
		}
	}
	i, ok := t.find(s)
	if !ok {
		return 0, false
	}
	return t.base + t.slots[i] - 1, true
}

func (t *strtab) str(i uint32) string {
	if i < t.base {
		return t.fz.str(i)
	}
	return t.strs[i-t.base]
}

// len is how many ids there are.
func (t *strtab) len() int { return int(t.base) + len(t.strs) }

// view is the strings interned so far; valid for ever (see strtab).
func (t *strtab) view() strView {
	return strView{fz: t.fz, base: t.base, heap: t.strs[:len(t.strs):len(t.strs)]}
}

// strView is the strings of a strtab at one point, by id: a frozen base and the heap ids after.
// A string of a frozen base is a view of its file's mapping; one that leaves the linker in a
// graph is copied ([strView.keep]).
type strView struct {
	fz   *frozenStrs
	base uint32
	heap []string
}

func (v strView) at(i uint32) string {
	if i < v.base {
		return v.fz.str(i)
	}
	return v.heap[i-v.base]
}

// keep is string i, copied when it is a frozen file's (a graph may outlive the mapping).
func (v strView) keep(i uint32) string {
	if i < v.base {
		return strings.Clone(v.fz.str(i))
	}
	return v.heap[i-v.base]
}

func (v strView) len() int { return int(v.base) + len(v.heap) }

// listID interns a list of words as one string.
func (t *strtab) listID(words []string) uint32 {
	if len(words) == 0 {
		return 0
	}
	return t.id(strings.Join(words, "\x00"))
}

func splitList(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, "\x00")
}

// A memberSet is the members of one index key with how many facts put each
// there. Almost every key of the linker's indices has one member, so the set
// is a value in idIndex.one until a second member arrives.
type memberSet map[uint32]int32

// idIndex maps a key to a multiset of ids, storing a key with one distinct
// member in a flat map (16 bytes a key) and the rest as a memberSet. Over a
// frozen base (fz) the maps hold the differences from it: a member is under a
// key when its base count and its difference add up to more than 0.
type idIndex struct {
	fz   frozenIndex
	one  map[uint64]member
	many map[uint64]memberSet
}

type member struct {
	id uint32
	n  int32
}

func newIDIndex() idIndex {
	return idIndex{one: map[uint64]member{}, many: map[uint64]memberSet{}}
}

// diff is the difference the maps hold for id under k.
func (x *idIndex) diff(k uint64, id uint32) int32 {
	if m, ok := x.one[k]; ok {
		if m.id == id {
			return m.n
		}
		return 0
	}
	return x.many[k][id]
}

// addDiff adds d to the difference for id under k, dropping a difference of 0.
func (x *idIndex) addDiff(k uint64, id uint32, d int32) {
	if set, ok := x.many[k]; ok {
		if n := set[id] + d; n == 0 {
			delete(set, id)
		} else {
			set[id] = n
		}
		switch len(set) {
		case 0:
			delete(x.many, k)
		case 1:
			for only, n := range set {
				x.one[k] = member{only, n}
			}
			delete(x.many, k)
		}
		return
	}
	m, ok := x.one[k]
	switch {
	case !ok:
		x.one[k] = member{id, d}
	case m.id == id:
		if m.n += d; m.n == 0 {
			delete(x.one, k)
		} else {
			x.one[k] = m
		}
	default:
		delete(x.one, k)
		x.many[k] = memberSet{m.id: m.n, id: d}
	}
}

// bump adds d (±1) to id's count under k and reports whether id appeared or
// disappeared under k.
func (x *idIndex) bump(k uint64, id uint32, d int32) bool {
	before := x.fz.count(k, id) + x.diff(k, id)
	if before <= 0 && d <= 0 {
		return false // as without a base: a count never goes below 0
	}
	x.addDiff(k, id, d)
	after := before + d
	return (before > 0) != (after > 0)
}

// has reports whether id is under k.
func (x *idIndex) has(k uint64, id uint32) bool {
	return x.fz.count(k, id)+x.diff(k, id) > 0
}

// len is how many distinct ids are under k.
func (x *idIndex) len(k uint64) int {
	n := 0
	x.each(k, func(uint32) { n++ })
	return n
}

// each calls f for every id under k, in no order.
func (x *idIndex) each(k uint64, f func(id uint32)) {
	if x.fz.empty() {
		if m, ok := x.one[k]; ok {
			if m.n > 0 {
				f(m.id)
			}
			return
		}
		for id, n := range x.many[k] {
			if n > 0 {
				f(id)
			}
		}
		return
	}
	lo, hi := x.fz.span(k)
	for i := lo; i < hi; i++ {
		id := x.fz.ids[i]
		if x.fz.ns[i]+x.diff(k, id) > 0 {
			f(id)
		}
	}
	more := func(id uint32, n int32) {
		if n > 0 && x.fz.count(k, id) == 0 {
			f(id)
		}
	}
	if m, ok := x.one[k]; ok {
		more(m.id, m.n)
		return
	}
	for id, n := range x.many[k] {
		more(id, n)
	}
}

// ids is every id under k, appended to buf.
func (x *idIndex) ids(k uint64, buf []uint32) []uint32 {
	x.each(k, func(id uint32) { buf = append(buf, id) })
	return buf
}

// entries calls f for every key, id and count, keys in no order (a frozen base's first).
func (x *idIndex) entries(f func(k uint64, id uint32, n int32)) {
	for i, k := range x.fz.keys {
		id := x.fz.ids[i]
		if n := x.fz.ns[i] + x.diff(k, id); n > 0 {
			f(k, id, n)
		}
	}
	for k, m := range x.one {
		if m.n > 0 && x.fz.count(k, m.id) == 0 {
			f(k, m.id, m.n)
		}
	}
	for k, set := range x.many {
		for id, n := range set {
			if n > 0 && x.fz.count(k, id) == 0 {
				f(k, id, n)
			}
		}
	}
}

// sortByString orders ids by the strings they name.
func sortByString(ids []uint32, t *strtab) {
	slices.SortFunc(ids, func(a, b uint32) int { return strings.Compare(t.str(a), t.str(b)) })
}

// dense is a table indexed by string id that reads 0 past its end: pages of
// the heap, over a frozen base's array (fz) where a page was never written.
type dense[T int32 | uint32] struct {
	fz    []T
	pages [][]T
}

const densePage = 1 << 10 // 4 KB of int32: an edit over a frozen base copies few

func (d *dense[T]) at(i uint32) T {
	if p := int(i / densePage); p < len(d.pages) && d.pages[p] != nil {
		return d.pages[p][i%densePage]
	}
	if int(i) < len(d.fz) {
		return d.fz[i]
	}
	return 0
}

func (d *dense[T]) set(i uint32, v T) {
	p := int(i / densePage)
	if p >= len(d.pages) || d.pages[p] == nil {
		if d.at(i) == v {
			return
		}
		for p >= len(d.pages) {
			d.pages = append(d.pages, nil)
		}
		page := make([]T, densePage)
		if lo := p * densePage; lo < len(d.fz) {
			copy(page, d.fz[lo:min(lo+densePage, len(d.fz))])
		}
		d.pages[p] = page
	}
	d.pages[p][i%densePage] = v
}

func (d *dense[T]) add(i uint32, v T) T {
	n := d.at(i) + v
	d.set(i, n)
	return n
}

// len is one past the last id that may be non-zero.
func (d *dense[T]) len() int { return max(len(d.fz), len(d.pages)*densePage) }
