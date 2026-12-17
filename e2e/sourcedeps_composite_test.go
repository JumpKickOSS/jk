package e2e

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestJavaCompositeBuild: a project includes another workspace ([java.includes]); a dependency on
// one of its members' published coordinates builds that member from source instead (its tests
// never run), says so when the version written differs from the member's, and locks the member in
// a section of its own, with no row for the published artifact. A path to no directory is refused.
func TestJavaCompositeBuild(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	plat, app := filepath.Join(root, "platform"), filepath.Join(root, "app")
	writeAll(t, filepath.Join(plat, "jk.toml"), "name = \"platform\"\nversion = \"1.1.0\"\n\n[workspace]\nmembers = [\"lib\"]\n")
	sourceLib(t, filepath.Join(plat, "lib"), "1.1.0", "source")
	sourceApp(t, app, `"0"`)
	manifest := func(includes string) {
		writeAll(t, filepath.Join(app, "jk.toml"), "name = \"app\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n"+
			"[java.includes]\nplatform = \""+includes+"\"\n\n[java.dependencies]\nlib = \"com.example.lib:lib:1.0.0\"\n\n[java.test-dependencies]\njunit-jupiter = \"6.1.3\"\n")
	}
	manifest("../platform")

	r := e.jk(app, "test")
	if r.code != 0 {
		t.Fatalf("jk test with an included workspace: %s", r)
	}
	if out := r.stdout + r.stderr; !strings.Contains(out, "com.example.lib:lib 1.0.0 is built from source by @platform/lib, which is version 1.1.0") {
		t.Errorf("the version written and the source's are not stated:\n%s", out)
	}
	lock := read(t, filepath.Join(app, "jk-lock.toml"))
	if strings.Contains(lock, `"com.example.lib:lib:jar:"`) {
		t.Errorf("the lock pins the published lib the included workspace serves:\n%s", lock)
	}
	if !strings.Contains(lockSection(t, lock, "@platform/lib"), "commons-lang3") {
		t.Errorf("the lock has no section of @platform/lib's own:\n%s", lock)
	}

	manifest("../nowhere")
	if r = e.jk(app, "build"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "is no directory (an include is another jk workspace's directory") {
		t.Fatalf("jk build with an include of no directory: %s", r)
	}
}
