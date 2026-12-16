package graph

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"
)

// fileSync, when set, replaces (*os.File).Sync for every file the package makes durable before
// it takes its name (tests: a no-op, or a recorder).
var fileSync atomic.Pointer[func(*os.File) error]

// syncFile makes f durable.
func syncFile(f *os.File) error {
	if s := fileSync.Load(); s != nil {
		return (*s)(f)
	}
	return f.Sync()
}

// The snapshot is a built graph in the form a read maps straight back: every
// section is an array of little-endian uint32 the Graph uses as is, so loading
// is a checksum, a bounds check of every index, and slicing — no per-node
// allocation and no re-indexing. A file that is not exactly this layout reads
// as an error, and the caller links the graph again (formats are not
// versioned before 1.0; the layout word only tells layouts apart).
//
//	"JKGS" layout:u32
//	key:       len:u32 bytes pad4
//	strings:   count:u32 offs:[count+1]u32 blobLen:u32 blob pad4
//	nodes:     n:u32 [n]nodeRec          (20 × u32 each)
//	edges:     e:u32 [e]edgeRec          (10 × u32 each)
//	outOff:    [n+1]u32
//	inOff:     [n+1]u32
//	inIdx:     [e]u32
//	fileOff:   [n+1]u32
//	fileIdx:   len:u32 [len]u32
//	byName:    [n]u32
//	stale:     len:u32 [len]u32
//	sumNames:  count:u32 offs:[count+1]u32 blobLen:u32 blob pad4
//	sums:      k:u32 nodes:[k]u32 offs:[k+1]u32 len:u32 [len]u32   (filesum.go)
//	crc32c:u32 of every byte before it

const (
	snapshotMagic  = "JKGS"
	snapshotLayout = 5
	nodeWords      = int(unsafe.Sizeof(nodeRec{}) / 4)
	edgeWords      = int(unsafe.Sizeof(edgeRec{}) / 4)
)

var castagnoli = sync.OnceValue(func() *crc32.Table { return crc32.MakeTable(crc32.Castagnoli) })

var littleEndian = func() bool {
	x := uint16(1)
	return *(*byte)(unsafe.Pointer(&x)) == 1
}()

// WriteSnapshot writes g to w.
func WriteSnapshot(w io.Writer, g *Graph) error {
	g = g.materialize()
	h := crc32.New(castagnoli())
	bw := bufio.NewWriterSize(io.MultiWriter(w, h), 1<<16)
	sw := snapWriter{w: bw}
	sw.raw([]byte(snapshotMagic))
	sw.u32(snapshotLayout)
	sw.u32(uint32(len(g.key)))
	sw.raw([]byte(g.key))
	sw.pad(len(g.key))
	sw.u32(uint32(len(g.offs) - 1))
	sw.words(g.offs)
	sw.u32(uint32(len(g.blob)))
	sw.raw(g.blob)
	sw.pad(len(g.blob))
	sw.u32(uint32(len(g.nodes)))
	sw.words(recWords(g.nodes, nodeWords))
	sw.u32(uint32(len(g.edges)))
	sw.words(recWords(g.edges, edgeWords))
	sw.words(g.outOff)
	sw.words(g.inOff)
	sw.words(g.inIdx)
	sw.words(g.fileOff)
	sw.u32(uint32(len(g.fileIdx)))
	sw.words(g.fileIdx)
	sw.words(g.byName)
	sw.u32(uint32(len(g.stale)))
	sw.words(g.stale)
	writeSums(&sw, g.sumOffs, g.sumBlob, g.sumNode, g.sumOff, g.sumEnt)
	if sw.err != nil {
		return sw.err
	}
	if err := bw.Flush(); err != nil {
		return err
	}
	var sum [4]byte
	binary.LittleEndian.PutUint32(sum[:], h.Sum32())
	_, err := w.Write(sum[:])
	return err
}

// WriteSnapshotFile writes g to path atomically (a temporary file renamed over it), on disk
// before it takes the name.
func WriteSnapshotFile(path string, g *Graph) error { return writeSnapshotFile(path, g, true) }

