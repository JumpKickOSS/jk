package e2e

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/action/httpcache/cachetest"
)

const testEnvSecretTest = `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;

class TokenTest {
    @Test
    void printsWhatItWasGiven() throws Exception {
        System.out.println("token is " + System.getenv("API_TOKEN"));
        System.out.println("header is " + System.getenv("API_KEY_HEADER"));
        System.err.println("pem is " + System.getenv("SIGNING_KEY"));
        System.out.println("flag is " + System.getenv("KEY_CHECKS"));
        System.out.println("aws is " + System.getenv("AWS_SHARED_CREDENTIALS_FILE"));
        System.out.println("home is " + System.getenv("HOME") + "!");
        System.out.println("cache is " + System.getenv("CACHE_KEY"));
        assertEquals("ok", Files.readString(Path.of("src/test/data/verdict.txt")).strip(),
                "login with " + System.getenv("API_TOKEN") + " refused");
    }
}
`

// TestCredentialsOfTheTestEnvironmentAreMasked: a credential-named variable [test] env sets from
// one only the caller's shell has is masked in everything a run says and keeps: the terminal, the
// plain and the jsonl stream, the transcript, the record and the results file, jk details and
// results, and what an agent reads over MCP; in a run, in its replay from the cache and in a
// failure. A value of several lines is masked line by line, a short one (true) is not. No action
// record holds a value, and neither the result nor a value goes to a remote cache.
func TestCredentialsOfTheTestEnvironmentAreMasked(t *testing.T) {
	srv := cachetest.New()
	defer srv.Close()
	srv.Seed, srv.SeedID = []byte(strings.Repeat("team seed ", 4)), "s1"
	e := javaEnv(t)
	e.vars = append(e.vars, "JK_CACHE_REMOTE="+srv.URL, "JK_CACHE_REMOTE_WRITE=1")
	dir := fixture(t, "javaapp")
	manifest := filepath.Join(dir, "jk.toml")
	b, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	// None of the shell's names reads as a credential: only the manifest says what they become.
	write(t, manifest, string(b)+`
[test]
env = [{ API_TOKEN = "${E2E_CI}", API_KEY_HEADER = "Bearer ${E2E_AUTH}", SIGNING_KEY = "${E2E_PEM}", KEY_CHECKS = "${E2E_FLAG}", AWS_SHARED_CREDENTIALS_FILE = "${HOME}/.aws/test", CACHE_KEY = "v1-${E2E_REL}" }]
`)
	write(t, filepath.Join(dir, "src/test/java/com/example/TokenTest.java"), testEnvSecretTest)
	verdict := filepath.Join(dir, "src/test/data/verdict.txt")
	writeAll(t, verdict, "ok\n")
	values := []string{"fake-ci-value-81", "fake-auth-value-82", "fakepemlineone83", "fakepemlinetwo84"}
	caller := []string{"E2E_CI=" + values[0], "E2E_AUTH=" + values[1], "E2E_PEM=" + values[2] + "\n" + values[3], "E2E_FLAG=true", "E2E_REL=2026.12.1"}
	jk := filepath.Join(bin, exe("jk"))
	clean := func(what, text string) {
		t.Helper()
		for _, v := range values {
			if i := strings.Index(text, v); i >= 0 {
				t.Errorf("%s holds %s: …%s", what, v, text[max(0, i-120):min(len(text), i+60)])
			}
		}
	}
	run := func(what string, args ...string) result {
		t.Helper()
		r := e.run(dir, caller, jk, args...)
		clean(what, r.stdout+r.stderr)
		return r
	}
	kept := func(what string) {
		t.Helper()
		for _, root := range []string{filepath.Join(e.home, "journal"), filepath.Join(e.home, "cache", "actions"), filepath.Join(e.home, "cache", "plan"),
			filepath.Join(e.home, "daemon"), e.out(dir, "jk-results.md")} {
			_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
				if err == nil && d.Type().IsRegular() {
					if b, err := os.ReadFile(p); err == nil {
						clean(what+": "+p, string(b))
					}
				}
				return nil
			})
		}
	}

	r := firstJavaBuildEnv(t, e, dir, caller, "-O", "jsonl", "test")
	clean("the first run", r.stdout+r.stderr)
	if st := stepStatuses(t, r.stdout)[". app:java:test"]; r.code != 0 || st != "succeeded" {
		t.Fatalf("first run: java:test %q: %s", st, tail(r.String(), 20))
	}
	for _, want := range []string{"token is ***", "header is ***", "pem is ***", "flag is true", "aws is ***", "cache is v1-2026.12.1"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("the first run does not say %q", want)
		}
	}
	// The home a credential's file lies in is none: every path stays as it is.
	if home, _ := json.Marshal("home is " + e.user + "!"); !strings.Contains(r.stdout, string(home[1:len(home)-1])) {
		t.Errorf("the first run does not say where the home is")
	}
	r = run("the replay", "-O", "jsonl", "test")
	if st := stepStatuses(t, r.stdout)[". app:java:test"]; st != "cached" {
		t.Errorf("second run: java:test %q, want cached", st)
	}
	kept("after a pass and its replay")

	write(t, verdict, "no\n")
	for _, mode := range [][]string{{"-O", "jsonl", "test"}, {"--no-ansi", "test"}, {"test", "-v"}} {
		r = run("a failure under "+strings.Join(mode, " "), mode...)
		if r.code != 4 || !strings.Contains(r.stdout+r.stderr, "login with *** refused") {
			t.Errorf("%v: want exit 4 and the masked message: %s", mode, tail(r.String(), 20))
		}
	}
	run("jk results", "results")
	run("jk details", "details")
	kept("after a failure")
	c := e.agentMCP(t, dir, caller...)
	text, _ := c.tool("build", map[string]any{"kind": "test"})
	clean("the agent's build", text)
	if !strings.Contains(text, "login with *** refused") {
		t.Errorf("the agent's build does not say why it failed: %s", text)
	}

	e.stopDaemon() // flushes the uploads
	kept("after the daemon stopped")
	for _, k := range srv.RecordKeys() {
		rec := srv.Record(k)
		clean("the remote cache's record", rec)
		if strings.Contains(rec, "KIND java:test\n") {
			t.Errorf("the test result went to the remote cache:\n%s", rec)
		}
	}
	if srv.Records() == 0 {
		t.Errorf("nothing was uploaded, so the test shows nothing: %v", srv.Calls)
	}
}

