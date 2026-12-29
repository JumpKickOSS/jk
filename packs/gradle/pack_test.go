package gradlepack

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/pack/packtest"
	"jumpkick.build/jk/packs/jvmtool"
	"jumpkick.build/jk/protocol"
)

func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, text := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

const (
	settings = `rootProject.name = 'greeter' // the build's name
include 'core', 'app'
/* include 'old' */
`
	coreScript = `plugins { id 'java-library' }
repositories { mavenCentral() } // https://repo.maven.apache.org
dependencies {
    testImplementation platform('org.junit:junit-bom:5.12.2')
    testImplementation 'org.junit.jupiter:junit-jupiter'
}
tasks.withType(JavaCompile).configureEach { options.release = 17 }
`
)

// buildTree is a two-project build: core (with test classes), app depending on core.
func buildTree(t *testing.T, files map[string]string) string {
	root := t.TempDir()
	write(t, root, map[string]string{
		"settings.gradle":   settings,
		"core/build.gradle": coreScript,
		"app/build.gradle":  "plugins { id 'java' }\ndependencies { implementation project(':core') }\n",
		"core/src/test/java/com/acme/core/GreeterTest.java": "",
		"core/src/test/java/com/acme/core/Helper.java":      "",
		"app/src/test/kotlin/com/acme/app/MainTest.kt":      "",
	})
	write(t, root, files)
	return root
}

func TestIncludes(t *testing.T) {
	cases := []struct {
		name, text string
		want       []string
	}{
		{"Groovy", "include 'a', 'b:c'\n", []string{"a", "b:c"}},
		{"Kotlin over lines", "include(\n    \"a\",\n    \":b\",\n)\n", []string{"a", ":b"}},
		{"several statements", "include(\"a\")\ninclude 'b'\nincludeBuild(\"tools\")\n", []string{"a", "b"}},
		{"after a brace", "if (x) { include 'opt' }", []string{"opt"}},
		{"an interpolated name is not read", "include \"lib-${v}\", 'plain'", []string{"plain"}},
		{"a comment is not read", stripComments("// include 'a'\n/* include 'b' */\ninclude 'c'"), []string{"c"}},
		{"includeFlat is not include", "includeFlat 'sibling'", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := includes(c.text); !slices.Equal(got, c.want) {
				t.Errorf("includes %q, want %q", got, c.want)
			}
		})
	}
}

func TestStripComments(t *testing.T) {
	in := "a // x\nurl \"https://h/p\" /* y\nz */ b 'it''s' // q"
	if got, want := stripComments(in), "a \nurl \"https://h/p\" \n b 'it''s' "; got != want {
		t.Errorf("stripComments %q, want %q", got, want)
	}
	if got, want := stripHashComments("a = \"x#y\" # c\n# d\nb = 1"), "a = \"x#y\" \n\nb = 1"; got != want {
		t.Errorf("stripHashComments %q, want %q", got, want)
	}
}

func TestReadBuild(t *testing.T) {
	root := buildTree(t, map[string]string{"settings.gradle": settings + "include ':libs:util'\n"})
	b, err := readBuild(root)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range b.Projects {
		got = append(got, p.Path+"="+p.Dir)
	}
	if want := []string{":=.", ":core=core", ":app=app", ":libs:util=libs/util"}; !slices.Equal(got, want) || b.Name != "greeter" || b.Settings != "settings.gradle" {
		t.Errorf("projects %v name %q settings %q, want %v greeter", got, b.Name, b.Settings, want)
	}
	// A project directory: the build is the ancestor's, its projects those inside the directory.
	b, err = readBuild(filepath.Join(root, "libs"))
	if err != nil {
		t.Fatal(err)
	}
	got = nil
	for _, p := range b.Projects {
		got = append(got, p.Path+"="+p.Dir)
	}
	if want := []string{":libs:util=util"}; !slices.Equal(got, want) || b.Root != root {
		t.Errorf("from libs: projects %v root %s, want %v %s", got, b.Root, want, root)
	}
	// No settings script: the one project.
	alone := t.TempDir()
	write(t, alone, map[string]string{"build.gradle.kts": "plugins { java }\n"})
	if b, err = readBuild(alone); err != nil || len(b.Projects) != 1 || b.Projects[0].Path != ":" || b.Settings != "" {
		t.Errorf("a build script alone: %+v %v", b, err)
	}
	// A project leaving the build.
	write(t, root, map[string]string{"settings.gradle": "include '..:x'\n"})
	if _, err := readBuild(root); err == nil || !strings.Contains(err.Error(), "leaves the build") {
		t.Errorf("a project outside the build: %v", err)
	}
}