// writeSnapshotFile is WriteSnapshotFile; durable false skips the sync, for a scratch file no
// crash leaves behind for anyone to read (a disk build's segment, removed once merged).
func writeSnapshotFile(path string, g *Graph, durable bool) error {
	tmp, err := os.CreateTemp(dirOf(path), ".graph-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	// Writing a mapped graph reads all of it: its pages leave the resident set as it goes.
	w := &dropEvery{w: tmp, drop: g.DropResident}
	err = errMerge
	if g.ov != nil {
		// A base with changed files over it: merged as written, never materialised.
		err = writeMerged(w, g)
		if errors.Is(err, errMerge) {
			if err = tmp.Truncate(0); err == nil {
				_, err = tmp.Seek(0, io.SeekStart)
			}
			if err == nil {
				err = errMerge
			}
		}
	}
	if errors.Is(err, errMerge) {
		w.n = 0
		err = WriteSnapshot(w, g)
	}
	g.DropResident()
	if err == nil && durable {
		err = syncFile(tmp) // renamed only once on disk: a crash leaves the old file or this whole one
	}
	if err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func dirOf(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if os.IsPathSeparator(p[i]) {
			return p[:i+1]
		}
	}
	return "."
}

// ReadSnapshotFile reads the snapshot at path.
func ReadSnapshotFile(path string) (*Graph, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ReadSnapshot(data)
}

// MapSnapshotFile is [ReadSnapshotFile] over a read-only mapping of the file where the
// platform has one (Unix): the graph's arrays are the file's pages in the page cache, resident
// only while queries read them, and not part of the heap. The mapping is released once no graph
// sharing it is reachable; strings the graph hands out are copies.
func MapSnapshotFile(path string) (*Graph, error) {
	data, release, err := mapFile(path)
	if err != nil {
		return nil, err
	}
	g, err := readSnapshot(data, release != nil, true)
	if err != nil {
		if release != nil {
			release()
		}
		return nil, err
	}
	if release != nil {
		m := &mapping{}
		g.mapped = m
		runtime.AddCleanup(m, func(release func()) { release() }, release)
		// Loading read every page (checksum, bounds); let them go until a query needs them.
		dropResident(data)
	}
	return g, nil
}

// PeekSnapshotFile is [MapSnapshotFile] without the checksum and the bounds check, which read
// every page of the file: for a process that asks a few names of a snapshot jkd wrote and renamed
// into place, then exits (jk agent-hook), at a cost that does not grow with the file. A damaged
// file can make a query panic or fault: the caller recovers ([runtime/debug.SetPanicOnFault]).
func PeekSnapshotFile(path string) (*Graph, error) {
	data, release, err := mapFile(path)
	if err != nil {
		return nil, err
	}
	g, err := readSnapshot(data, false, false)
	if err != nil {
		if release != nil {
			release()
		}
		return nil, err
	}
	if release != nil {
		m := &mapping{}
		g.mapped = m
		runtime.AddCleanup(m, func(release func()) { release() }, release)
	}
	return g, nil
}

// StandIn is snap standing in for built, a graph with the same contents (snap was written from
// built and read back): built's unread files and what was computed from its contents (Memo) on
// snap's arrays, so a scan already run over built (query.Warm) is not run again over the file's
// pages.
func (snap *Graph) StandIn(built *Graph) *Graph {
	if built == nil {
		return snap
	}
	c := *snap
	c.unread, c.lk, c.epoch = built.unread, built.lk, built.epoch
	if built.memo != nil {
		c.memo = built.memo
	}
	return &c
}

// DropResident lets the pages of a mapped graph leave the process's resident set until a query
// reads them again (after a scan of every node or edge, such as query.Warm); otherwise nothing.
func (g *Graph) DropResident() {
	if g.mapped != nil {
		dropResident(g.backing)
	}
	if g.ov != nil && g.ov.seg.mapped != nil {
		dropResident(g.ov.seg.backing)
	}
}

// mapping is shared by every graph over one mapped snapshot (copies made by withKey, WithUnread
// and overlays all point to it); when none is reachable the file is unmapped.
type mapping struct{ _ byte }

// ErrSnapshot is wrapped by every error for bytes that are not a snapshot.
var ErrSnapshot = errors.New("not a graph snapshot")

// ReadSnapshot reads a snapshot. The returned graph may keep data: the caller
// must not change it afterwards.
func ReadSnapshot(data []byte) (*Graph, error) { return readSnapshot(data, false, true) }

// readSnapshot is ReadSnapshot; mapped data's pages are let go as the checksum and the bounds
// check read them (pacer), so loading a file never holds all of it resident at once. Unverified
// (verify false) it reads the layout and nothing else: neither the checksum nor the bounds.
func readSnapshot(data []byte, mapped, verify bool) (*Graph, error) {
	if len(data) < 12 || string(data[:4]) != snapshotMagic {
		return nil, fmt.Errorf("%w: bad magic", ErrSnapshot)
	}
	var pg *pacer
	if mapped {
		pg = &pacer{data: data}
	}
	body, tail := data[:len(data)-4], data[len(data)-4:]
	if verify && pg.checksum(body) != binary.LittleEndian.Uint32(tail) {
		return nil, fmt.Errorf("%w: checksum mismatch", ErrSnapshot)
	}
	if !littleEndian || uintptr(unsafe.Pointer(&data[0]))%4 != 0 {
		// Not mappable as is: copy into an aligned buffer and decode the words.
		data = alignedCopy(data)
		body = data[:len(data)-4]
	}
	r := snapReader{b: body, off: 4}
	if r.u32() != snapshotLayout {
		return nil, fmt.Errorf("%w: another layout", ErrSnapshot)
	}
	g := &Graph{backing: data, memo: newMemo(), sum: binary.LittleEndian.Uint32(tail), hasSum: true}
	klen := int(r.u32())
	g.key = string(r.bytes(klen))
	r.skipPad(klen)
	nstr := int(r.u32())
	g.offs = r.words(nstr + 1)
	blen := int(r.u32())
	g.blob = r.bytes(blen)
	r.skipPad(blen)
	n := int(r.u32())
	nodeW := r.words(n * nodeWords)
	e := int(r.u32())
	edgeW := r.words(e * edgeWords)
	g.outOff = r.words(n + 1)
	g.inOff = r.words(n + 1)
	g.inIdx = r.words(e)
	g.fileOff = r.words(n + 1)
	g.fileIdx = r.words(int(r.u32()))
	g.byName = r.words(n)
	g.stale = r.words(int(r.u32()))
	r.readSums(g)
	if r.err != nil {
		return nil, r.err
	}
	if r.off != len(body) {
		return nil, fmt.Errorf("%w: %d trailing bytes", ErrSnapshot, len(body)-r.off)
	}
	if n > 0 {
		g.nodes = unsafe.Slice((*nodeRec)(unsafe.Pointer(&nodeW[0])), n)
	}
	if e > 0 {
		g.edges = unsafe.Slice((*edgeRec)(unsafe.Pointer(&edgeW[0])), e)
	}
	if !verify {
		return g, nil
	}
	if err := g.check(nstr, blen, pg); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSnapshot, err)
	}
	return g, nil
}

