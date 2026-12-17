package pack

import (
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// TestNewIncludes: the includes members ask for that their workspace does not list yet, once
// each, in member order; a directory the workspace holds (one of its own or included before)
// is none.
func TestNewIncludes(t *testing.T) {
	ws := []protocol.WorkspaceMember{{Member: "app", Dir: "/w/app"}, {Member: "@lib", Dir: "/x/lib", Included: true}}
	read := func(incs ...protocol.Include) PlannedMember {
		return PlannedMember{Read: protocol.MemberReadResult{Includes: incs}}
	}
	cases := []struct {
		name string
		read map[string]PlannedMember
		want []string
	}{
		{"none", map[string]PlannedMember{"app": read()}, nil},
		{"one new", map[string]PlannedMember{"app": read(protocol.Include{Name: "util", Dir: "/x/util"})}, []string{"/x/util"}},
		{"already included", map[string]PlannedMember{"app": read(protocol.Include{Name: "lib", Dir: "/x/lib/"})}, nil},
		{"a git repository's, new", map[string]PlannedMember{"app": read(protocol.Include{Name: "json", Git: "file:///r/json", Ref: "tag:v1"})}, []string{"file:///r/json"}},
		{"a git repository's, included", map[string]PlannedMember{"app": read(protocol.Include{Name: "lib", Git: "file:///r/lib", Ref: "tag:v1"})}, nil},
		{"a member of its own", map[string]PlannedMember{"app": read(protocol.Include{Name: "app", Dir: "/w/app"})}, nil},
		{"asked twice", map[string]PlannedMember{
			"app":  read(protocol.Include{Name: "util", Dir: "/x/util"}),
			"tool": read(protocol.Include{Name: "util", Dir: "/x/util"}, protocol.Include{Name: "b", Dir: "/x/b"}),
		}, []string{"/x/util", "/x/b"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var members []Member
			for _, id := range []string{"app", "tool"} {
				if _, ok := tc.read[id]; ok {
					members = append(members, Member{ID: id, Workspace: ws})
				}
			}
			var got []string
			for _, in := range newIncludes(members, tc.read) {
				got = append(got, in.Dir+in.Git)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("newIncludes = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestIncludedCycle: a cycle of dependsOn edges through an included member is found, named from
// its first member in id order; one among the workspace's own members, or none, is not.
func TestIncludedCycle(t *testing.T) {
	members := []Member{{ID: "app", Workspace: []protocol.WorkspaceMember{
		{Member: "app"}, {Member: "core"}, {Member: "@lib", Included: true}, {Member: "@lib2", Included: true}}}}
	read := func(edges map[string][]string) map[string]PlannedMember {
		out := map[string]PlannedMember{}
		for id, deps := range edges {
			out[id] = PlannedMember{Read: protocol.MemberReadResult{DependsOn: deps}}
		}
		return out
	}
	cases := []struct {
		name  string
		edges map[string][]string
		want  string
	}{
		{"none", map[string][]string{"app": {"@lib"}, "@lib": {"@lib2"}, "@lib2": nil}, ""},
		{"back to the member", map[string][]string{"app": {"@lib"}, "@lib": {"app"}}, "@lib → app → @lib"},
		{"between included", map[string][]string{"app": {"@lib"}, "@lib": {"@lib2"}, "@lib2": {"@lib"}}, "@lib → @lib2 → @lib"},
		{"own members only", map[string][]string{"app": {"core"}, "core": {"app"}}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := strings.Join(includedCycle(members, read(c.edges)), " → "); got != c.want {
				t.Fatalf("includedCycle = %q, want %q", got, c.want)
			}
		})
	}
}
