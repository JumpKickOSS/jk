package graphsvc

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"jumpkick.build/jk/protocol"
)

// FileOwner is the member and pack a file of a workspace belongs to, for a rename of the file:
// the pack its builds read it with, and that pack's refactoring rules.
type FileOwner struct {
	Root   string
	Member string
	// Pack is "" when no pack of the member takes the file and none says what moving a file
	// means.
	Pack  string
	Rules *protocol.RefactorRules
	// Members are the workspace's members.
	Members []Member
}

// OwnerOf is the member holding the workspace path p (slash-separated, relative to the root; a
// file or a directory) and the pack of it that moves p: the member's pack that takes the file
// (the one whose exact pass reads it), else the first of its packs whose rules say what moving
// a file means (a directory, or a file of no language the member builds).
func (s *Service) OwnerOf(ctx context.Context, dir, p string) (FileOwner, error) {
	w, _, err := s.resolve(ctx, dir)
	if err != nil {
		return FileOwner{}, err
	}
	out := FileOwner{Root: w.Root, Members: w.Members}
	d, taken := takerOf(w, p)
	if !taken {
		d = memberOf(w.Members, p)
	}
	out.Member = d
	i := slices.IndexFunc(w.Members, func(m Member) bool { return cleanDir(m.Dir) == d })
	if i < 0 {
		return out, nil
	}
	m := w.Members[i]
	for _, pk := range m.Packs {
		if sfx, ok := w.Suffixes[pk]; taken && ok && !slices.ContainsFunc(sfx, func(s string) bool { return strings.HasSuffix(p, s) }) {
			continue // another pack of the member takes it
		}
		if r := w.Refactor[pk]; r != nil && r.FileMoves != nil {
			out.Pack, out.Rules = pk, r
			return out, nil
		}
		if taken && out.Pack == "" {
			out.Pack, out.Rules = pk, w.Refactor[pk]
		}
	}
	return out, nil
}

// MoveEdits asks pack the edits that moving each of moves needs in member's files (graph/extract
// with Moves), in the environment its next exact pass would run in.
func (s *Service) MoveEdits(ctx context.Context, dir, member, pack string, moves []protocol.PathMove) (protocol.ExtractResult, error) {
	return s.askMove(ctx, dir, member, pack, moves, false)
}

// MoveProof asks pack whether moves, and the edits it answered for them, written, leave the tree
// meaning what it did (graph/extract with Moves and Prove); unknown when it cannot tell.
func (s *Service) MoveProof(ctx context.Context, dir, member, pack string, moves []protocol.PathMove) (protocol.MoveProof, error) {
	r, err := s.askMove(ctx, dir, member, pack, moves, true)
	if err != nil {
		return protocol.MoveProof{}, err
	}
	if r.MoveProof == nil {
		return protocol.MoveProof{Verdict: protocol.MoveUnknown, Why: "the " + pack + " pack gave no proof"}, nil
	}
	return *r.MoveProof, nil
}

func (s *Service) askMove(ctx context.Context, dir, member, pack string, moves []protocol.PathMove, prove bool) (protocol.ExtractResult, error) {
	w, st, err := s.resolve(ctx, dir)
	if err != nil {
		return protocol.ExtractResult{}, err
	}
	if w.Extract == nil || !slices.Contains(w.ExactPacks, pack) {
		return protocol.ExtractResult{}, fmt.Errorf("the %s pack has no exact tier here to ask what a move edits", pack)
	}
	st.mu.Lock()
	env := packEnv(w, pack, st.env)
	st.mu.Unlock()
	files := make([]string, 0, len(moves))
	for _, m := range moves {
		files = append(files, m.From)
	}
	return w.Extract(ctx, pack, protocol.ExtractParams{Root: w.Root, Tier: "exact", Member: member, Files: files, Env: env, Moves: moves, Prove: prove})
}
