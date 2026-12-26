package e2e

import (
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
)

// platformClassifiers is os-maven-plugin's ${os.detected.classifier} per platform a lock covers.
var platformClassifiers = map[string]string{
	"linux-amd64":   "linux-x86_64",
	"linux-arm64":   "linux-aarch_64",
	"darwin-amd64":  "osx-x86_64",
	"darwin-arm64":  "osx-aarch_64",
	"windows-amd64": "windows-x86_64",
	"windows-arm64": "windows-aarch_64",
}

// nativeModule writes org.demo:tcnative:1.0 into the Maven layout under repo: a POM whose own
// dependency is its ${os.detected.classifier} jar (as netty-tcnative's users spell it), the plain
// jar, and one classified jar per platform holding tcnative/platform.txt, which names it.
func nativeModule(t *testing.T, repo string) {
	t.Helper()
	dir := filepath.Join(repo, "org", "demo", "tcnative")
	writeAll(t, filepath.Join(dir, "maven-metadata.xml"),
		"<metadata><groupId>org.demo</groupId><artifactId>tcnative</artifactId><versioning><versions><version>1.0</version></versions></versioning></metadata>")
	writeAll(t, filepath.Join(dir, "1.0", "tcnative-1.0.pom"), `<project><modelVersion>4.0.0</modelVersion>
<groupId>org.demo</groupId><artifactId>tcnative</artifactId><version>1.0</version>
<dependencies><dependency><groupId>org.demo</groupId><artifactId>tcnative</artifactId><version>1.0</version>
<classifier>${os.detected.classifier}</classifier></dependency></dependencies></project>`)
	writeZip(t, filepath.Join(dir, "1.0", "tcnative-1.0.jar"), map[string]string{"META-INF/MANIFEST.MF": "Manifest-Version: 1.0\n"})
	for _, c := range platformClassifiers {
		writeZip(t, filepath.Join(dir, "1.0", "tcnative-1.0-"+c+".jar"), map[string]string{
			"META-INF/MANIFEST.MF":  "Manifest-Version: 1.0\n",
			"tcnative/platform.txt": c,
		})
	}
}

