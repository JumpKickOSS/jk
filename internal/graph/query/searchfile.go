package query

import (
	"bufio"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"sync"
	"unsafe"

	"jumpkick.build/jk/internal/graph"
)

// A base graph's search index is kept beside its snapshot, so the first question after a
// restart reads it instead of walking the graph: little-endian uint32 words, checked as a
// snapshot is (formats are not versioned before 1.0; the layout word only tells layouts apart).
// A file that is not exactly this layout, or names another snapshot, reads as an error and the
// index is built again.
//
//	"JKSI" layout:u32 sum:u32 hub:u32
//	arena:   len:u32 bytes pad4
//	entries: n:u32 [n](id name words doc attrs as off,len; file; nameLen; grams, docGrams as lo,hi)   (16 × u32)
//	files:   k:u32 [k](path lower as off,len; test; first; n)               (7 × u32)
//	byFile:  [n]u32
//	df:      d:u32 [d](off len count)                                        (3 × u32)
//	crc32c:u32 of every byte before it

const (
	searchMagic  = "JKSI"
	searchLayout = 1
	entryWords   = 16
	fileWords    = 7
	dfWords      = 3
)

var castagnoli = sync.OnceValue(func() *crc32.Table { return crc32.MakeTable(crc32.Castagnoli) })

// ErrNoSearchFile is WriteSearch's answer for a graph whose index is not kept beside a snapshot:
// one with an overlay, or not read from a snapshot file.
var ErrNoSearchFile = errors.New("no snapshot of its own to keep a search index beside")

// WriteSearch writes the search index of g, a base read from a snapshot, to w (building it if no
// question has yet).
func WriteSearch(w io.Writer, g *graph.Graph) error {
	sum, ok := g.BaseSum()
	if _, over := g.Base(); over || !ok {
		return ErrNoSearchFile
	}
	ix := flatOf(g)
	h := crc32.New(castagnoli())
	bw := bufio.NewWriterSize(io.MultiWriter(w, h), 1<<16)
	var word [4]byte
	u32 := func(v uint32) {
		binary.LittleEndian.PutUint32(word[:], v)
		bw.Write(word[:])
	}
	bw.WriteString(searchMagic)
	u32(searchLayout)
	u32(sum)
	u32(uint32(ix.hub))
	u32(uint32(len(ix.arena)))
	bw.WriteString(ix.arena)
	bw.Write(make([]byte, pad4(len(ix.arena))))
	u32(uint32(len(ix.entries)))
	for _, e := range ix.entries {
		for _, s := range [...]span{e.id, e.name, e.words, e.doc, e.attrs} {
			u32(s.off)
			u32(s.n)
		}
		u32(e.file)
		u32(e.nameLen)
		for _, m := range [...]uint64{e.grams, e.docGrams} {
			u32(uint32(m))
			u32(uint32(m >> 32))
		}
	}
	u32(uint32(len(ix.files)))
	for _, f := range ix.files {
		test := uint32(0)
		if f.test {
			test = 1
		}
		for _, v := range [...]uint32{f.path.off, f.path.n, f.lower.off, f.lower.n, test, f.first, f.n} {
			u32(v)
		}
	}
	for _, e := range ix.byFile {
		u32(e)
	}
	u32(uint32(len(ix.df)))
	for _, d := range ix.df {
		u32(d.word.off)
		u32(d.word.n)
		u32(uint32(d.count))
	}
	if err := bw.Flush(); err != nil {
		return err
	}
	binary.LittleEndian.PutUint32(word[:], h.Sum32())
	_, err := w.Write(word[:])
	return err
}

func pad4(n int) int { return (4 - n%4) % 4 }

// ReadSearch makes the size bytes of r, a search index WriteSearch wrote of g's contents, g's
// index, reading them as they come (no copy of the file is held beside the index); an error (the
// file is torn, of another layout or of another snapshot) leaves g to build its own.
func ReadSearch(r io.Reader, size int64, g *graph.Graph) error {
	ix, err := decodeSearch(r, size, g)
	if err != nil {
		return err
	}
	g.Memo(searchKey, func() any { return ix })
	return nil
}

var errSearchFile = errors.New("search index: not this layout")

