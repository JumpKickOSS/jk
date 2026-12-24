package e2e

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// Early runs against the real Java pack (docs/design/early.md): a member's main compile starts
// when the pack says its main graph is decided, while the rest of the resolve downloads, and the
// schedule takes it over only when its own plan keys it alike. Hermetic: Maven Central is a
// loopback repository (mirror-of central, Google's Maven and jk's shelf in the home's
// configuration) holding small made-up artifacts, and every job's network is checked to be
// loopback alone. It holds back the jar of a third member's main dependency until the test lets
// it go, so the test acts at a known point: after the other members' early compiles ran, before
// the resolve ends. What ran early, and what the
// schedule took over, is read from jkd's phase trace (JK_PHASES): early.ask (jkd asked a pack for
// early resolutions), early.event (the pack said a member's), early.run (its early compiles ran),
// action.early (the schedule took one over) and action.run (the schedule ran it itself). Every
// check below fails if early runs were silently wasted: a take-over is asserted by name.

// earlyMirror is the loopback repository standing in for Central.
type earlyMirror struct {
	srv *httptest.Server

	mu      sync.Mutex
	files   map[string][]byte
	held    string        // a path answered only once release is closed
	release chan struct{} // closed: the held path is answered
	fail    bool          // the held path is answered 404 once released
	asked   []string
}

func newEarlyMirror(t *testing.T) *earlyMirror {
	t.Helper()
	// An empty JDK feed (JK_PACK_JDK_FEED): the toolchain catalog asks no outside host either.
	m := &earlyMirror{files: map[string][]byte{"/jdks.json": []byte("{\n\"jdks\": [\n]\n}\n")}, release: make(chan struct{})}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		m.mu.Lock()
		m.asked = append(m.asked, q.URL.Path)
		held, release := m.held, m.release
		m.mu.Unlock()
		if held != "" && strings.TrimSuffix(strings.TrimSuffix(q.URL.Path, ".sha1"), ".sha256") == held {
			select {
			case <-release:
			case <-time.After(3 * time.Minute):
			}
		}
		m.mu.Lock()
		b, ok := m.files[q.URL.Path]
		if held != "" && m.fail && strings.HasPrefix(q.URL.Path, held) {
			ok = false
		}
		m.mu.Unlock()
		if !ok {
			http.NotFound(w, q)
			return
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(m.srv.Close)
	t.Cleanup(m.letGo)
	return m
}

// publish lays group:artifact:1.0 down as a jar of classes (each an empty public class) and a
// POM naming no dependency, each with its .sha1.
func (m *earlyMirror) publish(t *testing.T, group, artifact string, classes ...string) {
	t.Helper()
	m.publishAt(t, group, artifact, "1.0", classes...)
}

// publishAt is publish at version.
func (m *earlyMirror) publishAt(t *testing.T, group, artifact, version string, classes ...string) {
	t.Helper()
	entries := map[string][]byte{"META-INF/MANIFEST.MF": []byte("Manifest-Version: 1.0\n")}
	for _, c := range classes {
		entries[c+".class"] = classFile(c)
	}
	base := "/maven2/" + strings.ReplaceAll(group, ".", "/") + "/" + artifact + "/" + version + "/" + artifact + "-" + version
	pom := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion>
<groupId>` + group + `</groupId><artifactId>` + artifact + `</artifactId><version>` + version + `</version><packaging>jar</packaging></project>
`)
	m.mu.Lock()
	defer m.mu.Unlock()
	for name, body := range map[string][]byte{base + ".jar": zipOf(t, entries), base + ".pom": pom} {
		m.files[name] = body
		s := sha1.Sum(body)
		m.files[name+".sha1"] = []byte(hex.EncodeToString(s[:]))
	}
}

// metadata lists group:artifact's one version, 1.0, as Maven's metadata does (a resolve that asks
// for the latest version reads it).
func (m *earlyMirror) metadata(group, artifact string) {
	path := "/maven2/" + strings.ReplaceAll(group, ".", "/") + "/" + artifact + "/maven-metadata.xml"
	body := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<metadata><groupId>` + group + `</groupId><artifactId>` + artifact + `</artifactId><versioning><latest>1.0</latest><release>1.0</release><versions><version>1.0</version></versions><lastUpdated>20260101000000</lastUpdated></versioning></metadata>
`)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.files[path] = body
	s := sha1.Sum(body)
	m.files[path+".sha1"] = []byte(hex.EncodeToString(s[:]))
}

