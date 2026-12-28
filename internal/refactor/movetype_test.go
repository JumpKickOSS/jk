package refactor

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/protocol"
)

// typeMoveGraphs is the graph service as a type move asks it: a view of one exact type, its
// owner, and the pack's answer.
type typeMoveGraphs struct {
	root  string
	g     *graph.Graph
	rules *protocol.RefactorRules
	res   protocol.ExtractResult
	asked *protocol.TypeMove
	after func() *graph.Graph // when set, the facts of the tree as it is once moved, nil before
}

func (g *typeMoveGraphs) Settled(context.Context, string) (graphsvc.View, error) {
	now := g.g
	if g.after != nil {
		if a := g.after(); a != nil {
			now = a
		}
	}
	rules := map[string]*protocol.RefactorRules{"lang": g.rules}
	return graphsvc.View{Graph: now, Root: g.root, Members: oneMember(rules), Refactor: rules}, nil
}

func (g *typeMoveGraphs) OwnerOf(_ context.Context, _ string, p string) (graphsvc.FileOwner, error) {
	return graphsvc.FileOwner{Root: g.root, Member: ".", Pack: "lang", Rules: g.rules, Members: []graphsvc.Member{{Dir: "."}}}, nil
}

func (g *typeMoveGraphs) Files(_ context.Context, _ string) (string, []graphsvc.Member, []string, error) {
	var paths []string
	err := filepath.WalkDir(g.root, func(p string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			r, _ := filepath.Rel(g.root, p)
			paths = append(paths, filepath.ToSlash(r))
		}
		return err
	})
	return g.root, []graphsvc.Member{{Dir: "."}}, paths, err
}

func (g *typeMoveGraphs) MoveTypeEdits(_ context.Context, _, member, pack string, mv protocol.TypeMove) (protocol.ExtractResult, error) {
	g.asked = &mv
	return g.res, nil
}

