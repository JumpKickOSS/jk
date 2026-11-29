package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A harness's verbs are listed only in a project of that harness, under its product's heading;
// elsewhere help lists the neutral verbs alone, and a harness verb no installed pack declares is
// never listed. Unlisted, a verb still parses (it is not an unknown command).
func TestHelpListsHarnessVerbsInTheirProjectOnly(t *testing.T) {
	packs := t.TempDir()
	if err := os.MkdirAll(filepath.Join(packs, "lang"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(p, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(packs, "lang", "pack.json"), `{"pack": "lang", "product": "JumpKick Lang", "verbs": ["install", "add", "native"]}`)
	root := t.TempDir()
	plain := filepath.Join(root, "plain")
	write(filepath.Join(plain, "go.mod"), "module x\n")
	langProj := filepath.Join(root, "ws")
	write(filepath.Join(langProj, "jk.toml"), "name = \"ws\"\n\n[workspace]\nmembers = [\"app\"]\n\n[workspace.lang]\nx = 1\n")
	member := filepath.Join(langProj, "app")
	write(filepath.Join(member, "jk.toml"), "name = \"app\"\n")
	byPack := filepath.Join(root, "bypack")
	write(filepath.Join(byPack, "jk.toml"), "name = \"b\"\npack = \"lang\"\n")

	help := func(dir string) string {
		h := newHarness(t, nil)
		h.c.environ = func() []string { return []string{"JK_PACKS=" + packs} }
		h.c.getwd = func() (string, error) { return dir, nil }
		if code := h.run("--help"); code != 0 {
			t.Fatalf("--help in %s: %d", dir, code)
		}
		return h.out.String()
	}
	listed := func(out, verb string) bool { return strings.Contains(out, "\n  "+verb+" ") }

	out := help(plain)
	if !strings.HasPrefix(out, "JumpKick - the workbench for coding agents") {
		t.Errorf("tagline: %.80q", out)
	}
	for _, v := range []string{"install", "add", "native", "publish", "deps"} {
		if listed(out, v) {
			t.Errorf("%s is listed outside a lang project", v)
		}
	}
	for _, v := range []string{"build", "test", "code", "agents", "mcp"} {
		if !listed(out, v) {
			t.Errorf("neutral verb %s is not listed", v)
		}
	}
	if strings.Contains(out, "JumpKick Lang commands:") {
		t.Errorf("a product heading outside its project")
	}
	for _, dir := range []string{langProj, member, byPack} {
		out := help(dir)
		head := strings.Index(out, "JumpKick Lang commands:\n")
		if head < 0 {
			t.Fatalf("%s: no product heading:\n%s", dir, out)
		}
		section := out[head:]
		section = section[:strings.Index(section, "\n\n")]
		for _, v := range []string{"install", "add", "native"} {
			if !listed(section, v) {
				t.Errorf("%s: %s is not under the product heading:\n%s", dir, v, section)
			}
		}
		if listed(out, "publish") {
			t.Errorf("%s: publish is listed, which no pack declares", dir)
		}
		if strings.Count(out, "\n  install ") != 1 {
			t.Errorf("%s: install listed twice", dir)
		}
	}
	// Unlisted is not unknown: the verb still parses outside its project.
	h := newHarness(t, nil)
	h.c.environ = func() []string { return []string{"JK_PACKS=" + packs} }
	h.c.getwd = func() (string, error) { return plain, nil }
	h.run("install", "--help")
	if !strings.Contains(h.out.String(), "Usage: jk install") {
		t.Errorf("install --help outside its project: %q %q", h.out.String(), h.err.String())
	}
}