const testEnvValueTest = `package com.example;

import static org.junit.jupiter.api.Assertions.assertNotNull;

import org.junit.jupiter.api.Test;

class UrlTest {
    @Test
    void hasWhatItWasGiven() {
        assertNotNull(System.getenv("DATABASE_URL"));
    }
}
`

// TestWhatTheTestEnvironmentTakesIsInNoRecord: the value of a shell's variable that [test] env
// puts into a setting is in no action record, here or on a remote cache, whatever the setting is
// called and however short the value. Under the team's key seed the test's result is shared and
// another home with the same shell replays it; without one, or with a credential among the
// settings, it stays home.
func TestWhatTheTestEnvironmentTakesIsInNoRecord(t *testing.T) {
	parallel(t, jvmSlots)
	values := []string{"fake-pw-81", "fake-auth-82", "zq9x7"}
	caller := []string{"E2E_X=" + values[0], "E2E_Y=" + values[1], "E2E_Z=" + values[2]}
	for _, tc := range []struct {
		name               string
		seeded, credential bool
	}{{"a seed", true, false}, {"a seed and a short credential", true, true}, {"no seed", false, false}} {
		t.Run(tc.name, func(t *testing.T) {
			srv := cachetest.New()
			defer srv.Close()
			if tc.seeded {
				srv.Seed, srv.SeedID = []byte(strings.Repeat("team seed ", 4)), "s1"
			}
			user := "" // one user home for both: a suite's own reads of HOME key its result too
			home := func(write string) (*env, string) {
				e := javaEnv(t)
				if user == "" {
					user = e.user
				}
				e.vars, e.user = append(e.vars, privateUserEnv(t, user)...), user
				e.vars = append(e.vars, "JK_CACHE_REMOTE="+srv.URL, "JK_CACHE_REMOTE_WRITE="+write)
				dir := fixture(t, "javaapp")
				manifest := filepath.Join(dir, "jk.toml")
				b, err := os.ReadFile(manifest)
				if err != nil {
					t.Fatal(err)
				}
				text := string(b) + `
[test]
env = [{ DATABASE_URL = "postgres://u:${E2E_X}@db", DB_USER = "${E2E_X}", PRIVATE_PEM = "${E2E_Y}", BUILD = "${E2E_Z}" }]
`
				if tc.credential {
					text = strings.Replace(text, "BUILD =", "API_TOKEN =", 1)
				}
				writeAll(t, manifest, text)
				writeAll(t, filepath.Join(dir, "src/test/java/com/example/UrlTest.java"), testEnvValueTest)
				return e, dir
			}
			clean := func(what, text string) {
				t.Helper()
				for _, v := range values {
					if i := strings.Index(text, v); i >= 0 {
						t.Errorf("%s holds %s: …%s", what, v, text[max(0, i-120):min(len(text), i+60)])
					}
				}
			}
			a, dir := home("1")
			r := firstJavaBuildEnv(t, a, dir, caller, "-O", "jsonl", "test")
			if st := stepStatuses(t, r.stdout)[". app:java:test"]; r.code != 0 || st != "succeeded" {
				t.Fatalf("first run: java:test %q: %s", st, tail(r.String(), 20))
			}
			a.stopDaemon() // flushes the uploads
			_ = filepath.WalkDir(filepath.Join(a.home, "cache", "actions"), func(p string, d fs.DirEntry, err error) error {
				if err == nil && d.Type().IsRegular() {
					if b, err := os.ReadFile(p); err == nil {
						clean(p, string(b))
					}
				}
				return nil
			})
			shared := false
			for _, k := range srv.RecordKeys() {
				rec := srv.Record(k)
				clean("the remote cache's record", rec)
				shared = shared || strings.Contains(rec, "KIND java:test\n")
			}
			if want := tc.seeded && !tc.credential; shared != want || srv.Records() == 0 {
				t.Errorf("the test's result shared: %v, want %v (%d records)", shared, want, srv.Records())
			}

			b, dirB := home("0")
			r = b.run(dirB, caller, filepath.Join(bin, exe("jk")), "-O", "jsonl", "test")
			want := map[bool]string{true: "cached", false: "succeeded"}[tc.seeded && !tc.credential]
			if st := stepStatuses(t, r.stdout)[". app:java:test"]; r.code != 0 || st != want {
				t.Errorf("another home: java:test %q, want %q: %s", st, want, tail(r.String(), 20))
			}
		})
	}
}

