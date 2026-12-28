package e2e

import (
	"archive/zip"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// TestJavaImportGradleScript imports a one-project Gradle build (no settings file: jk's scanner
// reads the script, no Gradle runs) through the real jk and jkd, then tests the result.
func TestJavaImportGradleScript(t *testing.T) {
	e := javaEnv(t)
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "build.gradle.kts"), `plugins {
    java
}

group = "com.acme"
version = "2.3.0"

java {
    toolchain {
        languageVersion = JavaLanguageVersion.of(25)
    }
}

repositories {
    mavenCentral()
}

dependencies {
    implementation("org.apache.commons:commons-lang3:3.21.0")
    testImplementation("org.junit.jupiter:junit-jupiter:6.1.3")
}
`)
	writeAll(t, filepath.Join(dir, "src/main/java/com/acme/Legacy.java"), "package com.acme;\n\npublic final class Legacy {\n    public static String shout(String s) {\n        return org.apache.commons.lang3.StringUtils.upperCase(s);\n    }\n}\n")
	writeAll(t, filepath.Join(dir, "src/test/java/com/acme/LegacyTest.java"), "package com.acme;\n\nimport static org.junit.jupiter.api.Assertions.assertEquals;\n\nimport org.junit.jupiter.api.Test;\n\nclass LegacyTest {\n    @Test\n    void shouts() {\n        assertEquals(\"HI\", Legacy.shout(\"hi\"));\n    }\n}\n")

	r := e.jk(dir, "import")
	if r.code != 0 {
		t.Fatalf("jk import of build.gradle.kts: %s", r)
	}
	manifest := read(t, filepath.Join(dir, "jk.toml"))
	for _, want := range []string{"version  = \"2.3.0\"", "[java]", "group    = \"com.acme\"", "version  = 25", "[java.dependencies]", "commons-lang3", "[java.test-dependencies]", "junit-jupiter"} {
		if !strings.Contains(manifest, want) {
			t.Errorf("the imported jk.toml has no %q:\n%s", want, manifest)
		}
	}
	if top := topLevel(manifest); strings.Contains(top, "java") || strings.Contains(top, "group") {
		t.Errorf("the imported jk.toml holds the Java table's keys at the top level:\n%s", manifest)
	}
	r = firstJavaBuild(t, e, dir, "-O", "jsonl", "test")
	if r.code != 0 {
		t.Fatalf("jk test of the imported Gradle project: %s", r)
	}
	if passed := passedCases(t, r.stdout); passed != 1 {
		t.Fatalf("jk test of the imported Gradle project ran %d passing tests, want 1:\n%s", passed, r)
	}
}

