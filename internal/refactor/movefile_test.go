package refactor

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/protocol"
)

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for p, body := range files {
		fn := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(fn), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fn, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// A move's destination is what a person most plainly means by it: a path ending in the file's
// extension (a bare name keeps the directory), a directory (one that exists, or a path ending in a
// separator; the file keeps its name), and, where the pack keeps a directory per namespace, a
// namespace's name (the file moves into its directory). Anything else is refused with the forms
// that work, and so is what would leave the workspace, overwrite a file, change an extension, go
// nowhere, make a directory that reads as a host or a module's path, or name a namespace outside
// the member's.
func TestMoveTarget(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"src/util/DateUtils.ts": "x", "src/util/pad.ts": "x", "src/lib/keep.ts": "x", "README.md": "x",
		"inventory/inventory.go": "x", "store/store.go": "x", "src/main/java/com/example/inventory/Item.java": "x"})
	// The import-path form: a module's path no directory spells, then the package's directories.
	slash := &namespaces{sep: "/", home: func() (nsHome, bool) { return nsHome{prefix: []string{"example.com", "shop"}}, true }}
	// The dotted form: a source root, then the package's directories.
	dot := &namespaces{sep: ".", home: func() (nsHome, bool) { return nsHome{root: "src/main/java"}, true }}
	for _, c := range []struct {
		address, to string
		ns          *namespaces
		from, dest  string
		into        string
		isDir       bool
		refusal     string
	}{
		{"file:src/util/DateUtils.ts", "src/util/date/DateUtils.ts", nil, "src/util/DateUtils.ts", "src/util/date/DateUtils.ts", "", false, ""},
		{"file:src/util/DateUtils.ts", "file:src/util/date/DateUtils.ts", nil, "src/util/DateUtils.ts", "src/util/date/DateUtils.ts", "", false, ""},
		{"file:./src/util/DateUtils.ts", `src\util\date\DateUtils.ts`, nil, "src/util/DateUtils.ts", "src/util/date/DateUtils.ts", "", false, ""},
		{"file:src/util/DateUtils.ts", "Dates.ts", nil, "src/util/DateUtils.ts", "src/util/Dates.ts", "", false, ""},
		{"file:src/util/DateUtils.ts", "src/util/date/", nil, "src/util/DateUtils.ts", "src/util/date/DateUtils.ts", "", false, ""},
		{"file:src/util/DateUtils.ts", "src/lib", nil, "src/util/DateUtils.ts", "src/lib/DateUtils.ts", "", false, ""},
		{"file:src/util/", "src/utils/", nil, "src/util", "src/utils", "", true, ""},
		{"file:src/util", "src/lib", nil, "src/util", "src/lib/util", "", true, ""},
		{"file:src/util", "helpers", nil, "src/util", "src/helpers", "", true, ""},
		{"file:src/util/DateUtils.ts", "Dates", nil, "", "", "", false, "Nothing was moved: Dates is no directory and does not end in .ts; give a path ending in .ts (Dates/DateUtils.ts) or a directory ending in / (Dates/)."},
		{"file:src/util/DateUtils.ts", "src/util/date/DateUtils", nil, "", "", "", false, "is no directory and does not end in .ts"},
		{"file:src/util/DateUtils.ts", "example.com/lib", nil, "", "", "", false, "is no directory and does not end in .ts"},
		{"file:src/util/DateUtils.ts", "example.com/lib/DateUtils.ts", nil, "", "", "", false, "would make a directory example.com, which reads as a host or a module's path"},
		{"file:src/util/DateUtils.ts", "src/util/pad.ts", nil, "", "", "", false, "src/util/pad.ts exists already"},
		{"file:src/util/DateUtils.ts", "src/util/DateUtils.tsx", nil, "", "", "", false, "does not end in .ts"},
		{"file:src/util/DateUtils.ts", "../out/DateUtils.ts", nil, "", "", "", false, "is not under the workspace root"},
		{"file:src/util/DateUtils.ts", "src/util/", nil, "", "", "", false, "is already at src/util/DateUtils.ts"},
		{"file:src/util/Nope.ts", "src/x.ts", nil, "", "", "", false, "no file src/util/Nope.ts in this workspace"},
		{"file:src/util", "src/util/inner", nil, "", "", "", true, "cannot move into itself"},
		{"file:../elsewhere.ts", "x.ts", nil, "", "", "", false, "is not a file under the workspace root"},
		// An import path under the module names the package's directory; one outside it is refused.
		{"file:inventory/inventory.go", "example.com/shop/stock", slash, "inventory/inventory.go", "stock/inventory.go", "example.com/shop/stock", false, ""},
		{"file:inventory/inventory.go", "example.com/shop/internal/stock", slash, "inventory/inventory.go", "internal/stock/inventory.go", "example.com/shop/internal/stock", false, ""},
		{"file:inventory/inventory.go", "example.com/shop/store", slash, "inventory/inventory.go", "store/inventory.go", "example.com/shop/store", false, ""},
		{"file:inventory/inventory.go", "stock/inventory.go", slash, "inventory/inventory.go", "stock/inventory.go", "", false, ""},
		{"file:inventory/inventory.go", "stock/", slash, "inventory/inventory.go", "stock/inventory.go", "", false, ""},
		{"file:inventory/inventory.go", "store", slash, "inventory/inventory.go", "store/inventory.go", "", false, ""},
		{"file:inventory/inventory.go", "other.com/x", slash, "", "", "", false, "Nothing was moved: other.com/x is no package of this member, whose packages start example.com/shop/; give one of them, or the new path."},
		{"file:inventory/inventory.go", "example.com/shop", slash, "", "", "", false, "is no package of this member"},
		{"file:inventory/inventory.go", "stock", slash, "", "", "", false, "Nothing was moved: stock is no directory and does not end in .go; give a path ending in .go (stock/inventory.go), a directory ending in / (stock/) or a package's name."},
		{"file:inventory/inventory.go", "example.com/shop/stock.go", slash, "", "", "", false, "would make a directory example.com"},
		// A dotted package name names its directory under the source root.
		{"file:src/main/java/com/example/inventory/Item.java", "com.example.stock", dot, "src/main/java/com/example/inventory/Item.java", "src/main/java/com/example/stock/Item.java", "com.example.stock", false, ""},
		{"file:src/main/java/com/example/inventory/Item.java", "Thing.java", dot, "src/main/java/com/example/inventory/Item.java", "src/main/java/com/example/inventory/Thing.java", "", false, ""},
		{"file:src/main/java/com/example/inventory/Item.java", "com.example.inventory", dot, "", "", "", false, "is already at"},
		{"file:src/main/java/com/example/inventory/Item.java", "stock", dot, "", "", "", false, "is no directory and does not end in .java"},
	} {
		t.Run(c.address+" "+c.to, func(t *testing.T) {
			from, isDir, err := moveSource(root, c.address)
			dest, into := "", ""
			if err == nil {
				dest, into, err = moveDest(root, from, isDir, c.to, c.ns)
			}
			if c.refusal != "" {
				if err == nil || !strings.Contains(err.Error(), c.refusal) {
					t.Fatalf("got %q %q %v, want a refusal with %q", from, dest, err, c.refusal)
				}
				return
			}
			if err != nil || from != c.from || dest != c.dest || isDir != c.isDir || into != c.into {
				t.Fatalf("got %q %q %q %v %v, want %q %q %q %v", from, dest, into, isDir, err, c.from, c.dest, c.into, c.isDir)
			}
		})
	}
	abs := filepath.Join(root, "src", "util", "DateUtils.ts")
	from, isDir, err := moveSource(root, "file:"+abs)
	if dest, _, err2 := moveDest(root, from, isDir, filepath.Join(root, "src", "x", "D.ts"), nil); err != nil || err2 != nil || from != "src/util/DateUtils.ts" || dest != "src/x/D.ts" {
		t.Fatalf("absolute paths: %q %q %v %v", from, dest, err, err2)
	}
}

