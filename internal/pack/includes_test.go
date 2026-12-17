package pack

import (
	"slices"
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
