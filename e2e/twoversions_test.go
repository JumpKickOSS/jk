package e2e

import (
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/action"
)

// Two versions on one home (docs/design/project-form.md): in CI a project of an older form makes
// the installed jk run the release that reads it, so one home's cache is written and pruned by two
// versions alternately. What one version cannot read it leaves to age; a blob that is gone is a
// miss that rebuilds, never an error.

// recordFormatJK is a jk whose action records are of another format (action.Format replaced by a
// go build -overlay of internal/action/record.go): a version whose records this jk cannot read and
// which cannot read this jk's. Built once per test binary beside the tested one.
func recordFormatJK(t *testing.T) string {
	t.Helper()
	format := action.Format + 1
	formBinsMu.Lock()
	defer formBinsMu.Unlock()
	key := "record-format-" + strconv.Itoa(format)
	if b, ok := formBins[key]; ok {
		return b
	}
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(bin, key)
	src := filepath.Join(root, "internal", "action", "record.go")
	text, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`(?m)^const Format = \d+$`)
	if !re.Match(text) {
		t.Fatalf("%s declares no const Format line to replace", src)
	}
	text = re.ReplaceAll(text, []byte("const Format = "+strconv.Itoa(format)))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	replaced := filepath.Join(dir, "record.go")
	if err := os.WriteFile(replaced, text, 0o644); err != nil {
		t.Fatal(err)
	}
	overlay := filepath.Join(dir, "overlay.json")
	write(t, overlay, `{"Replace":{`+strconv.Quote(src)+`:`+strconv.Quote(replaced)+`}}`)
	out := filepath.Join(dir, exe("jk"))
	cmd := exec.Command("go", "build", "-overlay", overlay, "-ldflags", "-X main.version=0.0.0-"+key, "-o", out, "./cmd/jk")
	cmd.Dir = root
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("building a jk of record format %d: %v\n%s", format, err, b)
	}
	formBins[key] = out
	return out
}

