package e2e

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/pack"
)

// Java's exact graph facts come from the compile the build runs (report jk:graph): after a
// build, a question about the fixture is answered exactly and completely, overloads apart by
// signature, calls through the interface listed for an implementation, the annotation's uses
// and constructors found, every site at the name's own span. An edit not yet built is answered
// from the syntactic tier for that file until the next build.
func TestJavaExactGraph(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javagraph")
	r := firstJavaBuild(t, e, dir, "build")
	if r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	report, err := e.graphReport("impl:java:compile")
	if err != nil {
		t.Fatalf("the compile kept no graph report: %v", err)
	}
	noFactsUnder(t, filepath.Join(dir, "target"))
	if n := strings.Count(string(report), "\n"); n != 3 {
		t.Errorf("impl's report has %d fragments, want 3 (one per source):\n%s", n, report)
	}

	// ask answers q in -O jsonl: the summary, and every site as "file:line holder".
	ask := func(q ...string) (map[string]any, []string) {
		t.Helper()
		r := e.jk(dir, append([]string{"-O", "jsonl", "code"}, q...)...)
		sum := summaryOf(t, r, "graph-"+q[0])
		var sites []string
		for _, ev := range events(t, r.stdout) {
			if ev["type"] == "graph-site" {
				sites = append(sites, fmt.Sprintf("%v:%v %v", ev["file"], ev["line"], ev["holder"]))
			}
		}
		return sum, sites
	}
	exact := func(what string, sum map[string]any) {
		t.Helper()
		if sum["tier"] != "exact" || sum["complete"] != true {
			t.Errorf("%s: tier %v complete %v, want exact and complete (%v)", what, sum["tier"], sum["complete"], sum["note"])
		}
	}
	has := func(what string, sites []string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(strings.Join(sites, "\n"), w) {
				t.Errorf("%s: no site %q in\n%s", what, w, strings.Join(sites, "\n"))
			}
		}
	}

	sum, sites := ask("usages", "Area.of(Shape)")
	exact("one overload", sum)
	has("Area.of(Shape)", sites, "impl/src/main/java/shapes/impl/Gallery.java:12", "api/src/main/java/shapes/api/Area.java:14", "impl/src/main/java/shapes/impl/Gallery.java:7")
	if strings.Contains(strings.Join(sites, "\n"), "Gallery.java:13") {
		t.Errorf("Area.of(Shape) lists the call of Area.of(Shape, Shape):\n%s", strings.Join(sites, "\n"))
	}
	if b, err := e.graphReport("impl:java:compile-fixtures"); err != nil || !strings.Contains(string(b), "src/fixtures/java/shapes/impl/Shapes.java") {
		t.Errorf("no fixtures report with Shapes.java (%v):\n%s", err, b)
	}
	if r := e.jk(dir, "-O", "jsonl", "code", "outline", "impl/src/fixtures/java/shapes/impl/Shapes.java"); !strings.Contains(r.stdout, `"tier":"exact"`) {
		t.Errorf("a fixtures source is not exact: %s", tail(r.stdout, 3))
	}
	sum, sites = ask("usages", "Area.of")
	exact("every overload", sum)
	has("Area.of", sites, "Gallery.java:13", "Gallery.java:14", "Gallery.java:15", "Area.java:19", "Area.java:24")

	// A method calling itself: the call in its own body is a use.
	sum, sites = ask("usages", "Area.depth")
	exact("a method calling itself", sum)
	has("Area.depth", sites, "api/src/main/java/shapes/api/Area.java:29")

	sum, sites = ask("usages", "Square.area")
	exact("an implementation", sum)
	has("Square.area through Shape.area", sites, "impl/src/main/java/shapes/impl/Gallery.java:22", "api/src/main/java/shapes/api/Shape.java:9")

	sum, sites = ask("usages", "Measured")
	exact("an annotation", sum)
	has("Measured", sites, "impl/src/main/java/shapes/impl/Circle.java:6")

	sum, sites = ask("usages", "Square.Square(double)")
	exact("a constructor", sum)
	has("new Square(double)", sites, "Gallery.java:11", "Square.java:14", "Square.java:24")

	r = e.jk(dir, "code", "outline", "impl/src/main/java/shapes/impl/Square.java")
	if r.code != 0 || !strings.Contains(r.stdout, "public Square(double side)") || !strings.Contains(r.stdout, "tier exact") {
		t.Errorf("outline: %s", r)
	}

	// An edit not built yet, asked without the fresh step: that file answers from its syntactic
	// facts, and the answer says so (TestJavaFreshFactsOnAsk asks with it).
	gallery := filepath.Join(dir, "impl/src/main/java/shapes/impl/Gallery.java")
	b, _ := os.ReadFile(gallery)
	write(t, gallery, string(b)+"// edited\n")
	sum, _ = ask("usages", "Area.of(Shape)", "--no-fresh")
	if sum["tier"] == "exact" || sum["complete"] == true {
		t.Errorf("an unbuilt edit: tier %v complete %v (%v)", sum["tier"], sum["complete"], sum["note"])
	}
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build after the edit: %s", r)
	}
	sum, sites = ask("usages", "Area.of(Shape)")
	exact("after the build", sum)
	has("after the build", sites, "impl/src/main/java/shapes/impl/Gallery.java:12")
}