// TestJavaImportGradleBuild imports a multi-project Gradle build from its settings file (jk's importer
// has Gradle evaluate it) through the real jk and jkd, with the Gradle distribution its wrapper
// names served on loopback. jkd fetches the distribution and its checksum (fetch/get: Go's
// client, not the pack's), the pack installs it into its private tools tree, Gradle evaluates the
// build under the private home, and the members land in jkd's format and build. Skips without a
// Gradle installed on this machine to serve (an SDKMAN candidate or GRADLE_DIST_HOME).
func TestJavaImportGradleBuild(t *testing.T) {
	gradleHome, version := localGradle(t)
	e := javaEnv(t)
	// No local Gradle may stand in for the download (jk's discovery probes, PATH among them).
	e.vars = append(e.vars, "JK_JDK_PROBES=jk")

	// The home a JVM finds for itself is another one, as the account's is to a private HOME (the last
	// -Duser.home counts, and one on a command line over both).
	decoy := t.TempDir()
	for i, kv := range e.vars {
		if strings.HasPrefix(kv, "JAVA_TOOL_OPTIONS=") {
			e.vars[i] = kv + " -Duser.home=" + decoy
		}
	}

	srvURL, requests := serveGradle(t, gradleHome, version)

	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "gradle/wrapper/gradle-wrapper.properties"),
		"distributionUrl="+strings.ReplaceAll(srvURL, ":", "\\:")+"/gradle-"+version+"-bin.zip\n")
	writeAll(t, filepath.Join(dir, "settings.gradle.kts"), "rootProject.name = \"shop\"\ninclude(\"lib\", \"app\")\n")
	writeAll(t, filepath.Join(dir, "build.gradle.kts"), "allprojects {\n    group = \"com.acme\"\n    version = \"1.0.0\"\n}\nfile(\"home.txt\").writeText(System.getProperty(\"user.home\"))\n")
	// forkEvery: a fresh test JVM per class, [java.test] classes-per-jvm (JK-W7MW2). An argument
	// provider's --add-exports is a test JVM argument as jvmArgs are (mockito-errorprone's,
	// JK-H8AW4); one naming a file of the checkout is written from the member, where jk starts the
	// test JVM, and one naming another path of this machine is reported, not written.
	writeAll(t, filepath.Join(dir, "lib/build.gradle.kts"), "plugins {\n    `java-library`\n}\n\njava {\n    sourceCompatibility = JavaVersion.VERSION_25\n    targetCompatibility = JavaVersion.VERSION_25\n}\n\ntasks.test {\n    forkEvery = 1\n"+
		"    jvmArgumentProviders.add(CommandLineArgumentProvider {\n        listOf(\"--add-exports=jdk.compiler/com.sun.tools.javac.api=ALL-UNNAMED\", \"-Dfixture.jar=\" + rootDir.resolve(\"fixture.jar\").absolutePath, \"-Doutside.jar=\" + rootDir.resolveSibling(\"outside.jar\").absolutePath)\n    })\n}\n"+
		// A source set's own exclude: [java.build] exclude-src (JK-FH06R); the file does not compile.
		"\nsourceSets {\n    main {\n        java {\n            exclude(\"**/Legacy*\")\n        }\n    }\n}\n")
	writeAll(t, filepath.Join(dir, "app/build.gradle.kts"), "plugins {\n    application\n}\n\njava {\n    sourceCompatibility = JavaVersion.VERSION_25\n    targetCompatibility = JavaVersion.VERSION_25\n}\n\napplication {\n    mainClass = \"com.acme.app.Main\"\n}\n\ndependencies {\n    implementation(project(\":lib\"))\n}\n")
	writeAll(t, filepath.Join(dir, "lib/src/main/java/com/acme/lib/Greeter.java"), "package com.acme.lib;\n\npublic final class Greeter {\n    public static String greet(String who) {\n        return \"hello \" + who;\n    }\n}\n")
	writeAll(t, filepath.Join(dir, "lib/src/main/java/com/acme/lib/LegacyShim.java"), "package com.acme.lib;\n\nclass LegacyShim extends com.acme.gone.Missing {}\n")
	writeAll(t, filepath.Join(dir, "app/src/main/java/com/acme/app/Main.java"), "package com.acme.app;\n\npublic final class Main {\n    public static void main(String[] args) {\n        System.out.println(com.acme.lib.Greeter.greet(\"shop\"));\n    }\n}\n")

	// The settings file, as jk-examples' from-gradle names it (JK-ZRZPW: it was refused).
	r := e.jk(dir, "import", "settings.gradle.kts")
	if r.code != 0 {
		t.Fatalf("jk import settings.gradle.kts of a Gradle build: %s", r)
	}
	seen := requests()
	var fetched bool
	for _, a := range seen {
		if strings.HasPrefix(a, "/gradle-"+version+"-bin.zip ") {
			fetched = true
			if !strings.Contains(a, "Go-http-client") {
				t.Errorf("the Gradle distribution was not fetched through jkd: %s", a)
			}
		}
	}
	if !fetched {
		t.Errorf("the Gradle distribution was never fetched; requests: %v", seen)
	}
	root := read(t, filepath.Join(dir, "jk.toml"))
	if !strings.Contains(root, "[workspace]") || !strings.Contains(root, "\"app\"") || !strings.Contains(root, "\"lib\"") {
		t.Errorf("the root jk.toml lists no members:\n%s", root)
	}
	app := read(t, filepath.Join(dir, "app/jk.toml"))
	for _, want := range []string{"[java]", "[java.application]", "com.acme.app.Main", "lib"} {
		if !strings.Contains(app, want) {
			t.Errorf("app/jk.toml has no %q:\n%s", want, app)
		}
	}
	lib := read(t, filepath.Join(dir, "lib/jk.toml"))
	if !strings.Contains(lib, "[java.build]") || !strings.Contains(lib, `exclude-src = ["**/Legacy*"]`) {
		t.Errorf("lib's sourceSets exclude is not [java.build] exclude-src:\n%s", lib)
	}
	if !strings.Contains(lib, "classes-per-jvm = 1") {
		t.Errorf("lib's forkEvery = 1 is not [java.test] classes-per-jvm = 1:\n%s", lib)
	}
	if !strings.Contains(lib, `"--add-exports=jdk.compiler/com.sun.tools.javac.api=ALL-UNNAMED"`) ||
		!strings.Contains(lib, `"-Dfixture.jar=../fixture.jar"`) || strings.Contains(lib, "outside.jar") {
		t.Errorf("lib's argument provider: want its --add-exports and the checkout's file, from the member, in [java.test] jvm-args, and not the path outside:\n%s", lib)
	}
	if said := r.stdout + r.stderr; !strings.Contains(said, "-Doutside.jar=") || !strings.Contains(said, "not imported") || strings.Contains(said, "-Dfixture.jar=") {
		t.Errorf("the import did not report the argument naming a path outside the checkout, and it alone: %s", r)
	}
	if top := topLevel(app); strings.Contains(top, "group") {
		t.Errorf("app/jk.toml holds the Java table's keys at the top level:\n%s", app)
	}
	// Gradle's user home is the private home's (the pack's user.home), not the account's.
	if _, err := os.Stat(filepath.Join(e.user, ".gradle", "daemon", version)); err != nil {
		t.Errorf("Gradle did not run under the private home: %v", err)
	}
	// So is the build's own home, where mavenLocal() reads and publishes.
	if got := read(t, filepath.Join(dir, "home.txt")); got != e.user {
		t.Errorf("the Gradle build's user.home is %s, want %s", got, e.user)
	}
	r = firstJavaBuild(t, e, dir, "build")
	if r.code != 0 {
		t.Fatalf("jk build of the imported Gradle build: %s\napp/jk.toml:\n%s", r, app)
	}
	// The written path names the file for the tests that run under jk.
	writeAll(t, filepath.Join(dir, "fixture.jar"), "fixture")
	writeAll(t, filepath.Join(dir, "lib/src/test/java/com/acme/lib/FixtureTest.java"), "package com.acme.lib;\n\nimport static org.junit.jupiter.api.Assertions.assertEquals;\n\nimport java.nio.file.Files;\nimport java.nio.file.Path;\nimport org.junit.jupiter.api.Test;\n\nclass FixtureTest {\n    @Test\n    void reads() throws Exception {\n        assertEquals(\"fixture\", Files.readString(Path.of(System.getProperty(\"fixture.jar\"))));\n    }\n}\n")
	writeAll(t, filepath.Join(dir, "lib/jk.toml"), lib+"\n[java.test-dependencies]\njunit-jupiter = \"6.1.3\"\n")
	r = firstJavaBuild(t, e, dir, "-O", "jsonl", "test")
	if r.code != 0 {
		t.Fatalf("jk test with the imported argument: %s", r)
	}
	if passed := passedCases(t, r.stdout); passed != 1 {
		t.Fatalf("jk test with the imported argument ran %d passing tests, want 1:\n%s", passed, r)
	}
}

