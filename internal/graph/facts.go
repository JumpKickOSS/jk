package graph

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"

	"jumpkick.build/jk/internal/osfile"
)

// A file's facts are not kept as records in the heap: the linker encodes them (string ids and
// spans as varints, spans relative to the fact before) into a blob of a blobGen, and the file's
// state holds only where the blob is. A blob is read and decoded when the file's facts are
// needed: when the file changes (its old facts leave the indices), when its mentions resolve
// again, and when a graph is built from it. There are three blobs per file, since they change
// at different times: the facts the fragments gave (fileFacts), the type-level resolution and
// the member resolution (fileRes).
//
// A blobGen keeps its blobs in large heap chunks or, once the linker spills ([Linker.SpillTo]),
// in a file it reads them back from: the facts of jk's Java tree are about 60 MB encoded (197
// MB as records), which a spilled linker leaves to the page cache. Blobs are never changed or
// freed one by one; the linker writes a new generation with only the live blobs once most of
// one is garbage ([Linker.collectBlobs]). A generation is closed (and its file removed) when no
// file state, and so no graph build reading an older view, refers to it.

// blobRef is where one blob is: n bytes at off of g; n 0 is the empty blob.
type blobRef struct {
	g   *blobGen
	off uint64
	n   uint32
}

type blobGen struct {
	mu     sync.Mutex
	f      *os.File   // nil: the blobs are in chunks
	name   string     // the file, when it could not be removed while open
	dir    string     // where the file is
	chunks [][]byte   // heap: blobs, off = chunk<<32 | offset
	tail   []byte     // file: bytes after flushed, not yet written (never reused once written)
	flush  uint64     // file: bytes written
	size   uint64     // every byte put
	err    error      // file: the first write error
	lost   []lostTail // file: tails that could not be written, kept here
	chunk  int        // chunk or write buffer size
	named  string     // a frozen linker's facts file, kept
	// readOnly: a frozen linker's facts, read back; a linker puts its new facts elsewhere.
	readOnly bool

	failWrites bool // tests: every write fails, as on a full disk
}

type lostTail struct {
	off uint64
	b   []byte
}

func newHeapGen(chunk int) *blobGen { return &blobGen{chunk: chunk} }

// newFileGen is a generation in a new file under dir; the file is removed at once where an open
// file can be (Unix, and Windows through osfile), else when the generation is closed.
func newFileGen(dir string, chunk int) (*blobGen, error) {
	f, err := osfile.CreateTemp(dir, "spill-*.facts")
	if err != nil {
		return nil, err
	}
	g := &blobGen{f: f, dir: dir, chunk: chunk}
	if os.Remove(f.Name()) != nil {
		g.name = f.Name()
	}
	runtime.AddCleanup(g, func(c genCloser) { c.close() }, genCloser{f: f, name: g.name})
	return g, nil
}

type genCloser struct {
	f    *os.File
	name string
}

// newNamedFileGen is a generation in a new file at path, kept when the generation is gone (a
// frozen linker's facts: see frozen.go).
func newNamedFileGen(path string, chunk int) (*blobGen, error) {
	f, err := osfile.Create(path)
	if err != nil {
		return nil, err
	}
	g := &blobGen{f: f, dir: filepath.Dir(path), chunk: chunk, named: path}
	runtime.AddCleanup(g, func(c genCloser) { c.close() }, genCloser{f: f})
	return g, nil
}

// openNamedFileGen reads the generation a frozen linker wrote at path; nothing is put in it.
func openNamedFileGen(path string, chunk int) (*blobGen, error) {
	f, err := osfile.Open(path)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	n := uint64(info.Size())
	g := &blobGen{f: f, dir: filepath.Dir(path), chunk: chunk, named: path, flush: n, size: n, readOnly: true}
	runtime.AddCleanup(g, func(c genCloser) { c.close() }, genCloser{f: f})
	return g, nil
}

// sync writes what is buffered and syncs the file.
func (g *blobGen) sync() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.write()
	if g.err != nil {
		return g.err
	}
	return syncFile(g.f)
}

// discard closes and removes a named generation's file (a freeze that failed).
func (g *blobGen) discard() {
	g.f.Close()
	os.Remove(g.named)
}

func (c genCloser) close() {
	c.f.Close()
	if c.name != "" {
		os.Remove(c.name)
	}
}

func (g *blobGen) spilled() bool { return g.f != nil }

