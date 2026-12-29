package refactor

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
)

// named is a tree of one file a declaration, each declared on a line of its own in the file given.
func named(t *testing.T, decls ...graph.Decl) (*tree, *graph.Graph) {
	t.Helper()
	tr := &tree{t: t, root: t.TempDir()}
	byFile := map[string][]graph.Decl{}
	var files []string
	for _, d := range decls {
		f := d.Doc // the file, in a field the plans do not read
		if byFile[f] == nil {
			files = append(files, f)
		}
		d.Doc = ""
		byFile[f] = append(byFile[f], d)
	}
	for _, f := range files {
		body := ""
		for _, d := range byFile[f] {
			body += "static " + d.Name + "\n"
		}
		fr := tr.file(f, body, graph.Exact)
		for i, d := range byFile[f] {
			d.Span = span(body, i+1, d.Name, 0)
			d.Extent = graph.SpanOn(i+1, 1, len("static "+d.Name)+1)
			fr.Decls = append(fr.Decls, d)
		}
	}
	return tr, tr.graph()
}

func in(file, sym string, kind graph.DeclKind, name, parent string) graph.Decl {
	return graph.Decl{Symbol: sym, Kind: kind, Name: name, Parent: parent, Doc: file}
}

// A name edits the overloads of one scope and nothing else; one that several unrelated declarations
// have edits nothing, and every address the refusal lists is taken when it is given back, by each verb.
func TestAnAddressNamesOneDeclaration(t *testing.T) {
	const fn, method, field, typ, module = graph.KindFunction, graph.KindMethod, graph.KindField, graph.KindType, graph.KindModule
	for _, c := range []struct {
		name    string
		decls   []graph.Decl
		address string
		renames int      // the declarations a rename takes, 0 for a refusal
		lists   []string // the addresses it lists
	}{
		{"overloads of one type", []graph.Decl{in("A.x", "lang . . . p/A#", typ, "A", ""),
			in("A.x", "lang . . . p/A#f(int).", method, "f", "lang . . . p/A#"), in("A.x", "lang . . . p/A#f(String).", method, "f", "lang . . . p/A#")}, "f", 2, nil},
		{"methods of two types", []graph.Decl{in("A.x", "lang . . . p/A#", typ, "A", ""), in("B.x", "lang . . . p/B#", typ, "B", ""),
			in("A.x", "lang . . . p/A#f(int).", method, "f", "lang . . . p/A#"), in("A.x", "lang . . . p/A#f().", method, "f", "lang . . . p/A#"),
			in("B.x", "lang . . . p/B#f().", method, "f", "lang . . . p/B#")}, "f", 0, []string{"A.f", "B.f"}},
		{"types of one name in two packages, and their methods", []graph.Decl{in("p/A.x", "lang . . . p/A#", typ, "A", ""), in("q/A.x", "lang . . . q/A#", typ, "A", ""),
			in("p/A.x", "lang . . . p/A#f().", method, "f", "lang . . . p/A#"), in("q/A.x", "lang . . . q/A#f().", method, "f", "lang . . . q/A#")}, "A.f", 0, []string{"p.A.f", "q.A.f"}},
		{"the types themselves", []graph.Decl{in("p/A.x", "lang . . . p/A#", typ, "A", ""), in("q/A.x", "lang . . . q/A#", typ, "A", "")}, "A", 0, []string{"p.A", "q.A"}},
		{"functions of two packages", []graph.Decl{in("a/a.x", "lang gomod ex.com/m . `ex.com/m/a`/f().", fn, "f", ""), in("b/b.x", "lang gomod ex.com/m . `ex.com/m/b`/f().", fn, "f", "")},
			"f", 0, []string{"a.f", "b.f"}},
		{"functions of two files that are modules", []graph.Decl{in("src/a.x", "lang . . . `src/a`/f().", fn, "f", ""), in("src/a.test.x", "lang . . . `src/a.test`/f().", fn, "f", "")},
			"f", 0, []string{"a.test.f", "a.f"}},
		{"one module's path ending another's", []graph.Decl{in("src/a.x", "lang . . . `src/a`/f().", fn, "f", ""), in("lib/src/a.x", "lang . . . `lib/src/a`/f().", fn, "f", "")},
			"f", 0, []string{"lib/src/a.f", "src/a.f"}},
		{"top-level overloads of two files of one package, each its compiler's own class", []graph.Decl{in("A.x", "lang . . . p/", module, "p", ""),
			in("A.x", "lang . . . p/AKt#f(int).", method, "f", "lang . . . p/"), in("B.x", "lang . . . p/BKt#f(String).", method, "f", "lang . . . p/")}, "f", 2, nil},
		{"those, beside another package's", []graph.Decl{in("A.x", "lang . . . p/", module, "p", ""), in("C.x", "lang . . . q/", module, "q", ""),
			in("A.x", "lang . . . p/AKt#f(int).", method, "f", "lang . . . p/"), in("B.x", "lang . . . p/BKt#f(String).", method, "f", "lang . . . p/"),
			in("C.x", "lang . . . q/CKt#f().", method, "f", "lang . . . q/")}, "f", 0, []string{"AKt.f", "BKt.f", "CKt.f"}},
		{"in no package", []graph.Decl{in("A.x", "lang . . . AKt#f(int).", method, "f", ""), in("B.x", "lang . . . BKt#f(String).", method, "f", "")}, "f", 2, nil},
		{"one symbol declared twice: signatures, a merged declaration", []graph.Decl{in("a.x", "lang . . . `a`/f().", fn, "f", ""), in("a.x", "lang . . . `a`/f().", fn, "f", "")}, "f", 1, nil},
		{"a field and a method of its name", []graph.Decl{in("A.x", "lang . . . p/A#", typ, "A", ""),
			in("A.x", "lang . . . p/A#f().", method, "f", "lang . . . p/A#"), in("A.x", "lang . . . p/A#f.", field, "f", "lang . . . p/A#")}, "A.f", 0, []string{"A.f()", "lang . . . p/A#f."}},
	} {
		t.Run(c.name, func(t *testing.T) {
			tr, g := named(t, c.decls...)
			rename := func(a string) (int, error) {
				p, err := planRename(g, tr.root, langRules, nil, a, "renamed", noneBuilt, callform.MCP)
				if err != nil {
					return 0, err
				}
				return len(p.Renames), nil
			}
			n, err := rename(c.address)
			if n != c.renames || (err != nil) != (c.renames == 0) {
				t.Fatalf("renames %d (%v), want %d", n, err, c.renames)
			}
			if c.renames > 0 {
				return
			}
			if !strings.HasPrefix(err.Error(), "Nothing was edited: "+c.address+" names ") {
				t.Errorf("says %q", err)
			}
			if got := addressesIn(err); !slices.Equal(got, c.lists) {
				t.Errorf("lists %q, want %q", got, c.lists)
			}
			for verb, plan := range map[string]func(a string) error{
				"rename": func(a string) error { _, err := rename(a); return err },
				"delete": func(a string) error {
					_, err := planDelete(g, tr.root, langRules, nil, a, "", noneBuilt)
					return err
				},
				"signature": func(a string) error {
					_, err := resolveTarget(g, newPlanCache(tr.root), tr.root, a, map[string]bool{}, false, nil, callform.MCP)
					return err
				},
				"move": func(a string) error {
					_, err := planMove(g, tr.root, moveRules, nil, a, "Nowhere", noneBuilt)
					return err
				},
				"pull up": func(a string) error {
					_, err := planPullUp(g, tr.root, moveRules, a, "", noneBuilt)
					return err
				},
			} {
				err := plan(c.address)
				as := addressesIn(err)
				if verb == "rename" && len(as) == 0 {
					t.Errorf("%s of %s lists nothing: %v", verb, c.address, err)
				}
				for _, a := range as {
					if err := plan(a); err != nil && len(addressesIn(err)) > 0 {
						t.Errorf("%s says %s names one, then of it: %v", verb, a, err)
					}
				}
			}
			for _, a := range c.lists {
				if ns, _ := query.Resolve(g, a); len(ns) == 0 {
					t.Errorf("usages finds no %s", a)
				}
			}
		})
	}
}

