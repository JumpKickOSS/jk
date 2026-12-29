package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/action/httpcache/cachetest"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/protocol"
)

// TestRemoteCache shares one remote cache service between two jk homes: the first builds and
// uploads in the background (and on stopping); the second, with an empty cache of its own, builds
// the same tree from the service's records and blobs, running nothing that is cached there. The
// service wants a token, which the homes send from JK_CACHE_REMOTE_TOKEN.
func TestRemoteCache(t *testing.T) {
	srv := cachetest.New()
	defer srv.Close()
	srv.Token = "tok"
	srv.DirectMin = 4096 // the linked program goes through a signed URL
	dir := fixture(t, "duo")

	a := newEnv(t)
	a.vars = append(a.vars, "JK_CACHE_REMOTE="+srv.URL, "JK_CACHE_REMOTE_WRITE=1", "JK_CACHE_REMOTE_TOKEN=tok")
	ra := a.jk(dir, "-O", "jsonl", "build", "-S")
	if ra.code != 0 {
		t.Fatalf("build in the first home: %s", ra)
	}
	a.stopDaemon() // flushes the uploads
	deadline := time.Now().Add(30 * time.Second)
	for srv.Records() == 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if srv.Records() == 0 {
		t.Fatalf("nothing was uploaded: %v", srv.Calls)
	}
	t.Logf("uploaded %d records, %d blobs; calls %v", srv.Records(), srv.Blobs(), srv.Calls)
	if err := os.RemoveAll(filepath.Join(dir, "target")); err != nil {
		t.Fatal(err)
	}

	b := newEnv(t)
	b.vars = append(b.vars, "JK_CACHE_REMOTE="+srv.URL, "JK_CACHE_REMOTE_TOKEN=tok")
	r := b.jk(dir, "-O", "jsonl", "build", "-S")
	if r.code != 0 {
		t.Fatalf("build in the second home: %s", r)
	}
	// On a failure: each home's steps with their keys, and what the second home's daemon said
	// (a lookup that failed, a record refused, blobs not fetched).
	t.Cleanup(func() {
		if t.Failed() {
			log, _ := os.ReadFile(transport.Paths(b.home).Log)
			t.Logf("first home's steps:%s\nsecond home's steps:%s\nsecond home's jkd.log:\n%s", stepKeys(t, ra.stdout), stepKeys(t, r.stdout), log)
		}
	})
	ran, hit := 0, 0
	for step, st := range stepStatuses(t, r.stdout) {
		switch st {
		case "cached":
			hit++
		case "succeeded":
			ran++
			t.Logf("ran %s", step)
		}
	}
	if hit == 0 {
		t.Fatalf("the second home took nothing from the remote cache (ran %d):\n%s", ran, r.stdout)
	}
	if ran > 0 {
		t.Errorf("the second home ran %d steps the first had cached", ran)
	}
	if !dirExists(filepath.Join(dir, "target", "app")) {
		t.Fatalf("the outputs were not restored")
	}
	before := srv.Records()
	b.stopDaemon()
	if srv.Records() != before {
		t.Errorf("a read-only home uploaded: %d records, then %d", before, srv.Records())
	}
}

const remoteReadsTest = `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotEquals;

import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;

class ReadsTest {
    @Test
    void readsTheDataFile() throws Exception {
        assertNotEquals("", Files.readString(Path.of("src/test/data/golden.txt")).strip());
    }

    @Test
    void readsTheVariable() {
        assertNotEquals("boom", System.getenv("E2E_READ"));
    }
}
`

