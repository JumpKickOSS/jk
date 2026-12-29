package javapack_test

import (
	"archive/zip"
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/trust"
)

// The tools whose place in a key TestJavaKeyInputs proves without them: a plan resolves and hashes a
// tool and never runs it, so a package that is only its name, its POM and some bytes is one.

// standIn puts a package in the test's own Maven repository: file (".jar", ".zip") with these bytes,
// and a POM that depends on deps ("group:artifact:version").
func (f *fx) standIn(t *testing.T, coordinate, file string, body []byte, deps ...string) {
	t.Helper()
	standInAt(t, f.stores.M2, coordinate, file, body, deps...)
}

// standInAt is standIn in the repository at root.
func standInAt(t *testing.T, root, coordinate, file string, body []byte, deps ...string) {
	t.Helper()
	gav := func(c string) string {
		p := strings.Split(c, ":")
		return fmt.Sprintf("<groupId>%s</groupId><artifactId>%s</artifactId><version>%s</version>", p[0], p[1], p[2])
	}
	pom := `<project xmlns="http://maven.apache.org/POM/4.0.0"><modelVersion>4.0.0</modelVersion>` + gav(coordinate)
	if len(deps) > 0 {
		pom += "<dependencies>"
		for _, d := range deps {
			pom += "<dependency>" + gav(d) + "</dependency>"
		}
		pom += "</dependencies>"
	}
	p := strings.Split(coordinate, ":")
	base := filepath.Join(root, filepath.FromSlash(strings.ReplaceAll(p[0], ".", "/")), p[1], p[2], p[1]+"-"+p[2])
	for name, b := range map[string][]byte{file: body, ".pom": []byte(pom + "</project>\n")} {
		sum := sha1.Sum(b)
		write(t, base+name, string(b))
		write(t, base+name+".sha1", hex.EncodeToString(sum[:]))
	}
}