// A member's namespaces are read off the moved file's: its name's last parts are the directories
// its own ends with; the parts before, which no directory spells, start every name.
func TestNamespaceHome(t *testing.T) {
	for _, c := range []struct {
		name, sep, dir string
		want           nsHome
	}{
		{"example.com/shop/inventory", "/", "inventory", nsHome{prefix: []string{"example.com", "shop"}}},
		// Read greedily: the same directory for every name under the module either way.
		{"example.com/shop/inventory", "/", "shop/inventory", nsHome{prefix: []string{"example.com"}}},
		{"example.com/shop", "/", ".", nsHome{prefix: []string{"example.com", "shop"}}},
		{"com.example.inventory", ".", "src/main/java/com/example/inventory", nsHome{root: "src/main/java"}},
		{"com.example.inventory", ".", "com/example/inventory", nsHome{}},
	} {
		if got := homeFrom(nameParts(c.name, c.sep), c.dir); !slices.Equal(got.prefix, c.want.prefix) || got.root != c.want.root {
			t.Errorf("%s in %s: %+v, want %+v", c.name, c.dir, got, c.want)
		}
	}
	tr := &tree{t: t, root: t.TempDir()}
	f := tr.file("src/main/java/com/example/inventory/Item.java", "class Item {}\n", graph.Exact)
	f.Decls = []graph.Decl{{Symbol: "lang . . . com/example/inventory/Item#", Kind: graph.KindType, Name: "Item", Span: graph.SpanOn(1, 7, 11)}}
	f = tr.file("inventory/inventory.go", "package inventory\n", graph.Exact)
	f.Decls = []graph.Decl{{Symbol: "lang . . . `example.com/shop/inventory`/Item#", Kind: graph.KindType, Name: "Item", Span: graph.SpanOn(1, 9, 18)}}
	g := tr.graph()
	if h, ok := homeOf(g, "src/main/java/com/example/inventory/Item.java", "."); !ok || h.root != "src/main/java" || len(h.prefix) != 0 {
		t.Errorf("dotted: %+v %v", h, ok)
	}
	if h, ok := homeOf(g, "inventory/inventory.go", "/"); !ok || h.root != "" || !slices.Equal(h.prefix, []string{"example.com", "shop"}) {
		t.Errorf("import path: %+v %v", h, ok)
	}
	if _, ok := homeOf(g, "README.md", "/"); ok {
		t.Errorf("a file that declares nothing has no namespace")
	}
}

