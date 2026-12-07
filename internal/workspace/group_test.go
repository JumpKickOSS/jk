package workspace

import (
	"reflect"
	"testing"
)

func groupTree(t *testing.T, extra map[string]string) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"jk.toml": `[workspaces]
members = ["libs", "apps/*", "tools"]
exclude = [{ path = "apps/android", reason = "downloads the Android SDK" }]

[profiles.all.workspaces]
include = ["apps/*"]
`,
		"libs/jk.toml":         "name = \"acme-libs\"\n[java]\nversion = 25\n",
		"apps/web/jk.toml":     "name = \"acme-web\"\n[java]\nversion = 25\n",
		"apps/android/jk.toml": "name = \"acme-android\"\n[java]\nversion = 25\n",
		"tools/go.mod":         "module tools\n",
	}
	for k, v := range extra {
		files[k] = v
	}
	writeTree(t, root, files)
	return root
}

func paths(ms []GroupMember) []string {
	var out []string
	for _, m := range ms {
		out = append(out, m.Path)
	}
	return out
}

func TestGroupMembers(t *testing.T) {
	root := groupTree(t, nil)
	g, err := LoadGroup(root, LoadOptions{Claims: testClaims(t)})
	if err != nil {
		t.Fatal(err)
	}
	if got := paths(g.Members); !reflect.DeepEqual(got, []string{"libs", "apps/android", "apps/web", "tools"}) {
		t.Fatalf("members %v", got)
	}
	if g.Members[1].ExcludedBecause != "downloads the Android SDK" || g.Members[2].Excluded() {
		t.Fatalf("exclusions %+v", g.Members)
	}
	if g.Members[0].Label() != "acme-libs" || g.Members[3].Label() != "tools" {
		t.Fatalf("labels %q %q", g.Members[0].Label(), g.Members[3].Label())
	}
	if got := g.IncludedBy(g.Members[1]); got != "all" {
		t.Fatalf("included by %q", got)
	}

	sel, err := g.Select("", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := paths(sel.Run); !reflect.DeepEqual(got, []string{"libs", "apps/web", "tools"}) {
		t.Fatalf("default run %v", got)
	}
	if got := paths(sel.Skipped); !reflect.DeepEqual(got, []string{"apps/android"}) {
		t.Fatalf("skipped %v", got)
	}
	sel, _ = g.Select("all", nil, nil)
	if got := paths(sel.Run); len(got) != 4 || len(sel.Skipped) != 0 {
		t.Fatalf("profile run %v skipped %v", got, paths(sel.Skipped))
	}
	// By name or path, with what it depends on first; an excluded dependency is pulled in.
	sel, err = g.Select("", []string{"acme-web"}, map[string][]string{"apps/web": {"libs", "apps/android"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := paths(sel.Run); !reflect.DeepEqual(got, []string{"libs", "apps/android", "apps/web"}) {
		t.Fatalf("selection %v", got)
	}
	if _, err := g.Select("", []string{"nope"}, nil); err == nil || err.Error() != "no member named `nope`; the group's members are libs, apps/android, apps/web, tools" {
		t.Fatalf("unknown member: %v", err)
	}
	if _, err := g.Select("strict", nil, nil); err == nil || err.Error() != "the group root declares no profile `strict`" {
		t.Fatalf("unknown profile: %v", err)
	}
	if _, err := g.Select("", nil, map[string][]string{"libs": {"tools"}, "tools": {"libs"}}); err == nil || err.Error() != "dependency cycle: libs → tools → libs" {
		t.Fatalf("cycle: %v", err)
	}
	if !g.Lists(g.Members[3].Dir) || g.Lists(root) {
		t.Fatal("Lists")
	}
}

func TestGroupErrors(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"exclude names no member",
			map[string]string{"jk.toml": "[workspaces]\nmembers = [\"libs\"]\nexclude = [{ path = \"b\", reason = \"r\" }]\n"},
			"<dir>/jk.toml:3:12: [workspaces] exclude `b` names no member"},
		{"include names no excluded member",
			map[string]string{"jk.toml": "[workspaces]\nmembers = [\"libs\"]\n[profiles.all.workspaces]\ninclude = [\"libs\"]\n"},
			"<dir>/jk.toml:4:12: [profiles.all.workspaces] include `libs` names no excluded member"},
		{"a group inside a group",
			map[string]string{"jk.toml": "[workspaces]\nmembers = [\"libs\", \"inner\"]\n", "inner/jk.toml": "[workspaces]\nmembers = [\"x\"]\n"},
			"<dir>/jk.toml:2:1: [workspaces] members entry `inner` is a group root itself; list its members here instead"},
		{"a glob with no project",
			map[string]string{"jk.toml": "[workspaces]\nmembers = [\"examples/*\"]\n", "examples/empty/": ""},
			"<dir>/jk.toml:2:12: [workspaces] members entry `examples/*` matches no directory with a jk.toml or a file a pack recognises"},
		{"after names no member",
			map[string]string{"jk.toml": "[workspaces]\nmembers = [\"libs\"]\n[workspaces.after]\nnope = [\"libs\"]\n"},
			"<dir>/jk.toml:4:1: [workspaces.after] `nope` names no member"},
		{"after waits for no member",
			map[string]string{"jk.toml": "[workspaces]\nmembers = [\"libs\"]\n[workspaces.after]\nlibs = [\"nope\"]\n"},
			"<dir>/jk.toml:4:9: [workspaces.after] `libs`: `nope` names no member"},
		{"after itself",
			map[string]string{"jk.toml": "[workspaces]\nmembers = [\"libs\"]\n[workspaces.after]\nlibs = [\"libs\"]\n"},
			"<dir>/jk.toml:4:1: [workspaces.after] `libs` runs after itself"},
		{"after is not a list",
			map[string]string{"jk.toml": "[workspaces]\nmembers = [\"libs\"]\n[workspaces.after]\nlibs = \"x\"\n"},
			"<dir>/jk.toml:4:1: [workspaces.after] `libs` must be an array of strings"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			c.files["libs/jk.toml"] = "name = \"libs\"\n"
			writeTree(t, root, c.files)
			_, err := LoadGroup(root, LoadOptions{Claims: testClaims(t)})
			if got := errText(err, root); got != c.want {
				t.Fatalf("\n got %q\nwant %q", got, c.want)
			}
		})
	}
}

func TestGroupMissingMember(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{"jk.toml": "[workspaces]\nmembers = [\"libs\", \"gone\"]\n", "libs/jk.toml": "name = \"libs\"\n"})
	g, err := LoadGroup(root, LoadOptions{Claims: testClaims(t)})
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Missing) != 1 || g.Missing[0].Value != "gone" || len(g.Members) != 1 {
		t.Fatalf("missing %+v members %+v", g.Missing, g.Members)
	}
}

// [workspaces.after]: a member (path or glob) runs after the members it names; a selection brings
// them, an excluded one included, and they come first in the run's order.
func TestGroupAfter(t *testing.T) {
	root := groupTree(t, map[string]string{"jk.toml": `[workspaces]
members = ["libs", "apps/*", "tools"]
exclude = [{ path = "apps/android", reason = "downloads the Android SDK" }]

[workspaces.after]
"apps/*" = ["tools"]
libs = ["apps/android"]
`})
	g, err := LoadGroup(root, LoadOptions{Claims: testClaims(t)})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{"apps/android": {"tools"}, "apps/web": {"tools"}, "libs": {"apps/android"}}
	if !reflect.DeepEqual(g.After, want) {
		t.Fatalf("after %v, want %v", g.After, want)
	}
	for _, tc := range []struct {
		names []string
		want  []string
	}{
		{nil, []string{"tools", "apps/android", "libs", "apps/web"}},
		{[]string{"acme-web"}, []string{"tools", "apps/web"}},
	} {
		sel, err := g.Select("", tc.names, g.After)
		if err != nil {
			t.Fatal(err)
		}
		if got := paths(sel.Run); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("select %v: run %v, want %v", tc.names, got, tc.want)
		}
	}
}
