package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"jumpkick.build/jk/packs/java/javatest"
)

// newerJDKHome is a private home whose ~/.jdks holds one JDK of each of the lines asked for, and
// no other (lines are oldest first); the test is skipped when the machine lacks one.
func newerJDKHome(t *testing.T, lines ...int) *env {
	t.Helper()
	e := javaEnv(t)
	sbLinkJDKs(t, e.user)
	want := map[int]bool{}
	for _, l := range lines {
		want[l] = true
	}
	oldest := ""
	hs, _ := filepath.Glob(filepath.Join(e.user, ".jdks", "*"))
	for _, h := range hs {
		if l := javatest.JDKMajor(h); want[l] {
			delete(want, l)
			if l == lines[0] {
				oldest = h
			}
		} else if err := os.Remove(h); err != nil {
			t.Fatal(err)
		}
	}
	if len(want) > 0 {
		t.Skipf("wants JDKs %v under ~/.jdks or $JK_E2E_JDKS", lines)
	}
	// The harness names the machine's JDK in JAVA_HOME; here it is the oldest of the lines.
	e.vars = append(e.vars, "JAVA_HOME="+oldest)
	return e
}

// newerJDKProject is the javaapp fixture on [java] version, its main code calling an API that
// version brought.
func newerJDKProject(t *testing.T, version int) string {
	t.Helper()
	dir := fixture(t, "javaapp")
	b, err := os.ReadFile(filepath.Join(dir, "jk.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "version = 25\n") {
		t.Fatal("the javaapp fixture names no version = 25")
	}
	write(t, filepath.Join(dir, "jk.toml"), strings.Replace(string(b), "version = 25\n", fmt.Sprintf("version = %d\n", version), 1))
	return dir
}

const http3Source = `package com.example;

import java.net.http.HttpClient;

/** Compiles on JDK 26 and later alone: HTTP_3 is an API of 26. */
final class Http3 {
    private Http3() {}

    static String name() {
        return HttpClient.Version.HTTP_3.name();
    }
}
`

const http3Test = `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class Http3Test {
    @Test
    void names() {
        assertEquals("HTTP_3", Http3.name());
    }
}
`

// memberWorker is what the daemon logs when a compiler starts on a member's own JDK.
var memberWorker = regexp.MustCompile(`worker java/(javac|langs)-member started`)

func daemonLog(t *testing.T, e *env) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(e.home, "daemon", "jkd.log"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// JK-7M5WY: with a JDK 25 present the pack's host runs on it, and its javac refused every project
// on a newer Java ("release version 27 not supported"). Such a project compiles on its own JDK: it
// builds, tests and formats, a mistake is reported at its place, and an edit compiles again.
func TestJavaNewerThanTheHostsJDK(t *testing.T) {
	e := newerJDKHome(t, 25, 27)
	dir := newerJDKProject(t, 27)
	src := filepath.Join(dir, "src/main/java/com/example/Http3.java")
	write(t, src, http3Source)
	write(t, filepath.Join(dir, "src/test/java/com/example/Http3Test.java"), http3Test)
	r := firstJavaBuild(t, e, dir, "test")
	if r.code != 0 {
		t.Fatalf("jk test on Java 27: exit %d\n%s", r.code, tail(r.stdout+r.stderr, 20))
	}
	if got := len(memberWorker.FindAllString(daemonLog(t, e), -1)); got != 1 {
		t.Errorf("%d compilers started on the member's JDK, want one", got)
	}
	write(t, src, strings.Replace(http3Source, "HTTP_3.name()", "HTTP_4.name()", 1))
	r = e.jk(dir, "build")
	if out := r.stdout + r.stderr; r.code == 0 || !strings.Contains(out, "Http3.java:10:") || !strings.Contains(out, "cannot find symbol") {
		t.Errorf("a compile error on Java 27: exit %d, want its file, line and message\n%s", r.code, tail(out, 15))
	}
	write(t, src, strings.Replace(http3Source, "return HttpClient", "return \"\" + HttpClient", 1))
	if r = e.jk(dir, "test"); r.code != 0 {
		t.Errorf("after the repair: exit %d\n%s", r.code, tail(r.stdout+r.stderr, 15))
	}
}

// A project on the host's own Java starts nothing beside the host, whatever newer JDK is there.
func TestJavaOnTheHostsJDKStartsNoOtherCompiler(t *testing.T) {
	e := newerJDKHome(t, 25, 27)
	dir := newerJDKProject(t, 25)
	if r := firstJavaBuild(t, e, dir, "test"); r.code != 0 {
		t.Fatalf("jk test on Java 25: exit %d\n%s", r.code, tail(r.stdout+r.stderr, 20))
	}
	if l := memberWorker.FindString(daemonLog(t, e)); l != "" {
		t.Errorf("a Java 25 project started a second compiler: %s", l)
	}
}

// With a JDK 27 alone everything runs on it, the formatter too: JDK 27's javac has no end position
// table, which palantir-java-format asks for (PalantirJars). The formatter's jars resolve from
// Maven Central, so it needs JK_E2E_NETWORK=1.
func TestJavaFormatsOnAJDK27Alone(t *testing.T) {
	if os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skip("the formatters' jars resolve from Maven Central: set JK_E2E_NETWORK=1")
	}
	e := newerJDKHome(t, 27)
	dir := newerJDKProject(t, 27)
	src := filepath.Join(dir, "src/main/java/com/example/Http3.java")
	write(t, src, strings.Replace(http3Source, "        return", "  return", 1))
	if r := firstJavaBuild(t, e, dir, "format"); r.code != 0 {
		t.Fatalf("jk format on a JDK 27 alone: exit %d\n%s", r.code, tail(r.stdout+r.stderr, 20))
	}
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != http3Source {
		t.Errorf("the file is not formatted:\n%s", b)
	}
	if r := e.jk(dir, "test"); r.code != 0 {
		t.Errorf("jk test on a JDK 27 alone: exit %d\n%s", r.code, tail(r.stdout+r.stderr, 20))
	}
}
