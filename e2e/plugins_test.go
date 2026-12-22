package e2e

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/packs/java/javatest"
)

// The packages beyond FixturePackages the plugin fixtures resolve: the ANTLR tool's closure (the
// plugin step's tool, pinned in the lock as a [[tool]] closure) and its runtime, with their parents.
var antlrPackages = []string{
	"org/antlr/antlr4/4.13.2",
	"org/antlr/antlr4-runtime/4.13.2",
	"org/antlr/antlr4-master/4.13.2",
	"org/antlr/ST4/4.3.4",
	"org/antlr/antlr-runtime/3.5.3",
	"org/antlr/antlr-master/3.5.3",
	"org/abego/treelayout/org.abego.treelayout.core/1.0.3",
	"com/ibm/icu/icu4j/72.1",
	"org/sonatype/oss/oss-parent/7",
	"org/sonatype/oss/oss-parent/9",
}

// pluginEnv is javaEnv with the plugin fixtures' packages seeded too; it skips when the pack was
// assembled without its plugins.
func pluginEnv(t *testing.T, plugin string, packages []string) *env {
	t.Helper()
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "packs", "java", "plugins", plugin)); err != nil {
		t.Skipf("the Java pack was assembled without jk's %s plugin (packs/java/assemble.sh lays it down)", plugin)
	}
	return javaEnvWith(t, func(dir string) javatest.Stores {
		s := javatest.Seed(t, dir, append(append([]string{}, javatest.FixturePackages...), packages...))
		seedListings(t, s, packages)
		return s
	})
}

