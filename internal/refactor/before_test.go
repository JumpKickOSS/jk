package refactor

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/mcp/tools"
)

func problem(file string, line int, msg string) tools.Finding {
	return tools.Finding{File: file, Line: line, Error: true, Message: msg}
}

// The errors of two builds are compared by file and message: a line may move, a renamed name is the same
// one, and one more of the same is one more. A warning is none, and a build that names no error says nothing.
func TestAddedErrors(t *testing.T) {
	root := t.TempDir()
	at := func(p string) string { return filepath.Join(root, filepath.FromSlash(p)) }
	edits := map[string][]Edit{"a.x": {{Path: "a.x", Old: "Box", New: "Crate"}, {Path: "a.x", Old: "(a int)", New: "(b int)"}}}
	old := []tools.Finding{problem(at("bad/b.x"), 3, "undefined: gone"), problem("", 0, "no tool"), {File: at("w.x"), Line: 1, Message: "warned"}}
	for _, c := range []struct {
		name          string
		before, after []tools.Finding
		fresh         []string
		told          bool
	}{
		{"the same", old, old, nil, true},
		{"on another line, by a relative path", old, []tools.Finding{problem(at("bad/b.x"), 9, "undefined: gone")}, nil, true},
		{"one mended", old, old[:1], nil, true},
		{"one more", old, append(slices.Clone(old), problem(at("a.x"), 2, "undefined: Box")), []string{"undefined: Box"}, true},
		{"one more of the same", old, append(slices.Clone(old), problem(at("bad/b.x"), 4, "undefined: gone")), []string{"undefined: gone"}, true},
		{"the same in another file", old, []tools.Finding{problem(at("c.x"), 3, "undefined: gone")}, []string{"undefined: gone"}, true},
		{"one that names no file", old[:1], append(slices.Clone(old[:1]), problem("", 0, "no tool")), []string{"no tool"}, true},
		{"a new warning", old, append(slices.Clone(old), tools.Finding{File: at("a.x"), Line: 1, Message: "warned"}), nil, true},
		{"the name as it is now", []tools.Finding{problem(at("bad/b.x"), 3, "cannot use x (of type lib.Box)")},
			[]tools.Finding{problem(at("bad/b.x"), 3, "cannot use x (of type lib.Crate)")}, nil, true},
		{"a name that only begins so", []tools.Finding{problem(at("bad/b.x"), 3, "undefined: Boxes")},
			[]tools.Finding{problem(at("bad/b.x"), 3, "undefined: Crates")}, []string{"undefined: Crates"}, true},
		{"no error named before", nil, old, nil, false},
		{"no error named after", old, old[2:], nil, false},
	} {
		fresh, told := added(root, tools.Run{Findings: c.before}, tools.Run{Findings: c.after}, edits)
		var got []string
		for _, f := range fresh {
			got = append(got, f.Message)
		}
		if !slices.Equal(got, c.fresh) || told != c.told {
			t.Errorf("%s: added %q, told %v; want %q, %v", c.name, got, told, c.fresh, c.told)
		}
	}
}

// What a package that does not type-check does with a name is not known whole: where such a package is
// edited, or writes the name unbound, or uses one that does not type-check and writes it so. A bound use,
// a comment, another word and a package apart from it are.
func TestReadHalf(t *testing.T) {
	const foo, gone, other = "lang . . . lib/foo().", "lang . . . bad/gone().", "lang . . . bad/foo()."
	for _, c := range []struct {
		name          string
		bad, uses     string // the texts of bad/b.x, which does not type-check, and of uses/u.x, which does
		boundIn       string // the file in which foo is bound to another declaration
		paths         []string
		touched, want string
	}{
		{"apart", "gone\n", "x\n", "", []string{"lib/l.x"}, "", ""},
		{"edited", "gone\n", "x\n", "", []string{"bad/other.x"}, "bad/b.x", ""},
		{"written there", "gone\nfoo\n", "x\n", "", []string{"lib/l.x"}, "", "bad/b.x:2"},
		{"written by what uses it", "gone\n", "gone\nx foo\n", "", []string{"lib/l.x"}, "", "uses/u.x:2"},
		{"written by what does not", "gone\n", "x foo\n", "", []string{"lib/l.x"}, "", ""},
		{"another's", "gone\nfoo\n", "x\n", "bad/b.x", []string{"lib/l.x"}, "", ""},
		{"in a comment", "gone // foo\n/* foo\n foo */\n", "x\n", "", []string{"lib/l.x"}, "", ""},
		{"in a string", "gone \"a foo\"\n\"\\\"\" foo\n", "x\n", "", []string{"lib/l.x"}, "", "bad/b.x:2"},
		{"another word", "gone food afoo Foo\n", "x\n", "", []string{"lib/l.x"}, "", ""},
		{"files of another kind", "gone\nfoo\n", "x\n", "", []string{"lib/l.y"}, "", ""},
	} {
		tr := &tree{t: t, root: t.TempDir()}
		lib := tr.file("lib/l.x", "foo\n", graph.Exact)
		lib.Decls = []graph.Decl{{Symbol: foo, Kind: graph.KindFunction, Name: "foo", Span: span("foo\n", 1, "foo", 0)}}
		bad := tr.file("bad/b.x", c.bad, graph.Exact)
		bad.Files[0].Partial = true
		bad.Decls = []graph.Decl{{Symbol: gone, Kind: graph.KindFunction, Name: "gone", Span: span(c.bad, 1, "gone", 0)}}
		if c.boundIn != "" {
			bad.Decls = append(bad.Decls, graph.Decl{Symbol: other, Kind: graph.KindFunction, Name: "foo", Span: span(c.bad, 2, "foo", 0)})
		}
		tr.file("bad/other.x", "y\n", graph.Exact)
		uses := tr.file("uses/u.x", c.uses, graph.Exact)
		if strings.HasPrefix(c.uses, "gone") {
			uses.Refs = []graph.Ref{{To: gone, Rel: graph.RelCall, Grade: graph.Bound, Span: span(c.uses, 1, "gone", 0)}}
		}
		h := readHalf(graphsvc.View{Root: tr.root, Graph: tr.graph(), Members: []graphsvc.Member{{Dir: "."}}}, c.paths, []string{"foo"}, true)
		if h.touched != c.touched || strings.Join(h.uses, " ") != c.want {
			t.Errorf("%s: %+v, want %q and %q", c.name, h, c.touched, c.want)
		}
	}
}