// TestRemoteCacheSharesReadKeyedTestResults: a test result kept under the key what its suite read
// gives (a variable of the caller's environment, a data file) reaches another machine through the
// remote cache: home A runs the tests and uploads the result and its read set (names only); home
// B, with its own checkout and an empty cache, replays A's result when its own variable and file
// match, and runs the tests when the variable or the file's content differs. A read set the
// service altered to name a path outside the checkout, and a result whose blobs it altered, are
// refused, and the tests run.
func TestRemoteCacheSharesReadKeyedTestResults(t *testing.T) {
	srv := cachetest.New()
	defer srv.Close()
	srv.Token = "tok"                                                                // a fake token of this test's own
	srv.Seed, srv.SeedID = []byte("a key seed of this test's own, 32+ bytes"), "e2e" // the team's, as the service issues it
	checkout := func() string {
		dir := fixture(t, "javaapp")
		write(t, filepath.Join(dir, "src/test/java/com/example/ReadsTest.java"), remoteReadsTest)
		if err := os.MkdirAll(filepath.Join(dir, "src/test/data"), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(dir, "src/test/data/golden.txt"), "Hello\n")
		return dir
	}
	jk := filepath.Join(bin, exe("jk"))
	// Every home's user is the same (one user name on each machine): the JVM's options variable,
	// which the harness points at the user's directory, is keyed by value in the planned key.
	user := ""
	home := func(writes bool) *env {
		e := javaEnv(t)
		if user == "" {
			user = e.user
		}
		e.vars, e.user = append(e.vars, privateUserEnv(t, user)...), user
		e.vars = append(e.vars, "JK_CACHE_REMOTE="+srv.URL, "JK_CACHE_REMOTE_TOKEN=tok")
		if writes {
			e.vars = append(e.vars, "JK_CACHE_REMOTE_WRITE=1")
		}
		return e
	}
	testStep := func(e *env, dir, value string) string {
		t.Helper()
		r := e.run(dir, []string{"E2E_READ=" + value}, jk, "-O", "jsonl", "test")
		if r.code == protocol.ExitResolve && os.Getenv("JK_E2E_NETWORK") != "1" {
			t.Skipf("the fixture's packages are not in the local stores (set JK_E2E_NETWORK=1):\n%s", r)
		}
		return stepStatuses(t, r.stdout)[". app:java:test"]
	}

	a := home(true)
	dirA := checkout()
	if got := testStep(a, dirA, "value-of-A-7q"); got != "succeeded" {
		t.Fatalf("home A: java:test %q", got)
	}
	a.stopDaemon() // flushes the uploads
	slot := ""
	for _, k := range srv.RecordKeys() {
		text := srv.Record(k)
		if strings.Contains(text, "value-of-A-7q") || strings.Contains(text, dirA) {
			t.Fatalf("the service holds a value or a path of home A:\n%s", text)
		}
		if strings.Contains(text, "WRITES read-set") && strings.Contains(text, "E2E_READ") {
			slot = k
		}
	}
	if slot == "" {
		t.Fatalf("no read set naming E2E_READ was shared (%d records)", srv.Records())
	}

	b := home(false)
	dirB := checkout()
	if got := testStep(b, dirB, "value-of-A-7q"); got != "cached" {
		t.Errorf("home B, the same reads: java:test %q, want cached (A's result); the read set:\n%s\ncalls %v", got, srv.Record(slot), srv.Calls)
	}
	if got := testStep(b, dirB, "value-of-B-7q"); got != "succeeded" {
		t.Errorf("home B, another value of the variable: java:test %q, want a run", got)
	}

	c := home(false)
	dirC := checkout()
	write(t, filepath.Join(dirC, "src/test/data/golden.txt"), "Hello again\n")
	if got := testStep(c, dirC, "value-of-A-7q"); got != "succeeded" {
		t.Errorf("home C, another content of the data file: java:test %q, want a run", got)
	}

	original := srv.Record(slot)
	srv.SetRecord(slot, strings.Replace(original, `"src/test/data/golden.txt"`, `"../../../../etc/hostname"`, 1))
	if srv.Record(slot) == original {
		t.Fatalf("the read set names no data file:\n%s", original)
	}
	d := home(false)
	if got := testStep(d, checkout(), "value-of-A-7q"); got != "succeeded" {
		t.Errorf("home D, a read set altered to leave the checkout: java:test %q, want a run", got)
	}
	srv.SetRecord(slot, original)
	for _, h := range srv.BlobHashes() {
		srv.SetBlob(h, []byte("altered\n"))
	}
	f := home(false)
	if got := testStep(f, checkout(), "value-of-A-7q"); got != "succeeded" {
		t.Errorf("home F, the result's blobs altered: java:test %q, want a run", got)
	}
}