// A lock made on this host holds every platform's artifact of a dependency whose classifier names
// the platform, each row marked with its platform, and a frozen build on another platform (the
// pack's platform set by JK_PACK_JAVA_PLATFORM, as a Mac or Windows machine's would be) runs with
// that platform's jar and no `jk lock` there. A lock narrowed by [java.resolve] lock-platforms
// refuses a platform it does not cover, naming the artifact and `jk lock`. Fixture repository on
// disk, no network.
func TestJavaLockCoversEveryPlatform(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	nativeModule(t, repo)
	dir := filepath.Join(root, "app")
	manifest := func(resolve string) {
		writeAll(t, filepath.Join(dir, "jk.toml"), fmt.Sprintf(`name = "app"
version = "0.1.0"

[java]
group = "com.example"
version = 25

[java.application]
main = "app.Main"

[java.repositories.fixtures]
url = %q
%s
[java.dependencies]
tcnative = "org.demo:tcnative:1.0"
`, fileURL(repo), resolve))
	}
	manifest("")
	writeAll(t, filepath.Join(dir, "src/main/java/app/Main.java"), `package app;

public final class Main {
    public static void main(String[] args) throws Exception {
        try (var in = Main.class.getResourceAsStream("/tcnative/platform.txt")) {
            System.out.println("native=" + new String(in.readAllBytes()));
        }
    }
}
`)
	// as switches the pack to platform (empty: this host's): a fresh daemon reads the variable.
	base := slices.Clone(e.vars)
	as := func(platform string) {
		t.Helper()
		e.stopDaemon()
		e.vars = slices.Clone(base)
		if platform != "" {
			e.vars = append(e.vars, "JK_PACK_JAVA_PLATFORM="+platform)
		}
	}
	run := func(want string) {
		t.Helper()
		r := e.jk(dir, "run")
		if r.code != 0 || !strings.Contains(r.stdout, "native="+want) {
			t.Fatalf("jk run: want the %s jar on the class path: %s", want, r)
		}
	}

	if r := e.jk(dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	lock := read(t, filepath.Join(dir, "jk-lock.toml"))
	for platform, c := range platformClassifiers {
		row := regexp.MustCompile(`(?s)name = "org\.demo:tcnative:jar:` + regexp.QuoteMeta(c) + `"\n(?:[a-z-]+ *= [^\n]*\n)*?platforms = \["` + platform + `"\]`)
		if !row.MatchString(lock) {
			t.Errorf("the lock has no %s row marked platforms = [%q]:\n%s", c, platform, lock)
		}
	}
	if t.Failed() {
		return
	}
	run(platformClassifiers[hostPlatform()])

	for _, platform := range []string{"darwin-arm64", "windows-amd64"} {
		as(platform)
		run(platformClassifiers[platform])
	}
	if got := read(t, filepath.Join(dir, "jk-lock.toml")); got != lock {
		t.Errorf("a frozen build on another platform rewrote the lock:\n%s", got)
	}

	// Narrowed to this host's platform: another refuses, naming what the lock lacks.
	as("")
	manifest("\n[java.resolve]\nlock-platforms = [\"" + hostPlatform() + "\"]\n")
	if r := e.jk(dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock with lock-platforms: %s", r)
	}
	if lock := read(t, filepath.Join(dir, "jk-lock.toml")); !strings.Contains(lock, "platforms = [\""+hostPlatform()+"\"]") || len(lockedPlatforms(lock)) != 1 {
		t.Errorf("a lock narrowed to %s holds other platforms' rows:\n%s", hostPlatform(), lock)
	}
	other := "darwin-arm64"
	if hostPlatform() == other {
		other = "linux-amd64"
	}
	as(other)
	r := e.jk(dir, "build")
	out := r.stdout + r.stderr
	if r.code == 0 || !strings.Contains(out, "it was made for "+hostPlatform()+", not for "+other+", and org.demo:tcnative is published per platform; add "+other+" to [java.resolve] lock-platforms and run `jk lock`") {
		t.Errorf("a frozen build on %s with a lock narrowed to %s: want a refusal naming both platforms, the artifact and what to do, got %s", other, hostPlatform(), r)
	}
}

// Offline, a manifest that changed is locked again by the build with the other platforms' rows as they
// were: those were pinned from the digests the repository publishes, so their jars are not on this
// machine, and the lock being replaced holds the digests. A platform no repository publishes, which
// that lock has no row for, is left out again with one warning, and a build on it fails, naming it.
func TestJavaOfflineKeepsOtherPlatformsRows(t *testing.T) {
	e := javaEnv(t)
	e.vars = append(e.vars, "JK_PACK_JAVA_OFFLINE=0")
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	nativeModule(t, repo)
	missing := "windows-arm64"
	if hostPlatform() == missing {
		missing = "darwin-amd64"
	}
	if err := os.Remove(filepath.Join(repo, "org/demo/tcnative/1.0", "tcnative-1.0-"+platformClassifiers[missing]+".jar")); err != nil {
		t.Fatal(err)
	}
	srv, requested := remoteRepository(t, e, repo)
	dir := filepath.Join(root, "app")
	manifest := `name = "app"
version = "0.1.0"

[java]
group = "com.example"
version = 25

[java.repositories.fixtures]
url = "http://repo.example.invalid/"
allow-insecure = true
groups = ["org.demo"]

[java.dependencies]
tcnative = "org.demo:tcnative:1.0"
`
	writeAll(t, filepath.Join(dir, "jk.toml"), manifest)
	writeAll(t, filepath.Join(dir, "src/main/java/app/Main.java"), "package app;\n\npublic final class Main {}\n")
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("jk build online: %s", r)
	}
	lockFile := filepath.Join(dir, "jk-lock.toml")
	online := read(t, lockFile)
	rows := map[string]string{}
	for platform, c := range platformClassifiers {
		rows[c] = lockRow(online, "[[pack.java.artifact]]", `name = "org.demo:tcnative:jar:`+c+`"`)
		if (rows[c] == "") != (platform == missing) {
			t.Fatalf("no row of %s:\n%s", c, online)
		}
		if platform != hostPlatform() && platform != missing && slices.ContainsFunc(requested(), func(p string) bool { return strings.HasSuffix(p, "-"+c+".jar") }) {
			t.Fatalf("the %s jar was downloaded: the test would prove nothing", c)
		}
	}
	e.stopDaemon()
	srv.Close()

	// A changed manifest: the lock's inputs moved.
	writeAll(t, filepath.Join(dir, "jk.toml"), strings.Replace(manifest, "\nversion = 25", "\nversion = 24", 1))
	r := e.jk(dir, "build", "--offline")
	if r.code != 0 {
		t.Fatalf("jk build offline over a changed manifest: %s", r)
	}
	if n := strings.Count(r.stdout+r.stderr, "holds no row of org.demo:tcnative 1.0 for "+missing+":"); n != 1 {
		t.Errorf("the platform left out was said %d times, want once: %s", n, r)
	}
	offline := read(t, lockFile)
	if offline == online {
		t.Fatalf("the changed manifest was not locked again")
	}
	for platform, c := range platformClassifiers {
		if got := lockRow(offline, "[[pack.java.artifact]]", `name = "org.demo:tcnative:jar:`+c+`"`); platform != hostPlatform() && got != rows[c] {
			t.Errorf("the %s row changed:\n%s\nwas:\n%s", c, got, rows[c])
		}
	}

	e.stopDaemon()
	e.vars = append(e.vars, "JK_PACK_JAVA_PLATFORM="+missing)
	r = e.jk(dir, "build", "--offline")
	if out := r.stdout + r.stderr; r.code == 0 || !strings.Contains(out, unpublished("tcnative", "1.0", missing)) {
		t.Errorf("a build on %s, whose jar nobody published: want a refusal naming it, got %s", missing, r)
	}
	// Nor does the build there that locks again run without the jar.
	writeAll(t, filepath.Join(dir, "jk.toml"), strings.Replace(manifest, "\nversion = 25", "\nversion = 23", 1))
	r = e.jk(dir, "build", "--offline")
	if out := r.stdout + r.stderr; r.code == 0 || !strings.Contains(out, "org.demo:tcnative:1.0:"+platformClassifiers[missing]+" is needed and this run is offline") {
		t.Errorf("a build on %s that locks again offline: want a failure naming the jar, got %s", missing, r)
	}
	if got := read(t, lockFile); got != offline {
		t.Errorf("the failed build wrote the lock:\n%s", got)
	}
}