// paceEvery is how many records a paced pass reads between two counts.
const paceEvery = 1 << 12

// pacer lets a mapped file's pages leave the resident set every dropBytes a pass over it reads
// (they stay in the page cache). A nil pacer does nothing.
type pacer struct {
	data []byte
	n    int
}

// read counts n bytes read.
func (p *pacer) read(n int) {
	if p == nil {
		return
	}
	if p.n += n; p.n >= dropBytes {
		p.n = 0
		dropResident(p.data)
	}
}

// checksum is the Castagnoli CRC of b, read dropBytes at a time.
func (p *pacer) checksum(b []byte) uint32 {
	if p == nil {
		return crc32.Checksum(b, castagnoli())
	}
	var sum uint32
	for len(b) > 0 {
		k := min(len(b), dropBytes)
		sum = crc32.Update(sum, castagnoli(), b[:k])
		b = b[k:]
		p.read(k)
	}
	return sum
}

// check bounds every index a query follows, so a damaged file that passed
// its checksum still cannot make a query panic.
func (g *Graph) check(nstr, blen int, pg *pacer) error {
	n, e := uint32(len(g.nodes)), uint32(len(g.edges))
	s := uint32(nstr)
	prev := uint32(0)
	for i, o := range g.offs {
		if o < prev || int(o) > blen {
			return errors.New("string offsets")
		}
		prev = o
		if i%paceEvery == 0 {
			pg.read(paceEvery * 4)
		}
	}
	opt := func(i, limit uint32) bool { return i == none || i < limit }
	for i := range g.nodes {
		r := &g.nodes[i]
		if r.ID >= s || r.Name >= s || r.Fold >= s || r.Kind >= s || r.Subkind >= s || r.Vis >= s ||
			r.Sig >= s || r.Doc >= s || !opt(r.File, n) || !opt(r.Parent, n) {
			return fmt.Errorf("node %d", i)
		}
		if i%paceEvery == 0 {
			pg.read(paceEvery * nodeWords * 4)
		}
	}
	for i := range g.edges {
		r := &g.edges[i]
		if r.From >= n || r.To >= n || r.Rel >= s || r.Ctx >= s || !opt(r.File, n) {
			return fmt.Errorf("edge %d", i)
		}
		if i > 0 && g.edges[i-1].From > r.From {
			return errors.New("edge order")
		}
		if i%paceEvery == 0 {
			pg.read(paceEvery * edgeWords * 4)
		}
	}
	csr := func(off []uint32, total uint32) bool {
		prev := uint32(0)
		for _, o := range off {
			if o < prev || o > total {
				return false
			}
			prev = o
		}
		return off[len(off)-1] == total
	}
	if !csr(g.outOff, e) || !csr(g.inOff, e) || !csr(g.fileOff, uint32(len(g.fileIdx))) {
		return errors.New("adjacency offsets")
	}
	pg.read(3 * len(g.outOff) * 4)
	for i := uint32(0); i < n; i++ {
		es := g.edges[g.outOff[i]:g.outOff[i+1]]
		for _, x := range es {
			if x.From != i {
				return errors.New("out index")
			}
		}
		pg.read(len(es)*edgeWords*4 + 4)
	}
	for _, x := range g.inIdx {
		if x >= e {
			return errors.New("in index")
		}
	}
	pg.read(len(g.inIdx) * 4)

	for _, x := range g.fileIdx {
		if x >= e {
			return errors.New("file index")
		}
	}
	pg.read(len(g.fileIdx) * 4)

	for _, x := range g.byName {
		if x >= n {
			return errors.New("name index")
		}
	}
	pg.read(len(g.byName) * 4)

	for _, x := range g.stale {
		if x >= s {
			return errors.New("stale list")
		}
	}
	return g.checkSums()
}

