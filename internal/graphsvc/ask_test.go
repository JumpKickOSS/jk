package graphsvc

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"jumpkick.build/jk/protocol"
)

// askSource is reportSource's workspace whose pack, its facts coming with its builds, answers
// graph/extract's refactoring questions only (Workspace.AskPacks).
type askSource struct {
	reportSource
	mu    sync.Mutex
	calls []protocol.ExtractParams
}

func (s *askSource) Workspace(ctx context.Context, dir string) (Workspace, error) {
	w, err := s.reportSource.Workspace(ctx, dir)
	w.AskPacks = []string{"java"}
	w.Extract = func(_ context.Context, pack string, p protocol.ExtractParams) (protocol.ExtractResult, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.calls = append(s.calls, p)
		return protocol.ExtractResult{Notes: []string{"asked " + pack}}, nil
	}
	return w, err
}

// A pack whose exact facts come with its builds is asked a type move (and a file move, a proof)
// through graph/extract, and never given a pass for facts; a pack that answers neither is not
// asked.
func TestAskPacksAnswerRefactoringsOnly(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeFile(t, root, "m/src/A.java", srcA)
	writeFile(t, root, "m/src/B.java", srcB)
	report := filepath.Join(root, "target", "m", "compile-graph.jsonl")
	writeReport(t, report, map[string]string{"src/A.java": srcA, "src/B.java": srcB})
	src := &askSource{reportSource: reportSource{root: root, report: report, listed: true}}
	s := newService(t, state, src, nil)
	ctx := context.Background()
	if _, err := s.Graph(ctx, root); err != nil {
		t.Fatal(err)
	}
	mv := protocol.TypeMove{Symbol: "java . . . A#", File: "m/src/A.java", To: "q.A"}
	for _, c := range []struct {
		pack, err string
	}{
		{"java", ""},
		{"other", "the other pack has no exact tier here to ask what a type move edits"},
	} {
		r, err := s.MoveTypeEdits(ctx, root, "m", c.pack, mv)
		switch {
		case c.err == "" && (err != nil || len(r.Notes) != 1 || r.Notes[0] != "asked java"):
			t.Errorf("%s: %v %+v", c.pack, err, r)
		case c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)):
			t.Errorf("%s: %v, want %q", c.pack, err, c.err)
		}
	}
	src.mu.Lock()
	defer src.mu.Unlock()
	if len(src.calls) != 1 || src.calls[0].MoveType == nil || *src.calls[0].MoveType != mv || src.calls[0].Root != root {
		t.Fatalf("calls %+v, want the one type move", src.calls)
	}
}