// goLikeMoves is a pack's rules for files whose names' suffixes mean something.
var goLikeMoves = &protocol.RefactorFileMoves{
	Names: []protocol.RefactorFileName{
		{Pattern: `^[_.]`, What: "a file the build ignores"},
		{Pattern: `_test\.go$`, What: "a test file"},
		{Pattern: `_(linux|windows)(_(amd64|arm64))?(_test)?\.go$|_(amd64|arm64)(_test)?\.go$`, What: "a build constraint"},
	},
}

// What a pack's rules allow: a file of a pack that says nothing of moves is refused, a directory
// where the pack moves only files, and a new name that changes what a name's suffix means; each
// refusal says what to do.
func TestMoveAllowed(t *testing.T) {
	edits := &protocol.RefactorFileMoves{Edits: true, Directories: true}
	for _, c := range []struct {
		name     string
		pack     string
		fm       *protocol.RefactorFileMoves
		from, to string
		isDir    bool
		refusal  string
	}{
		{"a module moves anywhere", "node", edits, "src/a.ts", "lib/x/a.ts", false, ""},
		{"a directory of modules", "node", edits, "src/util", "src/lib", true, ""},
		{"within its directory", "golang", goLikeMoves, "pkg/a.go", "pkg/b.go", false, ""},
		{"a constraint kept", "golang", goLikeMoves, "pkg/a_linux.go", "pkg/b_linux.go", false, ""},
		{"a test kept", "golang", goLikeMoves, "pkg/a_linux_test.go", "pkg/b_linux_test.go", false, ""},
		{"another directory", "golang", goLikeMoves, "pkg/a.go", "other/a.go", false, ""},
		{"a test no longer", "golang", goLikeMoves, "pkg/a_test.go", "pkg/a.go", false, `"_test.go" marks a test file`},
		{"a test made", "golang", goLikeMoves, "pkg/a.go", "pkg/a_test.go", false, `"_test.go" would mark a test file`},
		{"a constraint changed", "golang", goLikeMoves, "pkg/a_linux.go", "pkg/a_windows.go", false, `"_linux.go" marks a build constraint`},
		{"ignored", "golang", goLikeMoves, "pkg/a.go", "pkg/_a.go", false, "would mark a file the build ignores"},
		{"a directory where files move alone", "golang", goLikeMoves, "pkg", "pkg2", true, "moves files, not directories"},
		{"a pack with no word on moves", "java", nil, "src/A.java", "src/B.java", false, "the java pack says nothing of what moving its files means"},
		{"a file no pack builds", "", nil, "docs/a.md", "docs/b/a.md", false, ""},
		{"a directory no pack builds", "", nil, "docs", "doc", true, "no pack of the workspace root moves directories"},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := moveAllowed(graphsvc.FileOwner{Member: ".", Pack: c.pack}, c.fm, c.from, c.to, c.isDir)
			switch {
			case c.refusal == "" && err != nil:
				t.Fatalf("refused: %v", err)
			case c.refusal != "" && (err == nil || !strings.Contains(err.Error(), c.refusal)):
				t.Fatalf("got %v, want a refusal with %q", err, c.refusal)
			case c.refusal != "" && strings.Count(err.Error(), "\n") > 0:
				t.Fatalf("a refusal of more than one line: %q", err)
			}
		})
	}
}

