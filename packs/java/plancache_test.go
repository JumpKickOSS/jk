package javapack_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/fstamp"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/packs/java/javatest"
	"jumpkick.build/jk/protocol"
)

// TestJavaPlanCacheInputs proves the Java planner's newer inputs make a kept plan stale: a
// repository added to jk.toml, the host's own user config (<jk home>/config.toml, which the host
// names in its resolve reads, since jkd's home need not be the host's), Maven's settings.xml (its
// mirrors, the local repository) and the test selection. Each change is followed by a plan that
// asks the host again, then by one that is reused. A stale plan is the worst outcome here: a
// mirror or repository the user just declared would be silently ignored.
func TestJavaPlanCacheInputs(t *testing.T) {
	f := setup(t)
	dir := fixture(t)
	settings := filepath.Join(t.TempDir(), "m2", "settings.xml") // absent at first
	b := newBuilder(t, f, dir, func(c *pack.Config) {
		c.Env = func() []string { return append(f.env(), "JK_M2_SETTINGS="+settings) }
	})
	racy := probeRacy(f, dir, settings)
	var locks map[string]json.RawMessage
	plan := func(step, verb string, req *protocol.BuildRequest) *pack.Plan {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		p, err := b.m.Plan(ctx, pack.PlanRequest{Verb: verb, Request: req, Members: []pack.Member{b.member},
			ResolveMode: protocol.ResolveLock, Locks: locks})
		if err != nil {
			t.Fatalf("%s: plan: %v", step, err)
		}
		if len(p.Locks) > 0 {
			locks = p.Locks // as jkd hands the stored lock back
		}
		t.Logf("%s: %d reused, %d asked", step, p.Reused, p.Asked)
		return p
	}
	stale := func(step, verb string, req *protocol.BuildRequest) *pack.Plan {
		t.Helper()
		// A reported read written within jkd's racy window cannot vouch for an answer, which is
		// then asked again rather than kept: wait it out, as any real edit is older.
		racy.wait()
		p := plan(step, verb, req)
		if p.Asked == 0 {
			t.Errorf("%s: every answer came from the plan cache (%d reused); want the host asked", step, p.Reused)
		}
		if again := plan(step+", again", verb, req); again.Asked != 0 {
			t.Errorf("%s, again: the host was asked %d times; want the plan reused", step, again.Asked)
		}
		return p
	}

	// Builds without tests (a plan holding java:test: TestJavaTestPlanCached).
	noTests := &protocol.BuildRequest{SkipTests: true}
	plan("first", "build", noTests)
	plan("lock handed back", "build", noTests)
	if p := plan("nothing changed", "build", noTests); p.Asked != 0 {
		t.Fatalf("nothing changed: the host was asked %d times; want every answer reused", p.Asked)
	}

	// A repository added to jk.toml (declared: the member's manifest).
	toml := fixtureToml + "\n[java.repositories.corp]\nurl = \"http://127.0.0.1:9/maven/\"\ngroups = [\"com.corp\"]\n"
	write(t, filepath.Join(dir, "jk.toml"), toml)
	stale("repository added in jk.toml", "build", noTests)

	// The host's user config: a mirror of Maven Central. Nothing in jkd's declaration names this
	// file here (the builder gives jkd no home): only the host's reported reads do.
	write(t, filepath.Join(f.stores.Home, "config.toml"),
		"[repositories.corp-mirror]\nurl = \"http://127.0.0.1:9/central/\"\nmirror-of = [\"central\"]\n")
	stale("user config changed", "build", noTests)

	// settings.xml appears, with a mirror.
	write(t, settings, `<settings><mirrors><mirror><id>corp</id><mirrorOf>central</mirrorOf>`+
		`<url>http://127.0.0.1:9/m2/</url></mirror></mirrors></settings>`+"\n")
	stale("settings.xml added", "build", noTests)

	// The test selection: each selection is planned by the host (the request differs); what
	// matters is that a selection is applied and keyed apart.
	sel := func(containers ...string) *protocol.BuildRequest {
		return &protocol.BuildRequest{Tests: &protocol.TestSelection{Containers: containers}}
	}
	testKey := func(p *pack.Plan) string {
		for _, a := range p.Actions {
			if a.Tests != nil {
				k, _ := json.Marshal(a.Key)
				return string(k)
			}
		}
		t.Fatalf("no test action in %d actions", len(p.Actions))
		return ""
	}
	pa := plan("selection GreeterTest", "test", sel("com.example.GreeterTest"))
	pb := plan("selection GreeterTest$Empty", "test", sel("com.example.GreeterTest$Empty"))
	if pb.Asked == 0 {
		t.Errorf("selection changed: every answer came from the plan cache")
	}
	if testKey(pa) == testKey(pb) {
		t.Errorf("two selections planned one test key %s", testKey(pa))
	}
	if !slices.Contains(pb.AppliedTests["java"], protocol.TestSelectionContainers) {
		t.Errorf("appliedTests %v, want containers applied", pb.AppliedTests)
	}
	_ = os.Remove(settings)
}

