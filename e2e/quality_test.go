package e2e

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/packs/java/javatest"
)

// fakeOSV is an advisory database on loopback in OSV's shape: commons-lang3 has a HIGH and a LOW
// advisory, every other package none. It counts the batch queries it answered.
type fakeOSV struct {
	srv     *httptest.Server
	mu      sync.Mutex
	queries []string
}

func newFakeOSV(t *testing.T) *fakeOSV {
	f := &fakeOSV{}
	vulns := map[string]string{
		"GHSA-test-high1": `{"id":"GHSA-test-high1","summary":"a made-up high advisory","aliases":["CVE-2099-0001"],"database_specific":{"severity":"HIGH"},"affected":[{"package":{"ecosystem":"Maven","name":"org.apache.commons:commons-lang3"},"ranges":[{"type":"ECOSYSTEM","events":[{"introduced":"0"},{"fixed":"3.99.0"}]}]}]}`,
		"GHSA-test-low01": `{"id":"GHSA-test-low01","summary":"a made-up low advisory","database_specific":{"severity":"LOW"}}`,
	}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		switch {
		case q.Method == http.MethodPost && q.URL.Path == "/v1/querybatch":
			var body struct {
				Queries []struct {
					Package struct{ Name string } `json:"package"`
					Version string                `json:"version"`
				} `json:"queries"`
			}
			b, _ := io.ReadAll(q.Body)
			if err := json.Unmarshal(b, &body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			var results []string
			f.mu.Lock()
			for _, qq := range body.Queries {
				f.queries = append(f.queries, qq.Package.Name+":"+qq.Version)
				if qq.Package.Name == "org.apache.commons:commons-lang3" {
					results = append(results, `{"vulns":[{"id":"GHSA-test-high1","modified":"2026-01-01T00:00:00Z"},{"id":"GHSA-test-low01","modified":"2026-01-01T00:00:00Z"}]}`)
				} else {
					results = append(results, `{}`)
				}
			}
			f.mu.Unlock()
			_, _ = io.WriteString(w, `{"results":[`+strings.Join(results, ",")+`]}`)
		case q.Method == http.MethodGet && strings.HasPrefix(q.URL.Path, "/v1/vulns/"):
			v, ok := vulns[strings.TrimPrefix(q.URL.Path, "/v1/vulns/")]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = io.WriteString(w, v)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

// findings are the diagnostics of a jsonl run with a quality finding in data, by code.
func findings(t *testing.T, out string) map[string][]map[string]any {
	t.Helper()
	got := map[string][]map[string]any{}
	for _, ev := range events(t, out) {
		if ev["type"] != "diagnostic" {
			continue
		}
		d, _ := ev["diagnostic"].(map[string]any)
		data, _ := d["data"].(map[string]any)
		if data == nil {
			continue
		}
		data["_severity"] = d["severity"]
		data["_message"] = d["message"]
		code, _ := d["code"].(string)
		got[code] = append(got[code], data)
	}
	return got
}

// TestJavaAuditDeny: jk audit asks an advisory database (a loopback fake) about the locked
// packages and judges each finding by severity and [audit] ignore, as jk's; jk deny holds the lock
// to [java.deny]. Both through the real jk and jkd, with jk's OsvAuditor and PolicyChecker in the
// Java pack.
func TestJavaAuditDeny(t *testing.T) {
	e := javaEnvWith(t, func(dir string) javatest.Stores { return javatest.Seed(t, dir, nil) })
	osv := newFakeOSV(t)
	dir := fixture(t, "javaapp")
	base, err := os.ReadFile(filepath.Join(dir, "jk.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build -S: %s", r)
	}
	adv := "--advisories=" + osv.srv.URL

	// Both advisories fail the default threshold (low).
	r := e.jk(dir, "-O", "jsonl", "audit", adv)
	if r.code == 0 {
		t.Fatalf("jk audit passed with a HIGH advisory: %s", r)
	}
	f := findings(t, r.stdout)["audit"]
	if len(f) != 2 {
		t.Fatalf("jk audit: %d findings, want 2: %v\n%s", len(f), f, r)
	}
	for _, x := range f {
		if x["kind"] != "advisory" || x["package"] != "org.apache.commons:commons-lang3" || x["_severity"] != "error" {
			t.Errorf("finding %v", x)
		}
		if x["id"] == "GHSA-test-high1" && (x["severity"] != "high" || x["fixedIn"] != "3.99.0") {
			t.Errorf("the high advisory reads %v", x)
		}
	}
	osv.mu.Lock()
	asked := strings.Join(osv.queries, " ")
	osv.mu.Unlock()
	if !strings.Contains(asked, "org.apache.commons:commons-lang3:3.21.0") || !strings.Contains(asked, "org.junit.jupiter:junit-jupiter-api:") {
		t.Errorf("the batch did not ask about the locked main and test packages: %s", asked)
	}

	// --severity high: the low one is reported, not failing; the high one still fails.
	r = e.jk(dir, "-O", "jsonl", "audit", adv, "--severity", "high")
	if r.code == 0 {
		t.Fatalf("jk audit --severity high passed with a HIGH advisory: %s", r)
	}
	for _, x := range findings(t, r.stdout)["audit"] {
		want := map[string]string{"GHSA-test-high1": "error", "GHSA-test-low01": "warning"}[x["id"].(string)]
		if x["_severity"] != want {
			t.Errorf("--severity high: %s is %v, want %s", x["id"], x["_severity"], want)
		}
	}

	// An [audit] ignore with a date: ignored before it, counted again after it; a VEX document.
	write(t, filepath.Join(dir, "jk.toml"), string(base)+`
[audit]
ignore = [
  { id = "CVE-2099-0001", reason = "reviewed: not reachable here", until = "2027-03-31" },
]
`)
	vex := filepath.Join(t.TempDir(), "vex.json")
	r = e.jk(dir, "-O", "jsonl", "audit", adv, "--severity", "high", "--as-of", "2026-12-01", "--vex", vex)
	if r.code != 0 {
		t.Fatalf("jk audit with the advisory ignored by its alias: %s", r)
	}
	for _, x := range findings(t, r.stdout)["audit"] {
		if x["id"] == "GHSA-test-high1" && (x["ignored"] != true || x["until"] != "2027-03-31" || x["_severity"] != "info") {
			t.Errorf("the ignored advisory reads %v", x)
		}
	}
	doc, err := os.ReadFile(vex)
	if err != nil {
		t.Fatalf("no VEX document: %v", err)
	}
	if !strings.Contains(string(doc), "https://openvex.dev/ns/v0.2.0") || !strings.Contains(string(doc), "GHSA-test-high1") ||
		!strings.Contains(string(doc), "pkg:maven/com.example/app@0.1.0") {
		t.Errorf("the VEX document:\n%s", doc)
	}
	r = e.jk(dir, "audit", adv, "--severity", "high", "--as-of", "2026-12-01")
	t.Logf("jk audit, text:\n%s%s", r.stdout, r.stderr)
	r = e.jk(dir, "-O", "jsonl", "audit", adv, "--severity", "high", "--as-of", "2027-04-01")
	if r.code == 0 {
		t.Fatalf("jk audit passed after the ignore entry expired: %s", r)
	}
	for _, x := range findings(t, r.stdout)["audit"] {
		if x["id"] == "GHSA-test-high1" && x["ignoreExpired"] != true {
			t.Errorf("the expired ignore reads %v", x)
		}
	}
	// Offline it is refused, never green.
	if r = e.jk(dir, "--offline", "audit", adv); r.code == 0 {
		t.Errorf("jk audit --offline passed: %s", r)
	}

	// jk deny: a licence allow list commons-lang3 (Apache-2.0) is not on, then one it is.
	write(t, filepath.Join(dir, "jk.toml"), string(base)+`
[java.deny.licenses]
allow = ["MIT"]
`)
	r = e.jk(dir, "-O", "jsonl", "deny")
	if r.code == 0 {
		t.Fatalf("jk deny passed with Apache-2.0 not allowed: %s", r)
	}
	var lang3 bool
	for _, x := range findings(t, r.stdout)["deny"] {
		if x["kind"] == "policy" && x["package"] == "org.apache.commons:commons-lang3" {
			lang3 = true
		}
	}
	if !lang3 {
		t.Errorf("jk deny named no commons-lang3 violation: %s", r)
	}
	write(t, filepath.Join(dir, "jk.toml"), string(base)+`
[java.deny.licenses]
allow = ["Apache-2.0", "EPL-*", "MIT", "BSD-*"]

[java.deny.sources]
deny = ["jcenter.bintray.com"]
`)
	if r = e.jk(dir, "deny"); r.code != 0 {
		t.Fatalf("jk deny with the licences allowed: %s", r)
	}
	if !strings.Contains(r.stdout+r.stderr, "no violations") {
		t.Errorf("jk deny said nothing of the check: %s", r)
	}
}

// TestJavaGuard: jk guard runs jk's house rules (jk-guards.toml) over the classes jkd's compile
// made, with jk's guard library in the Java pack: a forbid rule bites a site with its file and
// line, a text rule over the sources, freeze accepts the site into jk's baseline file with a
// reason, explain prints a rule's card and --schema a kind's keys.
func TestJavaGuard(t *testing.T) {
	e := javaEnvWith(t, func(dir string) javatest.Stores { return javatest.Seed(t, dir, nil) })
	dir := fixture(t, "javaapp")
	write(t, filepath.Join(dir, "src/main/java/com/example/Cache.java"), `package com.example;

import java.lang.ref.SoftReference;

public class Cache {
    private SoftReference<String> held = new SoftReference<>("x");

    public String get() {
        return held.get();
    }
}
`)
	write(t, filepath.Join(dir, "jk-guards.toml"), `[guards.no-soft-reference]
kind       = "forbid"
signatures = ["java.lang.ref.SoftReference"]
instead    = "a bounded cache with an explicit eviction policy"
why        = "a SoftReference is cleared at the collector's discretion"
baseline   = true

[guards.no-todo]
kind    = "text"
pattern = "TODO"
files   = ["src/main/java/**/*.java"]
instead = "an issue in the tracker"
why     = "track work in the issue tracker"
`)
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build -S: %s", r)
	}
	r := e.jk(dir, "guard")
	t.Logf("jk guard, text:\n%s%s", r.stdout, r.stderr)
	r = e.jk(dir, "-O", "jsonl", "guard")
	if r.code == 0 {
		t.Fatalf("jk guard passed with a SoftReference in Cache: %s", r)
	}
	var site map[string]any
	for _, ev := range events(t, r.stdout) {
		if ev["type"] != "diagnostic" {
			continue
		}
		d, _ := ev["diagnostic"].(map[string]any)
		if d["code"] == "guard:no-soft-reference" && d["severity"] == "error" {
			site = d
		}
	}
	if site == nil {
		t.Fatalf("no error from no-soft-reference: %s", r)
	}
	loc, _ := site["location"].(map[string]any)
	if f, _ := loc["file"].(string); !strings.HasSuffix(f, "Cache.java") {
		t.Errorf("the site is not in Cache.java: %v", site)
	}
	if data, _ := site["data"].(map[string]any); data["kind"] != "rule" || data["id"] != "no-soft-reference" {
		t.Errorf("the site's data: %v", site["data"])
	}
	if _, err := os.Stat(filepath.Join(dir, "target", "jk-guards.sarif")); err != nil {
		t.Errorf("no target/jk-guards.sarif: %v", err)
	}

	// The text rule over the sources.
	write(t, filepath.Join(dir, "src/main/java/com/example/Greeter.java"), `package com.example;

import org.apache.commons.lang3.StringUtils;

public class Greeter {
    static final int TODO_LOCALE = 0;
    public String greet(String name) {
        return "Hello, " + StringUtils.capitalize(name) + "!";
    }
}
`)
	r = e.jk(dir, "-O", "jsonl", "guard")
	if !strings.Contains(r.stdout, `"code":"guard:no-todo"`) {
		t.Errorf("the text rule did not bite the TODO: %s", r)
	}
	write(t, filepath.Join(dir, "jk-guards.toml"), `[guards.no-soft-reference]
kind       = "forbid"
signatures = ["java.lang.ref.SoftReference"]
instead    = "a bounded cache with an explicit eviction policy"
why        = "a SoftReference is cleared at the collector's discretion"
baseline   = true
`)

	// freeze without a reason is refused; with one the site is accepted and the guard is green.
	if r = e.jk(dir, "guard", "freeze", "no-soft-reference"); r.code == 0 {
		t.Errorf("jk guard freeze without -W passed: %s", r)
	}
	if r = e.jk(dir, "guard", "freeze", "no-soft-reference", "-W", "the cache predates the rule"); r.code != 0 {
		t.Fatalf("jk guard freeze -W: %s", r)
	}
	baseline := readFile(t, filepath.Join(dir, "jk-guards-baseline.toml"))
	if !strings.Contains(baseline, "no-soft-reference") || !strings.Contains(baseline, "the cache predates the rule") {
		t.Errorf("jk-guards-baseline.toml:\n%s", baseline)
	}
	if r = e.jk(dir, "guard"); r.code != 0 {
		t.Fatalf("jk guard after the freeze: %s", r)
	}
	// Green lanes are kept (jk's lane verdicts): the same inputs again replay them, and a new site
	// judges again rather than answering from the kept verdict.
	if r = e.jk(dir, "guard"); r.code != 0 {
		t.Fatalf("jk guard again over the same inputs: %s", r)
	}
	write(t, filepath.Join(dir, "src/main/java/com/example/Cache2.java"), `package com.example;

import java.lang.ref.SoftReference;

public class Cache2 {
    private SoftReference<Integer> held = new SoftReference<>(1);

    public Integer get() {
        return held.get();
    }
}
`)
	if r = e.jk(dir, "-O", "jsonl", "guard"); r.code == 0 || !strings.Contains(r.stdout, "Cache2.java") {
		t.Fatalf("jk guard over a new SoftReference in Cache2 (a kept green verdict must not answer): exit %d\n%s", r.code, r.stdout)
	}
	if err := os.Remove(filepath.Join(dir, "src/main/java/com/example/Cache2.java")); err != nil {
		t.Fatal(err)
	}
	if r = e.jk(dir, "guard"); r.code != 0 {
		t.Fatalf("jk guard after Cache2 went: %s", r)
	}

	// explain and --schema print without running a rule.
	r = e.jk(dir, "guard", "explain", "no-soft-reference")
	if r.code != 0 || !strings.Contains(r.stdout+r.stderr, "SoftReference") {
		t.Errorf("jk guard explain no-soft-reference: %s", r)
	}
	r = e.jk(dir, "guard", "--schema", "forbid")
	if r.code != 0 || !strings.Contains(r.stdout+r.stderr, "signatures") {
		t.Errorf("jk guard --schema forbid: %s", r)
	}
}

// TestJavaCoverage: jk test -T runs the suites under jk's JaCoCo agent and writes JaCoCo's report
// with jk's CoverageTools; the counters reach the job as a finding. JaCoCo's CLI jar is not in
// the machine's Maven repository, so it needs JK_E2E_NETWORK=1 (jkd fetches it).
func TestJavaCoverage(t *testing.T) {
	if os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skip("JaCoCo's agent and CLI resolve from Maven Central: set JK_E2E_NETWORK=1")
	}
	e := javaEnvWith(t, func(dir string) javatest.Stores { return javatest.Seed(t, dir, nil) })
	dir := fixture(t, "javaapp")
	if r := firstJavaBuild(t, e, dir, "test"); r.code != 0 {
		t.Fatalf("jk test: %s", r)
	}
	r := e.jk(dir, "-O", "jsonl", "test", "-T")
	if r.code != 0 {
		t.Fatalf("jk test -T: %s", r)
	}
	cov := findings(t, r.stdout)["coverage"]
	if len(cov) != 1 {
		t.Fatalf("jk test -T: %d coverage findings: %s", len(cov), r)
	}
	if c, _ := cov[0]["covered"].(float64); c <= 0 {
		t.Errorf("no line covered: %v", cov[0])
	}
	for _, f := range []string{"target/site/jacoco/jacoco.xml", "target/site/jacoco/index.html"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(f))); err != nil {
			t.Errorf("no %s: %v", f, err)
		}
	}
	// The suite ran under the agent rather than replaying the plain run's result.
	if st := stepStatuses(t, r.stdout); st[". app:java:test"] == "cached" {
		t.Errorf("the test step replayed under -T: %v", st)
	}
	t.Logf("jk test -T: %v; %s", r.wall, cov[0]["_message"])
}

