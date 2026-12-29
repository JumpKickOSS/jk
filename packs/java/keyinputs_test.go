package javapack_test

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/pack/packtest"
	"jumpkick.build/jk/packs/java/javatest"
	"jumpkick.build/jk/protocol"
)

// TestJavaKeyInputs: every kind of input the pack host writes into a key is edited by a row here,
// alone, and the item of that kind must move; or it is in keyedElsewhere, with the test that proves it.
// Only plans are made: nothing is compiled.
func TestJavaKeyInputs(t *testing.T) {
	f := setup(t)
	packages := append(slices.Clone(javatest.FixturePackages), javatest.BootPackages...)
	slices.Sort(packages)
	f.stores = javatest.SeedLocal(t, t.TempDir(), slices.Compact(packages))
	f.standInTools(t)
	home, official := t.TempDir(), t.TempDir()
	steps := f.stepsPluginJar(t, home, official)
	graal := func(build string) map[string]string {
		return map[string]string{"GRAALVM_HOME": standInGraal(t, build), "PATH": ""}
	}
	graal1 := graal("1")
	kinds := packtest.NewKeyKinds(hostKeyKinds(t))
	type job struct {
		key, table string // a line of [java]; a table after it
		files      map[string]string
		verb       string
		req        string // the request, as JSON
		env        map[string]string
		jdk        string // the toolchain bound
		lib        string // the sibling's tables
	}
	src := func(rel string) map[string]string { return map[string]string{rel: "package demo\n"} }
	const main = "[java.application]\nmain = \"com.example.Greeter\"\n"
	const guards = "[guards.no-x]\nkind = \"layers\"\n"
	const corp = "[java.publish]\nrepository = \"corp\"\n\n[java.repositories.corp]\nurl = \"http://127.0.0.1:9/m/\"\ngroups = [\"com.none\"]\n"
	const snapshot = `{"publish":{"allowSnapshot":true}}`
	const boot = "[java.spring-boot]\nversion = \"4.1.2\"\n\n"
	kts := src("src/main/kotlin/demo/Main.kt")
	const kotlin = "kotlin = \"2.5.0\"\n"
	groovy := src("src/main/groovy/demo/Thing.groovy")
	script := src(".jk/scripts/after-resources.groovy")
	rootScript := map[string]string{"../.jk/scripts/after-build.groovy": "println 0\n"}
	scala := src("src/main/scala/demo/Main.scala")
	const ksp = "[java.processor-dependencies]\nlombok = \"1.18.48\"\n\n[java.build]\nksp-version = \"2.98."
	stubs := t.TempDir()
	stub := "../../" + filepath.Base(stubs) + "/a.astub" // from a member's folder, in another of the test's own
	const plugin = "[[java.kotlin-plugins]]\nid = \"com.example.plugin\"\ncoordinate = \"com.example.kotlin:plugin:2.98."
	const intellij = "[java.intellij]\nversion = \"98.1\"\nlibraries = [\"platform:core\"]\n"
	rows := []struct {
		kind     string
		on, edit job
		lib      bool // app depends on a sibling
	}{
		{kind: "source files", edit: job{files: map[string]string{"src/main/java/com/example/Greeter.java": fixtureMain + "\n"}}},
		{kind: "resource files", edit: job{files: map[string]string{"src/main/resources/greeting.txt": "hi\n"}}},
		{kind: "classpath package", on: job{table: "[java.provided-dependencies]\n"}, edit: job{table: "[java.provided-dependencies]\nlombok = \"1.18.48\"\n"}},
		{kind: "classpath output", edit: job{files: map[string]string{"src/main/java/com/example/Greeter.java": fixtureMain + "\n"}}},
		{kind: "classes output", edit: job{files: map[string]string{"src/main/java/com/example/Greeter.java": fixtureMain + "\n"}}},
		{kind: "test-classes output", edit: job{files: map[string]string{"src/test/java/com/example/GreeterTest.java": fixtureTest + "\n"}}},
		{kind: "names names", edit: job{files: map[string]string{"src/test/data/new.txt": ""}}},
		{kind: "key discoverProcessors", edit: job{table: "[java.processor-dependencies]\nlombok = \"1.18.48\"\n"}},
		{kind: "processorpath output", on: job{table: "[java.processor-dependencies]\nLIB.workspace = true\n"}, edit: job{files: map[string]string{"../LIB/src/main/java/lib/Lib.java": "1"}}, lib: true},
		{kind: "processorpath package", edit: job{table: "[java.processor-dependencies]\nlombok = \"1.18.48\"\n"}},
		// The tests' own table, and what it takes from the main one.
		{kind: "key discoverProcessors", edit: job{table: "[java.test-processor-dependencies]\ninherit = false\n"}},
		{kind: "processorpath output", on: job{table: "[java.test-processor-dependencies]\nLIB.workspace = true\n"}, edit: job{files: map[string]string{"../LIB/src/main/java/lib/Lib.java": "2"}}, lib: true},
		{kind: "processorpath package", edit: job{table: "[java.test-processor-dependencies]\nlombok = \"1.18.48\"\n"}},
		{kind: "processorpath package", on: job{table: "[java.processor-dependencies]\nlombok = \"1.18.48\"\n"}, edit: job{table: "[java.processor-dependencies]\nlombok = \"1.18.48\"\n\n[java.test-processor-dependencies]\ninherit = false\n"}},
		{kind: "template files", on: job{table: "[java.resources]\nsource-templates = [{ from = \"tpl\" }]\n", files: map[string]string{"tpl/a.java.in": "1"}}, edit: job{files: map[string]string{"tpl/a.java.in": "2"}}},
		{kind: "key templates", on: job{table: "[java.resources]\nsource-templates = [{ from = \"tpl\" }]\n", files: map[string]string{"tpl/a.java.in": "1"}}, edit: job{table: "[java.resources]\nsource-templates = [{ from = \"tpl\", to = \"b.java\" }]\n"}},
		{kind: "versions-* files", on: job{table: "[java.multi-release]\n17 = \"src/main/java17\"\n", files: src("src/main/java17/A.java")}, edit: job{files: map[string]string{"src/main/java17/A.java": "1"}}},
		{kind: "key versions", on: job{table: "[java.multi-release]\n17 = \"src/main/java17\"\n"}, edit: job{table: "[java.multi-release]\n21 = \"src/main/java17\"\n"}},
		{kind: "java-source files", on: job{key: kotlin, files: kts}, edit: job{files: map[string]string{"src/main/java/com/example/Greeter.java": fixtureMain + "\n"}}},
		{kind: "lang-source files", on: job{key: kotlin, files: kts}, edit: job{files: map[string]string{"src/main/kotlin/demo/Main.kt": "package demo\n\n"}}},
		{kind: "lang-classes output", on: job{key: kotlin, files: kts}, edit: job{files: map[string]string{"src/main/kotlin/demo/Main.kt": "package demo\n\n"}}},
		{kind: "friend output", on: job{key: kotlin, files: src("src/test/kotlin/demo/Main.kt")}, edit: job{files: map[string]string{"src/main/java/com/example/Greeter.java": fixtureMain + "\n"}}},
		{kind: "script files", on: job{files: script}, edit: job{files: map[string]string{".jk/scripts/after-resources.groovy": "1"}}},
		{kind: "reads files", on: job{files: script}, edit: job{files: map[string]string{"src/main/java/com/example/Greeter.java": fixtureMain + "\n"}}},
		{kind: "generated-resources output", on: job{files: script}, edit: job{files: map[string]string{".jk/scripts/after-resources.groovy": "1"}}},
		{kind: "generated-sources output", on: job{files: src(".jk/scripts/before-compile.groovy")}, edit: job{files: map[string]string{".jk/scripts/before-compile.groovy": "1"}}},
		{kind: "key script", on: job{files: script}, edit: job{files: src(".jk/scripts/before-compile.kts")}},
		{kind: "webapp files", on: job{table: "[java.war]\nwebapp = \"web\"\n"}, edit: job{files: map[string]string{"web/index.html": "1"}}},
		{kind: "key webapp", on: job{table: "[java.war]\nwebapp = \"web\"\n"}, edit: job{table: "[java.war]\nwebapp = \"web2\"\n"}},
		{kind: "key manifest", on: job{table: "[java.war]\nwebapp = \"web\"\n"}, edit: job{table: "[java.war]\nwebapp = \"web\"\n\n[java.manifest]\nX = \"1\"\n"}},
		{kind: "key names", on: job{table: "[java.war]\nwebapp = \"web\"\n"}, edit: job{table: "[java.war]\nwebapp = \"web\"\n\n[java.runtime-dependencies]\nlombok = \"1.18.48\"\n"}},
		{kind: "lib package", on: job{table: "[java.war]\nwebapp = \"web\"\n"}, edit: job{table: "[java.war]\nwebapp = \"web\"\n\n[java.runtime-dependencies]\nlombok = \"1.18.48\"\n"}},
		{kind: "lib output", on: job{table: "[java.war]\nwebapp = \"web\"\n"}, edit: job{files: map[string]string{"../LIB/src/main/java/lib/Lib.java": "1"}}, lib: true},
		{kind: "jar output", on: job{table: "[java.jlink]\nmodules = [\"java.base\"]\n\n" + main}, edit: job{files: map[string]string{"src/main/resources/greeting.txt": "hi\n"}}},
		{kind: "image output", on: job{table: "[java.jlink]\nmodules = [\"java.base\"]\n\n" + main}, edit: job{files: map[string]string{"src/main/resources/greeting.txt": "hi\n"}}},
		{kind: "key config", on: job{table: "[java.jlink]\nmodules = [\"java.base\"]\n\n" + main}, edit: job{table: "[java.jlink]\nmodules = [\"java.xml\"]\n\n" + main}},
		{kind: "pom output", on: job{verb: "install"}, edit: job{table: "[java.publish]\nurl = \"https://example.com\"\n"}},
		{kind: "sources output", on: job{verb: "install"}, edit: job{files: map[string]string{"src/main/java/com/example/Greeter.java": fixtureMain + "\n"}}},
		{kind: "javadoc output", on: job{verb: "install", key: "javadoc = true\n"}, edit: job{files: map[string]string{"src/main/java/com/example/Greeter.java": fixtureMain + "\n"}}},
		{kind: "after output", on: job{verb: "install"}, edit: job{files: map[string]string{"src/test/java/com/example/GreeterTest.java": fixtureTest + "\n"}}},
		{kind: "sbom-cdx output", on: job{verb: "publish", table: corp, req: snapshot}, edit: job{req: snapshot, table: corp + "\n[java.runtime-dependencies]\nlombok = \"1.18.48\"\n"}},
		{kind: "sbom-spdx output", on: job{verb: "publish", table: corp, req: snapshot}, edit: job{req: snapshot, table: corp + "\n[java.runtime-dependencies]\nlombok = \"1.18.48\"\n"}},
		{kind: "key text", on: job{verb: "publish", table: corp, req: snapshot}, edit: job{req: snapshot, key: "group = \"com.other\"\n"}},
		{kind: "env variable", on: job{env: map[string]string{"JAVA_TOOL_OPTIONS": "-Dx=1"}}, edit: job{env: map[string]string{"JAVA_TOOL_OPTIONS": "-Dx=2"}}},
		{kind: "runner-classpath package", on: job{verb: "compile"}, edit: job{verb: "build"}},
		{kind: "dependency output", on: job{table: main + "assembly = true\n"}, edit: job{files: map[string]string{"../LIB/src/main/java/lib/Lib.java": "1"}}, lib: true},
		{kind: "dependency package", on: job{table: main + "assembly = true\n"}, edit: job{table: main + "assembly = true\n\n[java.runtime-dependencies]\nlombok = \"1.18.48\"\n"}},

		{kind: "key args", edit: job{table: "[java.javac]\nargs = [\"-Xlint\"]\n"}},
		{kind: "key release", edit: job{key: "version = 21\n"}},
		{kind: "key resources", edit: job{table: "[java.resources]\ndirs = [\"other\"]\n"}},
		{kind: "key attributes", edit: job{table: "[java.manifest]\nX = \"1\"\n"}},
		{kind: "key main", edit: job{table: main}},
		{kind: "key exclude", edit: job{table: "[java.jar]\nexclude = [\"x/**\"]\n"}},
		{kind: "key roots", edit: job{table: "[java.build]\nextra-src = [\"more\"]\n", files: src("more/A.java")}},
		{kind: "key pom", edit: job{table: "[java.publish]\nurl = \"https://example.com\"\n"}},
		{kind: "key op", on: job{verb: "compile"}, edit: job{verb: "package"}},
		{kind: "key options", on: job{key: "javadoc = true\n"}, edit: job{key: "javadoc = \"strict\"\n"}},
		{kind: "key dir", on: job{table: main}, edit: job{table: main + "lib-dir = \"lib\"\n"}},
		{kind: "key unversioned", on: job{table: main + "lib-dir = \"lib\"\n"}, edit: job{table: main + "lib-dir = \"lib\"\nlib-versions = false\n"}},
		{kind: "key jvm", edit: job{table: "[java.test]\njvm-args = [\"-Dx=1\"]\n"}},
		{kind: "jvm-arg-jar package", edit: job{table: "[java.test]\njvm-args = [\"-Dx=${jar:org.apache.commons:commons-lang3}\"]\n"}},
		{kind: "key env", edit: job{table: "[test]\nenv = [{ X = \"1\" }]\n"}},
		{kind: "key envPolicy", edit: job{table: "[env]\ninherit = false\n"}},
		{kind: "key excludeTags", edit: job{table: "[test.suites.slow]\ntags = [\"slow\"]\n"}},
		{kind: "key classesPerJvm", edit: job{table: "[java.test]\nclasses-per-jvm = 1\n"}},
		{kind: "key rerunApart", edit: job{table: "[java.test]\nrerun-apart = false\n"}},
		{kind: "key fork", edit: job{table: "[test]\nserial-tags = [\"slow\"]\n"}},
		{kind: "key network", edit: job{table: "[test]\nnetwork = \"allowed\"\n"}},
		{kind: "key selection", edit: job{req: `{"tests":{"containers":["com.example.GreeterTest"]}}`}},
		{kind: "key inputOrder", edit: job{table: "[java.provided-dependencies]\nlombok = \"1.18.48\"\n"}},
		{kind: "key check", on: job{verb: "format"}, edit: job{verb: "format", req: `{"check":true}`}},
		{kind: "key lock", on: job{verb: "audit"}, edit: job{verb: "audit", table: "[java.provided-dependencies]\nlombok = \"1.18.48\"\n"}},
		{kind: "key severity", on: job{verb: "audit"}, edit: job{req: `{"audit":{"severity":"high"}}`}},
		{kind: "key policy", on: job{verb: "deny", table: "[java.deny.licenses]\nallow = [\"Apache-2.0\"]\n"}, edit: job{table: "[java.deny.licenses]\nallow = [\"MIT\"]\n"}},
		{kind: "classes:* output", on: job{verb: "guard", files: map[string]string{"../jk-guards.toml": guards}}, edit: job{files: map[string]string{"src/main/java/com/example/Greeter.java": fixtureMain + "\n"}}},
		{kind: "classpath:*", on: job{verb: "guard", files: map[string]string{"../jk-guards.toml": guards}}, edit: job{table: "[java.provided-dependencies]\nlombok = \"1.18.48\"\n"}},
		{kind: "generated:*", on: job{verb: "guard", table: "[java.resources]\nsource-templates = [{ from = \"tpl\" }]\n", files: map[string]string{"../jk-guards.toml": guards, "tpl/a.java.in": "1"}}, edit: job{files: map[string]string{"tpl/a.java.in": "2"}}},
		{kind: "source digest *", on: job{table: "[java.build]\nextra-src = [\"../shared\"]\n", files: map[string]string{"../shared/S.java": "class S {}\n"}}, edit: job{files: map[string]string{"../shared/S.java": "class S { }\n"}}},
		{kind: "java-source digest *", on: job{key: kotlin, table: "[java.build]\nextra-src = [\"../joint\"]\n", files: map[string]string{"src/main/kotlin/demo/Main.kt": kts["src/main/kotlin/demo/Main.kt"], "../joint/S.java": "class S {}\n"}}, edit: job{files: map[string]string{"../joint/S.java": "class S { }\n"}}},
		{kind: "key plugin", edit: job{table: "[java.hibernate]\nenhance = true\n"}},
		{kind: "key tools", edit: job{table: "[java.hibernate]\nenhance = true\n"}},
		{kind: "key spec", on: job{table: "[java.hibernate]\nenhance = true\n"}, edit: job{table: "[java.hibernate]\nenhance = true\ndirty-tracking = false\n"}},
		{kind: "runtime-classpath package", on: job{table: "[java.hibernate]\nenhance = true\n"}, edit: job{table: "[java.hibernate]\nenhance = true\n\n[java.runtime-dependencies]\nlombok = \"1.18.48\"\n"}},
		{kind: "runtime-classpath *", on: job{table: "[java.hibernate]\nenhance = true\n"}, edit: job{files: map[string]string{"../LIB/src/main/java/lib/Lib.java": "1"}}, lib: true},
		{kind: "project files", on: job{table: "[java.taglib]\n"}, edit: job{files: map[string]string{"src/main/resources/a/taglib": "1"}}},
		{kind: "key relocate", on: job{table: main + "assembly = true\n"}, edit: job{table: main + "assembly = true\nrelocate = { \"a.b\" = \"c.d\" }\n"}},
		{kind: "key agents", edit: job{req: `{"tests":{"debug":"localhost:5005"}}`}},
		{kind: "script file", on: job{files: rootScript}, edit: job{files: map[string]string{"../.jk/scripts/after-build.groovy": "println 1\n"}}, lib: true},
		{kind: "built output", on: job{files: rootScript}, edit: job{files: map[string]string{"../LIB/src/main/java/lib/Lib.java": "1"}}, lib: true},
		{kind: "key jvmModules", edit: job{table: "[java.javafx]\nmodules = [\"javafx.controls\"]\n"}},
		{kind: "key kotlin", on: job{key: kotlin}, edit: job{files: kts}},
		{kind: "key jdk", on: job{key: kotlin}, edit: job{files: kts}},
		{kind: "key target", on: job{key: kotlin}, edit: job{files: kts}},
		{kind: "key module", on: job{key: kotlin}, edit: job{files: kts}},
		{kind: "key javaRoots", on: job{key: kotlin}, edit: job{files: kts}},
		{kind: "key groovy", edit: job{files: script}},
		{kind: "lang-source files", edit: job{files: groovy}},
		{kind: "key spec", on: job{verb: "image", table: main}, edit: job{verb: "image", table: main + "\n[java.image]\nmain = \"com.example.Other\"\n"}},
		// The release is the member's "version" line and the project's is any: this edit takes the latter away.
		{kind: "key moduleVersion", on: job{files: src("src/main/java/module-info.java")}, edit: job{key: "version = 25\n"}},
		{kind: "key packager", on: job{table: boot + main}, edit: job{table: boot + "[java.application]\nmain = \"com.example.Other\"\n"}},
		{kind: "entry package", on: job{table: boot + main}, edit: job{table: boot + main + "\n[java.runtime-dependencies]\nlombok = \"1.18.48\"\n"}},
		{kind: "entry output", on: job{table: boot + main}, edit: job{files: map[string]string{"../LIB/src/main/java/lib/Lib.java": "1"}}, lib: true},
		{kind: "key scala", on: job{key: "scala = \"3.98.1\"\n", files: scala}, edit: job{key: "scala = \"3.98.2\"\n"}},
		{kind: "key ksp", on: job{key: kotlin, table: ksp + "1\"\n", files: kts}, edit: job{table: ksp + "2\"\n"}},
		{kind: "key language", on: job{key: kotlin, table: ksp + "1\"\n", files: kts}, edit: job{table: ksp + "1\"\n\n[java.kotlinc]\nargs = [\"-api-version\", \"2.4\"]\n"}},
		{kind: "ksp-java output", on: job{key: kotlin, table: ksp + "1\"\n", files: kts}, edit: job{files: map[string]string{"src/main/kotlin/demo/Main.kt": "package demo\n\n"}}},
		{kind: "ksp-kotlin output", on: job{key: kotlin, table: ksp + "1\"\n", files: kts}, edit: job{files: map[string]string{"src/main/kotlin/demo/Main.kt": "package demo\n\n"}}},
		{kind: "key plugins", on: job{key: kotlin, table: plugin + "1\"\n", files: kts}, edit: job{table: plugin + "2\"\n"}},
		{kind: "key plugins", on: job{key: kotlin, table: plugin + "1\"\n", files: kts}, edit: job{table: plugin + "1\"\noptions = [\"a=b\"]\n"}},
		{kind: "key args", on: job{key: kotlin, files: kts}, edit: job{table: "[java.kotlinc]\nargs = [\"-progressive\"]\n"}},
		{kind: "generated *", on: job{key: kotlin, table: steps, files: kts}, edit: job{files: map[string]string{"first/a": "1"}}},
		{kind: "step:* output", on: job{table: steps}, edit: job{files: map[string]string{"first/a": "1"}}},
		{kind: "test-classpath output", on: job{table: intellij}, edit: job{table: intellij + "since-build = \"98\"\n"}},
		{kind: "test-jvm-args output", on: job{table: intellij}, edit: job{table: intellij + "since-build = \"98\"\n"}},
		{kind: "sibling:* files", on: job{table: steps, lib: steps}, edit: job{files: map[string]string{"../LIB/shared/a": "1"}}, lib: true},
		{kind: "key graal", on: job{verb: "native", table: main, env: graal1}, edit: job{env: graal("2")}},
		{kind: "key resourceJars", on: job{verb: "native", table: main, env: graal1}, edit: job{table: main + "\n[java.micronaut]\nversion = \"98.0.0\"\n", env: graal1}, lib: true},
		{kind: "key unshipped", on: job{verb: "native", table: main, env: graal1}, edit: job{table: boot + main, env: graal1}},
		{kind: "added output", on: job{verb: "native", table: boot + main, env: graal1}, edit: job{files: map[string]string{"config/application.yml": "a: 1\n"}, env: graal1}},
		{kind: "key processorFiles", on: job{table: "[java.provided-dependencies]\nlombok = \"1.18.48\"\n"}, edit: job{files: map[string]string{"lombok.config": "lombok.accessors.chain = true\n"}}},
		{kind: "key processorFiles", on: job{table: "[java.javac]\nargs = ['-Astubs=" + stubs + "']\n", files: map[string]string{stub: "1"}}, edit: job{files: map[string]string{stub: "2"}}},
		{kind: "toolchain", edit: job{jdk: "toolchain:jdk:other-25"}},
	}
	root, wsRoot := t.TempDir(), t.TempDir()
	trusting := func(c *pack.Config) {
		c.Home = home
		c.Env = func() []string { return append(f.env(), "JK_OFFICIAL_REPO_URL="+fileURL(official)+"/") }
	}
	apart := newBuilder(t, f, filepath.Join(root, "x"), trusting)
	joined := newBuilder(t, f, filepath.Join(wsRoot, "x"), trusting)
	put := func(root, id, lib string, j job) {
		dir := filepath.Join(root, id)
		names := strings.NewReplacer("LIB", lib)
		toml := strings.Replace(fixtureToml, `"app"`, `"`+id+`"`, 1)
		if k, _, _ := strings.Cut(j.key, " ="); k != "" {
			var lines []string
			for _, l := range strings.Split(toml, "\n") {
				if !strings.HasPrefix(l, k+" =") {
					lines = append(lines, l)
				}
			}
			toml = strings.Replace(strings.Join(lines, "\n"), "[java]\n", "[java]\n"+j.key, 1)
		}
		if lib != "" {
			toml = strings.Replace(toml, "[java.dependencies]\n", "[java.dependencies]\n"+lib+".workspace = true\n", 1)
		}
		write(t, filepath.Join(dir, "jk.toml"), toml+"\n"+names.Replace(j.table))
		for name, text := range j.files {
			write(t, filepath.Join(dir, filepath.FromSlash(names.Replace(name))), text)
		}
	}
	var libs []string
	for i, r := range rows {
		id, lib, at := fmt.Sprintf("m%d", i), "", root
		if r.lib {
			lib, at = fmt.Sprintf("m%dlib", i), wsRoot
			libs = append(libs, id, lib)
			write(t, filepath.Join(wsRoot, lib, "jk.toml"), "name = \""+lib+"\"\n\n"+r.on.lib)
			write(t, filepath.Join(wsRoot, lib, "src/main/java/lib/Lib.java"), "package lib;\n\npublic class Lib {}\n")
		}
		fixtureIn(t, filepath.Join(at, id))
		put(at, id, lib, r.on)
	}
	write(t, filepath.Join(wsRoot, "jk.toml"), "name = \"ws\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[workspace]\nmembers = [\""+strings.Join(libs, `", "`)+"\"]\n")
	for i, r := range rows {
		id, b, root := fmt.Sprintf("m%d", i), apart, root
		if r.lib {
			b, root = joined, wsRoot
		}
		t.Run(r.kind, func(t *testing.T) {
			dirs := map[string]string{id: filepath.Join(root, id)}
			members := []pack.Member{{ID: id, Dir: dirs[id], Pack: "java"}}
			var siblings []protocol.WorkspaceMember
			if r.lib {
				dirs[id+"lib"] = dirs[id] + "lib"
				members = append(members, pack.Member{ID: id + "lib", Dir: dirs[id+"lib"], Pack: "java"})
				siblings = []protocol.WorkspaceMember{{Member: id, Name: id, Dir: dirs[id], Packs: []string{"java"}}, {Member: id + "lib", Name: id + "lib", Dir: dirs[id+"lib"], Packs: []string{"java"}}}
			}
			for i := range members {
				members[i].Workspace = siblings
			}
			plan := func(j job) packtest.Items {
				t.Helper()
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
				defer cancel()
				req := pack.PlanRequest{Verb: cmp.Or(j.verb, r.on.verb, "build"), Members: members, ResolveMode: protocol.ResolveLock, Env: j.env}
				if j.jdk != "" {
					req.Bind = boundTo{j.jdk, f.home}
				}
				if j.req != "" {
					req.Request = &protocol.BuildRequest{}
					if err := json.Unmarshal([]byte(j.req), req.Request); err != nil {
						t.Fatal(err)
					}
				}
				p, err := b.m.Plan(ctx, req)
				if err != nil {
					t.Fatalf("%s: %v", req.Verb, err)
				}
				var actions []protocol.Action
				for _, a := range p.Actions {
					actions = append(actions, a.Action)
				}
				return packtest.Keyed{Root: root, Dirs: dirs, Env: j.env}.KeyItems(t, actions...)
			}
			before := plan(r.on)
			j := r.edit
			j.key, j.table = cmp.Or(j.key, r.on.key), cmp.Or(j.table, r.on.table)
			lib := ""
			if r.lib {
				lib = id + "lib"
			}
			put(root, id, lib, j)
			after := plan(j)
			kinds.Moved(t, before, after, r.kind)
		})
	}
	proved := testNames(t)
	for kind, e := range keyedElsewhere {
		if e.test != "" && !proved[e.test] {
			t.Errorf("%q is left to %s, which is no test", kind, e.test)
		}
		kinds.Cover(t, kind)
	}
	kinds.Done(t)
}

