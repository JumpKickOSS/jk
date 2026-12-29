package graphsvc

import (
	"slices"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/textuse"
)

// embedding is the files of a workspace that hold code of a pack's language and that no extractor
// reads for it, as the last walk found them (graph.Elsewhere). Their text is read when a question
// asks: a few files, where the graph holds no fact of them.
type embedding struct {
	root  string
	files []embeddedFile
}

type embeddedFile struct {
	path    string
	schemes []string
}

// embedding is nil when no file holds such code. Caller holds st.mu.
func (st *wsState) embedding() *embedding {
	var out []embeddedFile
	for p, s := range st.sniffed {
		if s.embeds == 0 {
			continue
		}
		f := embeddedFile{path: p}
		for i, e := range st.embedders {
			if s.embeds&(1<<i) != 0 {
				f.schemes = append(f.schemes, e.schemes...)
			}
		}
		out = append(out, f)
	}
	if len(out) == 0 {
		return nil
	}
	return &embedding{st.root, out}
}

// Names is graph.Elsewhere's.
func (e *embedding) Names(scheme string, names []string) []graph.Place {
	files := slices.DeleteFunc(slices.Clone(e.files), func(f embeddedFile) bool { return !slices.Contains(f.schemes, scheme) })
	return (&embedding{e.root, files}).places(func(f embeddedFile, b []byte) []int { return textuse.EmbeddedNames(f.path, b, names) })
}

// Paths is graph.Elsewhere's.
func (e *embedding) Paths(files []string) []graph.Place {
	return e.places(func(f embeddedFile, b []byte) []int { return textuse.EmbeddedPaths(f.path, b, files) })
}

func (e *embedding) places(in func(f embeddedFile, b []byte) []int) []graph.Place {
	got := make([][]int, len(e.files))
	forEachOnCores(len(e.files), func(i int) {
		if b := textuse.Read(e.root, e.files[i].path); b != nil {
			got[i] = in(e.files[i], b)
		}
	})
	var out []graph.Place
	for i, ls := range got {
		for _, l := range ls {
			out = append(out, graph.Place{File: e.files[i].path, Line: l})
		}
	}
	return out
}