// api takes fx's jar of each platform, whose POM takes ssl's of the same one, and ssl has none for one
// platform: the lock says so, a build there is refused naming ssl, what needs it and the exclusion that
// leaves it out, and every other platform's builds. The lock job tells an agent, and a person under -v.
func TestJavaLockNamesAPlatformsMissingArtifact(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	missing, other := "windows-amd64", "darwin-arm64"
	if hostPlatform() == missing {
		missing = "linux-amd64"
	}
	module := func(name, on string) string {
		dir := filepath.Join(repo, "org", "demo", name)
		writeAll(t, filepath.Join(dir, "maven-metadata.xml"),
			"<metadata><groupId>org.demo</groupId><artifactId>"+name+"</artifactId><versioning><versions><version>1.0</version></versions></versioning></metadata>")
		dep := ""
		if on != "" {
			dep = "<dependencies><dependency><groupId>org.demo</groupId><artifactId>" + on + "</artifactId><version>1.0</version><classifier>${os.detected.classifier}</classifier></dependency></dependencies>"
		}
		writeAll(t, filepath.Join(dir, "1.0", name+"-1.0.pom"),
			"<project><modelVersion>4.0.0</modelVersion><groupId>org.demo</groupId><artifactId>"+name+"</artifactId><version>1.0</version>"+dep+"</project>")
		return filepath.Join(dir, "1.0", name+"-1.0")
	}
	jar := map[string]string{"META-INF/MANIFEST.MF": "Manifest-Version: 1.0\n"}
	writeZip(t, module("api", "fx")+".jar", jar)
	fx, ssl := module("fx", "ssl"), module("ssl", "")
	for platform, c := range platformClassifiers {
		writeZip(t, fx+"-"+c+".jar", jar)
		if platform != missing {
			writeZip(t, ssl+"-"+c+".jar", jar)
		}
	}
	dir := filepath.Join(root, "app")
	manifest := func(api string) {
		writeAll(t, filepath.Join(dir, "jk.toml"), fmt.Sprintf(`name = "app"
version = "0.1.0"

[java]
group = "com.example"
version = 25

[java.repositories.fixtures]
url = %q
groups = ["org.demo"]

[java.dependencies]
api = %s
`, fileURL(repo), api))
	}
	manifest(`"org.demo:api:1.0"`)
	writeAll(t, filepath.Join(dir, "src/main/java/app/Main.java"), "package app;\n\npublic final class Main {}\n")
	lockFile := filepath.Join(dir, "jk-lock.toml")
	note := "no repository publishes org.demo:ssl 1.0 (" + platformClassifiers[missing] + ") for " + missing + ": a build there is refused"
	for _, c := range []struct {
		args []string
		said int
	}{{[]string{"lock"}, 0}, {[]string{"lock", "-v"}, 1}, {[]string{"lock", "-O", "jsonl"}, 1}} {
		_ = os.Remove(lockFile)
		r := e.jk(dir, c.args...)
		if n := strings.Count(r.stdout+r.stderr, note); r.code != 0 || n != c.said {
			t.Errorf("jk %v says %d times what another platform lacks, want %d: %s", c.args, n, c.said, r)
		}
	}
	lock := read(t, lockFile)
	if r := e.jk(dir, "lock"); r.code != 0 || read(t, lockFile) != lock {
		t.Errorf("a second jk lock moved the lock: %s\n%s\nwas:\n%s", r, read(t, lockFile), lock)
	}
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("jk build on this host: %s", r)
	}
	base := slices.Clone(e.vars)
	const exclude = `exclude = ["org.demo:ssl"]`
	for _, platform := range []string{other, missing} {
		e.stopDaemon()
		e.vars = append(slices.Clone(base), "JK_PACK_JAVA_PLATFORM="+platform)
		r := e.jk(dir, "build")
		refused := strings.Contains(r.stdout+r.stderr, unpublished("ssl", "1.0", missing)+", which org.demo:fx depends on there; an online `jk lock` takes it if one does now")
		if platform == missing && (r.code == 0 || !refused || !strings.Contains(r.stdout+r.stderr, exclude)) {
			t.Errorf("a build on %s, whose ssl nobody publishes: want a refusal naming it and %s, got %s", platform, exclude, r)
		}
		if platform != missing && r.code != 0 {
			t.Errorf("a build on %s: %s", platform, r)
		}
		// Whichever platform's machine locks, the lock is the same.
		if r := e.jk(dir, "lock"); r.code != 0 || read(t, lockFile) != lock {
			t.Errorf("jk lock on %s moved the lock: %s\n%s\nwas:\n%s", platform, r, read(t, lockFile), lock)
		}
	}

	// Still on that platform: jk lock says it lacks its own artifact, and the exclusion builds.
	r := e.jk(dir, "lock")
	if out := r.stdout + r.stderr; r.code != 0 || !strings.Contains(out, "for "+missing+", this machine's platform") || !strings.Contains(out, exclude) {
		t.Errorf("jk lock on %s: want a warning naming the artifact and %s, got %s", missing, exclude, r)
	}
	manifest(`{ group = "org.demo", version = "1.0", ` + exclude + ` }`)
	for _, verb := range []string{"lock", "build"} {
		if r := e.jk(dir, verb); r.code != 0 || strings.Contains(r.stdout+r.stderr, "org.demo:ssl") {
			t.Fatalf("jk %s on %s with ssl excluded: %s", verb, missing, r)
		}
	}
}

