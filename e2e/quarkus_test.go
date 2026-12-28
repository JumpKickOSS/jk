package e2e

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// quarkusVersion is the platform every Quarkus test here builds on.
const quarkusVersion = "4.0.2.1"

// quarkusEnv is an environment for a Quarkus build.
func quarkusEnv(t *testing.T) *env {
	t.Helper()
	e := pluginEnv(t, "quarkus", nil)
	cachedCentral(t, e)
	return e
}

// cachedCentral makes Maven Central, with JK_E2E_CENTRAL_CACHE=<dir>, a mirror on this machine that
// keeps there what it fetched (fromCentral), so that a second run, or the next test, asks Central
// for nothing.
func cachedCentral(t *testing.T, e *env) {
	t.Helper()
	if os.Getenv("JK_E2E_CENTRAL_CACHE") != "" {
		writeAll(t, filepath.Join(e.home, "config.toml"), "[repositories.public]\nurl = \""+centralProxy(t, "").srv.URL+"/\"\nmirror-of = [\"central\"]\nallow-insecure = true\n")
	}
}

// quarkusDev is the jk dev part of TestJavaQuarkus, where the harness drives a session (unix).
var quarkusDev func(t *testing.T, e *env, dir string)

// A Quarkus application with one REST endpoint and one @QuarkusTest, built and tested through jkd
// (docs/user/java/README.md, [java.quarkus]): jk build compiles, runs Quarkus's augmentation
// (quarkus-augment) and lays out the fast-jar tree, target/quarkus-app/quarkus-run.jar and its
// lib/; jk test boots the application in one test JVM from the serialized model the
// quarkus-test-model step writes, and the endpoint answers; a second build replays the
// augmentation; jk image ships the fast-jar tree, which starts from the image's own files; and jk
// dev restarts the application on an edit. The platform and the extensions' closure come from Maven
// Central: JK_E2E_NETWORK=1.
func TestJavaQuarkus(t *testing.T) {
	if os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skip("Quarkus's platform, bootstrap and extensions come from Maven Central: JK_E2E_NETWORK=1")
	}
	e := quarkusEnv(t)
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "jk.toml"), `name = "hello-quarkus"
version = "0.1.0"

[java]
group = "com.example"
version = 25

[java.quarkus]
version = "`+quarkusVersion+`"

[java.dependencies]
quarkus-rest = { group = "io.quarkus", name = "quarkus-rest" }

[java.test-dependencies]
quarkus-junit = { group = "io.quarkus", name = "quarkus-junit" }
rest-assured = { group = "io.rest-assured", name = "rest-assured" }
`)
	writeAll(t, filepath.Join(dir, "src/main/java/demo/HelloResource.java"), `package demo;

import jakarta.ws.rs.GET;
import jakarta.ws.rs.Path;
import jakarta.ws.rs.Produces;
import jakarta.ws.rs.core.MediaType;

@Path("/hello")
public class HelloResource {
    @GET
    @Produces(MediaType.TEXT_PLAIN)
    public String hello() {
        return "hello from jk";
    }
}
`)
	// Port 0: the test application binds a free port, never one another suite holds.
	writeAll(t, filepath.Join(dir, "src/main/resources/application.properties"), "quarkus.http.test-port=0\n")
	writeAll(t, filepath.Join(dir, "src/test/java/demo/HelloResourceTest.java"), `package demo;

import static io.restassured.RestAssured.given;
import static org.hamcrest.Matchers.is;

import io.quarkus.test.junit.QuarkusTest;
import org.junit.jupiter.api.Test;

@QuarkusTest
class HelloResourceTest {
    @Test
    void theEndpointAnswers() {
        given().when().get("/hello").then().statusCode(200).body(is("hello from jk"));
    }
}
`)
	augment := ". hello-quarkus:java:plugin:quarkus-augment"
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "build", "-S")
	if r.code != 0 {
		t.Fatalf("jk build of a Quarkus application failed:\n%s", r)
	}
	if st := stepStatuses(t, r.stdout); st[augment] != "succeeded" {
		t.Fatalf("Quarkus's augmentation did not run: %v\n%s", st, r)
	}
	for _, rel := range []string{"quarkus-app/quarkus-run.jar", "quarkus-app/lib/main", "quarkus-app/quarkus/generated-bytecode.jar"} {
		if _, err := os.Stat(e.out(dir, rel)); err != nil {
			t.Errorf("the fast-jar tree lacks %s: %v", rel, err)
		}
	}
	r = e.jk(dir, "-O", "jsonl", "build", "-S")
	if st := stepStatuses(t, r.stdout); r.code != 0 || st[augment] == "succeeded" {
		t.Errorf("a no-op build ran the augmentation again (%v): %s", st, r)
	}
	r = e.jk(dir, "-O", "jsonl", "test")
	if r.code != 0 {
		t.Fatalf("jk test of the @QuarkusTest failed:\n%s", r)
	}
	if n := passedCases(t, r.stdout); n != 1 {
		t.Fatalf("jk test ran %d passing tests, want the one @QuarkusTest:\n%s", n, r)
	}
	if strings.Contains(r.stdout+r.stderr, "built without") {
		t.Errorf("a Quarkus member said it was built without something:\n%s", r)
	}
	r = e.jk(dir, "-O", "jsonl", "test")
	// The @QuarkusTest's first run is kept: the next jk test replays it.
	if got := testStatuses(t, r.stdout); r.code != 0 || got["."] != "cached" {
		t.Errorf("the second jk test: test steps %v, want cached\n%s", got, notCachedLines(r.stdout+r.stderr))
	}

	t.Run("image", func(t *testing.T) { quarkusImage(t, e, dir) })
	if quarkusDev != nil {
		t.Run("dev", func(t *testing.T) { quarkusDev(t, e, dir) })
	}

	// The uber jar is the whole application: no tree beside it, neither built nor left from before.
	write(t, filepath.Join(dir, "jk.toml"), strings.Replace(read(t, filepath.Join(dir, "jk.toml")), "[java.quarkus]\n", "[java.quarkus]\npackage = \"uber-jar\"\n", 1))
	if r = e.jk(dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build of an uber jar: %s", r)
	}
	b, err := os.ReadFile(findOut(t, dir, "hello-quarkus-0.1.0-SNAPSHOT.jar"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{"demo/HelloResource.class", "io/quarkus/runtime/Quarkus.class"} {
		if !zipHas(t, b, entry) {
			t.Errorf("the uber jar has no %s", entry)
		}
	}
	if _, err := os.Stat(e.out(dir, "quarkus-app")); err == nil {
		t.Error("an uber jar's build has a quarkus-app tree")
	}
}

// quarkusImage makes dir's image over a base from a registry on this machine and starts the
// application from the files in it.
func quarkusImage(t *testing.T, e *env, dir string) {
	reg := newOCIRegistry(t)
	reg.seedBase(t, "e2e/base", "25-jre")
	toml := filepath.Join(dir, "jk.toml")
	was := read(t, toml)
	writeAll(t, toml, was+"\n[image]\nbase = \""+reg.host()+"/e2e/base:{java-major-version}-jre\"\n")
	defer writeAll(t, toml, was)
	archive := filepath.Join(t.TempDir(), "hello.tar")
	if r := e.jk(dir, "-O", "jsonl", "image", "--tarball", archive); r.code != 0 {
		t.Fatalf("jk image of a Quarkus application: %s", r)
	}
	img := unpack(t, archive)
	if len(img.Config.Entrypoint) == 0 || img.Config.Entrypoint[0] != "java" {
		t.Fatalf("the image's entrypoint is %v", img.Config.Entrypoint)
	}
	quarkusAnswers(t, e, filepath.Join(img.dir, filepath.FromSlash(img.Config.WorkingDir)), img.Config.Entrypoint[1:], "hello from jk")
}

// quarkusAnswers starts java with args in dir, and asks the application's /hello for want.
func quarkusAnswers(t *testing.T, e *env, dir string, args []string, want string) {
	t.Helper()
	port := freeTCPPort(t)
	var said strings.Builder
	cmd := exec.Command(filepath.Join(jdkHome(), "bin", exe("java")), args...)
	cmd.Dir = dir
	cmd.Env = append(slices.Clone(e.vars), fmt.Sprintf("QUARKUS_HTTP_PORT=%d", port), "QUARKUS_HTTP_HOST=127.0.0.1")
	cmd.Stdout, cmd.Stderr = &said, &said
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	got := ""
	for deadline := time.Now().Add(time.Minute); got == "" && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/hello", port)); err == nil {
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			got = string(b)
		}
		if len(ended) > 0 {
			break
		}
	}
	_ = cmd.Process.Kill()
	<-ended
	if got != want {
		t.Errorf("%v in %s answers %q, want %q:\n%s", cmd.Args, dir, got, want, said.String())
	}
}

