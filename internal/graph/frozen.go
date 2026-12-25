package graph

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unsafe"
)

// A frozen linker keeps its string table, per-id tables and indices in a file it maps read-only
// (the "frozen base"), and in the heap only what changed since, as differences ([idIndex],
// [dense]) or later ids ([strtab]); its facts are in a second file ([blobGen]). [Linker.Freeze]
// writes the two files from the linker and makes it use them; [ThawLinker] maps them in another
// linker, in this process or a later one. jk's Java tree, frozen: about 120 MB in the files and
// a few MB of heap, against ~100 MB of heap thawed into a fresh linker the slow way.
//
// The file: a header (magic, a section count), a section table (offset and length of each,
// 8-byte aligned), then the sections: the string offsets and bytes and a hash table of ids; the
// five per-id tables; three arrays (keys, ids, counts) per index, sorted by key and id; the rest
// of the linker's state (units, files, lists, ...) encoded. Strings hash with FNV-1a (fixed:
// the file outlives the process).

// frozenMagic is the first 12 bytes; the next 4 are frozenOrder in the host's byte order (the
// tables are read in place, so a file of another byte order is refused).
const (
	frozenMagic = "jkdlinkfz1\x00\x00"
	frozenOrder = 0x01020304
)

// frozenStrs is a frozen string table: ids [0, n).
type frozenStrs struct {
	file  *frozenFile // keeps the mapping
	offs  []uint32    // n+1
	bytes []byte
	slots []uint32 // id+1 by fnv(string), 0 empty; a power of two
}

func (f *frozenStrs) n() uint32 { return uint32(len(f.offs) - 1) }

func (f *frozenStrs) str(i uint32) string {
	o, e := f.offs[i], f.offs[i+1]
	if o == e {
		return ""
	}
	return unsafe.String(&f.bytes[o], int(e-o))
}

func (f *frozenStrs) find(s string) (uint32, bool) {
	mask := uint64(len(f.slots) - 1)
	for i := fnv(s) & mask; ; i = (i + 1) & mask {
		v := f.slots[i]
		if v == 0 {
			return 0, false
		}
		if f.str(v-1) == s {
			return v - 1, true
		}
	}
}

func fnv(s string) uint64 {
	h := uint64(14695981039346656037)
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 1099511628211
	}
	return h
}

// frozenIndex is an index's members as three arrays sorted by key, then id.
type frozenIndex struct {
	keys []uint64
	ids  []uint32
	ns   []int32
}

func (f *frozenIndex) empty() bool { return len(f.keys) == 0 }

// span is the entries of k.
func (f *frozenIndex) span(k uint64) (int, int) {
	if len(f.keys) == 0 {
		return 0, 0
	}
	lo, _ := slices.BinarySearch(f.keys, k)
	hi := lo
	for hi < len(f.keys) && f.keys[hi] == k {
		hi++
	}
	return lo, hi
}

func (f *frozenIndex) count(k uint64, id uint32) int32 {
	if len(f.keys) == 0 {
		return 0
	}
	lo, hi := f.span(k)
	if i, ok := slices.BinarySearch(f.ids[lo:hi], id); ok {
		return f.ns[lo+i]
	}
	return 0
}

// frozenFile is a mapped frozen file; release unmaps it once nothing refers to it.
type frozenFile struct {
	data []byte
}

// The sections, in order.
const (
	secStrOffs = iota
	secStrBytes
	secStrSlots
	secDeclCount
	secDeclKind
	secDeclFirst
	secToRefs
	secAnchorCount
	secIndex // 6 indices × (keys, ids, ns)
	secMeta  = secIndex + 6*3
	secCount = secMeta + 1
)

func (l *Linker) indices() []*idIndex {
	return []*idIndex{&l.byName, &l.byQual, &l.children, &l.supers, &l.byKind, &l.dependents}
}