// This machine's own platform's jar that no repository publishes is said, once, by a verb that makes the
// lock and builds nothing: a project's first jk lock, and a jk update that moves to such a version.
func TestJavaLockSaysThisPlatformsMissingArtifact(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	host := hostPlatform()
	module := func(repo string) string { return filepath.Join(repo, "org/demo/tcnative") }
	lacking, moving := filepath.Join(root, "lacking"), filepath.Join(root, "moving")
	for _, repo := range []string{lacking, moving} {
		nativeModule(t, repo)
	}
	if err := os.Remove(filepath.Join(module(lacking), "1.0", "tcnative-1.0-"+platformClassifiers[host]+".jar")); err != nil {
		t.Fatal(err)
	}
	project := func(name, repo string) string {
		dir := filepath.Join(root, name)
		writeAll(t, filepath.Join(dir, "jk.toml"), fmt.Sprintf(`name = %q
version = "0.1.0"

[java]
group = "com.example"
version = 25

[java.repositories.fixtures]
url = %q
groups = ["org.demo"]

[java.dependencies]
tcnative = "org.demo:tcnative:1.0"
`, name, fileURL(repo)))
		writeAll(t, filepath.Join(dir, "src/main/java/app/Main.java"), "package app;\n\npublic final class Main {}\n")
		return dir
	}
	said := func(dir, version string, args ...string) {
		t.Helper()
		r := e.jk(dir, args...)
		want := "holds no row of org.demo:tcnative " + version + " (" + platformClassifiers[host] + ") for " + host + ", this machine's platform"
		if n := strings.Count(r.stdout+r.stderr, want); r.code != 0 || n != 1 {
			t.Errorf("jk %s in %s: want success, saying once that nobody publishes %s's jar; it says it %d times: %s", strings.Join(args, " "), filepath.Base(dir), host, n, r)
		}
	}
	said(project("locked", lacking), "1.0", "lock")
	said(project("records", lacking), "1.0", "lock", "-O", "jsonl")

	updated := project("updated", moving)
	if r := e.jk(updated, "lock"); r.code != 0 || strings.Contains(r.stdout+r.stderr, "holds no row") {
		t.Fatalf("jk lock with every platform published: %s", r)
	}
	old, next := filepath.Join(module(moving), "1.0"), filepath.Join(module(moving), "1.1")
	writeAll(t, filepath.Join(next, "tcnative-1.1.pom"), strings.ReplaceAll(read(t, filepath.Join(old, "tcnative-1.0.pom")), "<version>1.0<", "<version>1.1<"))
	writeAll(t, filepath.Join(next, "tcnative-1.1.jar"), read(t, filepath.Join(old, "tcnative-1.0.jar")))
	for platform, c := range platformClassifiers {
		if platform != host {
			writeAll(t, filepath.Join(next, "tcnative-1.1-"+c+".jar"), read(t, filepath.Join(old, "tcnative-1.0-"+c+".jar")))
		}
	}
	metadata := filepath.Join(module(moving), "maven-metadata.xml")
	writeAll(t, metadata, strings.Replace(read(t, metadata), "<version>1.0</version>", "<version>1.0</version><version>1.1</version>", 1))
	said(updated, "1.1", "update")
}

