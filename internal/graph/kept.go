package graph

import (
	"strings"
)

// keptIDs maps the ids the syntactic fragments syn give the declarations of the file at ps to
// the ids its stale exact fragments (read from an earlier content of the file) gave the same
// declarations, where the two differ (an exact tier that tells overloads apart by signature, a
// syntactic one by source order). Other files' exact facts name the file's declarations by
// those ids: with them kept, a use in an unchanged file of a declaration that still exists stays
// a compiler fact while the edited file waits for its next exact pass, instead of pointing at a
// symbol nothing declares. Only the declarations' ids are taken from the stale facts; every
// fact of the file itself stays syntactic.
//
// Two declarations are the same when they have the same parent (after this mapping), kind and
// name, and either the same one-line signature or are the only ones left of that parent, kind
// and name on both sides. A declaration the edit added, removed or made ambiguous keeps its
// syntactic id.
func keptIDs(ps string, syn, stale []*Fragment) map[string]string {
	if len(stale) == 0 || len(syn) == 0 {
		return nil
	}
	type key struct{ parent, kind, name string }
	exact := map[key][]*Decl{}
	exSyms := map[string]bool{}
	for _, f := range stale {
		i := fileIndex(f, ps)
		if i < 0 {
			continue
		}
		for j := range f.Decls {
			d := &f.Decls[j]
			if d.File != i || strings.HasPrefix(d.Symbol, "local ") {
				continue
			}
			exSyms[d.Symbol] = true
			k := key{d.Parent, string(d.Kind), leafOf(d)}
			exact[k] = append(exact[k], d)
		}
	}
	if len(exSyms) == 0 {
		return nil
	}
	var decls []*Decl
	own := map[string]int{} // syntactic symbol -> index in decls
	for _, f := range syn {
		i := fileIndex(f, ps)
		for j := range f.Decls {
			d := &f.Decls[j]
			if d.File != i || strings.HasPrefix(d.Symbol, "local ") {
				continue
			}
			if _, dup := own[d.Symbol]; !dup {
				own[d.Symbol] = len(decls)
				decls = append(decls, d)
			}
		}
	}
	// Depth in the file's own containment, so a parent is matched before its members.
	depth := make([]int, len(decls))
	for i, d := range decls {
		n, p := 0, d.Parent
		for p != "" && n < 64 {
			j, ok := own[p]
			if !ok {
				break
			}
			n++
			p = decls[j].Parent
		}
		depth[i] = n
	}
	maxDepth := 0
	for _, n := range depth {
		maxDepth = max(maxDepth, n)
	}
	remap := map[string]string{}
	taken := map[*Decl]bool{}
	re := func(s string) string {
		if t, ok := remap[s]; ok {
			return t
		}
		return s
	}
	for level := 0; level <= maxDepth; level++ {
		groups := map[key][]*Decl{}
		var order []key
		for i, d := range decls {
			if depth[i] != level {
				continue
			}
			if exSyms[d.Symbol] {
				// The same id on both tiers: nothing to map. Mark the exact one taken.
				for _, e := range exact[key{d.Parent, string(d.Kind), leafOf(d)}] {
					if e.Symbol == d.Symbol {
						taken[e] = true
					}
				}
				continue
			}
			k := key{re(d.Parent), string(d.Kind), leafOf(d)}
			if _, ok := groups[k]; !ok {
				order = append(order, k)
			}
			groups[k] = append(groups[k], d)
		}
		for _, k := range order {
			var left []*Decl
			for _, e := range exact[k] {
				if !taken[e] {
					left = append(left, e)
				}
			}
			var unpaired []*Decl
			for _, s := range groups[k] {
				sig := oneLine(s.Signature)
				var hit *Decl
				n := 0
				for _, e := range left {
					if !taken[e] && sig != "" && oneLine(e.Signature) == sig {
						hit, n = e, n+1
					}
				}
				if n == 1 {
					taken[hit] = true
					remap[s.Symbol] = hit.Symbol
					continue
				}
				unpaired = append(unpaired, s)
			}
			var rest []*Decl
			for _, e := range left {
				if !taken[e] {
					rest = append(rest, e)
				}
			}
			if len(unpaired) == 1 && len(rest) == 1 {
				taken[rest[0]] = true
				remap[unpaired[0].Symbol] = rest[0].Symbol
			}
		}
	}
	// An id the edited file's syntactic facts give another declaration is not taken over.
	for s, t := range remap {
		if _, ok := own[t]; ok {
			if _, moved := remap[t]; !moved {
				delete(remap, s)
			}
		}
	}
	return remap
}

// leafOf is the name a declaration's symbol ends in (constructors share one), else its name.
func leafOf(d *Decl) string {
	if s, err := ParseSymbol(d.Symbol); err == nil {
		if n := s.Name(); n != "" {
			return n
		}
	}
	return d.Name
}

// oneLine is a signature as both tiers can write it: whitespace runs collapsed, no trailing
// semicolon, at most the first 200 bytes (a tier may cut a long one shorter than another).
func oneLine(s string) string {
	s = strings.TrimSpace(strings.TrimRight(strings.Join(strings.Fields(s), " "), "; "))
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// keepStaleDecls declares, for a file whose parse stopped early, every declaration its stale
// exact fragments gave it that the partial syntactic facts do not (ids after keptIDs' remap re):
// what the parse did not reach is unknown, not removed, and other files' exact facts still name
// it, so their uses stay in answers instead of pointing at a symbol nothing declares (an edit
// answered with --no-fresh while a loaded machine cut the edited file's parse: 0 sites). The
// declarations keep the stale fragment's ids, kinds, names and signatures but no span or extent:
// their lines are the old content's. The file stays partial, so no answer over it is complete.
// It reports whether it declared any.
func (c *compactor) keepStaleDecls(syn, stale []*Fragment, re func(string) string) bool {
	if len(stale) == 0 {
		return false
	}
	declared := map[string]bool{}
	for _, f := range syn {
		i := fileIndex(f, c.path)
		for _, d := range f.Decls {
			if d.File == i {
				declared[re(d.Symbol)] = true
			}
		}
	}
	kept := false
	for _, f := range stale {
		i := fileIndex(f, c.path)
		if i < 0 {
			continue
		}
		for _, d := range f.Decls {
			if d.File != i || declared[d.Symbol] || strings.HasPrefix(d.Symbol, "local ") {
				continue
			}
			declared[d.Symbol] = true
			d.Span, d.Extent = Span{}, Span{}
			c.decl(d, Exact)
			kept = true
		}
	}
	return kept
}
