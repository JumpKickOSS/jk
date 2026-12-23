package javapack_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/packs/java/javatest"
	"jumpkick.build/jk/protocol"
)

const readsTest = `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotEquals;

import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;

class ReadsTest {
    @Test
    void matchesTheGoldenFile() throws Exception {
        assertEquals("Hello, World!", Files.readString(Path.of("src/test/data/golden.txt")).strip());
    }

    @Test
    void isNotToldToFail() {
        assertNotEquals("boom", System.getenv("JKD_PACK_TEST_STYLE"));
    }
}
`

// TestTestResultsKeyWhatTheTestsRead: a test result is replayed only while what the tests read
// holds: a data file they open by path (outside the classpath) and a variable of the caller's
// environment they look up. The first run finds the reads and is stored under the key they give
// (jkd's two-level key: the planned key leads to what the run read, valued again on lookup), so
// the second replays; a read's value moving re-runs, by content and by value or unset.
func TestTestResultsKeyWhatTheTestsRead(t *testing.T) {
	f := setup(t)
	dir := fixture(t)
	write(t, filepath.Join(dir, "src/test/java/com/example/ReadsTest.java"), readsTest)
	golden := filepath.Join(dir, "src/test/data/golden.txt")
	write(t, golden, "Hello, World!\n")
	b := newBuilder(t, f, dir)
	// The job's environment: what the test JVMs start from and what jkd keys a read on (the two
	// must agree, as RunOptions says).
	base := []string{}
	for _, kv := range f.env() {
		if !strings.HasPrefix(kv, "JKD_") {
			base = append(base, kv)
		}
	}
	b.jobEnv = base

	did, _ := b.build()
	expect(t, "first build", did, map[string]string{"test": "ran"})
	did, _ = b.build()
	expect(t, "second build (the first run's reads keyed it)", did, map[string]string{"test": "cached"})

	write(t, golden, "Hello, Moon!\n")
	did, _ = b.build()
	expect(t, "golden file edited", did, map[string]string{"compile-test": "cached", "test": "failed"})
	// The newest run went red: the green before it does not answer, the tests run once.
	write(t, golden, "Hello, World!\n")
	did, _ = b.build()
	expect(t, "golden file restored", did, map[string]string{"test": "ran"})
	did, _ = b.build()
	expect(t, "golden file restored, unchanged", did, map[string]string{"test": "cached"})

	b.jobEnv = append(slices.Clone(base), "JKD_PACK_TEST_STYLE=boom")
	did, _ = b.build()
	expect(t, "a variable the tests read set by the caller", did, map[string]string{"test": "failed"})
	b.jobEnv = base
	did, _ = b.build()
	expect(t, "the variable unset again", did, map[string]string{"test": "ran"})
	did, _ = b.build()
	expect(t, "the variable unset again, unchanged", did, map[string]string{"test": "cached"})
}

const listingTest = `package com.example;

import static org.junit.jupiter.api.Assertions.assertNotEquals;

import java.util.Map;
import org.junit.jupiter.api.Test;

class ListingTest {
    @Test
    void bindsTheVariablesItFinds() {
        Map<String, String> env = System.getenv();
        int found = 0;
        for (String name : env.keySet()) if (name.startsWith("JKD_LISTED_")) found++;
        assertNotEquals(0, found);
        assertNotEquals("boom", env.get("JKD_LISTED_STYLE"));
    }
}
`