// The mentions a move leaves are the old path's spellings at a path's boundaries, from the root
// and from the mentioning file's directory, with and without the extension (a file) or followed
// by more path (a directory); not another file of the same stem, not a longer name, not the new
// path's own spelling.
func TestPathMentions(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"README.md":           "See src/util/DateUtils.ts and `src/util/DateUtils`.\nNot src/util/DateUtils.spec.ts or src/util/DateUtilsX.ts.\n",
		"jest.config.js":      "module.exports = { setup: '<rootDir>/src/util/DateUtils' };\n",
		"src/other/notes.txt": "../util/DateUtils is here\n",
		"src/index.ts":        "export * from './util/date/DateUtils';\n",
		"docs/moved.md":       "The new home: src/util/date/DateUtils.ts\n",
	})
	paths := []string{"README.md", "docs/moved.md", "jest.config.js", "src/index.ts", "src/other/notes.txt"}
	got := pathMentions(root, paths, "src/util/DateUtils.ts", "src/util/date/DateUtils.ts", false)
	var lines []string
	for _, c := range got {
		lines = append(lines, c.ID+" "+c.Path+":"+strconv.Itoa(c.Span.Start.Line)+":"+strconv.Itoa(c.Span.Start.Col)+" "+c.Old+" -> "+c.New)
	}
	want := []string{
		"c1 README.md:1:5 src/util/DateUtils.ts -> src/util/date/DateUtils.ts",
		"c2 README.md:1:32 src/util/DateUtils -> src/util/date/DateUtils",
		"c3 jest.config.js:1:38 src/util/DateUtils -> src/util/date/DateUtils",
		"c4 src/other/notes.txt:1:1 ../util/DateUtils -> ../util/date/DateUtils",
	}
	if !slices.Equal(lines, want) {
		t.Fatalf("mentions:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	if !got[0].Text || got[0].Line != "See src/util/DateUtils.ts and `src/util/DateUtils`." {
		t.Fatalf("candidate %+v", got[0])
	}

	// A directory: its path followed by more of one.
	writeFiles(t, root, map[string]string{"tsconfig.paths.json": `{"x": ["src/util/*"], "y": "src/utility"}`})
	got = pathMentions(root, []string{"tsconfig.paths.json"}, "src/util", "src/lib", true)
	if len(got) != 1 || got[0].Old != "src/util" || got[0].New != "src/lib" || got[0].Span.Start.Col != 9 {
		t.Fatalf("directory mentions %+v", got)
	}

	// A path from the directory of the file that writes it, with no "./": a manifest's, a configuration's.
	writeFiles(t, root, map[string]string{"packages/core/build.config.js": "a('src/index.ts'); b('<rootDir>/src/index.ts'); c('other/src/index.ts', '../src/index.ts', '**/src/index.ts');\n"})
	got = pathMentions(root, []string{"packages/core/build.config.js"}, "packages/core/src/index.ts", "packages/core/src/lib.ts", false)
	if len(got) != 2 || got[0].Span.Start.Col != 4 || got[1].Span.Start.Col != 33 || got[0].New != "src/lib.ts" {
		t.Fatalf("mentions from the file's own directory %+v", got)
	}
}

// What the pack says names the moved file, and did not edit, is listed, and the answer claims neither
// that no file names it nor that nothing is left.
func TestRenameFileNamesWhatIsLeft(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"src/index.ts": "export const a = 1;\n"})
	ts := &protocol.RefactorRules{FileMoves: &protocol.RefactorFileMoves{Edits: true}, Proves: true}
	g := &moveGraphs{root: root, rules: map[string]*protocol.RefactorRules{".ts": ts}, proof: &protocol.Proof{Verdict: protocol.ProofProven, Said: "checked"},
		notes: []string{"manifest:3 (main) may be built from it"}}
	jobs := &scriptedJobs{}
	e := New(Config{Graphs: g, Jobs: jobs, Journal: scriptedJournal{jobs: jobs}, StateDir: t.TempDir()})
	req := tools.RefactorRequest{Op: "rename", Dir: root, Address: "file:src/index.ts", To: "src/lib.ts"}
	for _, again := range []bool{false, true} {
		res, err := e.Refactor(context.Background(), req)
		if err != nil || res.IsError {
			t.Fatalf("%v %s", err, res.Text)
		}
		for _, w := range []string{"Names the file or its own place, not edited (1):\n  manifest:3 (main) may be built from it"} {
			if !strings.Contains(res.Text, w) {
				t.Errorf("again %v: lacks %q:\n%s", again, w, res.Text)
			}
		}
		if !again && !strings.Contains(res.Text, "\nNot done: edit by hand") || strings.Contains(res.Text, "Nothing is left") || strings.Contains(res.Text, "no file names it") {
			t.Errorf("again %v:\n%s", again, res.Text)
		}
	}
}