// TestRemoteCacheSharesTestResultsWithoutReads: a test result whose suite read nothing beyond
// its planned key (no read set) reaches another home through the remote cache: home B, with no last run of its own, replays home A's result. (A result
// with a read set: TestRemoteCacheSharesReadKeyedTestResults. Go and Node:
// TestRemoteCacheSharesResultsOfAlikeEnvironments.)
func TestRemoteCacheSharesTestResultsWithoutReads(t *testing.T) {
	parallel(t, generalSlots)
	srv := cachetest.New()
	defer srv.Close()
	srv.Token = "tok"
	// The homes set JAVA_TOOL_OPTIONS (privateUserEnv), which keys a Java test: shared under a seed.
	srv.Seed, srv.SeedID = []byte(strings.Repeat("team seed ", 4)), "s1"
	remote := func(e *env, writes bool) {
		e.vars = append(e.vars, "JK_CACHE_REMOTE="+srv.URL, "JK_CACHE_REMOTE_TOKEN=tok")
		if writes {
			e.vars = append(e.vars, "JK_CACHE_REMOTE_WRITE=1")
		}
	}
	// testStatus is the status of dir's test step whose id ends in suffix, in a test run of e.
	testStatus := func(e *env, dir, suffix string) string {
		t.Helper()
		r := e.jk(dir, "-O", "jsonl", "test")
		if r.code == protocol.ExitResolve && os.Getenv("JK_E2E_NETWORK") != "1" {
			t.Skipf("the fixture's packages are not in the local stores (set JK_E2E_NETWORK=1):\n%s", r)
		}
		for step, st := range stepStatuses(t, r.stdout) {
			if strings.HasSuffix(step, suffix) {
				return st
			}
		}
		t.Fatalf("no %s step:\n%s", suffix, r)
		return ""
	}
	t.Run("java", func(t *testing.T) {
		user := ""
		home := func(writes bool) *env {
			e := javaEnv(t)
			if user == "" {
				user = e.user
			}
			e.vars, e.user = append(e.vars, privateUserEnv(t, user)...), user
			remote(e, writes)
			return e
		}
		a, dirA := home(true), fixture(t, "javaapp")
		if got := testStatus(a, dirA, "java:test"); got != "succeeded" {
			t.Fatalf("home A: java:test %q", got)
		}
		a.stopDaemon() // flushes the uploads
		b := home(false)
		if got := testStatus(b, fixture(t, "javaapp"), "java:test"); got != "cached" {
			t.Errorf("home B: java:test %q, want cached (A's result); calls %v", got, srv.Calls)
		}
	})
}

// TestRemoteCacheSharesResultsOfAlikeEnvironments: the result of a Go test and of a Node script reaches
// a second home through the remote cache: a machine whose person has the same paths (every variable they
// may read keys the step, HOME and JK_HOME among them) but its own empty home, another checkout with its
// files written at other times, an agent's command, and no right to upload. Another value of a variable
// runs them.
func TestRemoteCacheSharesResultsOfAlikeEnvironments(t *testing.T) {
	parallel(t, generalSlots)
	t.Run("go", func(t *testing.T) {
		sharesWithAlike(t, map[string]string{
			"go.mod":          "module example.com/shared\n\ngo 1.25\n",
			"shared_test.go":  "package shared\n\nimport \"testing\"\n\nfunc TestShared(t *testing.T) {}\n",
			"testdata/a.json": "{}\n",
		}, "go:test")
	})
	t.Run("node", func(t *testing.T) {
		needNode(t)
		sharesWithAlike(t, map[string]string{
			"package.json":      `{ "name": "web", "version": "1.0.0", "private": true, "scripts": { "build": "node build.mjs", "test": "node --test" } }` + "\n",
			"package-lock.json": `{ "name": "web", "version": "1.0.0", "lockfileVersion": 3, "requires": true, "packages": { "": { "name": "web", "version": "1.0.0" } } }` + "\n",
			"build.mjs":         "import { mkdirSync, writeFileSync } from \"node:fs\";\nmkdirSync(\"dist\", { recursive: true });\nwriteFileSync(\"dist/out.js\", \"export default 1;\\n\");\n",
			"test/sum.test.mjs": "import test from \"node:test\";\nimport assert from \"node:assert\";\ntest(\"adds\", () => assert.equal(1 + 1, 2));\n",
		}, "node:build", "node:test")
	})
}

