package daemon

import (
	"context"
	"strings"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// The code graph question build/affected asks: callers a few hops out, in the largest budget.
const (
	affectedHops   = 6
	affectedBudget = 32000
)

// opsCall answers the housekeeping family through Config.Ops. A workspace clean waits for
// nothing: the pipeline refuses it while a job holds the workspace's output tree.
func (s *session) opsCall(ctx context.Context, req *rpc.Request) (any, error) {
	o := s.d.cfg.Ops
	if o == nil {
		return nil, rpc.Errorf(rpc.CodeUnsupported, "this jkd does not serve %s", req.Method)
	}
	switch req.Method {
	case "workspace/clean":
		return decodeAnd(req, func(in protocol.CleanParams) (any, error) {
			if in.Dir == "" {
				return nil, rpc.Errorf(rpc.CodeInvalidParams, "workspace/clean: dir is required")
			}
			return o.Clean(ctx, in)
		})
	case "workspace/group":
		return decodeAnd(req, func(in protocol.GroupParams) (any, error) {
			if in.Dir == "" {
				return nil, rpc.Errorf(rpc.CodeInvalidParams, "workspace/group: dir is required")
			}
			return o.Group(ctx, in)
		})
	case "storage/usage":
		return decodeAnd(req, func(in protocol.StorageParams) (any, error) { return o.StorageUsage(ctx, in) })
	case "storage/clean":
		return decodeAnd(req, func(in protocol.StorageCleanParams) (any, error) { return o.StorageClean(ctx, in) })
	case "build/explain":
		return decodeAnd(req, func(in protocol.ExplainParams) (any, error) {
			if in.Dir == "" {
				return nil, rpc.Errorf(rpc.CodeInvalidParams, "build/explain: dir is required")
			}
			return o.Explain(ctx, in)
		})
	case "tool/resolve":
		return decodeAnd(req, func(in protocol.ToolResolveParams) (any, error) {
			if in.Spec == "" {
				return nil, rpc.Errorf(rpc.CodeInvalidParams, "tool/resolve: spec is required")
			}
			return o.ResolveTool(ctx, in)
		})
	case "build/affected":
		return decodeAnd(req, func(in protocol.AffectedParams) (any, error) {
			if in.Dir == "" {
				return nil, rpc.Errorf(rpc.CodeInvalidParams, "build/affected: dir is required")
			}
			var impact ImpactFunc
			if g := s.d.graphReader(); g != nil {
				impact = func(ctx context.Context, dir string, files []string) (protocol.GraphImpactResult, error) {
					q := make([]string, len(files))
					for i, f := range files {
						q[i] = "file:" + f
					}
					return g.GraphImpact(ctx, protocol.GraphImpactParams{Dir: dir, Query: q, MaxHops: affectedHops, Budget: affectedBudget})
				}
			}
			return o.Affected(ctx, in, impact)
		})
	}
	if strings.HasPrefix(req.Method, "toolchains/") {
		return decodeAnd(req, func(in protocol.ToolchainsParams) (any, error) { return o.ToolchainOp(ctx, req.Method, in) })
	}
	return nil, rpc.Errorf(rpc.CodeMethodNotFound, "method not found: %s", req.Method)
}
