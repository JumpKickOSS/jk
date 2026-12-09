package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A .java file under a resource folder is a fixture no build compiles: the pack names its
// members' source roots (member/read's sourceRoots), so after a build that compiled the tests the
// graph's answer is complete, names the fixture as read by a parser only, and starts no
// background compile that could never make it exact. Its name-matched call is shown, not counted.
func TestJavaResourceSourcesNoBuildCompiles(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javaapp")
	if err := os.MkdirAll(filepath.Join(dir, "src/test/resources/fixtures"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "src/test/resources/fixtures/Fixture.java"),
		"package fixtures;\n\nclass Fixture {\n    String use() { return new com.example.Greeter().greet(\"x\"); }\n}\n")
	if r := firstJavaBuild(t, e, dir, "test"); r.code != 0 {
		t.Fatalf("jk test: %s", r)
	}
	r := e.jk(dir, "code", "usages", "Greeter.greet", "-v") // -v: the completeness line
	if r.code != 0 {
		t.Fatalf("jk code usages: %s", r)
	}
	for _, want := range []string{"Complete:", "GreeterTest", "1 file no build compiles", "src/test/resources/fixtures/Fixture.java"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("usages Greeter.greet does not say %q:\n%s", want, r.stdout)
		}
	}
	if strings.Contains(r.stdout, "background") {
		t.Errorf("the answer promises a background compile:\n%s", r.stdout)
	}
}
