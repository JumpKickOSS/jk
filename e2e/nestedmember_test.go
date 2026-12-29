package e2e

import (
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/fstamp"
	"time"
)

// TestJavaMemberInsideAMember: a member's folder inside another member is no suite, source or resource
// of the outer one, though only the workspace root lists the two; nor is a folder that a jk.toml, put
// there later, makes a project of its own.
func TestJavaMemberInsideAMember(t *testing.T) {
	e := javaEnv(t)
	dir := t.TempDir()
	write := func(rel, body string) { writeFile(t, filepath.Join(dir, rel), body) }
	member := func(rel, name string) {
		write(rel+"/jk.toml", "name = \""+name+"\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n")
	}
	write("jk.toml", "name = \"ws\"\nversion = \"1.0.0\"\n\n[workspace]\n"+
		"members = [\"shop\", \"shop/core\", \"shop/test\", \"shop/src/inner\"]\n\n[java]\ngroup = \"com.example\"\nversion = 25\n")
	member("shop", "shop")
	write("shop/src/Shop.java", "/** Shop. */\npublic final class Shop {\n    private Shop() {}\n}\n")
	for _, name := range []string{"core", "test", "src/inner"} {
		member("shop/"+name, "m-"+filepath.Base(name))
		// The same class in each: two of them in one compile are refused.
		write("shop/"+name+"/src/Same.java", "/** Same. */\npublic final class Same {\n    private Same() {}\n}\n")
	}
	if r := firstJavaBuild(t, e, dir, "test", "-A"); r.code != 0 {
		t.Fatalf("members inside a member: %s", r)
	}
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}

	write("shop/side/src/Broken.java", "class Broken {\n")
	if r := e.jk(dir, "test", "-A"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "Broken.java") {
		t.Fatalf("a folder of tests is a suite: %s", r)
	}
	time.Sleep(fstamp.DefaultRacyWindow + 200*time.Millisecond)
	member("shop/side", "side")
	if r := e.jk(dir, "test", "-A"); r.code != 0 {
		t.Errorf("a folder with a jk.toml of its own is no suite: %s", r)
	}
}