// A Quarkus application that uses other members of its workspace: web needs impl, whose bean
// implements an interface of api and reads a resource and a setting of impl's own; admin is a second
// application nobody uses. No repository has a member, whatever its coordinate: the augmentation
// once asked the repositories for them, and no such application built. The fast-jar tree starts away
// from the workspace, an edit in the library reaches the next build, and a library whose beans
// Quarkus does not index is named with what it lacks. The tests of both applications bind the same port, and pass.
func TestJavaQuarkusWorkspace(t *testing.T) {
	if os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skip("Quarkus's platform, bootstrap and extensions come from Maven Central: JK_E2E_NETWORK=1")
	}
	e := quarkusEnv(t)
	dir := t.TempDir()
	quarkusWorkspace(t, dir)
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build of a Quarkus application over workspace members: %s", r)
	}
	start := func(want string) {
		t.Helper()
		away := filepath.Join(t.TempDir(), "app")
		if err := os.CopyFS(away, os.DirFS(e.out(dir, "web", "quarkus-app"))); err != nil {
			t.Fatal(err)
		}
		for _, lib := range []string{"api", "impl"} {
			if _, err := os.Stat(filepath.Join(away, "lib", "main", "com.example."+lib+"-0.1.0-SNAPSHOT.jar")); err != nil {
				t.Errorf("the application's lib/main lacks a member: %v", err)
			}
		}
		quarkusAnswers(t, e, away, []string{"-jar", "quarkus-run.jar"}, want)
	}
	start("Hello web, from the library")

	// Both applications' tests bind one port of this machine (Quarkus's is 8081, here a free one):
	// they take turns, though jkd runs both members at once.
	for range 2 {
		r := e.jk(dir, "-O", "jsonl", "test", "-r")
		if n := passedCases(t, r.stdout); r.code != 0 || n != 4 {
			t.Fatalf("jk test of two applications on one test port ran %d passing tests, want 4: %s", n, r)
		}
	}

	write(t, filepath.Join(dir, "impl/src/main/resources/suffix.txt"), "edited")
	if r := e.jk(dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build after an edit in the library: %s", r)
	}
	start("Hello web, edited")

	if err := os.Remove(filepath.Join(dir, "impl/src/main/resources/META-INF/beans.xml")); err != nil {
		t.Fatal(err)
	}
	if r := e.jk(dir, "build", "-S"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "Quarkus does not see the CDI beans of impl:") {
		t.Errorf("jk build over a library Quarkus does not index does not name it: %s", r)
	}
}