const testIncludedSecretTest = `package com.example.app;

import static org.junit.jupiter.api.Assertions.assertNotNull;

import org.junit.jupiter.api.Test;

class ReadsTest {
    @Test
    void readsWhatTheLibraryTakes() {
        assertNotNull(System.getenv("E2E_SHORT"));
        System.out.println("long is " + System.getenv("E2E_LONG"));
    }
}
`

// TestCredentialsOfAnIncludedProjectAreTheJobs: a project a member builds from source, on disk or
// from git, takes a credential from the shell in its own jk.toml. The first job of a daemon, which
// learns of that project only as it plans, holds the variables as credentials all the same: the
// value a test of the workspace's own prints is masked in its output, its record and its replay, and
// the result, keyed on them, stays home under the team's key seed too, however short a value.
func TestCredentialsOfAnIncludedProjectAreTheJobs(t *testing.T) {
	parallel(t, jvmSlots)
	const long, short = "fake-included-91", "zq9x7"
	caller := []string{"E2E_LONG=" + long, "E2E_SHORT=" + short}
	for _, tc := range []struct {
		name             string
		git, prints, own bool
	}{{"on disk", false, true, false}, {"on disk, the short one alone", false, false, false}, {"from git", true, true, false}, {"from git, the short one alone", true, false, false},
		{"no credential of anyone's", false, false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			srv := cachetest.New()
			defer srv.Close()
			srv.Seed, srv.SeedID = []byte(strings.Repeat("team seed ", 4)), "s1"
			e := javaEnv(t)
			e.vars = append(e.vars, privateUserEnv(t, e.user)...)
			e.vars = append(e.vars, "JK_CACHE_REMOTE="+srv.URL, "JK_CACHE_REMOTE_WRITE=1")
			root := t.TempDir()
			lib, app := filepath.Join(root, "lib"), filepath.Join(root, "app")
			sourceLib(t, lib, "1.0.0", "source")
			if !tc.own {
				manifest := filepath.Join(lib, "jk.toml")
				write(t, manifest, read(t, manifest)+"\n[test]\nenv = [{ API_TOKEN = \"${E2E_LONG}\", SMTP_PASSWORD = \"${E2E_SHORT}\" }]\n")
			}
			dep := `{ path = "../lib" }`
			if tc.git {
				u, _ := gitRepo(t, e, lib, "v1.0.0")
				dep = `{ git = "` + u + `", tag = "v1.0.0" }`
			}
			sourceApp(t, app, dep)
			test := testIncludedSecretTest
			if !tc.prints {
				test = strings.Replace(test, `System.out.println("long is " + System.getenv("E2E_LONG"));`, "", 1)
			}
			writeAll(t, filepath.Join(app, "src/test/java/com/example/app/ReadsTest.java"), test)

			r := firstJavaBuildEnv(t, e, app, caller, "-O", "jsonl", "test")
			if st := stepStatuses(t, r.stdout)[". app:java:test"]; r.code != 0 || st != "succeeded" {
				t.Fatalf("java:test %q: %s", st, tail(r.String(), 20))
			}
			if strings.Contains(r.stdout+r.stderr, long) || tc.prints && !strings.Contains(r.stdout, "long is ***") {
				t.Errorf("the run's output does not mask what it prints: %s", tail(r.String(), 20))
			}
			e.stopDaemon() // flushes the uploads
			_ = filepath.WalkDir(filepath.Join(e.home, "journal"), func(p string, d fs.DirEntry, err error) error {
				if err == nil && d.Type().IsRegular() {
					if b, _ := os.ReadFile(p); strings.Contains(string(b), long) {
						t.Errorf("%s holds the value", p)
					}
				}
				return nil
			})
			tests := 0
			for _, k := range srv.RecordKeys() {
				if strings.Contains(srv.Record(k), "KIND java:test\n") {
					tests++
				}
			}
			if (tests > 0) != tc.own || srv.Records() == 0 {
				t.Errorf("the service holds %d test results of %d records, want shared %v", tests, srv.Records(), tc.own)
			}
		})
	}
}