// A build refuses the lock it just made for the reason, and in the words, the next one refuses it: this
// machine is not on its list, or nobody publishes this machine's jar. The lock is written all the same,
// as jk lock writes it, and what only asks about the project is answered, with that lock or with none,
// saying in every output mode what the answer lacks.
func TestJavaBuildRefusesTheLockItJustMade(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	host, other := hostPlatform(), "darwin-arm64"
	if host == other {
		other = "linux-amd64"
	}
	whole, lacking := filepath.Join(root, "whole"), filepath.Join(root, "lacking")
	nativeModule(t, whole)
	nativeModule(t, lacking)
	if err := os.Remove(filepath.Join(lacking, "org/demo/tcnative/1.0", "tcnative-1.0-"+platformClassifiers[host]+".jar")); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, repo, rest, want string }{
		{"narrowed", whole, "\n[java.resolve]\nlock-platforms = [\"" + other + "\"]\n", "it was made for " + other + ", not for " + host + ", and org.demo:tcnative is published per platform"},
		{"lacking", lacking, "", unpublished("tcnative", "1.0", host)},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := e.sub(t)
			dir := nativeProject(t, root, c.name, c.repo, c.rest)
			manifest, lockFile := filepath.Join(dir, "jk.toml"), filepath.Join(dir, "jk-lock.toml")
			asks := func(when string) {
				t.Helper()
				for _, args := range [][]string{{"tree"}, {"why", "org.demo:tcnative"}, {"outdated"}, {"export", "maven", "--dry-run"}} {
					for _, mode := range [][]string{nil, {"--no-ansi"}, {"-O", "jsonl"}} {
						if r := e.jk(dir, append(slices.Clone(mode), args...)...); r.code != 0 || strings.Count(r.stdout+r.stderr, c.want) != 1 {
							t.Errorf("jk %v %v with %s: want an answer, saying once %q, got %s", mode, args, when, c.want, r)
						}
					}
				}
				if r := e.jk(dir, "ide", "--print-model"); r.code != 0 {
					t.Errorf("jk ide with %s: %s", when, r)
				}
			}
			if r := e.jk(dir, "tree"); r.code != 0 {
				t.Errorf("jk tree with no lock: %s", r)
			}
			_ = os.Remove(lockFile)
			if r := e.jk(dir, "lock"); r.code != 0 {
				t.Fatalf("jk lock: %s", r)
			}
			lock := read(t, lockFile)
			if c.name == "narrowed" {
				// Meant, more often than not: a fact for agents, and for a person who asks.
				for _, l := range []struct {
					args []string
					said int
				}{{[]string{"lock"}, 0}, {[]string{"lock", "-v"}, 1}, {[]string{"lock", "-O", "jsonl"}, 1}} {
					if r := e.jk(dir, l.args...); r.code != 0 || strings.Count(r.stdout+r.stderr, c.want) != l.said {
						t.Errorf("jk %v: want %d times %q, got %s", l.args, l.said, c.want, r)
					}
				}
			}
			asks("a lock builds here are refused over")
			for _, args := range [][]string{{"build"}, {"test"}, {"run"}} {
				_ = os.Remove(lockFile)
				for _, when := range []string{"makes the lock", "reads it"} {
					if r := e.jk(dir, args...); r.code == 0 || strings.Count(r.stdout+r.stderr, c.want) != 1 || strings.Contains(r.stdout+r.stderr, "holds no row") {
						t.Errorf("jk %v that %s: want it refused, saying once %q, got %s", args, when, c.want, r)
					}
					if _, err := os.Stat(lockFile); err != nil || read(t, lockFile) != lock {
						t.Fatalf("jk %v left another lock than jk lock's (%v)", args, err)
					}
				}
			}
			// A key of [java] moves the lock's inputs.
			writeAll(t, manifest, strings.Replace(read(t, manifest), "\nversion = 25", "\nversion = 24", 1))
			if r := e.jk(dir, "build"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, c.want) || read(t, lockFile) == lock {
				t.Errorf("jk build over an edited [java] table: want the lock made again and refused, got %s", r)
			}
			if r := e.jk(dir, "add", "org.demo:tcnative:1.0"); r.code != 0 {
				t.Errorf("jk add: %s", r)
			}
		})
	}
}

// The lock names two platforms' jars nobody publishes, taken by two members. Each jk lock asks for them
// again, each file and its checksum once, whatever is remembered of the last answer, and a build that reads the lock asks nothing:
// one published since is in the next lock, whether the daemon and its pack still run or start anew.
func TestJavaLockTakesAnArtifactPublishedSince(t *testing.T) {
	e := javaEnv(t)
	e.vars = append(e.vars, "JK_PACK_JAVA_OFFLINE=0")
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	nativeModule(t, repo)
	var others []string
	for _, platform := range []string{"windows-arm64", "darwin-amd64", "windows-amd64"} {
		if platform != hostPlatform() && len(others) < 2 {
			others = append(others, platform)
		}
	}
	jar := func(platform string) string {
		return filepath.Join(repo, "org/demo/tcnative/1.0", "tcnative-1.0-"+platformClassifiers[platform]+".jar")
	}
	jars := map[string]string{}
	for _, platform := range others {
		jars[platform] = read(t, jar(platform))
		if err := os.Remove(jar(platform)); err != nil {
			t.Fatal(err)
		}
	}
	_, requested := remoteRepository(t, e, repo)
	ws := filepath.Join(root, "ws")
	writeAll(t, filepath.Join(ws, "jk.toml"), "name = \"ws\"\nversion = \"0.1.0\"\n\n[workspace]\nmembers = [\"one\", \"two\"]\n")
	for _, name := range []string{"one", "two"} {
		file := filepath.Join(nativeProject(t, ws, name, repo, ""), "jk.toml")
		writeAll(t, file, strings.Replace(read(t, file), fmt.Sprintf("url = %q", fileURL(repo)), "url = \"http://repo.example.invalid/\"\nallow-insecure = true", 1))
	}
	lockFile := filepath.Join(ws, "jk-lock.toml")
	jk := func(args ...string) []string {
		t.Helper()
		before := len(requested())
		if r := e.jk(ws, args...); r.code != 0 {
			t.Fatalf("jk %v: %s", args, r)
		}
		return requested()[before:]
	}
	jk("lock")
	for i, platform := range others {
		if n := strings.Count(read(t, lockFile), "[[pack.java.unpublished]]"); n == 0 {
			t.Fatalf("the lock does not say %s's jar is unpublished:\n%s", platform, read(t, lockFile))
		}
		if i > 0 {
			e.stopDaemon()
		}
		again := map[string]int{}
		for _, p := range jk("lock") {
			again[p]++
		}
		if n := again["/org/demo/tcnative/1.0/"+filepath.Base(jar(platform))]; n != 1 {
			t.Errorf("jk lock asked %d times for %s's jar, want once: %v", n, platform, again)
		}
		for p, n := range again {
			if n != 1 {
				t.Errorf("jk lock asked %d times for %s", n, p)
			}
		}
		if got := jk("build"); len(got) != 0 {
			t.Errorf("a build that reads the lock asked for %v", got)
		}
		writeAll(t, jar(platform), jars[platform])
		writeAll(t, jar(platform)+".sha256", sha256File(t, jar(platform)))
		if i > 0 {
			e.stopDaemon()
		}
		jk("lock")
		for _, name := range []string{"one", "two"} {
			if s := lockSection(t, read(t, lockFile), name); !strings.Contains(s, `"org.demo:tcnative:jar:`+platformClassifiers[platform]+`"`) || strings.Count(s, `platforms = ["`+platform+`"]`) != 1 {
				t.Errorf("jk lock left %s's jar out of %s after it was published:\n%s", platform, name, s)
			}
		}
	}
	if strings.Contains(read(t, lockFile), "[[pack.java.unpublished]]") {
		t.Errorf("the lock still says something is unpublished:\n%s", read(t, lockFile))
	}
}

