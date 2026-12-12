package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/osfile"
)

// TestPathsThroughALink: a project and a home each reached through a symbolic link, the working
// directory spelled through the link as a shell spells it ($PWD). Every path a record carries
// into jk's own trees (the workspace, its outputs, the home, a job's directory) is real: jkd
// names one directory one way however it is reached, and a record that named one path through
// the link and the other by its real path set an agent comparing two spellings of one tree.
// What is not jk's own keeps its spelling: a toolchain as it was found (Homebrew's opt link
// outlives an upgrade, its Cellar path does not), a variable's value as it was set (jk env). What a person reads names the project relative to where
// they stand, so a directory they stand in is not named back to them by its other spelling.
// macOS's temporary directory is under such a link (/var), which hid nothing there but was never
// held on Linux; this test makes its own (a junction where Windows refuses a symbolic link).
func TestPathsThroughALink(t *testing.T) {
	e := newEnv(t)
	homeReal := e.home + ".real"
	if err := os.MkdirAll(homeReal, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := dirLink(homeReal, e.home); err != nil {
		t.Skipf("no symbolic links or junctions here: %v", err)
	}
	base := t.TempDir()
	copyTree(t, filepath.Join("testdata", "tiny"), filepath.Join(base, "real", "tiny"))
	link := filepath.Join(base, "link")
	if err := dirLink(filepath.Join(base, "real"), link); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(link, "tiny")
	tinyReal, homeReal, baseReal := osfile.RealPath(dir), osfile.RealPath(homeReal), osfile.RealPath(base)
	if tinyReal == dir {
		t.Fatalf("%s is not reached through a link", dir)
	}

	// A person standing in the project: jk's answer names no directory.
	for _, args := range [][]string{{"agents"}, {"wrapper"}} {
		if r := e.jk(dir, append(args, "--no-ansi")...); r.code != 0 || strings.Contains(strings.SplitN(strings.TrimSpace(r.stdout), "\n", 2)[0], " in ") {
			t.Errorf("jk %s names the directory it was run in: %s", args[0], r)
		}
	}

	for _, args := range [][]string{{"agents"}, {"build"}, {"test"}, {"status"}, {"history"}, {"jobs"}, {"tasks"}, {"flaky"}, {"slowest"}, {"toolchain", "list"}, {"deps"}} {
		_, recs := jsonlRecords(t, e, dir, 0, args...)
		for _, rec := range recs {
			for _, p := range absPaths(rec, "") {
				if real := osfile.RealPath(p[1]); real != p[1] && (osfile.Within(baseReal, real) || osfile.Within(homeReal, real)) {
					t.Errorf("jk %s -O jsonl: %s record's %s is %s, not its real path %s", args[0], rec["type"], p[0], p[1], real)
				}
			}
		}
		switch args[0] {
		case "agents":
			if a := oneRecord(t, recs, "agents"); a["root"] != tinyReal {
				t.Errorf("agents: root %v, want %s", a["root"], tinyReal)
			}
		case "build":
			// tiny has no jk.toml: its output tree is under the home.
			o := jobj(oneRecord(t, recs, "job-finished")["outcome"])
			for _, k := range []string{"resultsPath", "detailsPath"} {
				if p := fmt.Sprint(o[k]); !strings.HasPrefix(p, homeReal+string(filepath.Separator)) {
					t.Errorf("job-finished: %s %s is not under the home's real path %s", k, p, homeReal)
				}
			}
		}
	}
}

// dirLink makes link lead to the directory target: a symbolic link, or where Windows refuses
// one (it takes a privilege or developer mode), a junction, which takes neither.
func dirLink(target, link string) error {
	err := os.Symlink(target, link)
	if err != nil && runtime.GOOS == "windows" {
		err = osfile.MakeJunction(target, link)
	}
	return err
}

// absPaths is every string in v that is an absolute path (no line break), with where it is.
func absPaths(v any, at string) [][2]string {
	var out [][2]string
	switch x := v.(type) {
	case string:
		if filepath.IsAbs(x) && !strings.ContainsAny(x, "\n") {
			out = append(out, [2]string{at, x})
		}
	case map[string]any:
		for k, c := range x {
			out = append(out, absPaths(c, strings.TrimPrefix(at+"."+k, "."))...)
		}
	case []any:
		for i, c := range x {
			out = append(out, absPaths(c, fmt.Sprintf("%s[%d]", at, i))...)
		}
	}
	return out
}
