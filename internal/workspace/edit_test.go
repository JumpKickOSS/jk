package workspace

import (
	"slices"
	"strings"
	"testing"
)

// The cases of jk's JkBuildEditorWorkspaceModulesTest (add), on [workspace] members.
func TestAddMember(t *testing.T) {
	const ws = "name = \"jk\"\nversion = \"0.1.0\"\n\n[workspace]\nmembers = [\"core\", \"io\"]\n"
	const base = "name     = \"widget\"\nversion  = \"0.1.0\"\n\n[java]\nversion = 25\n"
	tests := []struct {
		name     string
		in, add  string
		want     []string
		contains []string
		same     bool
	}{
		{name: "appends to an inline array", in: ws, add: "cli", want: []string{"core", "io", "cli"},
			contains: []string{`members = ["core", "io", "cli"]`}},
		{name: "already listed", in: ws, add: "io", same: true},
		{name: "covered by a glob", in: "[workspace]\nmembers = [\"libs/*\"]\n", add: "libs/core", same: true},
		{name: "not covered by the glob", in: "[workspace]\nmembers = [\"libs/*\"]\n", add: "apps/web",
			want: []string{"libs/*", "apps/web"}, contains: []string{`members = ["libs/*", "apps/web"]`}},
		{name: "empty inline array", in: "[workspace]\nmembers = []\n", add: "core", want: []string{"core"},
			contains: []string{`members = ["core"]`}},
		{name: "trailing comma inline", in: "[workspace]\nmembers = [\"a\",]\n", add: "b", want: []string{"a", "b"}},
		{name: "multi-line keeps shape and comments",
			in:  "name = \"jk\"\n\n# the workspace\n[workspace]\nmembers = [\n    \"core\",\n    \"io\", # io\n]\n",
			add: "cli", want: []string{"core", "io", "cli"}, contains: []string{"# the workspace", "    \"cli\",", "\"io\", # io"}},
		{name: "multi-line without trailing comma",
			in:  "[workspace]\nmembers = [\n  \"core\",\n  \"io\"\n]\n",
			add: "cli", want: []string{"core", "io", "cli"}, contains: []string{"  \"io\",\n  \"cli\",\n]"}},
		{name: "no members key", in: "name = \"jk\"\n\n[workspace]\nexclude = [\"x\"]\n", add: "core", want: []string{"core"},
			contains: []string{"[workspace]\nmembers = [\"core\"]\nexclude"}},
		{name: "a plain project becomes a workspace root", in: base, add: "core", want: []string{"core"},
			contains: []string{"name     = \"widget\"", "version = 25\n\n[workspace]\nmembers = [\"core\"]\n"}},
		{name: "an empty manifest", in: "", add: "core", want: []string{"core"}},
		{name: "a bracket in a comment or a string is not the close",
			in:  "[workspace]\nmembers = [ # list]\n  \"a]b\",\n]\n[java]\nversion = 25\n",
			add: "c", want: []string{"a]b", "c"}},
		{name: "a path needing quotes", in: base, add: `mods/a"b`, want: []string{`mods/a"b`}},
		{name: "the next table ends the workspace table",
			in:  "[workspace]\n\n[java]\nversion = 25\n",
			add: "core", want: []string{"core"}, contains: []string{"[workspace]\nmembers = [\"core\"]\n\n[java]"}},
		{name: "a Windows path", in: ws, add: `apps\web`, want: []string{"core", "io", "apps/web"}},
		{name: "CRLF line ends stay", in: "[workspace]\r\nmembers = [\"a\"]\r\n", add: "b", want: []string{"a", "b"},
			contains: []string{"members = [\"a\", \"b\"]\r\n"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := AddMember(tc.in, tc.add)
			if err != nil {
				t.Fatal(err)
			}
			if tc.same {
				if got != tc.in {
					t.Fatalf("changed:\n%s", got)
				}
				return
			}
			members, err := listedMembers(got)
			if err != nil {
				t.Fatalf("does not parse: %v\n%s", err, got)
			}
			if !slices.Equal(members, tc.want) {
				t.Errorf("members %q, want %q\n%s", members, tc.want, got)
			}
			for _, c := range tc.contains {
				if !strings.Contains(got, c) {
					t.Errorf("no %q in\n%s", c, got)
				}
			}
		})
	}
	if _, err := AddMember(ws, " "); err == nil {
		t.Error("an empty path was accepted")
	}
	if _, err := AddMember("[workspace\n", "a"); err == nil {
		t.Error("a manifest that does not parse was edited")
	}
}
