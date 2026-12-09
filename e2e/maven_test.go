package e2e

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// An unmodified Maven project through the real jk and jkd (the maven pack, docs/design/
// native-builds.md): a reactor with a pom.xml and no jk.toml builds and tests with the machine's
// own Maven on the JDK its POM asks for, offline, from a private local repository seeded by
// packs/maven/test-seed.sh (JK_E2E_MAVEN_REPO). The JDK kind is the Java pack's, so these tests
// skip without an assembled Java pack, as the Java tests do.

// mavenEnv is newEnv with the packs directory (the Java pack's JDK kind), a JDK, the machine's
// Maven on the child's PATH and a private ~/.m2/repository copied from the seed; or a skip naming
// what is missing.
func mavenEnv(t *testing.T) *env {
	t.Helper()
	repo := os.Getenv("JK_E2E_MAVEN_REPO")
	if repo == "" {
		t.Skip("no seeded Maven repository: JK_E2E_MAVEN_REPO (packs/maven/test-seed.sh)")
	}
	home := mavenHome()
	if home == "" {
		t.Skip("no Maven (JK_E2E_MAVEN_HOME, MAVEN_HOME, mvn on PATH or SDKMAN's current)")
	}
	packs := javaPacks(t)
	parallel(t, jvmSlots)
	e := newEnv(t)
	e.vars = append(e.vars, "JK_PACKS="+packs, "JAVA_HOME="+jdkHome())
	for i, kv := range e.vars {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			e.vars[i] = "PATH=" + filepath.Join(home, "bin") + string(os.PathListSeparator) + v
		}
	}
	copyTree(t, repo, filepath.Join(e.user, ".m2", "repository"))
	return e
}

// mavenHome is a Maven installation on this machine, or "".
func mavenHome() string {
	ok := func(h string) bool { return h != "" && fileExists(filepath.Join(h, "bin", exe("mvn"))) }
	for _, h := range []string{os.Getenv("JK_E2E_MAVEN_HOME"), os.Getenv("MAVEN_HOME")} {
		if ok(h) {
			return h
		}
	}
	if p, err := exec.LookPath("mvn"); err == nil {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			p = r
		}
		if h := filepath.Dir(filepath.Dir(p)); ok(h) {
			return h
		}
	}
	if u, err := os.UserHomeDir(); err == nil {
		if h := filepath.Join(u, ".sdkman", "candidates", "maven", "current"); ok(h) {
			return h
		}
	}
	return ""
}

