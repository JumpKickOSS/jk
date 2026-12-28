package graphsvc

import (
	"bytes"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/textuse"
)

// Files outside the walk. The walk leaves out the directories a pack names (the go command's
// testdata) and what the project's ignore files name, yet a compile may read a file there: a test
// imports a package below testdata, a generated test file is ignored. A pack says so by covering
// the file, unasked, with facts. It is then a file of the graph like any other (asked about,
// answered from, edited) for as long as the pack's answers give it facts, and so is every file of
// its kind beside it in a directory only the pack's name kept out: one written there later belongs
// to the same package. fileRec.Outside marks them, kept with the table.

// addOutside adds to all, a walk's files, those outside the walk that stay in the graph, and
// unmarks the ones the walk now finds. Caller holds st.mu.
func (st *wsState) addOutside(all map[string]entry) {
	add := func(p string) bool {
		full := filepath.Join(st.root, filepath.FromSlash(p))
		info, err := os.Lstat(full)
		if err != nil || !info.Mode().IsRegular() || info.Size() > MaxFileBytes {
			return false // gone, or no longer a file to read: what it is instead, the next pass says
		}
		all[p] = entryOf(full, info)
		return true
	}
	kinds := map[string][]string{} // by directory, the extensions read there
	for p, rec := range st.files {
		if !rec.Outside {
			continue
		}
		if _, walked := all[p]; walked {
			rec.Outside = false
			continue
		}
		if d, x := path.Dir(p), path.Ext(p); add(p) && !st.ign.Ignored(p) && !slices.Contains(kinds[d], x) {
			kinds[d] = append(kinds[d], x)
		}
	}
	for d, exts := range kinds {
		ents, err := os.ReadDir(filepath.Join(st.root, filepath.FromSlash(d)))
		if err != nil {
			continue // its files are read again, and say so
		}
		for _, e := range ents {
			p := path.Join(d, e.Name())
			if _, ok := all[p]; !ok && !e.IsDir() && slices.Contains(exts, path.Ext(p)) && !st.ign.Ignored(p) {
				add(p)
			}
		}
	}
}

// takeOutside tracks the files that parts, member dir's exact answer by path, gives facts of and the
// walk left out, their own facts read now, and returns their paths. Caller holds st.mu, the linker
// ensured.
func (st *wsState) takeOutside(dir string, parts map[string]*graph.Fragment, now time.Time) []string {
	var jobs []job
	for p, part := range parts {
		if st.files[p] != nil || noFacts(part) || st.ws.exactMemberOf(p) != dir || len(st.reg.For(p)) == 0 {
			continue
		}
		full := filepath.Join(st.root, filepath.FromSlash(p))
		if info, err := os.Lstat(full); err == nil && info.Mode().IsRegular() && info.Size() <= MaxFileBytes {
			jobs = append(jobs, job{path: p, e: entryOf(full, info)})
		}
	}
	var took []string
	slices.SortFunc(jobs, func(a, b job) int { return strings.Compare(a.path, b.path) })
	// The service closing ends it early: what was not taken is counted as unread.
	_ = st.stream(st.svc.ctx, jobs, func(r result) {
		if st.applyRead(r, now, true, map[string]bool{}); st.files[r.path] != nil {
			st.files[r.path].Outside = true
			took = append(took, r.path)
		}
	})
	return took
}

// dropOutside lets go of the files outside the walk among files, a member's asked of pack, that its
// whole answer gives no facts of, in a directory where it gives none facts: nothing compiles them
// any more. It reports whether any was. Caller holds st.mu.
func (st *wsState) dropOutside(files []string, pack string) bool {
	facts := map[string]bool{} // by directory
	var out []string
	for _, p := range files {
		rec := st.files[p]
		if rec == nil || !rec.Outside {
			continue
		}
		if slices.ContainsFunc(rec.Exact, func(r fragRef) bool { return r.Pack == pack && !r.NoFacts }) {
			facts[path.Dir(p)] = true
		} else {
			out = append(out, p)
		}
	}
	dropped := false
	for _, p := range out {
		if !facts[path.Dir(p)] || st.ign.Ignored(p) {
			st.removeFile(p)
			dropped = true
		}
	}
	return dropped
}

// noFacts reports whether f covers its files and says nothing of them.
func noFacts(f *graph.Fragment) bool {
	return len(f.Decls)+len(f.Refs)+len(f.Mentions)+len(f.Anchors) == 0
}

// written is a declaration as a file that uses it must write it: its name, and the package manager's
// package it is in (graph.Symbol.Package), without which no file outside that package reaches it.
type written struct{ Name, Package string }

// writtenAs are the declarations ids as another package's file writes them.
func writtenAs(ids []string) []written {
	var out []written
	for _, id := range ids {
		sym, err := graph.ParseSymbol(id)
		if err != nil || len(sym.Descriptors) == 0 {
			continue
		}
		w := written{sym.Descriptors[len(sym.Descriptors)-1].Name, sym.Package}
		if w.Name != "" && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}

// aside are the source files below dirs (st.asideDirs) that write one of the declarations ids and
// that the graph does not hold (has): nothing a build compiles imports them, so no answer rests on
// them and no build says what a change does to them. Workspace-relative, sorted.
func aside(root string, dirs []string, reg *graph.Registry, has func(p string) bool, ids []string) []string {
	want := writtenAs(ids)
	if len(want) == 0 || len(dirs) == 0 {
		return nil
	}
	// One depth at a time, on every core: a question waits for it.
	var paths []string
	for len(dirs) > 0 {
		files, below := make([][]string, len(dirs)), make([][]string, len(dirs))
		forEachOnCores(len(dirs), func(i int) {
			ents, _ := os.ReadDir(filepath.Join(root, filepath.FromSlash(dirs[i]))) // one that cannot be read is compiled by nothing
			for _, e := range ents {
				p := path.Join(dirs[i], e.Name())
				if e.IsDir() {
					below[i] = append(below[i], p)
				} else if e.Type().IsRegular() && slices.ContainsFunc(reg.For(p), readsCode) && !has(p) {
					files[i] = append(files[i], p)
				}
			}
		})
		paths = append(paths, slices.Concat(files...)...)
		dirs = slices.Concat(below...)
	}
	hit := make([]bool, len(paths))
	forEachOnCores(len(paths), func(i int) {
		b := textuse.Read(root, paths[i])
		hit[i] = slices.ContainsFunc(want, func(w written) bool { return bytes.Contains(b, []byte(w.Package)) && writes(b, w.Name) })
	})
	var out []string
	for i, p := range paths {
		if hit[i] {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

// writes reports whether b holds name as a word.
func writes(b []byte, name string) bool {
	for off := 0; ; {
		i := bytes.Index(b[off:], []byte(name))
		if i < 0 {
			return false
		}
		s, e := off+i, off+i+len(name)
		if (s == 0 || !textuse.NameByte(b[s-1])) && (e == len(b) || !textuse.NameByte(b[e])) {
			return true
		}
		off = e
	}
}

// Ignored reports whether the project's ignore files name workspace file p.
func (v View) Ignored(p string) bool {
	if v.st == nil {
		return false
	}
	v.st.mu.Lock()
	defer v.st.mu.Unlock()
	return v.st.ign.Ignored(p)
}