// put stores b and returns where it is.
func (g *blobGen) put(b []byte) blobRef {
	if len(b) == 0 {
		return blobRef{}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.size += uint64(len(b))
	if g.f == nil {
		last := len(g.chunks) - 1
		if last < 0 || len(b) > cap(g.chunks[last])-len(g.chunks[last]) {
			g.chunks = append(g.chunks, make([]byte, 0, max(g.chunk, len(b))))
			last++
		}
		c := g.chunks[last]
		off := uint64(last)<<32 | uint64(len(c))
		g.chunks[last] = append(c, b...)
		return blobRef{g: g, off: off, n: uint32(len(b))}
	}
	off := g.flush + uint64(len(g.tail))
	if len(g.tail)+len(b) > g.chunk && len(g.tail) > 0 {
		g.write()
		off = g.flush
	}
	if g.tail == nil {
		g.tail = make([]byte, 0, max(g.chunk, len(b)))
	}
	g.tail = append(g.tail, b...)
	return blobRef{g: g, off: off, n: uint32(len(b))}
}

// write moves the tail to the file; a slice of the old tail a reader holds stays valid.
func (g *blobGen) write() {
	if len(g.tail) == 0 {
		return
	}
	if g.err == nil {
		_, err := g.f.WriteAt(g.tail, int64(g.flush))
		if g.failWrites {
			err = errors.New("no space left on device")
		}
		if err != nil {
			g.err = fmt.Errorf("graph linker: writing facts: %w", err)
		}
	}
	if g.err != nil {
		// A full disk: the facts stay in memory rather than be lost.
		g.lost = append(g.lost, lostTail{off: g.flush, b: g.tail})
	}
	g.flush += uint64(len(g.tail))
	g.tail = nil
}

// get is the blob at r: a view of the chunk or tail holding it, or read into *buf (grown as
// needed; never a view, so a reader may reuse it).
func (r blobRef) get(buf *[]byte) ([]byte, error) {
	if r.n == 0 {
		return nil, nil
	}
	g := r.g
	g.mu.Lock()
	if g.f == nil {
		c := g.chunks[r.off>>32]
		g.mu.Unlock()
		o := uint32(r.off)
		return c[o : o+r.n : o+r.n], nil
	}
	if base := g.flush; r.off >= base {
		t := g.tail
		g.mu.Unlock()
		o := r.off - base
		return t[o : o+uint64(r.n) : o+uint64(r.n)], nil
	}
	if g.err != nil {
		i, _ := slices.BinarySearchFunc(g.lost, r.off, func(t lostTail, off uint64) int { return cmp.Compare(t.off+uint64(len(t.b)), off+1) })
		if i < len(g.lost) && g.lost[i].off <= r.off {
			t := g.lost[i]
			g.mu.Unlock()
			o := r.off - t.off
			return t.b[o : o+uint64(r.n) : o+uint64(r.n)], nil
		}
	}
	g.mu.Unlock()
	if cap(*buf) < int(r.n) {
		*buf = make([]byte, r.n)
	}
	b := (*buf)[:r.n]
	_, err := g.f.ReadAt(b, int64(r.off))
	runtime.KeepAlive(g) // its cleanup closes the file
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("graph linker: reading facts: %w", err)
	}
	return b, nil
}

// The codec. Every integer is a uvarint; a span is its start line relative to the last span's
// (zigzag), its start column, its line count and its end column.

type enc struct {
	b    []byte
	line uint32
}

func (e *enc) u(v uint64)   { e.b = binary.AppendUvarint(e.b, v) }
func (e *enc) id(v uint32)  { e.b = binary.AppendUvarint(e.b, uint64(v)) }
func (e *enc) byte1(v byte) { e.b = append(e.b, v) }

func (e *enc) span(s pspan) {
	e.b = binary.AppendVarint(e.b, int64(s[0])-int64(e.line))
	e.line = s[0]
	e.id(s[1])
	e.b = binary.AppendVarint(e.b, int64(s[2])-int64(s[0]))
	e.id(s[3])
}

// keys encodes sorted keys as deltas.
func (e *enc) keys(ks []uint64) {
	e.u(uint64(len(ks)))
	last := uint64(0)
	for _, k := range ks {
		e.u(k - last)
		last = k
	}
}

type dec struct {
	b    []byte
	line uint32
	err  bool
}

func (d *dec) u() uint64 {
	v, n := binary.Uvarint(d.b)
	if n <= 0 {
		d.err, d.b = true, nil
		return 0
	}
	d.b = d.b[n:]
	return v
}

func (d *dec) id() uint32 { return uint32(d.u()) }

func (d *dec) byte1() byte {
	if len(d.b) == 0 {
		d.err = true
		return 0
	}
	v := d.b[0]
	d.b = d.b[1:]
	return v
}

