package treekey

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestNamesJunction: a junction is a link with its target: pointing it elsewhere moves the
// digest, and NamesList spells it as one.
func TestNamesJunction(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"a", "b", "m"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	junction := func(target string) {
		t.Helper()
		link := filepath.Join(root, "m", "j")
		_ = os.Remove(link)
		if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, filepath.Join(root, target)).CombinedOutput(); err != nil {
			t.Skipf("mklink /J: %v: %s", err, out)
		}
	}
	junction("a")
	m := filepath.Join(root, "m")
	before, err := Names(m, "j", nil)
	if err != nil {
		t.Fatal(err)
	}
	list, err := NamesList(m, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || !strings.HasPrefix(list[0], "j\x00link:") || !strings.HasSuffix(list[0], "/a") {
		t.Errorf("the junction listed as %q", list)
	}
	junction("b")
	after, err := Names(m, "j", nil)
	if err != nil {
		t.Fatal(err)
	}
	if after == before {
		t.Error("pointing the junction elsewhere did not move the digest")
	}
}