// unpublished is how a build on platform refuses org.demo:name's jar of it that the lock says nobody
// published.
func unpublished(name, version, platform string) string {
	return "no repository published org.demo:" + name + " " + version + " (" + platformClassifiers[platform] + ") for " + platform + " when the lock was written"
}

// lockedPlatforms are the org.demo:tcnative classifiers a lock has a row of.
func lockedPlatforms(lock string) []string {
	return regexp.MustCompile(`name = "org\.demo:tcnative:jar:[^"]+"`).FindAllString(lock, -1)
}

// nativeProject is a project under root that takes org.demo:tcnative:1.0 from repo, with rest in its
// manifest before the dependencies.
func nativeProject(t *testing.T, root, name, repo, rest string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	writeAll(t, filepath.Join(dir, "jk.toml"), fmt.Sprintf(`name = %q
version = "0.1.0"

[java]
group = "com.example"
version = 25

[java.repositories.fixtures]
url = %q
groups = ["org.demo"]
%s
[java.dependencies]
tcnative = "org.demo:tcnative:1.0"
`, name, fileURL(repo), rest))
	writeAll(t, filepath.Join(dir, "src/main/java/app/Main.java"), "package app;\n\npublic final class Main {}\n")
	return dir
}

// nativeRelease adds org.demo:tcnative:1.1 to repo, as 1.0 is but without the jar of the platform
// lacking ("" for none).
func nativeRelease(t *testing.T, repo, lacking string) {
	t.Helper()
	module := filepath.Join(repo, "org/demo/tcnative")
	old, next := filepath.Join(module, "1.0"), filepath.Join(module, "1.1")
	writeAll(t, filepath.Join(next, "tcnative-1.1.pom"), strings.ReplaceAll(read(t, filepath.Join(old, "tcnative-1.0.pom")), "<version>1.0<", "<version>1.1<"))
	writeAll(t, filepath.Join(next, "tcnative-1.1.jar"), read(t, filepath.Join(old, "tcnative-1.0.jar")))
	for platform, c := range platformClassifiers {
		if platform != lacking {
			writeZip(t, filepath.Join(next, "tcnative-1.1-"+c+".jar"), map[string]string{"tcnative/platform.txt": c})
		}
	}
	metadata := filepath.Join(module, "maven-metadata.xml")
	writeAll(t, metadata, strings.Replace(read(t, metadata), "<version>1.0</version>", "<version>1.0</version><version>1.1</version>", 1))
}

// A lock that lacks this machine's own jar is refused by every build, and jk update is the way out: it
// moves the project to a version that has the jar, whether every dependency or that one is named.
func TestJavaUpdateMovesOffAVersionWithoutThisPlatformsJar(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	host := hostPlatform()
	repo := filepath.Join(root, "repo")
	nativeModule(t, repo)
	if err := os.Remove(filepath.Join(repo, "org/demo/tcnative/1.0", "tcnative-1.0-"+platformClassifiers[host]+".jar")); err != nil {
		t.Fatal(err)
	}
	projects := map[string][]string{"every": {"update"}, "named": {"update", "org.demo:tcnative"}}
	for name := range projects {
		dir := nativeProject(t, root, name, repo, "")
		if r := e.jk(dir, "lock"); r.code != 0 {
			t.Fatalf("jk lock: %s", r)
		}
		if r := e.jk(dir, "build"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, unpublished("tcnative", "1.0", host)) {
			t.Fatalf("jk build without this machine's jar: want a refusal, got %s", r)
		}
	}
	nativeRelease(t, repo, "")
	for name, args := range projects {
		dir := filepath.Join(root, name)
		if r := e.jk(dir, args...); r.code != 0 {
			t.Errorf("jk %v off a version without this machine's jar: %s", args, r)
			continue
		}
		lock := read(t, filepath.Join(dir, "jk-lock.toml"))
		if v := lockedVersions(lock, "org.demo:tcnative"); len(v) != 1 || v[0] != "1.1" || strings.Contains(lock, "[[pack.java.unpublished]]") {
			t.Errorf("jk %v left tcnative at %v:\n%s", args, v, lock)
		}
		if r := e.jk(dir, "build"); r.code != 0 {
			t.Errorf("jk build after jk %v: %s", args, r)
		}
	}
}

