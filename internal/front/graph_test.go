package front

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/mcp"
	"jumpkick.build/jk/protocol"
)

// gatedSource is a one-member workspace whose exact pass waits for gate.
type gatedSource struct {
	root string
	gate chan struct{}
}

func (g *gatedSource) Workspace(ctx context.Context, dir string) (graphsvc.Workspace, error) {
	return graphsvc.Workspace{Root: g.root, Members: []graphsvc.Member{{Dir: ".", Packs: []string{"go"}}}, ExactPacks: []string{"go"},
		Extract: func(ctx context.Context, pack string, p protocol.ExtractParams) (protocol.ExtractResult, error) {
			return protocol.ExtractResult{}, nil
		},
		ExtractFragments: func(ctx context.Context, pack string, p protocol.ExtractParams) (graphsvc.Typed, bool, error) {
			select {
			case <-g.gate:
			case <-ctx.Done():
				return graphsvc.Typed{}, true, ctx.Err()
			}
			src, err := os.ReadFile(filepath.Join(g.root, "a.go"))
			if err != nil {
				return graphsvc.Typed{}, true, err
			}
			f := &graph.Fragment{Unit: "m", Tier: graph.Exact, Extractor: "fake", Version: "1",
				Files: []graph.File{{Path: "a.go", Digest: graph.Digest(src), Kind: "code"}},
				Decls: []graph.Decl{{Symbol: "go gomod m . `m`/Hello().", Kind: graph.KindFunction, Name: "Hello",
					Span: graph.SpanOn(3, 6, 11), Extent: graph.SpanOn(3, 1, 11)}}}
			f.Canonicalize()
			return graphsvc.Typed{Fragments: []*graph.Fragment{f}}, true, nil
		}}, nil
}

// A question answers at once from syntactic facts while the exact pass runs, says so in every
// form (tier, passes, the note's one line, status), and is exact once the pass lands.
func TestGraphAnswersWithoutWaitingForTheExactPass(t *testing.T) {
	root := t.TempDir()
	for name, text := range map[string]string{"go.mod": "module m\n", "a.go": "package m\n\nfunc Hello() {}\n\nfunc use() { Hello() }\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	src := &gatedSource{root: root, gate: make(chan struct{})}
	svc := graphsvc.New(graphsvc.Config{StateDir: t.TempDir()}, src)
	t.Cleanup(func() { svc.Close() })
	g := &graphs{svc: svc}
	r := g.reader()
	ctx := context.Background()

	// The exact pass cannot land while the gate is shut, so a question that waited for it would
	// never return: answering at all is the claim. No wall-clock budget for the answer (a loaded
	// Windows runner took 3.7 s for the refresh and the service's designed short look, which
	// take ~0.26 s here); the deadline below only turns a hang into a failure.
	type answer struct {
		u   protocol.GraphUsagesResult
		err error
	}
	first := make(chan answer, 1)
	go func() {
		u, err := r.GraphUsages(ctx, protocol.GraphUsagesParams{Dir: root, Query: "Hello"})
		first <- answer{u, err}
	}()
	var u protocol.GraphUsagesResult
	select {
	case a := <-first:
		if a.err != nil {
			t.Fatal(a.err)
		}
		u = a.u
	case <-time.After(2 * time.Minute):
		t.Fatal("the first question did not answer while the exact pass was held: it waits for the pass")
	}
	if u.Tier != "syntactic" || len(u.Passes) != 1 || !u.Passes[0].First || u.Complete {
		t.Errorf("first answer: tier %q passes %+v complete %v", u.Tier, u.Passes, u.Complete)
	}
	if !strings.HasPrefix(u.Note, "tier syntactic") || !strings.Contains(u.Note, "ask again") {
		t.Errorf("note %q", u.Note)
	}
	mv, err := g.Graph(ctx, root)
	if err != nil || mv.Tier != "syntactic" || !strings.Contains(mv.Note, "for the type-checked answer") {
		t.Errorf("MCP view tier %q note %q err %v", mv.Tier, mv.Note, err)
	}
	st, err := g.status(ctx, root, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if st.Tier != "syntactic" || len(st.Members) != 1 || st.Members[0].Pass == nil || !strings.HasPrefix(st.Members[0].Note, "exact pass ") {
		t.Errorf("status during the pass: %+v", st)
	}

	close(src.gate)
	st, err = g.status(ctx, root, nil, true) // refresh waits for the passes
	if err != nil {
		t.Fatal(err)
	}
	if st.Tier != "exact" || st.Members[0].Pass != nil || !st.Members[0].Exact {
		t.Errorf("status after the pass: %+v", st)
	}
	u, err = r.GraphUsages(ctx, protocol.GraphUsagesParams{Dir: root, Query: "Hello"})
	if err != nil || u.Tier != "exact" || len(u.Passes) != 0 || u.AskAgainMs != 0 || u.Note != "tier exact: type-checked facts" {
		t.Errorf("answer after the pass: tier %q passes %+v note %q err %v", u.Tier, u.Passes, u.Note, err)
	}
}

// An agent's graph question carries its call's environment (mcp.EnvOf), as jk code carries its
// shell's: the workspace's passes, and the builds jkd starts for the graph, run in it. One with
// none keeps the last asker's.
func TestGraphQuestionCarriesTheAgentsEnvironment(t *testing.T) {
	root := t.TempDir()
	for name, text := range map[string]string{"go.mod": "module m\n", "a.go": "package m\n\nfunc Hello() {}\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	src := &gatedSource{root: root, gate: make(chan struct{})}
	close(src.gate)
	svc := graphsvc.New(graphsvc.Config{StateDir: t.TempDir()}, src)
	t.Cleanup(func() { svc.Close() })
	g := &graphs{svc: svc}
	agent := map[string]string{"GOFLAGS": "-tags=agent", "GOMODCACHE": "/agent/mod"}
	for _, tc := range []struct {
		name string
		ctx  context.Context
		want map[string]string
	}{
		{"none yet", context.Background(), nil},
		{"the agent's", mcp.WithEnv(context.Background(), agent), agent},
		{"none: the last asker's", context.Background(), agent},
	} {
		if _, err := g.Graph(tc.ctx, root); err != nil {
			t.Fatal(err)
		}
		if got := svc.Env(root); !maps.Equal(got, tc.want) {
			t.Errorf("%s: the graph's environment %v, want %v", tc.name, got, tc.want)
		}
	}
}
