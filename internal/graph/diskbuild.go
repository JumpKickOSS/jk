package graph

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// defaultDiskBatch is the edges' worth of files one segment of a base built on disk holds (jk's
// Java tree, 1.6 M edges: about a dozen segments, each some 15 MB of heap while it is built).
const defaultDiskBatch = 1 << 17

// compactOnDisk builds the base from every file now as Compact does, through files in
// l.tune.diskDir: the files in path order, cut into batches, each batch's segment built (as an
// overlay over nothing), written and mapped, then the segments merged into one snapshot file
// (writeUnion) that the base maps. The segments' files are removed.
func (l *Linker) compactOnDisk() (*Graph, error) {
	l.resolve()
	dir := l.tune.diskDir
	batch := l.tune.diskBatch
	if batch <= 0 {
		batch = defaultDiskBatch
	}
	view := l.strs.view()
	paths := make([]uint32, 0, len(l.files))
	for p := range l.files {
		paths = append(paths, p)
	}
	slices.SortFunc(paths, func(a, b uint32) int { return strings.Compare(view.at(a), view.at(b)) })
	var segs []*Graph
	var tmps []string
	defer func() {
		for _, t := range tmps {
			os.Remove(t)
		}
	}()
	flush := func(files []uint32) error {
		if len(files) == 0 {
			return nil
		}
		seg := l.segment(nil, files, nil, false)
		if err := l.rd.err; err != nil {
			return err
		}
		p := filepath.Join(dir, fmt.Sprintf(".segment-%d-%d-%d.bin", l.id, l.epoch, len(segs)))
		tmps = append(tmps, p)
		if err := WriteSnapshotFile(p, seg); err != nil {
			return err
		}
		m, err := MapSnapshotFile(p)
		if err != nil {
			return err
		}
		segs = append(segs, m)
		// The segment read its files' facts through the linker's tables: a frozen linker's are
		// mapped, and a whole build reads all of them.
		l.DropResident()
		return nil
	}
	var cur []uint32
	n := 0
	for _, p := range paths {
		fs := l.files[p]
		cur = append(cur, p)
		n += int(fs.nFacts + fs.nTypes + fs.nMembers)
		if n >= batch {
			if err := flush(cur); err != nil {
				return nil, err
			}
			cur, n = cur[:0], 0
		}
	}
	if err := flush(cur); err != nil {
		return nil, err
	}
	var stale []StaleUnit
	for _, fs := range sortedFileStates(l) {
		for _, u := range fs.stale {
			stale = append(stale, StaleUnit{Unit: u, Path: strings.Clone(view.at(fs.path))})
		}
	}
	out := filepath.Join(dir, fmt.Sprintf("base-%d-%d.bin", l.id, l.epoch))
	tmp, err := os.CreateTemp(dir, ".base-*.tmp")
	if err != nil {
		return nil, err
	}
	tmps = append(tmps, tmp.Name())
	drop := func() {
		for _, g := range segs {
			g.DropResident()
		}
		l.DropResident()
	}
	// The merge reads every segment's pages: they leave the resident set as it goes.
	bw := bufio.NewWriterSize(&dropEvery{w: tmp, drop: drop}, 1<<20)
	err = writeUnion(bw, l.key, segs, stale, drop)
	if err == nil {
		err = bw.Flush()
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), out)
	}
	drop()
	if err != nil {
		return nil, err
	}
	g, err := MapSnapshotFile(out)
	if err != nil {
		os.Remove(out)
		return nil, err
	}
	l.diskBuilds++
	l.bg = nil
	l.base = g
	l.baseEpoch = l.epoch
	l.ovc = nil
	clear(l.changedAt)
	built := l.stamp(l.base.withKey(l.key))
	built.file = out // this graph only: the owner may move the file
	return built, nil
}

// noteDiskErr records why a base was not built on disk; the linker builds it in the heap.
func (l *Linker) noteDiskErr(err error) { l.diskErr = err }

// DiskErr is why the last base built from nothing was built in the heap instead of on disk
// ([Linker.BuildOnDisk]), if it was.
func (l *Linker) DiskErr() error { return l.diskErr }

// SnapshotFile is the file the linker built g's base in ([Linker.BuildOnDisk]), "" for any
// other graph.
func (g *Graph) SnapshotFile() string { return g.file }

// dropEvery calls drop after every dropBytes written through it: a merge that reads whole mapped
// files lets their pages go as it goes (they stay in the page cache; a page read again faults
// back in), so the process's resident set is what it holds, not what it read.
type dropEvery struct {
	w    io.Writer
	drop func()
	n    int
}

const dropBytes = 8 << 20

func (d *dropEvery) Write(b []byte) (int, error) {
	if d.n += len(b); d.n >= dropBytes {
		d.n = 0
		d.drop()
	}
	return d.w.Write(b)
}
