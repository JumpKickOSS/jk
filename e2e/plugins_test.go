package e2e

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"maps"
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

// bootPackages are what testdata/javaboot resolves on Spring Boot 4.1.2 (with the JUnit its BOM
// pins), its packager's tools, and devtools, which a test adds. packs/java/test-seed.sh seeds them.
var bootPackages = []string{
	"commons-logging/commons-logging/1.3.6",
	"io/micrometer/micrometer-commons/1.17.2",
	"io/micrometer/micrometer-observation/1.17.2",
	"org/apiguardian/apiguardian-api/1.1.2",
	"org/jspecify/jspecify/1.0.1",
	"org/junit/jupiter/junit-jupiter/6.0.3",
	"org/junit/jupiter/junit-jupiter-api/6.0.3",
	"org/junit/jupiter/junit-jupiter-engine/6.0.3",
	"org/junit/jupiter/junit-jupiter-params/6.0.3",
	"org/junit/platform/junit-platform-commons/6.0.3",
	"org/junit/platform/junit-platform-engine/6.0.3",
	"org/junit/platform/junit-platform-launcher/6.0.3",
	"org/opentest4j/opentest4j/1.3.0",
	"org/springframework/spring-aop/7.0.10",
	"org/springframework/spring-beans/7.0.10",
	"org/springframework/spring-context/7.0.10",
	"org/springframework/spring-core/7.0.10",
	"org/springframework/spring-expression/7.0.10",
	"org/springframework/boot/spring-boot/4.1.2",
	"org/springframework/boot/spring-boot-autoconfigure/4.1.2",
	"org/springframework/boot/spring-boot-dependencies/4.1.2",
	"org/springframework/boot/spring-boot-devtools/4.1.2",
	"org/springframework/boot/spring-boot-jarmode-tools/4.1.2",
	"org/springframework/boot/spring-boot-loader/4.1.2",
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
		s := javatest.Seed(t, dir, bootPackages)
		seedComposeStandIn(t, s)
		seedListings(t, s, nil)
		return s
	})
}

// withCompose is the manifest m with Boot's Docker Compose support among its runtime dependencies.
func withCompose(m string) string {
	return m + "\n[java.runtime-dependencies]\ndocker-compose = { group = \"org.springframework.boot\", name = \"spring-boot-docker-compose\" }\n"
}

