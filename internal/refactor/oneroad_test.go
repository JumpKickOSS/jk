package refactor

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/protocol"
)

// nested is a file of a project of its own in the member, which no build covers: what the type
// checker read of it before a change and after.
type nested struct{ before, after bool } // read whole

// Every refactoring takes one road to its proof (call.prove): where a use in a project the build
// does not cover breaks, the change is undone though its build passed; where the type checker never
// read that project whole, the answer says it is not proven there.
func TestEveryRefactoringProvesTheProjectsItsBuildDoesNotCover(t *testing.T) {
	// Each runs its refactoring in a tree whose ext/use<ext> is n, spelling every name changed.
	type op struct {
		name string
		run  func(t *testing.T, n nested) (root string, e *Engine, req tools.RefactorRequest)
	}
	const text = "run Reserve twice grow Sq d pad side\n"
	project := func(t *testing.T, root string, rules map[string]*protocol.RefactorRules) map[string]*protocol.RefactorRules {
		writeFiles(t, root, map[string]string{"ext/proj": "", "ext/use.x": text, "ext/use.go": text})
		out := map[string]*protocol.RefactorRules{}
		for k, r := range rules {
			c := *r
			c.Projects = []string{"proj"}
			out[k] = &c
		}
		return out
	}
	// with adds the nested file to an indexed tree.
	with := func(tr *tree, root, ext string, whole bool) *graph.Graph {
		at := *tr
		at.root = root
		at.file("ext/use"+ext, text, graph.Exact).Files[0].Partial = !whole
		return at.graph()
	}
	var ops []op
	for _, c := range everyRefactoring {
		ops = append(ops, op{c.name, func(t *testing.T, n nested) (string, *Engine, tools.RefactorRequest) {
			fx := c.setup(t)
			ext := ".x"
			if fx.ns == "go" {
				ext = ".go"
			}
			jobs := &scriptedJobs{}
			g := &rebuilt{root: fx.root, rules: project(t, fx.root, fx.rules), jobs: jobs, index: func(builds int) *graph.Graph {
				return with(fx.index(builds), fx.root, ext, builds < 2 && n.before || builds >= 2 && n.after)
			}}
			return fx.root, New(Config{Graphs: g, Jobs: jobs, Journal: scriptedJournal{jobs: jobs}, StateDir: t.TempDir()}), fx.req
		}})
	}
	ops = append(ops,
		op{"a file's move", func(t *testing.T, n nested) (string, *Engine, tools.RefactorRequest) {
			root := t.TempDir()
			writeFiles(t, root, map[string]string{"src/a.ts": "d\n", "ext/use.ts": text})
			rules := project(t, root, map[string]*protocol.RefactorRules{"ts": {FileMoves: &protocol.RefactorFileMoves{Edits: true}}})
			jobs := &scriptedJobs{}
			g := &moveGraphs{root: root, rules: map[string]*protocol.RefactorRules{".ts": rules["ts"]}, declares: map[string]string{"src/a.ts": "d", "src/b/a.ts": "d"}}
			g.partial = func(p string) bool {
				_, err := os.Stat(filepath.Join(root, "src", "a.ts"))
				return p == "ext/use.ts" && (err == nil && !n.before || err != nil && !n.after)
			}
			return root, New(Config{Graphs: g, Jobs: jobs, Journal: scriptedJournal{jobs: jobs}, StateDir: t.TempDir()}),
				tools.RefactorRequest{Op: "rename", Address: "file:src/a.ts", To: "src/b/a.ts"}
		}},
		op{"mentions applied after a file's move", func(t *testing.T, n nested) (string, *Engine, tools.RefactorRequest) {
			root := t.TempDir()
			writeFiles(t, root, map[string]string{"src/a.ts": "d\n", "src/c.ts": "// see src/a.ts\n", "ext/use.ts": "src/a.ts src/b/a.ts\n"})
			rules := project(t, root, map[string]*protocol.RefactorRules{"ts": {FileMoves: &protocol.RefactorFileMoves{Edits: true}}})
			jobs := &scriptedJobs{}
			g := &moveGraphs{root: root, rules: map[string]*protocol.RefactorRules{".ts": rules["ts"]}}
			g.partial = func(p string) bool {
				applied := strings.Contains(readTree(t, root, "src/c.ts"), "src/b/a.ts")
				return p == "ext/use.ts" && (!applied && !n.before || applied && !n.after)
			}
			e := New(Config{Graphs: g, Jobs: jobs, Journal: scriptedJournal{jobs: jobs}, StateDir: t.TempDir()})
			req := tools.RefactorRequest{Op: "rename", Dir: root, Address: "file:src/a.ts", To: "src/b/a.ts"}
			res, err := e.Refactor(context.Background(), req)
			if err != nil || res.IsError {
				t.Fatalf("the move: %v\n%s", err, res.Text)
			}
			req.Also = "all"
			return root, e, req
		}},
		op{"a type's move", func(t *testing.T, n nested) (string, *Engine, tools.RefactorRequest) {
			const src = "package p\nclass Sq {}\n"
			tr := &tree{t: t, root: t.TempDir()}
			f := tr.file("p/Sq.x", src, graph.Exact)
			f.Decls = []graph.Decl{{Symbol: "lang . . . p/Sq#", Kind: graph.KindType, Name: "Sq", Span: span(src, 2, "Sq", 0)}}
			before := with(tr, tr.root, ".x", n.before)
			post := &tree{t: t, root: t.TempDir()}
			post.file("q/Sq.x", "package q\nclass Sq {}\n", graph.Exact)
			after := with(post, tr.root, ".x", n.after)
			jobs := &scriptedJobs{}
			rules := project(t, tr.root, map[string]*protocol.RefactorRules{"lang": {Schemes: []string{"lang"}, Identifier: `[A-Za-z_][A-Za-z0-9_]*`, TypeMoves: true}})
			g := &typeMoveGraphs{root: tr.root, g: before, rules: rules["lang"], res: protocol.ExtractResult{Moves: []protocol.PathMove{{From: "p/Sq.x", To: "q/Sq.x"}}}}
			g.after = func() *graph.Graph {
				if _, err := os.Stat(filepath.Join(tr.root, "q", "Sq.x")); err == nil {
					return after
				}
				return nil
			}
			return tr.root, New(Config{Graphs: g, Jobs: jobs, Journal: scriptedJournal{jobs: jobs}, StateDir: t.TempDir()}),
				tools.RefactorRequest{Op: "rename", Address: "p.Sq", To: "q.Sq"}
		}})
	for _, o := range ops {
		for _, c := range []struct {
			name string
			n    nested
			want string
			kept bool
		}{
			{"a use there breaks", nested{true, false}, "but the compiler reports problems in ext/use", false},
			{"never read whole there", nested{false, false}, "Not proven in ext: it is a project of its own", true},
			{"read whole there before and after", nested{true, true}, "", true},
		} {
			t.Run(o.name+": "+c.name, func(t *testing.T) {
				root, e, req := o.run(t, c.n)
				before := treeText(t, root)
				req.Dir = root
				res, err := e.Refactor(context.Background(), req)
				if err != nil {
					t.Fatal(err)
				}
				if res.IsError == c.kept || !strings.Contains(res.Text, c.want) || c.want == "" && strings.Contains(res.Text, "Not proven") {
					t.Errorf("kept %v, want %v with %q:\n%s", !res.IsError, c.kept, c.want, res.Text)
				}
				if after := treeText(t, root); (after == before) == c.kept {
					t.Errorf("the files changed: %v, want %v:\n%s", after != before, c.kept, res.Text)
				}
			})
		}
	}
}

