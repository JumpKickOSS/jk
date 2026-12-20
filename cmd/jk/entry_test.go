package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/release"
)

// entryLayout is a package manager's install of a release (the archive in libexec, ENTRY at its
// root, a prefix linking bin/jk into it) and a home beside it: the entry point's path through the
// prefix, and the home.
type entryLayout struct {
	libexecJk, prefixJk, home string
}

func layEntry(t *testing.T, marker bool) entryLayout {
	t.Helper()
	root := t.TempDir()
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	l := entryLayout{libexecJk: filepath.Join(root, "libexec", "bin", exeBase()), home: filepath.Join(root, "home")}
	if err := os.MkdirAll(filepath.Dir(l.libexecJk), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(l.libexecJk, []byte("entry"), 0o755); err != nil {
		t.Fatal(err)
	}
	if marker {
		if err := os.WriteFile(filepath.Join(root, "libexec", release.EntryFile), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	l.prefixJk = l.libexecJk
	if runtime.GOOS != "windows" {
		l.prefixJk = filepath.Join(root, "prefix", "bin", "jk")
		if err := os.MkdirAll(filepath.Dir(l.prefixJk), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(l.libexecJk, l.prefixJk); err != nil {
			t.Fatal(err)
		}
	}
	return l
}

// install makes l's home look installed on v.
func (l entryLayout) install(t *testing.T, v string) string {
	t.Helper()
	for _, d := range []string{"bin", "versions"} {
		if err := os.MkdirAll(filepath.Join(l.home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(l.home, "versions", "current"), []byte(v+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(l.home, "bin", exeBase())
	if err := os.WriteFile(exe, []byte("home jk"), 0o755); err != nil {
		t.Fatal(err)
	}
	return exe
}

func lookupOf(env map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := env[k]; return v, ok }
}

// findEntry: a home's own jk and a binary without ENTRY are no entry points; an entry point hands
// over to an installed home that passes its checks, installs into one with nothing installed, and
// refuses a home that fails a check, a relative JK_HOME, and a home whose jk is an entry point
// itself; with no home at all it runs as itself.
func TestFindEntry(t *testing.T) {
	for _, tc := range []struct {
		name    string
		marker  bool
		prep    func(t *testing.T, l entryLayout) (exe string, env map[string]string)
		entry   bool
		run     bool
		refused string
	}{
		{"a home's own jk", true, func(t *testing.T, l entryLayout) (string, map[string]string) {
			exe := l.install(t, "1.0.0")
			_ = os.WriteFile(filepath.Join(l.home, release.EntryFile), nil, 0o644) // not even then
			return exe, map[string]string{"JK_HOME": l.home}
		}, false, false, ""},
		{"no ENTRY (a test's or a development build)", false, func(t *testing.T, l entryLayout) (string, map[string]string) {
			l.install(t, "1.0.0")
			return l.prefixJk, map[string]string{"JK_HOME": l.home}
		}, false, false, ""},
		{"nothing installed", true, func(t *testing.T, l entryLayout) (string, map[string]string) {
			return l.prefixJk, map[string]string{"JK_HOME": l.home}
		}, true, false, ""},
		{"installed", true, func(t *testing.T, l entryLayout) (string, map[string]string) {
			l.install(t, "1.0.0")
			return l.prefixJk, map[string]string{"JK_HOME": l.home}
		}, true, true, ""},
		{"installed, the default home", true, func(t *testing.T, l entryLayout) (string, map[string]string) {
			l.install(t, "1.0.0")
			user := filepath.Dir(l.home)
			if err := os.Rename(l.home, filepath.Join(user, ".jk")); err != nil {
				t.Fatal(err)
			}
			return l.prefixJk, map[string]string{"HOME": user, "USERPROFILE": user}
		}, true, true, ""},
		{"installed, JK_HOME relative", true, func(t *testing.T, l entryLayout) (string, map[string]string) {
			l.install(t, "1.0.0")
			t.Chdir(filepath.Dir(l.home))
			return l.prefixJk, map[string]string{"JK_HOME": "home"}
		}, true, false, "give JK_HOME as an absolute path"},
		{"no HOME and no JK_HOME: runs as itself", true, func(t *testing.T, l entryLayout) (string, map[string]string) {
			return l.prefixJk, map[string]string{}
		}, true, false, ""},
		{"bin/jk missing but current set: a first run", true, func(t *testing.T, l entryLayout) (string, map[string]string) {
			_ = os.Remove(l.install(t, "1.0.0"))
			return l.prefixJk, map[string]string{"JK_HOME": l.home}
		}, true, false, ""},
		{"the home's jk an entry point itself", true, func(t *testing.T, l entryLayout) (string, map[string]string) {
			l.install(t, "1.0.0")
			_ = os.WriteFile(filepath.Join(l.home, release.EntryFile), nil, 0o644)
			return l.prefixJk, map[string]string{"JK_HOME": l.home}
		}, true, false, "is itself a package manager's jk"},
		{"a home that fails a check", true, func(t *testing.T, l entryLayout) (string, map[string]string) {
			exe := l.install(t, "1.0.0")
			_ = os.Remove(exe)
			_ = os.Mkdir(exe, 0o755)
			return l.prefixJk, map[string]string{"JK_HOME": l.home}
		}, true, false, "not a regular file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := layEntry(t, tc.marker)
			exe, env := tc.prep(t, l)
			e := findEntry(exe, lookupOf(env))
			if (e != nil) != tc.entry {
				t.Fatalf("findEntry = %+v, want an entry point: %v", e, tc.entry)
			}
			if e == nil {
				return
			}
			if e.exe != l.libexecJk {
				t.Errorf("exe %q, want the real path %q", e.exe, l.libexecJk)
			}
			if got := e.run != ""; got != tc.run {
				t.Errorf("run %q, want one: %v", e.run, tc.run)
			}
			if e.run != "" && filepath.Base(filepath.Dir(e.run)) != "bin" {
				t.Errorf("run %q", e.run)
			}
			if tc.refused == "" && e.refused != "" || !strings.Contains(e.refused, tc.refused) {
				t.Errorf("refused %q, want %q", e.refused, tc.refused)
			}
		})
	}
}

// enter hands an entry point over with argv as given (jkx stays jkx), never a role; the home's own
// jk is no entry point.
func TestEnter(t *testing.T) {
	l := layEntry(t, true)
	homeJk := l.install(t, "1.0.0")
	env := map[string]string{"JK_HOME": l.home}
	type call struct {
		exe  string
		argv []string
	}
	var calls []call
	run := func(exe string, argv []string) (int, error) {
		calls = append(calls, call{exe, slices.Clone(argv)})
		return 7, nil
	}
	for _, tc := range []struct {
		name string
		argv []string
		want bool
	}{
		{"a verb", []string{"jk", "build", "-q"}, true},
		{"jkx", []string{"/prefix/bin/jkx", "tsc", "--version"}, true},
		{"jk --version", []string{"jk", "--version"}, true},
		{"the daemon role", []string{"jk", "daemon", "run"}, false},
		{"the cache program role", []string{"jk", "gocacheprog"}, false},
		{"jkx daemon run is a tool's", []string{"jkx", "daemon", "run"}, true},
	} {
		calls = nil
		e, code, done := enter(l.prefixJk, nil, tc.argv, lookupOf(env), run)
		if done != tc.want || (done && (code != 7 || len(calls) != 1 || !slices.Equal(calls[0].argv, tc.argv) || calls[0].exe != homeJk)) {
			t.Errorf("%s: enter = %+v, %d, %v; calls %+v", tc.name, e, code, done, calls)
		}
		if !tc.want && (e != nil || len(calls) != 0) {
			t.Errorf("%s: a role was handed over: %+v, %+v", tc.name, e, calls)
		}
	}

	// The home's own jk: no entry point.
	if e, _, done := enter(homeJk, nil, []string{"jk", "build"}, func(k string) (string, bool) {
		if k == "JK_HOME" {
			return l.home, true
		}
		return os.LookupEnv(k)
	}, run); e != nil || done {
		t.Fatalf("the home's jk: %+v, %v", e, done)
	}

	// A start that fails is a refusal: nothing ran, and the command says why.
	e, _, done := enter(l.prefixJk, nil, []string{"jk", "build"}, lookupOf(env), func(string, []string) (int, error) {
		return 0, errors.New("exec format error")
	})
	if done || e == nil || e.run != "" || !strings.Contains(e.refused, "could not start "+homeJk) {
		t.Errorf("a failed start: %+v, %v", e, done)
	}
}

// A refused entry point fails every command with exit 2, saying why (on stderr; a record under
// -O jsonl; never on jk mcp's stdout), but --version, --help, agent-hook and completion answer.
func TestEntryRefusal(t *testing.T) {
	for _, tc := range []struct {
		argv               []string
		code               int
		outHas, errHas     string
		outEmpty, errEmpty bool
	}{
		{[]string{"build"}, 2, "", "the home is not right", true, false},
		{[]string{"-O", "jsonl", "status"}, 2, `"error"`, "", false, true},
		{[]string{"mcp"}, 2, "", "the home is not right", true, false},
		{[]string{"--version"}, 0, "jk " + version, "", false, true},
		{[]string{"version"}, 0, "jk " + version, "", false, true},
		{[]string{"build", "--help"}, 0, "build", "", false, true},
		// The hook an agent runs on every tool call, and the shell's completion, never fail.
		{[]string{"agent-hook", "--deny", "mk"}, 0, `{"hookSpecificOutput":`, "", false, true},
		{[]string{"completion", "bash"}, 0, "Completion", "", false, true},
		// An explicit update keeps the refusal.
		{[]string{"self", "update"}, 2, "", "the home is not right", true, false},
	} {
		h := newHarness(t, nil)
		h.c.stdin = strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"mk x"}}`)
		h.c.entry = &entryPoint{exe: "/x/libexec/bin/jk", home: filepath.Join(t.TempDir(), "home"), refused: "the home is not right"}
		code := h.run(tc.argv...)
		out, errs := h.out.String(), h.err.String()
		if code != tc.code || !strings.Contains(out, tc.outHas) || !strings.Contains(errs, tc.errHas) ||
			tc.outEmpty && out != "" || tc.errEmpty && errs != "" {
			t.Errorf("%v: exit %d\nstdout %q\nstderr %q", tc.argv, code, out, errs)
		}
	}
}

// runHome on Unix replaces the process with the home's jk, argv and the environment kept: the exit
// code is the home's jk's.
func TestRunHomeExecs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix exec")
	}
	if os.Getenv("JK_TEST_RUNHOME") == "1" {
		_, err := runHome("/bin/sh", []string{"sh", "-c", `[ "$JK_TEST_RUNHOME" = 1 ] && [ "$0" = sh ] && exit 7; exit 3`})
		t.Fatalf("runHome returned: %v", err)
	}
	cmd := exec.CommandContext(context.Background(), os.Args[0], "-test.run=^TestRunHomeExecs$", "-test.count=1")
	cmd.Env = append(os.Environ(), "JK_TEST_RUNHOME=1")
	err := cmd.Run()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 7 {
		t.Fatalf("the exec'd program: %v", err)
	}
}