// A failed build after the edits is judged by the build before them: what neither says is not kept.
func TestJudgedByTheErrorsAdded(t *testing.T) {
	tr := &tree{t: t, root: t.TempDir()}
	tr.file("lib/l.x", "foo\n", graph.Exact)
	tr.file("bad/b.x", "gone\n", graph.Exact).Files[0].Partial = true
	v := graphsvc.View{Root: tr.root, Graph: tr.graph(), Members: []graphsvc.Member{{Dir: "."}}}
	failed := func(n int64, fs ...tools.Finding) tools.Run {
		return tools.Run{BuildNumber: n, Status: "failed", Findings: fs}
	}
	gone, more := problem(filepath.Join(tr.root, "bad", "b.x"), 1, "undefined: gone"), problem(filepath.Join(tr.root, "lib", "l.x"), 1, "undefined: foo")
	for _, c := range []struct {
		name     string
		before   *standing
		scope    []string
		after    tools.Run
		path     string
		ok       bool
		unjudged bool
		says     string
		at       int
	}{
		{"nothing known of the tree before", nil, nil, failed(8, gone), "lib/l.x", false, true, "after the edits the build failed", 1},
		{"other members known", &standing{run: failed(7, gone), members: []string{"a"}}, []string{"b"}, failed(8, gone), "lib/l.x", false, true, "after the edits the build failed", 1},
		{"it built", &standing{run: tools.Run{Status: "succeeded"}}, nil, failed(8, more), "lib/l.x", false, false, "after the edits the build failed", 1},
		{"the same error", &standing{run: failed(7, gone)}, []string{"b"}, failed(8, gone), "lib/l.x", true, false,
			"the project did not build before the edits either (1 error, the first bad/b.x:1: undefined: gone), and build #8 after the edits has no error that it did not have", 0},
		{"one more", &standing{run: failed(7, gone)}, nil, failed(8, gone, more), "lib/l.x", false, false,
			"with 1 error it did not have before (build #7 failed already), the first lib/l.x:1: undefined: foo", 1},
		{"no error to compare", &standing{run: failed(7)}, nil, failed(8, more), "lib/l.x", false, false, "names no error to compare them by", 1},
		{"an edit in the package that does not type-check", &standing{run: failed(7, gone)}, nil, failed(8, gone), "bad/b.x", false, false,
			"bad/b.x does not type-check, so what its package does with the name is not known whole", 1},
		{"cancelled", &standing{run: failed(7, gone)}, nil, tools.Run{Status: "cancelled"}, "lib/l.x", false, false, "was cancelled before it finished", 0},
	} {
		e := New(Config{Journal: verdictJournal{}}).newCall()
		e.before = c.before
		pr := e.judged(context.Background(), check{v: v, what: "the edits", names: []string{"foo"}}, changed{paths: []string{c.path}}, buildScope{members: c.scope}, c.after)
		if pr.ok != c.ok || (pr.unjudged != nil) != c.unjudged || !strings.Contains(pr.checked+pr.fail.why, c.says) || len(pr.fail.at) != c.at {
			t.Errorf("%s: ok %v, unjudged %v, at %v, says %q", c.name, pr.ok, pr.unjudged, pr.fail.at, pr.checked+pr.fail.why)
		}
	}
}