// seedListings writes Maven Central's version listing (maven-metadata.xml) of each package's
// module (every module the private repository holds when packages is nil) into the private store's metadata cache, fresh, naming the versions the private Maven
// repository holds: a tool's closure is solved like a dependency's, and a listing the real store
// never cached would otherwise be asked of Central, which an offline test must not do.
func seedListings(t *testing.T, s javatest.Stores, packages []string) {
	t.Helper()
	dir := filepath.Join(s.Store, "metadata")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	modules := map[string]bool{}
	for _, p := range packages {
		modules[filepath.ToSlash(filepath.Dir(filepath.FromSlash(p)))] = true
	}
	if packages == nil {
		// Every module the private repository holds: a directory of version directories with POMs.
		_ = filepath.WalkDir(s.M2, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(p, ".pom") {
				rel, _ := filepath.Rel(s.M2, filepath.Dir(filepath.Dir(p)))
				modules[filepath.ToSlash(rel)] = true
			}
			return nil
		})
	}
	for mod := range modules {
		ents, err := os.ReadDir(filepath.Join(s.M2, filepath.FromSlash(mod)))
		if err != nil {
			continue
		}
		var versions []string
		for _, e := range ents {
			if e.IsDir() {
				versions = append(versions, e.Name())
			}
		}
		sort.Strings(versions)
		i := strings.LastIndex(mod, "/")
		group, artifact := strings.ReplaceAll(mod[:i], "/", "."), mod[i+1:]
		var b strings.Builder
		fmt.Fprintf(&b, "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<metadata>\n  <groupId>%s</groupId>\n  <artifactId>%s</artifactId>\n  <versioning>\n    <latest>%s</latest>\n    <release>%s</release>\n    <versions>\n",
			group, artifact, versions[len(versions)-1], versions[len(versions)-1])
		for _, v := range versions {
			fmt.Fprintf(&b, "      <version>%s</version>\n", v)
		}
		b.WriteString("    </versions>\n  </versioning>\n</metadata>\n")
		url := "https://repo.maven.apache.org/maven2/" + mod + "/maven-metadata.xml"
		sum := sha256.Sum256([]byte(url))
		name := filepath.Join(dir, hex.EncodeToString(sum[:]))
		if _, err := os.Stat(name); err == nil {
			continue // the real store's own copy, already seeded
		}
		if err := os.WriteFile(name, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name+".h", []byte("\n\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// jk's ANTLR plugin through the bridge: [java.antlr] turns on one plugin step ahead of the compile
// (jk's plugin worker forked on jk's spec), the compile reads the generated parser, and the program
// runs. The step is cached like any action: a second build runs nothing, a grammar edit runs the
// step and the compile again, a Java-only edit leaves the step alone.
func TestJavaPluginAntlr(t *testing.T) {
	e := pluginEnv(t, "antlr", antlrPackages)
	dir := fixture(t, "javaantlr")
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	first := r.wall
	if strings.Contains(r.stdout, "java:unsupported") {
		t.Errorf("the antlr table is still reported unsupported:\n%s", r.stdout)
	}
	st := stepStatuses(t, r.stdout)
	if st[". calc:java:plugin:generate-antlr"] != "succeeded" {
		t.Fatalf("the plugin step did not run: %v\n%s", st, r)
	}
	r = e.jk(dir, "run")
	if r.code != 0 || !strings.Contains(r.stdout, "1 + 2 * 3 = 7") {
		t.Fatalf("jk run: %s", r)
	}

	r = e.jk(dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("second build: %s", r)
	}
	t.Logf("walls: first build (jkd started, plugin described, tools pinned) %v, no-op %v", first.Round(time.Millisecond), r.wall.Round(time.Millisecond))
	for k, v := range stepStatuses(t, r.stdout) {
		if v == "succeeded" || v == "failed" {
			t.Errorf("a no-op build ran %s (%s)", k, v)
		}
	}

	// A grammar edit: '%' joins the multiplicative operators.
	g := filepath.Join(dir, "src/main/antlr4/calc/parse/Calc.g4")
	b, _ := os.ReadFile(g)
	write(t, g, strings.Replace(string(b), "('*'|'/')", "('*'|'/'|'%')", 1))
	r = e.jk(dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("after a grammar edit: %s", r)
	}
	t.Logf("wall: grammar edit %v", r.wall.Round(time.Millisecond))
	st = stepStatuses(t, r.stdout)
	if st[". calc:java:plugin:generate-antlr"] != "succeeded" || st[". calc:java:compile"] != "succeeded" {
		t.Errorf("a grammar edit ran %v, want the plugin step and the compile", st)
	}

	// A Java edit leaves the generated parser as it was.
	m := filepath.Join(dir, "src/main/java/calc/Main.java")
	b, _ = os.ReadFile(m)
	write(t, m, strings.Replace(string(b), `" = "`, `" == "`, 1))
	r = e.jk(dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("after a Java edit: %s", r)
	}
	st = stepStatuses(t, r.stdout)
	if st[". calc:java:plugin:generate-antlr"] == "succeeded" || st[". calc:java:compile"] != "succeeded" {
		t.Errorf("a Java edit ran %v, want the compile alone", st)
	}
	r = e.jk(dir, "run", "--", "7", "%", "4")
	if r.code != 0 || !strings.Contains(r.stdout, "7 % 4 == ") {
		t.Errorf("jk run after the edits: %s", r)
	}
}

// protobufPackages: the runtime the generated code reads, with its parent and BOM.
var protobufPackages = []string{
	"com/google/protobuf/protobuf-java/4.36.2",
	"com/google/protobuf/protobuf-parent/4.36.2",
	"com/google/protobuf/protobuf-bom/4.36.2",
}

// seedFiles copies (never links) a package directory that holds no POM, such as protoc's native
// binaries, from the real Maven repository into the private one; it skips t when it is not there.
func seedFiles(t *testing.T, s javatest.Stores, rel string) {
	t.Helper()
	from := filepath.Join(javatest.RealPaths().M2, filepath.FromSlash(rel))
	entries, err := os.ReadDir(from)
	if err != nil {
		t.Skipf("%s is not in the local Maven repository (offline tests cannot fetch it)", rel)
	}
	to := filepath.Join(s.M2, filepath.FromSlash(rel))
	if err := os.MkdirAll(to, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, en := range entries {
		if en.IsDir() || strings.HasSuffix(en.Name(), ".lock") || en.Name() == "_remote.repositories" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(from, en.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(to, en.Name()), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// jk's protobuf plugin through the bridge: protoc (a native binary published to Maven, pinned in
// the lock per platform) over proto/, the generated messages compiled with the module, and run. A
// .proto edit reruns the step.
func TestJavaPluginProtobuf(t *testing.T) {
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "packs", "java", "plugins", "protobuf")); err != nil {
		t.Skip("the Java pack was assembled without jk's protobuf plugin")
	}
	e := javaEnvWith(t, func(dir string) javatest.Stores {
		s := javatest.Seed(t, dir, append(append([]string{}, javatest.FixturePackages...), protobufPackages...))
		seedFiles(t, s, "com/google/protobuf/protoc/4.36.2")
		seedListings(t, s, protobufPackages)
		return s
	})
	dir := fixture(t, "javaproto")
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	st := stepStatuses(t, r.stdout)
	if st[". greet:java:plugin:protoc"] != "succeeded" {
		t.Fatalf("the protoc step did not run: %v\n%s", st, r)
	}
	r = e.jk(dir, "run", "--", "ada")
	if r.code != 0 || !strings.Contains(r.stdout, "hello ada x2") {
		t.Fatalf("jk run: %s", r)
	}
	p := filepath.Join(dir, "proto/greet/hello.proto")
	b, _ := os.ReadFile(p)
	write(t, p, strings.Replace(string(b), "int32 times = 2;", "int32 times = 2;\n  string note = 3;", 1))
	r = e.jk(dir, "-O", "jsonl", "build")
	st = stepStatuses(t, r.stdout)
	if r.code != 0 || st[". greet:java:plugin:protoc"] != "succeeded" || st[". greet:java:compile"] != "succeeded" {
		t.Errorf("a .proto edit ran %v, want protoc and the compile: %s", st, r)
	}
}

// springBootEnv is an environment whose stores hold what testdata/javaboot builds from.
func springBootEnv(t *testing.T) *env {
	t.Helper()
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "packs", "java", "plugins", "spring-boot")); err != nil {
		t.Skip("the Java pack was assembled without jk's spring-boot plugin")
	}
	return javaEnvWith(t, func(dir string) javatest.Stores {
		// The packages a lock of the same manifest names (jk's lock, testdata/javaboot.seed-lock.toml),
		// with their parents and imported BOMs, and the packager's tools.
		s, missing := javatest.SeedLock(t, dir, filepath.Join("testdata", "javaboot.seed-lock.toml"))
		if len(missing) > 0 {
			t.Skipf("Spring Boot's packages are not all on this machine: %v", missing)
		}
		boot := []string{
			"org/springframework/boot/spring-boot-loader/4.1.2",
			"org/springframework/boot/spring-boot-jarmode-tools/4.1.2",
			"org/springframework/boot/spring-boot-dependencies/4.1.2",
			"org/springframework/boot/spring-boot/4.1.2",
		}
		for _, p := range boot {
			seedFiles(t, s, p)
		}
		javatest.SeedPOMChains(s)
		seedListings(t, s, nil)
		return s
	})
}

// jk's Spring Boot plugin through the bridge: [java.spring-boot] imports Boot's BOM (the
// dependency names no version), adds -parameters to the compile, and its packager writes the boot
// jar as the member's jar, which jk run starts with java -jar.
func TestJavaPluginSpringBoot(t *testing.T) {
	e := springBootEnv(t)
	dir := fixture(t, "javaboot")
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	if strings.Contains(r.stdout, "java:unsupported") {
		t.Errorf("the spring-boot table is still reported unsupported:\n%s", r.stdout)
	}
	jar := filepath.Join(dir, "target", "sb", "sb-1.0.0-SNAPSHOT.jar")
	if _, err := os.Stat(jar); err != nil {
		jar = filepath.Join(dir, "target", "sb-1.0.0-SNAPSHOT.jar")
	}
	b, err := os.ReadFile(jar)
	if err != nil || !strings.Contains(string(b), "BOOT-INF/lib/") {
		t.Errorf("the jar is not a boot jar (%v)", err)
	}
	r = e.jk(dir, "run", "--", "ada")
	if r.code != 0 || !strings.Contains(r.stdout, "hello ada param=name") {
		t.Fatalf("jk run: %s", r)
	}
	r = e.jk(dir, "-O", "jsonl", "build")
	for k, v := range stepStatuses(t, r.stdout) {
		if v == "succeeded" || v == "failed" {
			t.Errorf("a no-op build ran %s (%s)", k, v)
		}
	}

	// The image starts the main class from a class path, where a boot jar shows none of its
	// classes: it holds the compiled classes and the runtime jars, and no boot jar.
	reg := newOCIRegistry(t)
	reg.seedBase(t, "e2e/base", "25-jre")
	declared, err := os.ReadFile(filepath.Join(dir, "jk.toml"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "jk.toml"), string(declared)+"\n[java.image]\nbase = \""+reg.host()+"/e2e/base:25-jre\"\n")
	archive := filepath.Join(t.TempDir(), "sb.tar")
	if r = e.jk(dir, "image", "--tarball", archive); r.code != 0 {
		t.Fatalf("jk image: %s", r)
	}
	_, files := tarEntries(t, archive)
	if !slices.Contains(files, "app/classes/sb/App.class") {
		t.Errorf("the image has no app/classes/sb/App.class: %v", files)
	}
	for _, f := range files {
		if strings.HasPrefix(f, "app/classpath/") && strings.HasSuffix(f, ".jar") {
			t.Errorf("the image ships the boot jar on its class path: %s", f)
		}
	}
	write(t, filepath.Join(dir, "jk.toml"), string(declared))

	// No [java.application] main (spring-petclinic declares none): the packager finds the one
	// compiled main itself, as the Java-only jk does (PlannerPlugin.resolvedMain).
	toml := filepath.Join(dir, "jk.toml")
	m, err := os.ReadFile(toml)
	if err != nil {
		t.Fatal(err)
	}
	write(t, toml, strings.Replace(string(m), "[java.application]\nmain = \"sb.App\"\n", "", 1))
	r = e.jk(dir, "build")
	if r.code != 0 {
		t.Fatalf("build without a declared main: %s", r)
	}
	if got := bootStartClass(t, jar); got != "sb.App" {
		t.Errorf("Start-Class = %q, want the scanned sb.App", got)
	}
	r = e.jk(dir, "run", "--", "grace")
	if r.code != 0 || !strings.Contains(r.stdout, "hello grace param=name") {
		t.Fatalf("jk run without a declared main: %s", r)
	}
	// Two mains: the build fails, naming both and the table a member's jk.toml declares it in.
	write(t, filepath.Join(dir, "src", "main", "java", "sb", "Tool.java"),
		"package sb;\n\npublic class Tool {\n    public static void main(String[] args) {}\n}\n")
	r = e.jk(dir, "build")
	if r.code == 0 || !strings.Contains(r.String(), "sb.App") || !strings.Contains(r.String(), "sb.Tool") ||
		!strings.Contains(r.String(), "[java.application] main") {
		t.Fatalf("two mains: want a failure naming sb.App, sb.Tool and [java.application] main: %s", r)
	}
}

// TestJavaNativeSpringBootImage (opt-in as TestJavaNativeImage is): the Spring Boot program jk
// native links starts.
func TestJavaNativeSpringBootImage(t *testing.T) {
	graal := os.Getenv("JK_E2E_NATIVE")
	if graal == "" {
		t.Skip("opt-in: JK_E2E_NATIVE=<GraalVM home> (a native image takes minutes and gigabytes)")
	}
	e := springBootEnv(t)
	dir := fixture(t, "javaboot")
	// What GraalVM's metadata repository, not seeded, says of commons-logging.
	writeFile(t, filepath.Join(dir, "src", "main", "resources", "META-INF", "native-image", "logging", "reachability-metadata.json"),
		`{"reflection": [{"type": "org.apache.commons.logging.impl.Jdk14Logger", "allDeclaredConstructors": true, "allPublicMethods": true}]}`)
	r := e.run(dir, []string{"GRAALVM_HOME=" + graal}, filepath.Join(bin, exe("jk")), "native")
	if r.code != 0 {
		t.Fatalf("jk native: %s", r)
	}
	r = e.run(dir, nil, filepath.Join(dir, "target", exe("sb")), "native")
	if r.code != 0 || !strings.Contains(r.stdout, "hello native") {
		t.Fatalf("the native executable: %s", r)
	}
}

// TestJavaNativeSpringBoot: jk native runs Spring's ahead-of-time step on the main class path and
// links the image from what it generated ahead of the program's own classes; the step is cached,
// runs again after an edit, and a wrong bean definition fails there, before the image. No other
// verb runs it: the boot jar holds nothing of it, and a table that asks for it is told so. The
// launcher writes its arguments where the binary goes.
func TestJavaNativeSpringBoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in launcher is a shell script")
	}
	e := springBootEnv(t)
	dir := fixture(t, "javaboot")
	home := t.TempDir()
	writeFile(t, filepath.Join(home, "release"), "JAVA_VERSION=\"25\"\n")
	launcher := filepath.Join(home, "bin", "native-image")
	writeFile(t, launcher, "#!/bin/sh\nfor a; do [ \"$p\" = -o ] && o=$a; p=$a; done\nprintf '%s\\n' \"$@\" > \"$o\"\n")
	if err := os.Chmod(launcher, 0o755); err != nil {
		t.Fatal(err)
	}
	native := func() result {
		t.Helper()
		return e.run(dir, []string{"GRAALVM_HOME=" + home}, filepath.Join(bin, exe("jk")), "-O", "jsonl", "native")
	}
	const aot, image = ". sb:java:plugin:spring-aot", ". sb:java:native"
	toml := filepath.Join(dir, "jk.toml")
	b, err := os.ReadFile(toml)
	if err != nil {
		t.Fatal(err)
	}
	declared := string(b)
	jar := func() []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, "target", "sb-1.0.0-SNAPSHOT.jar"))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	write(t, toml, declared+"aot = true\n")
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "build")
	if r.code != 0 || !strings.Contains(r.stdout, "built without [spring-boot] step spring-aot, which runs for jk native only") {
		t.Fatalf("jk build of a table that asks for the step: %s", r)
	}
	if _, ran := stepStatuses(t, r.stdout)[aot]; ran {
		t.Errorf("jk build ran %s", aot)
	}
	write(t, toml, declared)
	if r = e.jk(dir, "-O", "jsonl", "build"); r.code != 0 || strings.Contains(r.stdout, "spring-aot") {
		t.Fatalf("jk build speaks of a step nobody asked for: %s", r)
	}
	before := jar()

	if r = native(); r.code != 0 || strings.Contains(r.stdout, "built without") {
		t.Fatalf("jk native: %s", r)
	}
	if st := stepStatuses(t, r.stdout); st[aot] != "succeeded" || st[image] != "succeeded" {
		t.Errorf("jk native: %s is %q, %s is %q", aot, st[aot], image, st[image])
	}
	if !bytes.Equal(before, jar()) {
		t.Error("jk native changed the boot jar")
	}
	args, err := os.ReadFile(filepath.Join(dir, "target", "sb"))
	if err != nil {
		t.Fatal(err)
	}
	var cp []string
	lines := strings.Split(string(args), "\n")
	for i, a := range lines {
		if a == "-cp" && i+1 < len(lines) {
			cp = filepath.SplitList(lines[i+1])
		}
	}
	if len(cp) < 4 {
		t.Fatalf("the image's class path: %v in %s", cp, args)
	}
	for i, f := range []string{"sb/App__ApplicationContextInitializer.class", "META-INF/native-image/com.example.sb/sb/native-image.properties", "sb/App.class"} {
		if _, err := os.Stat(filepath.Join(cp[i], filepath.FromSlash(f))); err != nil {
			t.Errorf("entry %d of the image's class path has no %s: %v", i, f, err)
		}
	}

	r = native()
	for k, v := range stepStatuses(t, r.stdout) {
		if v == "succeeded" || v == "failed" {
			t.Errorf("a second jk native ran %s (%s)", k, v)
		}
	}
	app := filepath.Join(dir, "src", "main", "java", "sb", "App.java")
	src, err := os.ReadFile(app)
	if err != nil {
		t.Fatal(err)
	}
	bean := func(body string) {
		write(t, filepath.Join(dir, "src", "main", "java", "sb", "Extra.java"),
			"package sb;\n\n@org.springframework.context.annotation.Configuration\nclass Extra {\n"+body+"}\n")
	}
	bean("    @org.springframework.context.annotation.Bean\n    @org.springframework.context.annotation.Profile(\"edge\")\n    StringBuilder edge() {\n        return new StringBuilder();\n    }\n")
	write(t, app, strings.Replace(string(src), "public class App", "@org.springframework.context.annotation.Import(Extra.class)\npublic class App", 1))
	write(t, toml, declared+"aot-args = [\"--spring.profiles.active=edge\"]\n")
	if r = native(); r.code != 0 || stepStatuses(t, r.stdout)[aot] != "succeeded" {
		t.Fatalf("jk native after an edit: %s", r)
	}
	if g, err := os.ReadFile(filepath.Join(dir, "target", "plugin", "spring-aot", "sources", "sb", "Extra__BeanDefinitions.java")); err != nil || !strings.Contains(string(g), "getEdgeBeanDefinition") {
		t.Errorf("[spring-boot] aot-args did not turn the profile on (%v):\n%s", err, g)
	}

	write(t, filepath.Join(dir, "src", "main", "java", "sb", "Extra.java"),
		"package sb;\n\n@org.springframework.context.annotation.Configuration\nfinal class Extra {\n    @org.springframework.context.annotation.Bean\n    StringBuilder extra() {\n        return new StringBuilder();\n    }\n}\n")
	r = native()
	if st := stepStatuses(t, r.stdout); r.code == 0 || st[aot] != "failed" || st[image] == "succeeded" ||
		!strings.Contains(r.stdout, "Spring AOT processing failed") || !strings.Contains(r.stdout, "@Configuration class 'Extra' may not be final") {
		t.Errorf("a wrong bean definition: %s", r)
	}

	write(t, toml, declared+"aot = false\n")
	if r = native(); r.code == 0 || !strings.Contains(r.stdout, "it cannot start without the output of the spring-aot step, which [spring-boot] aot = false turns off") {
		t.Errorf("a table that turns the step off: %s", r)
	}
}

// bootStartClass is the Start-Class of the boot jar at path.
func bootStartClass(t *testing.T, path string) string {
	t.Helper()
	z, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	for _, f := range z.File {
		if f.Name != "META-INF/MANIFEST.MF" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(strings.TrimRight(line, "\r"), "Start-Class: "); ok {
				return v
			}
		}
	}
	return ""
}