// zipOf is an archive of files.
func zipOf(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for name, b := range files {
		w, err := z.Create(name)
		if err == nil {
			_, err = w.Write(b)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// standInTools puts the tools the rows name in the test's Maven repository, each at the two versions a
// row edits between: Scala's compiler, KSP and a Kotlin compiler plugin; and the packages of an IntelliJ.
func (f *fx) standInTools(t *testing.T) {
	t.Helper()
	jar := func(coordinate string, deps ...string) {
		f.standIn(t, coordinate, ".jar", zipOf(t, map[string][]byte{"is": []byte(coordinate)}), deps...)
	}
	for _, v := range []string{"3.98.1", "3.98.2"} {
		jar("org.scala-lang:scala-library:" + v)
		jar("org.scala-lang:scala3-library_3:"+v, "org.scala-lang:scala-library:"+v)
		jar("org.scala-lang:scala3-compiler_3:"+v, "org.scala-lang:scala3-library_3:"+v)
		jar("org.scala-lang:scala3-sbt-bridge:" + v)
	}
	for _, v := range []string{"2.98.1", "2.98.2"} {
		jar("com.google.devtools.ksp:symbol-processing-aa-embeddable:" + v)
		jar("com.example.kotlin:plugin:" + v)
	}
	f.standInKotlin(t)
	// Micronaut's platform alone: its plugin has the image embed the application's own resources.
	f.standIn(t, "io.micronaut.platform:micronaut-platform:98.0.0", ".jar", nil)
	jar("com.jetbrains.intellij.platform:core:98.1")
	for _, a := range []string{"test-framework", "test-framework-core", "test-framework-common"} {
		jar("com.jetbrains.intellij.platform:" + a + ":98.1")
	}
	jar("junit:junit:4.13.2")
	jar("org.hamcrest:hamcrest-core:1.3")
	f.standIn(t, "com.jetbrains.intellij.idea:ideaIC:98.1", ".zip", zipOf(t, map[string][]byte{"lib/app.jar": zipOf(t, nil), "build.txt": []byte("IC-98.1")}))
}

// standInKotlin puts the library of the Kotlin the rows name in the test's Maven repository.
func (f *fx) standInKotlin(t *testing.T) {
	t.Helper()
	f.standIn(t, "org.jetbrains.kotlin:kotlin-stdlib:2.5.0", ".jar", zipOf(t, nil))
}

// standInGraal is the home of a GraalVM of one release: what a plan reads of one.
func standInGraal(t *testing.T, build string) string {
	t.Helper()
	home := filepath.Join(t.TempDir(), "graalvm-"+build)
	write(t, filepath.Join(home, "bin", "native-image"), "")
	write(t, filepath.Join(home, "release"), "JAVA_VERSION=\"25.0."+build+"\"\nIMPLEMENTOR=\"GraalVM Community\"\nGRAALVM_VERSION=\"25.0."+build+"\"\n")
	return home
}

// stepsPlugin is a build plugin whose steps read what jk's own do only beside a tool (protoc): the files a
// sibling's table names, and another step's output.
const stepsPlugin = `package fx;

import cc.jumpkick.plugin.Plugin;
import cc.jumpkick.plugin.PluginManifest;
import cc.jumpkick.plugin.ProtocolWriter;
import cc.jumpkick.plugin.build.BuildPlugin;
import cc.jumpkick.plugin.build.BuildPluginContext;
import cc.jumpkick.plugin.build.BuildPluginHarness;
import cc.jumpkick.plugin.build.In;
import cc.jumpkick.plugin.build.TaskSpec;
import java.util.List;

public final class Steps implements Plugin, BuildPlugin {
    public PluginManifest manifest() {
        return new PluginManifest("steps", "##STEPS:");
    }

    public int run(List<String> args, ProtocolWriter out) throws Exception {
        return BuildPluginHarness.run(this, args, out);
    }

    public void register(BuildPluginContext ctx) {
        ctx.task(TaskSpec.named("first")
                .inputs(In.projectFiles("first"), In.siblingProjectFiles("src"))
                .outputs("gen")
                .contributesSources("gen")
                .run(exec -> {}));
        ctx.task(TaskSpec.named("second")
                .inputs(In.stepOutput("first"))
                .outputs("more")
                .contributesResources("more")
                .run(exec -> {}));
    }
}
`

// stepsPluginJar compiles stepsPlugin against the assembled pack's own plugin SDK, trusts it in home,
// puts the SDK in repo, which stands for JumpKick's repository, and answers the table that declares it.
func (f *fx) stepsPluginJar(t *testing.T, home, repo string) string {
	t.Helper()
	const sdk = "98.0.0"
	dir := t.TempDir()
	var cp []string
	for _, a := range []string{"jk-plugin-sdk", "jk-host"} {
		jars, _ := filepath.Glob(filepath.Join("lib", a+"-[0-9]*.jar"))
		if len(jars) != 1 {
			t.Fatalf("lib holds %v of %s", jars, a)
		}
		b, err := os.ReadFile(jars[0])
		if err != nil {
			t.Fatal(err)
		}
		standInAt(t, repo, "cc.jumpkick:"+a+":"+sdk, ".jar", b)
		cp = append(cp, jars[0])
	}
	src, classes := filepath.Join(dir, "Steps.java"), filepath.Join(dir, "classes")
	write(t, src, stepsPlugin)
	javac := exec.Command(filepath.Join(f.home, "bin", "javac"), "-proc:none", "-d", classes, "-cp", strings.Join(cp, string(filepath.ListSeparator)), src)
	javac.Env = f.env()
	if out, err := javac.CombinedOutput(); err != nil {
		t.Fatalf("javac: %v\n%s", err, out)
	}
	files := map[string][]byte{
		"META-INF/services/cc.jumpkick.plugin.Plugin": []byte("fx.Steps\n"),
		"jk-plugin.toml": []byte("[plugin]\nid = \"steps\"\ntable = \"steps\"\nversion = \"1.0.0\"\nsdk = \"" + sdk + "\"\njk-compat = \">=0.13\"\n\n" +
			"[schema]\nsrc = { type = \"string\", default = \"shared\", hint = \"what siblings read\" }\n\n[code]\nprotocol-prefix = \"##STEPS:\"\n"),
	}
	compiled, _ := filepath.Glob(filepath.Join(classes, "fx", "*.class"))
	for _, c := range compiled {
		b, err := os.ReadFile(c)
		if err != nil {
			t.Fatal(err)
		}
		files[path.Join("fx", filepath.Base(c))] = b
	}
	b := zipOf(t, files)
	jar := filepath.Join(dir, "steps.jar")
	write(t, jar, string(b))
	sum := sha256.Sum256(b)
	digest := hex.EncodeToString(sum[:])
	list, err := trust.LoadPlugins(filepath.Join(home, "state"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := list.Add("sha256:" + digest); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("[java.plugins]\nsteps = { path = '%s', sha256 = \"%s\" }\n\n[java.steps]\n", jar, digest)
}

// fileURL is the file: URI of an absolute path (file:///C:/... on Windows).
func fileURL(path string) string {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}