func decodeSearch(in io.Reader, size int64, g *graph.Graph) (*searchIndex, error) {
	sum, ok := g.BaseSum()
	if _, over := g.Base(); over || !ok {
		return nil, ErrNoSearchFile
	}
	if size < 24 || size%4 != 0 {
		return nil, errSearchFile
	}
	h := crc32.New(castagnoli())
	r := reader{br: bufio.NewReaderSize(io.TeeReader(io.LimitReader(in, size-4), h), 1<<16), left: size - 4, ok: true}
	if string(r.bytes(4)) != searchMagic || r.u32() != searchLayout {
		return nil, errSearchFile
	}
	if r.u32() != sum {
		return nil, errors.New("search index: of another snapshot")
	}
	ix := &searchIndex{hub: int(r.u32())}
	an := int(r.u32())
	if arena := r.bytes(an); len(arena) > 0 {
		ix.arena = unsafe.String(&arena[0], len(arena)) // never written again
	}
	r.bytes(pad4(an))
	inArena := func(s span) bool { return uint64(s.off)+uint64(s.n) <= uint64(len(ix.arena)) }
	n := r.count(entryWords)
	ix.entries = make([]searchEntry, n)
	var w [entryWords]uint32
	for i := range ix.entries {
		r.record(w[:])
		var s [5]span
		for j := range s {
			s[j] = span{w[2*j], w[2*j+1]}
			r.ok = r.ok && inArena(s[j])
		}
		ix.entries[i] = searchEntry{id: s[0], name: s[1], words: s[2], doc: s[3], attrs: s[4], file: w[10], nameLen: w[11],
			grams: uint64(w[12]) | uint64(w[13])<<32, docGrams: uint64(w[14]) | uint64(w[15])<<32}
	}
	k := r.count(fileWords)
	ix.files = make([]searchFile, k)
	for i := range ix.files {
		r.record(w[:fileWords])
		f := searchFile{path: span{w[0], w[1]}, lower: span{w[2], w[3]}, test: w[4] == 1, first: w[5], n: w[6]}
		r.ok = r.ok && inArena(f.path) && inArena(f.lower) && uint64(f.first)+uint64(f.n) <= uint64(n)
		ix.files[i] = f
	}
	ix.byFile = make([]uint32, n)
	for i := range ix.byFile {
		r.record(w[:1])
		ix.byFile[i] = w[0]
		r.ok = r.ok && int(ix.byFile[i]) < n
	}
	ix.df = make([]dfWord, r.count(dfWords))
	for i := range ix.df {
		r.record(w[:dfWords])
		ix.df[i] = dfWord{span{w[0], w[1]}, int32(w[2])}
		r.ok = r.ok && inArena(ix.df[i].word)
	}
	for _, e := range ix.entries {
		r.ok = r.ok && int(e.file) < k
	}
	if !r.ok || r.left != 0 {
		return nil, errSearchFile
	}
	var tail [4]byte
	if _, err := io.ReadFull(in, tail[:]); err != nil || binary.LittleEndian.Uint32(tail[:]) != h.Sum32() {
		return nil, errors.New("search index: checksum")
	}
	ix.n = n
	return ix, nil
}

// reader reads little-endian words from br, of which left bytes remain; ok turns false at the
// first read past them.
type reader struct {
	br   *bufio.Reader
	left int64
	ok   bool
	buf  [4 * entryWords]byte
}

func (r *reader) bytes(n int) []byte {
	if !r.ok || n < 0 || int64(n) > r.left {
		r.ok = false
		return nil
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r.br, b); err != nil {
		r.ok = false
		return nil
	}
	r.left -= int64(n)
	return b
}

func (r *reader) u32() uint32 {
	var w [1]uint32
	r.record(w[:])
	return w[0]
}

// record reads len(w) words into w (zeros past the end).
func (r *reader) record(w []uint32) {
	b := r.buf[:4*len(w)]
	if !r.ok || int64(len(b)) > r.left {
		r.ok = false
		clear(w)
		return
	}
	if _, err := io.ReadFull(r.br, b); err != nil {
		r.ok = false
		clear(w)
		return
	}
	r.left -= int64(len(b))
	for i := range w {
		w[i] = binary.LittleEndian.Uint32(b[4*i:])
	}
}

// count reads a count of records of words each, 0 when they cannot fit in what is left.
func (r *reader) count(words int) int {
	c := int64(r.u32())
	if c*int64(words)*4 > r.left {
		r.ok = false
		return 0
	}
	return int(c)
}
