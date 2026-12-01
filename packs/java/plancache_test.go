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

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/protocol"
)

// TestJavaPlanCacheInputs proves the Java planner's newer inputs make a kept plan stale: a
// repository added to jk.toml, the host's own user config (<jk home>/config.toml, which the host
// names in its resolve reads, since jkd's home need not be the host's), Maven's settings.xml (its
// mirrors, the local repository) and the test selection. Each change is followed by a plan that
// asks the host again, then by one that is reused. A stale plan is the worst outcome here: a
// mirror or repository the user just declared would be silently ignored.
func TestJavaPlanCacheInputs(t *testing.T) {
	d, home := setup(t)
	dir := fixture(t)
	settings := filepath.Join(t.TempDir(), "m2", "settings.xml") // absent at first
	b := newBuilder(t, d, home, dir, func(c *pack.Config) {
		c.Env = func() []string { return append(env(), "JK_M2_SETTINGS="+settings) }
	})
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
		// A reported read written within jkd's racy window (2 s) cannot vouch for an answer, which
		// is then asked again rather than kept: wait it out, as any real edit is older.
		time.Sleep(2100 * time.Millisecond)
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
	write(t, filepath.Join(stores.Home, "config.toml"),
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
	d, home := setup(t)
	dir := fixture(t)
	b := newBuilder(t, d, home, dir)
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
	d, home := setup(t)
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
	b := newBuilder(t, d, home, dir)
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
		time.Sleep(2100 * time.Millisecond) // past jkd's racy window, as any real edit is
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
		time.Sleep(2100 * time.Millisecond)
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
