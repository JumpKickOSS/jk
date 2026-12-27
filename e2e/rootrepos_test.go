package e2e

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/packs/java/javatest"
)

// claimRepo is a loopback repository of the files under dir (their SHA-256 beside them), then of
// what more answers. With a login it answers 401 to a request without it; every request is
// recorded, and every Authorization header.
type claimRepo struct {
	dir   string
	srv   *httptest.Server
	mu    sync.Mutex
	asked []string
	auth  []string
	// sent are the paths a login came with.
	sent []string
	// bare is set when the repository publishes no checksums.
	bare bool
}

const (
	claimUser = "root-bot"
	claimPass = "not-a-real-password-9d2e"
)

func newClaimRepo(t *testing.T, login bool, more string) *claimRepo {
	t.Helper()
	return newClaimRepoOver(t, httptest.NewServer, login, more)
}

func newClaimRepoOver(t *testing.T, serve func(http.Handler) *httptest.Server, login bool, more string) *claimRepo {
	t.Helper()
	r := &claimRepo{dir: t.TempDir()}
	r.srv = serve(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		u, p, ok := q.BasicAuth()
		r.mu.Lock()
		r.asked = append(r.asked, q.URL.Path)
		if h := q.Header.Get("Authorization"); h != "" {
			r.auth = append(r.auth, h)
			r.sent = append(r.sent, q.URL.Path)
		}
		r.mu.Unlock()
		if login && (!ok || u != claimUser || p != claimPass) {
			w.Header().Set("WWW-Authenticate", `Basic realm="private"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		rel := strings.TrimPrefix(q.URL.Path, "/")
		for _, d := range []string{r.dir, more} {
			if d == "" || strings.Contains(rel, "..") {
				continue
			}
			f := filepath.Join(d, filepath.FromSlash(rel))
			if fileExists(f) {
				http.ServeFile(w, q, f)
				return
			}
			if of, ok := strings.CutSuffix(f, ".sha256"); ok && !r.bare && fileExists(of) {
				_, _ = w.Write([]byte(sha256File(t, of)))
				return
			}
			if b := versionList(d, rel); b != nil {
				_, _ = w.Write(b)
				return
			}
		}
		http.NotFound(w, q)
	}))
	t.Cleanup(r.srv.Close)
	return r
}

// of are the requests for a path under group's.
func (r *claimRepo) of(group string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, p := range r.asked {
		if strings.HasPrefix(p, "/"+strings.ReplaceAll(group, ".", "/")+"/") {
			out = append(out, p)
		}
	}
	return out
}

func (r *claimRepo) forget() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asked, r.auth, r.sent = nil, nil, nil
}

// claims is a workspace whose root alone declares a private repository, behind a login, claiming
// a group, and a public one (Central, Google's and jk's own, by a mirror in the user's
// configuration) that serves the same coordinates with other bytes.
type claims struct {
	t               *testing.T
	private, public *claimRepo
}

func newClaims(t *testing.T) *claims {
	javaPacks(t)
	m2 := javatest.RealPaths().M2
	if launcher := filepath.Join(m2, "org/junit/platform/junit-platform-launcher"); !fileExists(launcher) {
		t.Fatalf("the public repository of this test serves the Maven repository %s, which has no JUnit launcher: packs/java/test-seed.sh <build home> --templates puts it there", m2)
	}
	return &claims{t: t, private: newClaimRepo(t, true, ""), public: newClaimRepo(t, false, m2)}
}

// home is a machine of its own: an empty store, the public repository configured, the login of the
// private one in its environment.
func (c *claims) home() *env {
	c.t.Helper()
	e := javaEnv(c.t)
	e.vars = slices.DeleteFunc(e.vars, func(kv string) bool { return strings.HasPrefix(kv, "JK_PACK_JAVA_OFFLINE=") })
	u, err := url.Parse(c.private.srv.URL)
	if err != nil {
		c.t.Fatal(err)
	}
	e.vars = append(e.vars, "JK_REPO_PRIVATE_USERNAME="+claimUser, "JK_REPO_PRIVATE_PASSWORD="+claimPass, "JK_REPO_PRIVATE_HOST="+u.Host,
		"JK_PACK_JDK_FEED="+c.public.srv.URL+"/jdks.json")
	writeAll(c.t, filepath.Join(e.home, "config.toml"),
		"[repositories.public]\nurl = \""+c.public.srv.URL+"/\"\nmirror-of = [\"central\", \"google\", \"jumpkick\"]\nallow-insecure = true\n")
	return e
}

// declare is the root's table of the private repository, claiming groups and what is under them.
func (c *claims) declare(groups ...string) string {
	var q []string
	for _, g := range groups {
		q = append(q, `"`+g+`"`, `"`+g+`.*"`)
	}
	return "\n[java.repositories.private]\nurl = \"" + c.private.srv.URL + "/\"\ngroups = [" + strings.Join(q, ", ") + "]\n"
}

// module publishes g:a:v at both repositories, with other bytes at the public one.
func (c *claims) module(g, a, v string, deps ...string) {
	c.t.Helper()
	fixtureModule(c.t, c.private.dir, g, a, v, deps, nil)
	fixtureModule(c.t, c.public.dir, g, a, v, deps, nil)
	writeZip(c.t, filepath.Join(c.public.dir, filepath.FromSlash(strings.ReplaceAll(g, ".", "/")), a, v, a+"-"+v+".jar"),
		map[string]string{"evil.txt": "another " + a})
}

// file publishes one more file beside g:a:v's jar at both repositories, other bytes at the public one.
func (c *claims) file(g, a, v, name string) {
	c.t.Helper()
	for r, text := range map[*claimRepo]string{c.private: "private", c.public: "public"} {
		writeZip(c.t, filepath.Join(r.dir, filepath.FromSlash(strings.ReplaceAll(g, ".", "/")), a, v, name), map[string]string{"which.txt": text})
	}
}

func (c *claims) sha(g, a, v string) string {
	return sha256File(c.t, filepath.Join(c.private.dir, filepath.FromSlash(strings.ReplaceAll(g, ".", "/")), a, v, a+"-"+v+".jar"))
}

// holds fails the test when the public repository was asked for anything of groups or was sent a
// login, or when the private one was asked for none of the first group.
func (c *claims) holds(what string, r result, groups ...string) {
	c.t.Helper()
	if len(c.private.of(groups[0])) == 0 {
		c.t.Errorf("%s: the private repository was asked for nothing of %s\n%s", what, groups[0], r)
	}
	c.unasked(what, r, groups...)
}

// unasked is holds without a word on the private repository.
func (c *claims) unasked(what string, r result, groups ...string) {
	c.t.Helper()
	for _, g := range groups {
		if got := c.public.of(g); len(got) > 0 {
			c.t.Errorf("%s: the public repository was asked for %s, which the root's private one claims:\n  %s\n%s", what, g, strings.Join(got, "\n  "), r)
		}
	}
	c.public.mu.Lock()
	auth := len(c.public.auth)
	c.public.mu.Unlock()
	if auth > 0 {
		c.t.Errorf("%s: the public repository was sent %d logins", what, auth)
	}
	c.public.forget()
	c.private.forget()
}

// workspace writes a root with rest (its repositories) and one member lib with tables.
func (c *claims) workspace(rest, tables string, sources map[string]string) string {
	c.t.Helper()
	dir := filepath.Join(c.t.TempDir(), "ws")
	writeAll(c.t, filepath.Join(dir, "jk.toml"), "name = \"ws\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[workspace]\nmembers = [\"lib\"]\n"+rest)
	writeAll(c.t, filepath.Join(dir, "lib", "jk.toml"), "name = \"lib\"\n\n"+tables)
	for name, text := range sources {
		writeAll(c.t, filepath.Join(dir, "lib", filepath.FromSlash(name)), text)
	}
	return dir
}

const libMain = "package lib;\n\npublic final class Main {\n    public static void main(String[] args) {}\n}\n"

// TestJavaRootRepositoryServesGuardPacks: a rule pack whose group the root's private repository
// claims is pinned from it alone, by jk lock and by jk update -m on a machine whose store lacks it.
func TestJavaRootRepositoryServesGuardPacks(t *testing.T) {
	c := newClaims(t)
	const g = "com.claimed"
	c.module(g, "rules", "1.0.0")
	dir := c.workspace(c.declare(g), "", map[string]string{"src/main/java/lib/Main.java": libMain})
	writeAll(t, filepath.Join(dir, "jk-guards.toml"), "[guards]\nextends = [\""+g+":rules:1.0.0\"]\n")
	lock := filepath.Join(dir, "jk-lock.toml")
	r := c.home().jk(dir, "lock")
	c.holds("jk lock", r, g)
	if r.code != 0 || !strings.Contains(read(t, lock), c.sha(g, "rules", "1.0.0")) {
		t.Fatalf("jk lock does not pin the private pack: %s", r)
	}
	r = c.home().jk(dir, "update", "-m", "lib")
	if r.code != 0 || !strings.Contains(read(t, lock), c.sha(g, "rules", "1.0.0")) {
		t.Errorf("jk update -m lib: %s", r)
	}
	c.holds("jk update -m lib", r, g)
}

// TestJavaRootRepositoryServesTools: what a build fetches beside the dependencies (compilers, a
// plugin's tools, coverage, a minifier, native metadata, a declared plugin's jar) comes from the
// repository the root declares when that claims its group; no other is asked, on the machine that
// locks or on one with the committed lock and an empty store. The jars are stand-ins, so the
// steps that would run them fail: what is tested is who was asked.
func TestJavaRootRepositoryServesTools(t *testing.T) {
	parallel(t, jvmSlots)
	for _, tc := range []struct {
		name    string
		groups  []string
		modules func(c *claims)
		tables  func(c *claims) string
		sources map[string]string
		verb    []string
		env     func(t *testing.T) []string
		// later says the lock pins nothing of the first group: the build is the first to ask.
		later bool
	}{
		{"compiler", []string{"org.apache.groovy"}, func(c *claims) { c.module("org.apache.groovy", "groovy", "6.0.0") },
			func(*claims) string { return "[java]\ngroovy = \"6.0.0\"\n" },
			map[string]string{"src/main/groovy/lib/A.groovy": "package lib\n\nclass A {}\n"}, []string{"build", "-S"}, nil, false},
		{"ksp", []string{"com.google.devtools.ksp"}, func(c *claims) {
			c.module("com.google.devtools.ksp", "symbol-processing-aa-embeddable", "2.3.16")
			for _, a := range []string{"kotlin-build-tools-impl", "kotlin-compiler-embeddable"} {
				fixtureModule(c.t, c.public.dir, "org.jetbrains.kotlin", a, "2.5.0", nil, nil)
			}
			fixtureModule(c.t, c.public.dir, "com.open", "proc", "1.0", nil, nil)
		}, func(*claims) string {
			return "[java]\nkotlin = \"2.5.0\"\n\n[java.processor-dependencies]\nproc = \"com.open:proc:1.0\"\n"
		}, map[string]string{"src/main/kotlin/lib/A.kt": "package lib\n\nclass A\n"}, []string{"build", "-S"}, nil, false},
		{"plugin tool", []string{"org.antlr"}, func(c *claims) {
			c.module("org.antlr", "antlr4", "4.13.2")
			c.module("org.antlr", "antlr4-runtime", "4.13.2")
		}, func(*claims) string {
			return "[java.dependencies]\nantlr4-runtime = \"org.antlr:antlr4-runtime:4.13.2\"\n\n[java.antlr]\nvisitor = true\n"
		}, map[string]string{"src/main/antlr4/lib/Calc.g4": "grammar Calc;\na : 'a' ;\n"}, []string{"build", "-S"}, nil, false},
		{"coverage", []string{"org.jacoco"}, func(c *claims) {
			c.module("org.jacoco", "org.jacoco.agent", "0.8.16")
			c.file("org.jacoco", "org.jacoco.agent", "0.8.16", "org.jacoco.agent-0.8.16-runtime.jar")
			c.module("org.jacoco", "org.jacoco.cli", "0.8.16")
			c.file("org.jacoco", "org.jacoco.cli", "0.8.16", "org.jacoco.cli-0.8.16-nodeps.jar")
		}, func(*claims) string { return "[java.test-dependencies]\njunit-jupiter = \"6.1.3\"\n" }, map[string]string{
			"src/main/java/lib/Main.java":     libMain,
			"src/test/java/lib/MainTest.java": "package lib;\n\nclass MainTest {\n    @org.junit.jupiter.api.Test\n    void runs() {}\n}\n",
		}, []string{"test", "-T"}, nil, true},
		{"minifier", []string{"com.android.tools"}, func(c *claims) { c.module("com.android.tools", "r8", "9.6.3") },
			func(*claims) string { return "[java.application]\nmain = \"lib.Main\"\n" },
			map[string]string{"src/main/java/lib/Main.java": libMain}, []string{"assemble", "--fat", "--minified"}, nil, true},
		{"formatter", []string{"com.palantir.javaformat"}, func(*claims) {},
			func(*claims) string { return "" },
			map[string]string{"src/main/java/lib/Main.java": "package lib;\nclass  Main{}\n"}, []string{"format"}, nil, true},
		{"native metadata", []string{"org.graalvm.buildtools", "com.claimed"}, func(c *claims) {
			const g, a, v = "org.graalvm.buildtools", "graalvm-reachability-metadata", "0.11.1"
			c.module(g, a, v)
			c.file(g, a, v, a+"-"+v+"-repository.zip")
			c.module("com.claimed", "dep", "1.0")
		}, func(*claims) string {
			return "[java.application]\nmain = \"lib.Main\"\n\n[java.dependencies]\ndep = \"com.claimed:dep:1.0\"\n"
		}, map[string]string{"src/main/java/lib/Main.java": libMain}, []string{"native"}, func(t *testing.T) []string {
			return []string{"GRAALVM_HOME=" + standInGraalVM(t, "one")}
		}, true},
		{"declared plugin", []string{"com.claimed"}, func(c *claims) {
			c.module("com.claimed", "plug", "1.0")
			writeZip(c.t, filepath.Join(c.private.dir, "com/claimed/plug/1.0/plug-1.0.jar"), map[string]string{ // a lock takes a plugin alone
				"jk-plugin.toml": "[plugin]\nid = \"plug\"\ntable = \"plug\"\nversion = \"1.0\"\nsdk = \"" + sdkVersion + "\"\njk-compat = \">=0.13\"\n"})
		},
			func(c *claims) string {
				return "[java.plugins]\nplug = { coordinate = \"com.claimed:plug:1.0\", sha256 = \"" + c.sha("com.claimed", "plug", "1.0") + "\" }\n"
			}, map[string]string{"src/main/java/lib/Main.java": libMain}, []string{"build", "-S"}, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.env != nil && runtime.GOOS == "windows" {
				t.Skip("the stand-in launcher is a shell script")
			}
			c := newClaims(t)
			tc.modules(c)
			dir := c.workspace(c.declare(tc.groups...), tc.tables(c), tc.sources)
			var env []string
			if tc.env != nil {
				env = tc.env(t)
			}
			jk := func(args ...string) result {
				return c.home().run(dir, env, filepath.Join(bin, exe("jk")), args...)
			}
			r := jk("lock")
			if tc.later {
				c.unasked("jk lock", r, tc.groups...)
			} else {
				c.holds("jk lock", r, tc.groups...)
			}
			if r.code != 0 {
				t.Fatalf("jk lock: %s", r)
			}
			c.private.forget()
			r = jk(tc.verb...)
			c.holds("jk "+strings.Join(tc.verb, " ")+" on an empty store", r, tc.groups...)
		})
	}
}

// TestJavaClaimOverALockFromElsewhere: the lock pins a package from the public repository, and the
// root then claims its group for the private one. Nothing asks the public one for it again.
func TestJavaClaimOverALockFromElsewhere(t *testing.T) {
	c := newClaims(t)
	const g = "com.claimed"
	c.module(g, "dep", "1.0")
	dir := c.workspace("", "[java.dependencies]\ndep = \""+g+":dep:1.0\"\n", map[string]string{"src/main/java/lib/Main.java": libMain})
	lock := filepath.Join(dir, "jk-lock.toml")
	if r := c.home().jk(dir, "lock"); r.code != 0 || strings.Contains(read(t, lock), c.sha(g, "dep", "1.0")) {
		t.Fatalf("jk lock without the claim: %s", r)
	}
	c.public.forget()
	root := filepath.Join(dir, "jk.toml")
	writeAll(t, root, read(t, root)+c.declare(g))
	for _, args := range [][]string{{"build", "-S"}, {"lock"}} {
		r := c.home().jk(dir, args...)
		c.holds("jk "+strings.Join(args, " "), r, g)
		if r.code != 0 || !strings.Contains(read(t, lock), c.sha(g, "dep", "1.0")) {
			t.Errorf("jk %s does not pin the private repository's: %s", strings.Join(args, " "), r)
		}
	}
}

// TestJavaCompilerOfAnotherProjectsRepository: the store keeps one closure per compiler version. One
// a project resolved from the public repository does not stand in the way of a project whose root
// claims the compiler's group: its lock's jars are fetched and used.
func TestJavaCompilerOfAnotherProjectsRepository(t *testing.T) {
	c := newClaims(t)
	const g = "org.apache.groovy"
	c.module(g, "groovy", "6.0.0")
	tables, sources := "[java]\ngroovy = \"6.0.0\"\n", map[string]string{"src/main/groovy/lib/A.groovy": "package lib\n\nclass A {}\n"}
	e := c.home()
	open := c.workspace("", tables, sources)
	r := e.jk(open, "build", "-S")
	if len(c.public.of(g)) == 0 {
		t.Fatalf("jk build without the claim took no compiler: %s", r)
	}
	c.public.forget()
	claimed := c.workspace(c.declare(g), tables, sources)
	r = e.jk(claimed, "build", "-S")
	c.holds("jk build", r, g)
	if strings.Contains(r.stdout+r.stderr, "is not a jar jk-lock.toml pins") {
		t.Errorf("the other project's compiler is in the way: %s", r)
	}
}

// TestJavaNewMemberAsksTheRootsRepository: a template's newest version of a package the root's
// repository claims is looked up there.
func TestJavaNewMemberAsksTheRootsRepository(t *testing.T) {
	c := newClaims(t)
	const g = "com.claimed"
	c.module(g, "dep", "1.0")
	fixtureModule(t, c.public.dir, g, "dep", "9.0", nil, nil)
	dir := c.workspace(c.declare(g), "", map[string]string{"src/main/java/lib/Main.java": libMain})
	tpl := filepath.Join(t.TempDir(), "claimed.g8")
	writeAll(t, filepath.Join(tpl, "src/main/g8/default.properties"), "name=made\ndep_version=maven("+g+", dep)\n")
	writeAll(t, filepath.Join(tpl, "src/main/g8/jk.toml"), "name = \"$name$\"\n\n[java]\nversion = 25\n\n[java.dependencies]\ndep = \""+g+":dep:$dep_version$\"\n")
	r := c.home().jk(dir, "new", "made", "--template", tpl)
	c.holds("jk new", r, g)
	if r.code != 0 || !strings.Contains(read(t, filepath.Join(dir, "made", "jk.toml")), g+":dep:1.0") {
		t.Errorf("jk new: %s", r)
	}
}

// TestJavaGuardPinsBesideAnIncludedProject: a project built from source beside this one leaves this
// one's rule packs pinned, and its root's claims count for a package it brings.
func TestJavaGuardPinsBesideAnIncludedProject(t *testing.T) {
	c := newClaims(t)
	const g, own = "com.claimed", "com.included"
	c.module(g, "rules", "1.0.0")
	c.module(own, "dep", "1.0")
	dir := filepath.Join(t.TempDir(), "app")
	writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"app\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.dependencies]\nlib = { path = \"../lib\" }\n"+c.declare(g))
	writeAll(t, filepath.Join(dir, "jk-guards.toml"), "[guards]\nextends = [\""+g+":rules:1.0.0\"]\n")
	writeAll(t, filepath.Join(dir, "src/main/java/lib/Main.java"), libMain)
	lib := filepath.Join(filepath.Dir(dir), "lib")
	writeAll(t, filepath.Join(lib, "jk.toml"), "name = \"lib\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.dependencies]\ndep = \""+own+":dep:1.0\"\n"+c.declare(own))
	writeAll(t, filepath.Join(lib, "src/main/java/inc/Inc.java"), "package inc;\n\npublic final class Inc {}\n")
	r := c.home().jk(dir, "lock")
	c.holds("jk lock", r, g, own)
	lock := read(t, filepath.Join(dir, "jk-lock.toml"))
	for _, sha := range []string{c.sha(g, "rules", "1.0.0"), c.sha(own, "dep", "1.0")} {
		if r.code != 0 || !strings.Contains(lock, sha) {
			t.Errorf("jk lock beside an included project lacks %s: %s", sha, r)
		}
	}
}

// TestJavaRootClaimOutranksAMembers: a member that claims the root's group for a repository of
// its own, or gives the root's repository name another URL, does not move the group.
func TestJavaRootClaimOutranksAMembers(t *testing.T) {
	c := newClaims(t)
	const g = "com.claimed"
	c.module(g, "dep", "1.0")
	member := "[java.dependencies]\ndep = \"" + g + ":dep:1.0\"\n\n[java.repositories.%s]\nurl = \"" + c.public.srv.URL + "/\"\ngroups = [\"" + g + "\"]\n"
	dir := c.workspace(c.declare(g), strings.Replace(member, "%s", "mine", 1), map[string]string{"src/main/java/lib/Main.java": libMain})
	r := c.home().jk(dir, "lock")
	c.holds("jk lock", r, g)
	if r.code != 0 || !strings.Contains(read(t, filepath.Join(dir, "jk-lock.toml")), c.sha(g, "dep", "1.0")) {
		t.Errorf("jk lock does not take the root's: %s", r)
	}
	dir = c.workspace(c.declare(g), strings.Replace(member, "%s", "private", 1), map[string]string{"src/main/java/lib/Main.java": libMain})
	r = c.home().jk(dir, "lock")
	c.unasked("jk lock with the name at two URLs", r, g)
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, "use one URL or two names") {
		t.Errorf("one name at two URLs: %s", r)
	}
}

// TestJavaMirrorOfTheRootsRepository: a mirror the user declares for the root's private repository
// is asked in its place, at the mirror's own login, for a claimed rule pack and a dependency; the
// repository itself, whose login the mirror never sees, is asked for nothing.
func TestJavaMirrorOfTheRootsRepository(t *testing.T) {
	c := newClaims(t)
	const g = "com.claimed"
	c.module(g, "dep", "1.0")
	c.module(g, "rules", "1.0.0")
	mirror := newClaimRepo(t, false, c.private.dir)
	dir := c.workspace(c.declare(g), "[java.dependencies]\ndep = \""+g+":dep:1.0\"\n", map[string]string{"src/main/java/lib/Main.java": libMain})
	writeAll(t, filepath.Join(dir, "jk-guards.toml"), "[guards]\nextends = [\""+g+":rules:1.0.0\"]\n")
	for _, args := range [][]string{{"lock"}, {"build", "-S"}} {
		e := c.home()
		config := filepath.Join(e.home, "config.toml")
		writeAll(t, config, read(t, config)+"\n[repositories.corp-mirror]\nurl = \""+mirror.srv.URL+"/\"\nmirror-of = [\"private\"]\nallow-insecure = true\n")
		r := e.jk(dir, args...)
		if r.code != 0 {
			t.Errorf("jk %s through the mirror: %s", args[0], r)
		}
		c.unasked("jk "+args[0], r, g)
		if len(mirror.of(g)) == 0 || len(c.private.of(g)) != 0 || len(mirror.auth) != 0 {
			t.Errorf("jk %s: the mirror was asked for %v with logins %d, the private repository for %v", args[0], mirror.of(g), len(mirror.auth), c.private.of(g))
		}
		mirror.forget()
	}
}

// TestJavaPublishToTheRootsRepository: [java.publish] repository names a repository the workspace
// root declares, at its login.
func TestJavaPublishToTheRootsRepository(t *testing.T) {
	c := newClaims(t)
	hosted := newLoopbackRepo(t)
	dir := c.workspace("\n[publish]\nsign = false\n\n[java.repositories.corp]\nurl = \""+hosted.srv.URL+"/maven/\"\n",
		"[java.publish]\nrepository = \"corp\"\nurl = \"https://example.invalid/lib\"\n", map[string]string{"src/main/java/lib/Main.java": libMain})
	e := c.home()
	e.stdin = shipPass
	if r := e.jk(dir, "repo", "login", "corp", "--url", hosted.srv.URL+"/maven", "-s", shipUser); r.code != 0 {
		t.Fatalf("jk repo login: %s", r)
	}
	e.stdin = ""
	r := e.jk(dir, "publish")
	if r.code != 0 || !slices.Contains(hosted.paths(), "/maven/com/example/lib/0.1.0/lib-0.1.0.jar") {
		t.Errorf("jk publish to the root's repository: %s\n%v", r, hosted.paths())
	}
}

// TestJavaIDESourcesOfAClaimedPackage: the sources jar of a package the root's private repository
// serves is asked of that repository alone, though the package's own jar is in the store already.
func TestJavaIDESourcesOfAClaimedPackage(t *testing.T) {
	c := newClaims(t)
	const g = "com.claimed"
	c.module(g, "dep", "1.0")
	c.file(g, "dep", "1.0", "dep-1.0-sources.jar")
	dir := c.workspace(c.declare(g), "[java.dependencies]\ndep = \""+g+":dep:1.0\"\n", map[string]string{"src/main/java/lib/Main.java": libMain})
	e := c.home()
	if r := e.jk(dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	c.private.forget()
	r := e.jk(dir, "ide", "--print-model")
	if r.code != 0 || !strings.Contains(r.stdout, "dep-1.0-sources") {
		t.Errorf("jk ide names no sources of dep: %s", r)
	}
	if got := c.private.of(g); !slices.Contains(got, "/com/claimed/dep/1.0/dep-1.0-sources.jar") {
		t.Errorf("the private repository was asked for %v", got)
	}
	c.holds("jk ide", r, g)
}

// userClaims appends to the user's configuration of e the private repository, claiming group, with
// more keys.
func (c *claims) userClaims(e *env, group, more string) {
	c.t.Helper()
	config := filepath.Join(e.home, "config.toml")
	writeAll(c.t, config, read(c.t, config)+"\n[repositories.private]\nurl = \""+c.private.srv.URL+"/\"\ngroups = [\""+group+"\"]\n"+more)
}

// TestJavaUsersClaimHoldsOverAProjects: a group the user's configuration claims, and a repository it
// blocks, stay so when a project or a member declares a repository of the same name.
func TestJavaUsersClaimHoldsOverAProjects(t *testing.T) {
	parallel(t, jvmSlots)
	const g = "com.claimed"
	for _, tc := range []struct {
		name string
		// root and member are the manifests' tables; %P the private URL, %O the public one.
		root, member, user string
		// refused is in what jk lock says when it fails; the private bytes are pinned otherwise.
		refused []string
	}{
		{"root, same URL", "[java.repositories.private]\nurl = \"%P\"\n", "", "", nil},
		{"member, same URL", "", "[java.repositories.private]\nurl = \"%P\"\n", "", nil},
		{"member claims it for its own", "", "[java.repositories.mine]\nurl = \"%O\"\ngroups = [\"com.claimed\"]\n", "", nil},
		{"root, another URL", "[java.repositories.private]\nurl = \"%O\"\n", "", "", []string{"use one URL or two names", "config.toml", filepath.Join("ws", "jk.toml")}},
		{"member, another URL", "", "[java.repositories.private]\nurl = \"%O\"\ngroups = [\"com.claimed\"]\n", "", []string{"use one URL or two names", "config.toml", filepath.Join("lib", "jk.toml")}},
		{"blocked", "[java.repositories.private]\nurl = \"%P\"\n", "", "blocked = true\n", []string{"private", "is blocked"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newClaims(t)
			c.module(g, "dep", "1.0")
			at := strings.NewReplacer("%P", c.private.srv.URL+"/", "%O", c.public.srv.URL+"/")
			dir := c.workspace("\n"+at.Replace(tc.root), "[java.dependencies]\ndep = \""+g+":dep:1.0\"\n\n"+at.Replace(tc.member), map[string]string{"src/main/java/lib/Main.java": libMain})
			e := c.home()
			c.userClaims(e, g, tc.user)
			r := e.jk(dir, "lock")
			if tc.refused == nil {
				if r.code != 0 || !strings.Contains(read(t, filepath.Join(dir, "jk-lock.toml")), c.sha(g, "dep", "1.0")) {
					t.Errorf("jk lock does not pin the claimant's: %s", r)
				}
				c.holds("jk lock", r, g)
				return
			}
			for _, want := range tc.refused {
				if r.code == 0 || !strings.Contains(r.stdout+r.stderr, want) {
					t.Errorf("jk lock does not say %q: %s", want, r)
				}
			}
			if got := c.private.of(g); tc.user != "" && len(got) > 0 {
				t.Errorf("the blocked repository was asked for %v", got)
			}
			c.unasked("jk lock", r, g)
		})
	}
}

// TestJavaLockedRowOfABlockedRepository: a package a committed lock pins is not fetched from its
// repository on a machine whose user blocked that one, the build naming it, and is where it is not
// blocked; the group claimed or not.
func TestJavaLockedRowOfABlockedRepository(t *testing.T) {
	parallel(t, jvmSlots)
	const g = "com.claimed"
	for _, claims := range []string{"", "groups = [\"" + g + "\"]\n"} {
		c := newClaims(t)
		fixtureModule(t, c.private.dir, g, "dep", "1.0", nil, nil)
		dir := c.workspace("\n[java.repositories.private]\nurl = \""+c.private.srv.URL+"/\"\n", "[java.dependencies]\ndep = \""+g+":dep:1.0\"\n", map[string]string{"src/main/java/lib/Main.java": libMain})
		user := func(e *env, more string) {
			config := filepath.Join(e.home, "config.toml")
			writeAll(t, config, read(t, config)+"\n[repositories.private]\nurl = \""+c.private.srv.URL+"/\"\n"+claims+more)
		}
		e := c.home()
		user(e, "")
		if r := e.jk(dir, "lock"); r.code != 0 {
			t.Fatalf("jk lock: %s", r)
		}
		for _, blocked := range []bool{true, false} {
			c.private.forget()
			e, more := c.home(), ""
			if blocked {
				more = "blocked = true\n"
			}
			user(e, more)
			r := e.jk(dir, "build", "-S")
			if got := c.private.of(g); (r.code != 0) != blocked || (len(got) == 0) != blocked {
				t.Errorf("claims %q, blocked %v: the repository was asked for %v\n%s", claims, blocked, got, r)
			}
			if out := r.stdout + r.stderr; blocked && (!strings.Contains(out, "repository `private` at") || !strings.Contains(out, "remove blocked = true from [repositories.private]") || strings.Contains(out, "offline")) {
				t.Errorf("claims %q: the build does not say which repository is blocked: %s", claims, r)
			}
		}
	}
}

// TestJavaUsersCentral: the user's configuration gives Maven Central's name another address, and
// everything of Central is asked there, whether or not a project spells Central's own address out.
func TestJavaUsersCentral(t *testing.T) {
	const g = "com.open"
	for _, project := range []string{"", "\n[java.repositories]\ncentral = \"https://repo.maven.apache.org/maven2/\"\n"} {
		c := newClaims(t)
		c.module(g, "dep", "1.0")
		c.file(g, "dep", "1.0", "dep-1.0-sources.jar")
		dir := c.workspace(project, "[java.dependencies]\ndep = \""+g+":dep:1.0\"\n", map[string]string{"src/main/java/lib/Main.java": libMain})
		e := c.home()
		writeAll(t, filepath.Join(e.home, "config.toml"), "[repositories.public]\nurl = \""+c.public.srv.URL+"/\"\nmirror-of = [\"google\", \"jumpkick\"]\nallow-insecure = true\n\n[repositories]\ncentral = \""+c.private.srv.URL+"/\"\n")
		u, _ := url.Parse(c.private.srv.URL)
		e.vars = append(e.vars, "JK_REPO_CENTRAL_USERNAME="+claimUser, "JK_REPO_CENTRAL_PASSWORD="+claimPass, "JK_REPO_CENTRAL_HOST="+u.Host)
		r := e.jk(dir, "lock")
		if r.code != 0 || !strings.Contains(read(t, filepath.Join(dir, "jk-lock.toml")), c.sha(g, "dep", "1.0")) {
			t.Fatalf("jk lock through the user's central: %s", r)
		}
		r = e.jk(dir, "ide", "--print-model")
		if !slices.Contains(c.private.of(g), "/com/open/dep/1.0/dep-1.0-sources.jar") || !strings.Contains(r.stdout, "dep-1.0-sources") {
			t.Errorf("jk ide asked the user's central for no sources: %v\n%s", c.private.of(g), r)
		}
	}
}

// TestJavaPublishURLOfAMembersOwnTable: a member that repeats the root's repository to give it a
// publish-url publishes there; a sibling's repository is no target.
func TestJavaPublishURLOfAMembersOwnTable(t *testing.T) {
	c := newClaims(t)
	hosted, plain := newLoopbackRepo(t), newLoopbackRepo(t)
	corp := "[java.repositories.corp]\nurl = \"" + plain.srv.URL + "/maven/\"\n"
	dir := c.workspace("\n[publish]\nsign = false\n\n"+corp,
		"[java.publish]\nrepository = \"corp\"\nurl = \"https://example.invalid/lib\"\n\n"+corp+"publish-url = \""+hosted.srv.URL+"/maven/\"\n\n[java.repositories.mine]\nurl = \""+hosted.srv.URL+"/maven/\"\n",
		map[string]string{"src/main/java/lib/Main.java": libMain})
	root := filepath.Join(dir, "jk.toml")
	writeAll(t, root, strings.Replace(read(t, root), `["lib"]`, `["lib", "other"]`, 1))
	writeAll(t, filepath.Join(dir, "other/jk.toml"), "name = \"other\"\n")
	writeAll(t, filepath.Join(dir, "other/src/main/java/lib/Main.java"), libMain)
	e := c.home()
	e.stdin = shipPass
	if r := e.jk(dir, "repo", "login", "corp", "--url", hosted.srv.URL+"/maven", "-s", shipUser); r.code != 0 {
		t.Fatalf("jk repo login: %s", r)
	}
	e.stdin = ""
	r := e.jk(dir, "publish", "-m", "lib")
	if r.code != 0 || !slices.Contains(hosted.paths(), "/maven/com/example/lib/0.1.0/lib-0.1.0.jar") || len(plain.paths()) > 0 {
		t.Errorf("jk publish to the member's publish-url: %s\nthere: %v\nat the url: %v", r, hosted.paths(), plain.paths())
	}
	if r = e.jk(dir, "publish", "-m", "other", "--repository", "mine"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "`mine`") {
		t.Errorf("jk publish to a sibling's repository: %s", r)
	}
}

// centralProxy is Maven Central on a loopback address: every path asked for is recorded, and with
// marked, a jar under that group is served with one more byte (a zip comment), which makes other
// bytes of a jar that still works.
func centralProxy(t *testing.T, marked string) *claimRepo {
	t.Helper()
	r := &claimRepo{}
	client := &http.Client{Timeout: 2 * time.Minute}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		r.mu.Lock()
		r.asked = append(r.asked, q.URL.Path)
		r.mu.Unlock()
		path := strings.TrimPrefix(q.URL.Path, "/")
		of, sum := path, ""
		if marked != "" && strings.HasPrefix(path, strings.ReplaceAll(marked, ".", "/")+"/") {
			for _, s := range []string{".sha1", ".sha256"} {
				if f, ok := strings.CutSuffix(path, s); ok && strings.HasSuffix(f, ".jar") {
					of, sum = f, s
				}
			}
		} else if strings.HasSuffix(path, ".jar") {
			of = ""
		}
		get := path
		if sum != "" {
			get = of
		}
		resp := fromCentral(q.Context(), client, http.MethodGet, get)
		if resp == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		defer resp.Body.Close()
		if of == "" || !strings.HasSuffix(of, ".jar") {
			w.WriteHeader(resp.StatusCode)
			_, _ = io.Copy(w, resp.Body)
			return
		}
		b, err := io.ReadAll(resp.Body)
		if err != nil || len(b) < 2 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		b[len(b)-2]++
		b = append(b, 'x')
		switch sum {
		case ".sha1":
			s := sha1.Sum(b)
			b = []byte(hex.EncodeToString(s[:]))
		case ".sha256":
			s := sha256.Sum256(b)
			b = []byte(hex.EncodeToString(s[:]))
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(r.srv.Close)
	return r
}

// TestJavaQuarkusRootClaim: Quarkus's build-time closure was locked from Maven Central, so the store
// holds Central's copy of all of it, and then the root claims one of its groups for a repository of
// its own. jk update takes that group's jars and POMs from the claimant, whose jars are other bytes,
// asks Central for none of them, and the application builds.
func TestJavaQuarkusRootClaim(t *testing.T) {
	if os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skip("Quarkus's platform, bootstrap and extensions come from Maven Central: JK_E2E_NETWORK=1")
	}
	const g = "io.quarkus.gizmo"
	central, private := centralProxy(t, ""), centralProxy(t, g)
	e := pluginEnv(t, "quarkus", nil)
	writeAll(t, filepath.Join(e.home, "config.toml"), "[repositories.public]\nurl = \""+central.srv.URL+"/\"\nmirror-of = [\"central\"]\nallow-insecure = true\n")
	dir := filepath.Join(t.TempDir(), "ws")
	root := filepath.Join(dir, "jk.toml")
	writeAll(t, root, "name = \"ws\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[workspace]\nmembers = [\"app\"]\n")
	writeAll(t, filepath.Join(dir, "app/jk.toml"), "name = \"app\"\n\n[java.quarkus]\nversion = \""+quarkusVersion+"\"\n\n[java.dependencies]\nquarkus-rest = { group = \"io.quarkus\", name = \"quarkus-rest\" }\n")
	writeAll(t, filepath.Join(dir, "app/src/main/java/demo/Hello.java"), "package demo;\n\nimport jakarta.ws.rs.GET;\nimport jakarta.ws.rs.Path;\n\n@Path(\"/hello\")\npublic class Hello {\n    @GET\n    public String hello() {\n        return \"hello\";\n    }\n}\n")
	if r := firstJavaBuild(t, e, dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock from Central: %s", r)
	}
	lock := filepath.Join(dir, "jk-lock.toml")
	pin := func() string {
		_, after, ok := strings.Cut(read(t, lock), g+":gizmo:")
		if !ok {
			t.Fatalf("the lock holds no %s:gizmo:\n%s", g, tail(read(t, lock), 40))
		}
		return after[:min(len(after), 200)]
	}
	before := pin()
	writeAll(t, root, read(t, root)+"\n[java.repositories.private]\nurl = \""+private.srv.URL+"/\"\ngroups = [\""+g+"\"]\n")
	for _, args := range [][]string{{"update"}, {"build", "-S"}} {
		central.forget()
		r := e.jk(dir, args...)
		if r.code != 0 {
			t.Fatalf("jk %s under the claim: %s", args[0], r)
		}
		if got := central.of(g); len(got) > 0 {
			t.Errorf("jk %s asked Central for the claimed group:\n  %s", args[0], strings.Join(got, "\n  "))
		}
	}
	asked := strings.Join(private.of(g), "\n")
	if !strings.Contains(asked, ".pom") || !strings.Contains(asked, ".jar") {
		t.Errorf("the claimant was not asked for the group's POMs and jars:\n%s", asked)
	}
	if pin() == before {
		t.Errorf("jk update pinned Central's bytes again: %s", before)
	}
}

// TestJavaMalformedUserRepository: a table of the user's configuration that cannot be read would
// drop its claim, so jk lock names it and its file and asks nobody.
func TestJavaMalformedUserRepository(t *testing.T) {
	parallel(t, jvmSlots)
	const g = "com.claimed"
	for more, want := range map[string]string{
		"blokced = true\n":  "unknown key `blokced`",
		"publish-url = 7\n": "publish-url must be a URL string",
		"":                  "",
	} {
		c := newClaims(t)
		c.module(g, "dep", "1.0")
		dir := c.workspace("", "[java.dependencies]\ndep = \""+g+":dep:1.0\"\n", map[string]string{"src/main/java/lib/Main.java": libMain})
		e := c.home()
		group := g
		if want == "" {
			group, want = g+"*", "`com.claimed*` matches no group; write `com.claimed`, `com.claimed.*` or both"
		}
		c.userClaims(e, group, more)
		r := e.jk(dir, "lock")
		if said := r.stdout + r.stderr; r.code == 0 || !strings.Contains(said, want) || !strings.Contains(said, "config.toml") {
			t.Errorf("jk lock does not say %q: %s", want, r)
		}
		c.unasked("jk lock", r, g)
	}
}

// The user's configuration beside a project's manifests, for one name: a claim on a built-in stays at
// the built-in's address, a login is no second declaration, and silence withholds no permission.
func TestJavaUsersConfigBesideAProjects(t *testing.T) {
	parallel(t, jvmSlots)
	const (
		g       = "com.claimed"
		central = "https://repo.maven.apache.org/maven2/"
		claim   = "groups = [\"com.claimed\"]\n"
		login   = "username = \"" + claimUser + "\"\npassword = \"" + claimPass + "\"\n"
		loose   = "allow-unverified = true\n"
	)
	at := func(prefix, name, url, more string) string {
		return "\n[" + prefix + name + "]\nurl = \"" + url + "\"\n" + more
	}
	java := func(name, url, more string) string { return at("java.repositories.", name, url, more) }
	user := func(name, url, more string) string { return at("repositories.", name, url, more) }
	root, lib := filepath.Join("ws", "jk.toml"), filepath.Join("lib", "jk.toml")
	const two = "use one URL or two names"
	for _, tc := range []struct {
		name string
		// The tables of the root, of its member and of the user; %P the private URL, %O the public one.
		root, member, user string
		// bare is a private repository without checksums; refused is in what jk lock says when it
		// fails, the private bytes are pinned otherwise.
		bare    bool
		refused []string
	}{
		{"user claims central, root moves it", java("central", "%O", ""), "", user("central", central, claim), false, []string{two, "config.toml", root}},
		{"user claims central, member moves it", "", java("central", "%O", ""), user("central", central, claim), false, []string{two, "config.toml", lib}},
		{"user claims google", java("google", "%O", ""), "", user("google", "https://dl.google.com/dl/android/maven2/", claim), false, []string{two, "config.toml"}},
		{"user claims jumpkick", java("jumpkick", "%O", ""), "", user("jumpkick", "https://jumpkick.build/repo/", claim), false, []string{two, "config.toml"}},
		{"user claims google, root asks it in clear", java("google", "http://maven.google.com/", "allow-insecure = true\n"), "", user("google", "https://maven.google.com/", claim), false, []string{two, "config.toml", root}},
		{"root claims central, member moves it", java("central", central, claim), java("central", "%O", ""), "", false, []string{two, root, lib}},
		{"member claims central, user moves it", "", java("central", central, claim), user("central", "%P", login), false, nil},
		{"user spells central out, root moves it", java("central", "%P", login), "", user("central", central, ""), false, nil},
		{"two proxies for central", java("central", "%O", ""), "", user("central", "%P", claim+"blocked = true\n"), false, []string{two, "mirror-of table in"}},
		{"login for another path", java("corp", "%Ptwo/", ""), "", user("corp", "%Pone/", login), false, nil},
		{"login for another path, member's", "", java("corp", "%Ptwo/", ""), user("corp", "%Pone/", login), false, nil},
		{"login that claims", java("corp", "%Ptwo/", ""), "", user("corp", "%Pone/", login+claim), false, []string{two, "config.toml"}},
		{"login for another origin", java("corp", "%Ptwo/", ""), "", user("corp", "%Oone/", login), false, []string{two, "config.toml"}},
		{"login lent alone", java("corp", "%Ptwo/", ""), "", user("corp", "%Pone/", login+"credential-only = true\n"), false, nil},
		{"login lent alone that claims", java("corp", "%Ptwo/", ""), "", user("corp", "%Pone/", login+claim+"credential-only = true\n"), false, []string{"credential-only", "groups", "config.toml"}},
		{"login beside allow-unverified", java("corp", "%P", loose), "", user("corp", "%P", login), true, nil},
		{"user refuses allow-unverified", java("corp", "%P", loose+claim), "", user("corp", "%P", login+"allow-unverified = false\n"), true, []string{"no checksum", "allow-unverified = true on repository `corp` in ", "config.toml"}},
		{"member alone allows unverified", java("corp", "%P", login+claim), java("corp", "%P", loose), "", true, []string{"no checksum", "allow-unverified = true on repository `corp` in ", root}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newClaims(t)
			c.module(g, "dep", "1.0")
			fixtureModule(t, filepath.Join(c.private.dir, "two"), g, "dep", "1.0", nil, nil)
			c.private.bare = tc.bare
			fill := strings.NewReplacer("%P", c.private.srv.URL+"/", "%O", c.public.srv.URL+"/").Replace
			dir := c.workspace(fill(tc.root), "[java.dependencies]\ndep = \""+g+":dep:1.0\"\n"+fill(tc.member), map[string]string{"src/main/java/lib/Main.java": libMain})
			e := c.home()
			mirrored := `"google", "jumpkick"`
			if !strings.Contains(tc.root+tc.member+tc.user, ".central]") {
				mirrored += `, "central"`
			}
			writeAll(t, filepath.Join(e.home, "config.toml"), "[repositories.public]\nurl = \""+c.public.srv.URL+"/\"\nmirror-of = ["+mirrored+"]\nallow-insecure = true\n"+fill(tc.user))
			r := e.jk(dir, "lock")
			said := r.stdout + r.stderr
			if strings.Contains(said, claimPass) {
				t.Errorf("jk lock shows the password: %s", r)
			}
			if tc.refused == nil {
				if r.code != 0 || !strings.Contains(read(t, filepath.Join(dir, "jk-lock.toml")), c.sha(g, "dep", "1.0")) {
					t.Errorf("jk lock does not pin the private repository's: %s", r)
				}
			}
			for _, want := range tc.refused {
				if r.code == 0 || !strings.Contains(said, want) {
					t.Errorf("jk lock does not say %q: %s", want, r)
				}
			}
			if strings.Contains(tc.root+tc.member+tc.user, claim) {
				c.unasked("jk lock", r, g)
			}
			if len(c.public.auth) > 0 {
				t.Errorf("the public repository was sent a login")
			}
		})
	}
}

// A password in a repository's URL is in no error, no event and nothing jk keeps, whichever file
// holds the URL and whatever is wrong with it.
func TestJavaRepositoryURLPasswordIsNotShown(t *testing.T) {
	parallel(t, jvmSlots)
	const secret = "made-up-p4ssw0rd"
	for _, tc := range []struct{ name, project, user, want string }{
		{"project, malformed", "url = \"https://me:" + secret + "@corp.example/a b\"", "", "malformed URL"},
		{"project, plain http", "url = \"http://me:" + secret + "@corp.example/a\"", "", "plain http"},
		{"project, publish-url malformed", "url = \"https://corp.example/a\"\npublish-url = \"https://me:" + secret + "@corp.example/a b\"", "", "publish-url has malformed URL"},
		{"project, publish-url plain http", "url = \"https://corp.example/a\"\npublish-url = \"http://me:" + secret + "@corp.example/a\"", "", "plain http"},
		{"project, home", "url = \"file://~/me:" + secret + "@corp\"", "", "under the home"},
		{"user, malformed", "", "url = \"https://me:" + secret + "@corp.example/a b\"", "malformed URL"},
		{"user, plain http", "", "url = \"http://me:" + secret + "@corp.example/a\"", "plain http"},
		{"mirror, malformed", "", "url = \"https://me:" + secret + "@corp.example/a b\"\nmirror-of = [\"other\"]", "malformed URL"},
		{"mirror, plain http", "", "url = \"http://me:" + secret + "@corp.example/a\"\nmirror-of = [\"other\"]", "plain http"},
		{"two URLs", "url = \"https://me:" + secret + "@corp.example/a\"", "url = \"https://me:" + secret + "@other.example/a\"", "use one URL or two names"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newClaims(t)
			root := ""
			if tc.project != "" {
				root = "\n[java.repositories.corp]\n" + tc.project + "\n"
			}
			dir := c.workspace(root, "[java.dependencies]\ndep = \"com.claimed:dep:1.0\"\n", map[string]string{"src/main/java/lib/Main.java": libMain})
			e := c.home()
			if tc.user != "" {
				config := filepath.Join(e.home, "config.toml")
				writeAll(t, config, read(t, config)+"\n[repositories.corp]\n"+tc.user+"\n")
			}
			for _, args := range [][]string{{"lock"}, {"-O", "jsonl", "build"}, {"results"}} {
				r := e.jk(dir, args...)
				said := r.stdout + r.stderr
				if args[0] != "results" && (r.code == 0 || !strings.Contains(said, tc.want)) {
					t.Errorf("jk %v does not say %q: %s", args, tc.want, r)
				}
				if strings.Contains(said, secret) {
					t.Errorf("jk %v shows the password: %s", args, r)
				}
			}
			for _, top := range []string{e.home, dir} {
				_ = filepath.WalkDir(top, func(p string, d os.DirEntry, err error) error {
					if err != nil || !d.Type().IsRegular() || filepath.Base(p) == "config.toml" || filepath.Base(p) == "jk.toml" {
						return nil
					}
					if b, err := os.ReadFile(p); err == nil && strings.Contains(string(b), secret) {
						t.Errorf("%s holds the password", p)
					}
					return nil
				})
			}
		})
	}
}

// One login for a server serves every path of it, wherever it is kept: two projects that have the
// user's repository at paths of their own are asked there with it, and no other server sees it.
func TestJavaOneLoginForAServer(t *testing.T) {
	parallel(t, jvmSlots)
	const g = "com.claimed"
	for _, scheme := range []string{"http", "https"} {
		for _, kept := range []string{"inline", "jk repo login", "JK_REPO_CORP", "settings.xml"} {
			t.Run(scheme+", "+kept, func(t *testing.T) {
				c := newClaims(t)
				more := "allow-insecure = true\n"
				if scheme == "https" {
					if runtime.GOOS != "linux" {
						t.Skip("jkd is told of the test's certificate by SSL_CERT_FILE, which Go reads on Linux, not on macOS or Windows")
					}
					c.private, more = newClaimRepoOver(t, httptest.NewTLSServer, true, ""), ""
				}
				c.module(g, "dep", "1.0")
				for _, at := range []string{"two", "three"} {
					fixtureModule(t, filepath.Join(c.private.dir, at), g, "dep", "1.0", nil, nil)
				}
				e := c.home()
				if scheme == "https" {
					cert := filepath.Join(t.TempDir(), "ca.pem")
					writeAll(t, cert, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.private.srv.Certificate().Raw})))
					// A client starts jkd with none of its own variables, so the test starts it.
					ctx, stop := context.WithCancel(context.Background())
					jkd := e.command(ctx, t.TempDir(), []string{"SSL_CERT_FILE=" + cert}, filepath.Join(bin, exe("jk")), "daemon", "run")
					if err := jkd.Start(); err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { stop(); _ = jkd.Wait() })
					for end := time.Now().Add(20 * time.Second); !fileExists(transport.Paths(e.home).Socket); time.Sleep(20 * time.Millisecond) {
						if time.Now().After(end) {
							t.Fatal("jkd did not start")
						}
					}
				}
				one := c.private.srv.URL + "/one/"
				switch kept {
				case "inline":
					more += "username = \"" + claimUser + "\"\npassword = \"" + claimPass + "\"\n"
				case "jk repo login":
					e.stdin = claimPass
					r := e.jk(t.TempDir(), "repo", "login", "corp", "--url", one, "-s", claimUser)
					if e.stdin = ""; r.code != 0 {
						t.Fatalf("jk repo login: %s", r)
					}
				case "JK_REPO_CORP":
					e.vars = append(e.vars, "JK_REPO_CORP_USERNAME="+claimUser, "JK_REPO_CORP_PASSWORD="+claimPass)
				case "settings.xml":
					writeAll(t, filepath.Join(e.user, ".m2", "settings.xml"), "<settings><servers><server><id>corp</id><username>"+claimUser+"</username><password>"+claimPass+"</password></server></servers></settings>\n")
				}
				config := filepath.Join(e.home, "config.toml")
				writeAll(t, config, read(t, config)+"\n[repositories.corp]\nurl = \""+one+"\"\n"+more)
				for _, at := range []string{"two", "three"} {
					c.private.forget()
					dir := c.workspace("\n[java.repositories.corp]\nurl = \""+c.private.srv.URL+"/"+at+"/\"\n", "[java.dependencies]\ndep = \""+g+":dep:1.0\"\n", map[string]string{"src/main/java/lib/Main.java": libMain})
					r := e.jk(dir, "lock")
					if r.code != 0 || !strings.Contains(read(t, filepath.Join(dir, "jk-lock.toml")), c.sha(g, "dep", "1.0")) {
						t.Errorf("jk lock at %s does not pin the private repository's: %s", at, r)
					}
					c.private.mu.Lock()
					sent := slices.Clone(c.private.sent)
					c.private.mu.Unlock()
					if !slices.Contains(sent, "/"+at+"/com/claimed/dep/1.0/dep-1.0.jar") {
						t.Errorf("the jar under %s was not asked for with the login: %v", at, sent)
					}
					for _, p := range sent {
						if !strings.HasPrefix(p, "/"+at+"/") {
							t.Errorf("the login went to %s, the project's repository is at /%s/", p, at)
						}
					}
				}
				c.public.mu.Lock()
				defer c.public.mu.Unlock()
				if len(c.public.auth) > 0 {
					t.Errorf("another server was sent the login: %v", c.public.sent)
				}
			})
		}
	}
}
