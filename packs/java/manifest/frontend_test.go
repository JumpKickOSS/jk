package manifest

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func put(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRewriteFrontEnd(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"a resource module's node = 24",
			"# The SPA.\nname = \"web\"\nnode = 24\n",
			"# The SPA.\npack = \"node\"\nname = \"web\"\n\n[node]\nversion = 24\n"},
		{"JVM keys stay the Java pack's; [node] stays the node pack's",
			"name = \"angular\"\ngroup = \"com.example\"\n\n[node]\nversion = 24\nout = \"dist/x\"\n\n[image]\nkind = \"static\"\n",
			"pack = \"node\"\nname = \"angular\"\n\n[java]\ngroup = \"com.example\"\n\n[node]\nversion = 24\nout = \"dist/x\"\n\n[java.image]\nkind = \"static\"\n"},
		{"already rewritten", "pack = \"node\"\nname = \"web\"\n\n[node]\nversion = 24\n", "pack = \"node\"\nname = \"web\"\n\n[node]\nversion = 24\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := RewriteFrontEnd([]byte(c.in))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != c.want {
				t.Fatalf("got\n%s\nwant\n%s", got, c.want)
			}
		})
	}
}

func TestFrontEndModule(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		want  bool
	}{
		{"package.json, node, no JVM sources", map[string]string{"jk.toml": "node = 24\n", "package.json": "{}", "src/main.ts": ""}, true},
		{"JVM sources", map[string]string{"jk.toml": "node = 24\n", "package.json": "{}", "src/main/java/A.java": ""}, false},
		{"a Kotlin file below src", map[string]string{"jk.toml": "node = 24\n", "package.json": "{}", "src/x/A.kt": ""}, false},
		{"no node key", map[string]string{"jk.toml": "name = \"x\"\n", "package.json": "{}"}, false},
		{"no package.json", map[string]string{"jk.toml": "node = 24\n"}, false},
		{"a workspace root", map[string]string{"jk.toml": "node = 24\n[workspace]\nmodules = [\"a\"]\n", "package.json": "{}"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			put(t, dir, c.files)
			src, _ := os.ReadFile(filepath.Join(dir, "jk.toml"))
			if got := FrontEndModule(dir, src); got != c.want {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}
}

// TestRewriteWorkspaceFrontEnds is the two shapes of jk-examples' 03-fullstack: a resource
// module a JVM member depends on (vite-react), and a front end beside a JVM module's sources
// (vite-sidecar), which is split off as a member of its own.
func TestRewriteWorkspaceFrontEnds(t *testing.T) {
	t.Run("resource module", func(t *testing.T) {
		dir := t.TempDir()
		put(t, dir, map[string]string{
			"jk.toml":                  "group = \"com.example\"\nname = \"vr\"\njava = 25\n\n[workspace]\nmodules = [\"web\", \"app\"]\n",
			"web/jk.toml":              "name = \"web\"\nnode = 24\n",
			"web/package.json":         "{}",
			"app/jk.toml":              "name = \"app\"\n\n[dependencies]\nweb = { workspace = true }\n",
			"app/src/main/java/A.java": "",
		})
		if _, err := RewriteWorkspace(dir, true); err != nil {
			t.Fatal(err)
		}
		web, _ := os.ReadFile(filepath.Join(dir, "web", "jk.toml"))
		if string(web) != "pack = \"node\"\nname = \"web\"\n\n[node]\nversion = 24\n" {
			t.Fatalf("web/jk.toml:\n%s", web)
		}
		app, _ := os.ReadFile(filepath.Join(dir, "app", "jk.toml"))
		if !strings.Contains(string(app), "[java.dependencies]") {
			t.Fatalf("app/jk.toml:\n%s", app)
		}
	})
	t.Run("side by side", func(t *testing.T) {
		dir := t.TempDir()
		put(t, dir, map[string]string{
			"jk.toml":                   "name = \"vs\"\njava = 25\n\n[node]\nversion = 24\ndir = \"web\"\n",
			"src/main/java/demo/A.java": "",
			"web/package.json":          "{}",
		})
		changed, err := RewriteWorkspace(dir, false)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{filepath.Join(dir, "web", "jk.toml"), filepath.Join(dir, "jk.toml")}
		if !slices.Equal(changed, want) {
			t.Fatalf("changed %v, want %v", changed, want)
		}
		if _, err := os.Stat(filepath.Join(dir, "web", "jk.toml")); err == nil {
			t.Fatal("a check wrote a file")
		}
		if _, err := RewriteWorkspace(dir, true); err != nil {
			t.Fatal(err)
		}
		root, _ := os.ReadFile(filepath.Join(dir, "jk.toml"))
		for _, want := range []string{"[java.node]\nversion = 24\ndir = \"web\"\n", "[workspace]\nmembers = [\".\", \"web\"]\n"} {
			if !strings.Contains(string(root), want) {
				t.Fatalf("jk.toml lacks %q:\n%s", want, root)
			}
		}
		web, _ := os.ReadFile(filepath.Join(dir, "web", "jk.toml"))
		if !strings.Contains(string(web), "name = \"web\"\npack = \"node\"\n\n[node]\nversion = 24\n") {
			t.Fatalf("web/jk.toml:\n%s", web)
		}
		// Rewriting again changes nothing.
		if again, err := RewriteWorkspace(dir, false); err != nil || len(again) != 0 {
			t.Fatalf("second rewrite: %v %v", again, err)
		}
	})
}