const testListedCredentialTest = `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNull;

import org.junit.jupiter.api.Test;

class RepoTest {
    @Test
    void hasTheListedOnesAlone() {
        System.out.println("suite is " + System.getenv("JK_REPO_SUITE_TOKEN"));
        System.out.println("module is " + System.getenv("JK_REPO_MODULE_PASSWORD"));
        assertEquals("16/18", length("JK_REPO_SUITE_TOKEN") + "/" + length("JK_REPO_MODULE_PASSWORD"));
        assertNull(System.getenv("JK_REPO_OTHER_TOKEN"));
    }

    private static int length(String name) {
        String value = System.getenv(name);
        return value == null ? -1 : value.length();
    }
}
`

// TestTestsGetTheRepositoryLoginsTheirModuleLists: one of jk's own credentials that [test] env or
// [env] optional lists by name reaches the test JVM, and no other does. Its value is nowhere else: not in
// what the run says, the transcript, a record, a plan or jkd's log, here or on a remote cache. With
// another value the tests run again; with the name unlisted they do not have it.
func TestTestsGetTheRepositoryLoginsTheirModuleLists(t *testing.T) {
	srv := cachetest.New()
	defer srv.Close()
	srv.Seed, srv.SeedID = []byte(strings.Repeat("team seed ", 4)), "s1"
	e := javaEnv(t)
	e.vars = append(e.vars, "JK_CACHE_REMOTE="+srv.URL, "JK_CACHE_REMOTE_WRITE=1")
	dir := fixture(t, "javaapp")
	manifest := filepath.Join(dir, "jk.toml")
	plain := read(t, manifest)
	write(t, manifest, plain+"\n[test]\nenv = [\"JK_REPO_SUITE_TOKEN\"]\n\n[env]\noptional = [\"JK_REPO_MODULE_PASSWORD\"]\n")
	writeAll(t, filepath.Join(dir, "src/test/java/com/example/RepoTest.java"), testListedCredentialTest)
	const suite, module, other, moved = "fake-suite-tok-1", "fake-module-pass-2", "fake-other-tok-3", "fake-moved-tok-4"
	caller := []string{"JK_REPO_SUITE_TOKEN=" + suite, "JK_REPO_MODULE_PASSWORD=" + module, "JK_REPO_OTHER_TOKEN=" + other}
	clean := func(what, text string) {
		t.Helper()
		for _, v := range []string{suite, module, other, moved} {
			if i := strings.Index(text, v); i >= 0 {
				t.Errorf("%s holds %s: …%s", what, v, text[max(0, i-120):min(len(text), i+60)])
			}
		}
	}
	run := func(what, want string) string {
		t.Helper()
		r := firstJavaBuildEnv(t, e, dir, caller, "-O", "jsonl", "test")
		clean(what, r.stdout+r.stderr)
		if st := stepStatuses(t, r.stdout)[". app:java:test"]; st != want {
			t.Fatalf("%s: java:test %q, want %q: %s", what, st, want, tail(r.String(), 20))
		}
		return r.stdout
	}
	if out := run("the first run", "succeeded"); !strings.Contains(out, "suite is ***") || !strings.Contains(out, "module is ***") {
		t.Errorf("the first run does not say what the tests had, masked: %s", tail(out, 20))
	}
	run("the replay", "cached")
	caller[0] = "JK_REPO_SUITE_TOKEN=" + moved
	run("another value", "succeeded")
	write(t, manifest, plain)
	if out := run("no name listed", "failed"); !strings.Contains(out, "-1/-1") {
		t.Errorf("a login no manifest lists reached the tests: %s", tail(out, 20))
	}

	e.stopDaemon() // flushes the uploads
	_ = filepath.WalkDir(e.home, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if b, err := os.ReadFile(p); err == nil {
				clean(p, string(b))
			}
		}
		return nil
	})
	for _, k := range srv.RecordKeys() {
		clean("the remote cache's record", srv.Record(k))
	}
}
