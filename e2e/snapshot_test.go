package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// snapshotWorkspace is a Java workspace at version 1.2.3: lib, and app on lib with a fat jar and
// a filtered resource that holds ${project.version}, which its main prints beside lib's word.
func snapshotWorkspace(t *testing.T, version string) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "jk.toml"), `name    = "root"
version = "`+version+`"

[java]
group   = "dev.fx"
version = 25

[workspace]
members = ["lib", "app"]
`)
	writeFile(t, filepath.Join(dir, ".gitignore"), "target/\n")
	writeFile(t, filepath.Join(dir, "lib", "jk.toml"), "name = \"lib\"\n")
	writeFile(t, filepath.Join(dir, "lib", "src", "main", "java", "demo", "lib", "Greet.java"), `package demo.lib;

public final class Greet {
    private Greet() {}

    public static String hello() {
        return "hello";
    }
}
`)
	writeFile(t, filepath.Join(dir, "app", "jk.toml"), `name = "app"

[java.application]
main     = "demo.app.Main"
assembly = true

[java.dependencies]
lib.workspace = true

[java.resources]
filtered = ["src/filter/resources"]
`)
	writeFile(t, filepath.Join(dir, "app", "src", "filter", "resources", "v.properties"), "v=${project.version}\n")
	writeFile(t, filepath.Join(dir, "app", "src", "main", "java", "demo", "app", "Main.java"), `package demo.app;

public final class Main {
    private Main() {}

    public static void main(String[] args) throws Exception {
        var p = new java.util.Properties();
        try (var in = Main.class.getResourceAsStream("/v.properties")) {
            p.load(in);
        }
        System.out.println(demo.lib.Greet.hello() + " " + p.getProperty("v"));
    }
}
`)
	return dir
}