// projectFiles is every file of dir outside the modules' target directories, relative.
func projectFiles(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == "target" {
			return filepath.SkipDir
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

// TestMavenReactor: build, the output contract in the three modes (each run doing Maven's work),
// a no-op that runs nothing, a one-module edit, the tests' results in the journal's channels, one
// selected test, a located compile error, and nothing written into the project but Maven's own
// target directories.
func TestMavenReactor(t *testing.T) {
	e := mavenEnv(t)
	dir := fixture(t, "mavenreactor")
	before := projectFiles(t, dir)
	results := e.out(dir, "jk-results.md")
	greeter := filepath.Join(dir, "core", "src", "main", "java", "com", "acme", "core", "Greeter.java")
	main := filepath.Join(dir, "app", "src", "main", "java", "com", "acme", "app", "Main.java")

	// The output contract: each mode's run does Maven's work (an edit before each).
	for i, mode := range allModes {
		t.Run(mode.name, func(t *testing.T) {
			if i > 0 {
				appendTo(t, main, fmt.Sprintf("// edit %d\n", i))
			}
			r := e.run(dir, mode.extra, filepath.Join(bin, exe("jk")), append([]string{"build", "--offline"}, mode.args...)...)
			if r.code != 0 {
				t.Fatalf("jk build: %s", r)
			}
			if mode.name == modeJSONL.name {
				if got := stepStatuses(t, r.stdout)[". maven:package"]; got != "succeeded" {
					t.Fatalf("the reactor's mvn package step is %q, want succeeded:\n%s", got, r.stdout)
				}
				outputs := 0
				for _, ev := range events(t, r.stdout) {
					if ev["type"] == "output" && strings.Contains(fmt.Sprint(ev["line"]), "BUILD SUCCESS") {
						outputs++
					}
				}
				if outputs == 0 {
					t.Errorf("-O jsonl lacks Maven's own log (no BUILD SUCCESS line):\n%s", r.stdout)
				}
				if strings.TrimSpace(r.stderr) != "" {
					t.Errorf("-O jsonl wrote to stderr: %q", r.stderr)
				}
				return
			}
			var lines []string
			for _, l := range strings.Split(r.stdout+r.stderr, "\n") {
				if strings.TrimSpace(l) != "" && !strings.HasPrefix(l, "Picked up JAVA_TOOL_OPTIONS: ") {
					lines = append(lines, l)
				}
			}
			if len(lines) != 1 || !strings.Contains(lines[0], "Build successful") {
				t.Errorf("a person sees %d lines, want the settled Build line alone:\n%s", len(lines), strings.Join(lines, "\n"))
			}
			if (mode.name == modeANSI.name) != strings.Contains(r.stdout, "\x1b[") {
				t.Errorf("%s mode with escapes %v:\n%q", mode.name, strings.Contains(r.stdout, "\x1b["), r.stdout)
			}
		})
	}
	for _, jar := range []string{"core/target/core-1.0.0-SNAPSHOT.jar", "app/target/app-1.0.0-SNAPSHOT.jar"} {
		if !fileExists(filepath.Join(dir, filepath.FromSlash(jar))) {
			t.Errorf("the build left no %s", jar)
		}
	}
	md := read(t, results)
	for _, want := range []string{"3 passed (3 total)", "| core | 0 | 0 | 2 | 2 |", "| app | 0 | 0 | 1 | 1 |"} {
		if !strings.Contains(md, want) {
			t.Errorf("jk-results.md lacks %s:\n%s", want, md)
		}
	}

	// A no-op: nothing runs, the tests' results replay.
	r := e.jk(dir, "build", "--offline", "-O", "jsonl")
	if r.code != 0 {
		t.Fatalf("no-op build: %s", r)
	}
	if got := stepStatuses(t, r.stdout)[". maven:package"]; got != "cached" {
		t.Errorf("the no-op's mvn package step is %q, want cached:\n%s", got, r.stdout)
	}
	if n := casesIn(t, r.stdout); len(n) != 3 {
		t.Errorf("the no-op replays %d test cases, want 3: %v", len(n), n)
	}
	// jk test after jk build is the same pass.
	if r := e.jk(dir, "test", "--offline", "-O", "jsonl"); r.code != 0 || stepStatuses(t, r.stdout)[". maven:package"] != "cached" {
		t.Errorf("jk test after jk build ran again:\n%s", r)
	}

	// A one-module edit runs Maven again; a deleted target does too (it is kept by digest).
	appendTo(t, greeter, "// changed\n")
	if r := e.jk(dir, "build", "--offline", "-O", "jsonl"); r.code != 0 || stepStatuses(t, r.stdout)[". maven:package"] != "succeeded" {
		t.Errorf("the build after an edit to core did not run Maven:\n%s", r)
	}
	if err := os.RemoveAll(filepath.Join(dir, "app", "target")); err != nil {
		t.Fatal(err)
	}
	if r := e.jk(dir, "build", "--offline", "-O", "jsonl"); r.code != 0 || stepStatuses(t, r.stdout)[". maven:package"] != "succeeded" {
		t.Errorf("the build after app/target was deleted did not run Maven:\n%s", r)
	}
	if !fileExists(filepath.Join(dir, "app", "target", "app-1.0.0-SNAPSHOT.jar")) {
		t.Errorf("the build after app/target was deleted left no jar")
	}

	// One selected test: Surefire runs it alone, and only it is reported.
	r = e.jk(dir, "test", "--offline", "-O", "jsonl", "-S", "com.acme.core.GreeterTest#greetsByName")
	if r.code != 0 {
		t.Fatalf("jk test -S: %s", r)
	}
	if got := casesIn(t, r.stdout); !slices.Equal(got, []string{"core com.acme.core.GreeterTest greetsByName passed"}) {
		t.Errorf("jk test -S GreeterTest#greetsByName reported %v", got)
	}
	// A module: its tests alone, the module it needs built but not tested.
	r = e.jk(dir, "test", "--offline", "-O", "jsonl", "-S", "app")
	if r.code != 0 {
		t.Fatalf("jk test -S app: %s", r)
	}
	if got := casesIn(t, r.stdout); !slices.Equal(got, []string{"app com.acme.app.MainTest printsTheGreeting passed"}) {
		t.Errorf("jk test -S app reported %v", got)
	}

	// A compile error is located where javac locates it, for a person and for agents.
	broken := filepath.Join(dir, "core", "src", "main", "java", "com", "acme", "core", "Broken.java")
	writeAll(t, broken, "package com.acme.core;\n\nclass Broken { int x = ; }\n")
	r = e.jk(dir, "build", "--offline", "--no-ansi")
	if r.code == 0 {
		t.Fatalf("a build with a compile error passed: %s", r)
	}
	if !strings.Contains(r.stdout+r.stderr, filepath.Join("core", "src", "main", "java", "com", "acme", "core", "Broken.java")+":3:") {
		t.Errorf("the compile error is not located at Broken.java:3:\n%s", r)
	}
	if err := os.Remove(broken); err != nil {
		t.Fatal(err)
	}

	if after := projectFiles(t, dir); !slices.Equal(before, after) {
		t.Errorf("jk wrote into the project outside target:\nbefore %v\nafter  %v", before, after)
	}
}

// casesIn is each test-case event of a jsonl run as "<container…> <case> <outcome>", in order.
func casesIn(t *testing.T, out string) []string {
	t.Helper()
	var got []string
	for _, ev := range events(t, out) {
		if ev["type"] != "test-case" {
			continue
		}
		res, _ := ev["result"].(map[string]any)
		id, _ := res["test"].(map[string]any)
		var parts []string
		if cs, ok := id["container"].([]any); ok {
			for _, c := range cs {
				parts = append(parts, fmt.Sprint(c))
			}
		}
		got = append(got, strings.Join(append(parts, fmt.Sprint(id["case"]), fmt.Sprint(res["outcome"])), " "))
	}
	return got
}

func appendTo(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

// TestMavenWithJKTomlIsJumpKickJava: a pom.xml beside a jk.toml is what jk import read, never a
// Maven build: the member is the Java pack's, and the maven pack plans nothing.
func TestMavenWithJKTomlIsJumpKickJava(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the Java pack's own tests cover Windows")
	}
	e := newEnv(t)
	dir := filepath.Join(t.TempDir(), "both")
	writeAll(t, filepath.Join(dir, "pom.xml"), "<project><modelVersion>4.0.0</modelVersion><groupId>g</groupId><artifactId>a</artifactId><version>1</version></project>\n")
	writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"both\"\nversion = \"1.0.0\"\n")
	r := e.jk(dir, "build", "-O", "jsonl")
	if strings.Contains(r.stdout, "maven:") {
		t.Errorf("the maven pack planned a member that has a jk.toml:\n%s", r.stdout)
	}
}
