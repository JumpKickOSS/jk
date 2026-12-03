package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// oldHome fabricates, in the harness's private jk home, what jk 0.60 left: its engine, its old
// content store and its set-aside action records, beside this jk's own cache/cas.
func oldHome(t *testing.T, home string) {
	t.Helper()
	for rel, body := range map[string]string{
		"lib/jk-engine/jk-engine.jar":       "engine bytes",
		"cache/sha256/ab/abcdef":            "old blob",
		"cache/actions.jk-0.60/keys/00ab":   "old record",
		"cache/cas/00/0011":                 "this jk's blob",
		"store/org/example/lib/1.0/lib.jar": "read by the Java harness",
		"state/trusted-plugins.toml":        "read in place",
	} {
		p := filepath.Join(home, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// jk storage names jk 0.60's leftovers with their sizes and the way to remove them, removes
// nothing itself, and --remove-old removes exactly them.
func TestStorageReportsAndRemovesTheOldJksLeftovers(t *testing.T) {
	h := newHarness(t, nil)
	home := h.c.homeDir
	oldHome(t, home)
	if code := h.run("storage"); code != 0 {
		t.Fatalf("jk storage: %d %s %s", code, h.out, h.err)
	}
	out := h.out.String()
	for _, want := range []string{"Left by jk 0.60 and earlier, read by nothing here", "lib/jk-engine", "cache/sha256", "cache/actions.jk-0.60", "`jk storage --remove-old` removes them"} {
		if !strings.Contains(out, want) {
			t.Errorf("jk storage does not say %q:\n%s", want, out)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "lib", "jk-engine")); err != nil {
		t.Fatal("jk storage removed something on its own")
	}
	h.out.b.Reset()
	if code := h.run("storage", "-O", "jsonl"); code != 0 || strings.Count(h.out.String(), `"storage-old"`) != 3 {
		t.Errorf("machine output: %d\n%s", code, h.out)
	}
	h.out.b.Reset()
	if code := h.run("storage", "--remove-old"); code != 0 || !strings.Contains(h.out.String(), "Removed what jk 0.60 and earlier left in") {
		t.Fatalf("jk storage --remove-old: %d %s %s", code, h.out, h.err)
	}
	for _, gone := range []string{"lib/jk-engine", "cache/sha256", "cache/actions.jk-0.60"} {
		if _, err := os.Stat(filepath.Join(home, gone)); err == nil {
			t.Errorf("%s is left", gone)
		}
	}
	for _, kept := range []string{"cache/cas/00/0011", "store/org/example/lib/1.0/lib.jar", "state/trusted-plugins.toml"} {
		if _, err := os.Stat(filepath.Join(home, kept)); err != nil {
			t.Errorf("%s was removed", kept)
		}
	}
	h.out.b.Reset()
	if code := h.run("storage", "--remove-old"); code != 0 || !strings.Contains(h.out.String(), "Nothing of jk 0.60 and earlier is left") {
		t.Errorf("a second --remove-old: %d %s", code, h.out)
	}
}

// An old engine still running from the home (a process whose command line names the home's
// lib/jk-engine) is named by jk storage and stopped by --remove-old before anything is removed.
func TestStorageStopsAnOldEngineStillRunning(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("old engines are found through ps")
	}
	h := newHarness(t, nil)
	home := h.c.homeDir
	oldHome(t, home)
	// A stand-in engine: a shell (kept from exec'ing its one command by the second) whose argv
	// names the home's engine jar, as the old engine's java command line does.
	cmd := exec.Command("sh", "-c", "sleep 120; true", filepath.Join(home, "lib", "jk-engine", "jk-engine.jar"))
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	t.Cleanup(func() { _ = cmd.Process.Kill(); <-done })
	if code := h.run("storage"); code != 0 || !strings.Contains(h.out.String(), "jk 0.60's engine still runs from this home") ||
		!strings.Contains(h.out.String(), "`jk storage --remove-old` stops it and removes them") {
		t.Fatalf("jk storage with an old engine running: %d\n%s", code, h.out)
	}
	h.out.b.Reset()
	if code := h.run("storage", "--remove-old"); code != 0 || !strings.Contains(h.out.String(), "stopped its engine (pid") {
		t.Fatalf("jk storage --remove-old: %d %s %s", code, h.out, h.err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error("the old engine still runs")
	}
	if _, err := os.Stat(filepath.Join(home, "lib", "jk-engine")); err == nil {
		t.Error("lib/jk-engine is left")
	}
}
