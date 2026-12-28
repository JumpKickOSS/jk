package gograph

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

// TestMain gives the go command a private build cache: tests never write the user's.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "gograph-gocache-")
	if err != nil {
		panic(err)
	}
	os.Setenv("GOCACHE", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func needGo(t *testing.T) string {
	t.Helper()
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go binary on PATH")
	}
	return goBin
}

var offlineEnv = []string{"GOPROXY=off", "GOFLAGS=-mod=mod", "GOWORK=off"}

// goFiles is every .go file under dir, relative to root and slash-separated, sorted.
func goFiles(root, dir string) []string {
	var files []string
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".go") {
			rel, _ := filepath.Rel(root, p)
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	slices.Sort(files)
	return files
}

// fixture is the fixture module's facts, extracted once for the tests that read them: the host
// pass of a Member, the pack's entry point (every file of the fixture builds here).
var fixture = sync.OnceValues(func() (*Result, error) {
	root, _ := filepath.Abs("testdata")
	m := &Member{Env: offlineEnv, Root: root, Dir: filepath.Join(root, "mod"), Platforms: []string{}}
	return m.Extract(context.Background(), goFiles(root, filepath.Join(root, "mod")))
})

func extractFixture(t *testing.T) (*Result, map[string]*graph.Fragment) {
	t.Helper()
	needGo(t)
	res, err := fixture()
	if err != nil {
		t.Fatal(err)
	}
	units := map[string]*graph.Fragment{}
	for _, f := range res.Fragments {
		units[f.Unit] = f
	}
	return res, units
}

const (
	pkgSym = "go gomod example.com/geo . `example.com/geo/shapes`/"
)

func hasDecl(f *graph.Fragment, sym string, kind graph.DeclKind) *graph.Decl {
	for i := range f.Decls {
		if f.Decls[i].Symbol == sym && f.Decls[i].Kind == kind {
			return &f.Decls[i]
		}
	}
	return nil
}

func countRefs(f *graph.Fragment, from, to, rel string) int {
	n := 0
	for _, r := range f.Refs {
		if r.To == to && r.Rel == rel && (from == "*" || r.From == from) {
			n++
		}
	}
	return n
}

func TestFixtureDecls(t *testing.T) {
	res, units := extractFixture(t)
	for _, d := range res.Diagnostics {
		t.Errorf("diagnostic: %+v", d)
	}
	if len(units) != 3 {
		t.Fatalf("units %v", keys(units))
	}
	shapes := units["example.com/geo/shapes"]
	if shapes == nil {
		t.Fatalf("no shapes unit: %v", keys(units))
	}
	// The internal test variant is the unit: its files include shapes_test.go.
	var paths []string
	for _, f := range shapes.Files {
		paths = append(paths, f.Path)
		if !strings.HasPrefix(f.Digest, "sha256:") || f.Kind != "code" {
			t.Errorf("file %+v", f)
		}
	}
	if strings.Join(paths, ",") != "mod/shapes/chain.go,mod/shapes/shapes.go,mod/shapes/shapes_test.go" {
		t.Errorf("files %v", paths)
	}
	tests := []struct {
		sym      string
		kind     graph.DeclKind
		subkind  string
		parent   string
		vis      string
		doc      string
		tags     string
		line     int
		col, end int
	}{
		{pkgSym, graph.KindModule, "package", "", graph.VisPublic, "Package shapes measures shapes.", "", 2, 9, 15},
		{pkgSym + "Shape#", graph.KindInterface, "interface", "", graph.VisPublic, "Shape is anything with an area.", "", 13, 6, 11},
		{pkgSym + "Shape#Area().", graph.KindMethod, "interface-method", pkgSym + "Shape#", graph.VisPublic, "", "", 14, 2, 6},
		{pkgSym + "Square#", graph.KindType, "struct", "", graph.VisPublic, "Square has equal sides.", "", 19, 6, 12},
		{pkgSym + "Square#Side.", graph.KindField, "", pkgSym + "Square#", graph.VisPublic, "", "", 20, 2, 6},
		{pkgSym + "Square#Area().", graph.KindMethod, "", pkgSym + "Square#", graph.VisPublic, "Area of the square.", "", 24, 17, 21},
		{pkgSym + "Named#label.", graph.KindField, "", pkgSym + "Named#", graph.VisPackage, "", "", 34, 2, 7},
		{pkgSym + "Circle#Named.", graph.KindField, "embedded", pkgSym + "Circle#", graph.VisPublic, "", "", 42, 2, 7},
		{pkgSym + "Pi.", graph.KindConstant, "", "", graph.VisPublic, "Pi is close enough.", "", 10, 7, 9},
		{pkgSym + "Default.", graph.KindVariable, "", "", graph.VisPublic, "Default is the unit square.", "", 55, 5, 12},
		{pkgSym + "counter.", graph.KindVariable, "", "", graph.VisPackage, "", "", 57, 5, 12},
		{pkgSym + "Total().", graph.KindFunction, "", "", graph.VisPublic, "Total adds areas.", "", 60, 6, 11},
		{pkgSym + "Map().", graph.KindFunction, "", "", graph.VisPublic, "Map applies f to each.", "generic", 73, 6, 9},
		{pkgSym + "TestTotal().", graph.KindFunction, "", "", graph.VisPublic, "", "test", 5, 6, 15},
	}
	for _, tt := range tests {
		t.Run(tt.sym, func(t *testing.T) {
			d := hasDecl(shapes, tt.sym, tt.kind)
			if d == nil {
				t.Fatalf("no %s decl %s", tt.kind, tt.sym)
			}
			if d.Subkind != tt.subkind || d.Parent != tt.parent || d.Visibility != tt.vis || d.Doc != tt.doc || strings.Join(d.Tags, ",") != tt.tags {
				t.Errorf("got subkind=%q parent=%q vis=%q doc=%q tags=%v", d.Subkind, d.Parent, d.Visibility, d.Doc, d.Tags)
			}
			if d.Span != graph.SpanOn(tt.line, tt.col, tt.end) {
				t.Errorf("span %v, want %v", d.Span, graph.SpanOn(tt.line, tt.col, tt.end))
			}
			if d.Signature == "" || !d.Extent.Contains(d.Span.Start) {
				t.Errorf("signature %q extent %v", d.Signature, d.Extent)
			}
		})
	}
	xt := units["example.com/geo/shapes_test"]
	if xt == nil || hasDecl(xt, "go gomod example.com/geo . `example.com/geo/shapes_test`/ExampleTotal().", graph.KindFunction) == nil {
		t.Errorf("external test package: %+v", xt)
	}
}