// TestJavaDebugTestJVM: jk test -U starts the test JVM with a JDWP agent that waits for a
// debugger; a debugger that attaches on the printed port, resumes the VM and detaches lets the
// suite run, and jk test ends green. The client does what a debugger does (attachAndResume): one
// that detached right after the handshake hung the JVM, suspended at start with no debugger (a
// race in the JDK's agent, 1 run in 10 to 130 on this machine). The run gets a minute after the
// attach; past it the test dumps what each process of the home is doing and fails.
func TestJavaDebugTestJVM(t *testing.T) {
	e := javaEnvWith(t, func(dir string) javatest.Stores { return javatest.Seed(t, dir, nil) })
	dir := fixture(t, "javaapp")
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build -S: %s", r)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	addr := "127.0.0.1:" + strconv.Itoa(port)
	e.timeout = 5 * time.Minute // the jk run itself; the test's own deadline below is shorter
	done := make(chan result, 1)
	go func() { done <- e.jk(dir, "test", "-U", addr) }()
	attached := false
	deadline := time.Now().Add(3 * time.Minute)
	for !attached && time.Now().Before(deadline) {
		select {
		case r := <-done:
			t.Fatalf("jk test -U ended before a debugger attached: %s", r)
		default:
		}
		handshake, err := attachAndResume(addr, 30*time.Second)
		switch {
		case err == nil:
			attached = true
		case handshake:
			t.Fatalf("the debugger's session on %s: %v", addr, err)
		default:
			time.Sleep(200 * time.Millisecond)
		}
	}
	if !attached {
		t.Fatal("no JDWP handshake on the debug port")
	}
	var r result
	select {
	case r = <-done:
	case <-time.After(time.Minute):
		dumpHomeProcesses(t, e)
		t.Fatalf("jk test -U had not ended a minute after the debugger resumed the VM and left (dump above)")
	}
	if r.code != 0 {
		t.Fatalf("jk test -U after the debugger left: %s", r)
	}
	if !strings.Contains(r.stderr, "Debugger listening on "+addr) {
		t.Errorf("no debugger notice: %s", r)
	}
}

