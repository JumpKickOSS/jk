package daemon

import (
	"context"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// AgentsService answers agents/setup, agents/skill and agents/verdict: it knows the tools the
// daemon serves an agent, the packs' parts of the texts and what the build tool answers for a
// run (the front installs it).
type AgentsService interface {
	AgentsSetup(ctx context.Context, p protocol.AgentsSetupParams) (protocol.AgentsSetupResult, error)
	AgentsSkill(ctx context.Context, p protocol.AgentsSkillParams) (protocol.AgentsSkillResult, error)
	AgentsVerdict(ctx context.Context, p protocol.AgentsVerdictParams) (protocol.AgentsVerdictResult, error)
}

// SetAgents installs the agents service; call it before Serve.
func (d *Daemon) SetAgents(a AgentsService) { d.agents.Store(&a) }

func (s *session) agentsCall(ctx context.Context, req *rpc.Request) (any, error) {
	p := s.d.agents.Load()
	if p == nil {
		return nil, rpc.Errorf(rpc.CodeUnsupported, "this jkd does not wire agents")
	}
	a := *p
	if req.Method == "agents/setup" {
		return decodeAnd(req, func(in protocol.AgentsSetupParams) (any, error) {
			if in.Dir == "" {
				return nil, rpc.Errorf(rpc.CodeInvalidParams, "agents/setup: dir is required")
			}
			return a.AgentsSetup(ctx, in)
		})
	}
	if req.Method == "agents/verdict" {
		return decodeAnd(req, func(in protocol.AgentsVerdictParams) (any, error) { return a.AgentsVerdict(ctx, in) })
	}
	return decodeAnd(req, func(in protocol.AgentsSkillParams) (any, error) { return a.AgentsSkill(ctx, in) })
}
