package graph

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

// defaultDiskBatch is the edges' worth of files one segment of a base built on disk holds (jk's
// Java tree, 1.6 M edges: about a dozen segments, each some 15 MB of heap while it is built).
const defaultDiskBatch = 1 << 17

// defaultDiskWorkers is how many segments of a base built on disk are built at once (each holds
// its batch's heap while it is built), at most GOMAXPROCS.
const defaultDiskWorkers = 4

// diskSegmentHook, when set (tests), is called as each segment of a base built on disk starts.
var diskSegmentHook func(i int)

// diskWorkers is how many segments compactOnDisk builds at once.
func (l *Linker) diskWorkers() int {
	w := l.tune.diskWorkers
	if w <= 0 {
		w = defaultDiskWorkers
	}
	return max(1, min(w, runtime.GOMAXPROCS(0)))
}

// compactOnDisk builds the base from every file now as Compact does, through files in
// l.tune.diskDir: the files in path order, cut into batches, each batch's segment built (as an
// overlay over nothing), written and mapped, then the segments merged into one snapshot file
// (writeUnion) that the base maps. The segments' files are removed. Up to diskWorkers segments
// are built at once (on jk's Java tree that took the first index's link 3.7-3.9 -> 2.3 s and a
// base rebuilt after a test compile's reports 4.2-4.5 -> 2.4-2.8 s; e2e/BENCH.md, "Branch
// tests-exact"), and written and loaded one at a time.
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
	// The batches, in path order: each segment holds an ascending range of files, which the
	// union reads in order (writeUnion).
	var batches [][]uint32
	var cur []uint32
	n := 0
	for _, p := range paths {
		fs := l.files[p]
		cur = append(cur, p)
		n += int(fs.nFacts + fs.nTypes + fs.nMembers)
		if n >= batch {
			batches, cur, n = append(batches, cur), nil, 0
		}
	}
	if len(cur) > 0 {
		batches = append(batches, cur)
	}
	segs := make([]*Graph, len(batches))
	tmps := make([]string, len(batches))
	for i := range batches {
		tmps[i] = filepath.Join(dir, fmt.Sprintf(".segment-%d-%d-%d.bin", l.id, l.epoch, i))
	}
	defer func() {
		for _, t := range tmps {
			os.Remove(t)
		}
	}()
	var loading sync.Mutex
	flush := func(rd *factReader, i int) error {
		if diskSegmentHook != nil {
			diskSegmentHook(i)
		}
		seg := l.segment(rd, nil, batches[i], nil, false)
		if err := rd.err; err != nil {
			return err
		}
		// One segment written and loaded at a time: loading reads every page of it (checksum),
		// so segments loaded at once would hold all of theirs. A segment is scratch, removed once
		// merged, so it is not synced: on a hosted runner's disk under a test suite's writes the
		// syncs of the half dozen segments of jk's Go tree sat on the first answer's path.
		loading.Lock()
		defer loading.Unlock()
		if err := writeSnapshotFile(tmps[i], seg, false); err != nil {
			return err
		}
		m, err := MapSnapshotFile(tmps[i])
		if err != nil {
			return err
		}
		segs[i] = m
		// The segment read its files' facts through the linker's tables: a frozen linker's are
		// mapped, and a whole build reads all of them.
		l.DropResident()
		return nil
	}
	// Segments over nothing read the linker and change nothing of it (segment): up to
	// diskWorkers of them are built at once, each through a fact reader of its own.
	workers := min(l.diskWorkers(), len(batches))
	errs := make([]error, workers)
	var next atomic.Int64
	var failed atomic.Bool
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rd := &factReader{}
			for !failed.Load() {
				i := int(next.Add(1) - 1)
				if i >= len(batches) {
					return
				}
				if err := flush(rd, i); err != nil {
					errs[w] = err
					failed.Store(true)
					return
				}
			}
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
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
	pace := newBudgetPacer(func() { l.unionDrops++; drop() })
	pace.every = l.tune.paceEvery
	err = writeUnion(bw, l.key, segs, stale, pace, drop)
	l.unionRead += pace.total
	if err == nil {
		err = bw.Flush()
	}
	if err == nil {
		err = syncFile(tmp)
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
	clear(l.orphans)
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
