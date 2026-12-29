package mavenpack

import (
	"context"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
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

const rootPOM = `<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.acme</groupId><artifactId>reactor</artifactId><version>1.0.0-SNAPSHOT</version>
  <packaging>pom</packaging>
  <modules><module>core</module><module>app</module></modules>
  <properties><maven.compiler.release>17</maven.compiler.release><lib.version>2.1</lib.version></properties>
</project>`

func modulePOM(artifact, extra string) string {
	return `<project><modelVersion>4.0.0</modelVersion>
  <parent><groupId>com.acme</groupId><artifactId>reactor</artifactId><version>1.0.0-SNAPSHOT</version></parent>
  <artifactId>` + artifact + `</artifactId>` + extra + `</project>`
}

// reactorTree is a two-module reactor: core (with a test class), app depending on core.
func reactorTree(t *testing.T, extraCore string) string {
	root := t.TempDir()
	write(t, root, map[string]string{
		"pom.xml":      rootPOM,
		"core/pom.xml": modulePOM("core", extraCore),
		"app/pom.xml":  modulePOM("app", `<dependencies><dependency><groupId>com.acme</groupId><artifactId>core</artifactId><version>${project.version}</version></dependency></dependencies>`),
		"core/src/test/java/com/acme/core/GreeterTest.java": "", "core/src/test/java/com/acme/core/Helper.java": "",
		"core/src/test/java/com/acme/core/TestThing.java": "", "app/src/test/java/com/acme/app/MainTests.java": "",
	})
	return root
}

func TestReadReactor(t *testing.T) {
	root := reactorTree(t, "")
	r, err := readReactor(root)
	if err != nil {
		t.Fatal(err)
	}
	var dirs []string
	for _, m := range r.Modules {
		dirs = append(dirs, m.Dir+"="+m.POM.ArtifactID+"/"+m.POM.Packaging)
	}
	if want := []string{".=reactor/pom", "core=core/jar", "app=app/jar"}; !slices.Equal(dirs, want) {
		t.Errorf("modules %v, want %v", dirs, want)
	}
	write(t, root, map[string]string{"pom.xml": strings.Replace(rootPOM, "<module>app</module>", "<module>../outside</module>", 1)})
	if _, err := readReactor(root); err == nil || !strings.Contains(err.Error(), "outside the reactor") {
		t.Errorf("a module outside the reactor: %v", err)
	}
}

func TestReactorFacts(t *testing.T) {
	cases := []struct {
		name        string
		core        string
		level       string
		artifact    string // core's
		uncacheable string // a substring, "" for none
		android     bool
	}{
		{"plain", "", "17", "core-1.0.0-SNAPSHOT.jar", "", false},
		{"a module's own higher level", `<properties><maven.compiler.release>21</maven.compiler.release></properties>`, "21", "core-1.0.0-SNAPSHOT.jar", "", false},
		{"the compiler plugin's release", `<build><plugins><plugin><artifactId>maven-compiler-plugin</artifactId><configuration><release>25</release></configuration></plugin></plugins></build>`, "25", "core-1.0.0-SNAPSHOT.jar", "", false},
		{"a 1.8 target", `<properties><maven.compiler.target>1.8</maven.compiler.target></properties>`, "17", "core-1.0.0-SNAPSHOT.jar", "", false},
		{"finalName", `<build><finalName>${project.artifactId}-fat</finalName></build>`, "17", "core-fat.jar", "", false},
		{"a war", `<packaging>war</packaging>`, "17", "core-1.0.0-SNAPSHOT.war", "", false},
		{"an unresolved finalName", `<build><finalName>${outside.prop}</finalName></build>`, "17", "", "", false},
		{"a SNAPSHOT dependency from outside", `<dependencies><dependency><groupId>x</groupId><artifactId>lib</artifactId><version>3.0-SNAPSHOT</version></dependency></dependencies>`, "17", "core-1.0.0-SNAPSHOT.jar", "x:lib is a SNAPSHOT", false},
		{"a SNAPSHOT through a property", `<properties><lib.version>3.0-SNAPSHOT</lib.version></properties><dependencies><dependency><groupId>x</groupId><artifactId>lib</artifactId><version>${lib.version}</version></dependency></dependencies>`, "17", "core-1.0.0-SNAPSHOT.jar", "SNAPSHOT (3.0-SNAPSHOT)", false},
		{"a version range", `<dependencies><dependency><groupId>x</groupId><artifactId>lib</artifactId><version>[1.0,2.0)</version></dependency></dependencies>`, "17", "core-1.0.0-SNAPSHOT.jar", "version range", false},
		{"a release through a property", `<dependencies><dependency><groupId>x</groupId><artifactId>lib</artifactId><version>${lib.version}</version></dependency></dependencies>`, "17", "core-1.0.0-SNAPSHOT.jar", "", false},
		{"a Git-reading plugin", `<build><plugins><plugin><groupId>io.github.git-commit-id</groupId><artifactId>git-commit-id-maven-plugin</artifactId></plugin></plugins></build>`, "17", "core-1.0.0-SNAPSHOT.jar", "reads the Git repository", false},
		{"a Git-reading plugin only managed", `<build><pluginManagement><plugins><plugin><artifactId>git-commit-id-maven-plugin</artifactId></plugin></plugins></pluginManagement></build>`, "17", "core-1.0.0-SNAPSHOT.jar", "", false},
		{"Android", `<packaging>apk</packaging>`, "17", "", "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, err := readReactor(reactorTree(t, c.core))
			if err != nil {
				t.Fatal(err)
			}
			if got := r.javaLevel(); got != c.level {
				t.Errorf("java level %q, want %q", got, c.level)
			}
			if got := r.artifactFile(r.Modules[1]); got != c.artifact {
				t.Errorf("core's artifact %q, want %q", got, c.artifact)
			}
			got := r.uncacheable()
			if (c.uncacheable == "") != (got == "") || !strings.Contains(got, c.uncacheable) {
				t.Errorf("uncacheable %q, want %q", got, c.uncacheable)
			}
			if (r.android() != "") != c.android {
				t.Errorf("android %q, want %v", r.android(), c.android)
			}
		})
	}
}

