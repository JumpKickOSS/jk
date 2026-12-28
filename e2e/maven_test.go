package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/osfile"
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
	// MAVEN_USER_HOME: where a wrapper keeps its distributions; Windows PowerShell's $HOME, which
	// mvnw.cmd reads otherwise, is the account's profile whatever USERPROFILE says.
	e.vars = append(e.vars, "JK_PACKS="+packs, "JAVA_HOME="+jdkHome(), "MAVEN_USER_HOME="+filepath.Join(e.user, ".m2"))
	for i, kv := range e.vars {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			e.vars[i] = "PATH=" + filepath.Join(home, "bin") + string(os.PathListSeparator) + v
		}
	}
	copyTree(t, repo, filepath.Join(e.user, ".m2", "repository"))
	return e
}

// mvnLauncher is the name of Maven's launcher in an install's bin: mvn.cmd on Windows, where
// Maven ships no .exe.
func mvnLauncher() string {
	if runtime.GOOS == "windows" {
		return "mvn.cmd"
	}
	return "mvn"
}

// mavenHome is a Maven installation on this machine, or "".
func mavenHome() string {
	ok := func(h string) bool { return h != "" && fileExists(filepath.Join(h, "bin", mvnLauncher())) }
	for _, h := range []string{os.Getenv("JK_E2E_MAVEN_HOME"), os.Getenv("MAVEN_HOME")} {
		if ok(h) {
			return h
		}
	}
	if p, err := exec.LookPath("mvn"); err == nil {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			p = r
		}
		h := filepath.Dir(filepath.Dir(p))
		if ok(filepath.Join(h, "libexec")) {
			h = filepath.Join(h, "libexec") // Homebrew's: bin/mvn starts libexec/bin/mvn
		}
		if ok(h) {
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

	// The output contract for a person: each mode's run does Maven's work (an edit before the
	// second). -O jsonl's is the one-module edit's run below.
	for i, mode := range []outMode{modeANSI, modePlain} {
		t.Run(mode.name, func(t *testing.T) {
			if i > 0 {
				appendTo(t, main, fmt.Sprintf("// edit %d\n", i))
			}
			r := e.run(dir, mode.extra, filepath.Join(bin, exe("jk")), append([]string{"build", "--offline"}, mode.args...)...)
			if r.code != 0 {
				t.Fatalf("jk build: %s", r)
			}
			var lines []string
			for _, l := range strings.Split(r.stdout+r.stderr, "\n") {
				if strings.TrimSpace(l) != "" {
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
	// From a module's directory the build is the reactor's, the same pass.
	if r := e.jk(filepath.Join(dir, "core"), "build", "--offline", "-O", "jsonl"); r.code != 0 || stepStatuses(t, r.stdout)[". maven:package"] != "cached" {
		t.Errorf("jk build in core/ is not the reactor's cached pass:\n%s", r)
	}
	// jk test after jk build is the same pass.
	if r := e.jk(dir, "test", "--offline", "-O", "jsonl"); r.code != 0 || stepStatuses(t, r.stdout)[". maven:package"] != "cached" {
		t.Errorf("jk test after jk build ran again:\n%s", r)
	}

	// A one-module edit runs Maven again, and -O jsonl carries Maven's own log and nothing on
	// stderr; a deleted target runs Maven again too (it is kept by digest).
	appendTo(t, greeter, "// changed\n")
	if r := e.jk(dir, "build", "--offline", "-O", "jsonl"); r.code != 0 || stepStatuses(t, r.stdout)[". maven:package"] != "succeeded" {
		t.Errorf("the build after an edit to core did not run Maven:\n%s", r)
	} else {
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
	// Workspace-relative with forward slashes on every platform, as every located diagnostic is.
	if !strings.Contains(r.stdout+r.stderr, "core/src/main/java/com/acme/core/Broken.java:3:") {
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

// mavenVersion is the version of the Maven installed at home, from its lib/maven-core-*.jar.
func mavenVersion(t *testing.T, home string) string {
	t.Helper()
	ms, _ := filepath.Glob(filepath.Join(home, "lib", "maven-core-*.jar"))
	re := regexp.MustCompile(`^maven-core-(\d[^/]*)\.jar$`)
	for _, m := range ms {
		if g := re.FindStringSubmatch(filepath.Base(m)); g != nil {
			return g[1]
		}
	}
	t.Fatalf("no maven-core jar in %s/lib", home)
	return ""
}

// installMaven copies the Maven installed at home to dir, its launchers executable.
func installMaven(t *testing.T, home, dir string) {
	t.Helper()
	if r, err := filepath.EvalSymlinks(home); err == nil {
		home = r // SDKMAN's current is a link
	}
	copyTree(t, home, dir)
	bins, _ := filepath.Glob(filepath.Join(dir, "bin", "*"))
	for _, b := range bins {
		if err := os.Chmod(b, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

// mavenToolNote is the message of the run's maven:tool diagnostic: what ran Maven.
func mavenToolNote(t *testing.T, out string) string {
	t.Helper()
	for _, ev := range events(t, out) {
		if d, _ := ev["diagnostic"].(map[string]any); d != nil && ev["type"] == "diagnostic" && d["code"] == "maven:tool" {
			return fmt.Sprint(d["message"])
		}
	}
	return ""
}

// wrapperDist is where the Apache Maven Wrapper (3.3) looks for the distribution of url under the
// Maven user home: wrapper/dists/<the zip's name without -bin.zip>/<a hash of url>, the hash
// Java's String.hashCode in hexadecimal for mvnw and SHA-256 in hexadecimal for mvnw.cmd.
func wrapperDist(userHome, url string) string {
	name := strings.TrimSuffix(strings.TrimSuffix(url[strings.LastIndex(url, "/")+1:], ".zip"), "-bin")
	var hash string
	if runtime.GOOS == "windows" {
		sum := sha256.Sum256([]byte(url))
		hash = hex.EncodeToString(sum[:])
	} else {
		var h uint32
		for _, c := range []byte(url) {
			h = h*31 + uint32(c)
		}
		hash = fmt.Sprintf("%x", h)
	}
	return filepath.Join(userHome, "wrapper", "dists", name, hash)
}

// TestMavenWrapper: a project with the Maven wrapper (the Apache Maven Wrapper's own mvnw and
// mvnw.cmd, testdata/mavenwrapper) builds through it, not through the Maven on PATH: the wrapper
// runs the distribution its properties pin, here the machine's Maven placed where the wrapper
// keeps what it downloaded, so nothing is fetched. Its pin is an input: an edit to the properties
// runs Maven again.
func TestMavenWrapper(t *testing.T) {
	e := mavenEnv(t)
	home := mavenHome()
	version := mavenVersion(t, home)
	dir := fixture(t, "mavenreactor")
	for _, f := range []string{"mvnw", "mvnw.cmd"} {
		copyTree(t, filepath.Join("testdata", "mavenwrapper", f), filepath.Join(dir, f))
	}
	if err := os.Chmod(filepath.Join(dir, "mvnw"), 0o755); err != nil {
		t.Fatal(err)
	}
	url := fmt.Sprintf("https://repo.maven.apache.org/maven2/org/apache/maven/apache-maven/%s/apache-maven-%s-bin.zip", version, version)
	props := filepath.Join(dir, ".mvn", "wrapper", "maven-wrapper.properties")
	writeAll(t, props, "wrapperVersion=3.3.4\ndistributionType=only-script\ndistributionUrl="+url+"\n")
	// The wrapper's mirror is a port nothing listens on: a distribution placed where the wrapper
	// does not look fails the download at once, and no test reaches the network. The wrapper
	// hashes the URL with the mirror in it.
	const mirror = "http://127.0.0.1:9"
	e.vars = append(e.vars, "MVNW_REPOURL="+mirror)
	// The distribution says when it runs: a line of its own launcher's, before Maven's.
	dist := wrapperDist(filepath.Join(e.user, ".m2"), mirror+"/org/apache/maven/"+strings.SplitN(url, "/org/apache/maven/", 2)[1])
	installMaven(t, home, dist)
	const marker = "jk-e2e: the distribution the wrapper pins runs"
	if runtime.GOOS == "windows" {
		launcher := filepath.Join(dist, "bin", "mvn.cmd")
		write(t, launcher, "@echo "+marker+"\r\n"+read(t, launcher))
	} else {
		launcher := filepath.Join(dist, "bin", "mvn")
		first, rest, _ := strings.Cut(read(t, launcher), "\n")
		write(t, launcher, first+"\necho '"+marker+"'\n"+rest)
		if err := os.Chmod(launcher, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	before := projectFiles(t, dir)

	r := e.jk(dir, "build", "--offline", "-O", "jsonl")
	if r.code != 0 {
		t.Fatalf("jk build through the wrapper: %s", r)
	}
	if note := mavenToolNote(t, r.stdout); !strings.Contains(note, "the Maven wrapper") {
		t.Errorf("the build's maven:tool note is %q, want the Maven wrapper", note)
	}
	var ran, success bool
	for _, ev := range events(t, r.stdout) {
		if ev["type"] == "output" {
			ran = ran || strings.Contains(fmt.Sprint(ev["line"]), marker)
			success = success || strings.Contains(fmt.Sprint(ev["line"]), "BUILD SUCCESS")
		}
	}
	if !ran || !success {
		t.Errorf("the wrapper's distribution ran %v, Maven succeeded %v:\n%s", ran, success, r.stdout)
	}
	if got := casesIn(t, r.stdout); len(got) != 3 {
		t.Errorf("the build through the wrapper reported %d test cases, want 3: %v", len(got), got)
	}
	if r := e.jk(dir, "build", "--offline", "-O", "jsonl"); r.code != 0 || stepStatuses(t, r.stdout)[". maven:package"] != "cached" {
		t.Errorf("the second build through the wrapper ran again:\n%s", r)
	}
	appendTo(t, props, "# pinned\n")
	if r := e.jk(dir, "build", "--offline", "-O", "jsonl"); r.code != 0 || stepStatuses(t, r.stdout)[". maven:package"] != "succeeded" {
		t.Errorf("the build after an edit to the wrapper's properties did not run Maven:\n%s", r)
	}
	if after := projectFiles(t, dir); !slices.Equal(before, after) {
		t.Errorf("jk wrote into the project outside target:\nbefore %v\nafter  %v", before, after)
	}
}

// TestMavenFromSDKMAN: with no wrapper and no mvn on PATH, the build finds the Maven SDKMAN
// installed under the person's home.
func TestMavenFromSDKMAN(t *testing.T) {
	e := mavenEnv(t)
	home := mavenHome()
	// PATH without any directory holding a Maven launcher; a system directory holding one (a
	// distribution's /usr/bin/mvn) cannot be left out, and the test skips.
	for i, kv := range e.vars {
		v, ok := strings.CutPrefix(kv, "PATH=")
		if !ok {
			continue
		}
		var keep []string
		for _, d := range filepath.SplitList(v) {
			if fileExists(filepath.Join(d, mvnLauncher())) {
				if fileExists(filepath.Join(d, "sh")) || fileExists(filepath.Join(d, "cmd.exe")) {
					t.Skipf("Maven is installed in a system directory on PATH (%s)", d)
				}
				continue
			}
			keep = append(keep, d)
		}
		e.vars[i] = "PATH=" + strings.Join(keep, string(os.PathListSeparator))
	}
	version := mavenVersion(t, home)
	installMaven(t, home, filepath.Join(e.user, ".sdkman", "candidates", "maven", version))
	dir := fixture(t, "mavenreactor")

	r := e.jk(dir, "build", "--offline", "-O", "jsonl")
	if r.code != 0 {
		t.Fatalf("jk build with SDKMAN's Maven: %s", r)
	}
	want := filepath.Join(".sdkman", "candidates", "maven", version, "bin")
	if note := mavenToolNote(t, r.stdout); !strings.Contains(note, "Maven "+version) || !strings.Contains(note, want) {
		t.Errorf("the build's maven:tool note is %q, want Maven %s from %s", note, version, want)
	}
	if got := casesIn(t, r.stdout); len(got) != 3 {
		t.Errorf("the build with SDKMAN's Maven reported %d test cases, want 3: %v", len(got), got)
	}
}

// TestMavenWithoutJDKKind: with no pack declaring the JDK kind Maven runs on (no Java pack
// installed), a Maven project's build fails before it starts, naming the kind and the pack that
// needs it.
func TestMavenWithoutJDKKind(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "mavenreactor")
	r := e.jk(dir, "build", "--offline", "--no-ansi")
	if r.code == 0 {
		t.Fatalf("a Maven build with no pack declaring the JDK kind passed: %s", r)
	}
	if want := `no installed pack provides toolchain kind "jdk", which pack maven needs`; !strings.Contains(r.stdout+r.stderr, want) {
		t.Errorf("the failure does not say %q:\n%s", want, r)
	}
}

// TestMavensReportsAreMasked: the reports Maven leaves in the modules' target hold no secret of what the
// tests printed, named or failed with, and are their owner's alone, after a pass, its replay and a failure;
// and Maven's own runs go on beside them.
func TestMavensReportsAreMasked(t *testing.T) {
	e := mavenEnv(t)
	dir := fixture(t, "mavenreactor")
	write(t, filepath.Join(dir, ".env"), "DB_PASSWORD="+dotenvSecret+"\n")
	writeAll(t, filepath.Join(dir, "core/src/test/java/com/acme/core/SaysTest.java"), `package com.acme.core;

import static org.junit.jupiter.api.Assertions.assertFalse;

import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;

class SaysTest {
    @Test
    void says() throws Exception {
        String secret = Files.readString(Path.of("..", ".env")).strip().substring("DB_PASSWORD=".length());
        System.out.println("halves " + secret);
        System.err.println("{\"line\":\"" + secret.replace("\\", "\\\\").replace("\"", "\\\"") + "\"}");
        assertFalse(Files.exists(Path.of("..", "red")), "login with " + secret);
    }
}
`)
	search := func(when string) {
		t.Helper()
		masked := 0
		for _, root := range []string{dir, e.home} {
			if err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
				if err != nil || !d.Type().IsRegular() || p == filepath.Join(dir, ".env") || filepath.Ext(p) == ".lock" {
					return err
				}
				b, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				clean(t, when+": "+p, string(b))
				if !strings.Contains(p, "surefire-reports") {
					return nil
				}
				if strings.Contains(string(b), "halves ***") {
					masked++
				}
				if err := osfile.OpenToOthers(p, osfile.ReadAccess|osfile.WriteAccess); err != nil {
					t.Errorf("%s: %v", when, err)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		}
		if masked == 0 {
			t.Errorf("%s: no report of Maven's holds what the test printed, masked", when)
		}
	}
	run := func(want int, args ...string) result {
		t.Helper()
		r := e.jk(dir, args...)
		if r.code != want {
			t.Fatalf("%v: want exit %d: %s", args, want, r)
		}
		clean(t, "what the run said", r.stdout+r.stderr)
		return r
	}
	run(0, "test", "--offline")
	search("after a pass")
	if r := run(0, "-O", "jsonl", "test", "--offline"); !strings.Contains(r.stdout, `"cached"`) && !strings.Contains(r.stdout, "cache-hit") {
		t.Errorf("a result with its secrets masked is not replayed: %s", tail(r.stdout, 5))
	}
	if err := os.RemoveAll(filepath.Join(dir, "core", "target")); err != nil {
		t.Fatal(err)
	}
	run(0, "test", "--offline")
	search("after a replay")
	runTool(t, e, dir, filepath.Join(mavenHome(), "bin", mvnLauncher()), "-B", "-q", "-o", "test")
	if got := junitCases(t, dir, "surefire-reports"); len(got) != 4 {
		t.Errorf("Maven's own run reports %q", got)
	}
	write(t, filepath.Join(dir, "red"), "")
	run(4, "test", "--offline", "--rerun")
	search("after a failure")
}