// moveGraphs is the graph service as a rename of a file asks it: the walk, the tree's facts as it
// is, the owner (by the file's extension) and the pack's edits.
type moveGraphs struct {
	root  string
	rules map[string]*protocol.RefactorRules // by extension
	edits []protocol.SpanEdit
	asked []protocol.PathMove
	notes []string
	proof *protocol.Proof // nil: the pack cannot tell
	// proved is the change the pack was last asked to prove.
	proved *protocol.Change
	// partial, when set, says which files the compiler reports problems in now; declares, what each
	// file declares, one name.
	partial  func(p string) bool
	declares map[string]string
}

func (g *moveGraphs) Prove(_ context.Context, _, _, _ string, ch protocol.Change) (protocol.Proof, error) {
	g.proved = &ch
	if g.proof == nil {
		return protocol.Proof{Verdict: protocol.ProofUnknown, Why: "kept nothing"}, nil
	}
	return *g.proof, nil
}

func (g *moveGraphs) Settled(ctx context.Context, dir string) (graphsvc.View, error) {
	_, ms, paths, err := g.Files(ctx, dir)
	if err != nil {
		return graphsvc.View{}, err
	}
	l := graph.NewLinker("t")
	for _, p := range paths {
		b, err := os.ReadFile(filepath.Join(g.root, filepath.FromSlash(p)))
		if err != nil {
			return graphsvc.View{}, err
		}
		f := &graph.Fragment{Unit: p, Tier: graph.Exact, Extractor: "x", Version: "1",
			Files: []graph.File{{Path: p, Digest: graph.Digest(b), Kind: "code", Partial: g.partial != nil && g.partial(p)}}}
		if n := g.declares[p]; n != "" {
			f.Decls = []graph.Decl{{Symbol: "ts . . . `" + p + "`/" + n + ".", Kind: graph.KindVariable, Name: n, Span: graph.SpanOn(1, 1, 1+len(n))}}
		}
		if err := l.Put(f); err != nil {
			return graphsvc.View{}, err
		}
	}
	return graphsvc.View{Graph: l.Graph(), Root: g.root, Members: ms, Refactor: g.rules}, nil
}

func (g *moveGraphs) Files(context.Context, string) (string, []graphsvc.Member, []string, error) {
	var paths []string
	_ = filepath.WalkDir(g.root, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			r, _ := filepath.Rel(g.root, p)
			paths = append(paths, filepath.ToSlash(r))
		}
		return nil
	})
	return g.root, oneMember(g.rules), paths, nil
}

func (g *moveGraphs) OwnerOf(_ context.Context, _ string, p string) (graphsvc.FileOwner, error) {
	out := graphsvc.FileOwner{Root: g.root, Member: ".", Members: oneMember(g.rules)}
	if r, ok := g.rules[filepath.Ext(p)]; ok {
		out.Pack, out.Rules = strings.TrimPrefix(filepath.Ext(p), "."), r
	}
	return out, nil
}

func (g *moveGraphs) MoveEdits(_ context.Context, _, _, _ string, moves []protocol.PathMove) (protocol.ExtractResult, error) {
	g.asked = moves
	return protocol.ExtractResult{Edits: g.edits, Notes: g.notes}, nil
}

