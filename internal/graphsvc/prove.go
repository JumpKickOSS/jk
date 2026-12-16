package graphsvc

import (
	"context"
	"fmt"
	"slices"

	"jumpkick.build/jk/protocol"
)

// Prove asks pack whether ch, a refactoring's change of member's files written, leaves the tree
// holding as it did (graph/extract with Prove); unknown when the pack cannot tell.
func (s *Service) Prove(ctx context.Context, dir, member, pack string, ch protocol.Change) (protocol.Proof, error) {
	var files []string
	for _, e := range ch.Edits {
		files = append(files, e.Path)
	}
	for _, m := range ch.Moves {
		files = append(files, m.From, m.To)
	}
	slices.Sort(files)
	r, err := s.askExact(ctx, dir, pack, "for a proof", protocol.ExtractParams{Tier: "exact", Member: member, Files: slices.Compact(files), Prove: &ch})
	if err != nil {
		return protocol.Proof{}, err
	}
	if r.Proof == nil {
		return protocol.Proof{Verdict: protocol.ProofUnknown, Why: "the " + pack + " pack gave no proof"}, nil
	}
	return *r.Proof, nil
}

// askExact sends p to pack's exact tier for the workspace holding dir, in the environment its next
// exact pass would run in; what says what it is asked, for the error when it has no exact tier.
func (s *Service) askExact(ctx context.Context, dir, pack, what string, p protocol.ExtractParams) (protocol.ExtractResult, error) {
	w, st, err := s.resolve(ctx, dir)
	if err != nil {
		return protocol.ExtractResult{}, err
	}
	if w.Extract == nil || !slices.Contains(w.ExactPacks, pack) && !slices.Contains(w.AskPacks, pack) {
		return protocol.ExtractResult{}, fmt.Errorf("the %s pack has no exact tier here to ask %s", pack, what)
	}
	st.mu.Lock()
	p.Env = packEnv(w, pack, st.env)
	st.mu.Unlock()
	p.Root = w.Root
	return w.Extract(ctx, pack, p)
}