func TestBuildFacts(t *testing.T) {
	cases := []struct {
		name        string
		files       map[string]string
		level       string
		uncacheable string // a substring, "" for none
		android     string
		scan        string
	}{
		{"plain", nil, "17", "", "", ""},
		{"a JavaVersion constant", map[string]string{"app/build.gradle": "java { sourceCompatibility = JavaVersion.VERSION_21 }\n"}, "21", "", "", ""},
		{"a toolchain", map[string]string{"app/build.gradle.kts": "java { toolchain { languageVersion.set(JavaLanguageVersion.of(25)) } }\n"}, "25", "", "", ""},
		{"Kotlin's jvmToolchain", map[string]string{"app/build.gradle.kts": "kotlin { jvmToolchain(23) }\n"}, "23", "", "", ""},
		{"a 1.8 target", map[string]string{"app/build.gradle": "targetCompatibility = '1.8'\n"}, "17", "", "", ""},
		{"a commented level is not read", map[string]string{"app/build.gradle": "// options.release = 25\n"}, "17", "", "", ""},
		{"a dynamic version", map[string]string{"app/build.gradle": "dependencies { implementation 'x:lib:1.+' }\n"}, "17", "x:lib is a dynamic version (1.+)", "", ""},
		{"latest.release", map[string]string{"app/build.gradle.kts": "dependencies { implementation(\"x:lib:latest.release\") }\n"}, "17", "dynamic version (latest.release)", "", ""},
		{"a SNAPSHOT", map[string]string{"app/build.gradle": "dependencies { implementation \"x:lib:2.0-SNAPSHOT\" }\n"}, "17", "a SNAPSHOT (2.0-SNAPSHOT)", "", ""},
		{"a range", map[string]string{"app/build.gradle": "dependencies { implementation 'x:lib:[1.0,2.0)' }\n"}, "17", "a version range", "", ""},
		{"the project's own SNAPSHOT version is no dependency", map[string]string{"app/build.gradle": "version = '1.0-SNAPSHOT'\n"}, "17", "", "", ""},
		{"a plugin's dynamic version", map[string]string{"app/build.gradle.kts": "plugins { id(\"x.y\") version \"1.+\" }\n"}, "17", "plugin x.y is a dynamic version", "", ""},
		{"the catalog's dynamic version", map[string]string{"gradle/libs.versions.toml": "[versions]\nlib = \"3.+\" # moving\n"}, "17", "gradle/libs.versions.toml: a dynamic version (3.+)", "", ""},
		{"the catalog's rich version", map[string]string{"gradle/libs.versions.toml": "[libraries]\nlib = { module = \"x:lib\", version = { strictly = \"[1,2)\" } }\n"}, "17", "a version range", "", ""},
		{"a commented catalog entry is not read", map[string]string{"gradle/libs.versions.toml": "[versions]\nlib = \"3.1\" # version = \"3.+\" before\n"}, "17", "", "", ""},
		{"a Git-reading plugin", map[string]string{"app/build.gradle": "plugins { id 'com.palantir.git-version' version '3.1.0' }\n"}, "17", "reads the Git repository", "", ""},
		{"Android", map[string]string{"app/build.gradle.kts": "plugins { id(\"com.android.application\") }\n"}, "17", "", "com.android.application", ""},
		{"Android from the catalog", map[string]string{"gradle/libs.versions.toml": "[plugins]\nandroid-library = { id = \"com.android.library\", version = \"8.7.0\" }\n"}, "17", "", "com.android.library", ""},
		{"Android on the class path", map[string]string{"build.gradle": "buildscript { dependencies { classpath 'com.android.tools.build:gradle:8.7.0' } }\n"}, "17", "", "com.android.tools.build:gradle:8.7.0", ""},
		{"Develocity", map[string]string{"settings.gradle": "plugins { id 'com.gradle.develocity' version '4.0' }\n" + settings}, "17", "", "", "com.gradle.develocity"},
		{"Gradle Enterprise in Kotlin", map[string]string{"settings.gradle": "", "settings.gradle.kts": "plugins { id(\"com.gradle.enterprise\") version \"3.19\" }\ninclude(\"core\", \"app\")\n"}, "17", "", "", "com.gradle.enterprise"},
		{"the build scan plugin in the root script", map[string]string{"build.gradle": "plugins { id 'com.gradle.build-scan' version '3.0' }\n"}, "17", "", "", "com.gradle.build-scan"},
		{"an included build beside the build", map[string]string{"settings.gradle": "includeBuild('../lib')\n" + settings}, "17", "settings.gradle: includeBuild names ../lib, outside the build", "", ""},
		{"a plugin build beside the build", map[string]string{"settings.gradle": "", "settings.gradle.kts": "pluginManagement { includeBuild(\"../logic\") }\ninclude(\"core\", \"app\")\n"}, "17", "includeBuild names ../logic, outside", "", ""},
		{"an included build in the tree", map[string]string{"settings.gradle": "includeBuild 'logic'\n" + settings, "logic/settings.gradle": "", "logic/build.gradle": "java { sourceCompatibility = JavaVersion.VERSION_21 }\n"}, "17", "", "", ""},
		{"an included build in the tree that includes one outside it", map[string]string{"settings.gradle": "includeBuild('logic') { name = 'l' }\n" + settings, "logic/settings.gradle": "includeBuild '../../more'\n"}, "17", "logic/settings.gradle: includeBuild names ../../more, outside", "", ""},
		{"an included build in the tree that includes another in it", map[string]string{"settings.gradle": "includeBuild('logic')\n" + settings, "logic/settings.gradle": "includeBuild '../more'\n"}, "17", "", "", ""},
		{"an included build on a dynamic version", map[string]string{"settings.gradle": "includeBuild('logic')\n" + settings, "logic/settings.gradle": "", "logic/build.gradle": "dependencies { implementation 'x:lib:1.+' }\n"}, "17", "logic/build.gradle: x:lib is a dynamic version", "", ""},
		{"an included build named by a value", map[string]string{"settings.gradle": "includeBuild(logicDir)\n" + settings}, "17", "includeBuild names a path jk cannot read", "", ""},
		{"a script applied from outside", map[string]string{"app/build.gradle": "apply from: '../../shared/common.gradle'\n"}, "17", "app/build.gradle: apply from names ../../shared/common.gradle, outside", "", ""},
		{"a script applied from outside in Kotlin", map[string]string{"app/build.gradle.kts": "apply(from = \"${rootDir}/../common.gradle.kts\")\n"}, "17", "outside the build", "", ""},
		{"a script applied from a URL", map[string]string{"build.gradle": "apply from: 'https://example.com/common.gradle'\n"}, "17", "apply from names https://example.com/common.gradle, which is fetched", "", ""},
		{"a script applied in the tree", map[string]string{"app/build.gradle": "apply from: '../gradle/common.gradle'\n", "core/build.gradle": "apply from: \"$rootDir/gradle/common.gradle\"\n" + coreScript, "gradle/common.gradle": "ext.x = 1\n"}, "17", "", "", ""},
		{"a script applied in the tree that leaves it", map[string]string{"app/build.gradle": "apply from: rootProject.file('gradle/common.gradle')\n", "gradle/common.gradle": "apply from: '../../x.gradle'\n"}, "17", "gradle/common.gradle: apply from names ../../x.gradle, outside", "", ""},
		{"a project's directory outside", map[string]string{"settings.gradle": settings + "include ':shared'\nproject(':shared').projectDir = new File(settingsDir, '../shared')\n"}, "17", "a projectDir is ../shared, outside", "", ""},
		{"a project's directory in the tree", map[string]string{"settings.gradle": settings + "include ':x'\nproject(':x').projectDir = file(\"$rootDir/modules/x\")\nproject(':core').projectDir = file(\"modules/$n\")\n"}, "17", "", "", ""},
		{"a project's directory computed", map[string]string{"settings.gradle": settings + "project(':core').projectDir = file(base + '/core')\n"}, "17", "a projectDir is a path jk cannot read", "", ""},
		{"projects beside the root", map[string]string{"settings.gradle": settings + "includeFlat 'shared'\n"}, "17", "includeFlat", "", ""},
		{"a source directory outside", map[string]string{"app/build.gradle": "sourceSets { main { java { srcDir '../../shared/src' } } }\n"}, "17", "it names ../../shared/src, outside", "", ""},
		{"a sibling's directory", map[string]string{"app/build.gradle": "sourceSets { main { java { srcDir '../core/src/gen' } } }\n"}, "17", "", "", ""},
		{"buildSrc's catalog", map[string]string{"buildSrc/settings.gradle": "dependencyResolutionManagement { versionCatalogs { libs { from(files('../gradle/libs.versions.toml')) } } }\n"}, "17", "", "", ""},
		{"a commented included build is not read", map[string]string{"settings.gradle": "// includeBuild '../lib'\n" + settings}, "17", "", "", ""},
		{"a commented Develocity is not read", map[string]string{"settings.gradle": "// id 'com.gradle.develocity'\n" + settings}, "17", "", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := buildTree(t, c.files)
			if c.files["settings.gradle"] == "" && c.files["settings.gradle.kts"] != "" {
				_ = os.Remove(filepath.Join(root, "settings.gradle"))
			}
			b, err := readBuild(root)
			if err != nil {
				t.Fatal(err)
			}
			if got := b.javaLevel(); got != c.level {
				t.Errorf("java level %q, want %q", got, c.level)
			}
			got := b.uncacheable()
			if (c.uncacheable == "") != (got == "") || !strings.Contains(got, c.uncacheable) {
				t.Errorf("uncacheable %q, want %q", got, c.uncacheable)
			}
			if _, plugin := b.android(); plugin != c.android {
				t.Errorf("android %q, want %q", plugin, c.android)
			}
			if _, plugin := b.buildScan(); plugin != c.scan {
				t.Errorf("build scan %q, want %q", plugin, c.scan)
			}
		})
	}
}

