package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// theLogin is a made-up password, given wherever jk takes a URL or reads a setting.
const theLogin = "zqxTr0ub4dorLogin"

// noLogin fails the test for each file under roots and each output that holds theLogin, but for the
// files the test wrote it into (given).
func noLogin(t *testing.T, given map[string]bool, outputs map[string]string, roots ...string) {
	t.Helper()
	for what, text := range outputs {
		if strings.Contains(text, theLogin) {
			t.Errorf("%s says the login:\n%s", what, text)
		}
	}
	for _, root := range roots {
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if strings.Contains(strings.ToLower(d.Name()), strings.ToLower(theLogin)) {
				t.Errorf("%s has the login in its name", p)
			}
			if d.IsDir() || given[p] {
				return nil
			}
			if b, err := os.ReadFile(p); err == nil && strings.Contains(string(b), theLogin) {
				t.Errorf("%s holds the login", p)
			}
			return nil
		})
	}
}

// TestJavaUrlLoginStaysNowhere: one login in the URL of everything that takes one (a manifest's
// repository and its publish target, publish --repository, a template, a tool, trust, a test's
// issue, an image's registry, the remote cache, a proxy), in a program's arguments and in the
// settings a Maven import reads. jk says what it left out or refused, and no output, record, log,
// lock, report, folder or exported build has the login.
func TestJavaUrlLoginStaysNowhere(t *testing.T) {
	e := javaEnv(t)
	at := "https://bob:" + theLogin + "@127.0.0.1:9/m2/"
	root := t.TempDir()
	app := filepath.Join(root, "app")
	manifest := filepath.Join(app, "jk.toml")
	writeAll(t, manifest, `name = "app"
version = "1.0.0"

[java]
group = "com.example"
version = 25

[java.application]
main = "com.example.App"

[java.repositories]
corp = { url = "`+at+`", groups = ["com.corp"] }

[java.publish]
repository = "`+at+`"

[java.dependencies]
commons-lang3 = "3.21.0"
`)
	writeAll(t, filepath.Join(app, "src/main/java/com/example/App.java"),
		"package com.example;\n\npublic final class App {\n    public static void main(String[] args) {\n        System.out.println(\"args \" + args.length);\n    }\n}\n")
	given := map[string]bool{manifest: true}
	outputs := map[string]string{}
	jk := func(want string, args ...string) {
		t.Helper()
		r := e.jk(app, args...)
		name := "jk " + strings.ReplaceAll(strings.Join(args, " "), theLogin, "LOGIN")
		outputs[name] = r.stdout + r.stderr
		if said := strings.Join(strings.Fields(r.stdout+r.stderr), " "); !strings.Contains(said, want) {
			t.Errorf("%s does not say %q: %s", name, want, r)
		}
	}
	jk("jk ignores it", "lock")
	jk("", "build")
	jk("args 2", "run", "--", "--password", theLogin)
	jk("", "publish", "--dry-run", "--repository", at)
	jk("", "publish", "--allow-snapshot", "--repository", at)
	jk("", "publish", "--dry-run")
	jk("git's own credential source", "new", filepath.Join(root, "new1"), "--template", at+"t.git")
	jk("git's own credential source", "new", filepath.Join(root, "new2"), "--template", "https://127.0.0.1:9/t.git?private_token="+theLogin)
	jk("", "tool", "run", at+"t.jar")
	jk("credentials", "trust", "add", at)
	writeAll(t, filepath.Join(app, ".jk/test/quarantine.toml"), "[[test]]\ncontainer = \"com.example.AppTest\"\n")
	jk("https://127.0.0.1:9/m2/1", "flaky", "issue", "com.example.AppTest", at+"1")
	jk("https://127.0.0.1:9/m2/1", "flaky", "show", "com.example.AppTest")
	jk("docker login", "image", "--registry", at)
	jk("without the login", "export", "maven", "-t", filepath.Join(root, "pom.xml"))
	jk("without the login", "export", "gradle", "-t", filepath.Join(root, "gradle"))
	jk("", "import", at+"pom.xml")
	jk("", "results")
	jk("", "history")
	for _, n := range []string{"1", "2", "3", "4", "5", "6"} {
		jk("", "-O", "jsonl", "history", "show", n)
	}
	jk("", "details", "-O", "jsonl")
	r := e.runEnv(app, []string{"JK_CACHE_REMOTE=" + at, "HTTPS_PROXY=http://bob:" + theLogin + "@127.0.0.1:9", "NO_PROXY=*"}, "env", "-O", "jsonl")
	outputs["jk env"] = r.stdout + r.stderr
	if !strings.Contains(r.stdout, "https://127.0.0.1:9/m2/") {
		t.Errorf("jk env shows no address of the remote cache: %s", r)
	}
	r = e.runEnv(app, []string{"JK_CACHE_REMOTE=" + at, "HTTPS_PROXY=http://bob:" + theLogin + "@127.0.0.1:9"}, "build", "--rerun")
	outputs["a build with a remote cache and a proxy"] = r.stdout + r.stderr

	// A Maven build whose settings.xml, environment and wrapper hold it.
	legacy := filepath.Join(root, "legacy")
	settings := filepath.Join(e.user, ".m2/settings.xml")
	wrapper := filepath.Join(legacy, ".mvn/wrapper/maven-wrapper.properties")
	given[settings], given[wrapper] = true, true
	writeAll(t, settings, `<settings><servers><server><id>corp</id><username>bob</username><password>`+theLogin+`</password></server></servers>
<profiles><profile><id>p</id><activation><activeByDefault>true</activeByDefault></activation>
<properties><corp.pw>`+theLogin+`</corp.pw></properties></profile></profiles></settings>
`)
	writeAll(t, wrapper, "distributionUrl="+at+"apache-maven-3.9.9-bin.zip\n")
	writeAll(t, filepath.Join(legacy, "pom.xml"), `<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion>
<groupId>com.acme</groupId><artifactId>legacy</artifactId><version>1.0</version>
<properties><maven.compiler.release>25</maven.compiler.release><envpw>${env.CORP_TOKEN}</envpw></properties>
<repositories><repository><id>corp</id><url>https://bob:${corp.pw}@127.0.0.1:9/m2/</url></repository>
<repository><id>none</id><url>https://bob:${no.such.pw}@127.0.0.1:9/m3/</url></repository></repositories>
<build><plugins>
<plugin><groupId>org.apache.maven.plugins</groupId><artifactId>maven-surefire-plugin</artifactId><version>3.5.4</version>
<configuration><argLine>-Dpw=`+"${corp.pw}"+` -Dmode=test</argLine><environmentVariables><CORP_PW>`+"${envpw}"+`</CORP_PW><MODE>test</MODE></environmentVariables></configuration></plugin>
<plugin><groupId>org.apache.maven.plugins</groupId><artifactId>maven-compiler-plugin</artifactId><version>3.14.1</version>
<configuration><compilerArgs><arg>-Akey=`+"${corp.pw}"+`</arg><arg>-parameters</arg></compilerArgs></configuration></plugin>
<plugin><groupId>org.apache.maven.plugins</groupId><artifactId>maven-jar-plugin</artifactId><version>3.4.2</version>
<configuration><archive><manifestEntries><X-Key>`+"${corp.pw}"+`</X-Key><X-Mode>test</X-Mode></manifestEntries></archive></configuration></plugin>
</plugins></build></project>
`)
	report := filepath.Join(root, "report.md")
	r = e.runEnv(legacy, []string{"CORP_TOKEN=" + theLogin}, "import", "--report", report)
	outputs["jk import"] = r.stdout + r.stderr
	if r.code != 0 {
		t.Fatalf("jk import: %s", r)
	}
	toml := read(t, filepath.Join(legacy, "jk.toml"))
	for _, want := range []string{`https://127.0.0.1:9/m2/`, `https://127.0.0.1:9/m3/`, "MODE", "X-Mode", "-parameters"} {
		if !strings.Contains(toml, want) {
			t.Errorf("the imported jk.toml has no %s:\n%s", want, toml)
		}
	}
	said := read(t, report)
	for _, want := range []string{"jk repo login corp", "${no.such.pw} has no value here"} {
		if !strings.Contains(said, want) {
			t.Errorf("the import's report does not say %q:\n%s", want, said)
		}
	}
	e.stopDaemon()
	noLogin(t, given, outputs, root, e.home, e.user)
}