func alignedCopy(data []byte) []byte {
	words := make([]uint32, (len(data)+3)/4)
	out := unsafe.Slice((*byte)(unsafe.Pointer(&words[0])), len(data))
	copy(out, data)
	return out
}

func recWords[T any](recs []T, per int) []uint32 {
	if len(recs) == 0 {
		return nil
	}
	return unsafe.Slice((*uint32)(unsafe.Pointer(&recs[0])), len(recs)*per)
}

type snapWriter struct {
	w   *bufio.Writer
	err error
	buf [4]byte
}

func (s *snapWriter) raw(b []byte) {
	if s.err == nil {
		_, s.err = s.w.Write(b)
	}
}

func (s *snapWriter) u32(v uint32) {
	binary.LittleEndian.PutUint32(s.buf[:], v)
	s.raw(s.buf[:])
}

func (s *snapWriter) pad(n int) {
	if r := n % 4; r != 0 {
		s.raw(make([]byte, 4-r))
	}
}

func (s *snapWriter) words(v []uint32) {
	if len(v) == 0 {
		return
	}
	if littleEndian {
		s.raw(unsafe.Slice((*byte)(unsafe.Pointer(&v[0])), len(v)*4))
		return
	}
	for _, x := range v {
		s.u32(x)
	}
}

type snapReader struct {
	b   []byte
	off int
	err error
}

func (r *snapReader) need(n int) bool {
	if r.err != nil {
		return false
	}
	if n < 0 || r.off+n > len(r.b) || r.off+n < r.off {
		r.err = fmt.Errorf("%w: cut short", ErrSnapshot)
		return false
	}
	return true
}

func (r *snapReader) u32() uint32 {
	if !r.need(4) {
		return 0
	}
	v := binary.LittleEndian.Uint32(r.b[r.off:])
	r.off += 4
	return v
}

func (r *snapReader) bytes(n int) []byte {
	if !r.need(n) {
		return nil
	}
	b := r.b[r.off : r.off+n : r.off+n]
	r.off += n
	return b
}

func (r *snapReader) skipPad(n int) {
	if m := n % 4; m != 0 {
		r.bytes(4 - m)
	}
}

func (r *snapReader) words(n int) []uint32 {
	if n < 0 || n > len(r.b)/4 || !r.need(n*4) {
		if r.err == nil {
			r.err = fmt.Errorf("%w: cut short", ErrSnapshot)
		}
		return nil
	}
	if n == 0 {
		return []uint32{}
	}
	src := r.b[r.off : r.off+n*4]
	r.off += n * 4
	if littleEndian {
		return unsafe.Slice((*uint32)(unsafe.Pointer(&src[0])), n)
	}
	out := make([]uint32, n)
	for i := range out {
		out[i] = binary.LittleEndian.Uint32(src[i*4:])
	}
	return out
}