func TestJDKRequest(t *testing.T) {
	wrapper := func(v string) map[string]string {
		return map[string]string{"gradle/wrapper/gradle-wrapper.properties": "distributionBase=GRADLE_USER_HOME\ndistributionUrl=https\\://services.gradle.org/distributions/gradle-" + v + "-bin.zip\n"}
	}
	cases := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"the scripts' level", nil, "17"},
		{"a version manager's pin first", map[string]string{".java-version": "21\n"}, "21"},
		{"Gradle 9 runs on 17 at least", merge(wrapper("9.7.1"), map[string]string{"core/build.gradle": "options.release = 11\n"}), "17"},
		{"Gradle 8 does not raise it", merge(wrapper("8.14.3"), map[string]string{"core/build.gradle": "options.release = 11\n"}), "11"},
		{"Gradle 10's all distribution", merge(wrapper("10.0"), map[string]string{"core/build.gradle": "plugins { id 'java' }\n"}), "17"},
		{"nothing says", map[string]string{"core/build.gradle": "plugins { id 'java' }\n"}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b, err := readBuild(buildTree(t, c.files))
			if err != nil {
				t.Fatal(err)
			}
			if got := jdkRequest(b); got != c.want {
				t.Errorf("request %q, want %q", got, c.want)
			}
		})
	}
}