func TestFixtureRefsAndRelations(t *testing.T) {
	_, units := extractFixture(t)
	shapes := units["example.com/geo/shapes"]
	app := units["example.com/geo/app"]
	xt := units["example.com/geo/shapes_test"]
	total := pkgSym + "Total()."
	tests := []struct {
		name     string
		f        *graph.Fragment
		from, to string
		rel      string
		want     int
	}{
		{"call from a test", shapes, pkgSym + "TestTotal().", total, graph.RelCall, 1},
		{"call across packages", xt, "go gomod example.com/geo . `example.com/geo/shapes_test`/ExampleTotal().", total, graph.RelCall, 1},
		{"interface method call", shapes, total, pkgSym + "Shape#Area().", graph.RelCall, 1},
		{"type use in a signature", shapes, total, pkgSym + "Shape#", graph.RelTypeRef, 1},
		{"write", shapes, total, pkgSym + "counter.", graph.RelWrite, 1},
		{"reads", shapes, pkgSym + "TestTotal().", pkgSym + "counter.", graph.RelRead, 2},
		{"const read", shapes, pkgSym + "Circle#Area().", pkgSym + "Pi.", graph.RelRead, 1},
		{"field reads", shapes, pkgSym + "Square#Area().", pkgSym + "Square#Side.", graph.RelRead, 2},
		{"composite literal key", shapes, pkgSym + "NewCircle().", pkgSym + "Named#label.", graph.RelRead, 1},
		{"var initialiser", shapes, pkgSym + "Default.", pkgSym + "Square#", graph.RelTypeRef, 1},
		{"stdlib call", shapes, pkgSym + "Square#String().", "go gomod std . fmt/Sprintf().", graph.RelCall, 1},
		{"stdlib const", shapes, "*", "go gomod std . math/Pi.", graph.RelRead, 1},
		{"import edge", shapes, "", "go gomod std . fmt/", graph.RelImport, 1},
		{"generic call", app, "go gomod example.com/geo . `example.com/geo/app`/main().", pkgSym + "Map().", graph.RelCall, 1},
		{"method value", app, "go gomod example.com/geo . `example.com/geo/app`/main().", pkgSym + "Shape#Name().", graph.RelReference, 1},
		{"implements, value receiver", shapes, pkgSym + "Square#", pkgSym + "Shape#", graph.RelImplements, 1},
		{"implements through promotion", shapes, pkgSym + "Circle#", pkgSym + "Shape#", graph.RelImplements, 1},
		{"implements a stdlib interface", shapes, pkgSym + "Square#", "go gomod std . fmt/Stringer#", graph.RelImplements, 1},
		{"implements error", shapes, pkgSym + "ErrEmpty#", "go gomod std . builtin/error#", graph.RelImplements, 1},
		{"Named alone is not a Shape", shapes, pkgSym + "Named#", pkgSym + "Shape#", graph.RelImplements, 0},
		{"overrides", shapes, pkgSym + "Square#Area().", pkgSym + "Shape#Area().", graph.RelOverrides, 1},
		{"embeds", shapes, pkgSym + "Circle#", pkgSym + "Named#", "embeds", 1},
		{"promotes", shapes, pkgSym + "Circle#", pkgSym + "Named#Name().", "promotes", 1},
		// A use of a declaration inside its own body: through the receiver, another value of the
		// type and a closure (3), and a function calling itself.
		{"method calling itself", shapes, pkgSym + "Link#Depth().", pkgSym + "Link#Depth().", graph.RelCall, 3},
		{"function calling itself", shapes, pkgSym + "Count().", pkgSym + "Count().", graph.RelCall, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := countRefs(tt.f, tt.from, tt.to, tt.rel); got != tt.want {
				t.Errorf("%d %s refs %s -> %s, want %d", got, tt.rel, tt.from, tt.to, tt.want)
				for _, r := range tt.f.Refs {
					if r.To == tt.to {
						t.Logf("  have %s %s -> %s at %v", r.Rel, r.From, r.To, r.Span)
					}
				}
			}
		})
	}
	// The span of a reference is the identifier's, in byte columns.
	for _, r := range shapes.Refs {
		if r.To == pkgSym+"counter." && r.Rel == graph.RelWrite {
			if r.Span != graph.SpanOn(64, 2, 9) || shapes.Files[r.File].Path != "mod/shapes/shapes.go" {
				t.Errorf("write span %v in %s", r.Span, shapes.Files[r.File].Path)
			}
		}
	}
}

