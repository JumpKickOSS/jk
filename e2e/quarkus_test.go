package e2e

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// A Quarkus application with one REST endpoint and one @QuarkusTest, built and tested through jkd
// (docs/user/java/README.md, [java.quarkus]): jk build compiles, runs Quarkus's augmentation
// (quarkus-augment) and lays out the fast-jar tree, target/quarkus-app/quarkus-run.jar and its
// lib/; jk test boots the application in one test JVM from the serialized model the
// quarkus-test-model step writes, and the endpoint answers; a second build replays the
// augmentation. The platform and the extensions' closure come from Maven Central:
// JK_E2E_NETWORK=1.
func TestJavaQuarkus(t *testing.T) {
	if os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skip("Quarkus's platform, bootstrap and extensions come from Maven Central: JK_E2E_NETWORK=1")
	}
	e := pluginEnv(t, "quarkus", nil)
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "jk.toml"), `name = "hello-quarkus"
version = "0.1.0"

[java]
group = "com.example"
version = 25

[java.quarkus]
version = "3.40.1.1"

[java.dependencies]
quarkus-rest = { group = "io.quarkus", name = "quarkus-rest" }

[java.test-dependencies]
quarkus-junit5 = { group = "io.quarkus", name = "quarkus-junit5" }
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
	e := pluginEnv(t, "quarkus", nil)
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "jk.toml"), `name = "conditional"
version = "0.1.0"

[java]
group = "com.example"
version = 25

[java.quarkus]
version = "3.40.1.1"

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
version = "3.40.1.1"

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
func fromCentral(ctx context.Context, client *http.Client, method, path string) *http.Response {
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
