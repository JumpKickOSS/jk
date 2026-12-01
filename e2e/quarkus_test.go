package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