// TestJavaForceCompilesEverything proves jk build -F / -r redoes the compile from nothing, as the
// Java jk's --rebuild does: jkd resets the compile's state (its Zinc analysis), so the forced
// compile is full, where it used to find itself up to date and compile none of its files.
func TestJavaForceCompilesEverything(t *testing.T) {
	f := setup(t)
	dir := fixture(t)
	b := newBuilder(t, f, dir)
	b.request = &protocol.BuildRequest{SkipTests: true}
	b.build()
	b.force = true
	did, _ := b.build()
	expect(t, "forced", did, map[string]string{"compile": "ran"})
	labels := b.labels()["compile"]
	if !slices.ContainsFunc(labels, func(l string) bool { return strings.HasPrefix(l, "compiled 1 of 1 file (full") }) {
		t.Fatalf("forced compile said %q, want a full compile of its one file", labels)
	}
}

// TestJavaTestPlanCached proves a plan holding java:test is reused while everything its test key
// was planned from holds, and asked again when that moves: the record of what the suite read (it
// appears after the first run; it says whether the suite is cached at all). What the suite read
// is no plan input: jkd keys a run over the reads it reports, so a file the suite read, the
// directory it sits in and a program it started leave the plan reused.
func TestJavaTestPlanCached(t *testing.T) {
	f := setup(t)
	dir := fixture(t)
	outside := t.TempDir()
	colour := filepath.Join(outside, "data", "colour.txt")
	write(t, colour, "red\n")
	tool := filepath.Join(outside, "bin", "tool.sh")
	write(t, tool, "#!/bin/sh\nexit 0\n")
	if runtime.GOOS == "windows" { // a program Windows starts (CreateProcess runs a .cmd through cmd.exe)
		tool = filepath.Join(outside, "bin", "tool.cmd")
		write(t, tool, "@exit /b 0\r\n")
	}
	if err := os.Chmod(tool, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "src/test/java/com/example/ReadsTest.java"), `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;

class ReadsTest {
    @Test
    void readsAndRuns() throws Exception {
        Files.readString(Path.of(`+strconv.Quote(colour)+`));
        assertEquals(0, new ProcessBuilder(`+strconv.Quote(tool)+`).start().waitFor());
    }
}
`)
	b := newBuilder(t, f, dir)
	racy := probeRacy(f, dir, outside)
	var locks map[string]json.RawMessage
	plan := func(step string) *pack.Plan {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		p, err := b.m.Plan(ctx, pack.PlanRequest{Verb: "test", Request: &protocol.BuildRequest{}, Members: []pack.Member{b.member},
			ResolveMode: protocol.ResolveLock, Locks: locks, Bind: b.bind})
		if err != nil {
			t.Fatalf("%s: plan: %v", step, err)
		}
		if len(p.Locks) > 0 {
			locks = p.Locks // as jkd hands the stored lock back
		}
		t.Logf("%s: %d reused, %d asked", step, p.Reused, p.Asked)
		return p
	}
	// Asked again, then reused: what the step changed is seen, and nothing else moves.
	moved := func(step string) {
		t.Helper()
		racy.wait() // past jkd's racy window, as any real edit is
		if p := plan(step); p.Asked == 0 {
			t.Errorf("%s: every answer came from the plan cache; want the host asked", step)
		}
		if p := plan(step + ", again"); p.Asked != 0 {
			t.Errorf("%s, again: the host was asked %d times; want the plan reused", step, p.Asked)
		}
	}
	if did, _ := b.build(); did["test"] != "ran" {
		t.Fatalf("first test run: %v", did)
	}
	plan("the lock handed back")
	moved("after the first run recorded what the suite read")

	// Reused: none of these is a plan input.
	stays := func(step string) {
		t.Helper()
		racy.wait()
		if p := plan(step); p.Asked != 0 {
			t.Errorf("%s: the host was asked %d times; want the plan reused", step, p.Asked)
		}
	}
	write(t, colour, "blue\n")
	stays("a file the suite read changed")

	write(t, filepath.Join(outside, "data", "other.txt"), "x\n")
	stays("an entry added beside it")

	if runtime.GOOS == "windows" {
		write(t, tool, "@rem changed\r\n@exit /b 0\r\n")
	} else {
		write(t, tool, "#!/bin/sh\nexit 0 # changed\n")
	}
	stays("the program the suite started changed")
}

