package graphsvc

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
)

// The word search a question in plain words reads (query.Search) is built from a base graph once
// per contents and kept beside the snapshot it was read from, search-<the snapshot's checksum>.bin
// ([query.WriteSearch]), so the first question after a restart reads it back instead of walking
// the graph. An overlaid graph's search lays what its overlay changed over its base's, so an edit
// costs its own files. Nothing is built for a workspace no question asks in words.

// searchMemo marks a base whose search has been read back or built ([graph.Graph.Memo]).
const searchMemo = "graphsvc.search"

func searchName(sum uint32) string { return fmt.Sprintf("search-%08x.bin", sum) }

// Search is the word search over the view's graph ([query.SearchOf]): its base's index read from
// beside the workspace's snapshot when one is kept there, else built and written there for the
// next process.
func (v View) Search() *query.Search {
	if v.st != nil {
		v.st.keepSearch(v.Graph)
	}
	return query.SearchOf(v.Graph)
}

// keepSearch makes the search index of g's base, a snapshot of this workspace, read from its
// file, or builds it and writes the file on another goroutine; once per base contents.
func (st *wsState) keepSearch(g *graph.Graph) {
	base, _ := g.Base()
	sum, ok := base.BaseSum()
	if !ok || st.dir == "" {
		return
	}
	base.Memo(searchMemo, func() any {
		p := filepath.Join(st.dir, searchName(sum))
		if err := readSearch(p, base); err == nil {
			st.searchReads.Add(1)
			return true
		} else if !errors.Is(err, fs.ErrNotExist) {
			st.svc.log.Info("graph: search index unreadable; building it again", "path", p, "err", err)
		}
		query.SearchOf(base)
		st.searchBuilds.Add(1)
		st.inFlight.Add(1)
		if !st.svc.goBackground(func() {
			defer st.inFlight.Add(-1)
			st.writeSearch(base, sum)
		}) {
			st.inFlight.Add(-1)
		}
		return true
	})
}

// readSearch makes the search index in the file at p base's.
func readSearch(p string, base *graph.Graph) error {
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	return query.ReadSearch(f, info.Size(), base)
}

// writeSearch writes base's search index beside its snapshot, unless that is no longer the
// snapshot on disk (commit removes the files of every other).
func (st *wsState) writeSearch(base *graph.Graph, sum uint32) {
	st.pmu.Lock()
	defer st.pmu.Unlock()
	if st.snapshot == "" || st.baseSum != sum {
		return
	}
	tmp, err := os.CreateTemp(st.dir, ".search-*.tmp")
	if err != nil {
		st.svc.log.Warn("graph: search index", "err", err)
		return
	}
	defer os.Remove(tmp.Name())
	err = query.WriteSearch(tmp, base)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), filepath.Join(st.dir, searchName(sum)))
	}
	if err != nil {
		st.svc.log.Warn("graph: search index", "err", err)
	}
}

// removeOtherSearches removes the search index files of every snapshot but the one on disk.
// Caller holds st.pmu.
func (st *wsState) removeOtherSearches() {
	keep := searchName(st.baseSum)
	olds, _ := filepath.Glob(filepath.Join(st.dir, "search-*.bin"))
	for _, o := range olds {
		if filepath.Base(o) != keep {
			os.Remove(o)
		}
	}
}
