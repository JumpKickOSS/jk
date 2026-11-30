package e2e

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestJavaGuardWholeWorkspace: a workspace rule sees every member, a Java member reaching a Node
// front end included (JK-RM3D1). jkd plans the front end first and then the Java members in one
// call, so the guard is planned once over all of them; the front end is a module of the guard's
// model (its manifest and edges), as under jk's engine. A layer naming each member is populated,
// and an edge the rule forbids (app to web) bites. jk test -g runs the front end's tests and the
// guard lanes, the node pack saying it has none of its own.
func TestJavaGuardWholeWorkspace(t *testing.T) {
	for _, tool := range []string{"node", "npm"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s on PATH: the node pack discovers Node there (it would download one otherwise)", tool)
		}
	}
	e := javaEnv(t)
	log := filepath.Join(t.TempDir(), "builds.log")
	e.vars = append(e.vars, "JK_E2E_NODE_LOG="+log)
	dir := nodeShop(t, log)
	writeFile(t, filepath.Join(dir, "jk.toml"), "name = \"shop\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[workspace]\nmembers = [\"web\", \"lib\", \"app\"]\n")
	writeFile(t, filepath.Join(dir, "lib/jk.toml"), "name = \"lib\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n")
	writeFile(t, filepath.Join(dir, "lib/src/main/java/lib/Lib.java"), "package lib;\n\n/** A leaf. */\npublic final class Lib {\n    private Lib() {}\n}\n")
	writeFile(t, filepath.Join(dir, "app/jk.toml"), `name = "app"

[java]
group = "com.example"
version = 25

[java.dependencies]
web = { workspace = true }
lib = { workspace = true }

[java.application]
main = "app.Main"
`)
	rules := func(appMay string) string {
		return `[guards.module-layers]
kind   = "layers"
layers = { lib = "lib", app = "app", web = "web" }
access = { app = [` + appMay + `], lib = [], web = [] }
edges  = "manifest"
closed = true
why    = "the module graph is the architecture"
`
	}
	writeFile(t, filepath.Join(dir, "jk-guards.toml"), rules(`"lib", "web"`))
	if r := firstJavaBuild(t, e, dir, "build"); r.code != 0 {
		t.Fatalf("jk build: %s", r)
	}
	r := e.jk(dir, "guard")
	out := r.stdout + r.stderr
	if r.code != 0 || strings.Contains(out, "with no member") || strings.Contains(out, "sees part of the workspace") {
		t.Fatalf("jk guard over the whole workspace: %s", r)
	}
	if strings.Count(out, "guards:") != 1 || !strings.Contains(out, "over 3 members") {
		t.Errorf("want one guard over three members (lib, app and the front end): %s", r)
	}
	// jk test -g: the front end's tests (the default tier's) and the guard lanes, one job (JK-VV62Q).
	r = e.jk(dir, "-O", "jsonl", "test", "-g", "--rerun")
	if r.code != 0 || !strings.Contains(r.stdout, "the page greets") || !strings.Contains(r.stdout, "no guard lane") ||
		!strings.Contains(r.stdout, "over 3 members") {
		t.Fatalf("jk test -g over a workspace with a front end: exit %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	writeFile(t, filepath.Join(dir, "jk-guards.toml"), rules(`"lib"`))
	r = e.jk(dir, "-O", "jsonl", "guard")
	if r.code == 0 || !strings.Contains(r.stdout, "module:app -> web") {
		t.Fatalf("jk guard with app forbidden the front end: exit %d\n%s%s", r.code, r.stdout, r.stderr)
	}
}
