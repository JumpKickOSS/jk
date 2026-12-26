package main

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestUnreachable(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"go.mod":  "module example.com/m\n\ngo 1.24\n",
		"main.go": "package main\n\nimport \"example.com/m/lib\"\n\nfunc main() { lib.Used(lib.T{}) }\n",
		"lib/lib.go": `package lib

type Doer interface{ Do() }
type T struct{}

func (T) Do()           {}
func (*T) never()       { helper() }
func (T) mark()         {}
func Used(d Doer)       { d.Do(); onSystem() }
func OnlyTests()        {}
func helper()           {}
func generic[E any](E)  {}
func init()             { generic(1) }
`,
		"lib/lib_test.go":   "package lib\n\nimport \"testing\"\n\nfunc TestIt(*testing.T) { OnlyTests() }\n",
		"lib/on_linux.go":   "package lib\n\nfunc onSystem() {}\n",
		"lib/on_windows.go": "package lib\n\nfunc onSystem() { console() }\nfunc console()  {}\nfunc forgotten() {}\n",
		"support/s.go":      "package support\n\nfunc A() {}\nfunc B() {}\n",
	})
	dead, err := unreachable(root, "linux", "windows")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"lib OnlyTests", "lib T.never", "lib forgotten", "lib helper", "support/..."}
	if got := slices.Sorted(maps.Keys(dead)); !slices.Equal(got, want) {
		t.Errorf("unreachable: got %q, want %q", got, want)
	}
	if at := dead["lib OnlyTests"]; at != "lib/lib.go:10" {
		t.Errorf("OnlyTests is said to be at %s", at)
	}
}

func TestJudge(t *testing.T) {
	for _, c := range []struct {
		name    string
		dead    map[string]string
		allowed []string
		want    []string // a part of each problem
	}{
		{"allowed", map[string]string{"a F": "a/a.go:1"}, []string{"a F"}, nil},
		{"new", map[string]string{"a F": "a/a.go:1", "a G": "a/a.go:2"}, []string{"a F"}, []string{"a/a.go:2: a G"}},
		{"reached again or gone", nil, []string{"a F"}, []string{"a F is reached or gone"}},
	} {
		t.Run(c.name, func(t *testing.T) { holds(t, judge(c.dead, c.allowed), c.want) })
	}
}

func holds(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	for i := range got {
		if !strings.Contains(got[i], want[i]) {
			t.Errorf("got %q, want %q in it", got[i], want[i])
		}
	}
}

// TestTheListOnlyShrinks: a line the merge base's list does not have is refused; a base without the
// list, and only that, has nothing to compare.
func TestTheListOnlyShrinks(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "trunk")
	git("commit", "-q", "--allow-empty", "-m", "none")
	git("tag", "none")
	write(t, root, map[string]string{allowFile: "# head\na F\na G\n"})
	git("add", ".")
	git("commit", "-q", "-m", "list")
	if _, ok, err := atBase(root, "none"); ok || err != nil {
		t.Errorf("a base without the list: %v, %v", ok, err)
	}
	if _, _, err := atBase(root, "nowhere"); err == nil {
		t.Error("a base that does not exist is no error")
	}
	old, ok, err := atBase(root, "trunk")
	if !ok || err != nil {
		t.Fatalf("the list at the base: %v, %v", ok, err)
	}
	holds(t, grown(old, []string{"a F"}), nil)
	holds(t, grown(old, []string{"a F", "a H"}), []string{"a H is a new line"})
}