func merge(ms ...map[string]string) map[string]string {
	out := map[string]string{}
	for _, m := range ms {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

func TestSelectTests(t *testing.T) {
	root := buildTree(t, map[string]string{
		"core/src/test/java/com/acme/SharedTest.java": "", "app/src/test/kotlin/com/acme/SharedTest.kt": "",
		"core/src/test/java/fixture/build.gradle": "", "core/src/test/java/fixture/MainTest.java": "",
	})
	b, err := readBuild(root)
	if err != nil {
		t.Fatal(err)
	}
	m := &member{id: ".", dir: root, label: "greeter", build: b}
	cases := []struct {
		name    string
		sel     protocol.TestSelection
		tasks   []testTask
		applied []string
		err     bool
	}{
		{"a class: its project's task", protocol.TestSelection{Containers: []string{"GreeterTest"}},
			[]testTask{{":core", []string{"GreeterTest"}}}, []string{"containers"}, false},
		{"a qualified class and cases", protocol.TestSelection{Containers: []string{"com.acme.core.GreeterTest"}, Cases: []string{"greets", "other"}},
			[]testTask{{":core", []string{"com.acme.core.GreeterTest.greets", "com.acme.core.GreeterTest.other"}}}, []string{"containers", "cases"}, false},
		{"a qualified class in another package is not that project's", protocol.TestSelection{Containers: []string{"com.other.GreeterTest"}},
			[]testTask{{"", []string{"com.other.GreeterTest"}}}, []string{"containers"}, false},
		{"a Kotlin test class", protocol.TestSelection{Containers: []string{"MainTest"}},
			[]testTask{{":app", []string{"MainTest"}}}, []string{"containers"}, false},
		{"a pattern: every project's task", protocol.TestSelection{Containers: []string{"*Test"}},
			[]testTask{{"", []string{"*Test"}}}, []string{"containers"}, false},
		{"a case alone", protocol.TestSelection{Cases: []string{"greets"}},
			[]testTask{{"", []string{"*.greets"}}}, []string{"cases"}, false},
		{"a project directory", protocol.TestSelection{Containers: []string{"core/"}},
			[]testTask{{":core", nil}}, []string{"containers"}, false},
		{"a project by its path", protocol.TestSelection{Containers: []string{":app"}},
			[]testTask{{":app", nil}}, []string{"containers"}, false},
		{"a project directory and a case", protocol.TestSelection{Containers: []string{"core"}, Cases: []string{"greets"}},
			[]testTask{{":core", []string{"*.greets"}}}, []string{"containers", "cases"}, false},
		{"a test source file", protocol.TestSelection{Containers: []string{"app/src/test/kotlin/com/acme/app/MainTest.kt"}},
			[]testTask{{":app", []string{"com.acme.app.MainTest"}}}, []string{"containers"}, false},
		{"two classes of two projects", protocol.TestSelection{Containers: []string{"GreeterTest", "MainTest"}},
			[]testTask{{":core", []string{"GreeterTest"}}, {":app", []string{"MainTest"}}}, []string{"containers"}, false},
		{"a class two projects have, of a nested build's none", protocol.TestSelection{Containers: []string{"SharedTest", "GreeterTest", "com.acme.SharedTest"}},
			[]testTask{{":app", []string{"SharedTest", "com.acme.SharedTest"}}, {":core", []string{"SharedTest", "GreeterTest", "com.acme.SharedTest"}}}, []string{"containers"}, false},
		{"a tag is not Gradle's", protocol.TestSelection{IncludeTags: []string{"slow"}}, nil, nil, true},
		{"the guard is not Gradle's", protocol.TestSelection{Guard: true}, nil, nil, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, d := selectTests(m, &c.sel)
			if (d != nil) != c.err {
				t.Fatalf("diagnostic %+v, want error %v", d, c.err)
			}
			if c.err {
				return
			}
			if !reflect.DeepEqual(s.tasks, c.tasks) || !slices.Equal(s.applied, c.applied) {
				t.Errorf("tasks %+v applied %v, want %+v %v", s.tasks, s.applied, c.tasks, c.applied)
			}
		})
	}
}

// gradleHome makes a Gradle installation's shape under dir.
func gradleHome(t *testing.T, dir, version string) string {
	write(t, dir, map[string]string{"lib/gradle-launcher-" + version + ".jar": "", "bin/gradle": "", "bin/gradle.bat": ""})
	return dir
}

// realDir is a new temp directory by its real path: the temp directory may be a link (macOS) or a
// short name (Windows), and an installed tool found on PATH is named by its real path.
func realDir(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestGradleTool(t *testing.T) {
	root, home := t.TempDir(), realDir(t)
	write(t, root, map[string]string{"gradlew.bat": "", "gradlew": ""})
	win := protocol.Platform{OS: "windows", Arch: "amd64"}
	if got, ok := gradleTool.Find(root, nil, win); !ok || got.Exe != filepath.Join(root, "gradlew.bat") || !got.Wrapper || got.Identity() != "wrapper" {
		t.Errorf("Windows' wrapper: %+v %v", got, ok)
	}
	gradleHome(t, home, "9.7.1")
	got, ok := gradleTool.Find(t.TempDir(), map[string]string{"GRADLE_HOME": home}, protocol.Platform{OS: "linux", Arch: "amd64"})
	if !ok || got.Exe != filepath.Join(home, "bin", "gradle") || got.Version != "9.7.1" || got.Identity() != "gradle-9.7.1" {
		t.Errorf("GRADLE_HOME's Gradle: %+v %v", got, ok)
	}
	if got, ok := gradleTool.Find(t.TempDir(), map[string]string{"PATH": filepath.Join(home, "bin")}, win); !ok || got.Exe != filepath.Join(home, "bin", "gradle.bat") {
		t.Errorf("gradle.bat on PATH: %+v %v", got, ok)
	}
}

func TestMemberAction(t *testing.T) {
	root := buildTree(t, nil)
	b, err := readBuild(root)
	if err != nil {
		t.Fatal(err)
	}
	g := gradleHome(t, realDir(t), "9.7.1")
	user := t.TempDir()
	env := map[string]string{"PATH": filepath.Join(g, "bin"), "HOME": user}
	plat := protocol.Platform{OS: "linux", Arch: "amd64"}
	tok := "toolchain:jdk:temurin-21.0.5"
	all := func(names ...string) []string {
		var out []string
		for _, p := range []string{"root", "core", "app"} {
			for _, n := range names {
				out = append(out, n+"-"+p)
			}
		}
		return out
	}
	cases := []struct {
		name    string
		verb    string
		req     *protocol.BuildRequest
		offline bool
		env     map[string]string
		id      string
		args    string // the argv after the tool
		outputs []string
		tests   bool
	}{
		{"build runs the tests", "build", nil, false, nil, ".:gradle:build", "--console=plain --no-scan --continue build",
			all("classes", "resources", "libs", "distributions", "test-results"), true},
		{"build without tests", "build", &protocol.BuildRequest{SkipTests: true}, false, nil, ".:gradle:build-no-tests", "--console=plain --no-scan --continue build -x test",
			all("classes", "resources", "libs", "distributions"), false},
		{"a check build compiles the tests", "build", &protocol.BuildRequest{SkipKinds: []string{KindTest}}, false, nil, ".:gradle:build-test-classes", "--console=plain --no-scan --continue build testClasses -x test",
			all("classes", "resources", "libs", "distributions"), false},
		{"compile", "compile", nil, false, nil, ".:gradle:classes", "--console=plain --no-scan --continue classes", all("classes", "resources"), false},
		{"offline", "test", nil, true, nil, ".:gradle:build", "--offline --console=plain --no-scan --continue build",
			all("classes", "resources", "libs", "distributions", "test-results"), true},
		{"a selection", "test", &protocol.BuildRequest{Tests: &protocol.TestSelection{Containers: []string{"com.acme.core.GreeterTest"}, Cases: []string{"greets"}}}, false, nil, ".:gradle:test",
			"--console=plain --no-scan --continue :core:test --tests com.acme.core.GreeterTest.greets",
			[]string{"classes-root", "resources-root", "classes-core", "resources-core", "test-results-core", "classes-app", "resources-app"}, true},
		{"a pattern selects every project's tests", "test", &protocol.BuildRequest{Tests: &protocol.TestSelection{Containers: []string{"*Test"}}}, false, nil, ".:gradle:test",
			"--console=plain --no-scan --continue test --tests *Test",
			all("classes", "resources", "test-results"), true},
		{"a build scan let through publishes as configured", "build", nil, false, map[string]string{ScanEnv: "1"}, ".:gradle:build", "--console=plain --continue build",
			all("classes", "resources", "libs", "distributions", "test-results"), true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := &member{id: ".", dir: root, label: "greeter", build: b, offline: c.offline}
			e := merge(env, c.env)
			a, diags, _ := memberAction(m, tok, plat, c.verb, c.req, e)
			if a == nil {
				t.Fatalf("no action: %+v", diags)
			}
			if a.ID != c.id {
				t.Errorf("id %q, want %q", a.ID, c.id)
			}
			if a.Run.Exec.Argv[0] != filepath.Join(g, "bin", "gradle") {
				t.Errorf("runs %s", a.Run.Exec.Argv[0])
			}
			// The test's HOME is not the account's, so Gradle's JVM is told it.
			if got := a.Run.Exec.Argv[1]; got != "-Duser.home="+user {
				t.Errorf("the build's home: %q, want %s", got, user)
			}
			if got := strings.Join(a.Run.Exec.Argv[2:], " "); got != c.args {
				t.Errorf("argv %q, want %q", got, c.args)
			}
			var outs []string
			for _, o := range a.Outputs {
				outs = append(outs, o.Name)
			}
			slices.Sort(outs)
			want := slices.Clone(c.outputs)
			slices.Sort(want)
			if !slices.Equal(outs, want) {
				t.Errorf("outputs %v, want %v", outs, want)
			}
			if (a.Tests != nil) != c.tests || (len(a.Reports) > 0) != c.tests {
				t.Errorf("tests %v reports %d, want tests %v", a.Tests, len(a.Reports), c.tests)
			}
			for _, r := range a.Reports {
				// Each report stays in place; it is current as a whole when Gradle says its
				// project's test task is, and only then (another project's word is not its own).
				project := strings.TrimPrefix(r.Output, "test-results-")
				task := map[string]string{"root": ":test", "core": ":core:test", "app": ":app:test"}[project]
				if r.Kept == nil {
					t.Fatalf("report %s is not kept in place", r.Output)
				}
				re := regexp.MustCompile(r.Kept.Current)
				for line, want := range map[string]bool{
					"> Task " + task + " UP-TO-DATE": true, "> Task " + task + " FROM-CACHE": true, "> Task " + task + " UP-TO-DATE\r": true,
					"> Task " + task: false, "> Task " + task + " FAILED": false, "> Task " + task + " SKIPPED": false,
					"> Task :other" + task + " UP-TO-DATE": false, "> Task " + task + "Classes UP-TO-DATE": false,
				} {
					if re.MatchString(line) != want {
						t.Errorf("report %s: %q says it is current: %v, want %v", r.Output, line, !want, want)
					}
				}
			}
			for _, o := range a.Outputs {
				// Gradle's outputs are updated in place, kept by digest; the reports are kept as
				// files, left in place before each run (their report says how jkd tells a report
				// of an earlier run from this one's).
				want := protocol.StoreDigest
				if strings.HasPrefix(o.Name, "test-results-") {
					want = protocol.StoreFiles
				}
				if o.Store != want || o.Base != protocol.BaseMember || !o.Optional {
					t.Errorf("output %+v: want store %s in the tree", o, want)
				}
			}
			if a.Cacheable != nil {
				t.Errorf("a build with nothing outside it is not cacheable")
			}
			if !slices.Contains(a.Inputs[0].Exclude, "core/build/**") || !slices.Contains(a.Inputs[0].Exclude, "build/**") || !slices.Contains(a.Inputs[0].Exclude, "**/.gradle/**") {
				t.Errorf("the sources take in a build directory: %v", a.Inputs[0].Exclude)
			}
			if len(diags) != 1 || diags[0].Code != "gradle:tool" || !strings.Contains(diags[0].Message, "Gradle 9.7.1") {
				t.Errorf("diagnostics %+v, want the tool's info", diags)
			}
		})
	}

	// What outside the tree is keyed: the person's gradle.properties and init scripts.
	key := func(e map[string]string) map[string]string {
		m := &member{id: ".", dir: root, label: "greeter", build: b}
		a, diags, _ := memberAction(m, tok, plat, "build", nil, e)
		if a == nil {
			t.Fatalf("no action: %+v", diags)
		}
		out := map[string]string{}
		for _, k := range a.Key.Material {
			out[k.Name] = *k.Value
			// A file of the person's may hold a login; one that is not there holds none.
			if want := strings.HasPrefix(k.Name, "user-") && *k.Value != "absent"; k.Personal != want {
				t.Errorf("%s %s: personal %v", k.Name, *k.Value, k.Personal)
			}
		}
		return out
	}
	before := key(env)
	if before["gradle"] != "gradle-9.7.1" || before["user-gradle-properties"] != "absent" {
		t.Errorf("key %v", before)
	}
	write(t, user, map[string]string{".gradle/gradle.properties": "org.gradle.jvmargs=-Xmx2g\n", ".gradle/init.d/mirror.gradle": "x"})
	after := key(env)
	if after["user-gradle-properties"] == "absent" || after["user-init-d"] == before["user-init-d"] {
		t.Errorf("the person's gradle.properties and init.d are not keyed: %v", after)
	}
	other := t.TempDir()
	if moved := key(merge(env, map[string]string{"GRADLE_USER_HOME": other})); moved["user-gradle-properties"] != "absent" {
		t.Errorf("GRADLE_USER_HOME is not where the person's Gradle home is read: %v", moved)
	}

	// A GRADLE_OPTS of the person's comes after jk's, which stand unless it says otherwise.
	for v, want := range map[string]string{"": jvmtool.UTF8Output, "-Xmx1g": jvmtool.UTF8Output + " ${env:GRADLE_OPTS}"} {
		a, _, _ := memberAction(&member{id: ".", dir: root, label: "greeter", build: b}, tok, plat, "test", nil, merge(env, map[string]string{"GRADLE_OPTS": v}))
		if got := a.Run.Exec.Env["GRADLE_OPTS"]; got != want {
			t.Errorf("with the person's GRADLE_OPTS %q: %q, want %q", v, got, want)
		}
	}

	// The variables that change the build are inputs, set or not for the launcher's, and one is as
	// good as another when none of them is named: any the job has.
	envs := func(e map[string]string) []string {
		a, _, _ := memberAction(&member{id: ".", dir: root, label: "greeter", build: b}, tok, plat, "build", nil, e)
		var out []string
		for _, in := range a.Inputs {
			if in.Role == "env" {
				out = append(out, in.Env)
			}
		}
		return out
	}
	if got := envs(env); !slices.Equal(got, []string{"GRADLE_OPTS", "JAVA_OPTS"}) {
		t.Errorf("env inputs %v", got)
	}
	if got := envs(merge(env, map[string]string{"ORG_GRADLE_PROJECT_flavor": "x", "ORG_GRADLE": "y"})); !slices.Equal(got, []string{"GRADLE_OPTS", "JAVA_OPTS", "ORG_GRADLE_PROJECT_flavor"}) {
		t.Errorf("env inputs %v, want the project property's", got)
	}
	for _, n := range []string{"ORG_GRADLE_PROJECT_*", "GRADLE_OPTS", "JAVA_OPTS"} {
		if !slices.Contains(PlanEnv, n) {
			t.Errorf("%s does not reach the plan: %v", n, PlanEnv)
		}
	}

	// A pass is not kept, with an info diagnostic saying why.
	dyn := buildTree(t, map[string]string{"app/build.gradle": "dependencies { implementation 'x:lib:1.+' }\n"})
	db, err := readBuild(dyn)
	if err != nil {
		t.Fatal(err)
	}
	a, diags, _ := memberAction(&member{id: ".", dir: dyn, label: "greeter", build: db}, tok, plat, "build", nil, env)
	if a == nil || a.Cacheable == nil || *a.Cacheable || len(diags) != 2 || diags[1].Code != "gradle:uncacheable" || !strings.Contains(diags[1].Message, "x:lib is a dynamic version") {
		t.Errorf("a dynamic version: action %v diagnostics %+v", a, diags)
	}
	// A project directory of a larger build: the root's wrapper, not kept.
	sub := filepath.Join(root, "core")
	write(t, root, map[string]string{"gradlew": "#!/bin/sh\n"})
	_ = os.Chmod(filepath.Join(root, "gradlew"), 0o755)
	sb, err := readBuild(sub)
	if err != nil {
		t.Fatal(err)
	}
	a, diags, _ = memberAction(&member{id: ".", dir: sub, label: "core", build: sb}, tok, plat, "build", nil, env)
	// The job is a Unix one's; a Windows host keeps no executable bit, so there the wrapper runs
	// through sh, as a checkout that lost the bit does.
	wrapper := []string{filepath.Join(root, "gradlew")}
	if runtime.GOOS == "windows" {
		wrapper = []string{"sh", wrapper[0]}
	}
	if a == nil || !slices.Equal(a.Run.Exec.Argv[:len(wrapper)], wrapper) || a.Cacheable == nil || !strings.Contains(diags[len(diags)-1].Message, "the build's root is") {
		t.Errorf("a project directory: action %+v diagnostics %+v", a, diags)
	} else if outs := a.Outputs; len(outs) == 0 || outs[0].Path != "build/classes" {
		t.Errorf("a project directory's outputs: %+v", outs)
	}
	_ = os.Remove(filepath.Join(root, "gradlew"))

	// Refusals, each with its remedy: Android, a build scan, jk run, a verb Gradle is not driven
	// for, no Gradle, no JDK.
	for _, c := range []struct {
		name, verb, tok string
		files           map[string]string
		env             map[string]string
		want            []string
	}{
		{"android", "build", tok, map[string]string{"app/build.gradle": "plugins { id 'com.android.application' }\n"}, env,
			[]string{"an Android build (app/build.gradle applies com.android.application) is refused", "build it with Gradle or Android Studio"}},
		{"build scan", "test", tok, map[string]string{"settings.gradle": "plugins { id 'com.gradle.develocity' version '4.0' }\n" + settings}, env,
			[]string{"settings.gradle applies com.gradle.develocity, which can publish a build scan", "Set JK_GRADLE_BUILD_SCAN=1 to let the build publish as it is configured, or build with Gradle itself"}},
		{"run", "run", tok, nil, env, []string{"jk run does not start", "run it with Gradle, or jk import"}},
		{"publish", "publish", tok, nil, env, []string{"jk publish is not available", "jk import moves it to JumpKick Java"}},
		{"no gradle", "build", tok, nil, map[string]string{"HOME": t.TempDir()}, []string{"no Gradle", "install Gradle or add the Gradle wrapper"}},
		{"no jdk", "build", "", nil, env, []string{"no JDK is bound", `request "17"`}},
	} {
		t.Run(c.name, func(t *testing.T) {
			b, err := readBuild(buildTree(t, c.files))
			if err != nil {
				t.Fatal(err)
			}
			m := &member{id: ".", dir: b.Root, label: "greeter", build: b, request: jdkRequest(b)}
			a, diags, _ := memberAction(m, c.tok, plat, c.verb, nil, c.env)
			if a != nil || len(diags) != 1 || diags[0].Severity != protocol.SeverityError {
				t.Fatalf("action %v diagnostics %+v, want one error", a, diags)
			}
			for _, w := range c.want {
				if !strings.Contains(diags[0].Message, w) {
					t.Errorf("%q lacks %q", diags[0].Message, w)
				}
			}
		})
	}
}

func TestCollectResults(t *testing.T) {
	root := buildTree(t, map[string]string{
		"core/src/test/java/com/acme/core/GreeterTest.java": "",
		"core/build/test-results/test/TEST-com.acme.core.GreeterTest.xml": `<?xml version="1.0" encoding="UTF-8"?>
<testsuite name="com.acme.core.GreeterTest" tests="3" skipped="1" failures="1" errors="0" time="0.031">
  <properties/>
  <testcase name="greets()" classname="com.acme.core.GreeterTest" time="0.012"/>
  <testcase name="fails()" classname="com.acme.core.GreeterTest" time="0.005">
    <failure message="org.opentest4j.AssertionFailedError: expected: &lt;1&gt; but was: &lt;2&gt;" type="org.opentest4j.AssertionFailedError">org.opentest4j.AssertionFailedError: expected: &lt;1&gt; but was: &lt;2&gt;
	at app//org.junit.jupiter.api.AssertionUtils.fail(AssertionUtils.java:38)
	at app//com.acme.core.GreeterTest.fails(GreeterTest.java:17)
</failure>
  </testcase>
  <testcase name="[1] ada" classname="com.acme.core.GreeterTest" time="0"><skipped/></testcase>
  <system-out><![CDATA[]]></system-out>
</testsuite>`,
		"core/build/test-results/test/binary/output.bin": "not a report",
	})
	b, err := readBuild(root)
	if err != nil {
		t.Fatal(err)
	}
	m := &member{id: ".", dir: root, label: "greeter", build: b}
	res, err := collectResults(m, []string{filepath.Join(root, "core", "build", "test-results", "test"), filepath.Join(root, "app", "build", "test-results", "test")})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Containers) != 1 {
		t.Fatalf("containers %+v", res.Containers)
	}
	c := res.Containers[0]
	if !slices.Equal(c.Container, []string{"core", "com.acme.core.GreeterTest"}) || c.Tests != 3 || c.Failed != 1 || c.Skipped != 1 || c.DurationMs != 31 {
		t.Errorf("container %+v", c)
	}
	var outcomes []string
	for _, cs := range res.Cases {
		outcomes = append(outcomes, cs.Test.Case+"="+string(cs.Outcome))
	}
	if want := []string{"greets=passed", "fails=failed", "[1] ada=skipped"}; !slices.Equal(outcomes, want) {
		t.Errorf("cases %v, want %v", outcomes, want)
	}
	f := res.Cases[1]
	wantLoc := &protocol.Location{File: filepath.Join(root, "core", "src", "test", "java", "com", "acme", "core", "GreeterTest.java"), Line: 17}
	if f.Exception != "org.opentest4j.AssertionFailedError" || !reflect.DeepEqual(f.Location, wantLoc) {
		t.Errorf("failure %+v (location %+v)", f, f.Location)
	}
	// The root project's tests are under the build's name.
	write(t, root, map[string]string{"build/test-results/test/TEST-RootTest.xml": `<testsuite name="RootTest"><testcase name="ok()" classname="RootTest"/></testsuite>`})
	res, err = collectResults(m, []string{filepath.Join(root, "build", "test-results", "test")})
	if err != nil || len(res.Containers) != 1 || !slices.Equal(res.Containers[0].Container, []string{"greeter", "RootTest"}) {
		t.Errorf("the root project's container: %+v %v", res.Containers, err)
	}
}