// TestJavaImportUsesTheTerminalsGradleHome: jkd and its pack host were started from a terminal with no
// GRADLE_USER_HOME; an import asked from one that has it runs Gradle there, reads that home's
// gradle.properties (a login, a JDK) and leaves ~/.gradle alone. JK_IMPORT_ENV is the terminal's too.
func TestJavaImportUsesTheTerminalsGradleHome(t *testing.T) {
	gradleHome, version := localGradle(t)
	e := javaEnv(t)
	e.vars = append(e.vars, "JK_JDK_PROBES=jk")
	srvURL, _ := serveGradle(t, gradleHome, version)
	project := func() string {
		dir := t.TempDir()
		writeAll(t, filepath.Join(dir, "gradle/wrapper/gradle-wrapper.properties"),
			"distributionUrl="+strings.ReplaceAll(srvURL, ":", "\\:")+"/gradle-"+version+"-bin.zip\n")
		writeAll(t, filepath.Join(dir, "settings.gradle.kts"), "rootProject.name = \"shop\"\n")
		writeAll(t, filepath.Join(dir, "build.gradle.kts"), "plugins {\n    `java-library`\n}\n"+
			"file(\"seen.txt\").writeText(listOf(gradle.gradleUserHomeDir.path, providers.gradleProperty(\"shopUser\").getOrElse(\"none\"), System.getenv(\"SHOP_REALM\") ?: \"none\").joinToString(\"\\n\"))\n")
		return dir
	}
	home := filepath.Join(e.user, ".gradle")
	first := project()
	if r := e.jk(first, "import"); r.code != 0 {
		t.Fatalf("jk import: %s", r)
	}
	if got, want := read(t, filepath.Join(first, "seen.txt")), home+"\nnone\nnone"; got != want {
		t.Errorf("Gradle saw %q, want %q", got, want)
	}
	if err := os.RemoveAll(home); err != nil {
		t.Logf("a Gradle daemon still holds %s: %v", home, err)
	}
	own := t.TempDir()
	writeAll(t, filepath.Join(own, "gradle.properties"), "shopUser=ci\n")
	second := project()
	r := e.run(second, []string{"GRADLE_USER_HOME=" + own, "JK_IMPORT_ENV=SHOP_REALM", "SHOP_REALM=corp"}, filepath.Join(bin, exe("jk")), "import")
	if r.code != 0 {
		t.Fatalf("jk import with GRADLE_USER_HOME set: %s", r)
	}
	if got, want := read(t, filepath.Join(second, "seen.txt")), own+"\nci\ncorp"; got != want {
		t.Errorf("Gradle saw %q, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(home, "caches")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the import touched ~/.gradle though GRADLE_USER_HOME names another: %v", err)
	}
}