// An ABI edit recompiles the dependents; the report lines of sources whose facts did not change
// stay byte-identical, so the graph relinks nothing for them.
func TestJavaGraphReportStable(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javagraph")
	if r := firstJavaBuild(t, e, dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	read := func() map[string]bool {
		b, err := e.graphReport("impl:java:compile")
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			out[l] = true
		}
		return out
	}
	before := read()
	area := filepath.Join(dir, "api/src/main/java/shapes/api/Area.java")
	b, _ := os.ReadFile(area)
	i := strings.LastIndex(string(b), "}")
	write(t, area, string(b[:i])+"    public static int probe() {\n        return 1;\n    }\n}\n")
	r := e.jk(dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("ABI edit: %s", r)
	}
	if st := stepStatuses(t, r.stdout); st["impl java:compile"] != "succeeded" {
		t.Fatalf("impl was not compiled again: %v", st)
	}
	after := read()
	noFactsUnder(t, filepath.Join(dir, "target"))
	for l := range after {
		if !before[l] {
			t.Errorf("a line changed though its source did not:\n%s", l)
			for o := range before {
				if strings.HasPrefix(o, l[:40]) {
					t.Logf("was:\n%s", o)
				}
			}
		}
	}
}

// A body edit that changes no class file (whitespace inside a line) still leaves the edited
// source's report line on its new content: its facts are current, so the graph does not fall back
// to the syntactic tier for the file (and relink every file that names its members by name).
func TestJavaGraphBodyEditKeepsFactsCurrent(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javagraph")
	if r := firstJavaBuild(t, e, dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	area := filepath.Join(dir, "api/src/main/java/shapes/api/Area.java")
	b, _ := os.ReadFile(area)
	edited := strings.Replace(string(b), "return ", "return  ", 1)
	write(t, area, edited)
	r := e.jk(dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("body edit: %s", r)
	}
	t.Logf("steps: %v", stepStatuses(t, r.stdout))
	report, err := e.graphReport("api:java:compile")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(edited))
	want := `"digest":"sha256:` + hex.EncodeToString(sum[:]) + `"`
	for _, l := range strings.Split(string(report), "\n") {
		if strings.Contains(l, `"path":"src/main/java/shapes/api/Area.java"`) {
			if !strings.Contains(l, want) {
				t.Fatalf("Area.java's report line is not on its edited content (want %s):\n%.300s", want, l)
			}
			return
		}
	}
	t.Fatalf("no report line for Area.java:\n%.2000s", report)
}

// After a build that skips the tests, a question finds the test sources without exact facts:
// jkd compiles them in the background (tests not run), says so in the answer, and the next answer
// is exact for them; a build beside it still passes (the yield itself: front's TestTestCompilesYield).
func TestJavaGraphCompilesTestsInBackground(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javagraph")
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("build -S: %s", r)
	}
	ask := func() map[string]any {
		t.Helper()
		return summaryOf(t, e.jk(dir, "-O", "jsonl", "code", "usages", "Gallery.total"), "graph-usages")
	}
	sum := ask()
	if note := fmt.Sprint(sum["note"]); sum["tier"] == "exact" || !strings.Contains(note, "compiling the tests of 1 member in the background") {
		t.Fatalf("the first answer: tier %v, note %s", sum["tier"], note)
	}
	deadline := time.Now().Add(2 * time.Minute)
	for sum["tier"] != "exact" && time.Now().Before(deadline) {
		time.Sleep(500 * time.Millisecond)
		sum = ask()
	}
	if sum["tier"] != "exact" || sum["complete"] != true {
		t.Fatalf("after the background compile: tier %v complete %v (%v)", sum["tier"], sum["complete"], sum["note"])
	}
	if _, err := os.Stat(filepath.Join(dir, "target", "impl", "test-results")); err == nil {
		t.Error("the background compile ran the tests")
	}
	// A new test file makes the member uncompiled again; a build asked for beside the background
	// compile it starts passes.
	write(t, filepath.Join(dir, "impl/src/test/java/shapes/impl/MoreTest.java"), "package shapes.impl;\n\npublic class MoreTest {\n    static double x() { return Gallery.total(); }\n}\n")
	if r := e.jk(dir, "build", "-S"); r.code != 0 {
		t.Fatalf("build -S: %s", r)
	}
	_ = ask() // starts the background compile again
	start := time.Now()
	if r := e.jk(dir, "build", "-S"); r.code != 0 {
		t.Fatalf("build -S beside the background compile: %s", r)
	}
	t.Logf("a no-op build -S beside the background compile took %v", time.Since(start).Round(time.Millisecond))
}

