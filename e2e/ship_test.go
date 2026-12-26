package e2e

import (
	"archive/zip"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/packs/java/javatest"
)

// The made-up login of the test repository: no real credential, written only to the test's
// private jkd home.
const (
	shipUser = "publish-bot"
	shipPass = "not-a-real-secret-42"
	shipKey  = "test-passphrase-only"
)

// loopbackRepo is a Maven repository on loopback that takes PUTs with the made-up login only.
type loopbackRepo struct {
	srv   *httptest.Server
	mu    sync.Mutex
	files map[string][]byte
	anon  int // requests that came without the login
}

func newLoopbackRepo(t *testing.T) *loopbackRepo {
	r := &loopbackRepo{files: map[string][]byte{}}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if u, p, ok := q.BasicAuth(); !ok || u != shipUser || p != shipPass {
			r.anon++
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch q.Method {
		case http.MethodPut:
			b, _ := io.ReadAll(q.Body)
			r.files[q.URL.Path] = b
			w.WriteHeader(http.StatusCreated)
		case http.MethodGet, http.MethodHead:
			b, ok := r.files[q.URL.Path]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write(b)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *loopbackRepo) paths() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for p := range r.files {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// testKey makes an RSA signing key in a GnuPG home of the test's own and exports its armored
// secret key; it skips without gpg. The returned verify checks a detached signature.
func testKey(t *testing.T, dir string) (keyFile string, verify func(sig, data []byte) error) {
	t.Helper()
	gpg, err := exec.LookPath("gpg")
	if err != nil {
		t.Skip("no gpg to make a test signing key")
	}
	home := filepath.Join(dir, "gnupg")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	run := func(stdin []byte, args ...string) []byte {
		t.Helper()
		cmd := exec.Command(gpg, append([]string{"--homedir", home, "--batch", "--pinentry-mode", "loopback", "--passphrase", shipKey}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GNUPGHOME=" + home}
		if stdin != nil {
			cmd.Stdin = strings.NewReader(string(stdin))
		}
		out, err := cmd.Output()
		if err != nil {
			var stderr string
			if ee, ok := err.(*exec.ExitError); ok {
				stderr = string(ee.Stderr)
			}
			t.Fatalf("gpg %v: %v\n%s", args, err, stderr)
		}
		return out
	}
	t.Cleanup(func() {
		_ = exec.Command("gpgconf", "--homedir", home, "--kill", "all").Run()
	})
	run(nil, "--quick-gen-key", "jk e2e <e2e@example.invalid>", "rsa2048", "sign", "never")
	keyFile = filepath.Join(dir, "signing-key.asc")
	if err := os.WriteFile(keyFile, run(nil, "--armor", "--export-secret-keys"), 0o600); err != nil {
		t.Fatal(err)
	}
	return keyFile, func(sig, data []byte) error {
		s := filepath.Join(dir, "v.asc")
		d := filepath.Join(dir, "v.bin")
		if err := os.WriteFile(s, sig, 0o600); err != nil {
			return err
		}
		if err := os.WriteFile(d, data, 0o600); err != nil {
			return err
		}
		cmd := exec.Command(gpg, "--homedir", home, "--batch", "--verify", s, d)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GNUPGHOME=" + home}
		if out, err := cmd.CombinedOutput(); err != nil {
			return &verifyError{string(out)}
		}
		return nil
	}
}

type verifyError struct{ out string }

func (e *verifyError) Error() string { return "gpg --verify: " + e.out }

// TestJavaShip is what a library author ships, through the real jk and jkd: jk install writes
// the jar, its POM and the sources jar into the (private) Maven local repository under jk's slot
// policy; jk publish builds the javadoc jar, signs every file with a key the test generated, and
// sends each with its checksums through jkd's fetch/put to a loopback repository, under the login
// jkd holds for the repository's realm (refused, naming the realm, before jkd holds one); a dry
// run to Maven Central writes the Portal's bundle and sends nothing.
func TestJavaShip(t *testing.T) {
	var stores javatest.Stores
	e := javaEnvWith(t, func(dir string) javatest.Stores {
		stores = javatest.Seed(t, dir, nil)
		return stores
	})
	repo := newLoopbackRepo(t)
	keyFile, verify := testKey(t, t.TempDir())
	dir := fixture(t, "javaapp")
	toml, err := os.ReadFile(filepath.Join(dir, "jk.toml"))
	if err != nil {
		t.Fatal(err)
	}
	manifest := string(toml) + `
[java.publish]
repository = "corp"
url = "https://example.invalid/app"

[[java.publish.licenses]]
name = "Apache-2.0"

[publish]
key-file = "` + filepath.ToSlash(keyFile) + `"

[java.repositories.corp]
url = "` + repo.srv.URL + `/maven/"
groups = ["com.corp.none"]
`
	write(t, filepath.Join(dir, "jk.toml"), manifest)

	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build -S: %s", r)
	}
	// jk install: into JK_M2_LOCAL, the private Maven repository, as the next release's snapshot
	// (outside git, only jk publish and jk release ship the declared version).
	r := e.jk(dir, "install")
	if r.code != 0 {
		t.Fatalf("jk install: %s", r)
	}
	slot := filepath.Join(stores.M2, "com", "example", "app", "0.1.0-SNAPSHOT")
	for _, f := range []string{"app-0.1.0-SNAPSHOT.jar", "app-0.1.0-SNAPSHOT.pom", "app-0.1.0-SNAPSHOT-sources.jar", "app-0.1.0-SNAPSHOT.jar.sha1", "_remote.repositories"} {
		if _, err := os.Stat(filepath.Join(slot, f)); err != nil {
			t.Errorf("jk install left no %s: %v\n%s", f, err, r)
		}
	}
	pom, _ := os.ReadFile(filepath.Join(slot, "app-0.1.0-SNAPSHOT.pom"))
	for _, want := range []string{"<artifactId>app</artifactId>", "<version>0.1.0-SNAPSHOT</version>", "<artifactId>commons-lang3</artifactId>", "<version>3.21.0</version>", "<url>https://example.invalid/app</url>"} {
		if !strings.Contains(string(pom), want) {
			t.Errorf("the installed POM has no %s:\n%s", want, pom)
		}
	}
	// A second install of the same bytes is no change; the sources jar is a cache hit.
	r = e.jk(dir, "-O", "jsonl", "install")
	if r.code != 0 {
		t.Fatalf("second jk install: %s", r)
	}
	if st := stepStatuses(t, r.stdout); st[". app:java:sources"] != "cached" && st[". app:java:sources"] != "restored" {
		t.Errorf("the sources jar was not a cache hit on the second install: %v", st)
	}

	// jk publish before jkd holds a login: refused by the repository, the error names the realm.
	r = e.run(dir, []string{"JK_GPG_PASSPHRASE=" + shipKey}, filepath.Join(bin, exe("jk")), "publish")
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, "realm corp") {
		t.Fatalf("jk publish without a login: %s", r)
	}
	if strings.Contains(r.stdout+r.stderr, shipKey) {
		t.Errorf("the passphrase reached the output:\n%s", r)
	}
	// The login in jkd's store, bound to the repository's origin: jk repo login, the password on
	// stdin.
	e.stdin = shipPass
	r = e.jk(dir, "repo", "login", "corp", "--url", repo.srv.URL+"/maven", "-s", shipUser)
	e.stdin = ""
	if r.code != 0 || strings.Contains(r.stdout+r.stderr, shipPass) {
		t.Fatalf("jk repo login: %s", r)
	}
	// The daemon this publish spawns inherits the shell's environment, passphrase and all, as a
	// user who exports it would have.
	e.stopDaemon()
	r = e.run(dir, []string{"JK_GPG_PASSPHRASE=" + shipKey}, filepath.Join(bin, exe("jk")), "publish")
	if r.code != 0 {
		t.Fatalf("jk publish: %s\nrepository holds %v", r, repo.paths())
	}
	if strings.Contains(r.stdout+r.stderr, shipPass) || strings.Contains(r.stdout+r.stderr, shipKey) {
		t.Errorf("a secret reached the output:\n%s", r)
	}
	// The passphrase went to the signing action in the job's environment, and into no process
	// jkd keeps running: not jkd, not the pack host, not a worker (SECURITY.md).
	for _, p := range processesOfHome(t, e.home) {
		if strings.Contains(p.environ, "JK_GPG_PASSPHRASE=") {
			t.Errorf("pid %d (%s) holds JK_GPG_PASSPHRASE in its environment", p.pid, p.cmd)
		}
	}
	got := repo.paths()
	t.Logf("jk publish: %v; the repository holds %d files, %d requests came without the login", r.wall, len(got), repo.anon)
	base := "/maven/com/example/app/0.1.0/app-0.1.0"
	// The SBOM pair and the signed SLSA provenance ride beside the jar, as jk's publisher sends them
	// ([publish] sbom and provenance are on by default).
	for _, suffix := range []string{".jar", ".pom", "-sources.jar", "-javadoc.jar", "-cyclonedx.json", "-spdx.json", ".intoto.jsonl"} {
		for _, side := range []string{"", ".asc", ".md5", ".sha1", ".sha256", ".sha512"} {
			if !slices.Contains(got, base+suffix+side) {
				t.Errorf("the repository has no %s%s%s (it has %v)", base, suffix, side, got)
			}
		}
	}
	if !slices.Contains(got, "/maven/com/example/app/maven-metadata.xml") {
		t.Errorf("no artifact metadata: %v", got)
	}
	repo.mu.Lock()
	jar, sig := repo.files[base+".jar"], repo.files[base+".jar.asc"]
	javadoc := repo.files[base+"-javadoc.jar"]
	repo.mu.Unlock()
	if err := verify(sig, jar); err != nil {
		t.Errorf("the jar's signature does not verify against the test key: %v", err)
	}
	if !zipHas(t, javadoc, "index.html") {
		t.Errorf("the javadoc jar has no index.html")
	}

	// The tests run first, as under jk: a failing suite installs and publishes nothing.
	write(t, filepath.Join(dir, "src/test/java/com/example/BrokenTest.java"), `package com.example;

import static org.junit.jupiter.api.Assertions.fail;

import org.junit.jupiter.api.Test;

class BrokenTest {
    @Test
    void breaks() {
        fail("broken on purpose");
    }
}
`)
	sent := len(repo.paths())
	r = e.run(dir, []string{"JK_GPG_PASSPHRASE=" + shipKey}, filepath.Join(bin, exe("jk")), "-O", "jsonl", "publish", "-R", repo.srv.URL+"/other/")
	if r.code == 0 {
		t.Fatalf("jk publish with a failing test succeeded: %s", r)
	}
	if st := stepStatuses(t, r.stdout); st[". app:java:publish"] == "succeeded" || st[". app:java:test"] != "failed" {
		t.Errorf("with a failing test: %v", st)
	}
	if n := len(repo.paths()); n != sent {
		t.Errorf("a publish after a failing test sent %d files", n-sent)
	}
	if err := os.Remove(filepath.Join(dir, "src/test/java/com/example/BrokenTest.java")); err != nil {
		t.Fatal(err)
	}

	// A dry run to Maven Central: the Portal's bundle, signed, with nothing sent.
	before := len(repo.paths())
	r = e.run(dir, []string{"JK_GPG_PASSPHRASE=" + shipKey}, filepath.Join(bin, exe("jk")), "publish", "--dry-run", "-R", "central")
	if r.code != 0 {
		t.Fatalf("jk publish --dry-run -R central: %s", r)
	}
	bundles, _ := filepath.Glob(filepath.Join(dir, "target", "*", "publish", "app-0.1.0-bundle.zip"))
	if len(bundles) == 0 {
		bundles, _ = filepath.Glob(filepath.Join(dir, "target", "publish", "app-0.1.0-bundle.zip"))
	}
	if len(bundles) != 1 {
		t.Fatalf("no Central bundle under target/: %s", r)
	}
	t.Logf("the Central bundle: %s", bundles[0])
	b, err := os.ReadFile(bundles[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{"com/example/app/0.1.0/app-0.1.0.jar", "com/example/app/0.1.0/app-0.1.0.jar.asc",
		"com/example/app/0.1.0/app-0.1.0.pom.sha1", "com/example/app/0.1.0/app-0.1.0-javadoc.jar.md5"} {
		if !zipHas(t, b, entry) {
			t.Errorf("the bundle has no %s", entry)
		}
	}
	if after := len(repo.paths()); after != before {
		t.Errorf("a dry run sent %d files", after-before)
	}
}

func zipHas(t *testing.T, b []byte, name string) bool {
	t.Helper()
	zr, err := zip.NewReader(strings.NewReader(string(b)), int64(len(b)))
	if err != nil {
		t.Errorf("not a zip: %v", err)
		return false
	}
	for _, f := range zr.File {
		if f.Name == name {
			return true
		}
	}
	return false
}

// TestJavaAppOutputs is what an application ships, through the real jk and jkd on a member
// outside a jk workspace: the fat jar, the lib-dir layout and its archive, and the jlink runtime
// image (linked, trained and started by jk's JlinkImage) with its archive. Each is a cached
// action: the second build replays them all.
func TestJavaAppOutputs(t *testing.T) {
	e := javaEnv(t)
	dir := filepath.Join(t.TempDir(), "hello")
	if err := os.MkdirAll(filepath.Join(dir, "src/main/java/hello"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "jk.toml"), `name = "hello"
version = "1.2.0"

[java]
group = "com.example"
version = 25

[java.dependencies]
commons-lang3 = "3.21.0"

[java.application]
main = "hello.Main"
lib-dir = "lib"
assembly = true
jvm-args = ["-Dhello.from=jvm-args"]

[java.jlink]
`)
	write(t, filepath.Join(dir, "src/main/java/hello/Main.java"), `package hello;

import org.apache.commons.lang3.StringUtils;

public final class Main {
    public static void main(String[] args) {
        String from = System.getProperty("hello.from");
        System.out.println("hello " + StringUtils.capitalize(String.join(" ", args)) + (from == null ? "" : " from " + from));
    }
}
`)
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "build", "-S")
	if r.code != 0 {
		t.Fatalf("jk build -S: %s", r)
	}
	st := stepStatuses(t, r.stdout)
	for _, step := range []string{"hello:java:assemble", "hello:java:lib-dir", "hello:java:lib-dir-archive", "hello:java:jlink", "hello:java:jlink-archive"} {
		if st[". "+step] != "succeeded" {
			t.Errorf("%s: %q, want succeeded (steps %v)", step, st[". "+step], st)
		}
	}
	out := filepath.Join(dir, "target")
	find := func(pattern string) string {
		t.Helper()
		m, _ := filepath.Glob(filepath.Join(out, pattern))
		if len(m) == 0 {
			m, _ = filepath.Glob(filepath.Join(out, "*", pattern))
		}
		if len(m) != 1 {
			var all []string
			_ = filepath.Walk(out, func(p string, fi os.FileInfo, _ error) error {
				if fi != nil && !strings.Contains(p, ".state") && strings.Count(strings.TrimPrefix(p, out), string(filepath.Separator)) < 3 {
					all = append(all, strings.TrimPrefix(p, out))
				}
				return nil
			})
			t.Fatalf("%s under %s: %v (target holds %v)", pattern, out, m, all)
		}
		return m[0]
	}
	java := filepath.Join(jdkHome(), "bin", exe("java"))
	for _, jar := range []string{find("hello-1.2.0-SNAPSHOT-all.jar"), find("hello.jar")} {
		b, err := exec.Command(java, "-jar", jar, "fat", "jar").CombinedOutput()
		if err != nil || strings.TrimSpace(string(b)) != "hello Fat jar" {
			t.Errorf("java -jar %s: %v %s", filepath.Base(jar), err, b)
		}
	}
	zipped, err := os.ReadFile(find("hello-1.2.0-SNAPSHOT.zip"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{"hello-1.2.0-SNAPSHOT/hello.jar", "hello-1.2.0-SNAPSHOT/lib/commons-lang3-3.21.0.jar"} {
		if !zipHas(t, zipped, entry) {
			t.Errorf("the lib-dir archive has no %s", entry)
		}
	}
	image := find("hello-jri")
	b, err := exec.Command(filepath.Join(image, "bin", "start"), "linked").CombinedOutput()
	if err != nil || strings.TrimSpace(string(b)) != "hello Linked" {
		t.Errorf("the jlink image's bin/start: %v %s", err, b)
	}
	if _, err := os.Stat(filepath.Join(image, "release")); err != nil {
		t.Errorf("the image holds no JDK runtime: %v", err)
	}
	if runtime.GOOS == "windows" {
		find("hello-1.2.0-SNAPSHOT-windows-*.zip") // the platform archive is a zip there (bin/start.bat)
	} else {
		find("hello-1.2.0-SNAPSHOT-*.tar.gz")
	}
	// jdeps, jlink and the image's training start are processes of their own, leased by jkd for
	// the execution (cost.childBytes), not run unaccounted beside the worker.
	if lb, err := os.ReadFile(transport.Paths(e.home).Log); err != nil || !strings.Contains(string(lb), "hello:java:jlink: leased 1.0 GiB for the processes it starts") {
		t.Errorf("jkd leased nothing for the jlink image's processes (%v):\n%s", err, tail(string(lb), 20))
	}

	r = e.jk(dir, "-O", "jsonl", "build", "-S")
	if r.code != 0 {
		t.Fatalf("second jk build -S: %s", r)
	}
	for step, s := range stepStatuses(t, r.stdout) {
		if s != "cached" && s != "restored" && s != "skipped" {
			t.Errorf("second build: %s %s, want a cache hit", step, s)
		}
	}
	// A restored image starts on its trained cache: its files carry JlinkImage's stamp and the
	// restore keeps them (keepTimes, JK-01Z3N).
	if runtime.GOOS != "windows" {
		if err := os.RemoveAll(image); err != nil {
			t.Fatal(err)
		}
		if r = e.jk(dir, "-O", "jsonl", "build", "-S"); r.code != 0 || stepStatuses(t, r.stdout)[". hello:java:jlink"] == "succeeded" {
			t.Fatalf("jk build -S after the image went: want it restored: %s", r)
		}
		cmd := exec.Command(filepath.Join(image, "bin", "start"), "restored")
		cmd.Env = append(os.Environ(), "JAVA_OPTS=-XX:AOTMode=on -Xlog:aot=error")
		if b, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(b), "hello Restored") || strings.Contains(string(b), "[error") {
			t.Errorf("the restored image's bin/start with its cache required: %v %s", err, b)
		}
	}
	// jk run starts the program as jk's engine does: [java.application] jvm-args before the jar.
	r = e.jk(dir, "run", "--", "run")
	if r.code != 0 || strings.TrimSpace(lastLine(r.stdout)) != "hello Run from jvm-args" {
		t.Errorf("jk run: %s", r)
	}
}

// TestJavaNativeFindsGraalVM: jk native links with the GraalVM the caller's shell names, by
// GRAALVM_HOME alone or by PATH alone, whichever shell started jkd; with neither it says what
// installs one, in verbs jk has. The launcher is a script that writes the binary, so no image is
// linked.
func TestJavaNativeFindsGraalVM(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in launcher is a shell script")
	}
	e := javaEnv(t)
	dir := filepath.Join(t.TempDir(), "hello")
	writeFile(t, filepath.Join(dir, "jk.toml"), "name = \"hello\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.application]\nmain = \"hello.Main\"\n")
	writeFile(t, filepath.Join(dir, "src/main/java/hello/Main.java"), "package hello;\n\npublic final class Main {\n    public static void main(String[] args) {}\n}\n")
	none := []string{"GRAALVM_HOME=", "JK_TOOLCHAIN_DOWNLOAD=false"}
	r := e.run(dir, none, filepath.Join(bin, exe("jk")), "-O", "jsonl", "native")
	if r.code == 0 || !strings.Contains(r.String(), `jk toolchain install jdk \"=graalvm-ce-25\"`) {
		t.Errorf("without a GraalVM: want a failure that says how to install one: %s", r)
	}
	if ran := stepStatuses(t, r.stdout); len(ran) > 0 {
		t.Errorf("without a GraalVM steps ran before the failure: %v", ran)
	}
	path := os.Getenv("PATH")
	for _, c := range []struct{ name, env string }{
		{"one", "GRAALVM_HOME=" + standInGraalVM(t, "one")},
		{"two", "PATH=" + filepath.Join(standInGraalVM(t, "two"), "bin") + string(os.PathListSeparator) + path},
	} {
		if r := e.run(dir, []string{c.env}, filepath.Join(bin, exe("jk")), "native"); r.code != 0 {
			t.Fatalf("jk native with %s: %s", c.env, r)
		}
		if b, err := os.ReadFile(filepath.Join(dir, "target", "hello")); err != nil || string(b) != "linked by "+c.name+"\n" {
			t.Errorf("with %s the binary is %q (%v)", c.env, b, err)
		}
	}
	// One installed where jk looks for JDKs serves with nothing named, and only the image is made
	// again.
	installed := filepath.Join(e.user, ".jdks", "graalvm-ce-25.0.1")
	if err := os.MkdirAll(filepath.Dir(installed), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(standInGraalVM(t, "installed"), installed); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"java", "javac"} {
		writeFile(t, filepath.Join(installed, "bin", tool), "")
	}
	writeFile(t, filepath.Join(installed, "release"), "IMPLEMENTOR=\"GraalVM Community\"\nJAVA_VERSION=\"25.0.1\"\nJAVA_RUNTIME_VERSION=\"25.0.1+8\"\n")
	r = e.run(dir, none, filepath.Join(bin, exe("jk")), "-O", "jsonl", "native")
	if b, err := os.ReadFile(filepath.Join(dir, "target", "hello")); r.code != 0 || err != nil || string(b) != "linked by installed\n" {
		t.Fatalf("with one installed the binary is %q (%v): %s", b, err, r)
	}
	for step, s := range stepStatuses(t, r.stdout) {
		if ran := s == "succeeded"; ran != strings.HasSuffix(step, "java:native") {
			t.Errorf("another GraalVM: %s %s; want the image alone made again", step, s)
		}
	}
}

// standInGraalVM is a GraalVM home whose native-image writes "linked by <name>" as the binary.
func standInGraalVM(t *testing.T, name string) string {
	t.Helper()
	home := filepath.Join(t.TempDir(), name)
	writeFile(t, filepath.Join(home, "release"), "GRAALVM_VERSION=\""+name+"\"\nJAVA_VERSION=\"25\"\n")
	launcher := filepath.Join(home, "bin", "native-image")
	writeFile(t, launcher, "#!/bin/sh\nwhile [ \"$1\" != -o ]; do shift; done\necho linked by "+name+" > \"$2\"\n")
	if err := os.Chmod(launcher, 0o755); err != nil {
		t.Fatal(err)
	}
	return home
}

// TestJavaNativeWorkspace: jk native builds the executable of every program, with a [java.native]
// table or without, and leaves the libraries beside them out; a library alone (or by -m) and a
// workspace with no program are errors naming what to set. jk build makes no executable, not even
// under jk's enabled = "always". The launcher only writes the file it is asked for.
func TestJavaNativeWorkspace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in launcher is a shell script")
	}
	e := javaEnv(t)
	env := []string{"GRAALVM_HOME=" + standInGraalVM(t, "stub")}
	jk := func(dir string, args ...string) result {
		return e.run(dir, env, filepath.Join(bin, exe("jk")), args...)
	}
	dir := filepath.Join(t.TempDir(), "shop")
	java := "\n[java]\ngroup = \"com.example\"\nversion = 25\n"
	member := func(name, toml string) {
		writeFile(t, filepath.Join(dir, name, "jk.toml"), "name = \""+name+"\"\n"+toml)
		writeFile(t, filepath.Join(dir, name, "src/main/java", name, "Main.java"), "package "+name+";\n\npublic final class Main {\n    public static void main(String[] args) {}\n}\n")
	}
	writeFile(t, filepath.Join(dir, "jk.toml"), "name = \"shop\"\nversion = \"1.2.0\"\n\n[workspace]\nmembers = [\"core\", \"api\", \"plain\", \"tabled\"]\n"+java)
	member("core", "")
	member("api", "")
	member("plain", "\n[java.application]\nmain = \"plain.Main\"\n\n[java.dependencies]\ncore.workspace = true\n")
	member("tabled", "\n[java.application]\nmain = \"tabled.Main\"\n\n[java.native]\nenabled = \"always\"\n")
	binary := func(name string) bool {
		b, err := os.ReadFile(filepath.Join(dir, "target", name, name))
		return err == nil && string(b) == "linked by stub\n"
	}

	if r := jk(dir, "build", "-S"); r.code != 0 || binary("tabled") {
		t.Fatalf("jk build makes no native executable: %s", r)
	}
	if r := jk(dir, "native", "-m", "core"); r.code == 0 || !strings.Contains(r.String(), "core: no main class; set [java.application] main or [java.native] main") {
		t.Errorf("a library asked for by -m: %s", r)
	}
	if r := jk(dir, "native"); r.code != 0 || !binary("plain") || !binary("tabled") {
		t.Errorf("jk native: plain %v, tabled %v: %s", binary("plain"), binary("tabled"), r)
	}
	for _, lib := range []string{"core", "api"} {
		if _, err := os.Stat(filepath.Join(dir, "target", lib, lib)); err == nil {
			t.Errorf("the library %s has a native executable", lib)
		}
	}

	writeFile(t, filepath.Join(dir, "jk.toml"), "name = \"shop\"\nversion = \"1.2.0\"\n\n[workspace]\nmembers = [\"core\", \"api\"]\n"+java)
	if r := jk(dir, "native"); r.code == 0 || !strings.Contains(r.String(), "no native executable to build: none of api, core has a main class; set [java.application] main or [java.native] main") {
		t.Errorf("a workspace with no program: %s", r)
	}
}

// TestJavaNativeImage (opt-in: JK_E2E_NATIVE=<a GraalVM home>, minutes and gigabytes): jk build
// leaves the native image out (even with jk's enabled = "always"), jk native links it with the
// GraalVM the caller's GRAALVM_HOME names, and it runs.
func TestJavaNativeImage(t *testing.T) {
	graal := os.Getenv("JK_E2E_NATIVE")
	if graal == "" {
		t.Skip("opt-in: JK_E2E_NATIVE=<GraalVM home> (a native image takes minutes and gigabytes)")
	}
	e := javaEnv(t)
	dir := filepath.Join(t.TempDir(), "hello")
	if err := os.MkdirAll(filepath.Join(dir, "src/main/java/hello"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "jk.toml"), `name = "hello"
version = "1.0.0"

[java]
group = "com.example"
version = 25

[java.application]
main = "hello.Main"

[java.native]
enabled = "always"
`)
	write(t, filepath.Join(dir, "src/main/java/hello/Main.java"), `package hello;

public final class Main {
    public static void main(String[] args) {
        System.out.println("native " + String.join(" ", args));
    }
}
`)
	r := e.run(dir, []string{"GRAALVM_HOME=" + graal}, filepath.Join(bin, exe("jk")), "-O", "jsonl", "build", "-S")
	if r.code != 0 {
		t.Fatalf("jk build -S: %s", r)
	}
	if _, ok := stepStatuses(t, r.stdout)[". hello:java:native"]; ok {
		t.Fatalf("jk build planned the native image")
	}
	r = e.run(dir, []string{"GRAALVM_HOME=" + graal}, filepath.Join(bin, exe("jk")), "native")
	if r.code != 0 {
		t.Fatalf("jk native: %s", r)
	}
	t.Logf("jk native: %v", r.wall)
	if lb, err := os.ReadFile(transport.Paths(e.home).Log); err != nil || !strings.Contains(string(lb), "hello:java:native: leased 4.0 GiB for the processes it starts") {
		t.Errorf("jkd leased nothing for native-image (%v):\n%s", err, tail(string(lb), 20))
	}
	m, _ := filepath.Glob(filepath.Join(dir, "target", "*hello"))
	var exeFile string
	for _, p := range m {
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			exeFile = p
		}
	}
	if exeFile == "" {
		t.Fatalf("no native executable under target/: %v", m)
	}
	b, err := exec.Command(exeFile, "image").CombinedOutput()
	if err != nil || strings.TrimSpace(string(b)) != "native image" {
		t.Errorf("%s: %v %s", exeFile, err, b)
	}
}

// nativeOn is a project on the harness's JDK whose program and test say which Java they run on, its
// manifest ending in native ([java.native] or nothing).
func nativeOn(t *testing.T, native string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "hello")
	writeFile(t, filepath.Join(dir, "jk.toml"), "name = \"hello\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n"+
		"[java.application]\nmain = \"hello.Main\"\n\n[java.test-dependencies]\njunit-jupiter = \"6.1.3\"\n"+native)
	writeFile(t, filepath.Join(dir, "src/main/java/hello/Main.java"), `package hello;

public final class Main {
    public static void main(String[] args) {
        System.out.println(System.getProperty("java.home") + "|" + System.getProperty("java.vm.name"));
    }
}
`)
	writeFile(t, filepath.Join(dir, "src/test/java/hello/MainTest.java"), `package hello;

import static org.junit.jupiter.api.Assertions.assertEquals;

import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;

class MainTest {
    @Test
    void runsOnTheProjectsJdk() throws Exception {
        Path home = Path.of(System.getProperty("java.home"));
        assertEquals(Path.of(System.getenv("WANT_JDK")).toRealPath(), home.toRealPath());
        assertEquals(false, Files.exists(home.resolve("bin/native-image")));
    }
}
`)
	return dir
}