func (d *dec) varint() int64 {
	v, n := binary.Varint(d.b)
	if n <= 0 {
		d.err, d.b = true, nil
		return 0
	}
	d.b = d.b[n:]
	return v
}

func (d *dec) span() pspan {
	var s pspan
	s[0] = uint32(int64(d.line) + d.varint())
	d.line = s[0]
	s[1] = d.id()
	s[2] = uint32(int64(s[0]) + d.varint())
	s[3] = d.id()
	return s
}

func (d *dec) keys() []uint64 {
	n := d.u()
	if n > uint64(len(d.b)) {
		d.err = true
		return nil
	}
	out := make([]uint64, n)
	last := uint64(0)
	for i := range out {
		last += d.u()
		out[i] = last
	}
	return out
}

// count is a list's length, no more than the bytes left could hold.
func (d *dec) count() int {
	n := d.u()
	if n > uint64(len(d.b)) {
		d.err = true
		return 0
	}
	return int(n)
}

// fileFacts is one file's facts from its fragments, as records. Signatures and doc comments are
// not interned (no lookup uses them; they are a fifth of the strings of jk's Java tree): a
// declaration's sig and doc index text, 1-based.
type fileFacts struct {
	decls    []cdecl
	refs     []cref
	mentions []cmention
	anchors  []canchor
	fromDeps []uint64
	text     []string
}

// txt is text i (0 is "").
func (ff *fileFacts) txt(i uint32) string {
	if i == 0 {
		return ""
	}
	return ff.text[i-1]
}

// addText is the index of s in ff's text.
func (ff *fileFacts) addText(s string) uint32 {
	if s == "" {
		return 0
	}
	ff.text = append(ff.text, s)
	return uint32(len(ff.text))
}

// fileRes is one file's resolved mentions of one phase (types, or members).
type fileRes struct {
	edges  []cedge
	deps   []uint64
	supers [][2]uint32
}

func gradeTier(g Grade, t Tier) byte { return byte(g)&0x0f | byte(t)<<4 }

func splitGradeTier(b byte) (Grade, Tier) { return Grade(b & 0x0f), Tier(b >> 4) }

func encodeFacts(ff *fileFacts, buf []byte) []byte {
	e := enc{b: buf[:0]}
	e.u(uint64(len(ff.text)))
	for _, s := range ff.text {
		e.u(uint64(len(s)))
	}
	for _, s := range ff.text {
		e.b = append(e.b, s...)
	}
	e.u(uint64(len(ff.decls)))
	for i := range ff.decls {
		d := &ff.decls[i]
		e.id(d.sym)
		e.id(d.name)
		e.id(d.kind)
		e.id(d.sub)
		e.id(d.vis)
		e.id(d.parent)
		e.id(d.sig)
		e.id(d.doc)
		e.id(d.look)
		e.id(d.leaf)
		e.u(d.qual)
		e.span(d.span)
		e.span(d.extent)
		flags := byte(d.tier) << 1
		if d.local {
			flags |= 1
		}
		if d.partial {
			flags |= 0x80
		}
		e.byte1(flags)
	}
	e.u(uint64(len(ff.refs)))
	for i := range ff.refs {
		r := &ff.refs[i]
		e.id(r.from)
		e.id(r.to)
		e.id(r.rel)
		e.id(r.ctx)
		e.span(r.span)
		e.byte1(gradeTier(r.grade, r.tier))
	}
	e.u(uint64(len(ff.mentions)))
	for i := range ff.mentions {
		m := &ff.mentions[i]
		e.u(m.key)
		e.id(m.from)
		e.id(m.text)
		e.id(m.rel)
		e.id(m.ctx)
		e.id(m.scheme)
		e.id(m.dis)
		e.id(m.anchor)
		e.id(m.kinds)
		e.id(m.suffixes)
		e.id(m.leaf)
		e.span(m.span)
		flags := byte(m.kind) | byte(m.tier)<<4
		if m.hidden {
			flags |= 1 << 3
		}
		if m.unique {
			flags |= 1 << 6
		}
		if m.literal {
			flags |= 1 << 7
		}
		e.byte1(flags)
	}
	e.u(uint64(len(ff.anchors)))
	for i := range ff.anchors {
		a := &ff.anchors[i]
		e.id(a.from)
		e.id(a.kind)
		e.id(a.name)
		e.id(a.rel)
		e.id(a.id)
		e.id(a.label)
		e.span(a.span)
		e.byte1(gradeTier(a.grade, a.tier))
	}
	e.keys(ff.fromDeps)
	return e.b
}