// TestJavaSnapshotNames is the version a build names and stamps its outputs with, as the Java-only
// jk since 0.52 does: every build but a release is the next release's snapshot (declared version
// plus -SNAPSHOT, never doubled) in its jar, fat jar, sources jar, POM and filtered resources and
// in a sibling's edge onto it; a clean checkout of the release tag ships the declared version; a
// tagged tree with a change is a snapshot again; jk publish refuses a snapshot inside git; neither
// kind ever restores the other's outputs from the cache; the lock keeps the declared version.
func TestJavaSnapshotNames(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	e := javaEnv(t)
	dir := snapshotWorkspace(t, "1.2.3")
	java := filepath.Join(jdkHome(), "bin", exe("java"))
	runs := func(what, jar, want string) {
		t.Helper()
		b, err := exec.Command(java, "-jar", jar).CombinedOutput()
		if out := strings.TrimSpace(string(b)); err != nil || !strings.HasSuffix(out, want) {
			t.Errorf("%s: java -jar %s: %v %q, want %q", what, filepath.Base(jar), err, out, want)
		}
	}
	pomOf := func(name string) string {
		t.Helper()
		b, err := os.ReadFile(findOut(t, dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	absent := func(what string, names ...string) {
		t.Helper()
		for _, n := range names {
			for _, p := range []string{n, filepath.Join("*", n)} {
				if m, _ := filepath.Glob(filepath.Join(dir, "target", p)); len(m) > 0 {
					t.Errorf("%s wrote %s", what, m[0])
				}
			}
		}
	}

	// A build outside git is a snapshot.
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build -S: %s", r)
	}
	for _, n := range []string{"lib-1.2.3-SNAPSHOT.jar", "lib-1.2.3-SNAPSHOT-sources.jar", "app-1.2.3-SNAPSHOT.jar"} {
		findOut(t, dir, n)
	}
	absent("a snapshot build", "lib-1.2.3.jar", "app-1.2.3.jar", "app-1.2.3-all.jar")
	snapFat := findOut(t, dir, "app-1.2.3-SNAPSHOT-all.jar")
	runs("the snapshot's fat jar", snapFat, "hello 1.2.3-SNAPSHOT")
	if pom := pomOf("app-1.2.3-SNAPSHOT.pom"); strings.Count(pom, "<version>1.2.3-SNAPSHOT</version>") != 2 {
		t.Errorf("the app's POM names neither itself nor lib at 1.2.3-SNAPSHOT:\n%s", pom)
	}
	if lock, _ := os.ReadFile(filepath.Join(dir, "jk-lock.toml")); strings.Contains(string(lock), "SNAPSHOT") {
		t.Errorf("the lock records a snapshot version:\n%s", lock)
	}

	// A clean checkout of the tag ships the declared version.
	releaseGit(t, e, dir, "init", "-q", "-b", "main")
	releaseGit(t, e, dir, "config", "user.name", "Ada")
	releaseGit(t, e, dir, "config", "user.email", "ada@example.invalid")
	releaseGit(t, e, dir, "config", "commit.gpgsign", "false")
	releaseGit(t, e, dir, "config", "tag.gpgsign", "false")
	releaseGit(t, e, dir, "add", "-A")
	releaseGit(t, e, dir, "commit", "-q", "-m", "Start")
	if r := e.jk(dir, "publish", "--dry-run", "-S", "-R", "https://example.invalid/maven/"); r.code != protocol.ExitConfig ||
		!strings.Contains(r.stdout+r.stderr, "HEAD carries no tag v1.2.3, so this is a snapshot; publish from a clean checkout of v1.2.3") {
		t.Errorf("jk publish off the tag: want the refusal, got %s", r)
	}
	releaseGit(t, e, dir, "tag", "-a", "v1.2.3", "-m", "Release 1.2.3")
	// Which version a build names is context, a note: the agent channel says it (a person, under -v).
	r := e.jk(dir, "-O", "jsonl", "build", "-S")
	if r.code != 0 || !strings.Contains(r.stdout+r.stderr, "Release 1.2.3 (tag v1.2.3)") {
		t.Fatalf("jk build -S at the tag: %s", r)
	}
	relFat := findOut(t, dir, "app-1.2.3-all.jar")
	runs("the release's fat jar", relFat, "hello 1.2.3")
	findOut(t, dir, "lib-1.2.3.jar")
	if pom := pomOf("app-1.2.3.pom"); strings.Count(pom, "<version>1.2.3</version>") != 2 || strings.Contains(pom, "SNAPSHOT") {
		t.Errorf("the release's POM:\n%s", pom)
	}
	runs("the snapshot's fat jar beside the release's", snapFat, "hello 1.2.3-SNAPSHOT")

	// A change at the tag builds a snapshot, and says why.
	write(t, filepath.Join(dir, "notes.txt"), "wip\n")
	if r := e.jk(dir, "-O", "jsonl", "build", "-S"); r.code != 0 || !strings.Contains(r.stdout+r.stderr, "HEAD is v1.2.3 but the tree differs from it, so this build is a snapshot") {
		t.Fatalf("jk build -S with a change at the tag: %s", r)
	}
	if r := e.jk(dir, "publish", "--dry-run", "-S", "-R", "https://example.invalid/maven/"); r.code != protocol.ExitConfig ||
		!strings.Contains(r.stdout+r.stderr, "commit or stash, then publish") {
		t.Errorf("jk publish of a changed tag: want the refusal, got %s", r)
	}

	// From the cache with the outputs gone: each kind restores its own names and bytes.
	if err := os.RemoveAll(filepath.Join(dir, "target")); err != nil {
		t.Fatal(err)
	}
	if r := e.jk(dir, "build", "-S"); r.code != 0 {
		t.Fatalf("snapshot rebuild from the cache: %s", r)
	}
	runs("the snapshot's fat jar from the cache", findOut(t, dir, "app-1.2.3-SNAPSHOT-all.jar"), "hello 1.2.3-SNAPSHOT")
	absent("a snapshot build from the cache", "app-1.2.3-all.jar", "lib-1.2.3.jar")
	if err := os.Remove(filepath.Join(dir, "notes.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(dir, "target")); err != nil {
		t.Fatal(err)
	}
	if r := e.jk(dir, "build", "-S"); r.code != 0 {
		t.Fatalf("release rebuild from the cache: %s", r)
	}
	runs("the release's fat jar from the cache", findOut(t, dir, "app-1.2.3-all.jar"), "hello 1.2.3")
	findOut(t, dir, "lib-1.2.3.jar")
	absent("a release build from the cache", "app-1.2.3-SNAPSHOT-all.jar", "lib-1.2.3-SNAPSHOT.jar")
	if lock, _ := os.ReadFile(filepath.Join(dir, "jk-lock.toml")); strings.Contains(string(lock), "SNAPSHOT") {
		t.Errorf("the lock records a snapshot version:\n%s", lock)
	}

	// A version that already ends in -SNAPSHOT is not doubled.
	snap := snapshotWorkspace(t, "2.0.0-SNAPSHOT")
	if r := e.jk(snap, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build -S at 2.0.0-SNAPSHOT: %s", r)
	}
	runs("a declared snapshot's fat jar", findOut(t, snap, "app-2.0.0-SNAPSHOT-all.jar"), "hello 2.0.0-SNAPSHOT")
	findOut(t, snap, "lib-2.0.0-SNAPSHOT.jar")
	if m, _ := filepath.Glob(filepath.Join(snap, "target", "*", "*SNAPSHOT-SNAPSHOT*")); len(m) > 0 {
		t.Errorf("a declared snapshot was qualified twice: %v", m)
	}
}