// linksApart runs the project's tests and program, both on the harness's JDK, then jk native,
// which makes the image alone, and the image; it answers jk native's result.
func linksApart(t *testing.T, e *env, dir string, vars []string) result {
	t.Helper()
	jk := filepath.Join(bin, exe("jk"))
	vars = append([]string{"GRAALVM_HOME=", "WANT_JDK=" + jdkHome()}, vars...)
	if r := firstJavaBuildEnv(t, e, dir, vars, "test"); r.code != 0 {
		t.Fatalf("jk test: %s", r)
	}
	r := e.run(dir, vars, jk, "run")
	home, vm, _ := strings.Cut(strings.TrimSpace(lastLine(r.stdout)), "|")
	if real, err := filepath.EvalSymlinks(jdkHome()); r.code != 0 || err != nil || (home != real && home != jdkHome()) || strings.Contains(vm, "Substrate") {
		t.Fatalf("jk run on %s (%s), want %s: %s", home, vm, jdkHome(), r)
	}
	n := e.run(dir, vars, jk, "-O", "jsonl", "native")
	if n.code != 0 {
		t.Fatalf("jk native: %s", n)
	}
	t.Logf("jk native: %v", n.wall)
	for step, s := range stepStatuses(t, n.stdout) {
		if strings.HasSuffix(step, "java:compile") && s == "succeeded" {
			t.Errorf("jk native compiled again: %s", step)
		}
	}
	b, err := exec.Command(filepath.Join(dir, "target", "hello")).CombinedOutput()
	if err != nil || !strings.Contains(string(b), "|Substrate VM") {
		t.Errorf("the image: %v %s", err, b)
	}
	return n
}