// A rename of a file: address moves the file with the pack's edits and proves it with a build of
// its member; a failed build restores every file (and says so when the member does not build
// without the move either); a file of a pack that answers no edits moves with none asked; a file no pack builds just moves; each leaves the old path's other mentions as
// candidates, which the same call with also applies.
func TestRenameFile(t *testing.T) {
	ts := &protocol.RefactorRules{FileMoves: &protocol.RefactorFileMoves{Edits: true, Directories: true}, Proves: true}
	gol := &protocol.RefactorRules{FileMoves: goLikeMoves}
	tree := map[string]string{
		"src/util/DateUtils.ts": "import { pad } from './pad';\nexport const d = pad;\n",
		"src/util/pad.ts":       "export const pad = 1;\n",
		"src/a.ts":              "import { d } from './util/DateUtils';\n",
		"README.md":             "Dates live in src/util/DateUtils.ts.\n",
		"pkg/a.go":              "package pkg\n",
	}
	edits := []protocol.SpanEdit{
		{Path: "src/a.ts", Line: 1, Col: 20, EndLine: 1, EndCol: 36, Old: "./util/DateUtils", New: "./util/date/DateUtils"},
		{Path: "src/util/DateUtils.ts", Line: 1, Col: 22, EndLine: 1, EndCol: 27, Old: "./pad", New: "../pad"},
	}
	proven := &protocol.Proof{Verdict: protocol.ProofProven, Said: "every import re-resolved as before"}
	refuted := &protocol.Proof{Verdict: protocol.ProofRefuted, Why: "an import in src/e.ts resolves to src/lib.ts"}
	for _, c := range []struct {
		name, address, to string
		proof             *protocol.Proof
		builds            []testRun
		want, not         []string
		after             map[string]string // path: content, "" for gone
		refusing          bool
	}{
		{"a module with its importers", "file:src/util/DateUtils.ts", "src/util/date/DateUtils.ts", nil, []testRun{{status: "succeeded"}},
			[]string{"Moved src/util/DateUtils.ts to src/util/date/DateUtils.ts: 2 edits in 2 files.", "  src/a.ts:1", "  src/util/date/DateUtils.ts:1",
				"Mentions of the old path in text, not edited (1): documents, comments or strings that spell it, which no import resolves:", "  c1 text README.md:1  Dates live in src/util/DateUtils.ts.", "Checked by JumpKick: build #7 of the workspace root passed; check steps not run: vet (", "Not done: the mentions"},
			nil, map[string]string{"src/util/DateUtils.ts": "", "src/util/date/DateUtils.ts": "import { pad } from '../pad';\nexport const d = pad;\n",
				"src/a.ts": "import { d } from './util/date/DateUtils';\n"}, false},
		{"the build fails: restored", "file:src/util/DateUtils.ts", "src/util/date/DateUtils.ts", nil, []testRun{{status: "failed"}, {status: "succeeded"}},
			[]string{"Nothing was kept: after the move the build failed, so every file was restored.", "E keys.ts:5:12"}, nil,
			map[string]string{"src/util/DateUtils.ts": tree["src/util/DateUtils.ts"], "src/util/date/DateUtils.ts": "", "src/a.ts": tree["src/a.ts"]}, true},
		{"the build fails without the move too", "file:src/util/DateUtils.ts", "src/util/date/DateUtils.ts", nil, []testRun{{status: "failed"}, {status: "failed"}},
			[]string{"Nothing was kept: after the move the build failed, as it did before the move (build #8), and one of the two names no error to compare them by, so every file was restored."}, nil,
			map[string]string{"src/util/DateUtils.ts": tree["src/util/DateUtils.ts"]}, true},
		{"within its directory", "file:pkg/a.go", "b.go", nil, []testRun{{status: "succeeded"}},
			[]string{"Moved pkg/a.go to pkg/b.go: no file names it.", "Checked by JumpKick: build #7 of the workspace root passed; check steps not run: vet ("}, []string{"Not done"},
			map[string]string{"pkg/a.go": "", "pkg/b.go": "package pkg\n"}, false},
		{"proven by the pack: no build, no tests", "file:src/util/DateUtils.ts", "src/util/date/DateUtils.ts", proven, nil,
			[]string{"Moved src/util/DateUtils.ts to src/util/date/DateUtils.ts: 2 edits in 2 files.", "Checked by JumpKick: every import re-resolved as before ("},
			[]string{"build #", "Tests of"}, map[string]string{"src/util/DateUtils.ts": "", "src/a.ts": "import { d } from './util/date/DateUtils';\n"}, false},
		{"refuted by the pack: restored, no build", "file:src/util/DateUtils.ts", "src/util/date/DateUtils.ts", refuted, nil,
			[]string{"Nothing was kept: after the move an import in src/e.ts resolves to src/lib.ts, so every file was restored."}, []string{"build #"},
			map[string]string{"src/util/DateUtils.ts": tree["src/util/DateUtils.ts"], "src/util/date/DateUtils.ts": "", "src/a.ts": tree["src/a.ts"]}, true},
		{"a file no pack builds", "file:README.md", "docs/README.md", nil, nil,
			[]string{"Moved README.md to docs/README.md: no file names it.", "Checked by JumpKick: no build: no pack builds README.md"}, nil,
			map[string]string{"README.md": "", "docs/README.md": tree["README.md"]}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			writeFiles(t, root, tree)
			g := &moveGraphs{root: root, rules: map[string]*protocol.RefactorRules{".ts": ts, ".go": gol}, edits: edits, proof: c.proof}
			// Its build ran the pack's build, not its check: the proof says so.
			jobs := &scriptedJobs{script: c.builds, ran: []string{"lang:build"}}
			e := New(Config{Graphs: g, Jobs: jobs, Journal: scriptedJournal{jobs: jobs}, StateDir: t.TempDir(),
				CheckSteps: func(string) map[string]string { return map[string]string{"lang:vet": "vet"} }})
			res, err := e.Refactor(context.Background(), tools.RefactorRequest{Op: "rename", Dir: root, Address: c.address, To: c.to})
			if err != nil {
				t.Fatal(err)
			}
			if c.proof != nil && len(jobs.runs) > 0 {
				t.Errorf("the pack's proof ran %d jobs", len(jobs.runs))
			}
			if c.proof != nil {
				// The pack is asked to prove the change as written: both edits, by the paths
				// before the move, and the move.
				if g.proved == nil || len(g.proved.Edits) != 2 || g.proved.Edits[0].Path != "src/a.ts" || g.proved.Edits[1].Path != "src/util/DateUtils.ts" ||
					!slices.Equal(g.proved.Moves, []protocol.PathMove{{From: "src/util/DateUtils.ts", To: "src/util/date/DateUtils.ts"}}) {
					t.Errorf("asked to prove %+v", g.proved)
				}
			}
			if res.IsError != c.refusing {
				t.Fatalf("IsError %v:\n%s", res.IsError, res.Text)
			}
			for _, w := range c.want {
				if !strings.Contains(res.Text, w) {
					t.Errorf("answer lacks %q:\n%s", w, res.Text)
				}
			}
			for _, n := range c.not {
				if strings.Contains(res.Text, n) {
					t.Errorf("answer has %q:\n%s", n, res.Text)
				}
			}
			for p, want := range c.after {
				b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
				if want == "" {
					if err == nil {
						t.Errorf("%s is still there", p)
					}
					continue
				}
				if string(b) != want {
					t.Errorf("%s reads %q, want %q", p, b, want)
				}
			}
			if c.name == "a module with its importers" {
				if !slices.Equal(g.asked, []protocol.PathMove{{From: "src/util/DateUtils.ts", To: "src/util/date/DateUtils.ts"}}) {
					t.Fatalf("asked %+v", g.asked)
				}
				if !slices.Contains(res.Files, "src/util/date/DateUtils.ts") || slices.Contains(res.Files, "src/util/DateUtils.ts") {
					t.Fatalf("files %v", res.Files)
				}
				// The mention, applied with also.
				res, err = e.Refactor(context.Background(), tools.RefactorRequest{Op: "rename", Dir: root, Address: c.address, To: c.to, Also: "c1"})
				if err != nil || res.IsError {
					t.Fatalf("also: %v %s", err, res.Text)
				}
				if b, _ := os.ReadFile(filepath.Join(root, "README.md")); string(b) != "Dates live in src/util/date/DateUtils.ts.\n" {
					t.Fatalf("README.md after also: %q", b)
				}
				if !strings.Contains(res.Text, "passed; check steps not run: vet") {
					t.Errorf("also's proof does not say what its build left out:\n%s", res.Text)
				}
				// Asked again: already done.
				res, _ = e.Refactor(context.Background(), tools.RefactorRequest{Op: "rename", Dir: root, Address: c.address, To: c.to})
				if !strings.Contains(res.Text, "Already renamed file:src/util/DateUtils.ts") {
					t.Fatalf("again: %s", res.Text)
				}
			}
			if c.name == "the build fails: restored" {
				if _, err := os.Stat(filepath.Join(root, "src", "util", "date")); err == nil {
					t.Fatal("the directory the move made is still there")
				}
			}
		})
	}
}

