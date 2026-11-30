package manifest

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
)

func TestRewriteGuards(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"old release", `extends = ["cc.jumpkick.guards:library:0.50.2"]`, `extends = ["cc.jumpkick.guards:library:` + PackVersion + `"]`},
		{"two packs, one quote style each", `extends = ["cc.jumpkick.guards:spring:0.50.2", 'cc.jumpkick.guards:monorepo:0.20.0']`,
			`extends = ["cc.jumpkick.guards:spring:` + PackVersion + `", 'cc.jumpkick.guards:monorepo:` + PackVersion + `']`},
		{"snapshot", `extends = ["cc.jumpkick.guards:android:0.61.0-SNAPSHOT"]`, `extends = ["cc.jumpkick.guards:android:` + PackVersion + `"]`},
		{"already the pack's", `extends = ["cc.jumpkick.guards:library:` + PackVersion + `"]`, `extends = ["cc.jumpkick.guards:library:` + PackVersion + `"]`},
		{"not a starter pack", `extends = ["cc.jumpkick.guards:house:1.0", "com.acme:rules:2"]`, `extends = ["cc.jumpkick.guards:house:1.0", "com.acme:rules:2"]`},
		{"a comment's placeholder", `#   extends = ["cc.jumpkick.guards:library:<jk version>"]`, `#   extends = ["cc.jumpkick.guards:library:<jk version>"]`},
		{"mismatched quotes", `x = "cc.jumpkick.guards:library:1'`, `x = "cc.jumpkick.guards:library:1'`},
	} {
		if got := string(RewriteGuards([]byte(tc.in))); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestRewriteWorkspaceMovesStarterPins(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "jk.toml"), []byte("name = \"app\"\n\n[java]\nversion = 25\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rules := filepath.Join(dir, GuardsFile)
	if err := os.WriteFile(rules, []byte("[guards]\nextends = [\"cc.jumpkick.guards:library:0.50.2\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	changed, err := RewriteWorkspace(dir, false)
	if err != nil || !slices.Equal(changed, []string{rules}) {
		t.Fatalf("check: %v %v", changed, err)
	}
	if b, _ := os.ReadFile(rules); string(b) != "[guards]\nextends = [\"cc.jumpkick.guards:library:0.50.2\"]\n" {
		t.Errorf("a check wrote the rules file: %s", b)
	}
	if changed, err := RewriteWorkspace(dir, true); err != nil || len(changed) != 1 {
		t.Fatalf("rewrite: %v %v", changed, err)
	}
	if b, _ := os.ReadFile(rules); string(b) != "[guards]\nextends = [\"cc.jumpkick.guards:library:"+PackVersion+"\"]\n" {
		t.Errorf("rules file after the rewrite: %s", b)
	}
	if changed, err := RewriteWorkspace(dir, true); err != nil || len(changed) != 0 {
		t.Errorf("a second rewrite changed %v (%v)", changed, err)
	}
}

// The pack's version and its starter packs as the Java side has them: PackHostMain.VERSION, and
// the directories under packs/java/guards.
func TestStarterPacksAreThePacks(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "jvm", "server", "pack-host", "src", "main", "java", "cc", "jumpkick", "pack", "PackHostMain.java"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`static final String VERSION = "([^"]+)";`).FindSubmatch(src)
	if m == nil || string(m[1]) != PackVersion {
		t.Errorf("PackHostMain.VERSION is %q, PackVersion %q", m, PackVersion)
	}
	entries, err := os.ReadDir(filepath.Join("..", "guards"))
	if err != nil {
		t.Fatal(err)
	}
	var dirs []string
	for _, e := range entries {
		if _, err := os.Stat(filepath.Join("..", "guards", e.Name(), GuardsFile)); e.IsDir() && err == nil {
			dirs = append(dirs, e.Name())
		}
	}
	if !slices.Equal(dirs, StarterPacks) {
		t.Errorf("packs/java/guards holds %v, StarterPacks is %v", dirs, StarterPacks)
	}
}