// hold holds the jar of com.fake:artifact:1.0 back from now on until letGo; fail answers it 404.
func (m *earlyMirror) hold(artifact string, fail bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.held = "/maven2/com/fake/" + artifact + "/1.0/" + artifact + "-1.0.jar"
	m.fail = fail
	m.release = make(chan struct{})
}

func (m *earlyMirror) letGo() {
	m.mu.Lock()
	defer m.mu.Unlock()
	select {
	case <-m.release:
	default:
		close(m.release)
	}
}

// phaseTrace reads jkd's phase trace from where the last read ended.
type phaseTrace struct {
	path string
	from int
}

var phaseKV = regexp.MustCompile(`(\w+)=(\S+)`)

// lines are jkd's trace lines named one of names since the last next, each "<name> k=v ...";
// next moves the start past them.
func (p *phaseTrace) since(names ...string) []string {
	b, _ := os.ReadFile(p.path)
	var out []string
	for _, l := range strings.Split(string(b[min(p.from, len(b)):]), "\n") {
		f := strings.Fields(l)
		if len(f) >= 5 && f[0] == "jkd" && slices.Contains(names, f[4]) {
			out = append(out, strings.Join(append([]string{f[4]}, f[5:]...), " "))
		}
	}
	return out
}

func (p *phaseTrace) next() {
	b, _ := os.ReadFile(p.path)
	p.from = len(b)
}

