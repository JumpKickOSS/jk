package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// JK-P2FBR: `jk test -S <class>` and `--case` find a test under [java.test] extra-src (guava-tests'
// tests are all in test/), and after the tests move into src/test/java, the same daemon finds them
// there. The class scan once read only the layout's test root, and the pack host kept a member's
// layout (simple while it had no src/main or src/test) until jkd restarted: No Tests Matched both
// times.
func TestJavaSelectUnderTestExtraSrc(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javaapp")
	if err := os.RemoveAll(filepath.Join(dir, "src")); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "jk.toml"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "jk.toml"), string(b)+"\n[java.test]\nextra-src = [\"qa\"]\n")
	if err := os.MkdirAll(filepath.Join(dir, "qa/com/example"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "qa/com/example/LoneTest.java"), `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class LoneTest {
    @Test
    void adds() {
        assertEquals(2, 1 + 1);
    }
}
`)
	r := firstJavaBuild(t, e, dir, "test", "-S", "com.example.LoneTest")
	if r.code != 0 {
		t.Fatalf("-S a class under extra-src: exit %d\n%s", r.code, tail(r.stdout+r.stderr, 15))
	}
	if r = e.jk(dir, "test", "--case", "adds"); r.code != 0 {
		t.Errorf("--case of a class under extra-src: exit %d\n%s", r.code, tail(r.stdout+r.stderr, 15))
	}
	// The tests move into the layout's root: the member's layout is traditional now.
	if err := os.MkdirAll(filepath.Join(dir, "src/test/java"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, "qa/com"), filepath.Join(dir, "src/test/java/com")); err != nil {
		t.Fatal(err)
	}
	if r = e.jk(dir, "test", "-S", "com.example.LoneTest"); r.code != 0 {
		t.Errorf("-S after the tests moved into src/test/java (same jkd): exit %d\n%s", r.code, tail(r.stdout+r.stderr, 15))
	}
}

// JK-TP786: a member whose jdk table suggests a line nothing installed has (guava-tests' imported
// jdk = { version = "24" }, with 17 and 25 installed) runs its tests on the nearest newer JDK,
// never on the older JDK its java = 17 compiles with, and the plan warns of nothing.
func TestJavaTestJdkNeverOlder(t *testing.T) {
	e := javaEnv(t)
	sbLinkJDKs(t, e.user)
	majors := map[int]bool{}
	hs, _ := filepath.Glob(filepath.Join(e.user, ".jdks", "*"))
	for _, h := range hs {
		majors[jdkMajorOf(h)] = true
	}
	if !majors[17] || majors[24] {
		t.Skip("wants a JDK 17 and no JDK 24 under ~/.jdks")
	}
	dir := fixture(t, "javaapp")
	b, err := os.ReadFile(filepath.Join(dir, "jk.toml"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "jk.toml"), strings.Replace(string(b), "version = 25\n", "version = 17\njdk = { version = \"24\" }\n", 1))
	seenAt := filepath.Join(dir, "jdk-seen.txt")
	write(t, filepath.Join(dir, "src/test/java/com/example/JdkSeenTest.java"), `package com.example;

import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;

class JdkSeenTest {
    @Test
    void recordsTheJdk() throws Exception {
        Files.writeString(Path.of(`+strconv.Quote(seenAt)+`), System.getProperty("java.specification.version"));
    }
}
`)
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "test", "-S", "com.example.JdkSeenTest")
	if r.code != 0 {
		t.Fatalf("jk test: exit %d\n%s", r.code, tail(r.stdout+r.stderr, 20))
	}
	for _, line := range strings.Split(r.stdout, "\n") {
		var ev struct {
			Type       string `json:"type"`
			Diagnostic struct {
				Severity, Code, Message string
			} `json:"diagnostic"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil || ev.Type != "diagnostic" || ev.Diagnostic.Code != "java:test-jdk" {
			continue
		}
		if ev.Diagnostic.Severity != "info" {
			t.Errorf("the plan says %s: %s", ev.Diagnostic.Severity, ev.Diagnostic.Message)
		}
	}
	got, err := os.ReadFile(seenAt)
	if err != nil {
		t.Fatalf("the test did not run: %v", err)
	}
	seen := string(got)
	if n, _ := strconv.Atoi(strings.TrimSpace(seen)); n < 24 {
		t.Errorf("the tests ran on JDK %q, want 24 or later (never the 17 the member compiles with)", seen)
	}
}

// jdkMajorOf is the feature release a JDK home's release file names; 0 when unreadable.
func jdkMajorOf(home string) int {
	b, err := os.ReadFile(filepath.Join(home, "release"))
	if err != nil {
		return 0
	}
	m := releaseMajor.FindSubmatch(b)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(string(m[1]))
	return n
}

// sbLinkJDKs gives the Go jk's private user home the machine's JDKs in its ~/.jdks, linked: the
// ones in ~/.jdks, which the Java-only jk finds there whatever HOME says (its JVM's user.home is
// the account's), and the reference tools' ($JK_E2E_JDKS). A JDK either jk would download is
// then a JDK neither has to: the same work.
func sbLinkJDKs(t *testing.T, user string) {
	t.Helper()
	dirs := []string{os.Getenv("JK_E2E_JDKS")}
	if u, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(u, ".jdks"))
	}
	to := filepath.Join(user, ".jdks")
	if err := os.MkdirAll(to, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, d := range dirs {
		if d == "" {
			continue
		}
		hs, _ := filepath.Glob(filepath.Join(d, "*"))
		for _, h := range hs {
			if _, err := os.Stat(filepath.Join(h, "release")); err != nil {
				continue
			}
			link := filepath.Join(to, filepath.Base(h))
			if _, err := os.Lstat(link); err == nil {
				continue
			}
			if err := os.Symlink(h, link); err != nil {
				t.Fatal(err)
			}
		}
	}
}