// quarkusWorkspace writes the workspace of TestJavaQuarkusWorkspace in dir.
func quarkusWorkspace(t *testing.T, dir string) {
	t.Helper()
	quarkus := "\n[java.quarkus]\nversion = \"" + quarkusVersion + "\"\n"
	member := func(name, rest string) {
		writeAll(t, filepath.Join(dir, name, "jk.toml"), "name = \""+name+"\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n"+rest)
	}
	tests := "\n[java.test-dependencies]\nquarkus-junit = { group = \"io.quarkus\", name = \"quarkus-junit\" }\nrest-assured = { group = \"io.rest-assured\", name = \"rest-assured\" }\n"
	rest := "quarkus-rest = { group = \"io.quarkus\", name = \"quarkus-rest\" }\n"
	writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"shop\"\nversion = \"0.1.0\"\n\n[workspace]\nmembers = [\"api\", \"impl\", \"web\", \"admin\"]\n")
	member("api", "")
	member("impl", "\n[java.platform-dependencies]\nquarkus-bom = \"io.quarkus.platform:quarkus-bom:"+quarkusVersion+"\"\n\n[java.dependencies]\napi.workspace = true\nquarkus-arc = { group = \"io.quarkus\", name = \"quarkus-arc\" }\n")
	member("web", quarkus+"\n[java.dependencies]\nimpl.workspace = true\napi.workspace = true\n"+rest+tests)
	member("admin", quarkus+"\n[java.dependencies]\n"+rest+tests)
	writeAll(t, filepath.Join(dir, "api/src/main/java/demo/api/Greeter.java"), `package demo.api;

public interface Greeter {
    String greet(String name);
}
`)
	writeAll(t, filepath.Join(dir, "impl/src/main/java/demo/impl/PoliteGreeter.java"), `package demo.impl;

import demo.api.Greeter;
import jakarta.enterprise.context.ApplicationScoped;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.charset.StandardCharsets;
import org.eclipse.microprofile.config.inject.ConfigProperty;

@ApplicationScoped
public class PoliteGreeter implements Greeter {
    @ConfigProperty(name = "impl.word")
    String word;

    @Override
    public String greet(String name) {
        try (var in = PoliteGreeter.class.getResourceAsStream("/suffix.txt")) {
            return word + " " + name + ", " + new String(in.readAllBytes(), StandardCharsets.UTF_8);
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
    }
}
`)
	writeAll(t, filepath.Join(dir, "impl/src/main/resources/suffix.txt"), "from the library")
	writeAll(t, filepath.Join(dir, "impl/src/main/resources/META-INF/microprofile-config.properties"), "impl.word=Hello\n")
	writeAll(t, filepath.Join(dir, "impl/src/main/resources/META-INF/beans.xml"), "<beans/>\n")
	port := freeTCPPort(t)
	for app, says := range map[string]string{"web": "greeter.greet(\"web\")", "admin": "\"admin\""} {
		inject := ""
		if app == "web" {
			inject = "    @jakarta.inject.Inject\n    demo.api.Greeter greeter;\n\n"
		}
		writeAll(t, filepath.Join(dir, app, "src/main/java/demo", app, "HelloResource.java"), "package demo."+app+`;

import jakarta.ws.rs.GET;
import jakarta.ws.rs.Path;

@Path("/hello")
public class HelloResource {
`+inject+`    @GET
    public String hello() {
        return `+says+`;
    }
}
`)
		writeAll(t, filepath.Join(dir, app, "src/main/resources/application.properties"), fmt.Sprintf("quarkus.http.test-port=%d\n", port))
		for _, test := range []string{"FirstTest", "SecondTest"} {
			writeAll(t, filepath.Join(dir, app, "src/test/java/demo", app, test+".java"), "package demo."+app+`;

import static io.restassured.RestAssured.given;
import static org.hamcrest.Matchers.containsString;

import io.quarkus.test.junit.QuarkusTest;
import org.junit.jupiter.api.Test;

@QuarkusTest
class `+test+` {
    @Test
    void theEndpointAnswers() {
        given().port(`+fmt.Sprint(port)+`).when().get("/hello").then().statusCode(200).body(containsString("`+app+`"));
    }
}
`)
		}
	}
}

