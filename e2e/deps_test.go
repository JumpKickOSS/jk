package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestJavaDependencyVerbs drives the dependency verbs through the real jk and jkd on a Java
// project: the tree, why a package is there, add and remove (the manifest keeps its comment and
// format, in [java.*-dependencies], and the lock follows), outdated, and lock.
func TestJavaDependencyVerbs(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javaapp")
	manifest := filepath.Join(dir, "jk.toml")
	orig, _ := os.ReadFile(manifest)
	commented := strings.Replace(string(orig), "[java.dependencies]\n", "# what the app links\n[java.dependencies]\n", 1)
	write(t, manifest, commented)

	if r := firstJavaBuild(t, e, dir, "build"); r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	r := e.jk(dir, "deps")
	if r.code != 0 || !strings.Contains(r.stdout, "maven:org.apache.commons:commons-lang3 3.21.0") ||
		!strings.Contains(r.stdout, "maven:org.junit.jupiter:junit-jupiter 6.1.3") {
		t.Fatalf("jk deps: %s", r)
	}
	r = e.jk(dir, "why", "junit-jupiter-api")
	// The arrow is plain ASCII outside a UTF-8 locale.
	out := strings.ReplaceAll(r.stdout, " -> ", " → ")
	if r.code != 0 || !strings.Contains(out, "maven:org.junit.jupiter:junit-jupiter@6.1.3 → maven:org.junit.jupiter:junit-jupiter-api@6.1.3") ||
		!strings.Contains(r.stdout, "by org.junit.jupiter:junit-jupiter@6.1.3") {
		t.Fatalf("jk why junit-jupiter-api: %s", r)
	}
	r = e.jk(dir, "why", "commons-lang3")
	if r.code != 0 || !strings.Contains(r.stdout, "declared 3.21.0 in jk.toml") {
		t.Fatalf("jk why commons-lang3: %s", r)
	}

	r = e.jk(dir, "remove", "--dry-run", "commons-lang3")
	if r.code != 0 || !strings.Contains(r.stdout, "removed commons-lang3 from [java.dependencies]") {
		t.Fatalf("jk remove --dry-run: %s", r)
	}
	if b, _ := os.ReadFile(manifest); string(b) != commented {
		t.Fatalf("a dry run wrote the manifest:\n%s", b)
	}

	lock := func() string {
		b, err := os.ReadFile(filepath.Join(dir, "jk-lock.toml"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	r = e.jk(dir, "add", "--test", "org.projectlombok:lombok@1.18.48")
	if r.code != 0 {
		t.Fatalf("jk add: %s", r)
	}
	b, _ := os.ReadFile(manifest)
	if !strings.Contains(string(b), "# what the app links\n[java.dependencies]\n") ||
		!strings.Contains(string(b), "[java.test-dependencies]\njunit-jupiter = \"6.1.3\"\nlombok = ") {
		t.Fatalf("jk add: the manifest is\n%s", b)
	}
	if !strings.Contains(lock(), "lombok") {
		t.Fatalf("jk add did not relock:\n%s", lock())
	}

	r = e.jk(dir, "remove", "lombok")
	if r.code != 0 {
		t.Fatalf("jk remove: %s", r)
	}
	if b, _ := os.ReadFile(manifest); string(b) != commented {
		t.Fatalf("jk remove: the manifest is\n%s\nwant\n%s", b, commented)
	}
	if strings.Contains(lock(), "lombok") {
		t.Fatalf("jk remove did not relock:\n%s", lock())
	}

	if r = e.jk(dir, "outdated"); r.code != 0 {
		t.Fatalf("jk outdated: %s", r)
	}
	if r = e.jk(dir, "lock"); r.code != 0 || !strings.Contains(r.stdout+r.stderr, "jk-lock.toml is up to date") {
		t.Fatalf("jk lock: %s", r)
	}
	if r = e.jk(dir, "add", "no-such-library-anywhere"); r.code == 0 {
		t.Fatalf("jk add of a name nothing knows succeeded: %s", r)
	}
}

// TestJavaDepsFeatures: jk tree and jk why read the graph under a feature selection, as the
// Java jk's did (jk-examples' profiles-vs-variants: `jk tree --no-default-features`): an optional
// dependency a default feature turns on is in the tree, and gone without the defaults.
func TestJavaDepsFeatures(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javaapp")
	manifest := filepath.Join(dir, "jk.toml")
	orig, _ := os.ReadFile(manifest)
	write(t, manifest, strings.Replace(string(orig), `commons-lang3 = "3.21.0"`,
		`commons-lang3 = { version = "3.21.0", optional = true }`, 1)+
		"\n[java.features]\ndefault = [\"lang\"]\n\n[java.features.lang]\ndeps = [\"commons-lang3\"]\n")
	if r := e.jk(dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	lang := "maven:org.apache.commons:commons-lang3"
	if r := e.jk(dir, "tree"); r.code != 0 || !strings.Contains(r.stdout, lang) {
		t.Fatalf("jk tree (default features): %s", r)
	}
	r := e.jk(dir, "tree", "--no-default-features")
	if r.code != 0 || strings.Contains(r.stdout, lang) || !strings.Contains(r.stdout, "junit-jupiter") {
		t.Fatalf("jk tree --no-default-features: %s", r)
	}
	if r := e.jk(dir, "tree", "-n", "-e", "lang"); r.code != 0 || !strings.Contains(r.stdout, lang) {
		t.Fatalf("jk tree -n -e lang: %s", r)
	}
}

// TestJavaPartialBuildThenWhole: a first build of one member (-m) writes a lock that covers that
// member's closure; the next build of the whole workspace resolves the rest rather than reading
// that lock frozen and refusing them ("the lock does not cover app (frozen)", hoplite after `jk
// build -m hoplite-aws-kotlin`).
func TestJavaPartialBuildThenWhole(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javatrio")
	if r := firstJavaBuild(t, e, dir, "build", "-S", "-m", "lib"); r.code != 0 {
		t.Fatalf("jk build -S -m lib: %s", r)
	}
	r := e.jk(dir, "build", "-S")
	if r.code != 0 || strings.Contains(r.stdout+r.stderr, "does not cover") {
		t.Fatalf("jk build -S after -m lib: %s", r)
	}
	if r := e.jk(dir, "-O", "jsonl", "build", "-S"); r.code != 0 {
		t.Fatalf("a third build (frozen now): %s", r)
	}
}
