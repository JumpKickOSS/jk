package graphsvc

import (
	"slices"

	"jumpkick.build/jk/internal/graph"
)

// compiledOnly is the extractor of the sources a pack compiles that no syntactic tier reads
// (Workspace.Unextracted): it reads only the file's digest, so that the file is tracked and the
// exact facts a compile reports for it (reports.go) can be laid on it. Until they are, and
// whenever they are not for its current content, answers count it as unread (unextractedOf).
type compiledOnly struct{}

func (compiledOnly) Name() string     { return "compiled-only" }
func (compiledOnly) Version() string  { return "1" }
func (compiledOnly) Tier() graph.Tier { return graph.Syntactic }
func (compiledOnly) Extract(p string, src []byte) (*graph.Fragment, error) {
	return &graph.Fragment{Unit: p, Tier: graph.Syntactic, Extractor: "compiled-only", Version: "1",
		Files: []graph.File{{Path: p, Digest: graph.Digest(src), Kind: "code"}}}, nil
}

// compiledOnlySuffixes is every suffix a pack of w names unextracted, sorted.
func compiledOnlySuffixes(w Workspace) []string {
	var sfx []string
	for _, u := range w.Unextracted {
		for _, s := range u.Suffixes {
			if s != "" && !slices.Contains(sfx, s) {
				sfx = append(sfx, s)
			}
		}
	}
	slices.Sort(sfx)
	return sfx
}

// registerCompiledOnly registers compiledOnly for every suffix in sfx (compiledOnlySuffixes): the
// refresh and its parse helper register the same.
func registerCompiledOnly(r *graph.Registry, sfx []string) error {
	if len(sfx) == 0 {
		return nil
	}
	rules := make([]graph.Rule, 0, len(sfx))
	for _, s := range sfx {
		rules = append(rules, graph.Rule{Glob: "*" + s})
	}
	return r.Register(compiledOnly{}, rules...)
}

// readFor reports whether file p has facts an answer can rest on: an extractor that reads it
// (not only its digest), or exact facts for its current content.
func (st *wsState) readFor(p string) bool {
	if st.readsCode(p) {
		return true
	}
	f := st.files[p]
	return f != nil && slices.ContainsFunc(f.Exact, func(r fragRef) bool { return r.Digest == f.Digest })
}

// isCompiledOnly reports whether x is the compiled-only extractor.
func isCompiledOnly(x graph.Extractor) bool {
	_, ok := x.(compiledOnly)
	return ok
}

// readsCode reports whether an extractor of code reads file p (not only its digest): one of the
// syntactic tier. A file format's extractor (the outline tier) reads no code: a file only it
// would read does not count against an answer about code.
func (st *wsState) readsCode(p string) bool {
	return slices.ContainsFunc(st.reg.For(p), func(x graph.Extractor) bool {
		_, only := x.(compiledOnly)
		return !only && x.Tier() == graph.Syntactic
	})
}