// TestParentOutside: a parent Maven reads from a file outside the reactor is no input of the build, so
// its pass is not kept; one it takes from the reactor, the tree or a repository changes nothing.
func TestParentOutside(t *testing.T) {
	parent := func(artifact, more string) string {
		return `<project><groupId>com.acme</groupId><artifactId>` + artifact + `</artifactId><version>1</version><packaging>pom</packaging>` + more + `</project>`
	}
	child := func(relative string) string {
		return `<project><parent><groupId>com.acme</groupId><artifactId>company</artifactId><version>1</version>` + relative + `</parent><artifactId>app</artifactId></project>`
	}
	for _, c := range []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"by relativePath", map[string]string{"app/pom.xml": child("<relativePath>../parent/pom.xml</relativePath>"), "parent/pom.xml": parent("company", "")}, "pom.xml: the parent at ../parent/pom.xml lies outside the reactor"},
		{"a directory", map[string]string{"app/pom.xml": child("<relativePath>../parent</relativePath>"), "parent/pom.xml": parent("company", "")}, "the parent at ../parent/pom.xml"},
		{"where Maven looks unasked", map[string]string{"app/pom.xml": child(""), "pom.xml": parent("company", "")}, "the parent at ../pom.xml"},
		{"another project above", map[string]string{"app/pom.xml": child(""), "pom.xml": parent("other", "")}, ""},
		{"none above", map[string]string{"app/pom.xml": child("")}, ""},
		{"asked for from the repository", map[string]string{"app/pom.xml": child("<relativePath/>"), "pom.xml": parent("company", "")}, ""},
		{"in the tree", map[string]string{"app/pom.xml": child("<relativePath>build/parent.xml</relativePath>"), "app/build/parent.xml": parent("company", "")}, ""},
		{"in the tree, its own outside", map[string]string{"app/pom.xml": child("<relativePath>build/parent.xml</relativePath>"), "pom.xml": parent("top", ""),
			"app/build/parent.xml": parent("company", `<parent><groupId>com.acme</groupId><artifactId>top</artifactId><version>1</version><relativePath>../../pom.xml</relativePath></parent>`)}, "the parent at ../pom.xml"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			write(t, root, c.files)
			r, err := readReactor(filepath.Join(root, "app"))
			if err != nil {
				t.Fatal(err)
			}
			if got := r.uncacheable(); (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
				t.Errorf("uncacheable %q, want %q", got, c.want)
			}
		})
	}
}