// A directory moves with every file under it, and the old one goes.
func TestRenameFileDirectory(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"src/util/a.ts": "a\n", "src/util/deep/b.ts": "b\n", "src/util/data.json": "{}\n", "src/main.ts": "import './util/a';\n"})
	g := &moveGraphs{root: root, rules: map[string]*protocol.RefactorRules{"": {FileMoves: &protocol.RefactorFileMoves{Edits: true, Directories: true}}},
		edits: []protocol.SpanEdit{{Path: "src/main.ts", Line: 1, Col: 9, EndLine: 1, EndCol: 17, Old: "./util/a", New: "./lib/a"}}}
	jobs := &scriptedJobs{}
	e := New(Config{Graphs: g, Jobs: jobs, Journal: scriptedJournal{jobs: jobs}, StateDir: t.TempDir()})
	res, err := e.Refactor(context.Background(), tools.RefactorRequest{Op: "rename", Dir: root, Address: "file:src/util/", To: "src/lib/"})
	if err != nil || res.IsError {
		t.Fatalf("%v %s", err, res.Text)
	}
	if !strings.Contains(res.Text, "Moved src/util to src/lib (3 files): 1 edit in 1 file.") {
		t.Fatalf("answer:\n%s", res.Text)
	}
	for _, p := range []string{"src/lib/a.ts", "src/lib/deep/b.ts", "src/lib/data.json"} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(p))); err != nil {
			t.Error(err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "src", "util")); err == nil {
		t.Error("src/util is still there")
	}
	if b, _ := os.ReadFile(filepath.Join(root, "src", "main.ts")); string(b) != "import './lib/a';\n" {
		t.Errorf("main.ts %q", b)
	}
}

