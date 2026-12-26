package gograph

import (
	"bytes"
	"context"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

// memberTree copies the fixture module to a fresh directory, with a package that implements
// shapes.Shape without importing shapes, a file only another platform builds, one behind a tag,
// one behind a tag on another platform only, and a fixture under testdata.
func memberTree(t *testing.T) (string, []string) {
	t.Helper()
	root := t.TempDir()
	src, _ := filepath.Abs(filepath.Join("testdata", "mod"))
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return writeTo(root, filepath.ToSlash(rel), string(b))
	})
	if err != nil {
		t.Fatal(err)
	}
	other := "windows"
	if runtime.GOOS == "windows" {
		other = "linux"
	}
	extra := map[string]string{
		"disc/disc.go":               "package disc\n\n// Disc is a shape no one imports shapes for.\ntype Disc struct{ R float64 }\n\n// Area of the disc.\nfunc (d Disc) Area() float64 { return 3 * d.R * d.R }\n\n// Name of the disc.\nfunc (d Disc) Name() string { return \"disc\" }\n",
		"disc/plat_" + other + ".go": "package disc\n\n// PlatOnly is built on " + other + " only.\nfunc PlatOnly() float64 { return Disc{R: 1}.Area() }\n",
		"disc/tagged.go":             "//go:build integration\n\npackage disc\n\n// Tagged is built with -tags=integration only.\nfunc Tagged() string { return Disc{}.Name() }\n",
		"disc/testdata/fixture.go":   "package fixture\n\nfunc Fixture() {}\n",
		// A tag and a platform: neither the other platform's pass nor a tag pass here builds it.
		"disc/bench.go": "//go:build bench && " + other + "\n\npackage disc\n\n// Bench is built with -tags=bench on " + other + " only.\nfunc Bench() float64 { return Disc{R: 2}.Area() }\n",
	}
	for p, body := range extra {
		if err := writeTo(root, p, body); err != nil {
			t.Fatal(err)
		}
	}
	var files []string
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".go") {
			rel, _ := filepath.Rel(root, p)
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	slices.Sort(files)
	return root, files
}

func writeTo(root, rel, body string) error {
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(body), 0o644)
}

// byFile is every fact of a result keyed by file (binary form of each file's part), so results
// that split the same facts into different units compare equal.
func byFile(t *testing.T, frags []*graph.Fragment) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	for _, f := range frags {
		for _, part := range f.SplitByFile() {
			part.Unit = ""
			part.Canonicalize()
			b, err := part.MarshalBinary()
			if err != nil {
				t.Fatal(err)
			}
			out[part.Files[0].Path] = b
		}
	}
	return out
}

