package e2e

import (
	"archive/zip"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// An update of the pack drops the facts its older build's compiles reported, and jkd makes them
// anew by itself: the first answer after it is not complete, names the members and starts their
// compile in the background, and once that ends the same question is exact and complete, with no
// build asked for. So when the update moves the compiles' keys (a jar of the pack's class path) and
// when it leaves them (a file beside it: the cached compile, whose report is the older build's, is
// run again). The same files written anew drop nothing.
func TestJavaGraphAfterAPackUpdate(t *testing.T) {
	from := filepath.Join(javaPacks(t), "java")
	e := javaEnv(t)
	packs := filepath.Join(t.TempDir(), "packs")
	pack := filepath.Join(packs, "java")
	lay := func() { layPack(t, from, pack) }
	lay()
	e.vars = append(withoutVar(e.vars, "JK_PACKS"), "JK_PACKS="+packs)
	dir := fixture(t, "javagraph")
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("build -S: %s", r)
	}
	ask := func() map[string]any {
		t.Helper()
		return summaryOf(t, e.jk(dir, "-O", "jsonl", "code", "usages", "Area.of(Shape)"), "graph-usages")
	}
	whole := func(sum map[string]any) bool { return sum["tier"] == "exact" && sum["complete"] == true }
	settle := func(what string) {
		t.Helper()
		start := time.Now()
		sum := ask()
		for !whole(sum) && time.Since(start) < 3*time.Minute {
			time.Sleep(200 * time.Millisecond)
			sum = ask()
		}
		if !whole(sum) {
			t.Fatalf("%s: no exact and complete answer came by itself: %v", what, sum)
		}
		t.Logf("%s: exact and complete after %v", what, time.Since(start).Round(100*time.Millisecond))
	}
	settle("after the build")

	update := func(what string, change func()) map[string]any {
		t.Helper()
		e.stopDaemon()
		change()
		sum := ask()
		t.Logf("%s: tier %v complete %v; %v", what, sum["tier"], sum["complete"], sum["note"])
		return sum
	}
	if sum := update("the same files anew", lay); !whole(sum) {
		t.Errorf("a pack built again to the same files dropped facts: %v", sum)
	}
	beside := func() {
		p := filepath.Join(pack, "guards", "update.txt")
		if err := os.WriteFile(p, []byte("another build of the pack\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	jar := func() { addEntry(t, filepath.Join(pack, "lib", "jk-pack-host.jar"), "another-build.txt") }
	for _, u := range []struct {
		what   string
		change func()
	}{{"an update beside the class path", beside}, {"an update of a jar", jar}} {
		sum := update(u.what, u.change)
		note := fmt.Sprint(sum["note"])
		if sum["tier"] == "exact" || sum["complete"] == true {
			t.Errorf("%s: the answer rests on the older build's facts: %v", u.what, sum)
		}
		if !strings.Contains(note, "which this jk has not compiled yet") || !strings.Contains(note, "in the background") {
			t.Errorf("%s: the answer does not say what is missing, or that jkd makes it: %s", u.what, note)
		}
		settle(u.what)
	}
}

// layPack writes the files of the assembled pack in from to dir, each anew.
func layPack(t *testing.T, from, dir string) {
	t.Helper()
	if err := filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(from, p)
		switch {
		case err != nil:
			return err
		case d.IsDir() && rel == "jvm": // the pack's sources
			return filepath.SkipDir
		case d.IsDir():
			return os.MkdirAll(filepath.Join(dir, rel), 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, rel), b, 0o644)
	}); err != nil {
		t.Fatal(err)
	}
}

// addEntry adds the empty file name to jar.
func addEntry(t *testing.T, jar, name string) {
	t.Helper()
	r, err := zip.OpenReader(jar)
	if err != nil {
		t.Fatal(err)
	}
	tmp, err := os.Create(jar + ".new")
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(tmp)
	for _, f := range r.File {
		if f.FileInfo().IsDir() {
			continue // nothing on a class path reads one, and Copy refuses some
		}
		if err := w.Copy(f); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.Create(name); err != nil {
		t.Fatal(err)
	}
	for _, c := range []func() error{w.Close, tmp.Close, r.Close} {
		if err := c(); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(tmp.Name(), jar); err != nil {
		t.Fatal(err)
	}
}
