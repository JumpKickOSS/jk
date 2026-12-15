package front

import (
	"context"
	"jumpkick.build/jk/internal/callform"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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

// A passing build does no graph work for a workspace that is not graph-active, on CI or off it:
// no index, no refresh, no anchors comparison, nothing on disk or in memory, and its results say
// in one line that no stale-anchor check ran and what starts one. Once a question made the
// workspace active, a build refreshes its graph, on CI as anywhere.
func TestABuildDoesGraphWorkOnlyForAGraphActiveWorkspace(t *testing.T) {
	cases := []struct {
		name  string
		env   map[string]string // the job's (its client's) environment
		asked bool              // a graph question came before the build
	}{
		{name: "nobody asked", env: map[string]string{}},
		{name: "CI, nobody asked", env: map[string]string{"CI": "true"}},
		{name: "no environment known"},
		{name: "a question asked", env: map[string]string{}, asked: true},
		{name: "CI, a question asked", env: map[string]string{"CI": "true"}, asked: true},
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
				if !svc.Active(root) {
					t.Fatal("a question did not make the workspace active")
				}
			}
			before := src.calls.Load()
			rec := &journal.Record{Workspace: root, BuildNumber: 1, Job: 7, Verb: "build", Status: protocol.JobSucceeded}
			text := a.forRun(rec, c.env, callform.MCP)
			if !c.asked {
				if n := src.calls.Load() - before; n != 0 {
					t.Errorf("the build resolved the workspace's graph %d times", n)
				}
				if svc.Indexed(root) {
					t.Error("the build left a graph in memory or on disk")
				}
				if left, _ := os.ReadDir(state); len(left) != 0 {
					t.Errorf("the build wrote graph state: %v", left)
				}
				md := anchors.Markdown(text)
				if !strings.Contains(md, "## Stale anchors not checked") || !strings.Contains(md, "jk code") {
					t.Errorf("the results do not say no stale-anchor check ran:\n%s", md)
				}
				return
			}
			if src.calls.Load() == before || text == notActive {
				t.Errorf("no graph work after the build (resolutions %d, text %q)", src.calls.Load()-before, text)
			}
		})
	}
}

// The results file's anchors section is decided when the run settles (the journal's tail):
// a workspace that is not graph-active gets "not checked" in the file as written, with no graph
// work; a graph-active one gets a section saying the check is running and naming the anchors
// file, which the check then writes whole beside both copies. A later run's settle takes the
// latest copy's anchors file away, an earlier run's late result never lands beside the later
// run's results, and a directory a jk clean removed is not made again.
func TestTheAnchorsSectionIsDecidedAtSettle(t *testing.T) {
	for _, asked := range []bool{false, true} {
		t.Run(map[bool]string{false: "not active", true: "active"}[asked], func(t *testing.T) {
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
			if asked {
				if err := svc.Activate(context.Background(), root); err != nil {
					t.Fatal(err)
				}
			}
			runDir := func(n int) string {
				d := filepath.Join(t.TempDir(), "runs", strconv.Itoa(n))
				if err := os.MkdirAll(d, 0o700); err != nil {
					t.Fatal(err)
				}
				return filepath.Join(d, journal.ResultsFile)
			}
			target := filepath.Join(root, "target")
			if err := os.MkdirAll(target, 0o755); err != nil {
				t.Fatal(err)
			}
			latest := filepath.Join(target, journal.ResultsFile)
			latestAnchors := filepath.Join(target, anchorsFile)
			// An earlier run's anchors file beside the latest copy.
			if err := os.WriteFile(latestAnchors, []byte("# Stale anchors after build 0\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			before := src.calls.Load()
			rec := &journal.Record{Workspace: root, BuildNumber: 1, Job: 7, Verb: "build", Status: protocol.JobSucceeded}
			own := runDir(1)
			md := a.resultsTail(rec, own, latest)
			if _, err := os.Stat(latestAnchors); !os.IsNotExist(err) {
				t.Errorf("the earlier run's anchors file stayed beside the new results (%v)", err)
			}
			if failed := a.resultsTail(&journal.Record{Workspace: root, BuildNumber: 1, Verb: "build", Status: protocol.JobFailed}, own, ""); failed != "" {
				t.Errorf("a failed run's tail: %q", failed)
			}
			if !asked {
				if !strings.Contains(md, "## Stale anchors not checked") || !strings.Contains(md, "jk code") {
					t.Errorf("tail of a run in a workspace nobody asked about:\n%s", md)
				}
				r := a.start(rec, nil)
				<-r.done
				if n := src.calls.Load() - before; n != 0 {
					t.Errorf("the run resolved the workspace's graph %d times", n)
				}
				return
			}
			if !strings.Contains(md, "## Stale anchors being checked") || !strings.Contains(md, "`"+latestAnchors+"`") {
				t.Errorf("tail of a graph-active run does not say the check runs and where its result goes:\n%s", md)
			}
			r := a.start(rec, nil)
			<-r.done
			if !r.checked {
				t.Fatalf("the check did not run")
			}
			a.writeAnchors(rec, r)
			for _, p := range []string{filepath.Join(filepath.Dir(own), anchorsFile), latestAnchors} {
				b, err := os.ReadFile(p)
				if err != nil || !strings.Contains(string(b), "# Stale anchors after build 1") || !strings.Contains(string(b), "## No stale anchors") {
					t.Errorf("%s: %v\n%s", p, err, b)
				}
			}

			// Build 2 settles before build 1's check would have finished: build 1's result goes
			// only beside its own copy.
			rec2 := &journal.Record{Workspace: root, BuildNumber: 2, Job: 8, Verb: "build", Status: protocol.JobSucceeded}
			a.resultsTail(rec2, runDir(2), latest)
			a.writeAnchors(rec, r)
			if _, err := os.Stat(latestAnchors); !os.IsNotExist(err) {
				t.Errorf("an earlier run's result landed beside a later run's results (%v)", err)
			}

			// A jk clean between the settle and the result: the directory stays gone.
			r2 := a.start(rec2, nil)
			<-r2.done
			if err := os.RemoveAll(target); err != nil {
				t.Fatal(err)
			}
			a.writeAnchors(rec2, r2)
			if _, err := os.Stat(target); !os.IsNotExist(err) {
				t.Errorf("the anchors file made the cleaned output directory again (%v)", err)
			}
		})
	}
}