// TestMemberPasses: a Member answers every file of the member, the other platform's, the
// tagged one and the one tagged for the other platform through their passes, the never-built
// fixture as such, the implements edge to an interface of a package the type's does not import;
// and later calls check again only what an edit changed, answering as a fresh Member does.
func TestMemberPasses(t *testing.T) {
	goBin := needGo(t)
	root, files := memberTree(t)
	ctx := context.Background()
	other := "windows"
	if runtime.GOOS == "windows" {
		other = "linux"
	}
	m := &Member{GoBin: goBin, Env: offlineEnv, Root: root, Dir: root, Platforms: []string{other}}
	res, err := m.Extract(ctx, files)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range res.Diagnostics {
		t.Errorf("diagnostic: %+v", d)
	}
	got := byFile(t, res.Fragments)
	nb := got["disc/testdata/fixture.go"]
	delete(got, "disc/testdata/fixture.go")
	if nb == nil {
		t.Error("the testdata fixture is not reported as never built")
	}
	want := slices.DeleteFunc(slices.Clone(files), func(f string) bool { return f == "disc/testdata/fixture.go" })
	if !slices.Equal(keys2(got), want) {
		t.Fatalf("files: got %v, want %v", keys2(got), want)
	}
	// The other platform's file and the tagged one carry their facts.
	disc := "go gomod example.com/geo . `example.com/geo/disc`/"
	for _, want := range []struct{ from, to string }{
		{disc + "PlatOnly().", disc + "Disc#Area()."},
		{disc + "Tagged().", disc + "Disc#Name()."},
		{disc + "Bench().", disc + "Disc#Area()."},
	} {
		calls := 0
		for _, f := range res.Fragments {
			calls += countRefs(f, want.from, want.to, graph.RelCall)
		}
		if calls != 1 {
			t.Errorf("%d calls %s -> %s, want 1", calls, want.from, want.to)
		}
	}
	// The cross-package implements edge came from the summaries.
	found := false
	for _, f := range res.Fragments {
		for _, r := range f.Refs {
			if r.Rel == graph.RelImplements && strings.Contains(r.From, "disc`/Disc#") && strings.Contains(r.To, "shapes`/Shape#") {
				found = true
			}
		}
	}
	if !found {
		t.Error("Disc implements shapes.Shape is missing")
	}
	passes := m.LastPasses()
	if len(passes) != 4 { // host, GOOS=other, -tags=integration, GOOS=other -tags=bench
		t.Fatalf("passes %v", passes)
	}

	// Nothing changed: nothing is checked again, and the answer is the same.
	res2, err := m.Extract(ctx, files)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range m.LastPasses() {
		if p.Checked != 0 {
			t.Errorf("unchanged tree checked again: %s", p)
		}
	}
	if !equalFacts(byFile(t, res.Fragments), byFile(t, res2.Fragments)) {
		t.Error("a cached answer differs")
	}

	// A comment at the end of shapes.go changes its file but not its export data: only shapes
	// is checked again (its test variant and external test), not app or disc.
	appendTo(t, filepath.Join(root, "shapes", "shapes.go"), "\n// tail\n")
	res3, err := m.Extract(ctx, files)
	if err != nil {
		t.Fatal(err)
	}
	host3 := hostPass(m)
	if host3.Pass != "host" || host3.Checked == 0 || host3.Checked >= host3.Packages {
		t.Errorf("after a comment edit: %s", host3)
	}
	fresh := &Member{GoBin: goBin, Env: offlineEnv, Root: root, Dir: root, Platforms: []string{other}}
	res4, err := fresh.Extract(ctx, files)
	if err != nil {
		t.Fatal(err)
	}
	if !equalFacts(byFile(t, res3.Fragments), byFile(t, res4.Fragments)) {
		t.Error("the incremental answer differs from a fresh one")
	}

	// An API change (a new method) changes the export data: its importers are checked again.
	appendTo(t, filepath.Join(root, "shapes", "shapes.go"), "\n// Perimeter of the square.\nfunc (s Square) Perimeter() float64 { return 4 * s.Side }\n")
	res5, err := m.Extract(ctx, files)
	if err != nil {
		t.Fatal(err)
	}
	if h := hostPass(m); h.Checked < 2 {
		t.Errorf("after an API change: %s", h)
	}
	fresh = &Member{GoBin: goBin, Env: offlineEnv, Root: root, Dir: root, Platforms: []string{other}}
	res6, err := fresh.Extract(ctx, files)
	if err != nil {
		t.Fatal(err)
	}
	if !equalFacts(byFile(t, res5.Fragments), byFile(t, res6.Fragments)) {
		t.Error("the incremental answer after an API change differs from a fresh one")
	}
}

func hostPass(m *Member) PassStat {
	for _, p := range m.LastPasses() {
		if p.Pass == "host" {
			return p
		}
	}
	return PassStat{}
}

func appendTo(t *testing.T, p, text string) {
	t.Helper()
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

func equalFacts(a, b map[string][]byte) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if !bytes.Equal(v, b[k]) {
			return false
		}
	}
	return true
}