// A rename of a type to a qualified name moves it through its pack where the pack's rules say it
// moves types: the pack's edits, moves, new files and deletions are written and proven by a
// build; a failed build restores every file, the ones written new removed and the deleted ones
// back; the pack's refusal is the answer; a pack that does not move types refuses as before.
func TestMoveType(t *testing.T) {
	const sqID = "lang . . . p/Sq#"
	files := map[string]string{
		"p/Sq.x":   "package p\nclass Sq {}\n",
		"p/Use.x":  "package p\nclass Use { Sq s; }\n",
		"p/Gone.x": "package p\n",
		"app.conf": "impl = p.Sq\nother = p.Square, x.p.Sq\n",
	}
	answer := protocol.ExtractResult{
		Edits:   []protocol.SpanEdit{{Path: "p/Use.x", Line: 2, Col: 13, EndLine: 2, EndCol: 15, Old: "Sq", New: "q.Sq"}, {Path: "p/Sq.x", Line: 1, Col: 9, EndLine: 1, EndCol: 10, Old: "p", New: "q"}},
		Moves:   []protocol.PathMove{{From: "p/Sq.x", To: "q/Sq.x"}},
		Creates: []protocol.NewFile{{Path: "q/doc.x", Text: "package q\n"}},
		Deletes: []string{"p/Gone.x"},
		Notes:   []string{"With it: nothing else."},
	}
	moves := &protocol.RefactorRules{Schemes: []string{"lang"}, Identifier: `[A-Za-z_][A-Za-z0-9_]*`, TypeMoves: true}
	for _, c := range []struct {
		name   string
		rules  *protocol.RefactorRules
		res    protocol.ExtractResult
		builds []testRun
		want   []string
		after  map[string]string // "" for gone
		isErr  bool
	}{
		{"moved and proven", moves, answer, []testRun{{status: "succeeded"}, {status: "succeeded"}},
			[]string{"Moved p.Sq to q.Sq: 2 edits, 4 files changed.", "With it: nothing else.", "  q/Sq.x:1  package q", "  q/Sq.x (from p/Sq.x)", "  p/Use.x:2  class Use { q.Sq s; }", "  q/doc.x (new)", "  p/Gone.x (deleted: nothing left in it)", "Checked by JumpKick: build #8 of the workspace root passed; check steps not run: vet ("},
			map[string]string{"p/Sq.x": "", "q/Sq.x": "package q\nclass Sq {}\n", "p/Use.x": "package p\nclass Use { q.Sq s; }\n", "q/doc.x": "package q\n", "p/Gone.x": ""}, false},
		{"the name's mentions listed", moves, withSpellings(answer), []testRun{{status: "succeeded"}, {status: "succeeded"}},
			[]string{"Mentions of the old name, not edited (1):", "  c1 text app.conf:1  impl = p.Sq", "Not done: the mentions of the old name listed above", `also="c1,c2"`},
			map[string]string{"q/Sq.x": "package q\nclass Sq {}\n", "app.conf": files["app.conf"]}, false},
		{"the build fails: restored", moves, answer, []testRun{{status: "succeeded"}, {status: "failed"}, {status: "succeeded"}},
			[]string{"Nothing was kept: after the move the build failed, so every file was restored."},
			map[string]string{"p/Sq.x": files["p/Sq.x"], "q/Sq.x": "", "p/Use.x": files["p/Use.x"], "q/doc.x": "", "p/Gone.x": files["p/Gone.x"]}, true},
		{"the pack refuses", moves, protocol.ExtractResult{Diagnostics: []protocol.Diagnostic{{Severity: protocol.SeverityError, Message: "the move would make an import cycle: q → p → q.\nTry: move it elsewhere."}}}, nil,
			[]string{"Nothing was moved: the move would make an import cycle: q → p → q.\nTry: move it elsewhere."}, map[string]string{"p/Sq.x": files["p/Sq.x"]}, true},
		{"a pack that does not move types", &protocol.RefactorRules{Schemes: []string{"lang"}, Identifier: `[A-Za-z_][A-Za-z0-9_]*`}, answer, nil,
			[]string{"moving p.Sq to another package is not in jkd yet"}, map[string]string{"p/Sq.x": files["p/Sq.x"]}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			tr := &tree{t: t, root: t.TempDir()}
			for p, s := range files {
				f := tr.file(p, s, graph.Exact)
				if p == "p/Sq.x" {
					f.Decls = []graph.Decl{{Symbol: sqID, Kind: graph.KindType, Name: "Sq", Span: span(s, 2, "Sq", 0)}}
				}
			}
			g := &typeMoveGraphs{root: tr.root, g: tr.graph(), rules: c.rules, res: c.res}
			// Its build ran the pack's build, not its check: the proof says so.
			jobs := &scriptedJobs{script: c.builds, ran: []string{"lang:build"}}
			e := New(Config{Graphs: g, Jobs: jobs, Journal: scriptedJournal{jobs: jobs}, StateDir: t.TempDir(),
				CheckSteps: func(string) map[string]string { return map[string]string{"lang:vet": "vet", "other:fmt": "format"} }})
			res, err := e.Refactor(context.Background(), tools.RefactorRequest{Op: "rename", Dir: tr.root, Address: "p.Sq", To: "q.Sq"})
			if err != nil {
				t.Fatal(err)
			}
			if res.IsError != c.isErr {
				t.Fatalf("IsError %v:\n%s", res.IsError, res.Text)
			}
			for _, w := range c.want {
				if !strings.Contains(res.Text, w) {
					t.Errorf("answer lacks %q:\n%s", w, res.Text)
				}
			}
			if c.name == "moved and proven" && (g.asked == nil || g.asked.Symbol != sqID || g.asked.File != "p/Sq.x" || g.asked.To != "q.Sq") {
				t.Errorf("asked %+v", g.asked)
			}
			if c.name == "the name's mentions listed" {
				// Applied with also: the line spells the new name, proven by a build.
				jobs.script = append(jobs.script, testRun{status: "succeeded"})
				res, err := e.Refactor(context.Background(), tools.RefactorRequest{Op: "rename", Dir: tr.root, Address: "p.Sq", To: "q.Sq", Also: "c1"})
				if err != nil || res.IsError || !strings.Contains(res.Text, "Applied c1") || !strings.Contains(res.Text, "passed; check steps not run: vet") {
					t.Fatalf("also: %v\n%s", err, res.Text)
				}
				c.after["app.conf"] = "impl = q.Sq\nother = p.Square, x.p.Sq\n"
			}
			for p, want := range c.after {
				b, err := os.ReadFile(filepath.Join(tr.root, filepath.FromSlash(p)))
				switch {
				case want == "" && err == nil:
					t.Errorf("%s is still there", p)
				case want != "" && string(b) != want:
					t.Errorf("%s reads %q, want %q", p, b, want)
				}
			}
		})
	}
}