// TestJavaQuarkus3IsRefused: a project on Quarkus 3 is refused by its version and the supported
// line before anything is asked of a repository, whatever the verb; and jk import of a POM on it
// writes no [java.quarkus] table and says the same.
func TestJavaQuarkus3IsRefused(t *testing.T) {
	e := pluginEnv(t, "quarkus", nil)
	central := centralProxy(t, "")
	writeAll(t, filepath.Join(e.home, "config.toml"), "[repositories.public]\nurl = \""+central.srv.URL+"/\"\nmirror-of = [\"central\"]\nallow-insecure = true\n")
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"old\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.quarkus]\nversion = \"3.40.2.1\"\n\n[java.dependencies]\nquarkus-rest = { group = \"io.quarkus\", name = \"quarkus-rest\" }\n")
	writeAll(t, filepath.Join(dir, "src/main/java/demo/Hello.java"), "package demo;\n\nclass Hello {}\n")
	for _, verb := range []string{"lock", "build"} {
		r := e.jk(dir, verb)
		if out := r.stdout + r.stderr; r.code == 0 || !strings.Contains(out, `[java.quarkus].version = "3.40.2.1" is older than 4`) {
			t.Errorf("jk %s on Quarkus 3: %s", verb, r)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "jk-lock.toml")); err == nil {
		t.Error("a refused project was locked")
	}
	central.mu.Lock()
	asked := slices.Clone(central.asked)
	central.mu.Unlock()
	if len(asked) > 0 {
		t.Errorf("the repository was asked before the refusal: %v", asked)
	}

	pom := t.TempDir()
	writeAll(t, filepath.Join(pom, "pom.xml"), `<project>
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.example</groupId>
  <artifactId>old</artifactId>
  <version>1.0.0</version>
  <build><plugins><plugin>
    <groupId>io.quarkus.platform</groupId>
    <artifactId>quarkus-maven-plugin</artifactId>
    <version>3.40.2.1</version>
  </plugin></plugins></build>
</project>
`)
	r := e.jk(pom, "import")
	if out := r.stdout + r.stderr; !strings.Contains(out, "Quarkus 3.40.2.1") || !strings.Contains(out, "supports Quarkus 4 and later") {
		t.Errorf("jk import of a POM on Quarkus 3 does not say so: %s", r)
	}
	if b, _ := os.ReadFile(filepath.Join(pom, "jk.toml")); strings.Contains(string(b), "[java.quarkus]") {
		t.Errorf("jk import wrote a table the manifest refuses:\n%s", b)
	}
}

