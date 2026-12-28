package e2e

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// delegatePack writes the pack e2e/delegatepack at dir as jkd loads it (pack.json, the describe file the
// host prints, the binary), and is a directory of the two toolchains its actions name, which the
// kinds' discovery finds under $JK_DELEG_TOOLCHAINS.
func delegatePack(t *testing.T, dir string) (toolchains string) {
	t.Helper()
	packBin := filepath.Join(t.TempDir(), exe("deleg-pack"))
	build := exec.Command("go", "build", "-o", packBin, "./e2e/delegatepack")
	build.Dir = filepath.Dir(mustWd(t))
	if b, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building the delegate pack: %v\n%s", err, b)
	}
	mkdir(t, dir)
	copyFile(t, packBin, filepath.Join(dir, exe("deleg-pack")), 0o755)
	write(t, filepath.Join(dir, "pack.json"), `{"pack": "deleg", "describe": "describe.json",
  "host": {"argv": ["${pack}/deleg-pack${exe}", "host"], "memory": {"defaultBytes": 67108864}}}`)
	desc, err := exec.Command(packBin, "--describe").Output()
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "describe.json"), string(desc))
	tcs := t.TempDir()
	for _, tc := range []struct {
		dir, version string
		bins         []string
	}{
		{"toynode-1.4.2", "1.4.2", []string{"deleg-tool", "deleg-node"}},
		{"toyjdk-17.0.9", "17.0.9", []string{"deleg-javac"}},
	} {
		mkdir(t, filepath.Join(tcs, tc.dir, "bin"))
		write(t, filepath.Join(tcs, tc.dir, "VERSION"), tc.version+"\n")
		for _, b := range tc.bins {
			copyFile(t, packBin, filepath.Join(tcs, tc.dir, "bin", exe(b)), 0o755)
		}
	}
	return tcs
}