func withSpellings(r protocol.ExtractResult) protocol.ExtractResult {
	r.Spellings = []protocol.Spelling{{Old: "p.Sq", New: "q.Sq"}}
	return r
}

// The spellings of a moved name left in a file: at a name's boundaries, a nested name's and a
// member's included, none within a longer name or a new spelling.
func TestNameMentionsIn(t *testing.T) {
	sp := []protocol.Spelling{{Old: "a.b.Sq", New: "a.b.c.Sq"}, {Old: "a/b/Sq", New: "a/b/c/Sq"}}
	for _, c := range []struct {
		text string
		want []string // the lines, in order
	}{
		{"x = a.b.Sq\n", []string{"1:5 a.b.Sq"}},
		{"Class.forName(\"a.b.Sq$Inner\")\n", []string{"1:16 a.b.Sq"}},
		{"see a.b.Sq#size\n", []string{"1:5 a.b.Sq"}},
		{"a.b.Square x.a.b.Sq _a.b.Sq a.b.Sq_\n", nil},
		{"a.b.c.Sq\n", nil},
		{"res/a/b/Sq.properties\n", []string{"1:5 a/b/Sq"}},
		{"one a.b.Sq\ntwo a.b.Sq\n", []string{"1:5 a.b.Sq", "2:5 a.b.Sq"}},
	} {
		var got []string
		for _, m := range nameMentionsIn("f", []byte(c.text), sp) {
			got = append(got, fmt.Sprintf("%d:%d %s", m.Span.Start.Line, m.Span.Start.Col, m.Old))
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%q: %v, want %v", c.text, got, c.want)
		}
	}
}

// A move of a type is answered with the rename that moves it, where its pack moves types.
func TestTypeMoveCall(t *testing.T) {
	tr := &tree{t: t, root: t.TempDir()}
	f := tr.file("p/Sq.x", "package p\nclass Sq {}\n", graph.Exact)
	f.Decls = []graph.Decl{{Symbol: "lang . . . p/Sq#", Kind: graph.KindType, Name: "Sq", Span: span("package p\nclass Sq {}\n", 2, "Sq", 0)}}
	g := tr.graph()
	moves := map[string]*protocol.RefactorRules{"lang": {Schemes: []string{"lang"}, TypeMoves: true}}
	for _, c := range []struct {
		to, want string
		rules    map[string]*protocol.RefactorRules
	}{
		{"q", `rename(address="p.Sq", to="q.Sq")`, moves},
		{"q.Sq", `rename(address="p.Sq", to="q.Sq")`, moves},
		{"q", "", langRules},
	} {
		got, ok := typeMoveCall(g, c.rules, "p.Sq", c.to, callform.MCP)
		if got != c.want || ok != (c.want != "") {
			t.Errorf("move p.Sq to %s: %q %v, want %q", c.to, got, ok, c.want)
		}
	}
}
