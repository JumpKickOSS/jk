package pack

import "jumpkick.build/jk/protocol"

// withRoot is params with the workspace root filled in where the request is about a workspace:
// one host serves every workspace whose plan needs it, so each such request names its own
// (protocol: the root field). A value is answered changed; a pointer is changed in place. Params of
// other methods are answered as they are.
func withRoot(params any, root string) any {
	switch p := params.(type) {
	case protocol.MemberReadParams:
		p.Root = root
		return p
	case *protocol.MemberReadParams:
		p.Root = root
	case protocol.WorkspaceMembersParams:
		p.Root = root
		return p
	case *protocol.WorkspaceMembersParams:
		p.Root = root
	case protocol.ResolveParams:
		p.Root = root
		return p
	case *protocol.ResolveParams:
		p.Root = root
	case protocol.PlanParams:
		p.Root = root
		return p
	case *protocol.PlanParams:
		p.Root = root
	case protocol.CollectParams:
		p.Root = root
		return p
	case *protocol.CollectParams:
		p.Root = root
	case protocol.ExtractParams:
		p.Root = root
		return p
	case *protocol.ExtractParams:
		p.Root = root
	case protocol.CredsLookupParams:
		p.Root = root
		return p
	case *protocol.CredsLookupParams:
		p.Root = root
	case protocol.DepsParams:
		p.Root = root
		return p
	case *protocol.DepsParams:
		p.Root = root
	case protocol.DepsEditParams:
		p.Root = root
		return p
	case *protocol.DepsEditParams:
		p.Root = root
	case protocol.IdeModelParams:
		p.Root = root
		return p
	case *protocol.IdeModelParams:
		p.Root = root
	case protocol.ExportParams:
		p.Root = root
		return p
	case *protocol.ExportParams:
		p.Root = root
	}
	return params
}
