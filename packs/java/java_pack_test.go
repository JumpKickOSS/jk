package javapack_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/pack/packtest"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/packs/java/javatest"
	"jumpkick.build/jk/protocol"
)

// The Java pack's host and workers are the jars assemble.sh lays down in lib/. These tests drive
// them through jkd's own pack manager, as a build would. They skip when lib/ is not assembled or
// no JDK 25+ is found (JAVA_HOME, else ~/.jdks/*). Dependency resolution is offline unless
// JK_PACK_JAVA_NETWORK=1, from a private jk store and Maven repository under the test's temporary
// directory seeded by copying the fixture's packages (commons-lang3 3.21.0, JUnit Jupiter 6.1.3
// and its launcher) from the owner's (javatest.Seed: it skips, naming them, when some are not on
// this machine). The owner's store is never handed to the host.

const fixtureMain = `package com.example;

import org.apache.commons.lang3.StringUtils;

public class Greeter {
    public String greet(String name) {
        return "Hello, " + StringUtils.capitalize(name) + "!";
    }
}
`

const fixtureTest = `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Nested;
import org.junit.jupiter.api.Test;

class GreeterTest {
    @Test
    void greets() {
        assertEquals("Hello, World!", new Greeter().greet("world"));
    }

    @Nested
    class Empty {
        @Test
        void greetsNobody() {
            assertEquals("Hello, !", new Greeter().greet(""));
        }
    }
}
`

const fixtureToml = `name = "app"
version = "0.1.0"

[java]
version = 25
group = "com.example"

[java.dependencies]
commons-lang3 = "3.21.0"

[java.test-dependencies]
junit-jupiter = "6.1.3"
`

// junitDeps is the test scope of a member whose tests run on JUnit.
const junitDeps = "[java.test-dependencies]\njunit-jupiter = \"6.1.3\"\n"

// fixture writes a single-module Java project and returns its directory.
func fixture(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "app")
	fixtureIn(t, dir)
	return dir
}