// The smallest project that shows Quarkus's conditional dependencies (JK-HFEDQ): a Java module
// naming quarkus-rest and quarkus-kotlin, no source. Each extension's runtime jar declares what
// joins when another artifact is in the closure (quarkus-rest brings quarkus-rest-kotlin beside
// quarkus-kotlin; quarkus-kotlin brings quarkus-vertx-kotlin beside quarkus-vertx), and jk lock
// follows them, as Quarkus's resolver does: each joins the lock, an edge of the extension that
// declares it, with what its POM brings. The pack's solve once had no rule, the lock lacked them,
// and the Kotlin Quarkus template failed to start ("not shipped, missing from jk-lock.toml").
func TestJavaQuarkusConditionalDependencies(t *testing.T) {
	if os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skip("Quarkus's platform and extensions come from Maven Central: JK_E2E_NETWORK=1")
	}
	e := quarkusEnv(t)
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "jk.toml"), `name = "conditional"
version = "0.1.0"

[java]
group = "com.example"
version = 25

[java.quarkus]
version = "`+quarkusVersion+`"

[java.dependencies]
quarkus-rest = { group = "io.quarkus", name = "quarkus-rest" }
quarkus-kotlin = { group = "io.quarkus", name = "quarkus-kotlin" }
`)
	if r := e.jk(dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	lock := read(t, filepath.Join(dir, "jk-lock.toml"))
	row := func(name string) string { return lockRow(lock, "[[pack.java.artifact]]", `name = "`+name+`:jar:"`) }
	for _, c := range []struct{ name, declarer, by string }{
		{"io.quarkus:quarkus-rest-kotlin", "io.quarkus:quarkus-rest", `"io.quarkus:quarkus-rest when io.quarkus:quarkus-kotlin"`},
		{"io.quarkus:quarkus-vertx-kotlin", "io.quarkus:quarkus-kotlin", `"io.quarkus:quarkus-kotlin when io.quarkus:quarkus-vertx"`},
	} {
		got := row(c.name)
		if got == "" {
			t.Errorf("jk-lock.toml holds no %s: its conditional dependency was not followed\n%s", c.name, lock)
			continue
		}
		if !strings.Contains(got, c.by) {
			t.Errorf("%s's row does not say it was added by %s:\n%s", c.name, c.by, got)
		}
		if !strings.Contains(row(c.declarer), `"`+c.name+`:jar:@`) {
			t.Errorf("%s's row has no edge onto %s, so no classpath walk reaches it:\n%s", c.declarer, c.name, row(c.declarer))
		}
	}
}

