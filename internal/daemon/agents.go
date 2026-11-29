package daemon

import (
	"context"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// AgentsService answers agents/setup and agents/skill: it knows the tools the daemon serves an
// agent and the packs' parts of the texts (the front installs it).
type AgentsService interface {
	AgentsSetup(ctx context.Context, p protocol.AgentsSetupParams) (protocol.AgentsSetupResult, error)
	AgentsSkill(ctx context.Context, p protocol.AgentsSkillParams) (protocol.AgentsSkillResult, error)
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
	return decodeAnd(req, func(in protocol.AgentsSkillParams) (any, error) { return a.AgentsSkill(ctx, in) })
}
