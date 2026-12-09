package front

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"jumpkick.build/jk/internal/anchors"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/protocol"
)

// countingSource is a one-member workspace with syntactic facts only; calls counts every
// resolution of it, the first step of any graph work (an index, a refresh, a question).
type countingSource struct {
	root  string
	calls atomic.Int64
}

func (c *countingSource) Workspace(context.Context, string) (graphsvc.Workspace, error) {
	c.calls.Add(1)
	return graphsvc.Workspace{Root: c.root, Members: []graphsvc.Member{{Dir: ".", Packs: []string{"go"}}}}, nil
}

// A passing build whose client's environment says CI does no graph work for a workspace nobody
// asked a graph question about: no first index, no refresh, no anchors comparison, nothing on
// disk or in memory. Once a question was asked, a CI build refreshes as any other; off CI the
// first passing build starts the graph, as before.
func TestCIBuildDoesNoGraphWorkNobodyAskedFor(t *testing.T) {
	cases := []struct {
		name   string
		env    map[string]string // the job's (its client's) environment
		noted  bool              // the job was noted as a CI run when it started (an MCP verdict reads that)
		asked  bool              // a graph question came before the build
		wantGo bool              // the build leads to graph work
	}{
		{name: "CI, nobody asked", env: map[string]string{"CI": "true"}},
		{name: "CI=1, nobody asked", env: map[string]string{"CI": "1"}},
		{name: "noted CI, verdict without environment", noted: true},
		{name: "CI, a question asked", env: map[string]string{"CI": "true"}, asked: true, wantGo: true},
		{name: "CI=false", env: map[string]string{"CI": "false"}, wantGo: true},
		{name: "off CI", env: map[string]string{}, wantGo: true},
		{name: "no environment known", wantGo: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			for name, text := range map[string]string{"go.mod": "module m\n", "a.go": "package m\n\nfunc Hello() {}\n"} {
				if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			state := t.TempDir()
			src := &countingSource{root: root}
			svc := graphsvc.New(graphsvc.Config{StateDir: state}, src)
			t.Cleanup(func() { svc.Close() })
			a := newAnchorPush(anchors.NewService(state), svc)
			if c.asked {
				if _, err := (&graphs{svc: svc}).reader().GraphUsages(context.Background(), protocol.GraphUsagesParams{Dir: root, Query: "Hello"}); err != nil {
					t.Fatal(err)
				}
				if !svc.Indexed(root) {
					t.Fatal("a question left no graph")
				}
			}
			before := src.calls.Load()
			const job = 7
			if c.noted {
				a.noteCI(job)
			}
			rec := &journal.Record{Workspace: root, BuildNumber: 1, Job: job, Verb: "build", Status: protocol.JobSucceeded}
			_ = a.forRun(rec, c.env)
			a.firsts.Wait() // a first index started in the background has ended
			if !c.wantGo {
				if n := src.calls.Load() - before; n != 0 {
					t.Errorf("the build resolved the workspace's graph %d times", n)
				}
				if svc.Indexed(root) {
					t.Error("the build left a graph in memory or on disk")
				}
				if left, _ := os.ReadDir(state); len(left) != 0 {
					t.Errorf("the build wrote graph state: %v", left)
				}
				return
			}
			if src.calls.Load() == before || !svc.Indexed(root) {
				t.Errorf("no graph work after the build (resolutions %d, indexed %v)", src.calls.Load()-before, svc.Indexed(root))
			}
		})
	}
}
