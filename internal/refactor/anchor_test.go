package refactor

import (
	"context"
	"io/fs"
	"jumpkick.build/jk/internal/callform"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/envconfig"
	"jumpkick.build/jk/internal/graph/extract/ids"
	"jumpkick.build/jk/internal/graph/extract/outline"
	"jumpkick.build/jk/internal/graph/extract/syntactic"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/mcp/tools"
)

// diskGraphs indexes the tree under root afresh with the real extractors at every Settled, as
// the graph service brings a workspace up to date: an anchor rename's proof reads its edits back.
type diskGraphs struct {
	t       *testing.T
	root    string
	members []graphsvc.Member
}

func (d diskGraphs) Settled(ctx context.Context, dir string) (graphsvc.View, error) {
	var r graph.Registry
	opts := syntactic.Options{GoModules: []syntactic.GoModule{{Root: "svc", Path: "example.com/svc"}},
		TS: []syntactic.TSRoot{{Root: "web", Package: ids.Package{Manager: "npm", Name: "web", Version: "1.0.0"}}}, Deadline: 10 * time.Second}
	for _, reg := range []func(*graph.Registry) error{
		func(r *graph.Registry) error { return syntactic.Register(r, opts) }, envconfig.Register, outline.Register,
	} {
		if err := reg(&r); err != nil {
			d.t.Fatal(err)
		}
	}
	l := graph.NewLinker("t")
	err := filepath.WalkDir(d.root, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(d.root, path)
		p := filepath.ToSlash(rel)
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		xs := r.For(p)
		if len(xs) == 0 {
			return l.Put(&graph.Fragment{Unit: p, Tier: graph.Outline, Extractor: "none", Version: "1",
				Files: []graph.File{{Path: p, Digest: graph.Digest(src), Kind: "text"}}})
		}
		for _, x := range xs {
			f, err := x.Extract(p, src)
			if err != nil {
				return err
			}
			f.Unit = p + "#" + x.Name()
			if err := l.Put(f); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		d.t.Fatal(err)
	}
	return graphsvc.View{Root: d.root, Members: d.members, Graph: l.Graph()}, nil
}

// polyglot is a service whose timeout variable is set by .env.example and compose, read by Go
// (a server and its test's Setenv) and TypeScript (through a parameter that is the environment),
// and named in strings, a comment and a README.
var polyglot = map[string]string{
	".env.example":            "SHOP_TIMEOUT_MS=5000\nSHOP_TIMEOUT_MSX=1\n",
	"compose.yaml":            "services:\n  api:\n    environment:\n      SHOP_TIMEOUT_MS: \"5000\"\n",
	"README.md":               "# Shop\n\n| `SHOP_TIMEOUT_MS` | how long a request may take |\n",
	"svc/config.go":           "package svc\n\nimport (\n\t\"fmt\"\n\t\"os\"\n)\n\n// Load reads SHOP_TIMEOUT_MS.\nfunc Load() error {\n\tif v := os.Getenv(\"SHOP_TIMEOUT_MS\"); v == \"x\" {\n\t\treturn fmt.Errorf(\"SHOP_TIMEOUT_MS: %q is not a number\", v)\n\t}\n\treturn nil\n}\n",
	"svc/config_test.go":      "package svc\n\nimport \"testing\"\n\nfunc TestLoad(t *testing.T) {\n\tt.Setenv(\"SHOP_TIMEOUT_MS\", \"x\")\n\tif Load() == nil {\n\t\tt.Fatal(\"no error\")\n\t}\n}\n",
	"web/src/config.ts":       "export function load(env: NodeJS.ProcessEnv = process.env): number {\n  return Number(env.SHOP_TIMEOUT_MS ?? \"5000\");\n}\n",
	"web/test/config.test.ts": "import { load } from \"../src/config.ts\";\nload({ SHOP_TIMEOUT_MS: \"250\" });\n",
	"notes.txt":               "SHOP_TIMEOUT_MS is per request\n",
}

func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for p, body := range files {
		fn := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(fn), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fn, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func candidateRows(cs []Candidate) []string {
	var out []string
	for _, c := range cs {
		g := c.Grade.String()
		if c.Text {
			g = "text"
		}
		out = append(out, c.ID+" "+g+" "+c.Path+":"+strconv.Itoa(c.Span.Start.Line))
	}
	return out
}

// An env variable's rename edits every place that sets or reads it by its literal name, in every
// language and file kind (.env, compose, Go, a Go test's Setenv, TypeScript through a parameter);
// the places that only name it (a string, a key, a README: inferred) and every other whole-word
// spelling (a comment, a file no extractor reads) are candidates; a longer name that starts alike
// is neither. The graph after the edits proves it, with no build; the tests run, as uses matched by
// name only remain; also applies the candidates.
func TestRenameAnchorEditsEveryBoundSite(t *testing.T) {
	root := writeTree(t, polyglot)
	g := diskGraphs{t: t, root: root, members: []graphsvc.Member{{Dir: "svc"}, {Dir: "web"}}}
	e := New(Config{Graphs: g, Jobs: noJobs{t: t}, Journal: overlapJournal{}, StateDir: t.TempDir()})
	res, err := e.Refactor(context.Background(), tools.RefactorRequest{Op: "rename", Dir: root, Address: "env:SHOP_TIMEOUT_MS", To: "SHOP_HTTP_TIMEOUT_MS"})
	if err != nil || res.IsError {
		t.Fatalf("rename: %v %s", err, res.Text)
	}
	t.Logf("answer:\n%s", res.Text)
	for _, want := range []string{
		"Renamed env:SHOP_TIMEOUT_MS to SHOP_HTTP_TIMEOUT_MS: 5 edits in 5 files (3 where it is set, 2 where it is read).",
		"  .env.example:1", "  compose.yaml:4", "  svc/config.go:10", "  svc/config_test.go:6", "  web/src/config.ts:2",
		"Matched by name only, not edited (5):",
		"  c1 inferred README.md:3", "  c2 text notes.txt:1", "  c3 text svc/config.go:8", "  c4 inferred svc/config.go:11", "  c5 inferred web/test/config.test.ts:2",
		"Checked by JumpKick: the graph after the edits sets or reads env:SHOP_HTTP_TIMEOUT_MS at every planned site and env:SHOP_TIMEOUT_MS nowhere",
		"The tests ran, as uses matched by name only remain, which the compile does not prove.",
	} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("answer lacks %q", want)
		}
	}
	read := func(p string) string {
		b, err := os.ReadFile(filepath.Join(root, p))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if got := read(".env.example"); got != "SHOP_HTTP_TIMEOUT_MS=5000\nSHOP_TIMEOUT_MSX=1\n" {
		t.Errorf(".env.example:\n%s", got)
	}
	if got := read("web/src/config.ts"); !strings.Contains(got, "env.SHOP_HTTP_TIMEOUT_MS ??") {
		t.Errorf("config.ts:\n%s", got)
	}
	if got := read("README.md"); !strings.Contains(got, "`SHOP_TIMEOUT_MS`") {
		t.Errorf("a candidate was edited before also:\n%s", got)
	}
	res, err = e.Refactor(context.Background(), tools.RefactorRequest{Op: "rename", Dir: root, Address: "env:SHOP_TIMEOUT_MS", To: "SHOP_HTTP_TIMEOUT_MS", Also: "all"})
	if err != nil || res.IsError || !strings.Contains(res.Text, "Applied c1,c2,c3,c4,c5 of the rename of env:SHOP_TIMEOUT_MS to SHOP_HTTP_TIMEOUT_MS; no build") {
		t.Fatalf("also: %v %s", err, res.Text)
	}
	for p := range polyglot {
		if body := read(p); len(wordSpans(root, p, "SHOP_TIMEOUT_MS")) > 0 {
			t.Errorf("%s still spells the old name:\n%s", p, body)
		}
	}
	// The same again: nothing of the list is left.
	res, err = e.Refactor(context.Background(), tools.RefactorRequest{Op: "rename", Dir: root, Address: "env:SHOP_TIMEOUT_MS", To: "SHOP_HTTP_TIMEOUT_MS", Also: "all"})
	if err != nil || !res.IsError || !strings.Contains(res.Text, "none is left to apply for all") {
		t.Errorf("also again: %v %s", err, res.Text)
	}
}

// noJobs fails a test that builds: an anchor rename runs no build (only tests).
type noJobs struct {
	tools.Jobs
	t *testing.T
}

func (j noJobs) Submit(ctx context.Context, spec tools.JobSpec) (int64, error) {
	if spec.Kind != "test" {
		j.t.Errorf("a build was submitted: %+v", spec)
	}
	return 1, nil
}
func (j noJobs) Wait(ctx context.Context, id int64) error { return nil }

// An anchor rename refuses what it cannot do right, before it edits anything: a variable nothing
// sets or reads, a kind it does not rename, a name that is no name, the same name, a new name
// already in use (two would become one), and a place that sets or reads it without spelling it.
func TestRenameAnchorRefusals(t *testing.T) {
	root := writeTree(t, polyglot)
	v, _ := diskGraphs{t: t, root: root}.Settled(context.Background(), root)
	plan := func(addr, to string) error {
		id, _ := graph.ParseAnchor(addr)
		_, err := planAnchorRename(v.Graph, root, nil, addr, id, to, callform.MCP)
		return err
	}
	for _, c := range []struct{ addr, to, want string }{
		{"env:NOBODY_SETS", "X_Y", "no file in this workspace sets or reads env:NOBODY_SETS"},
		{"route:GET /api/x", "GET /api/y", "renaming a route anchor is not in jkd yet"},
		{"env:SHOP_TIMEOUT_MS", "SHOP-TIMEOUT", `"SHOP-TIMEOUT" is not a name for env`},
		{"env:SHOP_TIMEOUT_MS", "SHOP_TIMEOUT_MS", "is already named SHOP_TIMEOUT_MS"},
		{"env:SHOP_TIMEOUT_MS", "SHOP_TIMEOUT_MSX", "env:SHOP_TIMEOUT_MSX is already set or read (.env.example:2)"},
	} {
		err := plan(c.addr, c.to)
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.HasPrefix(err.Error(), "Nothing was edited: ") {
			t.Errorf("rename %s to %s: %v, want %q", c.addr, c.to, err, c.want)
		}
	}

	// A place read by a name it does not spell (an extractor that keys a prefix on): by hand.
	l := graph.NewLinker("t")
	l.Put(&graph.Fragment{Unit: "vars.tf", Tier: graph.Outline, Extractor: "x", Version: "1",
		Files:   []graph.File{{Path: "vars.tf", Digest: "d", Kind: "config"}},
		Anchors: []graph.AnchorFact{{Kind: graph.AnchorEnv, Name: "TF_VAR_region", Rel: graph.RelUses, Grade: graph.Declared, Span: graph.SpanOn(1, 11, 17)}}})
	if err := os.WriteFile(filepath.Join(root, "vars.tf"), []byte("variable \"region\" {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := planAnchorRename(l.Graph(), root, nil, "env:TF_VAR_region", "env:TF_VAR_region", "TF_VAR_zone", callform.MCP)
	if err == nil || !strings.Contains(err.Error(), "1 place that sets or reads env:TF_VAR_region does not spell its name as written (vars.tf:1); rename it there by hand") {
		t.Errorf("a place spelled otherwise: %v", err)
	}
}

// The proof fails when the graph after the edits still reads the old name, or does not read the
// new one at a planned site.
func TestAnchorProof(t *testing.T) {
	frag := func(names ...string) *graph.Graph {
		l := graph.NewLinker("t")
		f := &graph.Fragment{Unit: "a.env", Tier: graph.Outline, Extractor: "x", Version: "1", Files: []graph.File{{Path: "a.env", Digest: "d", Kind: "env"}}}
		for i, n := range names {
			f.Anchors = append(f.Anchors, graph.AnchorFact{Kind: graph.AnchorEnv, Name: n, Rel: graph.RelDefines, Grade: graph.Declared, Span: graph.SpanOn(i+1, 1, 1+len(n))})
		}
		l.Put(f)
		return l.Graph()
	}
	planned := map[string][]Edit{"a.env": {
		{Path: "a.env", Span: graph.SpanOn(1, 1, 4), Old: "A_B", New: "C_D"}, {Path: "a.env", Span: graph.SpanOn(2, 1, 4), Old: "A_B", New: "C_D"}}}
	p := &anchorPlan{oldID: "env:A_B", newID: "env:C_D", Edits: planned, planned: planned}
	// A candidate taken with the edits (line 3) may be read at the new name, or not.
	taken := []Candidate{{Path: "a.env", Span: graph.SpanOn(3, 1, 4), Old: "A_B", New: "C_D"}}
	for _, c := range []struct {
		g     *graph.Graph
		taken []Candidate
		ok    bool
		want  string
	}{
		{frag("C_D", "C_D"), nil, true, ""},
		{frag("C_D", "A_B"), nil, false, "env:A_B is still set at a.env:2"},
		{frag("C_D"), nil, false, "env:C_D: 2 sites planned, 1 found; planned but not found a.env:2:1"},
		{frag("C_D", "C_D", "C_D"), nil, false, "found but not planned a.env:3:1"},
		{frag("C_D", "C_D", "C_D"), taken, true, ""},
		{frag("C_D", "C_D"), taken, true, ""},
		{frag("C_D"), taken, false, "planned but not found a.env:2:1"},
	} {
		ok, why := p.prove(c.g, withTaken(planned, c.taken), c.taken)
		if ok != c.ok || !strings.Contains(why, c.want) {
			t.Errorf("prove = %v %q, want %v %q", ok, why, c.ok, c.want)
		}
	}
}

// wordSpans finds whole words only, on every line, and skips binary files.
func TestWordSpans(t *testing.T) {
	root := writeTree(t, map[string]string{"a.txt": "A_B and xA_B, A_BC, $A_B.\n`A_B`\n", "b.bin": "A_B\x00"})
	var got []string
	for _, s := range wordSpans(root, "a.txt", "A_B") {
		got = append(got, strconv.Itoa(s.Start.Line)+":"+strconv.Itoa(s.Start.Col))
	}
	if want := []string{"1:1", "1:22", "2:2"}; !slices.Equal(got, want) {
		t.Errorf("wordSpans = %v, want %v", got, want)
	}
	if s := wordSpans(root, "b.bin", "A_B"); s != nil {
		t.Errorf("binary file: %v", s)
	}
}