func TestJDKRequest(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"the POM's level", nil, "17"},
		{".java-version", map[string]string{".java-version": "temurin-21.0.2\n"}, "21"},
		{".sdkmanrc", map[string]string{".sdkmanrc": "# pins\njava=25.0.1-tem\nmaven=3.9.9\n"}, "25"},
		{".tool-versions", map[string]string{".tool-versions": "nodejs 22.1.0\njava openjdk-23\n"}, "23"},
		{"a .java-version of 1.8", map[string]string{".java-version": "1.8"}, "8"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := reactorTree(t, "")
			write(t, root, c.files)
			r, err := readReactor(root)
			if err != nil {
				t.Fatal(err)
			}
			if got := jdkRequest(root, r); got != c.want {
				t.Errorf("request %q, want %q", got, c.want)
			}
		})
	}
}

// mavenHome makes a Maven installation's shape under dir.
func mavenHome(t *testing.T, dir, version string) string {
	write(t, dir, map[string]string{"lib/maven-core-" + version + ".jar": "", "bin/mvn": "", "bin/mvn.cmd": ""})
	return dir
}

// TestMavenTool: the spec finds Maven's wrapper on each platform and an install by its
// maven-core jar (the search order itself is jvmtool's, TestFind).
func TestMavenTool(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	write(t, root, map[string]string{"mvnw.cmd": ""})
	win := protocol.Platform{OS: "windows", Arch: "amd64"}
	if got, ok := mavenTool.Find(root, nil, win); !ok || got.Exe != filepath.Join(root, "mvnw.cmd") || !got.Wrapper || got.Identity() != "wrapper" {
		t.Errorf("Windows' wrapper: %+v %v", got, ok)
	}
	mavenHome(t, home, "3.9.15")
	got, ok := mavenTool.Find(root, map[string]string{"MAVEN_HOME": home}, protocol.Platform{OS: "linux", Arch: "amd64"})
	if !ok || got.Exe != filepath.Join(home, "bin", "mvn") || got.Version != "3.9.15" || got.Identity() != "maven-3.9.15" {
		t.Errorf("MAVEN_HOME's Maven: %+v %v", got, ok)
	}
	if got, ok := mavenTool.Find(t.TempDir(), map[string]string{"M2_HOME": home}, win); !ok || got.Exe != filepath.Join(home, "bin", "mvn.cmd") {
		t.Errorf("M2_HOME's Maven on Windows: %+v %v", got, ok)
	}
}

func TestDescriptorNativeFiles(t *testing.T) {
	var got []string
	for _, n := range New(Options{}).Descriptor().NativeFiles {
		got = append(got, n.Pattern+"="+n.Role+n.Contains)
	}
	if want := []string{"pom.xml=build", "pom.xml=workspace<modules>", "mvnw=wrapper", "mvnw.cmd=wrapper"}; !slices.Equal(got, want) {
		t.Errorf("native files %v, want %v", got, want)
	}
}

