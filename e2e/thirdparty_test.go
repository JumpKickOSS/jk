package e2e

import (
	"archive/zip"
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/release/dist"
)

// sdkVersion is the version TestJavaThirdPartyPlugin publishes the pack's own plugin SDK under in
// its private Maven repository: the SDK a third-party plugin compiles against and forks with.
const sdkVersion = "0.74.0"

// seedPluginSDK lays the plugin SDK into repo, a directory in Maven's layout the test serves as
// JumpKick's repository (JK_OFFICIAL_REPO_URL: the cc.jumpkick group resolves from that repository
// only), as cc.jumpkick:jk-plugin-sdk and cc.jumpkick:jk-host at sdkVersion, so a plugin project
// compiles against them and a consumer's lock pins them as the plugin's SDK floor, offline. Where
// the Java tree's build left the SDK's jars and POMs (packs/java/assemble.sh), they are staged as a
// release stages them (jk-dist sdk), so the POM a plugin author's build reads is the one the release
// would publish: jk-plugin-sdk 0.70.0 and 0.70.1 shipped a POM that lost jk-host, and a plugin
// project naming only the SDK failed its tests (JK-SKECW). Otherwise the jars the pack ships
// (packs/java/lib), jk-plugin-sdk's POM naming jk-host as the published one does, each file with
// the .sha1, .md5 and .sha256 the repository serves beside it and the artifact's
// maven-metadata.xml, as the release publishes them (jk refuses a file with no checksum: a CI job
// that unpacks the assembled pack, with no Java tree build, staged none).
func seedPluginSDK(t *testing.T, repo string) {
	t.Helper()
	seedPluginSDKAt(t, repo, sdkVersion)
}

// seedPluginSDKAt is seedPluginSDK at version.
func seedPluginSDKAt(t *testing.T, repo, version string) {
	t.Helper()
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(root, "packs", "java", "jvm", "target", "shared")
	mods := map[string]string{"jk-host": filepath.Join(shared, "host"), "jk-plugin-sdk": filepath.Join(shared, "plugin-sdk")}
	built := true
	for a, mod := range mods {
		_, plain := os.Stat(filepath.Join(mod, a+"-"+version+".pom"))
		_, snapshot := os.Stat(filepath.Join(mod, a+"-"+version+"-SNAPSHOT.pom"))
		built = built && (plain == nil || snapshot == nil)
	}
	if built {
		if _, err := dist.StageSDK(context.Background(), dist.SDKOptions{Version: version, Modules: mods, Out: repo, AllowSnapshot: true}); err != nil {
			t.Fatalf("staging the SDK the Java tree built, as a release does: %v", err)
		}
		return
	}
	seedPluginSDKFromLib(t, repo, version, filepath.Join(root, "packs", "java", "lib"))
}