// keyedElsewhere are the kinds no plan of the table's small modules edits: the test that proves each, or
// why none has to. One with neither a constant nor an uncached step to say for it is not proved: its why
// begins with "unproved".
var keyedElsewhere = map[string]struct{ test, why string }{
	"key code":                  {why: "the pack's own code: a constant of the pack a test runs"},
	"key report":                {why: "the format of the report jk writes: a constant"},
	"key root":                  {why: "the workspace's own place, the same for every plan in it"},
	"groovy package":            {why: "the Groovy that runs a script: a constant of the pack"},
	"key root-script":           {why: "the script's language, which its file's name says", test: "TestJavaBuildLogicRoot"},
	"key m2":                    {why: "jk install is never cached"},
	"key jacoco":                {why: "a coverage report is never cached"},
	"key probe":                 {test: "TestJavaJooqLiveSchema"},
	"key secrets":               {why: "the variables a step's secrets are read from, never their values", test: "TestJavaStepSecretReachesTheToolAlone"},
	"probe output":              {test: "TestJavaJooqLiveSchema"},
	"assets output":             {test: "TestNodeFrontEnd"},
	"provided digest *":         {test: "aCompileAheadOfJavacIsKeyedOnTheProvidedToolsToo"},
	"key stepTools":             {test: "theToolsAreKeyedByContentAndNeverByPlace"},
	"key more":                  {why: "null, or what a caller adds; a step's location is in key tools", test: "aStepThatReadsItsLocationIsKeyedOnIt"},
	"compile-classpath *":       {why: "written with runtime-classpath *, by one method"},
	"compile-classpath package": {why: "written with runtime-classpath package, by one method"},

	"key metadata": {test: "anImageIsKeyedOnTheReachabilityMetadataItReads"},
	"libs output":  {test: "TestJavaPluginSpringBoot", why: "a layer: jkd keys an image's own steps; unproved for the AOT cache's"},
	"sbom output":  {test: "TestJavaImage", why: "attached to a pushed image: in no key"},
	"cache output": {test: "TestJavaImageAotCache", why: "a layer: jkd keys an image's own steps"},
	"tree output":  {why: "unproved: needs Quarkus 4, whose own build says what is in it"},
}

// testNames are the names of the Java pack's tests: Go's here and in e2e, and the JVM's.
func testNames(t *testing.T) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	name := regexp.MustCompile(`(?m)^(?:func|    void) (\w+)\(`)
	for _, glob := range []string{"*_test.go", "../../e2e/*_test.go", "jvm/server/pack-host/src/test/java/cc/jumpkick/pack/*Test.java"} {
		files, err := filepath.Glob(glob)
		if err != nil || len(files) == 0 {
			t.Fatalf("%s: no file (%v)", glob, err)
		}
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range name.FindAllStringSubmatch(string(b), -1) {
				out[m[1]] = true
			}
		}
	}
	return out
}

// boundTo binds every request to one toolchain.
type boundTo struct{ token, home string }

func (b boundTo) Bind(_ context.Context, _ *pack.Host, member string, reqs []protocol.ToolchainRequest) ([]protocol.BoundToolchain, error) {
	var out []protocol.BoundToolchain
	for _, r := range reqs {
		out = append(out, protocol.BoundToolchain{Member: member, Toolchain: b.token, Home: b.home, Role: r.Role})
	}
	return out, nil
}
