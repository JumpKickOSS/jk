package e2e

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// sdkVersion is the version TestJavaThirdPartyPlugin publishes the pack's own plugin SDK under in
// its private Maven repository: the SDK a third-party plugin compiles against and forks with.
const sdkVersion = "0.61.0"

// seedPluginSDK lays the plugin SDK and jk-host jars the pack ships (packs/java/lib) into repo, a
// directory in Maven's layout the test serves as JumpKick's repository (JK_OFFICIAL_REPO_URL: the
// cc.jumpkick group resolves from that repository only), as cc.jumpkick:jk-plugin-sdk and
// cc.jumpkick:jk-host at sdkVersion, each with a POM naming no dependency, so a plugin project
// compiles against them and a consumer's lock pins them as the plugin's SDK floor, offline.
func seedPluginSDK(t *testing.T, repo string) {
	t.Helper()
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	lib := filepath.Join(root, "packs", "java", "lib")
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
		dir := filepath.Join(repo, "cc", "jumpkick", a, sdkVersion)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		copyFile(t, jar, filepath.Join(dir, a+"-"+sdkVersion+".jar"), 0o644)
		write(t, filepath.Join(dir, a+"-"+sdkVersion+".pom"), `<?xml version="1.0" encoding="UTF-8"?>
<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion>
<groupId>cc.jumpkick</groupId><artifactId>`+a+`</artifactId><version>`+sdkVersion+`</version></project>
`)
	}
}

// A third-party build plugin, built in the test from its sources against the plugin SDK, used by a
// second project that pins its jar by path and sha256. Its code never runs untrusted: the build
// stops naming the plugin, its pin and the exact `jk trust plugin` command, and no JVM loaded the
// plugin's class (its static initialiser leaves a mark in the fork's user.home). Trusted, its step
// runs beside the pack and the consumer's program prints what it wrote. A rebuilt jar no longer
// matches the pin; pinned anew, its digest is untrusted again; a revoke refuses the next build even
// though every action of it is cached.
func TestJavaThirdPartyPlugin(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "jumpkick-repo")
	seedPluginSDK(t, repo)
	e := javaEnv(t)
	e.vars = append(e.vars, "JK_OFFICIAL_REPO_URL="+(&url.URL{Scheme: "file", Path: filepath.ToSlash(repo) + "/"}).String())
	work := fixture(t, "javaplugin")
	plugin, consumer := filepath.Join(work, "hello-plugin"), filepath.Join(work, "consumer")
	mark := filepath.Join(e.user, "hello-plugin-ran")
	ran := func() bool { _, err := os.Stat(mark); return err == nil }

	if r := firstJavaBuild(t, e, plugin, "build"); r.code != 0 {
		t.Fatalf("plugin build: %s", r)
	}
	jar := filepath.Join(plugin, "target", "hello-plugin-0.1.0.jar")
	sha := sha256File(t, jar)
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

	// Revoked: refused again, though the build's every action is cached.
	if r := e.jk(consumer, "trust", "remove", "sha256:"+sha2); r.code != 0 {
		t.Fatalf("trust remove: %s", r)
	}
	r = e.jk(consumer, "build")
	if r.code == 0 || !strings.Contains(r.stderr+r.stdout, "jk trust plugin sha256:"+sha2) {
		t.Fatalf("revoked: want a refusal\n%s", r)
	}
}