// A move says what its moved file's edited lines now read, where the list of edited lines does
// not show them (a wide move counts them by directory), and what stayed in the old directory.
func TestMovedFileLine(t *testing.T) {
	root := t.TempDir()
	for p, src := range map[string]string{
		"stock/inventory.go":     "// Package stock is the stock ledger.\npackage stock\n\nfunc A() {}\n",
		"inventory/restocker.go": "package inventory\n",
		"inventory/a_test.go":    "package inventory\n",
	} {
		if err := os.MkdirAll(filepath.Join(root, filepath.Dir(p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, p), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	es := []Edit{{Span: graph.SpanOn(1, 12, 21), Old: "inventory", New: "stock"}, {Span: graph.SpanOn(2, 9, 18), Old: "inventory", New: "stock"}}
	for _, tc := range []struct {
		name     string
		from, to string
		es       []Edit
		edited   []string
		want     string
	}{
		{"cut from the answer: quoted; the old directory's files named", "inventory/inventory.go", "stock/inventory.go", es, []string{"  ./ 130 files, 844 lines"},
			"stock/inventory.go:1 now reads `// Package stock is the stock ledger.`, :2 `package stock`; inventory/ still holds a_test.go, restocker.go."},
		{"shown in the answer already: only what stayed", "inventory/inventory.go", "stock/inventory.go", es, []string{"  stock/inventory.go:1  // Package stock is the stock ledger."},
			"inventory/ still holds a_test.go, restocker.go."},
		{"no edits of its own, within its directory: nothing", "stock/old.go", "stock/inventory.go", nil, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := movedFileLine(root, tc.from, tc.to, tc.es, tc.edited); got != tc.want {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
}

// The mentions a file's move and a type's list are applied with also in a file of CRLF lines, and
// one after another where a line holds several: applying the first leaves the second to apply. One
// on a line someone changed since is not.
func TestAlsoOneMentionAfterAnother(t *testing.T) {
	const old = "src/util/DateUtils.ts"
	root := t.TempDir()
	writeFiles(t, root, map[string]string{old: "export const d = 1;\n", "README.md": "one\r\nsee " + old + " and " + old + " here\r\nalso " + old + "\r\n"})
	g := &moveGraphs{root: root}
	jobs := &scriptedJobs{}
	e := New(Config{Graphs: g, Jobs: jobs, Journal: scriptedJournal{jobs: jobs}, StateDir: t.TempDir()})
	ask := func(also string) tools.RefactorResult {
		t.Helper()
		res, err := e.Refactor(context.Background(), tools.RefactorRequest{Op: "rename", Dir: root, Address: "file:" + old, To: "src/d/DateUtils.ts", Also: also})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	res := ask("")
	if len(res.Listed) != 3 || res.Listed[0].Text != "see "+old+" and "+old+" here" {
		t.Fatalf("listed %+v", res.Listed)
	}
	for _, id := range []string{"c1", "c2"} {
		if res := ask(id); res.IsError {
			t.Fatalf("%s: %s", id, res.Text)
		}
	}
	if got, want := readTree(t, root, "README.md"), "one\r\nsee src/d/DateUtils.ts and src/d/DateUtils.ts here\r\nalso "+old+"\r\n"; got != want {
		t.Errorf("README.md %q, want %q", got, want)
	}
	writeFiles(t, root, map[string]string{"README.md": "one\r\ntwo\r\nmine " + old + "\r\n"})
	if res := ask("c3"); !res.IsError || !strings.Contains(res.Text, "changed since") {
		t.Errorf("c3 on a changed line: %s", res.Text)
	}
	b := []byte("a p.Sq\r\n")
	cs := nameMentionsIn("x.md", b, []protocol.Spelling{{Old: "p.Sq", New: "q.Sq"}})
	if len(cs) != 1 || cs[0].Line != "a p.Sq\r" {
		t.Errorf("a type's mention: %+v, want its line as the file has it", cs)
	}
}
