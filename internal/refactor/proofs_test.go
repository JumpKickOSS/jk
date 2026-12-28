package refactor

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/protocol"
)

// rebuilt is the graph service as a whole refactoring asks it: the facts of the tree as the last
// build left it (index, given how many builds ran), one member, the packs' rules.
type rebuilt struct {
	root  string
	rules map[string]*protocol.RefactorRules
	jobs  *scriptedJobs
	index func(builds int) *graph.Graph
}

func (g *rebuilt) Settled(context.Context, string) (graphsvc.View, error) {
	return graphsvc.View{Graph: g.index(len(g.jobs.runs)), Root: g.root, Members: oneMember(g.rules), Refactor: g.rules}, nil
}

// oneMember is a workspace of one member, of the packs rules names.
func oneMember(rules map[string]*protocol.RefactorRules) []graphsvc.Member {
	return []graphsvc.Member{{Dir: ".", Packs: slices.Sorted(maps.Keys(rules))}}
}

func readTree(t *testing.T, root, p string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// renameSrc is one type whose method is called once in it: the method's name is what the tree
// on disk says (methodName).
const renameSrc = "package p\nclass A {\n  int run() { return 1; }\n  int use() { return run(); }\n}\n"

var methodName = regexp.MustCompile(`(?m)^  int (\w+)\(\) \{ return 1; \}$`)

// renameTree is the exact facts of renameSrc as written under root now.
func renameTree(t *testing.T, root string) *tree {
	src := readTree(t, root, "p/A.x")
	name := methodName.FindStringSubmatch(src)[1]
	m := "lang . . . p/A#" + name + "()."
	tr := &tree{t: t, root: root}
	f := tr.file("p/A.x", src, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: "lang . . . p/A#", Kind: graph.KindType, Name: "A", Span: span(src, 2, "A", 0), Extent: graph.Span{Start: graph.Pos{Line: 2, Col: 1}, End: graph.Pos{Line: 5, Col: 2}}},
		{Symbol: m, Kind: graph.KindMethod, Name: name, Parent: "lang . . . p/A#", Span: span(src, 3, name, 0)},
		{Symbol: "lang . . . p/A#use().", Kind: graph.KindMethod, Name: "use", Parent: "lang . . . p/A#", Span: span(src, 4, "use", 0)},
	}
	f.Refs = []graph.Ref{{From: "lang . . . p/A#use().", To: m, Rel: graph.RelCall, Span: span(src, 4, name, 0)}}
	return tr
}

// refactored is a whole refactoring a build proves: its tree, the facts of it as the last build
// left it, and the request.
type refactored struct {
	root  string
	rules map[string]*protocol.RefactorRules
	index func(builds int) *tree
	req   tools.RefactorRequest
	ns    string // the namespace of the kinds the packs run
}