// TestJavaFormatStyles: jk format with jk's formatter on the pack's worker, in the manifest's style
// (palantir by default) and under --style: a check names the file a style would change, a
// rewrite leaves it formatted for that style and only that one. The formatters' jars resolve
// from Maven Central, so it needs JK_E2E_NETWORK=1.
func TestJavaFormatStyles(t *testing.T) {
	if os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skip("the formatters' jars resolve from Maven Central: set JK_E2E_NETWORK=1")
	}
	e := javaEnvWith(t, func(dir string) javatest.Stores { return javatest.Seed(t, dir, nil) })
	dir := fixture(t, "javaapp")
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build -S: %s", r)
	}
	src := filepath.Join(dir, "src/main/java/com/example/Greeter.java")
	write(t, src, "package com.example;\nimport org.apache.commons.lang3.StringUtils;\npublic class Greeter {\npublic String greet(String name) { return \"Hello, \" + StringUtils.capitalize(name) + \"!\"; }\n}\n")
	r := e.jk(dir, "-O", "jsonl", "format", "--check")
	if r.code == 0 || !strings.Contains(r.stdout, "Greeter.java") {
		t.Fatalf("jk format --check passed an unformatted file: %s", r)
	}
	if r = e.jk(dir, "format", "--style", "google"); r.code != 0 {
		t.Fatalf("jk format --style google: %s", r)
	}
	google := readFile(t, src)
	if !strings.Contains(google, "\n  public String greet") {
		t.Errorf("google style indents by two:\n%s", google)
	}
	if r = e.jk(dir, "format", "--check", "--style", "google"); r.code != 0 {
		t.Errorf("jk format --check --style google after the rewrite: %s", r)
	}
	if r = e.jk(dir, "format", "--check"); r.code == 0 {
		t.Errorf("the manifest's style (palantir) passed google's layout: %s", r)
	}
	if r = e.jk(dir, "format"); r.code != 0 {
		t.Fatalf("jk format: %s", r)
	}
	if palantir := readFile(t, src); !strings.Contains(palantir, "\n    public String greet") {
		t.Errorf("palantir style indents by four:\n%s", palantir)
	}
	if r = e.jk(dir, "format", "--style", "nonesuch"); r.code == 0 {
		t.Errorf("an unknown style was accepted: %s", r)
	}
}