// jk update, of everything or of the package named, says that a platform's jar the lock held is
// published no more, as jk lock on another machine does.
func TestJavaUpdateSaysAPlatformsArtifactIsGone(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	nativeModule(t, repo)
	gone := "darwin-arm64"
	if hostPlatform() == gone {
		gone = "linux-amd64"
	}
	// A remote repository, which publishes digests: no other platform's jar is ever on this machine.
	e.vars = append(e.vars, "JK_PACK_JAVA_OFFLINE=0")
	remoteRepository(t, e, repo)
	remote := func(name string) string {
		dir := nativeProject(t, root, name, repo, "")
		file := filepath.Join(dir, "jk.toml")
		writeAll(t, file, strings.Replace(read(t, file), fmt.Sprintf("url = %q", fileURL(repo)), "url = \"http://repo.example.invalid/\"\nallow-insecure = true", 1))
		return dir
	}
	projects := map[string][]string{"every": {"update"}, "named": {"update", "org.demo:tcnative"}}
	for name := range projects {
		if r := e.jk(remote(name), "lock"); r.code != 0 || strings.Contains(r.stdout+r.stderr, "holds no row") {
			t.Fatalf("jk lock with every platform published: %s", r)
		}
	}
	jar := filepath.Join(repo, "org/demo/tcnative/1.0", "tcnative-1.0-"+platformClassifiers[gone]+".jar")
	for _, f := range []string{jar, jar + ".sha256"} {
		if err := os.Remove(f); err != nil {
			t.Fatal(err)
		}
	}
	e.stopDaemon()
	want := "holds no row of org.demo:tcnative 1.0 for " + gone + ": the lock before this one held it, and no repository publishes it now"
	for name, args := range projects {
		if r := e.jk(filepath.Join(root, name), args...); r.code != 0 || strings.Count(r.stdout+r.stderr, want) != 1 {
			t.Errorf("jk %v: want once %q, got %s", args, want, r)
		}
	}
}

// app reaches com.example.lib:lib only through the published x, and an include builds lib from source.
// x takes a tcnative nobody publishes for this machine, lib's source a newer one that is whole. The
// solve that finds the include out, without lib's dependencies, is no part of the lock: nothing is said
// of the older version, nor recorded.
func TestJavaIncludeRaisesAVersionThatLacksThisPlatform(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	nativeModule(t, repo)
	if err := os.Remove(filepath.Join(repo, "org/demo/tcnative/1.0", "tcnative-1.0-"+platformClassifiers[hostPlatform()]+".jar")); err != nil {
		t.Fatal(err)
	}
	mavenRepo(t, repo, map[string][]string{
		"com.example.x:x:1.0.0":     {"com.example.lib:lib:1.0.0", "org.demo:tcnative:1.0"},
		"com.example.lib:lib:1.0.0": nil,
	})
	nativeRelease(t, repo, "")
	repos := fmt.Sprintf("\n[java.repositories.fixtures]\nurl = %q\ngroups = [\"org.demo\", \"com.example.x\", \"com.example.lib\"]\n", fileURL(repo))
	plat, app := filepath.Join(root, "platform"), filepath.Join(root, "app")
	writeAll(t, filepath.Join(plat, "jk.toml"), "name = \"platform\"\nversion = \"1.1.0\"\n\n[workspace]\nmembers = [\"lib\"]\n")
	writeAll(t, filepath.Join(plat, "lib", "jk.toml"), "name = \"lib\"\n\n[java]\ngroup = \"com.example.lib\"\nversion = 25\n"+repos+"\n[java.dependencies]\ntcnative = \"org.demo:tcnative:1.1\"\n")
	writeAll(t, filepath.Join(plat, "lib", "src/main/java/com/example/lib/Lib.java"), "package com.example.lib;\n\npublic final class Lib {}\n")
	writeAll(t, filepath.Join(app, "jk.toml"), "name = \"app\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n"+
		"[java.includes]\nplatform = \"../platform\"\n"+repos+"\n[java.dependencies]\nx = \"com.example.x:x:1.0.0\"\n")
	writeAll(t, filepath.Join(app, "src/main/java/app/Use.java"), "package app;\n\npublic final class Use {\n    com.example.lib.Lib lib;\n}\n")
	r := e.jk(app, "lock", "-O", "jsonl")
	if r.code != 0 || strings.Contains(r.stdout+r.stderr, "holds no row") {
		t.Errorf("jk lock warns of a version its lock does not hold: %s", r)
	}
	lock := read(t, filepath.Join(app, "jk-lock.toml"))
	if v := lockedVersions(lock, "org.demo:tcnative"); len(v) != 1 || v[0] != "1.1" || strings.Contains(lock, "[[pack.java.unpublished]]") {
		t.Errorf("tcnative at %v, want 1.1 alone with nothing unpublished:\n%s", v, lock)
	}
	if r := e.jk(app, "build"); r.code != 0 {
		t.Errorf("jk build: %s", r)
	}
}