func decodeFacts(b []byte) (*fileFacts, error) {
	d := dec{b: b}
	ff := &fileFacts{}
	if n := d.count(); n > 0 {
		lens := make([]int, n)
		total := 0
		for i := range lens {
			lens[i] = int(d.u())
			total += lens[i]
		}
		if d.err || total > len(d.b) || total < 0 {
			return nil, errors.New("graph linker: a file's facts do not decode")
		}
		all := string(d.b[:total]) // one allocation, sliced
		d.b = d.b[total:]
		ff.text = make([]string, n)
		for i, k := range lens {
			ff.text[i], all = all[:k], all[k:]
		}
	}
	if n := d.count(); n > 0 {
		ff.decls = make([]cdecl, n)
		for i := range ff.decls {
			c := &ff.decls[i]
			c.sym, c.name, c.kind, c.sub, c.vis, c.parent, c.sig, c.doc = d.id(), d.id(), d.id(), d.id(), d.id(), d.id(), d.id(), d.id()
			c.look, c.leaf = d.id(), d.id()
			c.qual = d.u()
			c.span = d.span()
			c.extent = d.span()
			f := d.byte1()
			c.local, c.partial, c.tier = f&1 != 0, f&0x80 != 0, Tier(f>>1&3)
		}
	}
	if n := d.count(); n > 0 {
		ff.refs = make([]cref, n)
		for i := range ff.refs {
			r := &ff.refs[i]
			r.from, r.to, r.rel, r.ctx = d.id(), d.id(), d.id(), d.id()
			r.span = d.span()
			r.grade, r.tier = splitGradeTier(d.byte1())
		}
	}
	if n := d.count(); n > 0 {
		ff.mentions = make([]cmention, n)
		for i := range ff.mentions {
			m := &ff.mentions[i]
			m.key = d.u()
			m.from, m.text, m.rel, m.ctx, m.scheme = d.id(), d.id(), d.id(), d.id(), d.id()
			m.dis, m.anchor, m.kinds, m.suffixes, m.leaf = d.id(), d.id(), d.id(), d.id(), d.id()
			m.span = d.span()
			f := d.byte1()
			m.kind, m.tier = mentionKind(f&7), Tier(f>>4&3)
			m.unique, m.literal, m.hidden = f&(1<<6) != 0, f&(1<<7) != 0, f&(1<<3) != 0
		}
	}
	if n := d.count(); n > 0 {
		ff.anchors = make([]canchor, n)
		for i := range ff.anchors {
			a := &ff.anchors[i]
			a.from, a.kind, a.name, a.rel, a.id, a.label = d.id(), d.id(), d.id(), d.id(), d.id(), d.id()
			a.span = d.span()
			a.grade, a.tier = splitGradeTier(d.byte1())
		}
	}
	ff.fromDeps = d.keys()
	if d.err || len(d.b) != 0 {
		return nil, errors.New("graph linker: a file's facts do not decode")
	}
	return ff, nil
}

func encodeRes(r *fileRes, buf []byte) []byte {
	if len(r.edges) == 0 && len(r.deps) == 0 && len(r.supers) == 0 {
		return buf[:0]
	}
	e := enc{b: buf[:0]}
	e.u(uint64(len(r.edges)))
	for i := range r.edges {
		x := &r.edges[i]
		e.id(x.from)
		e.id(x.to)
		e.id(x.rel)
		e.id(x.ctx)
		e.span(x.span)
		e.byte1(byte(x.grade))
	}
	e.keys(r.deps)
	e.u(uint64(len(r.supers)))
	for _, s := range r.supers {
		e.id(s[0])
		e.id(s[1])
	}
	return e.b
}

func decodeRes(b []byte) (*fileRes, error) {
	r := &fileRes{}
	if len(b) == 0 {
		return r, nil
	}
	d := dec{b: b}
	if n := d.count(); n > 0 {
		r.edges = make([]cedge, n)
		for i := range r.edges {
			x := &r.edges[i]
			x.from, x.to, x.rel, x.ctx = d.id(), d.id(), d.id(), d.id()
			x.span = d.span()
			x.grade = Grade(d.byte1())
		}
	}
	r.deps = d.keys()
	if n := d.count(); n > 0 {
		r.supers = make([][2]uint32, n)
		for i := range r.supers {
			r.supers[i] = [2]uint32{d.id(), d.id()}
		}
	}
	if d.err || len(d.b) != 0 {
		return nil, errors.New("graph linker: a file's resolution does not decode")
	}
	return r, nil
}

// factReader decodes file states' blobs, keeping the last few it decoded (a file's facts are
// asked for several times in a row: its declarations' winners while it is linked, its decls and
// mentions while it resolves). Not safe for concurrent use: each goroutine has its own.
type factReader struct {
	buf   []byte
	facts [4]struct {
		fs *fileState
		ff *fileFacts
	}
	next int
	err  error // the first read or decode error
}