// TestListingTestsAreCachedOnTheNamesAndTheValuesRead: a suite that lists the environment's names
// (Spring binds its properties so) is cached, keyed as jk's engine keys it: on the names the
// caller's environment holds and on the values the suite read (through the map as by name). A
// variable it never read changing its value replays the result; the one it read changing reruns
// it; a variable newly set reruns it.
func TestListingTestsAreCachedOnTheNamesAndTheValuesRead(t *testing.T) {
	f := setup(t)
	dir := fixture(t)
	write(t, filepath.Join(dir, "src/test/java/com/example/ListingTest.java"), listingTest)
	b := newBuilder(t, f, dir)
	base := []string{}
	for _, kv := range f.env() {
		if !strings.HasPrefix(kv, "JKD_") {
			base = append(base, kv)
		}
	}
	with := func(kv ...string) []string { return append(slices.Clone(base), kv...) }

	b.jobEnv = with("JKD_LISTED_STYLE=calm", "JKD_UNRELATED=1")
	did, _ := b.build()
	expect(t, "first build", did, map[string]string{"test": "ran"})
	did, _ = b.build()
	expect(t, "second build (the first run's listing and read keyed it)", did, map[string]string{"test": "cached"})

	b.jobEnv = with("JKD_LISTED_STYLE=calm", "JKD_UNRELATED=2")
	did, _ = b.build()
	expect(t, "a variable the tests never read changed its value", did, map[string]string{"test": "cached"})

	b.jobEnv = with("JKD_LISTED_STYLE=boom", "JKD_UNRELATED=2")
	did, _ = b.build()
	expect(t, "the variable the tests read changed", did, map[string]string{"test": "failed"})
	// The newest run went red: the green before it does not answer, the tests run once.
	b.jobEnv = with("JKD_LISTED_STYLE=calm", "JKD_UNRELATED=2")
	did, _ = b.build()
	expect(t, "the variable restored", did, map[string]string{"test": "ran"})
	did, _ = b.build()
	expect(t, "the variable restored, unchanged", did, map[string]string{"test": "cached"})

	b.jobEnv = with("JKD_LISTED_STYLE=calm", "JKD_UNRELATED=2", "JKD_LISTED_MORE=x")
	did, _ = b.build()
	expect(t, "a variable newly set (the names moved)", did, map[string]string{"test": "ran"})
}

const enumeratingTest = `package com.example;

import static org.junit.jupiter.api.Assertions.assertNotEquals;

import java.util.Map;
import org.junit.jupiter.api.Test;

class EnumeratingTest {
    @Test
    void readsEveryVariable() {
        StringBuilder all = new StringBuilder();
        for (Map.Entry<String, String> e : System.getenv().entrySet()) all.append(e.getKey()).append(e.getValue());
        assertNotEquals(0, all.length());
    }
}
`

// programTest is a suite that starts prog (an absolute path, or one relative to the directory the
// tests run in) and sh (a bare name, found on the PATH), as IntelliJ's IDE starts /sbin/ldconfig.
func programTest(prog string) string {
	return `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class ProgramTest {
    @Test
    void startsAProgramByItsPath() throws Exception {
        assertEquals(0, new ProcessBuilder("` + prog + `").inheritIO().start().waitFor());
    }

    @Test
    void startsAProgramByName() throws Exception {
        assertEquals(0, new ProcessBuilder("sh", "-c", "exit 0").inheritIO().start().waitFor());
    }
}
`
}