// everyRefactoring is each refactoring of a declaration a build proves, but a type's move
// (typeMoveGraphs), with its answer's proof line up to its build's words.
var everyRefactoring = []struct {
	name  string
	setup func(t *testing.T) refactored
	want  string
}{
	{"a member's rename", func(t *testing.T) refactored {
		root := t.TempDir()
		writeFiles(t, root, map[string]string{"p/A.x": renameSrc})
		return refactored{root, langRules, func(int) *tree { return renameTree(t, root) },
			tools.RefactorRequest{Op: "rename", Address: "A.run", To: "walk"}, "lang"}
	}, "Checked by JumpKick: build #8 passed"},
	{"a change of parameters", func(t *testing.T) refactored {
		root := t.TempDir()
		chainTreeAt(t, root, chInvSrc, chShopSrc, chTestSrc)
		index := func(int) *tree {
			tr, _ := chainTreeAt(t, root, readTree(t, root, "inv/inv.go"), readTree(t, root, "shop/shop.go"), readTree(t, root, "shop/shop_test.go"))
			return tr
		}
		rules := goRules("")
		rules.Schemes = []string{"go"}
		return refactored{root, map[string]*protocol.RefactorRules{"go": rules}, index,
			tools.RefactorRequest{Op: "signature", Address: "inv.Inv.Reserve", Params: []string{"...", `reason string <- "auto"`}}, "go"}
	}, "Checked by JumpKick: build #8 compiled every package it reaches, tests included"},
	{"a move", func(t *testing.T) refactored {
		tr, _ := moveTree(t)
		// After: twice declared in Dest, with the two uses it had.
		destAfter := "package q\n\nimport p.Util\n\nclass Dest {\n  int other() { return 1; }\n\n  /** Twice. */\n  static int twice(int x) { return x * Util.k; }\n}\n"
		callerAfter := "package p\n\nimport q.Dest\n\nclass Caller {\n  int run() { return Dest.twice(3); }\n}\n"
		utilAfter := "package p\n\nimport q.Dest\n\nclass Util {\n  public static int k = 2;\n  static int use() { return Dest.twice(1); }\n  int inst() { return 0; }\n}\n"
		post := &tree{t: t, root: t.TempDir()}
		const moved = "lang . . . q/Dest#twice(int)."
		f := post.file("q/Dest.x", destAfter, graph.Exact)
		f.Decls = []graph.Decl{{Symbol: sDest, Kind: graph.KindType, Name: "Dest", Span: span(destAfter, 5, "Dest", 0)},
			{Symbol: moved, Kind: graph.KindMethod, Name: "twice", Parent: sDest, Span: span(destAfter, 9, "twice", 0)}}
		f = post.file("p/Caller.x", callerAfter, graph.Exact)
		f.Refs = []graph.Ref{{From: sCallerRun, To: moved, Rel: graph.RelCall, Span: span(callerAfter, 6, "twice", 0)}}
		f = post.file("p/Util.x", utilAfter, graph.Exact)
		f.Refs = []graph.Ref{{From: sUtilUse, To: moved, Rel: graph.RelCall, Span: span(utilAfter, 7, "twice", 0)}}
		return refactored{tr.root, moveRules, phases(tr, post),
			tools.RefactorRequest{Op: "move", Address: "Util.twice", To: "Dest"}, "lang"}
	}, "Checked by JumpKick: build #8 passed"},
	{"a pull up", func(t *testing.T) refactored {
		tr, _ := pullTree(t)
		post := &tree{t: t, root: t.TempDir()}
		const pulled = "lang . . . p/Base#twice()."
		baseAfter := "package p\n\nimport q.Helper\n\nclass Base {\n  int unit() { return 1; }\n\n  int twice() { return Helper.two() * unit(); }\n}\n"
		f := post.file("p/Base.x", baseAfter, graph.Exact)
		f.Decls = []graph.Decl{{Symbol: pulled, Kind: graph.KindMethod, Name: "twice", Parent: sBase, Span: span(baseAfter, 8, "twice", 0)}}
		return refactored{tr.root, moveRules, phases(tr, post),
			tools.RefactorRequest{Op: "pull-up", Address: "Sub.twice"}, "lang"}
	}, "Checked by JumpKick: build #8 passed"},
	{"a delete", func(t *testing.T) refactored {
		tr, _ := shapes(t)
		return refactored{tr.root, langRules, phases(tr, &tree{t: t, root: t.TempDir()}),
			tools.RefactorRequest{Op: "delete", Address: "Sq.grow"}, "lang"}
	}, "Checked by JumpKick: nothing in the workspace used it, and build #8 passed"},
}

// Every refactoring that a build proves says which check steps of its packs that build did not
// run (buildPassed, notChecked), at each proof's own line: a member's rename, a change of
// parameters, a move, a pull up and a delete. A run that ran them says nothing more.
func TestEveryProofSaysTheCheckStepsNotRun(t *testing.T) {
	for _, c := range everyRefactoring {
		for _, ran := range []bool{false, true} {
			name := c.name + ": vet not run"
			if ran {
				name = c.name + ": vet ran"
			}
			t.Run(name, func(t *testing.T) {
				fx := c.setup(t)
				kinds := []string{fx.ns + ":build"}
				if ran {
					kinds = append(kinds, fx.ns+":vet")
				}
				jobs := &scriptedJobs{ran: kinds}
				g := &rebuilt{root: fx.root, rules: fx.rules, jobs: jobs, index: func(n int) *graph.Graph { return fx.index(n).graph() }}
				e := New(Config{Graphs: g, Jobs: jobs, Journal: scriptedJournal{jobs: jobs}, StateDir: t.TempDir(),
					CheckSteps: func(string) map[string]string { return map[string]string{fx.ns + ":vet": "vet"} }})
				fx.req.Dir = fx.root
				res, err := e.Refactor(context.Background(), fx.req)
				if err != nil || res.IsError {
					t.Fatalf("%v\n%s", err, res.Text)
				}
				want := c.want + "; check steps not run: vet"
				if got := strings.Contains(res.Text, want); got == ran {
					t.Errorf("says %q: %v, want %v:\n%s", want, got, !ran, res.Text)
				}
				if ran && !strings.Contains(res.Text, c.want) {
					t.Errorf("lacks %q:\n%s", c.want, res.Text)
				}
			})
		}
	}
}

