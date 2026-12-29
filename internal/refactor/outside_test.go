package refactor

import (
	"context"
	"maps"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/protocol"
)

// outsideGraphs is rebuilt with files the graph has no facts of: aside write a declaration and are
// compiled by nothing, unread are compiled and not read.
type outsideGraphs struct {
	*rebuilt
	aside, unread []string
	elsewhere     []graph.Place
	failed        map[string]string // once a build ran
}

func (g *outsideGraphs) Names(string, []string) []graph.Place { return g.elsewhere }
func (g *outsideGraphs) Paths([]string) []graph.Place         { return nil }

func (g *outsideGraphs) Settled(ctx context.Context, dir string) (graphsvc.View, error) {
	v, err := g.rebuilt.Settled(ctx, dir)
	var us []graph.UnreadFile
	for _, p := range g.unread {
		us = append(us, graph.UnreadFile{Path: p, Reason: "why not"})
	}
	v.Graph = v.Graph.WithUnread(us).WithAside(func([]string) []string { return g.aside }).WithElsewhere(g)
	if len(g.jobs.runs) > 1 {
		v.Failed = g.failed
	}
	return v, err
}

// TestProofSaysWhatWasNotRead: a rename, a delete and a change of parameters whose name a file jk
// did not read may write name that file and never say that nothing is left; and one whose type check
// could not run again is no proof.
func TestProofSaysWhatWasNotRead(t *testing.T) {
	const passFailed = "Nothing was kept: the build passed, but the type checker could not read . again (exit status 1)"
	for _, c := range everyRefactoring {
		closing, _ := map[string]string{"a rename": "Nothing is left", "a change of parameters": "Nothing is left", "a delete": "nothing in the workspace used it"}[c.name]
		if closing == "" {
			continue
		}
		for _, k := range []struct {
			name          string
			aside, unread []string
			elsewhere     []graph.Place
			failed        map[string]string
			want, not     string
			refused       bool
		}{
			{name: "all read", want: closing, not: "Not read"},
			{name: "aside", aside: []string{"testdata/a.x", "testdata/b.x"}, want: "Not read: testdata/a.x, testdata/b.x, which write the name; nothing a build compiles imports them", not: closing},
			{name: "unread", unread: []string{"gone.x", "gone.go"}, want: ", which may use it (why not)", not: closing},
			{name: "written elsewhere", elsewhere: []graph.Place{{File: "a.weave", Line: 2}, {File: "a.weave", Line: 5}}, want: "a.weave:2,5", not: closing, refused: c.name == "a delete"},
			{name: "pass failed", failed: map[string]string{".": "exit status 1\nmore"}, want: passFailed, refused: true},
		} {
			t.Run(c.name+"/"+k.name, func(t *testing.T) {
				fx := c.setup(t)
				jobs := &scriptedJobs{ran: []string{fx.ns + ":build"}}
				g := &outsideGraphs{rebuilt: &rebuilt{root: fx.root, rules: fx.rules, jobs: jobs, index: func(n int) *graph.Graph { return fx.index(n).graph() }},
					aside: k.aside, unread: k.unread, elsewhere: k.elsewhere, failed: maps.Clone(k.failed)}
				e := New(Config{Graphs: g, Jobs: jobs, Journal: scriptedJournal{jobs: jobs}, StateDir: t.TempDir()})
				fx.req.Dir = fx.root
				res, err := e.Refactor(context.Background(), fx.req)
				text := res.Text
				if err != nil {
					text = err.Error()
				}
				if (err != nil || res.IsError) != k.refused {
					t.Fatalf("refused %v, want %v:\n%s", !k.refused, k.refused, text)
				}
				if !strings.Contains(text, k.want) || k.not != "" && strings.Contains(text, k.not) {
					t.Errorf("want %q and not %q:\n%s", k.want, k.not, text)
				}
			})
		}
	}
}

// TestRenameOfWhatAssemblyNames: a declaration an assembly file names keeps its name, as no build of
// a library says that the file still names it.
func TestRenameOfWhatAssemblyNames(t *testing.T) {
	root := t.TempDir()
	const src = "package p\nclass A {\n  int run() { return 1; }\n  int use() { return run(); }\n}\n"
	writeFiles(t, root, map[string]string{"p/A.x": src})
	tr := renameTree(t, root)
	tr.frags[0].Refs = append(tr.frags[0].Refs, graph.Ref{To: tr.frags[0].Decls[1].Symbol, Rel: graph.RelMayUse, Context: graph.MayAsm, Span: graph.Span{Start: graph.Pos{Line: 3, Col: 7}, End: graph.Pos{Line: 3, Col: 7}}})
	_, err := planRename(tr.graph(), root, langRules, nil, "A.run", "walk", noneBuilt, callform.MCP)
	if err == nil || !strings.Contains(err.Error(), "an assembly file of its package names A.run() (p/A.x:3)") {
		t.Errorf("%v", err)
	}
}

// TestTestsHeld: only test files that use a function changed are said to be read again.
func TestTestsHeld(t *testing.T) {
	for want, uses := range map[string]map[string]int{
		"": {"a/a.go": 2, "a/b_test.go": 0}, ", 1 test file included": {"a/a.go": 1, "a/b_test.go": 1}, ", 2 test files included": {"a/b_test.go": 3, "a/c_test.go": 1},
	} {
		if got := (&sigPlan{uses: map[string]map[string]int{"f": uses}}).testsHeld(); got != want {
			t.Errorf("%v: %q, want %q", uses, got, want)
		}
	}
}

// TestSignatureProofSaysWhatItRead: the proof of a change of parameters says of tests only that the
// compiler read again the files that use the function, and one it no longer reads whole undoes it.
func TestSignatureProofSaysWhatItRead(t *testing.T) {
	for _, broken := range []bool{false, true} {
		root := t.TempDir()
		chainTreeAt(t, root, chInvSrc, chShopSrc, chTestSrc)
		rules := goRules("")
		rules.Schemes = []string{"go"}
		jobs := &scriptedJobs{ran: []string{"go:build"}}
		g := &rebuilt{root: root, rules: map[string]*protocol.RefactorRules{"go": rules}, jobs: jobs, index: func(n int) *graph.Graph {
			tr, _ := chainTreeAt(t, root, readTree(t, root, "inv/inv.go"), readTree(t, root, "shop/shop.go"), readTree(t, root, "shop/shop_test.go"))
			for _, f := range tr.frags {
				if n > 1 && broken && f.Files[0].Path == "shop/shop_test.go" {
					f.Files[0].Partial = true
				}
			}
			return tr.graph()
		}}
		e := New(Config{Graphs: g, Jobs: jobs, Journal: scriptedJournal{jobs: jobs}, StateDir: t.TempDir()})
		res, err := e.Refactor(context.Background(), tools.RefactorRequest{Dir: root, Op: "signature", Address: "inv.Inv.Reserve", Params: []string{"...", `reason string <- "auto"`}})
		text := res.Text
		if err != nil {
			text = err.Error()
		}
		want := "passed; the compiler finds inv.Inv.Reserve used at every site it was ("
		if broken {
			want = "Nothing was kept: the build passed, but the compiler reports problems in shop/shop_test.go, which it did not before the edit, so every file was restored"
		}
		if !strings.Contains(text, want) || strings.Contains(text, "compiled every package") {
			t.Errorf("broken %v: want %q:\n%s", broken, want, text)
		}
		if got := readTree(t, root, "inv/inv.go"); (got == chInvSrc) != broken {
			t.Errorf("broken %v: the file is\n%s", broken, got)
		}
	}
}