// TestJavaTestRunLeavesItsPlan proves the run that follows a plan leaves it standing: a suite's
// first run writes what it read and its split for the next plan, and a suite that started no
// program, reached no other host and split as planned writes nothing that plan read, so the next
// plan asks the host nothing. Before, the plan read the whole record of what the suite read (which
// the first run creates and later runs rewrite) and the split file the first run created, so the
// build after a first build planned every member with tests again (34 of jk-examples' 46).
func TestJavaTestRunLeavesItsPlan(t *testing.T) {
	f := setup(t)
	dir := fixture(t)
	b := newBuilder(t, f, dir)
	racy := probeRacy(f, dir)
	var locks map[string]json.RawMessage
	plan := func(step string) *pack.Plan {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		p, err := b.m.Plan(ctx, pack.PlanRequest{Verb: "test", Request: &protocol.BuildRequest{}, Members: []pack.Member{b.member},
			ResolveMode: protocol.ResolveLock, Locks: locks, Bind: b.bind})
		if err != nil {
			t.Fatalf("%s: plan: %v", step, err)
		}
		if len(p.Locks) > 0 {
			locks = p.Locks // as jkd hands the stored lock back
		}
		t.Logf("%s: %d reused, %d asked", step, p.Reused, p.Asked)
		return p
	}
	plan("first")
	p := plan("the lock handed back")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	res, err := b.m.Run(ctx, b.s, "first-run", p, pack.RunOptions{Packages: b.packages(), Sink: pack.EventSinkFunc(func(protocol.JobEvent) {})}, nil, sched.KeepGoing)
	if err != nil || !res.Success {
		t.Fatalf("first run: %v %+v", err, res)
	}
	ran := false
	for id, n := range res.Nodes {
		if strings.Contains(id, "java:test") && n.Status == sched.Succeeded {
			ran = true
		}
	}
	if !ran {
		t.Fatalf("the suite did not run: %+v", res.Nodes)
	}
	racy.wait() // past jkd's racy window
	if p := plan("after the first run"); p.Asked != 0 {
		t.Errorf("after the first run: the host was asked %d times; want the plan the run followed reused", p.Asked)
	}
}

