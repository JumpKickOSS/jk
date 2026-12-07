package pipeline

import (
	"context"
	"fmt"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// Group answers workspace/group: the members a verb at the group root in.Dir runs, each its own
// job, in the order the root lists them, each with the members it runs after ([workspaces.after];
// the core reads no language's dependencies between members, so the root says which wait), and the
// excluded members the selection leaves out. A selected member brings the members it runs after.
// A -p naming one of the root's profiles adds the members its include names back; any other is
// left for the members' jobs. A literal member entry with no project in its directory refuses
// the run: the list is wrong.
func (p *Pipeline) Group(_ context.Context, in protocol.GroupParams) (protocol.GroupResult, error) {
	dir := osfile.RealPath(in.Dir)
	if !workspace.DeclaresGroup(dir) {
		return protocol.GroupResult{}, rpc.Errorf(rpc.CodeInvalidParams, "%s is no group root: its %s declares no [workspaces]", dir, workspace.ManifestName)
	}
	g, err := workspace.LoadGroup(dir, workspace.LoadOptions{Claims: p.claims})
	if err != nil {
		return protocol.GroupResult{}, err
	}
	if len(g.Missing) > 0 {
		e := g.Missing[0]
		return protocol.GroupResult{}, &workspace.Error{Pos: e.Pos, Msg: fmt.Sprintf("[workspaces] members lists `%s`, which holds no project (no %s, and no file a pack recognises%s); fix the list", e.Value, workspace.ManifestName, p.recognised())}
	}
	res := protocol.GroupResult{Root: g.Root}
	profile := ""
	if _, ok := g.Profiles[in.Profile]; ok && in.Profile != "" {
		profile, res.RootProfile = in.Profile, true
	}
	sel, err := g.Select(profile, in.Members, g.After)
	if err != nil {
		return protocol.GroupResult{}, rpc.Errorf(rpc.CodeInvalidParams, "%v", err)
	}
	wire := func(m workspace.GroupMember) protocol.GroupMember {
		return protocol.GroupMember{Path: m.Path, Dir: m.Dir, Name: m.Name, ExcludedBecause: m.ExcludedBecause, IncludedBy: g.IncludedBy(m), After: g.After[m.Path]}
	}
	for _, m := range sel.Run {
		res.Run = append(res.Run, wire(m))
	}
	for _, m := range sel.Skipped {
		res.Skipped = append(res.Skipped, wire(m))
	}
	return res, nil
}