// fixtureIn writes the single-module Java project in dir.
func fixtureIn(t *testing.T, dir string) {
	t.Helper()
	write(t, filepath.Join(dir, "jk.toml"), fixtureToml)
	write(t, filepath.Join(dir, "src/main/java/com/example/Greeter.java"), fixtureMain)
	write(t, filepath.Join(dir, "src/main/resources/greeting.txt"), "hello\n")
	write(t, filepath.Join(dir, "src/test/java/com/example/GreeterTest.java"), fixtureTest)
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// tables are the jk.toml tables jkd hands member/read (the host reads jk.toml itself).
var tables = json.RawMessage(`{"java":{"version":25,"group":"com.example","dependencies":{"commons-lang3":"3.21.0"},"test-dependencies":{"junit-jupiter":"6.1.3"}}}`)

// fx is what a test that starts the pack runs with: the pack's descriptor, the JDK home the host
// runs on, and the test's private jk home, store and Maven repository (the host never sees the
// owner's). Every test has its own, so tests run side by side.
type fx struct {
	d      pack.Descriptor
	home   string
	stores javatest.Stores
}

// Tests that start the pack run side by side, each holding a slot of a pool until it ends: a pack
// host and the test JVMs it forks are about 1.5 GiB. JK_PACK_JAVA_PARALLEL sizes the pool
// (default 6, fewer on a machine with less than 18 GiB or 12 CPUs, leaving half of each to what
// runs beside the package, such as the e2e suite). A test that measures heap or memory or judges a
// timeout takes the pool of one instead (setupAlone): a neighbour of its own kind would disturb it.
var (
	packSlots  = make(chan struct{}, packSlotCount())
	aloneSlots = make(chan struct{}, 1)
)

func packSlotCount() int {
	if n, err := strconv.Atoi(os.Getenv("JK_PACK_JAVA_PARALLEL")); err == nil && n > 0 {
		return n
	}
	n := min(6, max(1, runtime.NumCPU()/2))
	if total := proc.ReadHostMemory().Total; total > 0 {
		n = min(n, max(1, int(total/(3<<30))))
	}
	return n
}

// setup finds the assembled pack and a JDK, or skips; it makes t parallel under the pack pool and
// seeds its private stores.
func setup(t *testing.T) *fx {
	t.Helper()
	return setupIn(t, packSlots)
}

// setupAlone is setup for a test that measures heap or memory or judges a timeout: it runs beside
// the pool's tests but never beside another of its kind.
func setupAlone(t *testing.T) *fx {
	t.Helper()
	return setupIn(t, aloneSlots)
}

// parallelRows makes a test whose rows each call setup run beside the other tests; the rows hold
// the slots.
func parallelRows(t *testing.T) { t.Parallel() }

func setupIn(t *testing.T, pool chan struct{}) *fx {
	t.Helper()
	if testing.Short() {
		t.Skip("starts JVMs")
	}
	t.Parallel()
	pool <- struct{}{}
	t.Cleanup(func() { <-pool }) // registered first, so it runs after the test's own cleanups
	if ok, problem := javatest.Assembled("."); !ok {
		if problem != "" {
			t.Fatal(problem)
		}
		t.Skip("the Java pack is not assembled (run packs/java/assemble.sh)")
	}
	d, err := pack.ReadDescriptor("pack.json")
	if err != nil {
		t.Fatal(err)
	}
	home := findJDK()
	if home == "" {
		t.Skip("no JDK 25 or later, a compiler with it (JAVA_HOME or ~/.jdks)")
	}
	return &fx{d: d, home: home, stores: javatest.SeedLocal(t, t.TempDir(), nil)}
}

// findJDK is a JDK 25+ to run the host on: JAVA_HOME's, else one under ~/.jdks. A runtime without a
// compiler is none (javatest.JDKMajor).
func findJDK() string {
	ok := func(h string) bool { return javatest.JDKMajor(h) >= 25 }
	if h := os.Getenv("JAVA_HOME"); h != "" && ok(h) {
		return resolved(h)
	}
	if u, err := os.UserHomeDir(); err == nil {
		cands, _ := filepath.Glob(filepath.Join(u, ".jdks", "temurin-25*"))
		more, _ := filepath.Glob(filepath.Join(u, ".jdks", "*"))
		for _, h := range append(cands, more...) {
			if ok(h) {
				return resolved(h)
			}
		}
	}
	return ""
}

// resolved is a JDK home with its symlinks resolved (~/.jdks/temurin-25 -> temurin-25.0.4.1): the
// pack names the JDK it runs on by its real directory, so the tests compare against that name
// whether the home came from JAVA_HOME or from a link under ~/.jdks.
func resolved(h string) string {
	if r, err := filepath.EvalSymlinks(h); err == nil {
		return r
	}
	return h
}

// jdkResolver answers every jdk toolchain (a bare kind or a token) with one home.
func jdkResolver(home string) pack.ToolchainResolver {
	return pack.ToolchainResolverFunc(func(_ context.Context, token string) (string, error) {
		if token == "jdk" || strings.HasPrefix(token, "toolchain:jdk:") {
			return home, nil
		}
		return "", fmt.Errorf("no toolchain %s", token)
	})
}

// fileFetcher lays down a package file the host named by a file: URL (its copy in the local
// store), after checking the file is in the test's private stores and still has the digest the
// resolution recorded.
type fileFetcher struct{ stores javatest.Stores }

func (f *fx) fetcher() fileFetcher { return fileFetcher{f.stores} }

func (ff fileFetcher) Fetch(_ context.Context, pkg protocol.ResolvedPackage, f protocol.PackageFile) (string, error) {
	u, err := url.Parse(f.URL)
	if err != nil || u.Scheme != "file" {
		return "", fmt.Errorf("%s: not a local file: %q", pkg.Package, f.URL)
	}
	p := filepath.FromSlash(u.Path)
	if runtime.GOOS == "windows" {
		p = strings.TrimPrefix(p, `\`)
	}
	if !javatest.Mentions(p, ff.stores.Store) && !javatest.Mentions(p, ff.stores.M2) {
		return "", fmt.Errorf("%s: %s is outside the test's private stores", pkg.Package, p)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	if got := "sha256:" + hex.EncodeToString(sum[:]); got != f.Digest {
		return "", fmt.Errorf("%s: %s has digest %s, want %s", pkg.Package, p, got, f.Digest)
	}
	return p, nil
}

// env is the host's environment: this process's, pointed at the private stores, never naming the
// owner's jk home, store or Maven repository (a test fails rather than hand them over).
func (f *fx) env() []string {
	e := f.stores.Env(os.Environ())
	if os.Getenv("JK_PACK_JAVA_NETWORK") != "1" {
		e = append(e, "JK_PACK_JAVA_OFFLINE=1")
	}
	if err := javatest.Check(e); err != nil {
		panic(err)
	}
	return e
}

// TestContract drives the pack through packtest: describe, member/read, deps/resolve,
// plan/actions twice (the same actions), a build on its workers, and a second build that is
// all cache hits, with every line on every pipe validated against the schemas.
func TestContract(t *testing.T) {
	f := setup(t)
	dir := fixture(t)
	start := time.Now()
	res := packtest.Run(t, packtest.Peer{Descriptor: &f.d}, packtest.Options{
		Members:     []pack.Member{{ID: ".", Dir: dir, Pack: "java", Tables: tables}},
		Build:       true,
		Toolchains:  jdkResolver(f.home),
		Packages:    f.fetcher(),
		Env:         f.env,
		Timeout:     5 * time.Minute,
		ResolveMode: protocol.ResolveLock,
	})
	t.Logf("contract run took %s", time.Since(start).Round(time.Millisecond))
	if res.Plan == nil {
		return
	}
	var ids []string
	for id := range res.Plan.Actions {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	// The POM beside the jar and a library's sources jar, as jk's build (Shipping).
	want := []string{"app:java:compile", "app:java:compile-test", "app:java:jar", "app:java:pom", "app:java:sources", "app:java:test"}
	if !slices.Equal(ids, want) {
		t.Errorf("actions %v, want %v", ids, want)
	}
	if a := res.Plan.Actions["app:java:compile"]; a != nil && (!a.State || len(a.Reports) != 2 || a.Reports[1].Format != protocol.ReportGraph) {
		t.Errorf("compile: state %v, reports %+v (want state, a diagnostics report and the graph facts)", a.State, a.Reports)
	}
	if res.First != nil {
		t.Logf("first build %s, second build %s", res.First.Elapsed.Round(time.Millisecond), elapsed(res.Second))
	}
}

func elapsed(r *sched.Result) string {
	if r == nil {
		return "-"
	}
	return r.Elapsed.Round(time.Millisecond).String()
}

// builder runs builds of one member through one pack manager and action cache, like a resident
// jkd, recording the client events.
type builder struct {
	t      *testing.T
	f      *fx
	m      *pack.Manager
	s      *sched.Scheduler
	member pack.Member
	n      int
	// bind binds the member's toolchain requests (none: the host's JDK); lookup is the caller's
	// environment (os.LookupEnv when nil).
	bind   pack.ToolchainBinder
	lookup func(string) (string, bool)
	// verb and request are the next build's (default: build, no request); plan is the last plan.
	verb    string
	request *protocol.BuildRequest
	plan    *pack.Plan
	// siblings are the workspace's other members, planned with the first (workspaceBuilder).
	siblings []pack.Member
	// fetcher lays down package files (default fileFetcher: the private stores only).
	fetcher pack.PackageFetcher
	// force is the next build's --force (jk build -F / -r).
	force bool
	// rerunTests runs every test action again (jk test --rerun), the rest from the cache.
	rerunTests bool
	// jobEnv, when set, is the job's environment ("NAME=value"): what planning sees of the
	// caller's shell, the test JVMs' base, and what lookup answers from.
	jobEnv []string

	mu     sync.Mutex
	events []protocol.JobEvent
}

func newBuilder(t *testing.T, f *fx, dir string, configure ...func(*pack.Config)) *builder {
	tmp := t.TempDir()
	store, err := cas.Open(filepath.Join(tmp, "cas"))
	if err != nil {
		t.Fatal(err)
	}
	cache, err := action.New(filepath.Join(tmp, "actions"), store)
	if err != nil {
		t.Fatal(err)
	}
	cfg := pack.Config{
		JkdVersion: "0.0.0-test", WorkspaceRoot: filepath.Dir(dir), OutputRoot: filepath.Join(tmp, "out"),
		Cache: cache, Toolchains: jdkResolver(f.home), Env: f.env,
		Logf: func(f string, a ...any) { t.Logf("pack: "+f, a...) },
	}
	for _, c := range configure {
		c(&cfg)
	}
	m := pack.New(cfg)
	if err := m.Register(f.d); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = m.Shutdown(ctx)
	})
	return &builder{t: t, f: f, m: m, s: sched.New(sched.Config{}), member: pack.Member{ID: ".", Dir: dir, Pack: "java", Tables: tables}}
}

// build plans and runs once, and returns what each action did: ran, cached or failed.
func (b *builder) build() (map[string]string, *sched.Result) {
	b.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	b.mu.Lock()
	b.events = nil
	b.mu.Unlock()
	verb := b.verb
	if verb == "" {
		verb = "build"
	}
	lookup := b.lookup
	var planEnv map[string]string
	if b.jobEnv != nil {
		planEnv = map[string]string{}
		for _, kv := range b.jobEnv {
			if k, v, ok := strings.Cut(kv, "="); ok {
				planEnv[k] = v
			}
		}
		lookup = func(k string) (string, bool) { v, ok := planEnv[k]; return v, ok }
	}
	plan, err := b.m.Plan(ctx, pack.PlanRequest{Verb: verb, Request: b.request, Members: append([]pack.Member{b.member}, b.siblings...), ResolveMode: protocol.ResolveLock, Bind: b.bind, Env: planEnv})
	if err != nil {
		b.t.Fatalf("plan: %v", err)
	}
	b.plan = plan
	b.n++
	sink := pack.EventSinkFunc(func(e protocol.JobEvent) {
		b.mu.Lock()
		b.events = append(b.events, e)
		b.mu.Unlock()
	})
	start := time.Now()
	res, err := b.m.Run(ctx, b.s, fmt.Sprintf("build-%d", b.n), plan, pack.RunOptions{Packages: b.packages(), Sink: sink, LookupEnv: lookup, Env: b.jobEnv, Force: b.force, RerunTests: b.rerunTests}, nil, sched.KeepGoing)
	if err != nil {
		b.t.Fatal(err)
	}
	did := map[string]string{}
	for id, n := range res.Nodes {
		switch {
		case n.Status == sched.CachedHit:
			did[short(id)] = "cached"
		case n.Status == sched.Succeeded:
			did[short(id)] = "ran"
		case n.Status == sched.FailedStatus:
			did[short(id)] = "failed"
		default:
			did[short(id)] = n.Status.String()
		}
	}
	b.t.Logf("build %d (%s): %v", b.n, time.Since(start).Round(time.Millisecond), did)
	return did, res
}

func (b *builder) packages() pack.PackageFetcher {
	if b.fetcher != nil {
		return b.fetcher
	}
	return b.f.fetcher()
}

func short(id string) string { return strings.TrimPrefix(id, "app:java:") }

// labels are the step labels of the last build, by step.
func (b *builder) labels() map[string][]string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := map[string][]string{}
	for _, e := range b.events {
		if l, ok := e.(*protocol.StepLabel); ok {
			out[short(l.Step)] = append(out[short(l.Step)], l.Text)
		}
	}
	return out
}

func (b *builder) diagnostics() []protocol.Diagnostic {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []protocol.Diagnostic
	for _, e := range b.events {
		if d, ok := e.(*protocol.DiagnosticEvent); ok {
			out = append(out, d.Diagnostic)
		}
	}
	return out
}

// output is what the last build's processes printed outside the protocol, in order.
func (b *builder) output() []protocol.Output {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []protocol.Output
	for _, e := range b.events {
		if o, ok := e.(*protocol.Output); ok {
			out = append(out, *o)
		}
	}
	return out
}

func (b *builder) cases() []protocol.TestResult {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []protocol.TestResult
	for _, e := range b.events {
		if c, ok := e.(*protocol.TestCase); ok {
			out = append(out, c.Result)
		}
	}
	return out
}

func expect(t *testing.T, step string, got, want map[string]string) {
	t.Helper()
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %s %s, want %s (all: %v)", step, k, got[k], v, got)
		}
	}
}

// TestEdits proves what a second build of an edited tree re-runs: nothing when nothing changed;
// a body-only edit keeps the main ABI, so the test compile is a hit while compile, test and jar
// run; an API change recompiles the tests; a compile error is a located diagnostic; a failing
// test is reported as container path and case.
func TestEdits(t *testing.T) {
	f := setup(t)
	dir := fixture(t)
	b := newBuilder(t, f, dir)

	did, _ := b.build()
	expect(t, "first build", did, map[string]string{"compile": "ran", "compile-test": "ran", "test": "ran", "jar": "ran"})
	cases := b.cases()
	if len(cases) != 2 {
		t.Errorf("first build: %d test cases, want 2: %+v", len(cases), cases)
	}
	for _, c := range cases {
		if c.Outcome != protocol.TestPassed {
			t.Errorf("first build: %v %s", c.Test, c.Outcome)
		}
		if c.Test.Container[0] != "com.example.GreeterTest" {
			t.Errorf("first build: container %v", c.Test.Container)
		}
	}
	if !slices.ContainsFunc(cases, func(c protocol.TestResult) bool {
		return slices.Equal(c.Test.Container, []string{"com.example.GreeterTest", "Empty"}) && c.Test.Case == "greetsNobody()"
	}) {
		t.Errorf("first build: no nested case GreeterTest > Empty > greetsNobody(): %+v", cases)
	}

	did, _ = b.build()
	expect(t, "unchanged", did, map[string]string{"compile": "cached", "compile-test": "cached", "test": "cached", "jar": "cached"})
	if n := len(b.cases()); n != 2 {
		t.Errorf("unchanged: %d replayed test cases, want 2", n)
	}

	main := filepath.Join(dir, "src/main/java/com/example/Greeter.java")
	write(t, main, strings.Replace(fixtureMain, "capitalize(name)", "capitalize(name.trim())", 1))
	did, _ = b.build()
	expect(t, "body edit", did, map[string]string{"compile": "ran", "compile-test": "cached", "test": "ran", "jar": "ran"})

	write(t, main, strings.Replace(fixtureMain, "public String greet", "public String shout(String s) { return s.toUpperCase(); }\n    public String greet", 1))
	did, _ = b.build()
	expect(t, "API edit", did, map[string]string{"compile": "ran", "compile-test": "ran", "test": "ran", "jar": "ran"})

	write(t, main, strings.Replace(fixtureMain, "StringUtils.capitalize(name)", "StringUtils.capitalize(nam)", 1))
	did, res := b.build()
	if did["compile"] != "failed" || res.Success {
		t.Errorf("compile error: %v", did)
	}
	var located *protocol.Diagnostic
	for _, dg := range b.diagnostics() {
		if dg.Severity == protocol.SeverityError && dg.Location != nil {
			located = &dg
			break
		}
	}
	if located == nil {
		t.Errorf("compile error: no located error diagnostic in %+v", b.diagnostics())
	} else {
		t.Logf("compile error diagnostic: %s:%d:%d %s [%s]", filepath.Base(located.Location.File), located.Location.Line, located.Location.Col, located.Message, located.Code)
		if filepath.Base(located.Location.File) != "Greeter.java" || located.Location.Line != 7 || located.Code == "" {
			t.Errorf("compile error: diagnostic %+v at %+v", located, located.Location)
		}
	}

	write(t, main, fixtureMain)
	write(t, filepath.Join(dir, "src/test/java/com/example/GreeterTest.java"), strings.Replace(fixtureTest, `"Hello, !"`, `"Hello, nobody!"`, 1))
	did, res = b.build()
	if did["test"] != "failed" || res.Success {
		t.Errorf("failing test: %v", did)
	}
	var failed []protocol.TestResult
	for _, c := range b.cases() {
		if c.Outcome == protocol.TestFailed {
			failed = append(failed, c)
		}
	}
	if len(failed) != 1 || !slices.Equal(failed[0].Test.Container, []string{"com.example.GreeterTest", "Empty"}) || failed[0].Test.Case != "greetsNobody()" {
		t.Errorf("failing test: failed cases %+v", failed)
	} else {
		t.Logf("failing test: %v / %s: %s", failed[0].Test.Container, failed[0].Test.Case, firstLine(failed[0].Message))
	}
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	return s
}

// Frozen resolution answers from the lock alone: the lock a first resolution wrote plans frozen
// (through packtest's Locks), and without a lock a frozen plan is refused with a resolve-phase
// error rather than resolved.
func TestFrozenLock(t *testing.T) {
	f := setup(t)
	dir := fixture(t)
	b := newBuilder(t, f, dir)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	plan, err := b.m.Plan(ctx, pack.PlanRequest{Verb: "build", Members: append([]pack.Member{b.member}, b.siblings...), ResolveMode: protocol.ResolveLock})
	if err != nil {
		t.Fatal(err)
	}
	lock := plan.Locks["java"]
	if len(lock) == 0 {
		t.Fatal("a lock-mode resolution answered no lock section")
	}
	packtest.Run(t, packtest.Peer{Descriptor: &f.d}, packtest.Options{
		Members:    []pack.Member{{ID: ".", Dir: dir, Pack: "java", Tables: tables}},
		Toolchains: jdkResolver(f.home), Packages: f.fetcher(), Env: f.env, Timeout: 5 * time.Minute,
		ResolveMode: protocol.ResolveFrozen, Locks: map[string]json.RawMessage{"java": lock},
	})
	_, err = b.m.Plan(ctx, pack.PlanRequest{Verb: "build", Members: append([]pack.Member{b.member}, b.siblings...), ResolveMode: protocol.ResolveFrozen})
	var pe *pack.PlanError
	if !errors.As(err, &pe) {
		t.Fatalf("frozen without a lock: %v, want a refused plan", err)
	}
	found := false
	for _, dg := range pe.Diagnostics {
		found = found || (dg.Phase == pack.PhaseResolve && dg.Severity == protocol.SeverityError)
	}
	if !found {
		t.Errorf("frozen without a lock: diagnostics %+v, want a resolve-phase error", pe.Diagnostics)
	}
}

// Compiler warnings come back on a cache hit: the compile's diagnostics report is restored with its
// classes and collected again, the replayed warnings stamped with when they were produced. The
// later builds run on packtest's kept manager and cache.
func TestWarningsReplay(t *testing.T) {
	f := setup(t)
	dir := fixture(t)
	write(t, filepath.Join(dir, "jk.toml"), fixtureToml+"\n[java.javac]\nargs = [\"-Xlint:all\"]\n")
	write(t, filepath.Join(dir, "src/main/java/com/example/Raw.java"), "package com.example;\n\npublic class Raw {\n    public java.util.List names() {\n        return new java.util.ArrayList();\n    }\n}\n")
	opts := packtest.Options{
		Members: []pack.Member{{ID: ".", Dir: dir, Pack: "java", Tables: tables}}, Build: true, Keep: true,
		Toolchains: jdkResolver(f.home), Packages: f.fetcher(), Env: f.env, Timeout: 5 * time.Minute, ResolveMode: protocol.ResolveLock,
	}
	res := packtest.Run(t, packtest.Peer{Descriptor: &f.d}, opts)
	if res.Manager == nil || res.Cache == nil || res.Plan == nil {
		t.Fatal("packtest kept no manager, cache or plan")
	}
	var mu sync.Mutex
	var warnings []protocol.Diagnostic
	sink := pack.EventSinkFunc(func(e protocol.JobEvent) {
		if dg, ok := e.(*protocol.DiagnosticEvent); ok && dg.Diagnostic.Severity == protocol.SeverityWarning && dg.Step == "app:java:compile" {
			mu.Lock()
			warnings = append(warnings, dg.Diagnostic)
			mu.Unlock()
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	r, err := res.Manager.Run(ctx, sched.New(sched.Config{}), "replay", res.Plan, pack.RunOptions{Packages: f.fetcher(), Sink: sink}, nil, sched.KeepGoing)
	if err != nil {
		t.Fatal(err)
	}
	if r.Nodes["app:java:compile"].Status != sched.CachedHit {
		t.Fatalf("third build: compile %s, want a cache hit", r.Nodes["app:java:compile"].Status)
	}
	if len(warnings) == 0 {
		t.Fatal("no compiler warning replayed on the cache hit")
	}
	for _, w := range warnings {
		if w.ReplayedFrom == 0 || w.Location == nil || filepath.Base(w.Location.File) != "Raw.java" {
			t.Errorf("replayed warning %+v at %+v", w, w.Location)
		}
	}
	t.Logf("replayed: %s:%d %s", filepath.Base(warnings[0].Location.File), warnings[0].Location.Line, warnings[0].Message)
}

// TestFormat drives jk format on the tools host: --check names the file that is not formatted and
// fails, rewriting nothing; format rewrites it; --check then passes. The formatter's jars
// (Palantir's, through jk's ToolResolver) are not in the fixture's seed, so it needs the network.
func TestFormat(t *testing.T) {
	if os.Getenv("JK_PACK_JAVA_NETWORK") != "1" {
		t.Skip("resolves the formatter's jars: set JK_PACK_JAVA_NETWORK=1")
	}
	f := setup(t)
	dir := fixture(t)
	main := filepath.Join(dir, "src/main/java/com/example/Greeter.java")
	ugly := strings.Replace(fixtureMain, "    public String greet(String name) {", "  public String greet(String name)   {", 1)
	write(t, main, ugly)
	b := newBuilder(t, f, dir)
	b.verb, b.request = "format", &protocol.BuildRequest{Check: true}
	did, res := b.build()
	if did["format"] != "failed" || res.Success {
		t.Fatalf("check of an unformatted tree: %v", did)
	}
	var named bool
	for _, dg := range b.diagnostics() {
		if dg.Code == "java:format" && dg.Location != nil && strings.HasSuffix(dg.Location.File, "Greeter.java") {
			named = true
		}
	}
	if !named {
		t.Errorf("check named no Greeter.java: %+v", b.diagnostics())
	}
	if got, _ := os.ReadFile(main); string(got) != ugly {
		t.Fatal("--check rewrote the file")
	}
	b.request = &protocol.BuildRequest{}
	if did, res := b.build(); did["format"] != "ran" || !res.Success {
		t.Fatalf("format: %v", did)
	}
	if got, _ := os.ReadFile(main); string(got) == ugly || !strings.Contains(string(got), "    public String greet(String name) {") {
		t.Fatalf("format left %q", got)
	}
	b.request = &protocol.BuildRequest{Check: true}
	if did, res := b.build(); did["format"] != "ran" || !res.Success {
		t.Fatalf("check after format: %v", did)
	}
}