func TestSelectTests(t *testing.T) {
	root := reactorTree(t, "")
	r, err := readReactor(root)
	if err != nil {
		t.Fatal(err)
	}
	m := &member{id: ".", dir: root, label: "reactor", reactor: r}
	cases := []struct {
		name     string
		sel      protocol.TestSelection
		modules  []string
		patterns []string
		applied  []string
		err      bool
	}{
		{"a class", protocol.TestSelection{Containers: []string{"GreeterTest"}}, nil, []string{"GreeterTest"}, []string{"containers"}, false},
		{"a class and a case", protocol.TestSelection{Containers: []string{"com.acme.core.GreeterTest"}, Cases: []string{"greets", "other"}}, nil, []string{"com.acme.core.GreeterTest#greets+other"}, []string{"containers", "cases"}, false},
		{"a case alone", protocol.TestSelection{Cases: []string{"greets"}}, nil, []string{"*#greets"}, []string{"cases"}, false},
		{"a module: its test classes", protocol.TestSelection{Containers: []string{"core"}}, []string{"core"}, []string{"com.acme.core.GreeterTest", "com.acme.core.TestThing"}, []string{"containers"}, false},
		{"a module twice", protocol.TestSelection{Containers: []string{"core", "core/"}}, []string{"core"}, []string{"com.acme.core.GreeterTest", "com.acme.core.TestThing"}, []string{"containers"}, false},
		{"a test source file", protocol.TestSelection{Containers: []string{"app/src/test/java/com/acme/app/MainTests.java"}}, []string{"app"}, []string{"com.acme.app.MainTests"}, []string{"containers"}, false},
		{"a tag is not Maven's", protocol.TestSelection{IncludeTags: []string{"slow"}}, nil, nil, nil, true},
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
			if !slices.Equal(s.modules, c.modules) || !slices.Equal(s.patterns, c.patterns) || !slices.Equal(s.applied, c.applied) {
				t.Errorf("modules %v patterns %v applied %v, want %v %v %v", s.modules, s.patterns, s.applied, c.modules, c.patterns, c.applied)
			}
		})
	}
}

