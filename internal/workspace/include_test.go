package workspace

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// TestInclude: a project outside the workspace that a member builds from source joins the
// workspace as included members, with ids under "@<name>", read with their own root's tables,
// never selected by default, and stamped so an edit to an included manifest reloads.
func TestInclude(t *testing.T) {
	base := t.TempDir()
	writeTree(t, base, map[string]string{
		"ws/jk.toml":        "name = \"ws\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"org.ws\"\n\n[workspace]\nmembers = [\"app\"]\n",
		"ws/app/jk.toml":    "name = \"app\"\n\n[java.dependencies]\nlib = { path = \"../../lib\" }\n",
		"lib/jk.toml":       "name = \"lib\"\nversion = \"2.0.0\"\n\n[java]\ngroup = \"org.lib\"\n",
		"plat/jk.toml":      "name = \"plat\"\nversion = \"3.0.0\"\n\n[java]\ngroup = \"org.plat\"\n\n[workspace]\nmembers = [\"core\", \"util\"]\n",
		"plat/core/jk.toml": "name = \"core\"\n",
		"plat/util/jk.toml": "name = \"util\"\n",
		"other/lib/jk.toml": "name = \"lib\"\n",
	})
	c := testClaims(t)
	w, err := Load(filepath.Join(base, "ws"), LoadOptions{Claims: c})
	if err != nil {
		t.Fatal(err)
	}
	lib, plat := filepath.Join(base, "lib"), filepath.Join(base, "plat")
	cases := []struct {
		name    string
		incs    []protocol.Include
		ids     []string // included ids, in order
		wantErr string
	}{
		{"a project", []protocol.Include{{Name: "lib", Dir: lib}}, []string{"@lib"}, ""},
		{"a workspace", []protocol.Include{{Name: "plat", Dir: plat}}, []string{"@plat/core", "@plat/util"}, ""},
		{"one directory twice", []protocol.Include{{Name: "lib", Dir: lib}, {Name: "lib2", Dir: lib + "/."}}, []string{"@lib"}, ""},
		{"a member of the workspace's own", []protocol.Include{{Name: "app", Dir: filepath.Join(base, "ws", "app")}}, nil, ""},
		{"one name, two directories", []protocol.Include{{Name: "lib", Dir: lib}, {Name: "lib", Dir: filepath.Join(base, "other", "lib")}}, nil, "two projects are included as lib"},
		{"a relative directory", []protocol.Include{{Name: "lib", Dir: "../lib"}}, nil, "absolute directory"},
		{"a name no id can carry", []protocol.Include{{Name: "../x", Dir: lib}}, nil, "is no name for it"},
		{"no project there", []protocol.Include{{Name: "gone", Dir: filepath.Join(base, "gone")}}, nil, "included project " + filepath.Join(base, "gone")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := w.Include(tc.incs, LoadOptions{})
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("Include: %v, want an error containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if ids := got.IncludedIDs(); !slices.Equal(ids, tc.ids) {
				t.Fatalf("included ids %v, want %v", ids, tc.ids)
			}
			if !slices.Equal(got.IDs(), []string{"app"}) {
				t.Errorf("IDs (what a verb selects) %v, want only the workspace's own", got.IDs())
			}
			if len(w.IncludedIDs()) != 0 {
				t.Errorf("Include changed the workspace it was called on")
			}
			for _, id := range tc.ids {
				if got.Graph() == nil || !slices.Contains(got.Graph().Closure([]string{id}), id) {
					t.Errorf("%s is not a node of the graph", id)
				}
			}
		})
	}

	got, err := w.Include([]protocol.Include{{Name: "lib", Dir: lib}, {Name: "plat", Dir: plat}}, LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// The workspace's members see the included ones, marked.
	mr, err := got.MemberRead("app", "java")
	if err != nil {
		t.Fatal(err)
	}
	var listed []string
	for _, o := range mr.Workspace {
		if o.Included {
			listed = append(listed, o.Member+"="+o.Dir)
		}
	}
	if want := []string{"@lib=" + lib, "@plat/core=" + filepath.Join(plat, "core"), "@plat/util=" + filepath.Join(plat, "util")}; !slices.Equal(listed, want) {
		t.Errorf("app's member/read lists the included members %v, want %v", listed, want)
	}
	// An included project's root inherits nothing of this workspace's root; an included
	// workspace's member inherits from its own root.
	for _, tc := range []struct{ id, rootGroup string }{{"@lib", ""}, {"@plat/core", "org.plat"}} {
		mr, err := got.MemberRead(tc.id, "java")
		if err != nil {
			t.Fatal(err)
		}
		var root map[string]map[string]any
		if len(mr.RootTables) > 0 {
			if err := json.Unmarshal(mr.RootTables, &root); err != nil {
				t.Fatal(err)
			}
		}
		if g, _ := root["java"]["group"].(string); g != tc.rootGroup {
			t.Errorf("%s inherits root group %q, want %q (%s)", tc.id, g, tc.rootGroup, mr.RootTables)
		}
	}
	if m := got.Member("@lib"); m == nil || m.Version != "2.0.0" || m.From == nil || m.From.Root != lib {
		t.Errorf("@lib is %+v", m)
	}
	// The lock's inputs cover the included members: an edit to one stales the Java section.
	before := got.LockInputs()["java"]
	if before == w.LockInputs()["java"] {
		t.Errorf("the lock's inputs do not cover the included members")
	}
	if ch, err := got.Fingerprint().Changed(); err != nil || ch {
		t.Fatalf("fingerprint changed before any edit: %v %v", ch, err)
	}
	if err := os.WriteFile(filepath.Join(lib, "jk.toml"), []byte("name = \"lib\"\nversion = \"2.0.1\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if ch, err := got.Fingerprint().Changed(); err != nil || !ch {
		t.Errorf("an edit to an included manifest left the fingerprint as it was: %v %v", ch, err)
	}
}
