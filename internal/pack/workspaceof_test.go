package pack

import (
	"slices"
	"testing"

	"jumpkick.build/jk/protocol"
)

// deps/resolve names every member of the workspace the pack builds, asked for or not, and none of
// another pack's.
func TestWorkspaceOf(t *testing.T) {
	list := []protocol.WorkspaceMember{{Member: "web", Packs: []string{"y"}}, {Member: "b", Packs: []string{"x"}},
		{Member: "a", Packs: []string{"x", "y"}}, {Member: "@lib", Packs: []string{"x"}, Included: true}}
	for _, c := range []struct {
		name, pack string
		members    []Member
		want       []string
	}{
		{"some of the members", "x", []Member{{ID: "a", Workspace: list}}, []string{"@lib", "a", "b"}},
		{"listed twice", "y", []Member{{ID: "a", Workspace: list}, {ID: "web", Workspace: list}}, []string{"a", "web"}},
		{"not said", "x", []Member{{ID: "a"}}, nil},
	} {
		if got := workspaceOf(c.pack, c.members); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