func TestMemberAction(t *testing.T) {
	root := reactorTree(t, "")
	r, err := readReactor(root)
	if err != nil {
		t.Fatal(err)
	}
	mvn := mavenHome(t, t.TempDir(), "3.9.15")
	user := t.TempDir()
	env := map[string]string{"PATH": filepath.Join(mvn, "bin"), "HOME": user}
	plat := protocol.Platform{OS: "linux", Arch: "amd64"}
	tok := "toolchain:jdk:temurin-21.0.5"
	cases := []struct {
		name    string
		verb    string
		req     *protocol.BuildRequest
		offline bool
		id      string
		args    string // the argv after the tool
		outputs []string
		tests   bool
	}{
		{"build runs the tests", "build", nil, false, ".:maven:package", "-B --no-transfer-progress --fail-at-end package",
			[]string{"classes-core", "test-classes-core", "artifact-core", "reports-core", "classes-app", "test-classes-app", "artifact-app", "reports-app"}, true},
		{"build without tests", "build", &protocol.BuildRequest{SkipTests: true}, false, ".:maven:package-no-tests", "-B --no-transfer-progress --fail-at-end -DskipTests package",
			[]string{"classes-core", "test-classes-core", "artifact-core", "classes-app", "test-classes-app", "artifact-app"}, false},
		{"a check build", "build", &protocol.BuildRequest{SkipKinds: []string{"go:test", KindTest}}, false, ".:maven:package-no-tests", "-B --no-transfer-progress --fail-at-end -DskipTests package",
			[]string{"classes-core", "test-classes-core", "artifact-core", "classes-app", "test-classes-app", "artifact-app"}, false},
		{"compile", "compile", nil, false, ".:maven:compile", "-B --no-transfer-progress --fail-at-end compile", []string{"classes-core", "classes-app"}, false},
		{"offline", "test", nil, true, ".:maven:package", "-o -B --no-transfer-progress --fail-at-end package",
			[]string{"classes-core", "test-classes-core", "artifact-core", "reports-core", "classes-app", "test-classes-app", "artifact-app", "reports-app"}, true},
		{"a selection", "test", &protocol.BuildRequest{Tests: &protocol.TestSelection{Containers: []string{"app"}}}, false, ".:maven:test",
			"-B --no-transfer-progress --fail-at-end -pl app -am -Dtest=com.acme.app.MainTests -Dsurefire.failIfNoSpecifiedTests=false -DfailIfNoTests=false test",
			[]string{"classes-core", "test-classes-core", "reports-core", "classes-app", "test-classes-app", "reports-app"}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := &member{id: ".", dir: root, label: "reactor", reactor: r, offline: c.offline}
			a, diags, _ := memberAction(m, tok, plat, c.verb, c.req, env)
			if a == nil {
				t.Fatalf("no action: %+v", diags)
			}
			if a.ID != c.id {
				t.Errorf("id %q, want %q", a.ID, c.id)
			}
			// Maven's JVM writes UTF-8, and the test's HOME is not the account's, so it is told that too.
			if got := a.Run.Exec.Env["MAVEN_OPTS"]; got != "-Dsun.stdout.encoding=UTF-8 -Dsun.stderr.encoding=UTF-8 -Duser.home="+user {
				t.Errorf("Maven's home: MAVEN_OPTS %q, want %s", got, user)
			}
			if got := strings.Join(a.Run.Exec.Argv[1:], " "); got != c.args {
				t.Errorf("argv %q, want %q", got, c.args)
			}
			var outs []string
			for _, o := range a.Outputs {
				outs = append(outs, o.Name)
			}
			if !slices.Equal(outs, c.outputs) {
				t.Errorf("outputs %v, want %v", outs, c.outputs)
			}
			if (a.Tests != nil) != c.tests || (len(a.Reports) > 0) != c.tests {
				t.Errorf("tests %v reports %d, want tests %v", a.Tests, len(a.Reports), c.tests)
			}
			if a.Cacheable != nil {
				t.Errorf("a reactor with nothing outside it is not cacheable")
			}
		})
	}
	// A MAVEN_OPTS of the person's comes after jk's, which stand unless it says otherwise.
	mine := maps.Clone(env)
	mine["MAVEN_OPTS"] = "-Xmx1g"
	if a, _, _ := memberAction(&member{id: ".", dir: root, label: "reactor", reactor: r}, tok, plat, "test", nil, mine); a.Run.Exec.Env["MAVEN_OPTS"] != jvmtool.UTF8Output+" -Duser.home="+user+" ${env:MAVEN_OPTS}" {
		t.Errorf("with a MAVEN_OPTS of the person's: %q", a.Run.Exec.Env["MAVEN_OPTS"])
	}
	// The person's settings may hold a login: marked so, when they are there.
	write(t, user, map[string]string{".m2/settings.xml": "<settings/>"})
	a, _, _ := memberAction(&member{id: ".", dir: root, label: "reactor", reactor: r}, tok, plat, "build", nil, env)
	for _, k := range a.Key.Material {
		if want := k.Name == "user-settings"; k.Personal != want {
			t.Errorf("%s: personal %v, want %v", k.Name, k.Personal, want)
		}
	}
	// Refusals: Android, jk run, a verb Maven is not driven for, no Maven.
	for _, c := range []struct {
		name, verb, core string
		env              map[string]string
		want             string
	}{
		{"android", "build", "<packaging>apk</packaging>", env, "Android build"},
		{"run", "run", "", env, "jk run does not start"},
		{"publish", "publish", "", env, "jk publish is not available"},
		{"no maven", "build", "", map[string]string{"HOME": t.TempDir()}, "no Maven"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, err := readReactor(reactorTree(t, c.core))
			if err != nil {
				t.Fatal(err)
			}
			m := &member{id: ".", dir: r.Root, label: "reactor", reactor: r}
			a, diags, _ := memberAction(m, tok, plat, c.verb, nil, c.env)
			if a != nil || len(diags) != 1 || diags[0].Severity != protocol.SeverityError || !strings.Contains(diags[0].Message, c.want) {
				t.Errorf("action %v diagnostics %+v, want one error with %q", a, diags, c.want)
			}
		})
	}
}