// phases is a graph service's facts before the change's build and after it: the first build
// plans, the second proves.
func phases(before, after *tree) func(builds int) *tree {
	return func(builds int) *tree {
		if builds >= 2 {
			return after
		}
		return before
	}
}

// checkScripted is scriptedJobs whose check job (the proof's check steps) ends as asked: its
// status, the findings it reports, or an error before it runs.
type checkScripted struct {
	*scriptedJobs
	status   string
	findings []tools.Finding
	err      error
}

func (j *checkScripted) Submit(ctx context.Context, spec tools.JobSpec) (int64, error) {
	if spec.Kind == "check" && j.err != nil {
		return 0, j.err
	}
	id, err := j.scriptedJobs.Submit(ctx, spec)
	if err == nil && spec.Kind == "check" {
		r := &j.runs[id-1]
		r.Status, r.Findings, r.Ran = j.status, j.findings, []string{"lang:vet"}
		if j.status == "cancelled" {
			r.Ran = nil
		}
	}
	return id, err
}

// A proof's check steps never undo the change: whether they fail, report findings, cannot be run
// or are cancelled, the edits are kept and the answer says what jk knows: a finding in a file the
// change edited with its place and message, those in files it did not edit as predating it.
func TestProofKeepsTheEditsWhateverItsCheckSays(t *testing.T) {
	for _, c := range []struct {
		name     string
		status   string
		findings func(root string) []tools.Finding
		err      error
		want     string
	}{
		{"passed", "succeeded", nil, nil, "build #8 passed, vet included; the compiler finds"},
		{"findings in the edited file and another", "succeeded", func(root string) []tools.Finding {
			return []tools.Finding{{File: filepath.Join(root, "p", "A.x"), Line: 3, Message: "walk is unused"}, {File: filepath.Join(root, "p", "B.x"), Line: 1, Message: "old"}}
		}, nil, "build #8 passed, vet included (build #9: 1 finding in a file this change edited, p/A.x:3 walk is unused; 1 in a file this change did not edit)"},
		{"failed", "failed", func(root string) []tools.Finding {
			return []tools.Finding{{File: filepath.Join(root, "p", "B.x"), Line: 1, Message: "old"}}
		}, nil, "build #8 passed; vet did not pass (build #9: 1 finding in a file this change did not edit): FAIL build app · 1 error"},
		{"not run", "", nil, errors.New("no daemon"), "build #8 passed; check steps not run: vet"},
		{"cancelled", "cancelled", nil, nil, "build #8 passed; vet cancelled before it finished (build #9)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			writeFiles(t, root, map[string]string{"p/A.x": renameSrc, "p/B.x": "package p\n"})
			jobs := &checkScripted{scriptedJobs: &scriptedJobs{ran: []string{"lang:build"}}, status: c.status, err: c.err}
			if c.findings != nil {
				jobs.findings = c.findings(root)
			}
			g := &rebuilt{root: root, rules: langRules, jobs: jobs.scriptedJobs, index: func(int) *graph.Graph { return renameTree(t, root).graph() }}
			e := New(Config{Graphs: g, Jobs: jobs, Journal: scriptedJournal{jobs: jobs.scriptedJobs}, StateDir: t.TempDir(),
				CheckSteps: func(string) map[string]string { return map[string]string{"lang:vet": "vet"} },
				CheckKinds: func() []string { return []string{"lang:vet", "lang:format"} }})
			res, err := e.Refactor(context.Background(), tools.RefactorRequest{Op: "rename", Dir: root, Address: "A.run", To: "walk", Check: true})
			if err != nil || res.IsError {
				t.Fatalf("%v\n%s", err, res.Text)
			}
			if !strings.Contains(res.Text, c.want) {
				t.Errorf("lacks %q:\n%s", c.want, res.Text)
			}
			if src := readTree(t, root, "p/A.x"); !strings.Contains(src, "int walk()") || !strings.Contains(src, "return walk();") {
				t.Errorf("the edits were not kept:\n%s", src)
			}
		})
	}
}