// ageCache sets every file under the home's cache back by d, as the prune's grace sees a cache
// written that long ago.
func ageCache(t *testing.T, home string, d time.Duration) {
	t.Helper()
	at := time.Now().Add(-d)
	err := filepath.WalkDir(filepath.Join(home, "cache"), func(path string, de fs.DirEntry, err error) error {
		if err != nil || de.IsDir() {
			return err
		}
		return os.Chtimes(path, at, at)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// countFiles is the number of files under dir.
func countFiles(t *testing.T, dir string) int {
	t.Helper()
	n := 0
	_ = filepath.WalkDir(dir, func(_ string, de fs.DirEntry, err error) error {
		if err == nil && !de.IsDir() {
			n++
		}
		return nil
	})
	return n
}

// TestTwoVersionsPruneEachOther: a jk builds, a jk of another record format prunes the home's
// cache, and the first builds again, twice over, each with its outputs removed so it restores from
// the CAS: no build fails, and the first jk's records and the blobs they name survive the other's
// prune (a cache it cannot read is left to age, not taken as junk), so its next build replays.
// Then every blob goes while the records stay: the build is a miss that rebuilds, not an error.
func TestTwoVersionsPruneEachOther(t *testing.T) {
	e := newEnv(t)
	other := recordFormatJK(t)
	dir := fixture(t, "duo")
	keys := filepath.Join(e.home, "cache", "actions", "keys")
	blobs := filepath.Join(e.home, "cache", "cas")
	stopBoth := func() {
		e.jk(dir, "daemon", "stop")
		e.with(other, dir, nil, "daemon", "stop")
	}
	t.Cleanup(stopBoth)

	build := func(name, jk string) map[string]string {
		t.Helper()
		e.with(jk, dir, nil, "clean")
		r := e.with(jk, dir, nil, "-O", "jsonl", "build")
		if r.code != 0 {
			t.Fatalf("%s: %s", name, r)
		}
		stopBoth()
		return stepStatuses(t, r.stdout)
	}
	build("this jk's first build", filepath.Join(bin, exe("jk")))
	build("the other jk's first build", other)
	records, stored := countFiles(t, keys), countFiles(t, blobs)
	if records == 0 || stored == 0 {
		t.Fatalf("after two builds the cache holds %d records and %d blobs", records, stored)
	}
	for round, c := range []struct{ pruner, builder string }{
		{other, filepath.Join(bin, exe("jk"))},
		{filepath.Join(bin, exe("jk")), other},
	} {
		ageCache(t, e.home, 2*time.Hour)
		if r := e.with(c.pruner, dir, nil, "cache", "clean"); r.code != 0 {
			t.Fatalf("round %d: cache clean: %s", round, r)
		}
		stopBoth()
		if n, m := countFiles(t, keys), countFiles(t, blobs); n != records || m != stored {
			t.Errorf("round %d: the prune took records or blobs another version's records name: %d of %d records and %d of %d blobs left",
				round, n, records, m, stored)
		}
		st := build("round "+strconv.Itoa(round)+": the build after the other version pruned", c.builder)
		for _, step := range []string{"go:build", "go:test"} {
			for _, m := range []string{"lib", "app"} {
				if s, ok := st[m+" "+step]; ok && s != "cached" {
					t.Errorf("round %d: %s %s is %q after the other version's prune, want cached (%v)", round, m, step, s, st)
				}
			}
		}
	}

	// Every blob gone, every record kept: each version misses and rebuilds.
	if err := os.RemoveAll(blobs); err != nil {
		t.Fatal(err)
	}
	build("this jk's build with its blobs gone", filepath.Join(bin, exe("jk")))
	if err := os.RemoveAll(blobs); err != nil {
		t.Fatal(err)
	}
	build("the other jk's build with its blobs gone", other)
}

// TestJournalSkipsAnotherVersionsRun: a run whose record another version wrote in a shape this jk
// does not read (a field whose type changed) is skipped: history, results and details list and
// show the readable runs and exit 0, an info line (-v, and a record under -O jsonl) says one was
// skipped, and history of that run says whose it is.
func TestJournalSkipsAnotherVersionsRun(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "duo")
	t.Cleanup(func() { e.jk(dir, "daemon", "stop") })
	for i := 0; i < 2; i++ {
		if r := e.jk(dir, "build"); r.code != 0 {
			t.Fatalf("build %d: %s", i+1, r)
		}
	}
	if r := e.jk(dir, "daemon", "stop"); r.code != 0 {
		t.Fatalf("daemon stop: %s", r)
	}
	runs, err := filepath.Glob(filepath.Join(e.home, "journal", "workspaces", "*", "runs", "1"))
	if err != nil || len(runs) != 1 {
		t.Fatalf("run 1 of the fixture: %v %v", runs, err)
	}
	for _, f := range []string{"summary.json", "record.json"} {
		p := filepath.Join(runs[0], f)
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		var v map[string]any
		if err := json.Unmarshal(b, &v); err != nil {
			t.Fatal(err)
		}
		v["exitCode"] = "zero"
		b, _ = json.Marshal(v)
		write(t, p, string(b))
	}
	const said = "skipped 1 run recorded by another version of jk"
	for _, args := range [][]string{{"history"}, {"results"}, {"details"}} {
		r := e.jk(dir, args...)
		if r.code != 0 || strings.Contains(r.stdout+r.stderr, said) {
			t.Errorf("jk %v (the info is -v only): %s", args, r)
		}
		r = e.jk(dir, append([]string{"-v"}, args...)...)
		if r.code != 0 || !strings.Contains(r.stderr, said) {
			t.Errorf("jk -v %v: %s", args, r)
		}
	}
	r := e.jk(dir, "-O", "jsonl", "history")
	if r.code != 0 || r.stderr != "" {
		t.Fatalf("jk -O jsonl history: %s", r)
	}
	var builds []float64
	info := false
	for _, ev := range events(t, r.stdout) {
		switch ev["type"] {
		case "history-entry":
			n, _ := ev["buildNumber"].(float64)
			builds = append(builds, n)
		case "diagnostic":
			d, _ := ev["diagnostic"].(map[string]any)
			m, _ := d["message"].(string)
			info = info || d["severity"] == "info" && d["code"] == "core:journal-unread" && strings.HasPrefix(m, said)
		}
	}
	if len(builds) != 1 || builds[0] != 2 || !info {
		t.Errorf("-O jsonl history lists builds %v (want [2]) with the info record %v:\n%s", builds, info, r.stdout)
	}
	if r := e.jk(dir, "history", "show", "1"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "recorded by another version of jk") {
		t.Errorf("jk history show 1 of the unread run: %s", r)
	}
}