// seedComposeStandIn puts a jar with one resource, compose-stand-in, in the private repository as
// spring-boot-docker-compose: a test asks whether it is on a class path, and nothing runs Docker.
func seedComposeStandIn(t *testing.T, s javatest.Stores) {
	t.Helper()
	const name = "spring-boot-docker-compose"
	dir := filepath.Join(s.M2, "org", "springframework", "boot", name, "4.1.2")
	var jar bytes.Buffer
	z := zip.NewWriter(&jar)
	if _, err := z.Create("compose-stand-in"); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, name+"-4.1.2.jar"), jar.String())
	writeFile(t, filepath.Join(dir, name+"-4.1.2.pom"), "<project><modelVersion>4.0.0</modelVersion>"+
		"<groupId>org.springframework.boot</groupId><artifactId>"+name+"</artifactId><version>4.1.2</version></project>\n")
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

	// Docker Compose support starts the project's services under jk run, which starts the boot jar.
	// With the network jkd takes Boot's own jar over the stand-in: it is told to start nothing.
	table := filepath.Join(dir, "jk.toml")
	plain := read(t, table)
	app := filepath.Join(dir, "src", "main", "java", "sb", "App.java")
	source := read(t, app)
	write(t, table, withCompose(plain))
	write(t, app, strings.Replace(source, `" param=" + param`, `" compose=" + (App.class.getResource("/compose-stand-in") != null || App.class.getResource("/org/springframework/boot/docker/compose/lifecycle/DockerComposeListener.class") != null)`, 1))
	if r = e.run(dir, []string{"SPRING_DOCKER_COMPOSE_ENABLED=false"}, filepath.Join(bin, exe("jk")), "run", "--", "ada"); r.code != 0 || !strings.Contains(r.stdout, "hello ada compose=true") {
		t.Fatalf("jk run with Docker Compose support: %s", r)
	}
	write(t, table, plain)

	// Devtools as a development dependency is beside the program jk run starts, and not in the jar.
	write(t, table, strings.Replace(plain, "[java.application]\n", "[java.application]\njvm-args = [\"-Dspring.devtools.restart.enabled=false\"]\n", 1)+
		"\n[java.dev-dependencies]\ndevtools = { group = \"org.springframework.boot\", name = \"spring-boot-devtools\" }\n")
	write(t, app, strings.Replace(source, `" param=" + param`, `" devtools=" + (App.class.getResource("/org/springframework/boot/devtools/restart/Restarter.class") != null)`, 1))
	if r = e.jk(dir, "run", "--", "ada"); r.code != 0 || !strings.Contains(r.stdout, "hello ada devtools=true") {
		t.Fatalf("jk run with devtools as a development dependency: %s", r)
	}
	if r = e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("jk build with devtools as a development dependency: %s", r)
	}
	if b, err := os.ReadFile(jar); err != nil || strings.Contains(string(b), "BOOT-INF/lib/spring-boot-devtools") {
		t.Errorf("the boot jar ships the development dependency (%v)", err)
	}
	write(t, table, plain)
	write(t, app, source)

	// The image starts the main class from a class path, where a boot jar shows none of its
	// classes: it holds them in a jar of their own, whose manifest the application's classes read
	// their version from. Devtools, on the runtime class path as a Maven import writes it, is a
	// development run's: neither the boot jar nor the image ships it. The image has no Docker Compose
	// support either.
	reg := newOCIRegistry(t)
	reg.seedBase(t, "e2e/base", "25-jre")
	declared, err := os.ReadFile(filepath.Join(dir, "jk.toml"))
	if err != nil {
		t.Fatal(err)
	}
	const mainTable = "[java.application]\nmain = \"sb.App\"\n"
	shipped := withCompose(string(declared)) + "devtools = { group = \"org.springframework.boot\", name = \"spring-boot-devtools\" }\n" +
		"\n[java.manifest]\nImplementation-Version = \"1.0.0-e2e\"\n\n[java.image]\nbase = \"" + reg.host() + "/e2e/base:25-jre\"\n"
	for _, c := range []struct{ name, toml string }{
		{"with a declared main", shipped},
		{"with the main class found", strings.Replace(shipped, mainTable, "", 1)},
	} {
		write(t, filepath.Join(dir, "jk.toml"), c.toml)
		archive := filepath.Join(t.TempDir(), "sb.tar")
		if r = e.jk(dir, "image", "--tarball", archive); r.code != 0 {
			t.Fatalf("jk image %s: %s", c.name, r)
		}
		files := layerFiles(t, archive)
		names := slices.Sorted(maps.Keys(files))
		app := files["app/classpath/sb_1.0.0-SNAPSHOT.jar"]
		if app == nil {
			t.Fatalf("the image %s has no app/classpath/sb_1.0.0-SNAPSHOT.jar: %v", c.name, names)
		}
		if m := zipEntries(t, app); m["sb/App.class"] == "" || !strings.Contains(m["META-INF/MANIFEST.MF"], "Implementation-Version: 1.0.0-e2e") {
			t.Errorf("the image's jar %s: %v", c.name, m["META-INF/MANIFEST.MF"])
		}
		if !slices.Contains(names, "app/libs/spring-boot-4.1.2.jar") {
			t.Errorf("the image %s has no spring-boot: %v", c.name, names)
		}
		for _, n := range names {
			if strings.Contains(n, "devtools") || strings.Contains(n, "docker-compose") {
				t.Errorf("the image %s ships %s", c.name, n)
			}
		}
		if b, err := os.ReadFile(jar); err != nil || strings.Contains(string(b), "BOOT-INF/lib/spring-boot-devtools") {
			t.Errorf("the boot jar %s ships devtools (%v)", c.name, err)
		} else if !strings.Contains(string(b), "BOOT-INF/lib/spring-boot-docker-compose") {
			t.Errorf("the boot jar %s, which jk run starts, lost Docker Compose support", c.name)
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
	const mainTable = "[java.application]\nmain = \"sb.App\"\n"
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
	if r.code != 0 || !strings.Contains(r.stdout, "built without [java.spring-boot] step spring-aot, which runs for jk native only") {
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
	step := func(what, status string) {
		t.Helper()
		if r = native(); r.code != 0 || stepStatuses(t, r.stdout)[aot] != status {
			t.Fatalf("jk native %s: %s is %q, want %q: %s", what, aot, stepStatuses(t, r.stdout)[aot], status, r)
		}
	}
	// A profile's file in the module directory, read when Spring runs there, is the step's input.
	write(t, filepath.Join(dir, "application-prod.properties"), "a=1\n")
	step("after a profile's file appeared", "succeeded")
	write(t, filepath.Join(dir, "application-prod.properties"), "a=2\n")
	step("after a profile's file changed", "succeeded")

	// Docker Compose support is on neither class path, the step's (the program refuses it there) nor
	// the image's.
	write(t, toml, withCompose(declared))
	write(t, app, strings.Replace(string(src), "public class App {\n", `public class App {
    static {
        if (Boolean.getBoolean("spring.aot.processing") && App.class.getResource("/compose-stand-in") != null)
            throw new IllegalStateException("compose-stand-in in the step");
    }

`, 1))
	step("with Docker Compose support", "succeeded")
	if args := read(t, filepath.Join(dir, "target", "sb")); strings.Contains(args, "docker-compose") {
		t.Errorf("the image's class path has Docker Compose support: %s", args)
	}
	write(t, toml, declared)
	write(t, app, string(src))

	// The step is of the program the image starts: [java.native] main's, else the declared one,
	// else the one compiled.
	generated := func(class string) bool {
		_, err := os.Stat(filepath.Join(dir, "target", "plugin", "spring-aot", "sources", "sb", class+"__ApplicationContextInitializer.java"))
		return err == nil
	}
	write(t, filepath.Join(dir, "src", "main", "java", "sb", "Admin.java"), strings.NewReplacer("class App", "class Admin", "App.class", "Admin.class").Replace(string(src)))
	write(t, toml, declared+"\n[java.native]\nmain = \"sb.Admin\"\n")
	if r = native(); r.code != 0 || !generated("Admin") || generated("App") {
		t.Fatalf("jk native with another [java.native] main: Admin's context %v, App's %v: %s", generated("Admin"), generated("App"), r)
	}
	write(t, toml, strings.Replace(declared, mainTable, "", 1))
	if r = native(); r.code == 0 || strings.Count(r.stdout, `"message":"plugin spring-boot packager: several classes declare a main method (sb.`) != 1 || strings.Count(r.stdout, `"severity":"error"`) != 1 {
		t.Fatalf("two mains and none named: %s", r)
	}
	admin := filepath.Join(dir, "src", "main", "java", "sb", "Admin.java")
	if err := os.Remove(admin); err != nil {
		t.Fatal(err)
	}
	write(t, toml, strings.Replace(declared, mainTable, "", 1)+"\n[java.native]\nmain = \"sb.App\"\n")
	if r = native(); r.code != 0 || !generated("App") || generated("Admin") {
		t.Fatalf("jk native with [java.native] main alone: %s", r)
	}
	write(t, toml, strings.Replace(declared, mainTable, "", 1))
	if r = native(); r.code != 0 || !generated("App") {
		t.Fatalf("jk native with the main class found: %s", r)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "target", "sb")); err != nil || !strings.HasSuffix(string(b), "\nsb.App\n") {
		t.Errorf("the image's main class (%v): %s", err, b)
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
		t.Errorf("[java.spring-boot] aot-args did not turn the profile on (%v):\n%s", err, g)
	}

	write(t, filepath.Join(dir, "src", "main", "java", "sb", "Extra.java"),
		"package sb;\n\n@org.springframework.context.annotation.Configuration\nfinal class Extra {\n    @org.springframework.context.annotation.Bean\n    StringBuilder extra() {\n        return new StringBuilder();\n    }\n}\n")
	r = native()
	if st := stepStatuses(t, r.stdout); r.code == 0 || st[aot] != "failed" || st[image] == "succeeded" ||
		!strings.Contains(r.stdout, "Spring AOT processing failed") || !strings.Contains(r.stdout, "@Configuration class 'Extra' may not be final") {
		t.Errorf("a wrong bean definition: %s", r)
	}

	write(t, toml, declared+"aot = false\n")
	if r = native(); r.code == 0 || !strings.Contains(r.stdout, "it cannot start without the output of the spring-aot step, which [java.spring-boot] aot = false turns off") {
		t.Errorf("a table that turns the step off: %s", r)
	}
}

// layerFiles are the files of every layer of the image in archive, by path.
func layerFiles(t *testing.T, archive string) map[string][]byte {
	t.Helper()
	f, err := os.Open(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out := map[string][]byte{}
	for tr := tar.NewReader(f); ; {
		if _, err := tr.Next(); err == io.EOF {
			return out
		} else if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		zr, err := gzip.NewReader(bytes.NewReader(b))
		if err != nil {
			continue // a manifest or a config blob
		}
		for lr := tar.NewReader(zr); ; {
			h, err := lr.Next()
			if err != nil {
				break
			}
			if out[h.Name], err = io.ReadAll(lr); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// zipEntries are the entries of the zip b, by name.
func zipEntries(t *testing.T, b []byte) map[string]string {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range z.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = string(data)
	}
	return out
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
