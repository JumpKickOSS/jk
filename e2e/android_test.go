package e2e

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// androidNotBuilt is the sentence every Android refusal carries (the owner's decision of
// 2026-12-01: Android is not carried by 0.70.0; docs/roadmap.md decision 7). jk-examples' two
// Android scenarios declare it (`refused = …` in their scenario.toml).
const androidNotBuilt = "Android is not built by this release of JumpKick"

// TestJavaRefusesAndroid: an Android member and an Android Gradle build are refused before any
// work, naming what is refused, why, and what to do meanwhile: jk build and jk lock of a member
// with an [android] table write no lock and build nothing; jk import of a Gradle build applying the
// Android Gradle Plugin to a project settings include writes no jk.toml, runs no Gradle and names
// the project; jk android runs nothing.
func TestJavaRefusesAndroid(t *testing.T) {
	e := javaEnv(t)

	member := t.TempDir()
	writeAll(t, filepath.Join(member, "jk.toml"), `name = "hello-compose"
version = "0.1.0"

[java]
version = 21
group = "dev.example"

[java.android]
namespace = "dev.example.hello"
compile-sdk = 36
min-sdk = 24

[java.dependencies]
activity-compose = "androidx.activity:activity-compose:1.13.0"
`)
	writeAll(t, filepath.Join(member, "src/main/kotlin/dev/example/hello/Main.kt"), "package dev.example.hello\n")
	for _, verb := range []string{"build", "lock"} {
		r := e.jk(member, verb)
		all := r.stdout + r.stderr
		if r.code == 0 || !strings.Contains(all, androidNotBuilt) || !strings.Contains(all, "hello-compose") ||
			!strings.Contains(all, "Gradle and the Android Gradle Plugin meanwhile") {
			t.Errorf("jk %s of an Android member: want a refusal naming hello-compose, the reason and what to do: %s", verb, r)
		}
		// The job's own report (target/jk-results.md) may be written; nothing of a build or a lock.
		for _, left := range []string{"jk-lock.toml", "target/classes", "target/hello-compose-0.1.0-SNAPSHOT.jar"} {
			if _, err := os.Stat(filepath.Join(member, left)); err == nil {
				t.Errorf("jk %s of an Android member left %s: it must stop before any work", verb, left)
			}
		}
	}

	gradle := t.TempDir()
	writeAll(t, filepath.Join(gradle, "settings.gradle.kts"), "rootProject.name = \"shop\"\ninclude(\":app\", \":core\")\n")
	writeAll(t, filepath.Join(gradle, "build.gradle.kts"), "plugins {\n    alias(libs.plugins.android.application) apply false\n}\n")
	writeAll(t, filepath.Join(gradle, "gradle/libs.versions.toml"), "[plugins]\nandroid-application = { id = \"com.android.application\", version = \"9.0.0\" }\n")
	writeAll(t, filepath.Join(gradle, "app/build.gradle.kts"), "plugins {\n    id(\"com.android.application\")\n}\n")
	writeAll(t, filepath.Join(gradle, "core/build.gradle.kts"), "plugins {\n    `java-library`\n}\n")
	// The build script and the settings file import alike (JK-ZRZPW: the settings file was refused
	// with "no pack imports settings.gradle.kts").
	for _, src := range [][]string{{"import"}, {"import", "settings.gradle.kts"}} {
		r := e.jk(gradle, src...)
		all := r.stdout + r.stderr
		// The project named, not the root's `apply false` or the catalog's entry (JK-MSNER).
		if r.code == 0 || !strings.Contains(all, androidNotBuilt) || !strings.Contains(all, ":app (com.android.application, in app/build.gradle.kts)") ||
			strings.Contains(all, "libs.versions.toml") || strings.Contains(all, ":core") ||
			!strings.Contains(all, "Android Gradle Plugin meanwhile") {
			t.Errorf("jk %s of an Android Gradle build: want a refusal naming :app and app/build.gradle.kts, the reason and what to do: %s", strings.Join(src, " "), r)
		}
	}
	for _, left := range []string{"jk.toml", "app/jk.toml", "core/jk.toml"} {
		if _, err := os.Stat(filepath.Join(gradle, left)); err == nil {
			t.Errorf("jk import of an Android Gradle build wrote %s", left)
		}
	}

	r := e.jk(member, "android", "licenses", "--yes")
	if all := r.stdout + r.stderr; r.code == 0 || !strings.Contains(all, androidNotBuilt) {
		t.Errorf("jk android licenses: want the refusal: %s", r)
	}
}

// TestJavaMigrateAndroidProject: an Android project the Java jk locked (JK-YSST3, jk-examples'
// hello-compose) does not send the user round after jk migrate. The migration rewrites the
// manifest, names the refusal, and replaces the old lock, of which nothing is kept, with this jk's;
// then jk build and jk lock give the refusal (not "run jk migrate"), and a second jk migrate has
// nothing to do. Before the fix the old lock stayed: build said run jk migrate, migrate said run jk
// lock, and lock refused.
func TestJavaMigrateAndroidProject(t *testing.T) {
	e := javaEnv(t)
	e.vars = slices.DeleteFunc(e.vars, func(kv string) bool { return strings.HasPrefix(kv, "JK_LEGACY_LOCK=") })
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "jk.toml"), `group   = "dev.example"
name    = "hello-compose"
version = "0.1.0"
java    = 21

[android]
namespace   = "dev.example.hello"
compile-sdk = 36
min-sdk     = 24

[dependencies]
commons-lang3 = "org.apache.commons:commons-lang3:3.21.0"
`)
	writeAll(t, filepath.Join(dir, "src/main/kotlin/dev/example/hello/Main.kt"), "package dev.example.hello\n")
	lockFile := filepath.Join(dir, "jk-lock.toml")
	writeAll(t, lockFile, read(t, filepath.Join("testdata", "javamigrate", "jk-lock.toml")))

	r := e.jk(dir, "migrate")
	out := r.stdout + r.stderr
	if r.code == 0 || !strings.Contains(out, androidNotBuilt) || !strings.Contains(out, "migrated with notes") || strings.Contains(out, "run `jk lock`") {
		t.Fatalf("jk migrate of an Android project: want the refusal and a migration with notes, not a pointer to jk lock: %s", r)
	}
	if lock := read(t, lockFile); strings.Contains(lock, `generated-by = "jk 0.60.0"`) {
		t.Fatalf("jk migrate kept the old lock:\n%s", lock)
	}
	if _, err := os.Stat(lockFile + ".old"); err == nil {
		t.Error("the old lock was left set aside")
	}
	for _, verb := range []string{"build", "lock"} {
		r = e.jk(dir, verb)
		all := r.stdout + r.stderr
		if r.code == 0 || !strings.Contains(all, androidNotBuilt) || strings.Contains(all, "jk migrate") {
			t.Errorf("jk %s after jk migrate: want the Android refusal, not a pointer to another verb: %s", verb, r)
		}
	}
	r = e.jk(dir, "migrate")
	if !strings.Contains(r.stdout, "nothing to migrate") {
		t.Errorf("a second jk migrate: %s", r)
	}
}