// seedPluginSDKFromLib is seedPluginSDKAt from the jars of the assembled pack's lib.
func seedPluginSDKFromLib(t *testing.T, repo, version, lib string) {
	t.Helper()
	for _, a := range []string{"jk-plugin-sdk", "jk-host"} {
		matches, _ := filepath.Glob(filepath.Join(lib, a+"-*.jar"))
		var jar string
		for _, m := range matches {
			if !strings.Contains(filepath.Base(m), "sources") {
				jar = m
			}
		}
		if jar == "" {
			t.Skipf("the Java pack's lib holds no %s jar", a)
		}
		dir := filepath.Join(repo, "cc", "jumpkick", a, version)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(jar)
		if err != nil {
			t.Fatal(err)
		}
		deps := ""
		if a == "jk-plugin-sdk" {
			deps = `<dependencies><dependency><groupId>cc.jumpkick</groupId><artifactId>jk-host</artifactId><version>` + version + `</version></dependency></dependencies>`
		}
		pom := `<?xml version="1.0" encoding="UTF-8"?>
<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion>
<groupId>cc.jumpkick</groupId><artifactId>` + a + `</artifactId><version>` + version + `</version>` + deps + `</project>
`
		meta, err := dist.MavenMetadata(a, version, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range []struct {
			dir, name string
			b         []byte
		}{{dir, a + "-" + version + ".jar", b}, {dir, a + "-" + version + ".pom", []byte(pom)}, {filepath.Dir(dir), "maven-metadata.xml", meta}} {
			if err := dist.WriteWithSums(f.dir, f.name, f.b); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// The SDK staged from the pack's lib is laid out as the release publishes it: every jar, POM and
// maven-metadata.xml with a .sha1, .md5 and .sha256 of its bytes beside it (without them jk refuses
// the SDK: "the repository publishes no .sha256, .sha1 or .md5").
func TestPluginSDKFromLibHasChecksums(t *testing.T) {
	lib, repo := t.TempDir(), t.TempDir()
	for _, n := range []string{"jk-plugin-sdk-9.9.9.jar", "jk-plugin-sdk-9.9.9-sources.jar", "jk-host-9.9.9.jar"} {
		write(t, filepath.Join(lib, n), n)
	}
	seedPluginSDKFromLib(t, repo, "1.2.3", lib)
	var files []string
	err := filepath.WalkDir(repo, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !strings.HasSuffix(p, ".sha1") && !strings.HasSuffix(p, ".md5") && !strings.HasSuffix(p, ".sha256") {
			files = append(files, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 6 { // two artifacts: jar, POM, maven-metadata.xml
		t.Fatalf("staged %v", files)
	}
	for _, f := range files {
		if got, want := strings.TrimSpace(read(t, f+".sha256")), sha256File(t, f); got != want {
			t.Errorf("%s.sha256 = %q, want %q", f, got, want)
		}
		for _, ext := range []string{".sha1", ".md5"} {
			if _, err := os.Stat(f + ext); err != nil {
				t.Errorf("%s: no %s", f, ext)
			}
		}
	}
	if !strings.Contains(read(t, filepath.Join(repo, "cc", "jumpkick", "jk-plugin-sdk", "1.2.3", "jk-plugin-sdk-1.2.3.pom")), "<artifactId>jk-host</artifactId>") {
		t.Error("jk-plugin-sdk's POM does not name jk-host")
	}
}

// A third-party build plugin, built in the test from its sources against the plugin SDK, used by a
// second project that pins its jar by path and sha256. Its code never runs untrusted: the build
// stops naming the plugin, its pin and the exact `jk trust plugin` command, and no JVM loaded the
// plugin's class (its static initialiser leaves a mark in the fork's user.home). Trusted, its step
// runs beside the pack and the consumer's program prints what it wrote. A rebuilt jar no longer
// matches the pin; pinned anew, its digest is untrusted again; a jar or a trust list rewritten in
// place (size and modification time kept) right after a fully cached build refuses the very next
// build; a revoke refuses the next build even though every action of it is cached; a declared plugin
// taking a name of one of jk's own plugins is refused as its manifest is read.
func TestJavaThirdPartyPlugin(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "jumpkick-repo")
	seedPluginSDK(t, repo)
	e := javaEnv(t)
	e.vars = append(e.vars, "JK_OFFICIAL_REPO_URL="+fileURL(repo)+"/")
	work := fixture(t, "javaplugin")
	plugin, consumer := filepath.Join(work, "hello-plugin"), filepath.Join(work, "consumer")
	mark := filepath.Join(e.user, "hello-plugin-ran")
	ran := func() bool { _, err := os.Stat(mark); return err == nil }

	if r := firstJavaBuild(t, e, plugin, "build"); r.code != 0 {
		t.Fatalf("plugin build: %s", r)
	}
	// The plugin's own test ran in its author's build, on a JVM jk's test runner started through
	// the SDK's worker host, which loaded the plugin (its service file is on the test class path):
	// the mark is that JVM's. Cleared, so what follows is about the consumer's builds alone.
	if !ran() {
		t.Fatal("the plugin's own test JVM left no mark: did its test run?")
	}
	if err := os.Remove(mark); err != nil {
		t.Fatal(err)
	}
	jar := filepath.Join(plugin, "target", "hello-plugin-0.1.0-SNAPSHOT.jar")
	sha := sha256File(t, jar)
	// A plugin's jar names the worker host as its entry point, as the Java-only jk's does: the same
	// sources make the same bytes under either, so one sha256 pins both.
	if mf := string(zipEntry(t, jar, "META-INF/MANIFEST.MF")); !strings.Contains(mf, "Main-Class: cc.jumpkick.plugin.process.PluginMain") {
		t.Errorf("the plugin's jar names no worker host:\n%s", mf)
	}
	manifest := filepath.Join(consumer, "jk.toml")
	pin := func(digest string) {
		b, err := os.ReadFile(manifest)
		if err != nil {
			t.Fatal(err)
		}
		text := string(b)
		i := strings.Index(text, `sha256 = "`) + len(`sha256 = "`)
		j := i + strings.Index(text[i:], `"`)
		write(t, manifest, text[:i]+digest+text[j:])
	}
	pin(sha)

	// Untrusted: refused, naming the plugin, its digest and the command; nothing of it ran.
	r := e.jk(consumer, "build")
	if r.code == 0 || !strings.Contains(r.stderr+r.stdout, "jk trust plugin sha256:"+sha) || !strings.Contains(r.stderr+r.stdout, "not trusted") {
		t.Fatalf("untrusted plugin: want a refusal naming jk trust plugin sha256:%s\n%s", sha, r)
	}
	if ran() {
		t.Fatal("the untrusted plugin's code ran")
	}

	// Trusted: its step writes greeting.txt into the consumer's resources.
	if r := e.jk(consumer, "trust", "plugin", "sha256:"+sha); r.code != 0 {
		t.Fatalf("trust plugin: %s", r)
	}
	if r := e.jk(consumer, "build"); r.code != 0 {
		t.Fatalf("trusted build: %s", r)
	}
	if !ran() {
		t.Error("the trusted plugin never ran")
	}
	if r := e.jk(consumer, "run"); r.code != 0 || !strings.Contains(r.stdout, "Hello from a jk plugin") {
		t.Fatalf("run: %s", r)
	}
	// A second build replays the step: the plugin is not forked again.
	_ = os.Remove(mark)
	if r := e.jk(consumer, "build"); r.code != 0 {
		t.Fatalf("no-op build: %s", r)
	}
	if ran() {
		t.Error("the no-op build forked the plugin again")
	}

	// A trust list another account may write trusts nothing (JK-Q69V6): jkd, not the pack, checks
	// it (mode on POSIX, ACL on Windows) and hands the pack only what a private list holds, so the
	// member's next plan is refused naming the file and who may write it; made private again, the
	// build runs. The manifest is rewritten so the member is planned again (a permission change
	// moves neither the list's bytes nor its modification time).
	trustList := filepath.Join(e.home, "state", "trusted-plugins.toml")
	openToOthers(t, trustList)
	replan := func() {
		b, err := os.ReadFile(manifest)
		if err != nil {
			t.Fatal(err)
		}
		write(t, manifest, string(b)+"\n")
	}
	replan()
	r = e.jk(consumer, "build")
	if out := r.stderr + r.stdout; r.code == 0 || !strings.Contains(out, "not trusted") || !strings.Contains(out, trustList) ||
		!strings.Contains(out, othersPrincipal) || !strings.Contains(out, "jk trusts nothing") {
		t.Fatalf("a trust list others may write: want a refusal naming %s and %s\n%s", trustList, othersPrincipal, r)
	}
	for _, l := range strings.Split(r.stderr+r.stdout, "\n") {
		if strings.Contains(l, "jk trusts nothing") {
			t.Logf("refused: %s", strings.TrimSpace(l))
			break
		}
	}
	privateAgain(t, trustList)
	replan()
	if r := e.jk(consumer, "build"); r.code != 0 {
		t.Fatalf("the trust list private again: %s", r)
	}

	// A rebuilt jar (other bytes) no longer matches the pin: refused, nothing ran.
	src := filepath.Join(plugin, "src", "main", "java", "com", "example", "hello", "HelloPlugin.java")
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	write(t, src, strings.Replace(string(b), `greeting + "\n"`, `greeting + "!\n"`, 1))
	if r := e.jk(plugin, "build"); r.code != 0 {
		t.Fatalf("plugin rebuild: %s", r)
	}
	_ = os.Remove(mark) // the plugin's own test JVM's, as after its first build
	sha2 := sha256File(t, jar)
	if sha2 == sha {
		t.Fatal("the rebuilt jar has the old digest")
	}
	r = e.jk(consumer, "build")
	if r.code == 0 || !strings.Contains(r.stderr+r.stdout, "sha256 mismatch") || !strings.Contains(r.stderr+r.stdout, sha2) {
		t.Fatalf("changed jar under the old pin: want a mismatch naming %s\n%s", sha2, r)
	}
	// Pinned anew: another digest, untrusted again.
	pin(sha2)
	r = e.jk(consumer, "build")
	if r.code == 0 || !strings.Contains(r.stderr+r.stdout, "jk trust plugin sha256:"+sha2) {
		t.Fatalf("new digest: want a refusal naming jk trust plugin sha256:%s\n%s", sha2, r)
	}
	if ran() {
		t.Fatal("a plugin of an untrusted digest ran")
	}
	if r := e.jk(consumer, "trust", "plugin", "sha256:"+sha2); r.code != 0 {
		t.Fatalf("trust plugin: %s", r)
	}
	if r := e.jk(consumer, "build"); r.code != 0 {
		t.Fatalf("build after trusting the new digest: %s", r)
	}
	if r := e.jk(consumer, "trust", "list"); r.code != 0 || !strings.Contains(r.stdout, "plugin sha256:"+sha2) {
		t.Errorf("trust list: %s", r)
	}

	// Immediately after a fully cached build (well inside the 50 ms racy window of its end, the
	// plan cache's stamps maybe still settling in the background), a jar rewritten in place with its
	// size and modification time kept refuses the very next build, and so does a revoke written the
	// same way into the trust list.
	immediately := func(file string, edit func([]byte) []byte) (restore func()) {
		t.Helper()
		fi, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		old, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		changed := edit(slices.Clone(old))
		if len(changed) != len(old) || string(changed) == string(old) {
			t.Fatalf("%s: the edit must keep the size and change the bytes", file)
		}
		if err := os.WriteFile(file, changed, fi.Mode()); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(file, fi.ModTime(), fi.ModTime()); err != nil {
			t.Fatal(err)
		}
		return func() {
			if err := os.WriteFile(file, old, fi.Mode()); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(file, fi.ModTime(), fi.ModTime()); err != nil {
				t.Fatal(err)
			}
		}
	}
	if r := e.jk(consumer, "build"); r.code != 0 {
		t.Fatalf("cached build: %s", r)
	}
	restoreJar := immediately(jar, func(b []byte) []byte { b[len(b)/2] ^= 0xff; return b })
	r = e.jk(consumer, "build")
	if r.code == 0 || !strings.Contains(r.stderr+r.stdout, "sha256 mismatch") {
		t.Fatalf("a jar rewritten in place right after a cached build: want a mismatch\n%s", r)
	}
	restoreJar()
	if r := e.jk(consumer, "build"); r.code != 0 {
		t.Fatalf("build with the trusted jar back: %s", r)
	}
	_ = os.Remove(mark)
	trustFile := filepath.Join(e.home, "state", "trusted-plugins.toml")
	_ = immediately(trustFile, func(b []byte) []byte {
		return []byte(strings.Replace(string(b), sha2, strings.Repeat("0", len(sha2)), 1))
	})
	r = e.jk(consumer, "build")
	if r.code == 0 || !strings.Contains(r.stderr+r.stdout, "jk trust plugin sha256:"+sha2) {
		t.Fatalf("a revoke written right after a cached build, size and mtime kept: want a refusal\n%s", r)
	}
	if ran() {
		t.Fatal("the plugin ran after its revoke")
	}
	if r := e.jk(consumer, "trust", "plugin", "sha256:"+sha2); r.code != 0 {
		t.Fatalf("trust plugin again: %s", r)
	}
	if r := e.jk(consumer, "build"); r.code != 0 {
		t.Fatalf("build trusted again: %s", r)
	}

	// Revoked: refused again, though the build's every action is cached.
	if r := e.jk(consumer, "trust", "remove", "sha256:"+sha2); r.code != 0 {
		t.Fatalf("trust remove: %s", r)
	}
	r = e.jk(consumer, "build")
	if r.code == 0 || !strings.Contains(r.stderr+r.stdout, "jk trust plugin sha256:"+sha2) {
		t.Fatalf("revoked: want a refusal\n%s", r)
	}

	// A declared plugin that takes a name of one of jk's own plugins (its alias, or the id and table
	// its jk-plugin.toml declares) is refused as its manifest is read: nothing of it, and nothing of
	// jk's own plugin of that name, runs for it. Its jar holds the descriptor alone.
	claims := []struct{ alias, id string }{{"quarkus", "hello"}, {"hello", "quarkus"}, {"hello", "LINT"}}
	for i, c := range claims {
		dir := filepath.Join(work, fmt.Sprintf("claimer%d", i))
		claimJar := filepath.Join(dir, "claim.jar")
		writeZip(t, claimJar, map[string]string{"jk-plugin.toml": "[plugin]\nid = \"" + c.id + "\"\ntable = \"" +
			c.id + "\"\nversion = \"0.1.0\"\nsdk = \"" + sdkVersion + "\"\njk-compat = \">=0.13\"\n\n[code]\nprotocol-prefix = \"##C:\"\n"})
		if err := os.MkdirAll(filepath.Join(dir, "src", "main", "java", "demo"), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(dir, "src", "main", "java", "demo", "Main.java"), "package demo;\npublic class Main {}\n")
		write(t, filepath.Join(dir, "jk.toml"), "name = \"claimer\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"demo\"\nversion = 25\n\n[java.plugins]\n"+
			c.alias+" = { path = \"claim.jar\", sha256 = \""+sha256File(t, claimJar)+"\" }\n")
		r := e.jk(dir, "build")
		if r.code == 0 || !strings.Contains(r.stderr+r.stdout, "a name of one of jk's own plugins") ||
			!strings.Contains(r.stderr+r.stdout, "plugin "+c.alias) {
			t.Errorf("a declared plugin taking %q / %q: want a refusal as the manifest is read\n%s", c.alias, c.id, r)
		}
	}
}

// writeZip writes a zip (a jar) at file holding entries, by name.
func writeZip(t *testing.T, file string, entries map[string]string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	names := slices.Sorted(maps.Keys(entries))
	for _, n := range names {
		w, err := z.Create(n)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(entries[n])); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// A third-party plugin whose step declares the repositories input is handed its routes and never
// a login: with none stored for the consumer's repository the step runs and sees it anonymous;
// with one stored (a fake login, in the private home's credential store) the step is refused,
// naming the repository, before anything of the plugin runs. The fake login appears in nothing
// jk printed, nothing under the jk home but the credential store, and nothing in the workspace.
func TestJavaThirdPartyPluginLogins(t *testing.T) {
	const secret = "fake-repo-pw-3e91d7"
	repo := filepath.Join(t.TempDir(), "jumpkick-repo")
	seedPluginSDK(t, repo)
	e := javaEnv(t)
	e.vars = append(e.vars, "JK_OFFICIAL_REPO_URL="+fileURL(repo)+"/")
	// A repository that holds nothing: every request is a 404, asked with a login or not.
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	work := fixture(t, "javaplugin")
	plugin, consumer := filepath.Join(work, "hello-plugin"), filepath.Join(work, "consumer")
	src := filepath.Join(plugin, "src", "main", "java", "com", "example", "hello", "HelloPlugin.java")
	text := read(t, src)
	text = strings.Replace(text, ".inputs(In.config())", ".inputs(In.config(), In.repositories())", 1)
	text = strings.Replace(text, `        exec.label("greeting.txt: " + greeting);`,
		`        StringBuilder routes = new StringBuilder();
        for (var r : exec.repositories()) routes.append(r.id()).append(" anonymous=").append(r.anonymous()).append('\n');
        Files.writeString(exec.outputDir("res").resolve("routes.txt"), routes.toString(), StandardCharsets.UTF_8);
        Files.writeString(Path.of(System.getProperty("user.home"), "hello-step-ran"), "ran\n", StandardCharsets.UTF_8,
                StandardOpenOption.CREATE, StandardOpenOption.APPEND);
        exec.label("greeting.txt: " + greeting);`, 1)
	write(t, src, text)
	if r := firstJavaBuild(t, e, plugin, "build"); r.code != 0 {
		t.Fatalf("plugin build: %s", r)
	}
	jar := filepath.Join(plugin, "target", "hello-plugin-0.1.0-SNAPSHOT.jar")
	sha := sha256File(t, jar)
	manifest := filepath.Join(consumer, "jk.toml")
	m := strings.Replace(read(t, manifest), `sha256 = "SHA256"`, `sha256 = "`+sha+`"`, 1)
	write(t, manifest, m+"\n[java.repositories]\ncorp = { url = \""+srv.URL+"/m2\" }\n")
	if r := e.jk(consumer, "trust", "plugin", "sha256:"+sha); r.code != 0 {
		t.Fatalf("trust plugin: %s", r)
	}
	r := e.jk(consumer, "build")
	if r.code != 0 {
		t.Fatalf("no login stored: %s", r)
	}
	var routes string
	_ = filepath.WalkDir(filepath.Join(consumer, "target"), func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() == "routes.txt" {
			routes = read(t, path)
		}
		return nil
	})
	if !strings.Contains(routes, "corp anonymous=true") {
		t.Fatalf("the step's routes: %q", routes)
	}

	// A login for the repository, as `jk repo login` stores one (owner-only, bound to its origin).
	creds := filepath.Join(e.home, "creds", "repo")
	if err := os.MkdirAll(creds, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(creds, "corp"), []byte("basic "+srv.URL+"\nci\n"+secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The step's own mark (planning may load the trusted plugin's class to describe it).
	mark := filepath.Join(e.user, "hello-step-ran")
	if _, err := os.Stat(mark); err != nil {
		t.Fatalf("the first build's step left no mark: %v", err)
	}
	_ = os.Remove(mark)
	// Another greeting: the step's key moves, so it runs rather than replays.
	write(t, manifest, strings.Replace(read(t, manifest), `greeting = "Hello from a jk plugin"`, `greeting = "Hello again"`, 1))
	r = e.jk(consumer, "build")
	out := r.stdout + r.stderr
	if r.code == 0 || !strings.Contains(out, "needs the login for corp") || !strings.Contains(out, "third-party plugins are not given logins") {
		t.Fatalf("a login stored for the third-party step's repository: want the refusal naming corp\n%s", r)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("the refused step ran")
	}
	jsonl := e.jk(consumer, "build", "-O", "jsonl")
	for what, s := range map[string]string{"the build's output": out, "its event stream": jsonl.stdout + jsonl.stderr} {
		if strings.Contains(s, secret) {
			t.Errorf("%s holds the login", what)
		}
	}
	e.stopDaemon()
	noSecretUnder(t, secret, e.home, filepath.Join(e.home, "creds"))
	noSecretUnder(t, secret, work, "")
}

// noSecretUnder fails the test for every file under root, but those under skip, that holds secret.
func noSecretUnder(t *testing.T, secret, root, skip string) {
	t.Helper()
	n := 0
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if skip != "" && path == skip {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		n++
		if b, err := os.ReadFile(path); err == nil && strings.Contains(string(b), secret) {
			t.Errorf("%s holds the login", path)
		}
		return nil
	})
	if n == 0 {
		t.Errorf("no file under %s was read", root)
	}
}

// A third-party plugin pinned by coordinate (`coordinate = "g:a:v"` with its jar's sha256), served by
// a repository the consumer declares, with a jar of its own on its runtime classpath (hello-extra,
// from its POM) besides the plugin SDK. `jk build` fetches the plugin at the pinned bytes, pins it and
// its closure in jk-lock.toml (each jar by digest), and runs it once trusted. On a fresh machine the
// committed lock builds frozen (the lock is not rewritten) and then offline. A repository that
// re-publishes a jar of the closure under the same version, or the plugin's own jar, is refused on a
// machine that fetches it, naming the pin and the remedy, and nothing of the plugin runs.
func TestJavaThirdPartyPluginByCoordinate(t *testing.T) {
	sdkRepo := filepath.Join(t.TempDir(), "jumpkick-repo")
	seedPluginSDK(t, sdkRepo)
	newHome := func() *env {
		e := javaEnv(t)
		e.vars = append(e.vars, "JK_OFFICIAL_REPO_URL="+fileURL(sdkRepo)+"/")
		return e
	}
	e := newHome()
	work := fixture(t, "javaplugin")
	plugin, consumer := filepath.Join(work, "hello-plugin"), filepath.Join(work, "consumer")
	if r := firstJavaBuild(t, e, plugin, "build"); r.code != 0 {
		t.Fatalf("plugin build: %s", r)
	}
	pluginJar, err := os.ReadFile(filepath.Join(plugin, "target", "hello-plugin-0.1.0-SNAPSHOT.jar"))
	if err != nil {
		t.Fatal(err)
	}
	acme := filepath.Join(t.TempDir(), "acme")
	publish := func(a, v string, jar []byte, deps string) string {
		t.Helper()
		dir := filepath.Join(acme, "com", "example", a, v)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		pom := `<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion><groupId>com.example</groupId><artifactId>` +
			a + `</artifactId><version>` + v + `</version><dependencies>` + deps + `</dependencies></project>`
		for name, b := range map[string][]byte{a + "-" + v + ".jar": jar, a + "-" + v + ".pom": []byte(pom)} {
			if err := dist.WriteWithSums(dir, name, b); err != nil {
				t.Fatal(err)
			}
		}
		return filepath.Join(dir, a+"-"+v+".jar")
	}
	dep := func(g, a, v string) string {
		return `<dependency><groupId>` + g + `</groupId><artifactId>` + a + `</artifactId><version>` + v + `</version></dependency>`
	}
	extraJar := func(text string) []byte {
		t.Helper()
		f := filepath.Join(t.TempDir(), "extra.jar")
		writeZip(t, f, map[string]string{"extra.txt": text})
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	extraBytes := extraJar("the extra the plugin was published with")
	extra := publish("hello-extra", "1.0", extraBytes, "")
	pluginDeps := dep("com.example", "hello-extra", "1.0") + dep("cc.jumpkick", "jk-plugin-sdk", sdkVersion)
	published := publish("hello-plugin", "0.1.0", pluginJar, pluginDeps)
	sha, extraSha := sha256File(t, published), sha256File(t, extra)

	manifest := filepath.Join(consumer, "jk.toml")
	m := read(t, manifest)
	pathPin := `hello = { path = "../hello-plugin/target/hello-plugin-0.1.0-SNAPSHOT.jar", sha256 = "SHA256" }`
	if !strings.Contains(m, pathPin) {
		t.Fatalf("the consumer fixture no longer pins the plugin by path:\n%s", m)
	}
	m = strings.Replace(m, pathPin, `hello = { coordinate = "com.example:hello-plugin:0.1.0", sha256 = "`+sha+`" }`, 1)
	write(t, manifest, m+"\n[java.repositories.acme]\nurl = \""+fileURL(acme)+"\"\n")

	trust := func(e *env) {
		t.Helper()
		if r := e.jk(consumer, "trust", "plugin", "sha256:"+sha); r.code != 0 {
			t.Fatalf("trust plugin: %s", r)
		}
	}
	trust(e)
	if r := e.jk(consumer, "build"); r.code != 0 {
		t.Fatalf("a plugin pinned by coordinate, trusted: %s", r)
	}
	if r := e.jk(consumer, "run"); r.code != 0 || !strings.Contains(r.stdout, "Hello from a jk plugin") {
		t.Fatalf("run: %s", r)
	}
	lockFile := filepath.Join(consumer, "jk-lock.toml")
	lock := read(t, lockFile)
	for _, want := range []string{`name = "com.example:hello-plugin"`, `checksum = "sha256:` + sha + `"`, `"com.example:hello-extra:1.0 sha256:` + extraSha + `"`, `"cc.jumpkick:jk-plugin-sdk:` + sdkVersion + ` sha256:`} {
		if !strings.Contains(lock, want) {
			t.Errorf("jk-lock.toml pins no %s:\n%s", want, lock)
		}
	}

	// A lost line of the closure leaves a list that reads as a whole one, over which the plugin would
	// fork without its jar: refused, and jk lock resolves the closure again.
	line := `"com.example:hello-extra:1.0 sha256:` + extraSha + `"`
	short := regexp.MustCompile(`(, )?\s*`+regexp.QuoteMeta(line)+`,?`).ReplaceAllString(lock, "")
	if short == lock {
		t.Fatalf("no closure line %s to lose", line)
	}
	write(t, lockFile, short)
	if r := e.jk(consumer, "build"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "are not the ones jk wrote") {
		t.Errorf("a build over a closure short of a jar: %s", r)
	}
	if r := e.jk(consumer, "lock"); r.code != 0 {
		t.Fatalf("jk lock over a closure short of a jar: %s", r)
	}
	if got := read(t, lockFile); got != lock {
		t.Fatalf("jk lock did not write the closure back whole:\n%s", got)
	}

	// Another machine, the committed lock: frozen (the lock is not rewritten), then offline.
	f := newHome()
	trust(f)
	if r := f.jk(consumer, "build"); r.code != 0 {
		t.Fatalf("a fresh home, the committed lock: %s", r)
	}
	if got := read(t, lockFile); got != lock {
		t.Errorf("a frozen build rewrote the lock:\n%s", got)
	}
	write(t, filepath.Join(consumer, "src", "main", "java", "demo", "Greeter.java"),
		read(t, filepath.Join(consumer, "src", "main", "java", "demo", "Greeter.java"))+"\n")
	if r := f.jk(consumer, "build", "--offline"); r.code != 0 {
		t.Fatalf("offline, every jar in the store: %s", r)
	}
	f.stopDaemon()

	// The repository re-publishes hello-extra 1.0 with other bytes (and checksums that match them).
	refused := func(what string, wants ...string) {
		t.Helper()
		g := newHome()
		trust(g)
		mark := filepath.Join(g.user, "hello-plugin-ran")
		r := g.jk(consumer, "build")
		out := r.stdout + r.stderr
		if r.code == 0 {
			t.Fatalf("%s: the build passed\n%s", what, r)
		}
		for _, w := range wants {
			if !strings.Contains(out, w) {
				t.Errorf("%s: the refusal does not say %q\n%s", what, w, r)
			}
		}
		if _, err := os.Stat(mark); err == nil {
			t.Errorf("%s: the plugin ran", what)
		}
		if got := read(t, lockFile); got != lock {
			t.Errorf("%s: the refused build rewrote the lock:\n%s", what, got)
		}
		g.stopDaemon()
	}
	publish("hello-extra", "1.0", extraJar("other bytes under the same version"), "")
	refused("a re-published jar of the closure", "jk-lock.toml pins com.example:hello-extra:1.0", extraSha, "other bytes",
		"jk update com.example:hello-plugin")
	publish("hello-extra", "1.0", extraBytes, "")

	// The plugin's own jar re-published: one byte of it changed.
	swapped := slices.Clone(pluginJar)
	swapped[len(swapped)/2] ^= 0xff
	publish("hello-plugin", "0.1.0", swapped, pluginDeps)
	refused("a re-published plugin jar", "pins com.example:hello-plugin:0.1.0 at sha256 "+sha, "other bytes", "jk lock")

	// jk lock that resolves the closure again never writes it short of an SDK jar: not one that could
	// not be asked for (offline, the SDK's repository not on this machine), nor one no repository
	// serves. The plugin's POM names no SDK here, so its floor is what asks.
	publish("hello-plugin", "0.1.0", pluginJar, dep("com.example", "hello-extra", "1.0"))
	unlocked := func(what, coordinate string, vars ...string) {
		t.Helper()
		g := newHome()
		g.vars = append(g.vars, vars...)
		trust(g)
		write(t, lockFile, short)
		r := g.jk(consumer, "lock")
		if out := r.stdout + r.stderr; r.code == 0 || !strings.Contains(out, "plugin hello") || !strings.Contains(out, coordinate) {
			t.Errorf("%s: want jk lock to fail naming plugin hello and %s, got %s", what, coordinate, r)
		}
		if got := read(t, lockFile); got != short {
			t.Errorf("%s: the failed jk lock wrote the lock:\n%s", what, got)
		}
		g.stopDaemon()
	}
	unlocked("offline", "cc.jumpkick:jk-plugin-sdk:"+sdkVersion, "JK_OFFICIAL_REPO_URL=http://127.0.0.1:1/", "JK_PACK_JAVA_OFFLINE=1")
	hosts, _ := filepath.Glob(filepath.Join(sdkRepo, "cc", "jumpkick", "jk-host", "*", "*.jar"))
	for _, h := range hosts {
		if err := os.Remove(h); err != nil {
			t.Fatal(err)
		}
	}
	unlocked("no repository serves it", "cc.jumpkick:jk-host:"+sdkVersion)
}