// TestTestResultsKeyTheWholeEnvironmentWhenTheyMust (JK-8BWDB): the suites whose key is the whole
// environment or a program they start, each a row of builds on one builder. A suite that reads
// every variable's name and value replays while the environment is unchanged and runs again when
// any variable is set, unset or changes value; the first environment back runs again (only the
// newest run answers). A suite whose tests start programs is keyed on each program's file (by content; a bare
// name by the PATH search that found it) and on the whole environment the program saw, and says
// nothing about not being cached. A suite that starts a program by a path relative to the directory
// it ran in, which jk cannot tell apart from another of that name, is never cached, and each run
// says why once.
func TestTestResultsKeyTheWholeEnvironmentWhenTheyMust(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the programs are shell scripts")
	}
	f := setup(t)
	type step struct {
		what string
		env  []string
		// before runs ahead of the build (dir is the member's).
		before func(t *testing.T, dir string)
		want   string // what the test action did: ran, cached or failed
	}
	prog := filepath.Join(t.TempDir(), "tool")
	writeProg := func(path, body string) func(*testing.T, string) {
		return func(t *testing.T, dir string) {
			if !filepath.IsAbs(path) {
				path = filepath.Join(dir, path)
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	rows := []struct {
		name, class, source string
		steps               []step
		// uncacheable: every run says once that the results are not cached, and why (this text);
		// otherwise no run says it.
		uncacheable string
	}{
		{name: "every variable read", class: "EnumeratingTest", source: enumeratingTest, steps: []step{
			{what: "first", env: []string{"JKD_E_A=1", "JKD_E_B=1"}, want: "ran"},
			{what: "unchanged", env: []string{"JKD_E_A=1", "JKD_E_B=1"}, want: "cached"},
			{what: "a value moved", env: []string{"JKD_E_A=1", "JKD_E_B=2"}, want: "ran"},
			{what: "unchanged again", env: []string{"JKD_E_A=1", "JKD_E_B=2"}, want: "cached"},
			{what: "a variable newly set", env: []string{"JKD_E_A=1", "JKD_E_B=2", "JKD_E_C=x"}, want: "ran"},
			{what: "a variable unset", env: []string{"JKD_E_A=1", "JKD_E_C=x"}, want: "ran"},
			// Only the newest run answers: an environment that was green before runs again.
			{what: "the first environment back", env: []string{"JKD_E_A=1", "JKD_E_B=1"}, want: "ran"},
			{what: "the first environment, unchanged", env: []string{"JKD_E_A=1", "JKD_E_B=1"}, want: "cached"},
		}},
		{name: "programs started", class: "ProgramTest", source: programTest(prog), steps: []step{
			{what: "first", env: []string{"JKD_E_A=1"}, before: writeProg(prog, "#!/bin/sh\nexit 0\n"), want: "ran"},
			{what: "unchanged", env: []string{"JKD_E_A=1"}, want: "cached"},
			{what: "a variable the program could see newly set", env: []string{"JKD_E_A=1", "JKD_E_B=1"}, want: "ran"},
			{what: "unchanged again", env: []string{"JKD_E_A=1", "JKD_E_B=1"}, want: "cached"},
			{what: "the program's file changed", env: []string{"JKD_E_A=1", "JKD_E_B=1"}, before: writeProg(prog, "#!/bin/sh\n# another program\nexit 0\n"), want: "ran"},
			{what: "unchanged after the change", env: []string{"JKD_E_A=1", "JKD_E_B=1"}, want: "cached"},
		}},
		{name: "a program jk cannot identify", class: "ProgramTest", source: programTest("bin/tool"), uncacheable: "which jk cannot identify", steps: []step{
			{what: "first", env: []string{"JKD_E_A=1"}, before: writeProg("bin/tool", "#!/bin/sh\nexit 0\n"), want: "ran"},
			{what: "unchanged", env: []string{"JKD_E_A=1"}, want: "ran"},
			{what: "unchanged again", env: []string{"JKD_E_A=1"}, want: "ran"},
		}},
	}
	// One member and one builder, like a resident jkd: each row replaces the last one's test class.
	dir := fixture(t)
	b := newBuilder(t, f, dir)
	base := []string{}
	for _, kv := range f.env() {
		if !strings.HasPrefix(kv, "JKD_") {
			base = append(base, kv)
		}
	}
	last := ""
	for _, row := range rows {
		if last != "" {
			if err := os.Remove(filepath.Join(dir, "src/test/java/com/example/"+last+".java")); err != nil {
				t.Fatal(err)
			}
		}
		last = row.class
		write(t, filepath.Join(dir, "src/test/java/com/example/"+row.class+".java"), row.source)
		for i, s := range row.steps {
			if s.before != nil {
				s.before(t, dir)
			}
			b.jobEnv = append(slices.Clone(base), s.env...)
			did, _ := b.build()
			expect(t, fmt.Sprintf("%s, build %d, %s (%v)", row.name, i+1, s.what, s.env), did, map[string]string{"test": s.want})
			var said []string
			for _, dg := range b.diagnostics() {
				if dg.Code == "java:test-not-cached" {
					said = append(said, dg.Message)
				}
			}
			switch {
			case row.uncacheable == "" && len(said) > 0:
				t.Errorf("%s, build %d, %s: says the results are not cached: %q", row.name, i+1, s.what, said)
			case row.uncacheable != "" && (len(said) != 1 || !strings.Contains(said[0], row.uncacheable)):
				t.Errorf("%s, build %d, %s: says %q, want once that the results are not cached, %q", row.name, i+1, s.what, said, row.uncacheable)
			}
		}
	}
}

const jdkTest = `package com.example;

import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;

class JdkTest {
    @Test
    void saysWhereItRan() throws Exception {
        Files.writeString(Path.of("ran-on.txt"), System.getProperty("java.home"));
        Files.writeString(Path.of("ran-in.txt"), java.util.Locale.getDefault().toLanguageTag() + " "
                + java.util.TimeZone.getDefault().getID());
        Files.writeString(Path.of("opens.txt"), String.valueOf(
                Object.class.getModule().isOpen("java.util", JdkTest.class.getModule())));
    }
}
`

// binder binds every jdk request of a member to one install; with tests set, a request of role
// test to that one (and to none when tests is "-", as jkd leaves out a role it cannot bind).
type binder struct{ token, home, tests string }

func (b binder) Bind(_ context.Context, _ *pack.Host, member string, reqs []protocol.ToolchainRequest) ([]protocol.BoundToolchain, error) {
	var out []protocol.BoundToolchain
	for _, r := range reqs {
		if r.Kind != "jdk" {
			continue
		}
		if r.Role != "" && r.Stage != "test" {
			// Only a job that runs the member's tests may download their JDK (JK-2A4BQ).
			return nil, fmt.Errorf("role %s's request has stage %q, want test", r.Role, r.Stage)
		}
		switch {
		case r.Role != "" && b.tests == "-":
		case r.Role != "" && b.tests != "":
			out = append(out, protocol.BoundToolchain{Member: member, Toolchain: "toolchain:jdk:" + filepath.Base(b.tests), Home: b.tests, Role: r.Role})
		case r.Role != "":
			out = append(out, protocol.BoundToolchain{Member: member, Toolchain: b.token, Home: b.home, Role: r.Role})
		default:
			out = append(out, protocol.BoundToolchain{Member: member, Toolchain: b.token, Home: b.home})
		}
	}
	return out, nil
}

// jdkUnder finds an install under ~/.jdks whose directory name starts with prefix and whose
// release file says major.
func jdkUnder(prefix string, major int) string {
	u, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	cands, _ := filepath.Glob(filepath.Join(u, ".jdks", prefix+"*"))
	for _, h := range cands {
		if javatest.JDKMajor(h) == major {
			if r, err := filepath.EvalSymlinks(h); err == nil {
				return r
			}
		}
	}
	return ""
}

// TestTestsRunOnTheJDKTheirKeyNames: the test action names exactly the JDK its test JVM runs on,
// the member's own: a member bound to a JDK older than the pack's (compiled with --release) runs
// its tests on that JDK, as jk's engine forks them on the module's JAVA_HOME (commons-lang's
// java = 17 suite walks JDK 17's locales); one bound to another install of the pack's level runs
// them on that install. The test JVM's locale and zone are pinned (en-US, UTC) as jk's are.
func TestTestsRunOnTheJDKTheirKeyNames(t *testing.T) {
	f := setup(t)
	home := f.home
	cases := []struct {
		name, prefix string
		major        int
		want         func(bound string) string
	}{
		{"an older JDK runs its own level's tests", "temurin-", 17, func(bound string) string { return bound }},
		{"another install of the pack's level", "graalvm-", javatest.JDKMajor(home), func(bound string) string { return bound }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			bound := jdkUnder(c.prefix, c.major)
			if bound == "" {
				t.Skipf("no %s%d under ~/.jdks", c.prefix, c.major)
			}
			dir := fixture(t)
			level := strconv.Itoa(c.major)
			write(t, filepath.Join(dir, "jk.toml"), strings.Replace(fixtureToml, "version = 25", "version = "+level, 1))
			write(t, filepath.Join(dir, "src/test/java/com/example/JdkTest.java"), jdkTest)
			b := newBuilder(t, f, dir)
			b.member.Tables = json.RawMessage(strings.Replace(string(tables), `"version":25`, `"version":`+level, 1))
			b.bind = binder{token: "toolchain:jdk:" + filepath.Base(bound), home: bound}
			plan, err := b.m.Plan(context.Background(), pack.PlanRequest{Verb: "build", Members: []pack.Member{b.member}, ResolveMode: protocol.ResolveLock, Bind: b.bind})
			if err != nil {
				t.Fatal(err)
			}
			a := plan.Actions["app:java:test"]
			if a == nil {
				t.Fatal("no app:java:test action")
			}
			did, _ := b.build()
			if did["test"] != "ran" {
				t.Fatalf("tests: %v; cases %+v", did, b.cases())
			}
			ran, err := os.ReadFile(filepath.Join(dir, "ran-on.txt"))
			if err != nil {
				t.Fatal(err)
			}
			if in, err := os.ReadFile(filepath.Join(dir, "ran-in.txt")); err != nil || string(in) != "en-US UTC" {
				t.Errorf("the tests ran in %q (%v), want en-US UTC", in, err)
			}
			got, _ := filepath.EvalSymlinks(string(ran))
			if want := c.want(bound); got != want {
				t.Errorf("the tests ran on %s, want %s", got, want)
			}
			if a.ToolchainSoft || !strings.HasPrefix(a.Toolchain, "toolchain:jdk:") {
				t.Errorf("the test action names %s (exact %v), want the JDK it runs on exactly", a.Toolchain, !a.ToolchainSoft)
			}
			if c.want(bound) == bound && a.Toolchain != "toolchain:jdk:"+filepath.Base(bound) {
				t.Errorf("the test action names %s, want the bound %s", a.Toolchain, filepath.Base(bound))
			}
		})
	}
}

// TestTestsRunOnTheirOwnLine (JK-NMBF4, JK-X9Y85): a member asks for its tests' JDK beside its
// own (role test, the line of their level, at least 17), and its tests run on what jkd bound for
// that role, as jk's engine ran them on the JDK it ensured for the level, whatever JDK compiles
// the member; the plan says which. With no binding for the role (offline) they run on the
// member's own JDK or the pack's, the first at or above their line (a jdk table's suggested
// version raises it), never an older one; a required line nothing meets is refused (JK-TP786). Tests of a level that let code reflect into the JDK (java =
// 11) run with java.base opened to them, as on the JDK 11 a Gradle toolchain runs them on.
func TestTestsRunOnTheirOwnLine(t *testing.T) {
	f := setup(t)
	home := f.home
	jdk17 := jdkUnder("temurin-", 17)
	if jdk17 == "" {
		t.Skip("no temurin-17 under ~/.jdks")
	}
	own := "toolchain:jdk:" + filepath.Base(home)
	cases := []struct {
		name, level, tests string
		ranOn, opens       string
		says               []string
		// jdk is the [java] table's jdk line; member, when set, the JDK bound as the member's own.
		jdk, member string
		// refused: the plan fails, saying what the tests need (says[0]), and nothing runs.
		refused bool
	}{
		{name: "java = 17 on a 25: the 17 bound for the tests", level: "17", tests: jdk17, ranOn: jdk17, opens: "false",
			says: []string{"tests run on " + filepath.Base(jdk17) + ": app"}},
		{name: "no 17 to bind: the member's 25, said", level: "17", tests: "-", ranOn: home, opens: "false",
			says: []string{"tests run on " + filepath.Base(home) + ": app", "app: no JDK 17; they run on " + filepath.Base(home)}},
		{name: "java = 11: on 17, java.base open", level: "11", tests: jdk17, ranOn: jdk17, opens: "true",
			says: []string{"tests run on " + filepath.Base(jdk17) + ": app", "app: java.base opened to the tests ([java] version = 11, on JDK 17)"}},
		// JK-TP786: guava-tests' imported jdk = { version = "24" } with no JDK 24 to be had ran its
		// tests on the member's 17; a suggestion takes a newer JDK, never an older one.
		{name: "jdk 24 suggested, none bound, the member on 17: the pack's newer JDK, never the 17", level: "17", tests: "-",
			ranOn: home, opens: "false", jdk: `jdk = { version = "24" }`, member: jdk17,
			says: []string{"tests run on " + filepath.Base(home) + ": app", "app: no JDK 24; they run on " + filepath.Base(home)}},
		{name: "jdk 24 required, none bound: refused, saying what the tests need", level: "17", tests: "-",
			jdk: `jdk = { version = "24", required = true }`, member: jdk17, refused: true,
			says: []string{"app: the tests need JDK 24 (jdk.required), and none is installed or could be downloaded"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := fixture(t)
			manifest := strings.Replace(fixtureToml, "version = 25", "version = "+c.level, 1)
			if c.jdk != "" {
				manifest = strings.Replace(manifest, "version = "+c.level+"\n", "version = "+c.level+"\n"+c.jdk+"\n", 1)
			}
			write(t, filepath.Join(dir, "jk.toml"), manifest)
			write(t, filepath.Join(dir, "src/test/java/com/example/JdkTest.java"), jdkTest)
			b := newBuilder(t, f, dir)
			b.member.Tables = json.RawMessage(strings.Replace(string(tables), `"version":25`, `"version":`+c.level, 1))
			bind := binder{token: own, home: home, tests: c.tests}
			if c.member != "" {
				bind.token, bind.home = "toolchain:jdk:"+filepath.Base(c.member), c.member
			}
			b.bind = bind
			plan, err := b.m.Plan(context.Background(), pack.PlanRequest{Verb: "test", Members: []pack.Member{b.member}, ResolveMode: protocol.ResolveLock, Bind: b.bind})
			if c.refused {
				// The plan's error stops the job before any test JVM starts, saying what they need.
				if err == nil || !strings.Contains(err.Error(), c.says[0]) {
					t.Errorf("plan error %v, want one saying %q", err, c.says[0])
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var said []string
			for _, dg := range plan.Diagnostics {
				if dg.Code == "java:test-jdk" {
					said = append(said, dg.Message)
				}
			}
			for _, w := range c.says {
				if !slices.ContainsFunc(said, func(m string) bool { return strings.HasPrefix(m, w) }) {
					t.Errorf("the plan says %q, want a line starting %q", said, w)
				}
			}
			for _, dg := range plan.Diagnostics {
				if dg.Code == "java:test-jdk" && dg.Severity == protocol.SeverityError {
					t.Errorf("the plan refuses: %s", dg.Message)
				}
			}
			did, _ := b.build()
			if did["test"] != "ran" {
				t.Fatalf("tests: %v; cases %+v", did, b.cases())
			}
			ran, err := os.ReadFile(filepath.Join(dir, "ran-on.txt"))
			if err != nil {
				t.Fatal(err)
			}
			got, _ := filepath.EvalSymlinks(string(ran))
			want, _ := filepath.EvalSymlinks(c.ranOn)
			if got != want {
				t.Errorf("the tests ran on %s, want %s", got, want)
			}
			if opens, _ := os.ReadFile(filepath.Join(dir, "opens.txt")); string(opens) != c.opens {
				t.Errorf("java.util open to the tests: %q, want %s", opens, c.opens)
			}
		})
	}
}

const stdinTest = `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;

import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.Test;

class StdinTest {
    @Test
    void stdinIsAtEndOfInput() throws Exception {
        AtomicInteger got = new AtomicInteger(-2);
        Thread reader = new Thread(() -> {
            try {
                got.set(System.in.read());
            } catch (java.io.IOException e) {
                got.set(-3);
            }
        });
        reader.setDaemon(true);
        reader.start();
        reader.join(5000);
        assertFalse(reader.isAlive(), "still waiting on the test JVM's stdin");
        assertEquals(-1, got.get());
    }
}
`

// TestTestJVMStdinIsAtEnd: a test JVM's stdin is at end-of-input (as under jk's launcher), so a
// test or a program it hands its stdin to never waits for input.
func TestTestJVMStdinIsAtEnd(t *testing.T) {
	f := setup(t)
	dir := fixture(t)
	write(t, filepath.Join(dir, "src/test/java/com/example/StdinTest.java"), stdinTest)
	b := newBuilder(t, f, dir)
	did, _ := b.build()
	if did["test"] != "ran" {
		for _, c := range b.cases() {
			if c.Outcome != protocol.TestPassed {
				t.Errorf("%v %s: %s", c.Test, c.Outcome, firstLine(c.Message))
			}
		}
		t.Fatalf("tests: %v", did)
	}
}