// A pack at delegate depth through the real jk and jkd (review K1, K3, K4, K5, K7, K8): the toy
// pack in e2e/delegatepack, shaped like a Node pack. Its install reads a root lock file and puts a
// tree of files and symbolic links at the workspace root; builds read a shared config at the root
// and the installed packages through their links, and write dist in the member's own tree. The
// tool finds its helpers on PATH, so it runs only in the environment of the two toolchains its
// action names. The pack is a process jkd starts from pack.json (its argv uses ${exe}), written
// with packsdk; its tests report in jk:jsonl.
func TestDelegatePack(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture makes symbolic links")
	}
	e := newEnv(t)
	tmp := t.TempDir()
	tcs := delegatePack(t, filepath.Join(tmp, "packs", "deleg"))
	log := filepath.Join(tmp, "tool.log")
	extra := []string{"JK_PACKS=" + filepath.Join(tmp, "packs"), "JK_DELEG_TOOLCHAINS=" + tcs, "JK_DELEG_LOG=" + log}
	e.vars = append(e.vars, extra...)

	ws := filepath.Join(tmp, "ws")
	files := map[string]string{
		"jk.toml":           "[workspace]\nmembers = [\".\", \"app\", \"web\"]\n",
		"deleg.json":        "\n",
		"deleg-lock.txt":    "left-pad 1.3.0\nis-odd 3.0.1\n",
		"deleg.config":      "strict\n",
		"app/deleg.json":    "left-pad\nis-odd\n",
		"app/src/main.js":   "console.log('app')\n",
		"web/deleg.json":    "is-odd\ndigest\ntest\n",
		"web/src/a.js":      "export const a = 1\n",
		"web/src/b.js":      "export const b = 2\n",
		"web/src/.ignored":  "not a source\n",
		"web/src/README.md": "docs\n",
	}
	for rel, text := range files {
		p := filepath.Join(ws, filepath.FromSlash(rel))
		mkdir(t, filepath.Dir(p))
		write(t, p, text)
	}
	runs := func() []string {
		b, _ := os.ReadFile(log)
		_ = os.Remove(log)
		var out []string
		for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			if l != "" {
				out = append(out, l)
			}
		}
		return out
	}
	jsonl := func(what string, wantExit int) (map[string]string, []map[string]any) {
		t.Helper()
		r := e.jk(ws, "-O", "jsonl", "build")
		if r.code != wantExit {
			t.Fatalf("%s: exit %d, want %d: %s", what, r.code, wantExit, r)
		}
		return stepStatuses(t, r.stdout), events(t, r.stdout)
	}
	want := func(what string, got map[string]string, w map[string]string) {
		t.Helper()
		for k, v := range w {
			if got[k] != v {
				t.Errorf("%s: %s is %q, want %q (all: %v)", what, k, got[k], v, got)
			}
		}
	}

	// 1. Cold: everything runs, in the activated environment.
	st, evs := jsonl("cold build", 0)
	want("cold build", st, map[string]string{". deleg:install": "succeeded", "app deleg:build": "succeeded",
		"web deleg:build": "succeeded", "web deleg:test": "succeeded"})
	if got := runs(); len(got) != 4 {
		t.Errorf("cold build ran %v, want install, two builds and a test", got)
	}
	link, err := os.Readlink(filepath.Join(ws, "node_modules", "left-pad"))
	if err != nil || link != filepath.Join(".store", "left-pad@1.3.0", "node_modules", "left-pad") {
		t.Fatalf("node_modules/left-pad: %q, %v", link, err)
	}
	bundle := readText(t, filepath.Join(ws, "app", "dist", "bundle.js"))
	if !strings.Contains(bundle, `"left-pad@1.3.0"`) || !strings.Contains(bundle, "config strict") {
		t.Errorf("app/dist/bundle.js:\n%s", bundle)
	}
	cases := testCases(evs)
	if cases["a.js"] != "passed" || cases["b.js"] != "passed" || len(cases) != 2 {
		t.Errorf("test cases from the jk:jsonl report: %v", cases)
	}

	// 2. No-op: every action is a hit, nothing is restored, the tool never runs.
	st, evs = jsonl("no-op", 0)
	want("no-op", st, map[string]string{". deleg:install": "cached", "app deleg:build": "cached",
		"web deleg:build": "cached", "web deleg:test": "cached"})
	if got := runs(); len(got) != 0 {
		t.Errorf("no-op ran %v", got)
	}
	if r := restored(evs); len(r) != 0 {
		t.Errorf("no-op restored %v", r)
	}
	for c, at := range replayed(evs) {
		if at == 0 {
			t.Errorf("test case %s replayed without replayedFrom", c)
		}
	}
	if len(replayed(evs)) != 2 {
		t.Errorf("the hit's jk:jsonl report replayed %v, want both cases", replayed(evs))
	}

	// 3. The installed tree gone (a fresh clone, a git clean): restored from the cache, links
	// and all, and nothing downstream runs.
	if err := os.RemoveAll(filepath.Join(ws, "node_modules")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(ws, "app", "dist")); err != nil {
		t.Fatal(err)
	}
	st, evs = jsonl("after removing node_modules and app/dist", 0)
	want("restore", st, map[string]string{". deleg:install": "cached", "app deleg:build": "cached", "web deleg:build": "cached"})
	if r := restored(evs); !r[". deleg:install"] || !r["app deleg:build"] || len(r) != 2 {
		t.Errorf("restored %v, want the install and app's build", r)
	}
	if got := runs(); len(got) != 0 {
		t.Errorf("a restore ran %v", got)
	}
	if link, err := os.Readlink(filepath.Join(ws, "node_modules", ".bin", "is-odd")); err != nil || link != filepath.Join("..", "is-odd", "index.js") {
		t.Errorf("restored .bin/is-odd: %q, %v", link, err)
	}
	if fi, err := os.Stat(filepath.Join(ws, "node_modules", "is-odd", "index.js")); err != nil || fi.Mode().Perm()&0o100 == 0 {
		t.Errorf("restored is-odd/index.js through its link: %v (mode %v)", err, fi)
	}

	// 4. A digest-only output (web/dist) is not stored: gone, its action runs again; the tool
	// owns it, so jkd does not clear it before the run either.
	if err := os.RemoveAll(filepath.Join(ws, "web", "dist")); err != nil {
		t.Fatal(err)
	}
	st, _ = jsonl("after removing web/dist", 0)
	want("digest output", st, map[string]string{"web deleg:build": "succeeded", "app deleg:build": "cached"})
	if got := runs(); len(got) != 1 || got[0] != "build web" {
		t.Errorf("after removing web/dist ran %v", got)
	}

	// 5. The root lock file is an input of the install: an edit runs it, and the builds after
	// it (the installed tree changed).
	write(t, filepath.Join(ws, "deleg-lock.txt"), "left-pad 1.3.1\nis-odd 3.0.1\n")
	st, _ = jsonl("after a lock edit", 0)
	want("lock edit", st, map[string]string{". deleg:install": "succeeded", "app deleg:build": "succeeded"})
	if !strings.Contains(readText(t, filepath.Join(ws, "app", "dist", "bundle.js")), `"left-pad@1.3.1"`) {
		t.Error("app's bundle does not have the new left-pad")
	}
	runs()

	// 6. The shared config at the root is an input of every build; a source file a glob does not
	// match is not.
	write(t, filepath.Join(ws, "web", "src", "README.md"), "more docs\n")
	st, _ = jsonl("after an unmatched edit", 0)
	want("unmatched edit", st, map[string]string{"web deleg:build": "cached"})
	write(t, filepath.Join(ws, "deleg.config"), "loose\n")
	st, _ = jsonl("after a config edit", 0)
	want("config edit", st, map[string]string{". deleg:install": "cached", "app deleg:build": "succeeded", "web deleg:build": "succeeded"})

	// 7. A failing case from the jk:jsonl report fails the build as tests do (exit 4).
	write(t, filepath.Join(ws, "web", "src", "c.js"), "// FAIL\n")
	_, evs = jsonl("a failing test", 4)
	if c := testCases(evs); c["c.js"] != "failed" {
		t.Errorf("failing case: %v", c)
	}
}

func mustWd(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return wd
}

func mkdir(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
}

func copyFile(t *testing.T, src, dst string, mode os.FileMode) {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

func readText(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// testCases maps a run's test-case events: case to outcome.
func testCases(evs []map[string]any) map[string]string {
	out := map[string]string{}
	for _, e := range evs {
		if e["type"] != "test-case" {
			continue
		}
		r, _ := e["result"].(map[string]any)
		id, _ := r["test"].(map[string]any)
		out[fmt.Sprint(id["case"])] = fmt.Sprint(r["outcome"])
	}
	return out
}

// replayed maps a run's replayed test cases to their replayedFrom.
func replayed(evs []map[string]any) map[string]float64 {
	out := map[string]float64{}
	for _, e := range evs {
		if e["type"] != "test-case" {
			continue
		}
		r, _ := e["result"].(map[string]any)
		id, _ := r["test"].(map[string]any)
		at, _ := r["replayedFrom"].(float64)
		out[fmt.Sprint(id["case"])] = at
	}
	return out
}

// restored is the steps a run's cache hits laid down from the CAS.
func restored(evs []map[string]any) map[string]bool {
	out := map[string]bool{}
	for _, e := range evs {
		if e["type"] == "step-finished" && e["restored"] == true {
			out[fmt.Sprint(e["member"], " ", e["step"])] = true
		}
	}
	return out
}
