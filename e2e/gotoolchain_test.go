package e2e

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/gopack"
	"jumpkick.build/jk/protocol"
)

// noGoEnv is a child environment in which jk finds no Go of the test machine's: PATH without any
// directory holding a go executable, no GOROOT, and a module cache of its own (the shared one may
// hold golang.org/toolchain downloads, which discovery finds). Prepend adds directories to PATH.
func (e *env) noGoEnv(prepend ...string) []string {
	t := e.t
	t.Helper()
	path := ""
	for _, kv := range e.vars { // the harness's PATH, already without jk's own directories
		if k, v, _ := strings.Cut(kv, "="); strings.EqualFold(k, "PATH") {
			path = v
		}
	}
	var keep []string
	keep = append(keep, prepend...)
	for _, d := range filepath.SplitList(path) {
		if _, err := os.Stat(filepath.Join(d, exe("go"))); err == nil {
			continue
		}
		keep = append(keep, d)
	}
	return []string{"PATH=" + strings.Join(keep, string(os.PathListSeparator)), "GOROOT=",
		"GOMODCACHE=" + filepath.Join(t.TempDir(), "gomod"), "GOFLAGS=-modcacherw", "GOTELEMETRY=off"}
}

// systemGo reports a Go install of Floor or newer in the machine-wide places discovery looks
// (/usr/local/go and the like), which no environment hides from jk.
func systemGo() (string, bool) {
	rules := gopack.DiscoverRules(protocol.Platform{OS: runtime.GOOS, Arch: runtime.GOARCH})
	for _, g := range rules.Globs {
		if strings.HasPrefix(g, "~") || strings.HasPrefix(g, "$") {
			continue
		}
		matches, _ := filepath.Glob(g)
		for _, m := range matches {
			if in, ok := gopack.InspectHome(m); ok && !gopack.BelowFloor(in.Version) {
				return in.Home, true
			}
		}
	}
	return "", false
}

func goModule(t *testing.T, level string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "m"+strings.ReplaceAll(level, ".", ""))
	if err := os.MkdirAll(filepath.Join(dir, "calc"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "go.mod"), "module example.com/m\n\ngo "+level+"\n")
	write(t, filepath.Join(dir, "calc", "calc.go"), "package calc\n\n// Add returns a + b.\nfunc Add(a, b int) int { return a + b }\n")
	write(t, filepath.Join(dir, "calc", "calc_test.go"), "package calc\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(1, 2) != 3 {\n\t\tt.Fatal(\"add\")\n\t}\n}\n")
	return dir
}

// A go.mod's go line is a minimum: with no Go on the machine, a module that says go 1.21 or go
// 1.23 gets a current Go downloaded (Floor or newer), which builds and tests it. jk 0.70.0
// downloaded 1.23's last patch and failed on go build -json ("flag provided but not defined").
func TestGoOldGoLineDownloadsCurrentGo(t *testing.T) {
	if os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skip("downloads a Go toolchain from go.dev: JK_E2E_NETWORK=1")
	}
	e := newEnv(t)
	extra := e.noGoEnv()
	for _, level := range []string{"1.21", "1.23"} {
		dir := goModule(t, level)
		for _, verb := range []string{"build", "test"} {
			r := e.run(dir, extra, filepath.Join(bin, exe("jk")), "-O", "jsonl", verb)
			if r.code != 0 {
				t.Fatalf("go %s: jk %s: %s", level, verb, r)
			}
			if strings.Contains(r.stdout+r.stderr, "flag provided but not defined") {
				t.Errorf("go %s: jk %s ran a go too old for its flags:\n%s", level, verb, r)
			}
			for _, ev := range events(t, r.stdout) {
				s, _ := ev["text"].(string)
				if ev["type"] != "note" || !strings.HasPrefix(s, "installing toolchain:go:") {
					continue
				}
				ver, _, _ := strings.Cut(strings.TrimPrefix(s, "installing toolchain:go:"), "-")
				t.Logf("go %s: jk %s installed Go %s", level, verb, ver)
				if gopack.BelowFloor(ver) {
					t.Errorf("go %s: installed Go %s, older than the harness's floor %s", level, ver, gopack.Floor)
				}
			}
		}
	}
}

// A local Go older than the floor that satisfies the go line is passed over: offline, jk refuses
// before running it, saying what it needs and what to do, not with go build's raw "-json" error.
// The old Go is a fake install (discovery identifies an install by its files without running it,
// and the refusal comes before anything runs).
func TestGoTooOldLocalGoRefused(t *testing.T) {
	if home, ok := systemGo(); ok {
		t.Skipf("a Go new enough for jk is installed machine-wide at %s: it would build the module", home)
	}
	e := newEnv(t)
	old := filepath.Join(t.TempDir(), "go")
	for _, d := range []string{"bin", filepath.Join("pkg", "tool", runtime.GOOS+"_"+runtime.GOARCH)} {
		if err := os.MkdirAll(filepath.Join(old, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(old, "VERSION"), "go1.22.5\ntime 2024-06-04T20:00:00Z\n")
	for _, n := range []string{"go", "go.exe"} { // never run: a script that fails if it is
		write(t, filepath.Join(old, "bin", n), "#!/bin/sh\necho fake go \"$@\" >&2\nexit 3\n")
		if err := os.Chmod(filepath.Join(old, "bin", n), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	extra := append(e.noGoEnv(filepath.Join(old, "bin")), "GOROOT="+old)
	dir := goModule(t, "1.21")
	r := e.run(dir, extra, filepath.Join(bin, exe("jk")), "--offline", "build")
	if r.code == 0 {
		t.Fatalf("built with only Go 1.22.5 on the machine: %s", r)
	}
	out := r.stdout + r.stderr
	for _, want := range []string{"needs Go 1.24 or newer", "go 1.22.5 at", "install Go 1.24 or newer"} {
		if !strings.Contains(out, want) {
			t.Errorf("the refusal lacks %q:\n%s", want, r)
		}
	}
	for _, bad := range []string{"flag provided but not defined", "fake go"} {
		if strings.Contains(out, bad) {
			t.Errorf("the old Go ran (%q):\n%s", bad, r)
		}
	}
}