// has reports whether one of lines is name with every k=v of kv.
func has(lines []string, name string, kv ...string) bool {
	for _, l := range lines {
		f := strings.Fields(l)
		if len(f) == 0 || f[0] != name {
			continue
		}
		got := map[string]string{}
		for _, m := range phaseKV.FindAllStringSubmatch(l, -1) {
			got[m[1]] = m[2]
		}
		ok := true
		for i := 0; i+1 < len(kv); i += 2 {
			if got[kv[i]] != kv[i+1] {
				ok = false
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// count is how many of lines are name with every k=v of kv.
func count(lines []string, name string, kv ...string) int {
	n := 0
	for _, l := range lines {
		if has([]string{l}, name, kv...) {
			n++
		}
	}
	return n
}

// during runs a jk command; once jkd's trace holds name with kv (since the last next) it calls act
// and lets the mirror's held jar go, and returns the command's result and whether name was seen.
// A command that ends first (a failure) is returned at once; the held jar goes after two minutes.
func (p *phaseTrace) during(m *earlyMirror, run func() result, act func(), name string, kv ...string) (result, bool) {
	done := make(chan result, 1)
	go func() { done <- run() }()
	deadline := time.Now().Add(2 * time.Minute)
	for {
		select {
		case r := <-done:
			m.letGo()
			return r, has(p.since(name), name, kv...)
		case <-time.After(20 * time.Millisecond):
		}
		if has(p.since(name), name, kv...) {
			if act != nil {
				act()
			}
			m.letGo()
			return <-done, true
		}
		if time.Now().After(deadline) {
			m.letGo()
			return <-done, false
		}
	}
}

// loopbackOnly fails t when a job's network (its outcome) reached any host but the mirror.
func loopbackOnly(t *testing.T, stdout string) {
	t.Helper()
	o := outcomeOf(t, stdout)
	hosts, _ := o["network"].([]any)
	for _, h := range hosts {
		if hm, _ := h.(map[string]any); !strings.HasPrefix(fmt.Sprint(hm["host"]), "127.0.0.1:") {
			t.Errorf("the job reached %v: not hermetic", hm["host"])
		}
	}
}

// earlyEnvOf is a Java env whose Central, Google's Maven and jk's shelf are m (loopback; no
// JK_PACK_JAVA_OFFLINE, which would make every resolve an offline one) and whose jkd traces its
// phases; extra goes to every process (jkd's JK_EARLY).
func earlyEnvOf(t *testing.T, m *earlyMirror, extra ...string) (*env, *phaseTrace) {
	t.Helper()
	e := javaEnv(t)
	e.vars = slices.DeleteFunc(e.vars, func(kv string) bool { return strings.HasPrefix(kv, "JK_PACK_JAVA_OFFLINE=") })
	trace := &phaseTrace{path: filepath.Join(t.TempDir(), "phases.txt")}
	e.vars = append(e.vars, "JK_PHASES="+trace.path, "JK_PACK_JDK_FEED="+m.srv.URL+"/jdks.json")
	e.vars = append(e.vars, extra...)
	writeAll(t, filepath.Join(e.home, "config.toml"), "[repositories.fake-central]\nurl = \""+m.srv.URL+"/maven2/\"\nmirror-of = [\"central\", \"google\", \"jumpkick\"]\nallow-insecure = true\n")
	return e, trace
}

// earlyWorkspace writes a workspace of lib (com.fake:alpha), app (lib and com.fake:beta) and slow
// (com.fake:<gate>, the jar the mirror holds back) under dir.
func earlyWorkspace(t *testing.T, dir, gate, libBody string) {
	t.Helper()
	writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"early\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example.early\"\nversion = 25\n\n[workspace]\nmembers = [\"lib\", \"app\", \"slow\"]\n")
	writeAll(t, filepath.Join(dir, "lib", "jk.toml"), "name = \"lib\"\n\n[java.dependencies]\nalpha = \"com.fake:alpha:1.0\"\n")
	writeAll(t, filepath.Join(dir, "lib", "src/main/java/lib/Lib.java"), libSource(libBody))
	writeAll(t, filepath.Join(dir, "app", "jk.toml"), "name = \"app\"\n\n[java.dependencies]\nlib.workspace = true\nbeta = \"com.fake:beta:1.0\"\n")
	writeAll(t, filepath.Join(dir, "app", "src/main/java/app/App.java"),
		"package app;\n\npublic final class App {\n    public static String run(com.fake.Beta b) {\n        return lib.Lib.word(null) + (b != null);\n    }\n}\n")
	writeAll(t, filepath.Join(dir, "slow", "jk.toml"), slowManifest(gate))
	writeAll(t, filepath.Join(dir, "slow", "src/main/java/slow/S.java"), "package slow;\n\npublic final class S {}\n")
}

func slowManifest(gate string) string {
	return "name = \"slow\"\n\n[java.dependencies]\ngate = \"com.fake:" + gate + ":1.0\"\n"
}

func libSource(word string) string {
	return "package lib;\n\npublic final class Lib {\n    public static String word(com.fake.Alpha a) {\n        return \"" + word + "\" + (a != null);\n    }\n}\n"
}

// classHolds reports whether a compiled class named file under the workspace's output holds text.
func classHolds(t *testing.T, e *env, dir, file, text string) bool {
	t.Helper()
	found := false
	_ = filepath.WalkDir(e.out(dir), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() == file && strings.Contains(p, string(filepath.Separator)+"classes") {
			if b, _ := os.ReadFile(p); strings.Contains(string(b), text) {
				found = true
			}
		}
		return nil
	})
	return found
}

// relock makes the next build resolve in lock mode again, downloading slow's new dependency gate
// (published now; held back by the mirror when hold says so, answered 404 then when fail does).
func relock(t *testing.T, m *earlyMirror, dir, gate string, hold, fail bool) {
	t.Helper()
	m.publish(t, "com.fake", gate)
	_ = os.Remove(filepath.Join(dir, "jk-lock.toml"))
	writeAll(t, filepath.Join(dir, "slow", "jk.toml"), slowManifest(gate))
	if hold {
		m.hold(gate, fail)
	}
}

// A member's compiles start ahead of the rest of a resolve only where a build may follow it: not on main
// rows that already say this machine cannot build from the lock.
func TestJavaNoEarlyCompileOfARefusedLock(t *testing.T) {
	m := newEarlyMirror(t)
	for _, ga := range [][2]string{{"org.junit.platform", "junit-platform-launcher"}, {"org.junit.jupiter", "junit-jupiter"}} {
		m.publish(t, ga[0], ga[1])
		m.metadata(ga[0], ga[1])
	}
	e, trace := earlyEnvOf(t, m)
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	nativeModule(t, repo)
	other := "darwin-arm64"
	if hostPlatform() == other {
		other = "linux-amd64"
	}
	for _, c := range []struct {
		name, platform string
		early          int
	}{{"covered", hostPlatform(), 1}, {"refused", other, 0}} {
		dir := nativeProject(t, root, c.name, repo, "\n[java.resolve]\nlock-platforms = [\""+c.platform+"\"]\n")
		trace.next()
		r := e.jk(dir, "build", "-S")
		if n := count(trace.since("early.event"), "early.event"); (r.code == 0) != (c.early > 0) || n != c.early {
			t.Errorf("jk build of the %s project: want %d early resolutions, got %d: %s", c.name, c.early, n, r)
		}
	}
}

func TestJavaEarlyCompiles(t *testing.T) {
	m := newEarlyMirror(t)
	m.publish(t, "com.fake", "alpha", "com/fake/Alpha")
	m.publish(t, "com.fake", "beta", "com/fake/Beta")
	m.publish(t, "com.fake", "proc", "com/fake/Proc")
	m.publish(t, "com.fake", "g1")
	// What every Java member's test graph takes at its latest version: JUnit and its launcher.
	for _, ga := range [][2]string{{"org.junit.platform", "junit-platform-launcher"}, {"org.junit.jupiter", "junit-jupiter"}} {
		m.publish(t, ga[0], ga[1])
		m.metadata(ga[0], ga[1])
	}
	e, trace := earlyEnvOf(t, m)
	dir := filepath.Join(t.TempDir(), "early")
	earlyWorkspace(t, dir, "g1", "one")
	// The early marks, and action.run, which the early executor marks too: an action taken over
	// has one (its early run's), one compiled again two.
	early := []string{"early.ask", "early.event", "early.run", "action.early"}
	traced := append(slices.Clone(early), "action.run")
	build := func(e *env, dir string, args ...string) func() result {
		return func() result { return e.jk(dir, append([]string{"-O", "jsonl"}, args...)...) }
	}

	// A cold build: lib's and then app's main compiles run while slow's jar is held, and the
	// schedule takes both over (their keys equal the real plan's), running neither again.
	t.Run("taken over", func(t *testing.T) {
		m.hold("g1", false)
		trace.next()
		r, seen := trace.during(m, build(e, dir, "build", "-S"), nil, "early.run", "member", "app", "ok", "true")
		if r.code != 0 || !seen {
			t.Fatalf("jk build (app's early run seen %v): %s\n%s", seen, r, strings.Join(trace.since(traced...), "\n"))
		}
		loopbackOnly(t, r.stdout)
		got := trace.since(traced...)
		for _, member := range []string{"lib", "app"} {
			id := member + ":java:compile"
			if !has(got, "action.early", "action", id, "ok", "true") || count(got, "action.run", "action", id) != 1 {
				t.Errorf("%s was not taken over from its early run:\n%s", id, strings.Join(got, "\n"))
			}
			if st := stepStatuses(t, r.stdout)[member+" java:compile"]; st != "succeeded" {
				t.Errorf("%s: %q, want succeeded (run in this job; %v)", id, st, stepStatuses(t, r.stdout))
			}
		}
		if !has(got, "early.ask", "pack", "java", "verb", "build") {
			t.Errorf("jkd never asked for early resolutions:\n%s", strings.Join(got, "\n"))
		}
		if !classHolds(t, e, dir, "Lib.class", "one") {
			t.Error("lib's classes are not the early compile's")
		}
	})

	// A source edited after its early compile ran and before the resolve ends is compiled again:
	// the schedule keys it otherwise, and its classes are of the edit.
	t.Run("edited between", func(t *testing.T) {
		src := filepath.Join(dir, "lib", "src/main/java/lib/Lib.java")
		writeAll(t, src, libSource("two"))
		relock(t, m, dir, "g2", true, false)
		trace.next()
		r, seen := trace.during(m, build(e, dir, "build", "-S"), func() { writeAll(t, src, libSource("three")) }, "early.run", "member", "lib", "ok", "true")
		if r.code != 0 || !seen {
			t.Fatalf("jk build (lib's early run seen %v): %s", seen, r)
		}
		loopbackOnly(t, r.stdout)
		got := trace.since(traced...)
		if has(got, "action.early", "action", "lib:java:compile") || count(got, "action.run", "action", "lib:java:compile") != 2 {
			t.Errorf("lib's compile, edited after its early run, was not compiled again:\n%s", strings.Join(got, "\n"))
		}
		if !classHolds(t, e, dir, "Lib.class", "three") || classHolds(t, e, dir, "Lib.class", "two") {
			t.Error("lib's classes are not the edit's")
		}
	})

	// --offline, jk lock and the verbs that compile nothing (format, audit) ask for nothing early,
	// though each resolves in lock mode (no lock).
	for _, c := range []struct {
		name string
		args []string
	}{
		{"offline", []string{"build", "-S", "--offline"}},
		{"lock", []string{"lock"}},
		{"format", []string{"format"}},
		{"audit", []string{"audit"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			gate := "g2" // in the store: an offline resolve finds it
			if c.name != "offline" {
				gate = "g-" + c.name
			}
			relock(t, m, dir, gate, false, false)
			trace.next()
			r := build(e, dir, c.args...)()
			// The formatters' jars are not served here: jk format fails after its plan.
			if r.code != 0 && c.name != "audit" && c.name != "format" {
				t.Fatalf("jk %v: %s", c.args, r)
			}
			if got := trace.since(early...); len(got) != 0 {
				t.Errorf("jk %v ran early:\n%s", c.args, strings.Join(got, "\n"))
			}
			if c.name == "lock" || c.name == "offline" {
				if _, err := os.Stat(filepath.Join(dir, "jk-lock.toml")); err != nil {
					t.Errorf("jk %v wrote no jk-lock.toml: %v", c.args, err)
				}
			}
		})
	}

	// A member with a declared annotation processor, one with build variants and one with a build
	// plugin (jk's intellij plugin, from a fake platform in a file repository) are never run
	// early; a plain sibling in the same resolve is.
	t.Run("not early", func(t *testing.T) {
		root, err := repoRoot()
		if err != nil {
			t.Fatal(err)
		}
		withPlugin := dirExists(filepath.Join(root, "packs", "java", "plugins", "intellij"))
		ws := filepath.Join(t.TempDir(), "kinds")
		members := []string{"plain", "proc", "var"}
		if withPlugin {
			members = append(members, "plug")
		}
		writeAll(t, filepath.Join(ws, "jk.toml"), "name = \"kinds\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example.kinds\"\nversion = 25\n\n[workspace]\nmembers = [\""+strings.Join(append(slices.Clone(members), "slow"), "\", \"")+"\"]\n")
		m.publish(t, "com.fake", "g-kinds")
		writeAll(t, filepath.Join(ws, "slow", "jk.toml"), slowManifest("g-kinds"))
		writeAll(t, filepath.Join(ws, "slow", "src/main/java/slow/S.java"), "package slow;\n\npublic final class S {}\n")
		deps := "\n[java.dependencies]\nalpha = \"com.fake:alpha:1.0\"\n"
		writeAll(t, filepath.Join(ws, "plain", "jk.toml"), "name = \"plain\"\n"+deps)
		writeAll(t, filepath.Join(ws, "proc", "jk.toml"), "name = \"proc\"\n"+deps+"\n[java.processor-dependencies]\nproc = \"com.fake:proc:1.0\"\n")
		writeAll(t, filepath.Join(ws, "var", "jk.toml"), "name = \"var\"\n"+deps+"\n[java.variants.flavor.demo]\nextra-src = [\"src-demo\"]\n")
		writeAll(t, filepath.Join(ws, "var", "src-demo/v/D.java"), "package v;\n\nfinal class D {}\n")
		for _, mem := range members {
			writeAll(t, filepath.Join(ws, mem, "src/main/java", mem, "U.java"),
				"package "+mem+";\n\npublic final class U {\n    public static boolean has(com.fake.Alpha a) { return a != null; }\n}\n")
		}
		if withPlugin {
			m.publishAt(t, "junit", "junit", "4.13.2") // tools the intellij plugin pins
			m.publishAt(t, "org.hamcrest", "hamcrest-core", "1.3")
			platform := filepath.Join(t.TempDir(), "jetbrains")
			fakeIntellij(t, platform, "262.1.1", "com/intellij/fake/Thing")
			writeAll(t, filepath.Join(ws, "plug", "jk.toml"), "name = \"plug\"\n"+deps+"\n[java.intellij]\nversion = \"262.1.1\"\nlibraries = [\"platform:fake-core\"]\n\n[java.repositories.jetbrains]\nurl = \""+fileURL(platform)+"/\"\ngroups = [\"com.jetbrains.intellij.*\"]\n")
			writeAll(t, filepath.Join(ws, "plug", "src/main/resources/META-INF/plugin.xml"), "<idea-plugin><id>com.example.plug</id><name>plug</name><vendor>example</vendor></idea-plugin>\n")
		} else {
			t.Log("the Java pack was assembled without jk's intellij plugin: the build-plugin member is left out")
		}
		m.hold("g-kinds", false)
		trace.next()
		r, seen := trace.during(m, build(e, ws, "build", "-S", "--variant", "flavor=demo"), nil, "early.run", "member", "plain", "ok", "true")
		got := trace.since(traced...)
		if r.code != 0 || !seen {
			t.Errorf("jk build (plain's early run seen %v): %s\n%s", seen, r, strings.Join(got, "\n"))
		}
		loopbackOnly(t, r.stdout)
		for _, mem := range members[1:] {
			if has(got, "early.event", "member", mem) || has(got, "action.early", "action", mem+":java:compile") {
				t.Errorf("%s ran early:\n%s", mem, strings.Join(got, "\n"))
			}
		}
		if !has(got, "action.early", "action", "plain:java:compile", "ok", "true") {
			t.Errorf("plain was not taken over from its early run:\n%s", strings.Join(got, "\n"))
		}
	})

	// A resolve that fails after an early compile ran reports the resolve's error and exit status
	// as a jkd with early runs switched off does (JK_EARLY=0), and that jkd runs nothing early.
	t.Run("resolve fails", func(t *testing.T) {
		writeAll(t, filepath.Join(dir, "lib", "src/main/java/lib/Lib.java"), libSource("four")) // compiled early, not from the cache
		relock(t, m, dir, "g-gone", true, true)
		trace.next()
		on, seen := trace.during(m, build(e, dir, "build", "-S"), nil, "early.run", "member", "lib", "ok", "true")
		if !seen {
			t.Fatalf("lib's compile did not run early before the resolve failed: %s\n%s", on, strings.Join(trace.since(traced...), "\n"))
		}
		off, offTrace := earlyEnvOf(t, m, "JK_EARLY=0")
		offDir := filepath.Join(t.TempDir(), "early")
		earlyWorkspace(t, offDir, "g-gone", "four")
		offTrace.next()
		r := build(off, offDir, "build", "-S")()
		if got := offTrace.since(early...); len(got) != 0 {
			t.Errorf("JK_EARLY=0 ran early:\n%s", strings.Join(got, "\n"))
		}
		stores := regexp.MustCompile(`file://[^ ,)]*?/(m2|store)/`) // each env's seeded stores
		norm := func(s, d string, e *env) string {
			s = strings.NewReplacer(d, "<ws>", filepath.ToSlash(d), "<ws>", e.home, "<home>", e.user, "<user>").Replace(s)
			return stores.ReplaceAllString(s, "file://<stores>/$1/")
		}
		onErrs := norm(strings.Join(errorsOf(t, on.stdout), "\n"), dir, e)
		offErrs := norm(strings.Join(errorsOf(t, r.stdout), "\n"), offDir, off)
		if on.code == 0 || on.code != r.code || onErrs != offErrs || !strings.Contains(onErrs, "g-gone") {
			t.Errorf("a resolve failing after an early compile: exit %d, errors\n%s\nwith early runs off: exit %d, errors\n%s", on.code, onErrs, r.code, offErrs)
		}
		if strings.Contains(on.stdout, `"step-finished"`) {
			t.Errorf("an early compile's step was reported after the resolve failed:\n%s", tail(on.stdout, 20))
		}
		loopbackOnly(t, on.stdout)
	})
}