// [java.resolve] lock-platforms is part of what a lock is made of: changed, the lock is out of date for
// each verb that says so, a member's own narrower list too, and the next build that may writes it.
func TestJavaLockPlatformsMakeTheLockStale(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	nativeModule(t, repo)
	host := hostPlatform()
	ws := filepath.Join(root, "ws")
	writeAll(t, filepath.Join(ws, "jk.toml"), "name = \"ws\"\nversion = \"0.1.0\"\n\n[workspace]\nmembers = [\"one\", \"two\"]\n")
	narrow := "\n[java.resolve]\nlock-platforms = [\"" + host + "\"]\n"
	nativeProject(t, ws, "one", repo, "")
	nativeProject(t, ws, "two", repo, "")
	if r := e.jk(ws, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	lockFile := filepath.Join(ws, "jk-lock.toml")
	wide := read(t, lockFile)
	nativeProject(t, ws, "two", repo, narrow)
	for _, args := range [][]string{{"-O", "jsonl", "build"}, {"-O", "jsonl", "sync"}, {"-O", "jsonl", "test"}} {
		if r := e.runEnv(ws, []string{"CI=true"}, args...); !strings.Contains(r.stdout, "jk-lock.toml is out of date") {
			t.Errorf("jk %v after a member narrowed its platforms: want the lock said to be out of date, got %s", args, r)
		}
	}
	if read(t, lockFile) != wide {
		t.Fatal("a CI job wrote the lock")
	}
	if r := e.jk(ws, "build"); r.code != 0 {
		t.Fatalf("jk build: %s", r)
	}
	lock := read(t, lockFile)
	if one, two := lockSection(t, lock, "one"), lockSection(t, lock, "two"); lock == wide || len(lockedPlatforms(one)) != 6 || len(lockedPlatforms(two)) != 1 {
		t.Errorf("one takes every platform and two %s alone:\n%s", host, lock)
	}
	if r := e.jk(ws, "lock"); r.code != 0 || read(t, lockFile) != lock {
		t.Errorf("a second jk lock moved the lock: %s", r)
	}
}

// remoteRepository serves the Maven layout under repo, with a .sha256 beside each file, to e's children
// as http://repo.example.invalid/, a remote repository reached through the server as a proxy: what jk
// remembers of a loopback one goes with its port. The returned func lists the paths asked for.
func remoteRepository(t *testing.T, e *env, repo string) (*httptest.Server, func() []string) {
	t.Helper()
	if err := filepath.WalkDir(repo, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			writeAll(t, p+".sha256", sha256File(t, p))
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var asked []string
	files := http.FileServer(http.Dir(repo))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.URL.Path)
		mu.Unlock()
		files.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	e.vars = append(e.vars, "HTTP_PROXY="+srv.URL, "http_proxy="+srv.URL, "NO_PROXY=", "no_proxy=")
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(asked)
	}
}

// What an offline jk lock leaves out is about the package, not the member: two members that take it
// give one warning.
func TestJavaOfflineLeftOutPlatformIsSaidOnce(t *testing.T) {
	e := javaEnv(t)
	e.vars = append(e.vars, "JK_PACK_JAVA_OFFLINE=0")
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	nativeModule(t, repo)
	missing := "windows-arm64"
	if hostPlatform() == missing {
		missing = "darwin-amd64"
	}
	if err := os.Remove(filepath.Join(repo, "org/demo/tcnative/1.0", "tcnative-1.0-"+platformClassifiers[missing]+".jar")); err != nil {
		t.Fatal(err)
	}
	srv, _ := remoteRepository(t, e, repo)
	dir := filepath.Join(root, "ws")
	writeAll(t, filepath.Join(dir, "jk.toml"), `name = "ws"
version = "0.1.0"

[java]
group = "com.example"
version = 25

[workspace]
members = ["app", "lib"]

[java.repositories.fixtures]
url = "http://repo.example.invalid/"
allow-insecure = true
groups = ["org.demo"]
`)
	for _, m := range []string{"app", "lib"} {
		writeAll(t, filepath.Join(dir, m, "jk.toml"), "name = \""+m+"\"\n\n[java.dependencies]\ntcnative = \"org.demo:tcnative:1.0\"\n")
		writeAll(t, filepath.Join(dir, m, "src/main/java", m, "Use.java"), "package "+m+";\n\npublic final class Use {}\n")
	}
	if r := e.jk(dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock online: %s", r)
	}
	lockFile := filepath.Join(dir, "jk-lock.toml")
	online := read(t, lockFile)
	for _, m := range []string{"app", "lib"} {
		if !strings.Contains(lockSection(t, online, m), "org.demo:tcnative") {
			t.Fatalf("%s locks no tcnative:\n%s", m, online)
		}
	}
	e.stopDaemon()
	srv.Close()

	for _, args := range [][]string{{"lock", "-F", "--offline"}, {"-O", "jsonl", "lock", "-F", "--offline"}} {
		r := e.jk(dir, args...)
		if n := strings.Count(r.stdout+r.stderr, "holds no row of org.demo:tcnative 1.0 for "+missing+":"); r.code != 0 || n != 1 {
			t.Errorf("jk %v said the platform left out %d times, want once: %s", args, n, r)
		}
	}
	if got := read(t, lockFile); got != online {
		t.Errorf("the offline lock differs:\n%s\nwas:\n%s", got, online)
	}
}

// hostPlatform is this machine's <os>-<arch> as a lock names it.
func hostPlatform() string {
	return runtime.GOOS + "-" + runtime.GOARCH
}