func keys2(m map[string][]byte) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func TestModuleOfAndBuildTags(t *testing.T) {
	root := t.TempDir()
	mk := func(p, text string) {
		t.Helper()
		if err := writeTo(root, p, text); err != nil {
			t.Fatal(err)
		}
	}
	mk("go.mod", "module m\n")
	mk("e2e/testdata/fx/go.mod", "module fx\n")
	mk("a/race_test.go", "//go:build race && !windows\n\npackage a\n")
	mk("a/it_test.go", "// Copyright\n//go:build integration || (linux && go1.22)\n\npackage a\n")
	mk("a/plain.go", "package a\n\n//go:build late\n")
	hasMod := map[string]bool{}
	for _, tc := range []struct {
		pkg, mod string
		ok       bool
	}{
		{".", root, true},
		{"a", root, true},
		{"x/testdata", root, false},
		{"x/_skip/y", root, false},
		{".hidden", root, false},
		{"e2e/testdata/fx", filepath.Join(root, "e2e/testdata/fx"), true},
		{"e2e/testdata/fx/sub", filepath.Join(root, "e2e/testdata/fx"), true},
		{"e2e/testdata/fx/testdata", filepath.Join(root, "e2e/testdata/fx"), false},
	} {
		mod, ok := ModuleOf(root, filepath.Join(root, filepath.FromSlash(tc.pkg)), hasMod)
		if mod != tc.mod || ok != tc.ok {
			t.Errorf("ModuleOf(%s) = %s %v, want %s %v", tc.pkg, mod, ok, tc.mod, tc.ok)
		}
	}
	if mod, _ := ModuleOf(filepath.Join(root, "a"), root, hasMod); mod != "" {
		t.Errorf("outside the member: %q", mod)
	}
	got := BuildTags(root, map[string]bool{"a/race_test.go": true, "a/it_test.go": true, "a/plain.go": true})
	if !slices.Equal(got, []string{"integration", "race"}) {
		t.Errorf("BuildTags = %v", got)
	}
	f := NeverBuilt(root, []string{"a/plain.go", "missing.go"})
	if f == nil || len(f.Files) != 1 || f.Files[0].Digest == "" || f.Tier != graph.Exact {
		t.Errorf("NeverBuilt %+v", f)
	}
	if NeverBuilt(root, nil) != nil {
		t.Error("NeverBuilt of nothing")
	}
}

// A type error in a file only a tag pass builds is reported, located in that file, as the host
// pass reports its own; before, the other passes dropped them (G4).
func TestTagPassReportsTypeErrors(t *testing.T) {
	goBin := needGo(t)
	root, files := memberTree(t)
	if err := writeTo(root, "disc/tagged.go", "//go:build integration\n\npackage disc\n\nfunc Tagged() string { return undefinedName }\n"); err != nil {
		t.Fatal(err)
	}
	m := &Member{GoBin: goBin, Env: offlineEnv, Root: root, Dir: root}
	for range 2 { // the second run answers from the member's cache
		res, err := m.Extract(context.Background(), files)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, d := range res.Diagnostics {
			if d.Location != nil && d.Location.File == "disc/tagged.go" && strings.Contains(d.Message, "undefinedName") {
				found = true
			}
		}
		if !found {
			t.Fatalf("no diagnostic for disc/tagged.go: %+v", res.Diagnostics)
		}
	}
}

// ExtractHost answers the files this platform builds, from the host pass alone, says it left the
// others, and is no answer a later Extract reuses: that one reads every file, as a cold one does.
// The member's tags are its builds' (jk.toml's [go] tags): the host pass reads a file only they
// build as the build does, from export data, and no tag pass is planned for it; a file that needs
// another tag as well gets a tag pass with both.
func TestMemberTags(t *testing.T) {
	goBin := needGo(t)
	root, files := memberTree(t)
	other := "windows"
	if runtime.GOOS == "windows" {
		other = "linux"
	}
	m := &Member{GoBin: goBin, Env: offlineEnv, Root: root, Dir: root, Platforms: []string{other}, Tags: []string{"integration"}}
	ctx := context.Background()
	quick, err := m.ExtractHost(ctx, files)
	if err != nil {
		t.Fatal(err)
	}
	if byFile(t, quick.Fragments)["disc/tagged.go"] == nil {
		t.Error("the host pass with the member's tags does not read disc/tagged.go")
	}
	res, err := m.Extract(ctx, files)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range res.Diagnostics {
		t.Errorf("diagnostic: %+v", d)
	}
	var names []string
	for _, p := range m.LastPasses() {
		names = append(names, p.Pass)
	}
	slices.Sort(names)
	if want := []string{"GOOS=" + other, "GOOS=" + other + " -tags=bench,integration", "host"}; !slices.Equal(names, want) {
		t.Errorf("passes %v, want %v", names, want)
	}
}