func TestDescriptor(t *testing.T) {
	d := New(Options{}).Descriptor()
	var got []string
	for _, n := range d.NativeFiles {
		got = append(got, n.Pattern+"="+n.Role)
	}
	want := []string{"settings.gradle.kts=build", "settings.gradle=build", "build.gradle.kts=build", "build.gradle=build", "gradlew=wrapper", "gradlew.bat=wrapper"}
	if !slices.Equal(got, want) {
		t.Errorf("native files %v, want %v", got, want)
	}
}

// bindJDK binds every member's JDK request to one install, as jkd's toolchain service would.
type bindJDK struct{}

func (bindJDK) Bind(_ context.Context, _ *pack.Host, member string, reqs []protocol.ToolchainRequest) ([]protocol.BoundToolchain, error) {
	var out []protocol.BoundToolchain
	for range reqs {
		out = append(out, protocol.BoundToolchain{Member: member, Toolchain: "toolchain:jdk:temurin-21.0.5", Home: "/opt/jdk"})
	}
	return out, nil
}

// TestContract drives the pack through jkd's side of the pack contract: describe, member/read and
// plan/actions on a build, every message checked against the schemas, the action validated
// against the descriptor (depth delegate's in-tree outputs, stores, exec substitutions).
func TestContract(t *testing.T) {
	root := buildTree(t, map[string]string{"gradlew": "", "gradlew.bat": ""})
	_ = os.Chmod(filepath.Join(root, "gradlew"), 0o755)
	serve := func(ctx context.Context, rwc io.ReadWriteCloser) error { return New(Options{}).Serve(ctx, rwc) }
	for _, verb := range []string{"build", "test"} {
		r := packtest.Run(t, packtest.Peer{Pack: PackName, Serve: serve}, packtest.Options{
			Members: []pack.Member{{ID: ".", Dir: root, Pack: PackName}},
			Verb:    verb,
			Bind:    bindJDK{},
		})
		if r == nil || r.Plan == nil || len(r.Plan.Actions) != 1 {
			t.Fatalf("%s: the plan holds no one action: %+v", verb, r)
		}
	}
}