// sharesWithAlike is TestRemoteCacheSharesResultsOfAlikeEnvironments for one project's files and steps.
func sharesWithAlike(t *testing.T, files map[string]string, steps ...string) {
	srv := cachetest.New()
	defer srv.Close()
	srv.Token = "tok"
	srv.Seed, srv.SeedID = []byte(strings.Repeat("team seed ", 4)), "s1"
	written := time.Now().Add(-time.Hour)
	checkout := func() string {
		dir := filepath.Join(t.TempDir(), "shared")
		written = written.Add(-time.Hour)
		for name, text := range files {
			f := filepath.Join(dir, filepath.FromSlash(name))
			writeFile(t, f, text)
			if err := os.Chtimes(f, written, written); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	e := newEnv(t)
	own := slices.Clone(e.vars)
	check := func(what, want, dir string, vars ...string) {
		t.Helper()
		e.vars = append(slices.Clone(own), "JK_CACHE_REMOTE="+srv.URL, "JK_CACHE_REMOTE_TOKEN=tok")
		e.vars = append(e.vars, vars...)
		r := e.jk(dir, "-O", "jsonl", "test")
		if r.code != 0 {
			t.Fatalf("%s: jk test: %s", what, r)
		}
		got := stepStatuses(t, r.stdout)
		for _, s := range steps {
			if got[". "+s] != want {
				t.Errorf("%s: %s %q, want %s; calls %v", what, s, got[". "+s], want, srv.Calls)
			}
		}
	}
	check("the first home", "succeeded", checkout(), "JK_CACHE_REMOTE_WRITE=1")
	e.stopDaemon() // flushes the uploads
	for _, d := range []string{e.home, e.user} {
		if err := os.RemoveAll(d); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(e.user, 0o700); err != nil {
		t.Fatal(err)
	}
	dir := checkout()
	check("the second home", "cached", dir, "JK_AGENT=1")
	check("another variable set", "succeeded", dir, "SOME_SETTING=1")
}

// stepKeys lists a build's finished steps, one a line: member, step, status and action key.
func stepKeys(t *testing.T, out string) string {
	var b strings.Builder
	for _, ev := range events(t, out) {
		if ev["type"] == "step-finished" {
			fmt.Fprintf(&b, "\n  %v %v %v %v", ev["member"], ev["step"], ev["status"], ev["key"])
		}
	}
	return b.String()
}

// TestRemoteCacheUploadsByTheJob: whether a build uploads is its job's, from its client's
// environment (else jkd's) and the home's config.toml: CI=true alone, as a coding agent's
// verification build sets it on a laptop, uploads nothing and says why once, as an info fact on
// the agent channel and nothing a person sees; a hosted CI's own variable uploads, but not for a
// pull request; JK_CACHE_REMOTE_WRITE outranks [cache] remote-write, which outranks the default
// either way. What jkd was started with never outlives the command that started it: each build
// is decided by its own command's environment alone.
func TestRemoteCacheUploadsByTheJob(t *testing.T) {
	parallel(t, generalSlots)
	const why = "remote cache: this build does not upload: CI alone does not turn uploads on"
	for _, c := range []struct {
		name    string
		vars    []string
		config  string
		started bool     // jkd started first, without the job's variables
		jkdVars []string // what jkd is started with (started)
		uploads bool
		note    bool
	}{
		{name: "CI=true alone", vars: []string{"CI=true"}, note: true},
		{name: "a hosted CI", vars: []string{"CI=true", "GITHUB_ACTIONS=true"}, uploads: true},
		{name: "a pull request", vars: []string{"CI=true", "GITHUB_ACTIONS=true", "GITHUB_EVENT_NAME=pull_request"}},
		{name: "CI=true with remote-write true", vars: []string{"CI=true"}, config: "remote-write = true", uploads: true},
		{name: "a hosted CI with remote-write false", vars: []string{"GITHUB_ACTIONS=true"}, config: "remote-write = false"},
		{name: "JK_CACHE_REMOTE_WRITE=1", vars: []string{"JK_CACHE_REMOTE_WRITE=1"}, uploads: true},
		{name: "JK_CACHE_REMOTE_WRITE=0 over remote-write true", vars: []string{"JK_CACHE_REMOTE_WRITE=0"}, config: "remote-write = true"},
		{name: "JK_CACHE_REMOTE_WRITE=1 over remote-write false", vars: []string{"JK_CACHE_REMOTE_WRITE=1"}, config: "remote-write = false", uploads: true},
		{name: "a hosted CI job to a running jkd", vars: []string{"GITHUB_ACTIONS=true"}, started: true, uploads: true},
		{name: "CI=true to a running jkd", vars: []string{"CI=true"}, started: true, note: true},
		{name: "jkd started with JK_CACHE_REMOTE_WRITE=1, a later build without it", started: true, jkdVars: []string{"JK_CACHE_REMOTE_WRITE=1"}},
		{name: "jkd started with JK_CACHE_REMOTE_WRITE=1, a later CI=true build", vars: []string{"CI=true"}, started: true, jkdVars: []string{"JK_CACHE_REMOTE_WRITE=1"}, note: true},
		{name: "jkd started with JK_CACHE_REMOTE_WRITE=1, a later hosted CI build", vars: []string{"GITHUB_ACTIONS=true"}, started: true, jkdVars: []string{"JK_CACHE_REMOTE_WRITE=1"}, uploads: true},
		{name: "a Travis pull request with JK_CACHE_REMOTE_WRITE=1", vars: []string{"TRAVIS=true", "TRAVIS_PULL_REQUEST=4", "JK_CACHE_REMOTE_WRITE=1"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := cachetest.New()
			defer srv.Close()
			srv.Token = "tok"
			dir := fixture(t, "duo")
			e := newEnv(t)
			e.vars = append(e.vars, "JK_CACHE_REMOTE="+srv.URL, "JK_CACHE_REMOTE_TOKEN=tok")
			if c.config != "" {
				if err := os.MkdirAll(e.home, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(e.home, "config.toml"), []byte("[cache]\n"+c.config+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if c.started {
				if r := e.runEnv(dir, c.jkdVars, "daemon", "start"); r.code != 0 {
					t.Fatalf("jk daemon start: %s", r)
				}
			}
			r := e.runEnv(dir, c.vars, "-O", "jsonl", "build", "-S")
			if r.code != 0 {
				t.Fatalf("build: %s", r)
			}
			if got := strings.Contains(r.stdout, why); got != c.note {
				t.Errorf("the info note %v, want %v:\n%s", got, c.note, r.stdout)
			}
			if c.note {
				if p := e.runEnv(dir, c.vars, "--no-ansi", "build", "-S"); p.code != 0 || strings.Contains(p.stdout+p.stderr, "remote cache") {
					t.Errorf("a person saw the remote cache's note:\n%s", p)
				}
			}
			e.stopDaemon() // flushes the uploads
			if got := srv.Records() > 0; got != c.uploads {
				t.Errorf("uploaded %d records, want uploads %v (calls %v)", srv.Records(), c.uploads, srv.Calls)
			}
		})
	}
}

// TestRemoteCacheSaysThatUploadsFail: uploads run behind the builds, so the first build to end after
// three have failed in a row tells a person, once, and that jk tries again.
func TestRemoteCacheSaysThatUploadsFail(t *testing.T) {
	gone := cachetest.New()
	gone.Close() // nothing listens there now
	dir := fixture(t, "duo")
	e := newEnv(t)
	e.vars = append(e.vars, "JK_CACHE_REMOTE="+gone.URL, "JK_CACHE_REMOTE_WRITE=1")
	src := filepath.Join(dir, "lib", "lib.go")
	text := read(t, src)
	build := func(i int) (says int) {
		t.Helper()
		write(t, src, fmt.Sprintf("%s\nvar _ = %d\n", text, i)) // new results to upload
		r := e.jk(dir, "--no-ansi", "build")
		out := r.stdout + r.stderr
		if r.code != 0 {
			t.Fatalf("build: %s", r)
		}
		if says = strings.Count(out, "uploads failed in a row"); says > 0 && !strings.Contains(out, "tries again") {
			t.Errorf("the build does not say what comes next:\n%s", out)
		}
		return says
	}
	n, until := 0, time.Now().Add(2*time.Minute)
	for says := 0; says == 0; n++ {
		if time.Now().After(until) {
			log, _ := os.ReadFile(transport.Paths(e.home).Log)
			t.Fatalf("no build says that the uploads fail; jkd's log:\n%s", tail(string(log), 20))
		}
		if says = build(n); says > 1 {
			t.Errorf("one build says it %d times", says)
		}
		time.Sleep(200 * time.Millisecond)
	}
	if build(n) != 0 {
		t.Error("the build after it says it again")
	}
}