// Freeze writes the linker's tables and indices to dir/<name>.frozen and its facts to
// dir/<name>.facts, and makes the linker read them from there (mapped): its heap then holds
// only what changes after. Files changed since its base are frozen as they are now: a linker
// thawed from the files is given the graph of all its fragments ([Linker.AssumeBase], a base
// with the delta of those files over it). A failed freeze leaves the linker as it was.
func (l *Linker) Freeze(dir, name string) error {
	l.resolve()
	l.WaitCompaction()
	l.adoptCompaction()
	if l.base == nil {
		return errors.New("graph linker: freeze with no base graph")
	}
	if err := l.Err(); err != nil {
		return err
	}
	factsPath := filepath.Join(dir, name+".facts")
	frozenPath := filepath.Join(dir, name+".frozen")
	g, err := newNamedFileGen(factsPath, l.tune.blobChunk)
	if err != nil {
		return err
	}
	var buf []byte
	moved := make(map[uint32]*fileState, len(l.files))
	for p, fs := range l.files {
		nfs := *fs
		for _, r := range []*blobRef{&nfs.facts, &nfs.types, &nfs.members} {
			b, err := r.get(&buf)
			if err != nil {
				g.discard()
				return err
			}
			*r = g.put(b)
		}
		moved[p] = &nfs
	}
	if err := g.sync(); err != nil {
		g.discard()
		return err
	}
	if err := l.writeFrozen(frozenPath, moved); err != nil {
		g.discard()
		return err
	}
	// Writing read the old frozen tables whole: let their pages go before the new ones serve.
	l.DropResident()
	fz, err := mapFrozen(frozenPath)
	if err != nil {
		g.discard()
		os.Remove(frozenPath)
		return err
	}
	if fz.file != nil {
		dropResident(fz.file.data) // read whole by the load's checks
	}
	g.readOnly = true
	l.files = moved
	if l.blobs.spilled() {
		next, err := newFileGen(l.blobs.dir, l.tune.blobChunk)
		if err != nil {
			next = newHeapGen(l.tune.blobChunk)
		}
		l.blobs = next
	} else {
		l.blobs = newHeapGen(l.tune.blobChunk)
	}
	l.rd.forget()
	l.adopt(fz)
	l.since = 0
	return nil
}

// Frozen reports whether the linker reads its tables from a frozen file, and how many files it
// linked again since it was frozen (or since it was made, when it never was).
func (l *Linker) Frozen() (bool, int) { return l.frozen != nil, l.since }

// Files is how many files the linker holds facts of.
func (l *Linker) Files() int { return len(l.files) }

// adopt makes the frozen tables the linker's base and drops what the heap held of them.
func (l *Linker) adopt(fz *frozenBase) {
	l.strs = &strtab{fz: fz.strs, base: fz.strs.n(), strs: []string{}, slots: make([]uint32, 1024)}
	l.declCount = dense[int32]{fz: fz.declCount}
	l.declKind = dense[uint32]{fz: fz.declKind}
	l.declFirst = dense[uint32]{fz: fz.declFirst}
	l.toRefs = dense[int32]{fz: fz.toRefs}
	l.anchorCount = dense[int32]{fz: fz.anchorCount}
	for i, x := range l.indices() {
		*x = newIDIndex()
		x.fz = fz.index[i]
	}
	l.frozen = fz
}

// frozenBase is a mapped frozen file's tables.
type frozenBase struct {
	file  *frozenFile
	strs  *frozenStrs
	index [6]frozenIndex

	declCount, toRefs, anchorCount []int32
	declKind, declFirst            []uint32
	meta                           []byte
}