// TestJavaGradleImportWritesNoSetting: a Gradle build whose values come from the person's own
// gradle.properties and environment. The ones a credential's name holds reach neither jk.toml nor the
// report nor any file under the home; the others are imported.
func TestJavaGradleImportWritesNoSetting(t *testing.T) {
	gradleHome, version := localGradle(t)
	e := javaEnv(t)
	srvURL, _ := serveGradle(t, gradleHome, version)
	dir := filepath.Join(t.TempDir(), "shop")
	settings := filepath.Join(e.user, ".gradle/gradle.properties")
	writeAll(t, settings, "nexusUser=robert\nnexusPassword="+theLogin+"\ntestRegion=north\n")
	writeAll(t, filepath.Join(dir, "gradle/wrapper/gradle-wrapper.properties"),
		"distributionUrl="+strings.ReplaceAll(srvURL, ":", "\\:")+"/gradle-"+version+"-bin.zip\n")
	writeAll(t, filepath.Join(dir, "settings.gradle.kts"), "rootProject.name = \"shop\"\n")
	writeAll(t, filepath.Join(dir, "build.gradle.kts"), `plugins { `+"`java-library`"+` }
group = "com.example"
val pw = providers.gradleProperty("nexusPassword").get()
repositories {
    mavenCentral()
    maven { name = "nexus"; url = uri("https://robert:$pw@127.0.0.1:9/m2/") }
}
tasks.withType<JavaCompile>().configureEach { options.compilerArgs.addAll(listOf("-Akey=$pw", "-parameters")) }
tasks.test {
    useJUnitPlatform()
    environment("NEXUS_PW", pw)
    environment("REGION", providers.gradleProperty("testRegion").get())
    systemProperty("nexus.pw", pw)
    jvmArgs("-Dpw=$pw", "-Dmode=test")
}
tasks.jar { manifest { attributes("X-Key" to pw, "X-Mode" to "test") } }
`)
	report := filepath.Join(filepath.Dir(dir), "report.md")
	r := e.jk(dir, "import", "--report", report)
	if r.code != 0 {
		t.Fatalf("jk import: %s", r)
	}
	toml := read(t, filepath.Join(dir, "jk.toml"))
	for _, want := range []string{"https://127.0.0.1:9/m2/", "north", "X-Mode", "-parameters"} {
		if !strings.Contains(toml, want) {
			t.Errorf("the imported jk.toml has no %s:\n%s", want, toml)
		}
	}
	said := read(t, report)
	for _, want := range []string{"nexusPassword of gradle.properties", "jk repo login nexus"} {
		if !strings.Contains(said, want) {
			t.Errorf("the import's report does not say %q:\n%s", want, said)
		}
	}
	e.stopDaemon()
	// Gradle's own caches under its user home are Gradle's.
	noLogin(t, map[string]bool{settings: true}, map[string]string{"jk import": r.stdout + r.stderr}, filepath.Dir(dir), e.home)
}
