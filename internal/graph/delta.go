package graph

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"runtime"
)

// A delta file is an overlay on disk: the files changed since a base snapshot was written, as
// the overlay's segment (a graph in the snapshot's layout, flagged as [overlay] says), after a
// header naming the base it lies over by the base's checksum. A change to a graph whose base is
// a snapshot on disk is persisted as a delta of the files changed since that base (kilobytes for
// an edit), and the base is rewritten only when the overlay is merged into it.
//
//	"JKGD" base crc32c:u32 base nodes:u32 base edges:u32
//	segment: a snapshot ("JKGS" …, its own crc32c)
//
// Written to a temporary file, synced and renamed: a torn write is never the file named, and a
// delta whose segment fails its checksum or whose base is another reads as an error (the
// caller keeps or rebuilds the previous state).
const (
	deltaMagic  = "JKGD"
	deltaHeader = 16
)

// ErrNoBase says a graph's overlay cannot be written as a delta: its base is not a snapshot
// read from disk (it was built in memory), so a delta would name no file.
var ErrNoBase = errors.New("graph: the overlay's base is not a snapshot on disk")

// BaseSum is the checksum of the snapshot g's base (or g itself, with no overlay) was read
// from, and false when it was built in memory.
func (g *Graph) BaseSum() (uint32, bool) {
	b := g
	if g.ov != nil {
		b = g.ov.base
	}
	return b.sum, b.hasSum
}

// WriteDeltaFile writes the overlay of g to path atomically and durably. It returns ErrNoBase
// when g has no overlay over a snapshot read from disk.
func WriteDeltaFile(path string, g *Graph) error {
	if g.ov == nil || !g.ov.base.hasSum {
		return ErrNoBase
	}
	tmp, err := os.CreateTemp(dirOf(path), ".delta-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	bw := bufio.NewWriterSize(tmp, 1<<16)
	var hdr [deltaHeader]byte
	copy(hdr[:], deltaMagic)
	b := g.ov.base
	binary.LittleEndian.PutUint32(hdr[4:], b.sum)
	binary.LittleEndian.PutUint32(hdr[8:], uint32(len(b.nodes)))
	binary.LittleEndian.PutUint32(hdr[12:], uint32(len(b.edges)))
	bw.Write(hdr[:])
	err = WriteSnapshot(bw, g.ov.seg)
	if err == nil {
		err = bw.Flush()
	}
	if err == nil {
		err = syncFile(tmp)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// MapDeltaFile reads the delta at path, mapped where [MapSnapshotFile] maps, and lays it over
// base, which must be the snapshot it was written over.
func MapDeltaFile(path string, base *Graph) (*Graph, error) {
	if base == nil || base.ov != nil || !base.hasSum {
		return nil, fmt.Errorf("%w: a delta lies over a plain snapshot", ErrSnapshot)
	}
	data, release, err := mapFile(path)
	if err != nil {
		return nil, err
	}
	g, err := readDelta(data, base)
	if err != nil {
		if release != nil {
			release()
		}
		return nil, err
	}
	if release != nil {
		m := &mapping{}
		g.ov.seg.mapped = m
		runtime.AddCleanup(m, func(release func()) { release() }, release)
		dropResident(data)
	}
	return g, nil
}

// ReadDelta is [MapDeltaFile] over bytes in memory.
func ReadDelta(data []byte, base *Graph) (*Graph, error) {
	if base == nil || base.ov != nil || !base.hasSum {
		return nil, fmt.Errorf("%w: a delta lies over a plain snapshot", ErrSnapshot)
	}
	return readDelta(data, base)
}

func readDelta(data []byte, base *Graph) (*Graph, error) {
	if len(data) < deltaHeader || !bytes.Equal(data[:4], []byte(deltaMagic)) {
		return nil, fmt.Errorf("%w: not a delta", ErrSnapshot)
	}
	if binary.LittleEndian.Uint32(data[4:]) != base.sum || int(binary.LittleEndian.Uint32(data[8:])) != len(base.nodes) ||
		int(binary.LittleEndian.Uint32(data[12:])) != len(base.edges) {
		return nil, fmt.Errorf("%w: a delta over another base", ErrSnapshot)
	}
	seg, err := ReadSnapshot(data[deltaHeader:])
	if err != nil {
		return nil, err
	}
	g := base.withKey(seg.key)
	g.ov = newOverlay(base, seg)
	return g, nil
}

// Base is the base g's overlay lies over, and false (g itself) when g has none.
func (g *Graph) Base() (*Graph, bool) {
	if g.ov == nil {
		return g, false
	}
	return g.ov.base, true
}

// StandsFor reports whether g and h are one linker's graph of one moment (one may be the other
// written and read back: [Graph.StandIn]).
func (g *Graph) StandsFor(h *Graph) bool {
	return g != nil && h != nil && g.lk != 0 && g.lk == h.lk && g.epoch == h.epoch
}

// SnapshotSum is the checksum a snapshot file ends with (the one [Graph.BaseSum] reports once it
// is read), read from the file's last four bytes.
func SnapshotSum(path string) (uint32, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if info.Size() < 16 {
		return 0, fmt.Errorf("%w: too short", ErrSnapshot)
	}
	var b [4]byte
	if _, err := f.ReadAt(b[:], info.Size()-4); err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(b[:]), nil
}