func TestExtractHostFirst(t *testing.T) {
	goBin := needGo(t)
	root, files := memberTree(t)
	m := &Member{GoBin: goBin, Env: offlineEnv, Root: root, Dir: root}
	ctx := context.Background()
	quick, err := m.ExtractHost(ctx, files)
	if err != nil {
		t.Fatal(err)
	}
	got := byFile(t, quick.Fragments)
	if !quick.Partial {
		t.Error("a host-only answer that left files says it is whole")
	}
	for _, f := range []string{"disc/disc.go", "shapes/shapes.go"} {
		if got[f] == nil {
			t.Errorf("the host-only answer lacks %s", f)
		}
	}
	for f := range got {
		if strings.HasPrefix(f, "disc/plat_") || f == "disc/tagged.go" {
			t.Errorf("the host-only answer has %s, which only another pass reads", f)
		}
	}
	if passes := m.LastPasses(); len(passes) != 1 || passes[0].Pass != "host" {
		t.Errorf("passes %v, want the host pass alone", passes)
	}
	m.cmu.Lock()
	warming := len(m.warming)
	m.cmu.Unlock()
	if warming != 1 {
		t.Errorf("%d modules' other listings started by the host-only call, want 1", warming)
	}
	full, err := m.Extract(ctx, files)
	m.cmu.Lock()
	warming = len(m.warming)
	m.cmu.Unlock()
	if warming != 0 {
		t.Errorf("the full call left %d warming listings", warming)
	}
	if err != nil {
		t.Fatal(err)
	}
	cold, err := (&Member{GoBin: goBin, Env: offlineEnv, Root: root, Dir: root}).Extract(ctx, files)
	if err != nil {
		t.Fatal(err)
	}
	if full.Partial || cold.Partial {
		t.Error("a full answer says it is partial")
	}
	fb, cb := byFile(t, full.Fragments), byFile(t, cold.Fragments)
	if len(fb) != len(cb) || len(fb) <= len(got) {
		t.Errorf("full after host-only: %d files, cold: %d, host-only: %d", len(fb), len(cb), len(got))
	}
	for f, b := range cb {
		if !bytes.Equal(fb[f], b) {
			t.Errorf("%s: the full answer after a host-only one differs from a cold one", f)
		}
	}
}

// What a member keeps from pass to pass (jkd keeps one per workspace, whether its graph is loaded or
// not) holds none of the export data it was read from: a name cut out of a file's text would hold
// all of it.
func TestAMemberKeepsNoExportData(t *testing.T) {
	goBin := needGo(t)
	root := t.TempDir()
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/keeps\n\ngo 1.21\n")
	write("a.go", "package keeps\n\nimport \"net/http\"\n\n// H answers.\ntype H struct{ http.ResponseWriter }\n\nfunc (H) ServeHTTP(http.ResponseWriter, *http.Request) {}\n")
	m := &Member{GoBin: goBin, Env: offlineEnv, Root: root, Dir: root, Platforms: []string{}}
	if _, err := m.ExtractHost(context.Background(), []string{"a.go"}); err != nil {
		t.Fatal(err)
	}
	m.cmu.Lock()
	warming := slices.Collect(maps.Values(m.warming))
	m.cmu.Unlock()
	for _, w := range warming {
		<-w
	}
	live := func() uint64 {
		runtime.GC()
		runtime.GC()
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		return ms.HeapAlloc
	}
	with := live()
	n := len(m.cache)
	m.cache = nil
	without := live()
	runtime.KeepAlive(m)
	held := int64(with) - int64(without)
	t.Logf("%d packages' summaries hold %d KiB", n, held>>10)
	if n < 20 {
		t.Fatalf("%d packages kept: net/http's dependencies are not among them", n)
	}
	if held > 512<<10 { // 68 KiB with copies, 1,456 without
		t.Errorf("a member's summaries of %d packages hold %d KiB", n, held>>10)
	}
}