// TestJavaPlanCacheLibraryRegistry proves the library registry is a planning input only to an
// answer that may depend on it: a member naming only libraries the bundled catalog knows keeps its
// plan when the registry appears (another member's read fetched it: 16 of jk-examples' members
// planned again after the first build for that), and a plan that read the registry is asked again
// when it changes. Before, the registry was declared for every answer, absent or not.
func TestJavaPlanCacheLibraryRegistry(t *testing.T) {
	f := setup(t)
	dir := fixture(t)
	registry := filepath.Join(f.stores.Store, "libs.global.toml")
	// Tests run side by side, each on its own seeded stores: removing this test's registry leaves
	// another's in place.
	sibling := javatest.SeedLocal(t, t.TempDir(), nil)
	_, seeded := os.Stat(registry)
	if err := os.Remove(registry); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(sibling.Store, "libs.global.toml")); seeded == nil && err != nil {
		t.Fatalf("another test's registry: %v (the tests' stores are not their own)", err)
	}
	racy := probeRacy(f, dir)
	planner := func() func(string) *pack.Plan {
		b := newBuilder(t, f, dir)
		var locks map[string]json.RawMessage
		return func(step string) *pack.Plan {
			t.Helper()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			p, err := b.m.Plan(ctx, pack.PlanRequest{Verb: "build", Request: &protocol.BuildRequest{}, Members: []pack.Member{b.member},
				ResolveMode: protocol.ResolveLock, Locks: locks, Bind: b.bind})
			if err != nil {
				t.Fatalf("%s: plan: %v", step, err)
			}
			if len(p.Locks) > 0 {
				locks = p.Locks
			}
			t.Logf("%s: %d reused, %d asked", step, p.Reused, p.Asked)
			return p
		}
	}
	plan := planner()
	plan("no registry")
	plan("no registry, the lock handed back")
	racy.wait() // past jkd's racy window
	// It maps a name the fixture uses otherwise: the bundled catalog's mapping stands.
	write(t, registry, "[libraries]\ncommons-lang3 = \"com.acme:lang-fork\"\nacme-http = \"com.acme:http\"\n")
	racy.wait()
	if p := plan("the registry appeared"); p.Asked != 0 {
		t.Errorf("the registry appeared: the host was asked %d times; want the plan reused", p.Asked)
	}

	// A plan made with a registry here read it: a change to it is seen.
	plan = planner()
	plan("with a registry")
	plan("with a registry, the lock handed back")
	racy.wait()
	write(t, registry, "[libraries]\nacme-http = \"com.acme:http2\"\n")
	racy.wait()
	if p := plan("the registry changed"); p.Asked == 0 {
		t.Error("the registry changed: every answer came from the plan cache; want the host asked")
	}
	if p := plan("the registry changed, again"); p.Asked != 0 {
		t.Errorf("the registry changed, again: the host was asked %d times; want the plan reused", p.Asked)
	}
}

// racyWindow is how long after a write jkd's plan cache keeps from vouching for what it read.
type racyWindow time.Duration

// probeRacy measures the racy window of the file systems a plan-cache test writes on, as jkd
// measures its workspace's when a build starts (fstamp.Probe, pipeline's probe): the tick of a file
// system with fine timestamps, 2 s on a coarse one or one never probed.
func probeRacy(f *fx, dirs ...string) racyWindow {
	var w time.Duration
	for _, d := range append(dirs, f.stores.Home, f.stores.Store, f.stores.M2) {
		for ; d != "" && d != filepath.Dir(d); d = filepath.Dir(d) {
			if _, err := os.Stat(d); err == nil {
				break // a file not yet written is stamped where its nearest directory is
			}
		}
		w = max(w, fstamp.Probe(d))
	}
	return racyWindow(w)
}

// wait waits until what was written before it is past the racy window, as any real edit is.
func (w racyWindow) wait() { time.Sleep(time.Duration(w) + 20*time.Millisecond) }