func (r *factReader) factsOf(fs *fileState) *fileFacts {
	for _, c := range r.facts {
		if c.fs == fs && c.ff != nil {
			return c.ff
		}
	}
	ff := r.decode(fs.facts)
	r.facts[r.next] = struct {
		fs *fileState
		ff *fileFacts
	}{fs, ff}
	r.next = (r.next + 1) % len(r.facts)
	return ff
}

func (r *factReader) decode(ref blobRef) *fileFacts {
	b, err := ref.get(&r.buf)
	if err == nil {
		var ff *fileFacts
		ff, err = decodeFacts(b)
		r.trim()
		if err == nil {
			return ff
		}
	}
	r.err = cmpErr(r.err, err)
	return &fileFacts{}
}

func (r *factReader) resOf(ref blobRef) *fileRes {
	b, err := ref.get(&r.buf)
	if err == nil {
		var res *fileRes
		res, err = decodeRes(b)
		r.trim()
		if err == nil {
			return res
		}
	}
	r.err = cmpErr(r.err, err)
	return &fileRes{}
}

// trim lets go of a large read buffer.
func (r *factReader) trim() {
	if cap(r.buf) > 4<<20 {
		r.buf = nil
	}
}

func cmpErr(had, err error) error {
	if had != nil {
		return had
	}
	return err
}

// forget drops cached decodings (their file states may be replaced).
func (r *factReader) forget() { clear(r.facts[:]) }

// liveBytes is how many bytes of g the file states hold.
func liveBytes(files map[uint32]*fileState, g *blobGen) uint64 {
	n := uint64(0)
	for _, fs := range files {
		for _, r := range []blobRef{fs.facts, fs.types, fs.members} {
			if r.g == g {
				n += uint64(r.n)
			}
		}
	}
	return n
}

// prime records ff as fs's facts, decoded (fs was just made from them).
func (r *factReader) prime(fs *fileState, ff *fileFacts) {
	for i, c := range r.facts {
		if c.fs == fs {
			r.facts[i].ff = ff
			return
		}
	}
	r.facts[r.next] = struct {
		fs *fileState
		ff *fileFacts
	}{fs, ff}
	r.next = (r.next + 1) % len(r.facts)
}

// SpillTo moves the linker's facts to a file under dir and puts every later one there: its
// heap then holds the facts' indices and strings, not the facts. The file is removed when the
// linker and every graph build reading it are gone (on Unix at once: it is open, unnamed).
func (l *Linker) SpillTo(dir string) error {
	g, err := newFileGen(dir, l.tune.blobChunk)
	if err != nil {
		return err
	}
	l.moveBlobs(g)
	return l.Err()
}

// Spilled reports whether the linker keeps its facts in a file.
func (l *Linker) Spilled() bool { return l.blobs.spilled() }

// Err is the first error reading the linker's own facts back (a spilled linker's file): the
// graphs it returned since may lack facts, and the linker should be dropped.
func (l *Linker) Err() error {
	l.noteErr(l.rd.err)
	return l.err
}

func (l *Linker) noteErr(err error) {
	if l.err == nil {
		l.err = err
	}
}

// collectBlobs writes the live blobs to a new generation once most of the current one is
// garbage (every change writes new blobs and leaves the old ones).
func (l *Linker) collectBlobs() {
	size := l.blobs.size
	if size < l.tune.collectMin {
		return
	}
	if live := liveBytes(l.files, l.blobs); size < 3*live {
		return
	}
	if l.blobs.spilled() {
		g, err := newFileGen(l.blobs.dir, l.tune.blobChunk)
		if err != nil {
			return // keep the old file; it grows, nothing is lost
		}
		l.moveBlobs(g)
		return
	}
	l.moveBlobs(newHeapGen(l.tune.blobChunk))
}

// moveBlobs copies every file state's blobs of the linker's generation into g, as new file
// states (a frozen linker's facts stay where they are).
func (l *Linker) moveBlobs(g *blobGen) {
	var buf []byte
	old := l.blobs
	move := func(r blobRef) blobRef {
		if r.g != old {
			return r
		}
		b, err := r.get(&buf)
		if err != nil {
			l.noteErr(err)
			return blobRef{}
		}
		return g.put(b)
	}
	for p, fs := range l.files {
		nfs := *fs
		nfs.facts, nfs.types, nfs.members = move(fs.facts), move(fs.types), move(fs.members)
		l.files[p] = &nfs
	}
	l.blobs = g
	l.rd.forget()
}