// TestJavaImportGradleAndroidDeclaredNotApplied: a Gradle build that declares the Android Gradle
// Plugin without Gradle applying it imports (mockito's shape, JK-MSNER): a version catalog entry for
// it, and an Android project settings include only when an Android SDK is configured. Gradle
// evaluates the build (the distribution served on loopback, as TestJavaImportGradleBuild) and the
// JVM members import; the Android project, never included, is no member.
func TestJavaImportGradleAndroidDeclaredNotApplied(t *testing.T) {
	gradleHome, version := localGradle(t)
	e := javaEnv(t)
	e.vars = append(e.vars, "JK_JDK_PROBES=jk", "ANDROID_HOME=", "ANDROID_SDK_ROOT=")
	srvURL, _ := serveGradle(t, gradleHome, version)

	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "gradle/wrapper/gradle-wrapper.properties"),
		"distributionUrl="+strings.ReplaceAll(srvURL, ":", "\\:")+"/gradle-"+version+"-bin.zip\n")
	writeAll(t, filepath.Join(dir, "gradle/libs.versions.toml"),
		"[plugins]\nandroid-application = { id = \"com.android.application\", version = \"8.7.3\" }\n")
	writeAll(t, filepath.Join(dir, "settings.gradle.kts"), `rootProject.name = "shop"
include("lib")
if (providers.environmentVariable("ANDROID_HOME").getOrElse("").isNotEmpty() || File(rootDir, "local.properties").exists()) {
    include("android-tests")
}
`)
	writeAll(t, filepath.Join(dir, "build.gradle.kts"), "allprojects {\n    group = \"com.acme\"\n    version = \"1.0.0\"\n}\n")
	writeAll(t, filepath.Join(dir, "lib/build.gradle.kts"), "plugins {\n    `java-library`\n}\n")
	writeAll(t, filepath.Join(dir, "lib/src/main/java/com/acme/lib/Greeter.java"), "package com.acme.lib;\n\npublic final class Greeter {}\n")
	writeAll(t, filepath.Join(dir, "android-tests/build.gradle.kts"), "plugins {\n    alias(libs.plugins.android.application)\n    id(\"kotlin-android\")\n}\n")

	r := e.jk(dir, "import")
	if r.code != 0 || strings.Contains(r.stdout+r.stderr, androidNotBuilt) {
		t.Fatalf("jk import of a build declaring Android that Gradle never applies: want it imported: %s", r)
	}
	root := read(t, filepath.Join(dir, "jk.toml"))
	if !strings.Contains(root, "\"lib\"") || strings.Contains(root, "android-tests") {
		t.Errorf("the root jk.toml: want lib a member and android-tests none:\n%s", root)
	}
	if _, err := os.Stat(filepath.Join(dir, "android-tests/jk.toml")); err == nil {
		t.Errorf("the Android project Gradle never included was imported")
	}
}