// treeText is every file under root with its text.
func treeText(t *testing.T, root string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		text, err := os.ReadFile(p)
		b.WriteString(strings.TrimPrefix(p, root) + "\n" + string(text) + "\n")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// took is how long an answer says its proof took.
var took = regexp.MustCompile(` \([0-9.]+m?s\)`)

// Every refactoring takes a declaration's symbol id, as an answer or a find lists it, for its
// address: it reaches what the name does.
func TestEveryRefactoringTakesASymbolID(t *testing.T) {
	for _, c := range everyRefactoring {
		t.Run(c.name, func(t *testing.T) {
			run := func(byID bool) (answer, tree string) {
				fx := c.setup(t)
				jobs := &scriptedJobs{}
				g := &rebuilt{root: fx.root, rules: fx.rules, jobs: jobs, index: func(n int) *graph.Graph { return fx.index(n).graph() }}
				name := fx.req.Address
				if byID {
					ns, _ := query.Resolve(g.index(0), name)
					if len(ns) != 1 {
						t.Fatalf("%s is %+v", name, ns)
					}
					fx.req.Address = ns[0].ID
				}
				fx.req.Dir = fx.root
				e := New(Config{Graphs: g, Jobs: jobs, Journal: scriptedJournal{jobs: jobs}, StateDir: t.TempDir()})
				res, err := e.Refactor(context.Background(), fx.req)
				if err != nil || res.IsError {
					t.Fatalf("%s: %v\n%s", fx.req.Address, err, res.Text)
				}
				return took.ReplaceAllString(strings.ReplaceAll(res.Text, fx.req.Address, name), ""), treeText(t, fx.root)
			}
			want, tree := run(false)
			if got, gotTree := run(true); got != want || gotTree != tree {
				t.Errorf("by its id:\n%s\nby its name:\n%s", got, want)
			}
		})
	}
}