// TestJavaTestSelection: jk test's selection on a Java member, end to end through jk's test
// runner: a class and a method (-S C#m), tags (-I, -E), a class no test matches (refused, never
// green), and a profile (-p) the workspace declares, with its env reaching the test JVM, and one
// it does not (refused).
func TestJavaTestSelection(t *testing.T) {
	e := javaEnvWith(t, func(dir string) javatest.Stores { return javatest.Seed(t, dir, nil) })
	dir := fixture(t, "javaapp")
	write(t, filepath.Join(dir, "src/test/java/com/example/TaggedTest.java"), `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;

class TaggedTest {
    @Test
    @Tag("slow")
    void slowOne() {}

    @Test
    void plainOne() {}

    @Test
    @Tag("profiled")
    void seesTheProfile() {
        assertEquals("yes", System.getenv("JK_SELECTION_PROFILE"));
    }
}
`)
	base := readFile(t, filepath.Join(dir, "jk.toml"))
	write(t, filepath.Join(dir, "jk.toml"), base+`
[profiles.ci]
env = { JK_SELECTION_PROFILE = "yes" }
`)
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build -S: %s", r)
	}
	ran := func(r result) []string {
		var out []string
		for _, ev := range events(t, r.stdout) {
			if ev["type"] != "test-case" {
				continue
			}
			res, _ := ev["result"].(map[string]any)
			test, _ := res["test"].(map[string]any)
			if test == nil {
				continue
			}
			c, _ := test["container"].([]any)
			name := ""
			if len(c) > 0 {
				name, _ = c[len(c)-1].(string)
			}
			cs, _ := test["case"].(string)
			out = append(out, name+"#"+strings.TrimSuffix(cs, "()"))
		}
		return out
	}
	r := e.jk(dir, "-O", "jsonl", "test", "-S", "com.example.TaggedTest#plainOne")
	if got := ran(r); r.code != 0 || len(got) != 1 || !strings.HasSuffix(got[0], "#plainOne") {
		t.Errorf("-S TaggedTest#plainOne ran %v: %s", got, r)
	}
	r = e.jk(dir, "-O", "jsonl", "test", "-S", "com.example.TaggedTest", "-I", "slow")
	if got := ran(r); r.code != 0 || len(got) != 1 || !strings.HasSuffix(got[0], "#slowOne") {
		t.Errorf("-I slow ran %v: %s", got, r)
	}
	r = e.jk(dir, "-O", "jsonl", "test", "-S", "com.example.TaggedTest", "-E", "slow", "-E", "profiled")
	if got := ran(r); r.code != 0 || len(got) != 1 || !strings.HasSuffix(got[0], "#plainOne") {
		t.Errorf("-E slow,profiled ran %v: %s", got, r)
	}
	if r = e.jk(dir, "test", "-S", "com.example.NoSuchTest"); r.code == 0 {
		t.Errorf("a class no test matches passed: %s", r)
	}
	r = e.jk(dir, "-O", "jsonl", "test", "-p", "ci", "-S", "com.example.TaggedTest", "-I", "profiled")
	if got := ran(r); r.code != 0 || len(got) != 1 {
		t.Errorf("-p ci -I profiled ran %v: %s", got, r)
	}
	if r = e.jk(dir, "test", "-p", "nonesuch"); r.code == 0 {
		t.Errorf("an undeclared profile passed: %s", r)
	}
}
