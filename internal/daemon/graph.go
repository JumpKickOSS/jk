package daemon

import (
	"context"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// GraphReader answers the graph family of the client contract (graph/usages, graph/find,
// graph/outline, graph/impact, graph/status) from the daemon's graph service. A directory in no
// workspace is rpc.CodeRequestFailed.
type GraphReader interface {
	GraphUsages(ctx context.Context, p protocol.GraphUsagesParams) (protocol.GraphUsagesResult, error)
	GraphFind(ctx context.Context, p protocol.GraphFindParams) (protocol.GraphFindResult, error)
	GraphOutline(ctx context.Context, p protocol.GraphOutlineParams) (protocol.GraphOutlineResult, error)
	GraphImpact(ctx context.Context, p protocol.GraphImpactParams) (protocol.GraphImpactResult, error)
	GraphStatus(ctx context.Context, p protocol.GraphStatusParams) (protocol.GraphStatusResult, error)
}

// SetGraph installs the graph reader; call it before Serve (the graph service is started beside
// the HTTP front, after the daemon exists).
func (d *Daemon) SetGraph(g GraphReader) { d.graph.Store(&g) }

func (d *Daemon) graphReader() GraphReader {
	if p := d.graph.Load(); p != nil {
		return *p
	}
	return nil
}

// graphCall dispatches the graph family.
func (s *session) graphCall(ctx context.Context, req *rpc.Request) (any, error) {
	g := s.d.graphReader()
	if g == nil {
		return nil, rpc.Errorf(rpc.CodeUnsupported, "this jkd keeps no code graph")
	}
	need := func(method, dir string) error {
		if dir == "" {
			return rpc.Errorf(rpc.CodeInvalidParams, "%s: dir is required", method)
		}
		return nil
	}
	switch req.Method {
	case "graph/usages":
		return decodeAnd(req, func(p protocol.GraphUsagesParams) (any, error) {
			if err := need(req.Method, p.Dir); err != nil {
				return nil, err
			}
			if p.Query == "" {
				return nil, rpc.Errorf(rpc.CodeInvalidParams, "graph/usages: query is required")
			}
			return g.GraphUsages(ctx, p)
		})
	case "graph/find":
		return decodeAnd(req, func(p protocol.GraphFindParams) (any, error) {
			if err := need(req.Method, p.Dir); err != nil {
				return nil, err
			}
			if p.Pattern == "" {
				return nil, rpc.Errorf(rpc.CodeInvalidParams, "graph/find: pattern is required")
			}
			return g.GraphFind(ctx, p)
		})
	case "graph/outline":
		return decodeAnd(req, func(p protocol.GraphOutlineParams) (any, error) {
			if err := need(req.Method, p.Dir); err != nil {
				return nil, err
			}
			if p.File == "" {
				return nil, rpc.Errorf(rpc.CodeInvalidParams, "graph/outline: file is required")
			}
			return g.GraphOutline(ctx, p)
		})
	case "graph/impact":
		return decodeAnd(req, func(p protocol.GraphImpactParams) (any, error) {
			if err := need(req.Method, p.Dir); err != nil {
				return nil, err
			}
			if len(p.Query) == 0 {
				return nil, rpc.Errorf(rpc.CodeInvalidParams, "graph/impact: query is required")
			}
			return g.GraphImpact(ctx, p)
		})
	default: // graph/status
		return decodeAnd(req, func(p protocol.GraphStatusParams) (any, error) {
			if err := need(req.Method, p.Dir); err != nil {
				return nil, err
			}
			return g.GraphStatus(ctx, p)
		})
	}
}