// Quarkus behind a repository that needs a login: Maven Central reached only through a mirror (a
// mirror-of table in the user's configuration) that answers 401 to a request without the fake
// login the private home's credential store holds for it, and passes the others on to Central
// (Google's mirror of it first).
// jkd's own downloads and Quarkus's resolver (its lock closure and augmentation: the requests that
// are not Go's) both reach it with the login, the build passes, and the login appears in nothing jk
// printed, nothing under the jk home but the credential store, and nothing in the project.
func TestJavaQuarkusRepositoryLogin(t *testing.T) {
	if os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skip("Quarkus's platform, bootstrap and extensions come from Maven Central: JK_E2E_NETWORK=1")
	}
	const user, secret = "ci-fake", "fake-mirror-pw-58c2e1"
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+secret))
	var mu sync.Mutex
	counts := map[string]int{} // "<go|other> <authorized|refused>"
	client := &http.Client{Timeout: 2 * time.Minute}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		who := "other"
		if strings.HasPrefix(r.UserAgent(), "Go-http-client") {
			who = "go"
		}
		ok := r.Header.Get("Authorization") == want
		mu.Lock()
		counts[who+" "+map[bool]string{true: "authorized", false: "refused"}[ok]]++
		mu.Unlock()
		if !ok {
			w.Header().Set("WWW-Authenticate", `Basic realm="corp"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		resp := fromCentral(r.Context(), client, r.Method, strings.TrimPrefix(r.URL.Path, "/m2/"))
		if resp == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer srv.Close()
	e := pluginEnv(t, "quarkus", nil)
	writeAll(t, filepath.Join(e.home, "config.toml"), "[repositories.corp]\nurl = \""+srv.URL+"/m2\"\nmirror-of = [\"central\"]\nallow-insecure = true\n")
	host := strings.ReplaceAll(strings.TrimPrefix(srv.URL, "http://"), ":", "_")
	if err := os.MkdirAll(filepath.Join(e.home, "creds", "host"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.home, "creds", "host", host), []byte("basic "+srv.URL+"\n"+user+"\n"+secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "jk.toml"), `name = "hello-quarkus"
version = "0.1.0"

[java]
group = "com.example"
version = 25

[java.quarkus]
version = "`+quarkusVersion+`"

[java.dependencies]
quarkus-rest = { group = "io.quarkus", name = "quarkus-rest" }
`)
	writeAll(t, filepath.Join(dir, "src/main/java/demo/HelloResource.java"), `package demo;

import jakarta.ws.rs.GET;
import jakarta.ws.rs.Path;

@Path("/hello")
public class HelloResource {
    @GET
    public String hello() {
        return "hello from jk";
    }
}
`)
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "build", "-S")
	mu.Lock()
	seen := fmt.Sprint(counts)
	mu.Unlock()
	if r.code != 0 {
		t.Fatalf("jk build behind a mirror that needs a login (requests %s):\n%s", seen, r)
	}
	if st := stepStatuses(t, r.stdout); st[". hello-quarkus:java:plugin:quarkus-augment"] != "succeeded" {
		t.Fatalf("Quarkus's augmentation did not run: %v", st)
	}
	t.Logf("mirror requests: %s", seen)
	mu.Lock()
	other, refused := counts["other authorized"], counts["other refused"]
	mu.Unlock()
	if other == 0 {
		t.Errorf("Quarkus's resolver asked the mirror nothing with the login (requests %s)", seen)
	}
	// Maven's resolver authenticates on a challenge: a first request on a connection may go without
	// the login and is answered 401, then sent again with it. Every file it needed came, or the
	// build above would have failed.
	if refused > 0 {
		t.Logf("Quarkus's resolver was challenged %d times before it sent the login", refused)
	}
	if strings.Contains(r.stdout+r.stderr, secret) {
		t.Error("the build's output or event stream holds the login")
	}
	e.stopDaemon()
	noSecretUnder(t, secret, e.home, filepath.Join(e.home, "creds"))
	noSecretUnder(t, secret, dir, "")
}

// fromCentral is the answer to a request for path of Maven Central: Google's mirror of it first
// (Central rate-limits shared addresses), Central for what that lacks; nil when neither has it.
// With JK_E2E_CENTRAL_CACHE=<dir> a file fetched once is served from there.
func fromCentral(ctx context.Context, client *http.Client, method, path string) *http.Response {
	cache := os.Getenv("JK_E2E_CENTRAL_CACHE")
	if cache == "" || method != http.MethodGet || !filepath.IsLocal(filepath.FromSlash(path)) {
		return askCentral(ctx, client, method, path)
	}
	kept := filepath.Join(cache, filepath.FromSlash(path))
	if b, err := os.ReadFile(kept); err == nil {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(b))}
	}
	resp := askCentral(ctx, client, method, path)
	if resp == nil || resp.StatusCode != http.StatusOK {
		return resp
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil
	}
	// Written beside and renamed: tests that run at once share the folder.
	if os.MkdirAll(filepath.Dir(kept), 0o755) == nil {
		if f, err := os.CreateTemp(filepath.Dir(kept), ".part-*"); err == nil {
			_, werr := f.Write(b)
			if cerr := f.Close(); werr != nil || cerr != nil || os.Rename(f.Name(), kept) != nil {
				_ = os.Remove(f.Name())
			}
		}
	}
	resp.Body = io.NopCloser(bytes.NewReader(b))
	return resp
}

func askCentral(ctx context.Context, client *http.Client, method, path string) *http.Response {
	var resp *http.Response
	for _, base := range []string{"https://maven-central.storage-download.googleapis.com/maven2/", "https://repo.maven.apache.org/maven2/"} {
		// A busy mirror's 429 or 5xx is waited out a little, at most three times.
		for try := 0; try < 4; try++ {
			up, err := http.NewRequestWithContext(ctx, method, base+path, nil)
			if err != nil {
				break
			}
			if resp, err = client.Do(up); err != nil {
				resp = nil
			} else if resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode < 500 {
				break
			} else {
				resp.Body.Close()
				resp = nil
			}
			time.Sleep(time.Duration(500*(try+1)) * time.Millisecond)
		}
		if resp != nil && resp.StatusCode != http.StatusNotFound {
			break
		}
		if resp != nil {
			resp.Body.Close()
			resp = nil
		}
	}
	return resp
}