// writeFrozen writes the frozen file section by section through a buffer (the header, with
// every section's place, last), so a freeze holds little beyond the linker: the string offsets
// and hash table, and one index's sorted entries at a time.
func (l *Linker) writeFrozen(path string, files map[uint32]*fileState) error {
	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	w := &secWriter{f: f, buf: make([]byte, 16+16*secCount, 1<<20), off: 16 + 16*secCount} // the header's place
	n := l.strs.len()
	// Strings: offsets, bytes, hash table.
	offs := make([]uint32, n+1)
	var size uint64
	for i := 0; i < n; i++ {
		size += uint64(len(l.strs.str(uint32(i))))
		if size > 1<<32-1 {
			f.Close()
			os.Remove(tmp)
			return errors.New("graph linker: strings too large to freeze")
		}
		offs[i+1] = uint32(size)
	}
	w.section(secStrOffs, u32s(offs))
	offs = nil
	w.begin(secStrBytes)
	for i := 0; i < n; i++ {
		w.writeString(l.strs.str(uint32(i)))
	}
	w.end()
	slotN := 1024
	for slotN*3 < n*4 {
		slotN *= 2
	}
	slots := make([]uint32, slotN)
	mask := uint64(slotN - 1)
	for i := 1; i < n; i++ {
		j := fnv(l.strs.str(uint32(i))) & mask
		for slots[j] != 0 {
			j = (j + 1) & mask
		}
		slots[j] = uint32(i + 1)
	}
	w.section(secStrSlots, u32s(slots))
	slots = nil
	// Per-id tables.
	writeDense(w, secDeclCount, &l.declCount, n)
	writeDense(w, secDeclKind, &l.declKind, n)
	writeDense(w, secDeclFirst, &l.declFirst, n)
	writeDense(w, secToRefs, &l.toRefs, n)
	writeDense(w, secAnchorCount, &l.anchorCount, n)
	// Indices, sorted by key and id.
	type ent struct {
		k  uint64
		id uint32
		n  int32
	}
	for i, x := range l.indices() {
		var es []ent
		x.entries(func(k uint64, id uint32, n int32) { es = append(es, ent{k, id, n}) })
		slices.SortFunc(es, func(a, b ent) int { return cmp.Or(cmp.Compare(a.k, b.k), cmp.Compare(a.id, b.id)) })
		var b [8]byte
		w.begin(secIndex + 3*i)
		for _, e := range es {
			binary.NativeEndian.PutUint64(b[:], e.k)
			w.write(b[:8])
		}
		w.end()
		w.begin(secIndex + 3*i + 1)
		for _, e := range es {
			binary.NativeEndian.PutUint32(b[:], e.id)
			w.write(b[:4])
		}
		w.end()
		w.begin(secIndex + 3*i + 2)
		for _, e := range es {
			binary.NativeEndian.PutUint32(b[:], uint32(e.n))
			w.write(b[:4])
		}
		w.end()
	}
	w.section(secMeta, l.encodeMeta(files))
	w.flush()
	err = w.err
	if err == nil {
		head := make([]byte, 0, 16+16*secCount)
		head = append(head, frozenMagic...)
		head = binary.NativeEndian.AppendUint32(head, frozenOrder)
		for _, sec := range w.secs {
			head = binary.LittleEndian.AppendUint64(head, sec[0])
			head = binary.LittleEndian.AppendUint64(head, sec[1])
		}
		_, err = f.WriteAt(head, 0)
	}
	if err == nil {
		err = syncFile(f)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// secWriter writes sections 8-byte aligned and records where each is.
type secWriter struct {
	f     *os.File
	buf   []byte
	off   uint64 // where the next byte goes
	start uint64
	cur   int
	secs  [secCount][2]uint64
	err   error
}

func (w *secWriter) write(b []byte) {
	if len(w.buf)+len(b) > cap(w.buf) {
		w.flush()
	}
	w.buf = append(w.buf, b...)
	w.off += uint64(len(b))
}

func (w *secWriter) writeString(s string) {
	if len(w.buf)+len(s) > cap(w.buf) {
		w.flush()
	}
	w.buf = append(w.buf, s...)
	w.off += uint64(len(s))
}

func (w *secWriter) flush() {
	if w.err == nil && len(w.buf) > 0 {
		_, w.err = w.f.Write(w.buf)
	}
	w.buf = w.buf[:0]
}

func (w *secWriter) begin(i int) { w.cur, w.start = i, w.off }

func (w *secWriter) end() {
	w.secs[w.cur] = [2]uint64{w.start, w.off - w.start}
	if r := w.off % 8; r != 0 {
		w.write(make([]byte, 8-r))
	}
}

func (w *secWriter) section(i int, b []byte) {
	w.begin(i)
	w.write(b)
	w.end()
}

func writeDense[T int32 | uint32](w *secWriter, sec int, d *dense[T], n int) {
	w.begin(sec)
	var b [4]byte
	for i := 0; i < n; i++ {
		binary.NativeEndian.PutUint32(b[:], uint32(d.at(uint32(i))))
		w.write(b[:])
	}
	w.end()
}

func u32s(v []uint32) []byte {
	if len(v) == 0 {
		return nil
	}
	return unsafe.Slice((*byte)(unsafe.Pointer(&v[0])), len(v)*4)
}

// asU32 and friends view a section as integers (sections are 8-byte aligned in a mapping or
// in a read buffer, which Go allocates aligned; in the host's byte order, see frozenOrder).
func asU32(b []byte) []uint32 {
	if len(b) == 0 {
		return nil
	}
	return unsafe.Slice((*uint32)(unsafe.Pointer(&b[0])), len(b)/4)
}

func asI32(b []byte) []int32 {
	if len(b) == 0 {
		return nil
	}
	return unsafe.Slice((*int32)(unsafe.Pointer(&b[0])), len(b)/4)
}

func asU64(b []byte) []uint64 {
	if len(b) == 0 {
		return nil
	}
	return unsafe.Slice((*uint64)(unsafe.Pointer(&b[0])), len(b)/8)
}

// mapFrozen maps a frozen file (reads it where files are not mapped: see mapFile).
func mapFrozen(path string) (*frozenBase, error) {
	data, release, err := mapFile(path)
	if err != nil {
		return nil, err
	}
	bad := func(why string) (*frozenBase, error) {
		if release != nil {
			release()
		}
		return nil, fmt.Errorf("graph linker: %s is not a frozen linker: %s", path, why)
	}
	if len(data) < 16+16*secCount || string(data[:12]) != frozenMagic || binary.NativeEndian.Uint32(data[12:]) != frozenOrder {
		return bad("no header, or another byte order")
	}
	var secs [secCount][]byte
	for i := range secs {
		off := binary.LittleEndian.Uint64(data[16+16*i:])
		n := binary.LittleEndian.Uint64(data[24+16*i:])
		if off%8 != 0 || off > uint64(len(data)) || n > uint64(len(data))-off {
			return bad("a section is out of the file")
		}
		secs[i] = data[off : off+n : off+n]
	}
	ff := &frozenFile{data: data}
	fz := &frozenBase{file: ff, meta: secs[secMeta]}
	fz.strs = &frozenStrs{file: ff, offs: asU32(secs[secStrOffs]), bytes: secs[secStrBytes], slots: asU32(secs[secStrSlots])}
	n := len(fz.strs.offs) - 1
	if n < 1 || len(fz.strs.slots) == 0 || len(fz.strs.slots)&(len(fz.strs.slots)-1) != 0 ||
		uint64(fz.strs.offs[n]) != uint64(len(fz.strs.bytes)) {
		return bad("a broken string table")
	}
	fz.declCount, fz.declKind, fz.declFirst = asI32(secs[secDeclCount]), asU32(secs[secDeclKind]), asU32(secs[secDeclFirst])
	fz.toRefs, fz.anchorCount = asI32(secs[secToRefs]), asI32(secs[secAnchorCount])
	for i := range fz.index {
		x := frozenIndex{keys: asU64(secs[secIndex+3*i]), ids: asU32(secs[secIndex+3*i+1]), ns: asI32(secs[secIndex+3*i+2])}
		if len(x.ids) != len(x.keys) || len(x.ns) != len(x.keys) {
			return bad("a broken index")
		}
		fz.index[i] = x
	}
	if release != nil {
		// Only now: a file refused above was released there, and a second release would take
		// whatever has been mapped at its address since.
		runtime.AddCleanup(ff, func(r func()) { r() }, release)
	}
	return fz, nil
}

// ThawLinker is the linker frozen in dir/<name>.frozen and dir/<name>.facts, with load as its
// loader. Give it its base graph with [Linker.AssumeBase].
func ThawLinker(dir, name string, load Loader) (*Linker, error) {
	fz, err := mapFrozen(filepath.Join(dir, name+".frozen"))
	if err != nil {
		return nil, err
	}
	g, err := openNamedFileGen(filepath.Join(dir, name+".facts"), defaultTuning.blobChunk)
	if err != nil {
		return nil, err
	}
	l := NewLinker("")
	l.adopt(fz)
	l.relInherits, l.relImplements = l.strs.id(RelInherits), l.strs.id(RelImplements)
	if err := l.decodeMeta(fz.meta, g); err != nil {
		return nil, fmt.Errorf("graph linker: thawing %s: %w", name, err)
	}
	l.since = 0
	l.SetLoader(load)
	return l, nil
}

// encodeMeta is the linker's state other than its tables: key, units, file entries and states,
// declarations in several files, anchor labels, lists, the epoch.
func (l *Linker) encodeMeta(files map[uint32]*fileState) []byte {
	e := enc{}
	str := func(s string) {
		e.u(uint64(len(s)))
		e.b = append(e.b, s...)
	}
	str(l.key)
	e.u(l.epoch)
	unitKeys := make([]unitKey, 0, len(l.units))
	for k := range l.units {
		unitKeys = append(unitKeys, k)
	}
	slices.SortFunc(unitKeys, func(a, b unitKey) int { return cmp.Or(strings.Compare(a.unit, b.unit), cmp.Compare(a.tier, b.tier)) })
	e.u(uint64(len(unitKeys)))
	for _, k := range unitKeys {
		str(k.unit)
		e.byte1(byte(k.tier))
		u := l.units[k]
		e.u(uint64(len(u.files)))
		for _, p := range u.files {
			e.id(p)
		}
	}
	paths := sortedIDs(l.byFile)
	e.u(uint64(len(paths)))
	for _, p := range paths {
		e.id(p)
		es := l.byFile[p]
		e.u(uint64(len(es)))
		for _, x := range es {
			str(x.key.unit)
			e.byte1(byte(x.key.tier))
			str(x.digest)
			str(x.kind)
			e.byte1(b2u(x.partial))
			str(x.order)
			str(x.gaps)
		}
	}
	paths = sortedIDs(files)
	e.u(uint64(len(paths)))
	for _, p := range paths {
		fs := files[p]
		e.id(fs.path)
		e.id(fs.kind)
		e.id(fs.order)
		e.id(fs.gaps)
		e.byte1(b2u(fs.exact) | b2u(fs.partial)<<1 | b2u(fs.outline)<<2)
		str(fs.single.unit)
		e.byte1(byte(fs.single.tier))
		e.u(uint64(len(fs.stale)))
		for _, s := range fs.stale {
			str(s)
		}
		e.u(uint64(fs.nFacts))
		e.u(uint64(fs.nTypes))
		e.u(uint64(fs.nMembers))
		for _, r := range []blobRef{fs.facts, fs.types, fs.members} {
			e.u(r.off)
			e.u(uint64(r.n))
		}
	}
	syms := sortedIDs(l.declMore)
	e.u(uint64(len(syms)))
	for _, s := range syms {
		e.id(s)
		e.u(uint64(len(l.declMore[s])))
		for _, p := range l.declMore[s] {
			e.id(p)
		}
	}
	ids := sortedIDs(l.anchorLabels)
	e.u(uint64(len(ids)))
	for _, a := range ids {
		e.id(a)
		set := l.anchorLabels[a]
		labels := sortedIDs(set)
		e.u(uint64(len(labels)))
		for _, lb := range labels {
			e.id(lb)
			e.u(uint64(set[lb]))
		}
	}
	lists := sortedIDs(l.lists)
	e.u(uint64(len(lists)))
	for _, id := range lists {
		e.id(id)
		e.u(uint64(len(l.lists[id])))
		for _, w := range l.lists[id] {
			str(w)
		}
	}
	return e.b
}

func (l *Linker) decodeMeta(b []byte, g *blobGen) error {
	d := dec{b: b}
	str := func() string {
		n := d.count()
		s := string(d.b[:n])
		d.b = d.b[n:]
		return s
	}
	l.key = str()
	l.epoch = d.u()
	for n := d.count(); n > 0 && !d.err; n-- {
		k := unitKey{unit: str(), tier: Tier(d.byte1())}
		u := &unitInfo{files: make([]uint32, d.count())}
		for i := range u.files {
			u.files[i] = d.id()
		}
		l.units[k] = u
	}
	for n := d.count(); n > 0 && !d.err; n-- {
		p := d.id()
		es := make([]unitEntry, d.count())
		for i := range es {
			es[i].key = unitKey{unit: str(), tier: Tier(d.byte1())}
			es[i].digest, es[i].kind = str(), str()
			es[i].partial = d.byte1() != 0
			es[i].order, es[i].gaps = str(), str()
		}
		l.byFile[p] = es
	}
	for n := d.count(); n > 0 && !d.err; n-- {
		fs := &fileState{path: d.id(), kind: d.id(), order: d.id(), gaps: d.id()}
		flags := d.byte1()
		fs.exact, fs.partial, fs.outline = flags&1 != 0, flags&2 != 0, flags&4 != 0
		fs.single = unitKey{unit: str(), tier: Tier(d.byte1())}
		if k := d.count(); k > 0 {
			fs.stale = make([]string, k)
			for i := range fs.stale {
				fs.stale[i] = str()
			}
		}
		fs.nFacts, fs.nTypes, fs.nMembers = int32(d.u()), int32(d.u()), int32(d.u())
		for _, r := range []*blobRef{&fs.facts, &fs.types, &fs.members} {
			r.off, r.n = d.u(), uint32(d.u())
			if r.n > 0 {
				r.g = g
			}
		}
		l.files[fs.path] = fs
	}
	for n := d.count(); n > 0 && !d.err; n-- {
		s := d.id()
		ps := make([]uint32, d.count())
		for i := range ps {
			ps[i] = d.id()
		}
		l.declMore[s] = ps
	}
	for n := d.count(); n > 0 && !d.err; n-- {
		a := d.id()
		set := memberSet{}
		for k := d.count(); k > 0 && !d.err; k-- {
			lb := d.id()
			set[lb] = int32(d.u())
		}
		l.anchorLabels[a] = set
	}
	for n := d.count(); n > 0 && !d.err; n-- {
		id := d.id()
		ws := make([]string, d.count())
		for i := range ws {
			ws[i] = str()
		}
		l.lists[id] = ws
	}
	if d.err || len(d.b) != 0 {
		return errors.New("broken state")
	}
	return nil
}

func b2u(b bool) byte {
	if b {
		return 1
	}
	return 0
}

func sortedIDs[V any](m map[uint32]V) []uint32 {
	out := make([]uint32, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// DropResident lets the pages of the linker's frozen tables leave the process's resident set
// until it reads them again (they stay in the page cache); otherwise nothing.
func (l *Linker) DropResident() {
	if l.frozen != nil && l.frozen.file != nil {
		dropResident(l.frozen.file.data)
	}
}