// TestJavaNativeRequiredGraalVM (opt-in as TestJavaNativeImage, with an Oracle GraalVM 25): a
// project on another JDK that requires it compiles, tests and runs on its own JDK and links on the
// GraalVM, found where jk looks for JDKs and named by no variable.
func TestJavaNativeRequiredGraalVM(t *testing.T) {
	graal := os.Getenv("JK_E2E_NATIVE")
	if graal == "" {
		t.Skip("opt-in: JK_E2E_NATIVE=<an Oracle GraalVM 25 home> (a native image takes minutes and gigabytes)")
	}
	e := javaEnv(t)
	if err := os.MkdirAll(filepath.Join(e.user, ".jdks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(graal, filepath.Join(e.user, ".jdks", "graalvm-25")); err != nil {
		t.Fatal(err)
	}
	dir := nativeOn(t, "\n[java.native]\ngraal = { vendor = \"graalvm\", version = \"25\", required = true }\n")
	linksApart(t, e, dir, []string{"JK_TOOLCHAIN_DOWNLOAD=false"})
}

// TestJavaNativeDownloadsGraalVM (opt-in: JK_E2E_NETWORK=1 and JK_E2E_NATIVE, about 350 MB each):
// with no GraalVM on the machine, jk native downloads GraalVM Community, named by nothing or
// required by the table, and links with it. One the catalog does not have fails first.
func TestJavaNativeDownloadsGraalVM(t *testing.T) {
	if os.Getenv("JK_E2E_NETWORK") != "1" || os.Getenv("JK_E2E_NATIVE") == "" {
		t.Skip("opt-in: JK_E2E_NETWORK=1 with JK_E2E_NATIVE set (downloads GraalVM Community and links images with it)")
	}
	alone(t)
	required := "\n[java.native]\ngraal = { vendor = \"graalvm-ce\", version = \"%s\", required = true }\n"
	for name, native := range map[string]string{"named by nothing": "", "required": fmt.Sprintf(required, "25")} {
		t.Run(name, func(t *testing.T) {
			e := javaEnv(t)
			e.timeout = 20 * time.Minute
			linksApart(t, e, nativeOn(t, native), nil)
			if got, _ := filepath.Glob(filepath.Join(e.home, "toolchains", "jdk", "graalvm-ce-25*", "bin", "native-image")); len(got) != 1 {
				t.Errorf("GraalVMs in jk's store: %v, want one", got)
			}
		})
	}
	for name, graal := range map[string]string{
		"a version not in the catalog": `{ vendor = "graalvm-ce", version = "25.0.99", required = true }`,
		"a vendor not in the catalog":  `{ vendor = "liberica-nik", version = "25", required = true }`,
	} {
		t.Run(name, func(t *testing.T) {
			e := javaEnv(t)
			dir := nativeOn(t, "\n[java.native]\ngraal = "+graal+"\n")
			r := e.run(dir, []string{"GRAALVM_HOME="}, filepath.Join(bin, exe("jk")), "-O", "jsonl", "native")
			if r.code == 0 || !strings.Contains(r.String(), "GRAALVM_HOME") {
				t.Errorf("want a failure naming the remedy: %s", r)
			}
			if ran := stepStatuses(t, r.stdout); len(ran) > 0 {
				t.Errorf("steps ran before the failure: %v", ran)
			}
			t.Log(r)
		})
	}
}

// homeProcess is a running process whose environment names a jk home.
type homeProcess struct {
	pid          int
	cmd, environ string
}

// processesOfHome is every running process whose environment holds JK_HOME=home (Linux: /proc;
// elsewhere none).
func processesOfHome(t *testing.T, home string) []homeProcess {
	t.Helper()
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var out []homeProcess
	for _, d := range ents {
		pid, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		env, err := os.ReadFile(filepath.Join("/proc", d.Name(), "environ"))
		if err != nil || !strings.Contains("\x00"+string(env)+"\x00", "\x00JK_HOME="+home+"\x00") {
			continue
		}
		cmd, _ := os.ReadFile(filepath.Join("/proc", d.Name(), "cmdline"))
		c := strings.ReplaceAll(string(cmd), "\x00", " ")
		if len(c) > 80 {
			c = c[:80]
		}
		out = append(out, homeProcess{pid: pid, cmd: c, environ: strings.ReplaceAll(string(env), "\x00", "\n")})
	}
	if len(out) == 0 {
		t.Logf("no process of home %s found to check", home)
	}
	return out
}