func TestFragmentsValidateAndRoundTrip(t *testing.T) {
	res, _ := extractFixture(t)
	for _, f := range res.Fragments {
		if err := f.Validate(); err != nil {
			t.Errorf("%s: %v", f.Unit, err)
		}
		b, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		var back graph.Fragment
		if err := json.Unmarshal(b, &back); err != nil {
			t.Fatalf("%s: %v", f.Unit, err)
		}
		b2, _ := json.Marshal(&back)
		if string(b) != string(b2) {
			t.Errorf("%s: round trip changed the fragment", f.Unit)
		}
	}
	// Linked together, the fragments resolve.
	l := graph.NewLinker("test")
	for _, f := range res.Fragments {
		if err := l.Put(f); err != nil {
			t.Fatal(err)
		}
	}
}

// One real package of this repository: internal/cas.
func TestRealPackageCAS(t *testing.T) {
	goBin := needGo(t)
	if testing.Short() {
		t.Skip("lists and type-checks a real package")
	}
	repo, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	m := &Member{GoBin: goBin, Env: []string{"GOPROXY=off", "GOFLAGS=-mod=mod"}, Root: repo, Dir: repo, Platforms: []string{}}
	res, err := m.Extract(context.Background(), goFiles(repo, filepath.Join(repo, "internal", "cas")))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Diagnostics) > 0 {
		t.Errorf("diagnostics: %+v", res.Diagnostics)
	}
	var cas *graph.Fragment
	for _, f := range res.Fragments {
		if f.Unit == "jumpkick.build/jk/internal/cas" {
			cas = f
		}
	}
	if cas == nil {
		t.Fatal("no cas fragment")
	}
	p := "go gomod jumpkick.build/jk . `jumpkick.build/jk/internal/cas`/"
	for _, want := range []struct {
		sym  string
		kind graph.DeclKind
	}{
		{p + "Store#", graph.KindType},
		{p + "Store#Put().", graph.KindMethod},
		{p + "Store#Materialize().", graph.KindMethod},
		{p + "Digest#", graph.KindType},
		{p + "ParseDigest().", graph.KindFunction},
		{p + "ErrNotFound.", graph.KindVariable},
		{p + "CloneMinBytes.", graph.KindConstant},
		{p + "WriteFileAtomic().", graph.KindFunction},
	} {
		if hasDecl(cas, want.sym, want.kind) == nil {
			t.Errorf("no %s %s", want.kind, want.sym)
		}
	}
	// Digest implements fmt.Stringer and encoding.TextMarshaler; *MismatchError implements error.
	for _, want := range []struct{ from, to, rel string }{
		{p + "Digest#", "go gomod std . fmt/Stringer#", graph.RelImplements},
		{p + "MismatchError#", "go gomod std . builtin/error#", graph.RelImplements},
	} {
		if countRefs(cas, want.from, want.to, want.rel) != 1 {
			t.Errorf("no %s %s -> %s", want.rel, want.from, want.to)
		}
	}
	// ParseDigest is called from inside the package and its tests.
	calls := countRefs(cas, "*", p+"ParseDigest().", graph.RelCall)
	if calls < 3 {
		t.Errorf("ParseDigest called %d times", calls)
	}
	if err := cas.Validate(); err != nil {
		t.Error(err)
	}
	t.Logf("internal/cas: %d files, %d decls, %d refs; ParseDigest called %d times", len(cas.Files), len(cas.Decls), len(cas.Refs), calls)
}

