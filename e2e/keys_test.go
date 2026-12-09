package e2e

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
)

// sameSizeEditWithRestoredMtime: an edit that keeps a file's size and puts its old modification time back (cp -p, rsync -a,
// tar, an editor preserving timestamps) is seen: the job is not "up to date", the link is not a
// hit under the old key, and jk run starts the new program (review C1).
func sameSizeEditWithRestoredMtime(t *testing.T, e *env) {
	dir := fixture(t, "tiny")
	src := filepath.Join(dir, "calc", "calc.go")
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(src, old, old); err != nil {
		t.Fatal(err)
	}
	if r := e.jk(dir, "run", "-m", "cmd/tiny"); r.code != 0 || strings.TrimSpace(lastLine(r.stdout)) != "3" {
		t.Fatalf("first run: %s", r)
	}
	if r := e.jk(dir, "build", "-S"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	body, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(string(body), "return a + b", "return a * b", 1)
	if edited == string(body) || len(edited) != len(body) {
		t.Fatalf("fixture changed: calc.go has no same-size edit for this test:\n%s", body)
	}
	time.Sleep(10 * time.Millisecond)
	write(t, src, edited)
	if err := os.Chtimes(src, old, old); err != nil {
		t.Fatal(err)
	}
	r := e.jk(dir, "build", "-S")
	if r.code != 0 || strings.Contains(r.stdout+r.stderr, "up to date") {
		t.Errorf("build after the edit answered from the old stamp: %s", r)
	}
	if r := e.jk(dir, "run", "-m", "cmd/tiny"); r.code != 0 || strings.TrimSpace(lastLine(r.stdout)) != "2" {
		t.Errorf("jk run started the old program (want 1*2 = 2): %s", r)
	}
}

func lastLine(s string) string {
	s = strings.TrimRight(s, "\n")
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return s[i+1:]
	}
	return s
}

// clientEnvironmentIsTheJobs: the client's environment is the job's: GOFLAGS=-tags=foo builds the tagged file in (the
// program panics, as go run's would). The daemon was spawned by that same client, yet a later
// client without the flag gets a build without the tag, not one stored under its "unset" key
// with the tag in. jkd itself keeps nothing of the spawning shell beyond its minimal environment
// (review C3).
func clientEnvironmentIsTheJobs(t *testing.T, e *env) {
	dir := fixture(t, "tiny")
	write(t, filepath.Join(dir, "cmd", "tiny", "foo.go"), "//go:build foo\n\npackage main\n\nfunc init() { panic(\"built with foo\") }\n")
	tagged := []string{"GOFLAGS=-tags=foo", "E2E_SECRET_TOKEN=hunter2"}
	r := e.run(dir, tagged, filepath.Join(bin, exe("jk")), "run", "-m", "cmd/tiny")
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, "built with foo") {
		t.Fatalf("GOFLAGS=-tags=foo jk run: the client's GOFLAGS had no effect: %s", r)
	}
	r = e.jk(dir, "run", "-m", "cmd/tiny")
	if r.code != 0 || strings.TrimSpace(lastLine(r.stdout)) != "3" {
		t.Fatalf("jk run without the tag ran the tagged build: %s", r)
	}
	if runtime.GOOS == "linux" {
		pid, err := os.ReadFile(transport.Paths(e.home).PID)
		if err != nil {
			t.Fatal(err)
		}
		environ, err := os.ReadFile("/proc/" + strings.TrimSpace(strings.Fields(string(pid))[0]) + "/environ")
		if err != nil {
			t.Fatal(err)
		}
		for _, kv := range strings.Split(string(environ), "\x00") {
			if strings.HasPrefix(kv, "GOFLAGS=-tags") || strings.HasPrefix(kv, "E2E_SECRET_TOKEN=") {
				t.Errorf("jkd kept %q from the shell that spawned it", kv)
			}
		}
	}
}
