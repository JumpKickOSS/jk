package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/gopack"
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