func keys(m map[string]*graph.Fragment) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestLocation(t *testing.T) {
	rs := &runState{root: filepath.FromSlash("/ws")}
	abs := filepath.FromSlash("/ws/mod/a.go")
	tests := []struct {
		pos       string
		none      bool
		file      string // suffix
		line, col int
	}{
		{pos: "", none: true},
		{pos: "-", none: true},
		{pos: abs + ":12:7", file: "mod/a.go", line: 12, col: 7},
		{pos: abs + ":12", file: "mod/a.go", line: 12},
		{pos: abs, file: "mod/a.go"},
		{pos: `C:\ws\x.go:3:4`, file: filepath.ToSlash(`C:\ws\x.go`), line: 3, col: 4},
	}
	for _, tt := range tests {
		t.Run(tt.pos, func(t *testing.T) {
			got := rs.location(tt.pos)
			if tt.none {
				if got != nil {
					t.Fatalf("got %+v, want nil", got)
				}
				return
			}
			if got == nil || got.Line != tt.line || got.Col != tt.col || !strings.HasSuffix(got.File, tt.file) {
				t.Fatalf("got %+v, want %s:%d:%d", got, tt.file, tt.line, tt.col)
			}
		})
	}
}

func TestGoBinDir(t *testing.T) {
	tests := []struct{ in, want string }{
		{"", ""},
		{"go", ""},
		{filepath.FromSlash("/opt/go/bin/go"), filepath.FromSlash("/opt/go/bin")},
	}
	for _, tt := range tests {
		if got := goBinDir(tt.in); got != tt.want {
			t.Errorf("goBinDir(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// An explicit GoBin works when no go is on this process's PATH: go/packages starts "go" by name.
func TestGoBinNotOnPath(t *testing.T) {
	goBin := needGo(t)
	if r, err := filepath.EvalSymlinks(goBin); err == nil {
		goBin = r
	}
	t.Setenv("PATH", t.TempDir())
	root, _ := filepath.Abs("testdata")
	m := &Member{GoBin: goBin, Env: offlineEnv, Root: root, Dir: filepath.Join(root, "mod"), Platforms: []string{}}
	res, err := m.Extract(context.Background(), goFiles(root, filepath.Join(root, "mod", "shapes")))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Fragments) == 0 {
		t.Fatalf("no fragments; diagnostics %+v", res.Diagnostics)
	}
	if got := os.Getenv("PATH"); strings.Contains(got, filepath.Dir(goBin)) {
		t.Errorf("PATH not restored: %q", got)
	}
}

// The go command a member runs is its GoBin's own install, whatever install the environment's
// GOROOT names: the environment rule holds without running go, and an exact pass under the
// GOROOT of another install (an empty directory here) still reads the member.
func TestMemberRunsItsOwnGoroot(t *testing.T) {
	root := filepath.Join("opt", "go1.27.4")
	other := filepath.Join("usr", "local", "go1.27.3")
	m := &Member{GoBin: filepath.Join(root, "bin", "go"), Env: []string{"GOROOT=" + other, "GOTOOLDIR=" + other}}
	goroot, tooldir := "", ""
	for _, kv := range m.env("GOFLAGS=-mod=mod") {
		if v, ok := strings.CutPrefix(kv, "GOROOT="); ok {
			goroot = v
		}
		if v, ok := strings.CutPrefix(kv, "GOTOOLDIR="); ok {
			tooldir = v
		}
	}
	if goroot != root || tooldir != "" {
		t.Errorf("GOROOT %q GOTOOLDIR %q, want %q and none", goroot, tooldir, root)
	}

	if testing.Short() {
		return
	}
	goBin := needGo(t)
	if r, err := filepath.EvalSymlinks(goBin); err == nil {
		goBin = r
	}
	dir, _ := filepath.Abs("testdata")
	env := append(slices.Clone(offlineEnv), "GOROOT="+t.TempDir())
	m = &Member{GoBin: goBin, Env: env, Root: dir, Dir: filepath.Join(dir, "mod"), Platforms: []string{}}
	res, err := m.Extract(context.Background(), goFiles(dir, filepath.Join(dir, "mod", "shapes")))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Fragments) == 0 || len(res.Diagnostics) > 0 {
		t.Fatalf("%d fragments; diagnostics %+v", len(res.Fragments), res.Diagnostics)
	}
}