// serveGradle serves the Gradle distribution at gradleHome (zipped, with its checksum) on
// loopback for the length of the test: its URL, and the requests it saw as "path user-agent".
func serveGradle(t *testing.T, gradleHome, version string) (string, func() []string) {
	t.Helper()
	zipPath := filepath.Join(t.TempDir(), "gradle-"+version+"-bin.zip")
	zipTree(t, gradleHome, "gradle-"+version, zipPath)
	sum := sha256File(t, zipPath)
	var mu sync.Mutex
	var agents []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		agents = append(agents, r.URL.Path+" "+r.UserAgent())
		mu.Unlock()
		switch r.URL.Path {
		case "/gradle-" + version + "-bin.zip":
			http.ServeFile(w, r, zipPath)
		case "/gradle-" + version + "-bin.zip.sha256":
			fmt.Fprint(w, sum)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(agents)
	}
}

// localGradle is a Gradle installed on this machine and its version: GRADLE_DIST_HOME (a Gradle
// distribution's directory, named for its version, as SDKMAN's are), else the newest SDKMAN
// candidate; the test skips without one.
func localGradle(t *testing.T) (string, string) {
	t.Helper()
	home := os.Getenv("GRADLE_DIST_HOME")
	if home == "" {
		u, _ := os.UserHomeDir()
		ents, _ := os.ReadDir(filepath.Join(u, ".sdkman", "candidates", "gradle"))
		for _, en := range ents {
			if en.Name() != "current" && en.IsDir() {
				home = filepath.Join(u, ".sdkman", "candidates", "gradle", en.Name())
			}
		}
	}
	if home == "" {
		t.Skip("no Gradle on this machine to serve (set GRADLE_DIST_HOME)")
	}
	if _, err := os.Stat(filepath.Join(home, "bin", "gradle")); err != nil {
		t.Skipf("%s is not a Gradle distribution: %v", home, err)
	}
	return home, filepath.Base(home)
}

// zipTree writes dir's files into a zip under prefix/ (stored, not deflated: a test fixture).
func zipTree(t *testing.T, dir, prefix, out string) {
	t.Helper()
	f, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		info, err := d.Info()
		if err != nil {
			return err
		}
		h, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		h.Name, h.Method = prefix+"/"+filepath.ToSlash(rel), zip.Store
		w, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		src, err := os.Open(p)
		if err != nil {
			return err
		}
		defer src.Close()
		_, err = io.Copy(w, src)
		return err
	})
	if err == nil {
		err = zw.Close()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatal(err)
	}
}

func sha256File(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(b))
}
