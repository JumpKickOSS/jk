package pipeline

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// ResolveTool answers tool/resolve: the packs that serve the method are asked in turn (by id)
// until one claims the spec. The pack manager is that of the workspace holding the client's
// directory, so a host already running for it answers; outside every workspace it is one rooted
// at <home>/tools.
func (p *Pipeline) ResolveTool(ctx context.Context, in protocol.ToolResolveParams) (protocol.ToolResolveResult, error) {
	ctx, in.Env = asked(ctx, in.Env, in.Offline), nil
	var serve []string
	for _, d := range p.descs {
		if slices.Contains(d.Methods, "tool/resolve") {
			serve = append(serve, d.Pack)
		}
	}
	slices.Sort(serve)
	if len(serve) == 0 {
		return protocol.ToolResolveResult{}, rpc.Errorf(rpc.CodeUnsupported, "no installed pack runs tools by name or coordinate (none serves tool/resolve)")
	}
	root := filepath.Join(p.cfg.Home, "tools")
	if in.Dir != "" {
		if e, _, err := p.workspace(in.Dir); err == nil {
			root = e.root
		}
	}
	mgr, err := p.managerAt(root)
	if err != nil {
		return protocol.ToolResolveResult{}, err
	}
	for _, id := range serve {
		h, err := mgr.Host(id)
		if err != nil {
			return protocol.ToolResolveResult{}, err
		}
		r, err := h.ResolveTool(ctx, in)
		if err != nil {
			return protocol.ToolResolveResult{}, fmt.Errorf("the %s pack: %w", id, err)
		}
		var bad []string
		for _, d := range r.Diagnostics {
			if d.Severity == protocol.SeverityError {
				bad = append(bad, d.Message)
			}
		}
		if len(bad) > 0 {
			return r, rpc.Errorf(rpc.CodeRequestFailed, "%s", strings.Join(bad, "; "))
		}
		if len(r.Argv) > 0 {
			r.Pack = id
			return r, nil
		}
	}
	return protocol.ToolResolveResult{}, rpc.Errorf(rpc.CodeInvalidParams, "%s", errors.New("no pack knows the tool '"+in.Spec+"' (asked: "+strings.Join(serve, ", ")+")"))
}