// addressesIn are the addresses a refusal gives.
func addressesIn(err error) []string {
	if err == nil {
		return nil
	}
	var out []string
	for _, m := range regexp.MustCompile(`(?m)^  (.+)  \S+:\d+$`).FindAllStringSubmatch(err.Error(), -1) {
		out = append(out, m[1])
	}
	return out
}

// A delete never takes a function of the name in another package or file, whose parent is no
// declaration either.
func TestDeleteOfANameOfTwoPackages(t *testing.T) {
	tr, g := named(t, in("a/a.x", "lang . . . a/f().", graph.KindFunction, "f", ""), in("b/b.x", "lang . . . b/f().", graph.KindFunction, "f", ""))
	if d, err := planDelete(g, tr.root, langRules, nil, "f", "", noneBuilt); err == nil {
		t.Errorf("deletes %v", d.Symbols)
	}
	d, err := planDelete(g, tr.root, langRules, nil, "a.f", "", noneBuilt)
	if err != nil || len(d.Symbols) != 1 {
		t.Errorf("a.f: %v %v", d, err)
	}
}

// A common name's refusal lists some of its declarations and says that there are more.
func TestAnAddressOfMany(t *testing.T) {
	var ds []graph.Decl
	for i := range 40 {
		ds = append(ds, in(fmt.Sprintf("p%d/a.x", i), fmt.Sprintf("lang . . . p%d/f().", i), graph.KindFunction, "f", ""))
	}
	tr, g := named(t, ds...)
	_, err := planRename(g, tr.root, langRules, nil, "f", "x", noneBuilt, callform.MCP)
	if n := len(addressesIn(err)); n != maxAddresses || !strings.Contains(err.Error(), "names more than one declaration") || !strings.HasSuffix(err.Error(), "\n  and more") {
		t.Errorf("%d listed: %v", n, err)
	}
}
