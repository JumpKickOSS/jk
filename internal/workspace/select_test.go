package workspace

import (
	"reflect"
	"strings"
	"testing"
)

func TestExpandSpec(t *testing.T) {
	cases := map[string][]string{
		"{api,worker}":            {"api", "worker"},
		"a,b":                     {"a", "b"},
		"libs/{core,util}":        {"libs/core", "libs/util"},
		" a , {b, c}/x ":          {"a", "b/x", "c/x"},
		"{a,b}-{1,2}":             {"a-1", "a-2", "b-1", "b-2"},
		"x/{a,{b,c}}":             {"x/a", "x/b", "x/c"},
		"{unclosed":               {"{unclosed"},
		"":                        nil,
		"plugins/{kotlin,scala},": {"plugins/kotlin", "plugins/scala"},
	}
	for in, want := range cases {
		if got := ExpandSpec(in); !reflect.DeepEqual(got, want) {
			t.Errorf("ExpandSpec(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalizeToken(t *testing.T) {
	for in, want := range map[string]string{
		":jk-engine":     "jk-engine",
		":server:engine": "server/engine",
		"server/engine":  "server/engine",
		`server\engine\`: "server/engine",
		"./libs/core/":   "libs/core",
		".":              ".",
	} {
		if got := NormalizeToken(in); got != want {
			t.Errorf("NormalizeToken(%q) = %q, want %q", in, got, want)
		}
	}
}

// selectionWorkspace is ModuleSelectionTest's tree: members named after their paths, plus
// jk-prefixed names under a workspace named jk.
func selectionWorkspace(t *testing.T, named map[string]string, order []string) *Workspace {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{}
	var quoted []string
	for _, p := range order {
		quoted = append(quoted, `"`+p+`"`)
		files[p+"/jk.toml"] = "name = \"" + named[p] + "\"\n[java]\nversion = 25\n"
	}
	files["jk.toml"] = "name = \"jk\"\n[java]\nversion = 25\n[workspace]\nmembers = [" + strings.Join(quoted, ", ") + "]\n"
	writeTree(t, root, files)
	return load(t, root)
}

func TestSelect(t *testing.T) {
	plain := func(t *testing.T, paths ...string) *Workspace {
		named := map[string]string{}
		for _, p := range paths {
			named[p] = strings.ReplaceAll(p, "/", "-")
		}
		return selectionWorkspace(t, named, paths)
	}
	t.Run("literal and glob", func(t *testing.T) {
		w := plain(t, "api", "worker", "libs/core", "libs/util")
		check(t, w, "api,worker", "api", "worker")
		check(t, w, "libs/*", "libs/core", "libs/util")
		check(t, w, "{api,worker}", "api", "worker")
		check(t, w, "LIBS/CORE", "libs/core")
		check(t, w, "libs-c?re", "libs/core")
	})
	t.Run("unknown fails clearly with deterministic labels", func(t *testing.T) {
		w := selectionWorkspace(t, map[string]string{"server/engine": "jk-engine"}, []string{"server/engine"})
		for range 5 {
			_, err := w.Select("nope")
			if err == nil || err.Error() != "no member matched `nope` (known: server/engine (jk-engine))" {
				t.Fatalf("got %v", err)
			}
		}
	})
	t.Run("names and colon paths", func(t *testing.T) {
		w := selectionWorkspace(t, map[string]string{
			"server/engine":           "jk-engine",
			"shared/client-io":        "jk-client-io",
			"plugins/kotlin-compiler": "jk-kotlin-compiler",
		}, []string{"server/engine", "shared/client-io", "plugins/kotlin-compiler"})
		check(t, w, ":jk-engine", "server/engine")
		check(t, w, "jk-engine", "server/engine")
		check(t, w, ":engine", "server/engine")
		check(t, w, ":server:engine", "server/engine")
		check(t, w, ":jk-engine,:jk-client-io", "server/engine", "shared/client-io")
		check(t, w, ":kotlin-compiler", "plugins/kotlin-compiler")
		check(t, w, ":plugins:*", "plugins/kotlin-compiler")
	})
	t.Run("an ambiguous literal fails instead of fanning out", func(t *testing.T) {
		w := plain(t, "clients/cli", "tools/cli")
		_, err := w.Select("cli")
		if err == nil || err.Error() != "`cli` is ambiguous: clients/cli, tools/cli; use the full path" {
			t.Fatalf("got %v", err)
		}
		check(t, w, "clients/cli", "clients/cli")
		check(t, w, "*/cli", "clients/cli", "tools/cli")
	})
	t.Run("a single project answers to dot, its name and its directory", func(t *testing.T) {
		root := t.TempDir()
		writeTree(t, root, map[string]string{"jk.toml": "name = \"solo\"\n[java]\nversion = 25\n"})
		w := load(t, root)
		check(t, w, ".", ".")
		check(t, w, "solo", ".")
		check(t, w, ":solo", ".")
	})
	t.Run("empty", func(t *testing.T) {
		w := plain(t, "api")
		if _, err := w.Select(" "); err == nil || err.Error() != "--members is empty" {
			t.Fatalf("got %v", err)
		}
	})
}

func check(t *testing.T, w *Workspace, spec string, want ...string) {
	t.Helper()
	got, err := w.Select(spec)
	if err != nil {
		t.Fatalf("Select(%q): %v", spec, err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Select(%q) = %v, want %v", spec, got, want)
	}
}

func TestSelectClosure(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"jk.toml":          "name = \"ws\"\n[workspace]\nmembers = [\"app\", \"lib\", \"web\", \"tool\"]\n",
		"app/go.mod":       "module app\n",
		"app/jk.toml":      "name = \"app\"\n[uses]\nlib = \"archive\"\nweb = \"assets\"\n",
		"lib/go.mod":       "module lib\n",
		"web/package.json": "{}",
		"web/jk.toml":      "name = \"web\"\n[uses]\nlib = \"wasm\"\n",
		"tool/go.mod":      "module tool\n",
	})
	w := load(t, root)
	sel, err := w.Select("app")
	if err != nil {
		t.Fatal(err)
	}
	if got := w.Graph().Closure(sel); !reflect.DeepEqual(got, []string{"lib", "web", "app"}) {
		t.Fatalf("closure %v", got)
	}
	if got := w.Graph().Dependents([]string{"lib"}); !reflect.DeepEqual(got, []string{"app", "web"}) {
		t.Fatalf("dependents %v", got)
	}
}