// A member's fixtures are files its build compiles, used by another member's tests or not: after a
// build that skips the tests an answer waits for them instead of calling them files no build
// compiles, and the background compile gives them exact facts, for a member with fixtures and no
// tests too: nothing waits for a build nobody asks for.
func TestJavaGraphCompilesFixturesNobodyUses(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javagraph")
	root := filepath.Join(dir, "jk.toml")
	write(t, root, strings.Replace(readFile(t, root), `"empty"]`, `"empty", "kit"]`, 1))
	main, kit := filepath.Join(dir, "kit/src/main/java/shapes/kit"), filepath.Join(dir, "kit/src/fixtures/java/shapes/kit")
	for _, d := range []string{main, kit} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// With no main sources the fixtures would be the main compile's.
	write(t, filepath.Join(main, "Kit.java"), "package shapes.kit;\n\npublic class Kit {}\n")
	write(t, filepath.Join(dir, "kit/jk.toml"), "name = \"kit\"\n\n[java.dependencies]\nimpl.workspace = true\n\n[java.test]\nfixtures = true\n")
	write(t, filepath.Join(kit, "Totals.java"), "package shapes.kit;\n\npublic class Totals {\n    public static double all() { return shapes.impl.Gallery.total(); }\n}\n")
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("build -S: %s", r)
	}
	var sum map[string]any
	ask := func() string {
		t.Helper()
		r := e.jk(dir, "code", "usages", "Gallery.total", "-v")
		sum = summaryOf(t, e.jk(dir, "-O", "jsonl", "code", "usages", "Gallery.total"), "graph-usages")
		return r.stdout + r.stderr
	}
	out := ask()
	t.Logf("the first answer:\n%s", out)
	if sum["complete"] == true || !strings.Contains(out, "the tests of 2 members in the background") {
		t.Errorf("the first answer does not wait for the fixtures of impl and kit")
	}
	deadline := time.Now().Add(2 * time.Minute)
	for ; ; out = ask() {
		if strings.Contains(out, "no build compiles") {
			t.Fatalf("a fixture is said to be a file no build compiles:\n%s", out)
		}
		if sum["tier"] == "exact" && sum["complete"] == true {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the fixtures wait for a build nobody asks for: tier %v, complete %v:\n%s", sum["tier"], sum["complete"], out)
		}
		time.Sleep(500 * time.Millisecond)
	}
	if !strings.Contains(out, "Totals.java:4") {
		t.Errorf("the use in kit's fixtures is not listed:\n%s", out)
	}
}

// A member whose tests do not compile costs the others nothing: the background compile goes on past
// it, their tests get exact facts, and the answer says whose compile failed.
func TestJavaGraphBackgroundCompileGoesPastAFailure(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javagraph")
	broken := filepath.Join(dir, "api", "src", "test", "java", "shapes", "api", "BrokenTest.java")
	if err := os.MkdirAll(filepath.Dir(broken), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, broken, "package shapes.api;\n\npublic class BrokenTest {\n    static double total = missing();\n}\n")
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("build -S: %s", r)
	}
	var out string
	verified := func() bool {
		r := e.jk(dir, "code", "usages", "Gallery.total")
		out = r.stdout
		for _, l := range strings.Split(out, "\n") {
			if strings.Contains(l, "GalleryTest.java:5") {
				return !strings.Contains(l, "(inferred)") && !strings.Contains(l, "(ambiguous)")
			}
		}
		return false
	}
	deadline := time.Now().Add(2 * time.Minute)
	for !(verified() && strings.Contains(out, "failed")) {
		if time.Now().After(deadline) {
			t.Fatalf("GalleryTest's use is not exact, or the failure is not said, beside a member that does not compile:\n%s", out)
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Logf("%s", out)
}

// graphReport is the graph report (output "graph") of action id's last build, as the home's cache
// keeps it: in the record pack.ReportKey names for the key the action's task points at.
func (e *env) graphReport(id string) ([]byte, error) {
	e.t.Helper()
	store, err := cas.Open(filepath.Join(e.home, "cache", "cas"))
	if err != nil {
		return nil, err
	}
	c, err := action.New(filepath.Join(e.home, "cache", "actions"), store)
	if err != nil {
		return nil, err
	}
	k, ok, err := c.PointerOf(id)
	if err != nil || !ok {
		return nil, fmt.Errorf("no record of %s: %v", id, err)
	}
	rc, _, err := pack.OpenReport(context.Background(), c, pack.ReportKey(k, "graph"), false)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}

// noFactsUnder fails when a graph report or a copy of one is under dir (a project's target/): the
// facts live once, in the home's cache.
func noFactsUnder(t *testing.T, dir string) {
	t.Helper()
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n := d.Name()
			if strings.Contains(n, "-graph.jsonl") || n == "graph-facts.jsonl" {
				t.Errorf("graph facts under the output tree: %s", p)
			}
		}
		return nil
	})
}