// ExtractBuilt (a call no question asked for) reads the member's own module and leaves a nested
// module out, partial, unless its last answer still holds; a later Extract reads it, and the
// next ExtractBuilt reuses that answer (JK-6NK8C: the refresh after a build compiled sentry-go's
// 17 nested modules from cold after jk test had returned).
func TestExtractBuiltLeavesNestedModules(t *testing.T) {
	goBin := needGo(t)
	root, files := memberTree(t)
	for p, body := range map[string]string{
		"nested/go.mod":   "module example.com/nested\n\ngo 1.22\n",
		"nested/n/n.go":   "package n\n\n// N is in a nested module.\nfunc N() int { return 1 }\n",
		"nested/n/use.go": "package n\n\n// M calls N.\nfunc M() int { return N() }\n",
	} {
		if err := writeTo(root, p, body); err != nil {
			t.Fatal(err)
		}
	}
	files = append(files, "nested/n/n.go", "nested/n/use.go")
	ctx := context.Background()
	m := &Member{GoBin: goBin, Env: offlineEnv, Root: root, Dir: root}
	modules := func() []string {
		var out []string
		for _, p := range m.LastPasses() {
			if !slices.Contains(out, p.Module) {
				out = append(out, p.Module)
			}
		}
		return out
	}
	bg, err := m.ExtractBuilt(ctx, files, false)
	if err != nil {
		t.Fatal(err)
	}
	got := byFile(t, bg.Fragments)
	if !bg.Partial || got["nested/n/n.go"] != nil || got["disc/disc.go"] == nil {
		t.Errorf("background: partial %v, nested %v, own module %v", bg.Partial, got["nested/n/n.go"] != nil, got["disc/disc.go"] != nil)
	}
	if mods := modules(); slices.Contains(mods, "nested") {
		t.Errorf("the background call ran passes of the nested module: %v", mods)
	}
	full, err := m.Extract(ctx, files)
	if err != nil {
		t.Fatal(err)
	}
	if full.Partial || byFile(t, full.Fragments)["nested/n/n.go"] == nil {
		t.Errorf("the full call after it: partial %v, nested read %v", full.Partial, byFile(t, full.Fragments)["nested/n/n.go"] != nil)
	}
	if mods := modules(); !slices.Contains(mods, "nested") {
		t.Errorf("the full call ran no pass of the nested module: %v", mods)
	}
	again, err := m.ExtractBuilt(ctx, files, false)
	if err != nil {
		t.Fatal(err)
	}
	if again.Partial || byFile(t, again.Fragments)["nested/n/n.go"] == nil {
		t.Errorf("a background call after the full one: partial %v, nested answered %v (its answer holds)", again.Partial, byFile(t, again.Fragments)["nested/n/n.go"] != nil)
	}
	if mods := modules(); slices.Contains(mods, "nested") {
		t.Errorf("the nested module's held answer ran passes again: %v", mods)
	}
}

// TestFileThatDoesNotParse: a declaration the parser left without an end (a parameter list never
// closed) fails nothing: its package's facts, and the module's other packages', are answered.
func TestFileThatDoesNotParse(t *testing.T) {
	goBin := needGo(t)
	root := t.TempDir()
	tree := map[string]string{
		"go.mod":      "module example.com/m\n\ngo 1.24\n",
		"a/a.go":      "package a\n\nfunc A() int { return 1 }\n",
		"a/broken.go": "package a\n\nfunc Broken( {\n",
		"b/b.go":      "package b\n\nfunc B() int { return 2 }\n",
		"c/c.go":      "package c\n\nimport \"example.com/m/b\"\n\nfunc C() int { return b.B() }\n",
	}
	for p, body := range tree {
		if err := writeTo(root, p, body); err != nil {
			t.Fatal(err)
		}
	}
	m := &Member{GoBin: goBin, Env: offlineEnv, Root: root, Dir: root}
	res, err := m.Extract(context.Background(), []string{"a/a.go", "a/broken.go", "b/b.go", "c/c.go"})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range res.Fragments {
		if err := f.Validate(); err != nil {
			t.Errorf("fragment %s: %v", f.Unit, err)
		}
	}
	got := byFile(t, res.Fragments)
	for _, p := range []string{"a/a.go", "b/b.go", "c/c.go"} {
		if got[p] == nil {
			t.Errorf("no facts of %s", p)
		}
	}
	if len(res.Diagnostics) == 0 {
		t.Error("the file that does not parse is not reported")
	}
}