func TestCollectSurefire(t *testing.T) {
	root := reactorTree(t, "")
	write(t, root, map[string]string{
		"core/src/test/java/com/acme/core/GreeterTest.java": "",
		"core/target/surefire-reports/TEST-com.acme.core.GreeterTest.xml": `<?xml version="1.0" encoding="UTF-8"?>
<testsuite name="com.acme.core.GreeterTest" time="0.031" tests="3" failures="1" skipped="1">
  <testcase name="greets" classname="com.acme.core.GreeterTest" time="0.012"/>
  <testcase name="fails" classname="com.acme.core.GreeterTest" time="1,005">
    <failure message="expected: &lt;1&gt; but was: &lt;2&gt;" type="org.opentest4j.AssertionFailedError">org.opentest4j.AssertionFailedError: expected: &lt;1&gt; but was: &lt;2&gt;
	at org.junit.jupiter.api.AssertionUtils.fail(AssertionUtils.java:42)
	at com.acme.core.GreeterTest.fails(GreeterTest.java:17)
</failure>
  </testcase>
  <testcase name="later" classname="com.acme.core.GreeterTest" time="0"><skipped/></testcase>
</testsuite>`,
		"core/target/surefire-reports/com.acme.core.GreeterTest.txt": "not a report",
	})
	r, err := readReactor(root)
	if err != nil {
		t.Fatal(err)
	}
	res, err := collectSurefire(r, []string{filepath.Join(root, "core", "target", "surefire-reports"), filepath.Join(root, "app", "target", "surefire-reports")})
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
	if want := []string{"greets=passed", "fails=failed", "later=skipped"}; !slices.Equal(outcomes, want) {
		t.Errorf("cases %v, want %v", outcomes, want)
	}
	f := res.Cases[1]
	wantLoc := &protocol.Location{File: filepath.Join(root, "core", "src", "test", "java", "com", "acme", "core", "GreeterTest.java"), Line: 17}
	if f.Message != "expected: <1> but was: <2>" || f.Exception != "org.opentest4j.AssertionFailedError" || !reflect.DeepEqual(f.Location, wantLoc) || f.DurationMs != 1005 {
		t.Errorf("failure %+v (location %+v)", f, f.Location)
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
// plan/actions on a reactor, every message checked against the schemas, the action validated
// against the descriptor (depth delegate's in-tree outputs, stores, exec substitutions).
func TestContract(t *testing.T) {
	root := reactorTree(t, "")
	write(t, root, map[string]string{"mvnw": "", "mvnw.cmd": ""})
	_ = os.Chmod(filepath.Join(root, "mvnw"), 0o755)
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

// TestReactorMembers: an aggregator POM names one member, the reactor at its root; any other
// file is not the pack's to answer.
func TestReactorMembers(t *testing.T) {
	for _, c := range []struct {
		file string
		want []string
		err  bool
	}{
		{"pom.xml", []string{"."}, false},
		{"build.gradle", nil, true},
	} {
		t.Run(c.file, func(t *testing.T) {
			got, err := reactorMembers(context.Background(), protocol.WorkspaceMembersParams{Root: t.TempDir(), File: c.file})
			if (err != nil) != c.err || !slices.Equal(got.Members, c.want) {
				t.Errorf("reactorMembers(%s) = %v, %v; want %v, error %v", c.file, got.Members, err, c.want, c.err)
			}
		})
	}
}

// A directory of test sources that cannot be read is said, and nothing is selected by what the
// rest holds: the module's other classes alone would pass for it. A project without test sources is no such error.
func TestSelectTestsUnreadable(t *testing.T) {
	root := reactorTree(t, "")
	b, err := readReactor(root)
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
	m := &member{id: ".", dir: root, label: "acme", reactor: b}
	s, d := selectTests(m, &protocol.TestSelection{Containers: []string{"core"}})
	if d == nil || d.Severity != protocol.SeverityError || !strings.Contains(d.Message, dir) {
		t.Errorf("selected %+v, said %+v", s, d)
	}
}

// Two rows of a parameterised test with one name are two cases, so a row that failed before one
// that passed is not taken for a test that passed when run again.
func TestCollectSurefireKeepsEqualNamesApart(t *testing.T) {
	root := reactorTree(t, "")
	write(t, root, map[string]string{"core/target/surefire-reports/TEST-com.acme.core.RowsTest.xml": `<testsuite name="com.acme.core.RowsTest">
  <testcase name="same" classname="com.acme.core.RowsTest"><failure message="no"/></testcase>
  <testcase name="same" classname="com.acme.core.RowsTest"/>
</testsuite>`})
	r, err := readReactor(root)
	if err != nil {
		t.Fatal(err)
	}
	res, err := collectSurefire(r, []string{filepath.Join(root, "core", "target", "surefire-reports")})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Cases) != 2 || res.Cases[0].Test.Case != "same" || res.Cases[1].Test.Case != "same (2)" {
		t.Errorf("cases %+v", res.Cases)
	}
}