// A directory of test sources that cannot be read is said, and nothing is selected by what the
// rest holds: the class may be there too. A project without test sources is no such error.
func TestSelectTestsUnreadable(t *testing.T) {
	root := buildTree(t, nil)
	b, err := readBuild(root)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "core/src/test/java/com/acme/core")
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o755) })
	if _, err := os.ReadDir(dir); err == nil {
		t.Skip("this user, or this system, reads a directory of mode 0")
	}
	m := &member{id: ".", dir: root, label: "acme", build: b}
	s, d := selectTests(m, &protocol.TestSelection{Containers: []string{"MainTest"}})
	if d == nil || d.Severity != protocol.SeverityError || !strings.Contains(d.Message, dir) {
		t.Errorf("selected %+v, said %+v", s, d)
	}
}

// Two rows of a parameterised test with one name are two cases, so a row that failed before one
// that passed is not taken for a test that passed when run again.
func TestCollectResultsKeepsEqualNamesApart(t *testing.T) {
	root := buildTree(t, map[string]string{"core/build/test-results/test/TEST-com.acme.core.RowsTest.xml": `<testsuite name="com.acme.core.RowsTest">
  <testcase name="same" classname="com.acme.core.RowsTest"><failure message="no"/></testcase>
  <testcase name="same" classname="com.acme.core.RowsTest"/>
</testsuite>`})
	b, err := readBuild(root)
	if err != nil {
		t.Fatal(err)
	}
	res, err := collectResults(&member{id: ".", dir: root, label: "greeter", build: b}, []string{filepath.Join(root, "core", "build", "test-results", "test")})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Cases) != 2 || res.Cases[0].Test.Case != "same" || res.Cases[1].Test.Case != "same (2)" {
		t.Errorf("cases %+v", res.Cases)
	}
}
