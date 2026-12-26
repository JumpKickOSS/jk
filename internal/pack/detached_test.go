package pack

import (
	"context"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/action/httpcache/cachetest"
	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/sched"
)

const graphStep = "lib:toy:compile"

// graphHome is a workspace whose member lib's compile writes a graph report.
func graphHome(t *testing.T, opts ...wsOpt) (*ws, *Plan) {
	t.Helper()
	w := newWS(t, []string{"toy"}, opts...)
	lib := w.member("lib", "toy", `{"graph":true}`, map[string]string{"src/a.txt": "pub fn a\n", "src/b.txt": "fn b\n"})
	return w, w.plan(lib)
}

func readReport(t *testing.T, c *action.Cache, k action.Key, remote bool) (string, error) {
	t.Helper()
	rc, _, err := OpenReport(context.Background(), c, k, remote)
	if err != nil {
		return "", err
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	return string(b), err
}

func lastRecord(t *testing.T, c *action.Cache, task string) *action.Record {
	t.Helper()
	r, err := c.LastFor(context.Background(), task)
	if err != nil || r == nil {
		t.Fatalf("no record for %s: %v", task, err)
	}
	return r
}

// A graph report is kept in a record of its own, never in the action's: the action's record is
// the same whether the run wrote facts or not, a restore lays none into the output tree, and the
// report is read from its record (under ReportKey of the action's key, its task's pointer naming
// the last one stored).
func TestGraphReportsAreKeptApart(t *testing.T) {
	ctx := context.Background()
	w, p := graphHome(t)
	if r := w.run(ctx, p); !r.Success || statuses(r)[graphStep] != "succeeded" {
		t.Fatalf("build: %v", statuses(r))
	}
	laid := filepath.Join(w.root, "ws", "target", "lib", "compile-graph.jsonl")
	if _, err := os.Stat(laid); !os.IsNotExist(err) {
		t.Errorf("the report is still in the output tree: %v", err)
	}
	rec := lastRecord(t, w.cache, graphStep)
	for name := range rec.Outputs {
		if strings.Contains(name, "graph") {
			t.Errorf("the action's record names the report: %s", name)
		}
	}
	if _, ok := rec.Derived["content:graph"]; ok {
		t.Error("the action's record holds the report's digest")
	}
	k := ReportKey(rec.Key, "graph", w.m.PackBuild("toy"))
	facts, err := readReport(t, w.cache, k, false)
	if err != nil || !strings.Contains(facts, `"path":"src/a.txt"`) || !strings.Contains(facts, `"path":"src/b.txt"`) {
		t.Fatalf("the report's record: %q, %v", facts, err)
	}
	if got := lastRecord(t, w.cache, ReportTask(graphStep, "graph")); got.Key != k {
		t.Errorf("the report task's pointer names %s, want %s", got.Key, k)
	}

	// The same action in a home whose compile writes no facts: the same result.
	bare, pb := graphHome(t, withEnv("JK_TOY_NO_FACTS=1"))
	if r := bare.run(ctx, pb); !r.Success {
		t.Fatalf("build without facts: %v", statuses(r))
	}
	other := lastRecord(t, bare.cache, graphStep)
	if other.Key != rec.Key || !maps.Equal(other.Outputs, rec.Outputs) || !maps.Equal(other.Derived, rec.Derived) {
		t.Errorf("the action's result differs with facts:\n%+v %v\n%+v %v", rec.Outputs, rec.Derived, other.Outputs, other.Derived)
	}
	if _, err := readReport(t, bare.cache, ReportKey(other.Key, "graph", bare.m.PackBuild("toy")), false); err == nil {
		t.Error("a run that wrote no facts kept a report")
	}

	// A restore lays the action's outputs down and no report.
	if err := os.RemoveAll(filepath.Join(w.root, "ws", "target", "lib")); err != nil {
		t.Fatal(err)
	}
	if r := w.run(ctx, p); statuses(r)[graphStep] != "cache-hit" {
		t.Fatalf("rebuild: %v", statuses(r))
	}
	if got := w.out("lib", "out/all.txt"); got == "" {
		t.Error("the restore laid nothing down")
	}
	if _, err := os.Stat(laid); !os.IsNotExist(err) {
		t.Errorf("the restore laid the report down: %v", err)
	}
}

// A hit from a remote cache fetches none of the action's graph reports: they come only when the
// graph asks for them, remote allowed.
func TestRemoteHitFetchesNoGraphReport(t *testing.T) {
	srv := cachetest.New()
	defer srv.Close()
	ctx := context.Background()
	a, pa := graphHome(t, withRemote(srv.URL, true))
	if r := a.run(ctx, pa); !r.Success {
		t.Fatalf("home A: %v", statuses(r))
	}
	flushUploads(t, a.cache)
	rec := lastRecord(t, a.cache, graphStep)
	k := ReportKey(rec.Key, "graph", a.m.PackBuild("toy"))
	rr, err := a.cache.Lookup(ctx, k, action.Want{LocalOnly: true})
	if err != nil || rr == nil || len(rr.Outputs) != 1 {
		t.Fatalf("home A's report record: %+v %v", rr, err)
	}
	var blob cas.Digest
	for _, o := range rr.Outputs {
		blob = o.Blob
	}
	if !slices.Contains(srv.RecordKeys(), k.String()) {
		t.Fatal("the report's record did not reach the service")
	}

	b, pb := graphHome(t, withRemote(srv.URL, false))
	if r := b.run(ctx, pb); !r.Success || statuses(r)[graphStep] != "cache-hit" {
		t.Fatalf("home B: %v, want a hit from the service", statuses(r))
	}
	store, err := cas.Open(filepath.Join(b.root, ".cache", "cas"))
	if err != nil {
		t.Fatal(err)
	}
	if store.Has(blob) {
		t.Fatal("the hit fetched the graph report")
	}
	if _, err := readReport(t, b.cache, k, false); err == nil {
		t.Error("a local read of the report found it")
	}
	if store.Has(blob) {
		t.Fatal("a local read fetched the graph report")
	}
	facts, err := readReport(t, b.cache, k, true)
	if err != nil || !strings.Contains(facts, `"path":"src/a.txt"`) {
		t.Fatalf("a read that may fetch: %q, %v", facts, err)
	}
	if !store.Has(blob) {
		t.Error("the fetched report is not kept")
	}
}

// A stateful action finds its last run's graph report at the output's path when it runs again
// (and keeps from it the facts of what it did not compile again); a forced run, which starts
// from no state, finds none, and neither does a run whose last report this disk no longer holds.
func TestAStatefulRunGetsItsLastReport(t *testing.T) {
	ctx := context.Background()
	w := newWS(t, []string{"toy"})
	lib := w.member("lib", "toy", `{"graph":true,"stateHint":true}`, map[string]string{"src/a.txt": "pub fn a\n", "src/b.txt": "fn b\n"})
	p := w.plan(lib)
	facts := func() string {
		t.Helper()
		k, ok, err := w.cache.PointerOf(ReportTask(graphStep, "graph"))
		if err != nil || !ok {
			t.Fatalf("no report: %v", err)
		}
		b, err := readReport(t, w.cache, k, false)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	from := func(b, src string) string {
		for _, l := range strings.Split(b, "\n") {
			if strings.Contains(l, `"path":"`+src+`"`) {
				_, f, _ := strings.Cut(l, `"from":"`)
				return strings.TrimSuffix(f, `"}`)
			}
		}
		return "none"
	}
	if r := w.run(ctx, p); !r.Success {
		t.Fatalf("build: %v", statuses(r))
	}
	if b := facts(); from(b, "src/a.txt") != "compile" || from(b, "src/b.txt") != "compile" {
		t.Fatalf("first run: %s", b)
	}
	w.write("lib", "src/a.txt", "pub fn a2\n")
	if r := w.run(ctx, p); !r.Success || statuses(r)[graphStep] != "succeeded" {
		t.Fatalf("after an edit: %v", statuses(r))
	}
	if b := facts(); from(b, "src/a.txt") != "compile" || from(b, "src/b.txt") != "kept" {
		t.Errorf("an incremental run did not keep the last report's facts: %s", b)
	}
	if _, err := os.Stat(filepath.Join(w.root, "ws", "target", "lib", "compile-graph.jsonl")); !os.IsNotExist(err) {
		t.Errorf("the report is left in the output tree: %v", err)
	}

	w.write("lib", "src/a.txt", "pub fn a3\n")
	x := w.m.Executor(p, RunOptions{Sink: w, Force: true})
	if r, err := w.s.Run(ctx, sched.Job{ID: "job", Graph: p.Graph, Runner: x, Cache: x, Mode: sched.KeepGoing}); err != nil || !r.Success {
		t.Fatalf("forced: %v %v", r, err)
	}
	if b := facts(); from(b, "src/b.txt") != "compile" {
		t.Errorf("a forced run was handed the last report: %s", b)
	}

	// The last report's record is gone: the next run is handed nothing.
	k, _, _ := w.cache.PointerOf(ReportTask(graphStep, "graph"))
	rr, _ := w.cache.Lookup(ctx, k, action.Want{LocalOnly: true})
	store, err := cas.Open(filepath.Join(w.root, ".cache", "cas"))
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range rr.Outputs {
		if err := store.Delete(o.Blob); err != nil {
			t.Fatal(err)
		}
	}
	w.write("lib", "src/a.txt", "pub fn a4\n")
	if r := w.run(ctx, p); !r.Success {
		t.Fatalf("after the report went: %v", statuses(r))
	}
	if b := facts(); from(b, "src/b.txt") != "compile" {
		t.Errorf("a run was handed a report this disk lacks: %s", b)
	}
}

// packFile writes the file version of pack toy's directory, with content: another build of it when
// that changes.
func (w *ws) packFile(content string) {
	w.t.Helper()
	if err := os.WriteFile(filepath.Join(w.root, "packs", "toy", "version"), []byte(content), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

// runFor is run for a job that is there for the graph's facts.
func (w *ws) runFor(ctx context.Context, p *Plan) *sched.Result {
	w.t.Helper()
	r, err := w.m.Run(ctx, w.s, "job", p, RunOptions{Sink: w, GraphReports: true}, nil, sched.KeepGoing)
	if err != nil {
		w.t.Fatal(err)
	}
	w.sayFailures(r)
	return r
}

// A graph report is of the build of the pack that wrote it. After an update of the pack that leaves
// an action's key as it was, its report is not found under the new build; a build takes the cached
// result all the same, and a job that is there for the facts runs the action, once, handing it no
// report of the older build. A pack built again to the same files is the same build.
func TestGraphReportOfAnotherBuildOfThePack(t *testing.T) {
	ctx := context.Background()
	w := newWS(t, []string{"toy"})
	w.packFile("1")
	lib := w.member("lib", "toy", `{"graph":true,"stateHint":true}`, map[string]string{"src/a.txt": "pub fn a\n", "src/b.txt": "fn b\n"})
	first := w.m.PackBuild("toy")
	if first == "" {
		t.Fatal("the pack's build has no name")
	}
	if r := w.run(ctx, w.plan(lib)); !r.Success {
		t.Fatalf("build: %v", statuses(r))
	}
	key := lastRecord(t, w.cache, graphStep).Key
	if _, err := readReport(t, w.cache, ReportKey(key, "graph", first), false); err != nil {
		t.Fatalf("the first build's report: %v", err)
	}
	if r := w.runFor(ctx, w.plan(lib)); statuses(r)[graphStep] != "cache-hit" {
		t.Fatalf("a job for facts that are there ran the compile again: %v", statuses(r))
	}

	w.restart(func() { w.packFile("1") }) // written anew, the same bytes
	if got := w.m.PackBuild("toy"); got != first {
		t.Errorf("the same files are another build: %s, was %s", got, first)
	}
	if r := w.runFor(ctx, w.plan(lib)); statuses(r)[graphStep] != "cache-hit" {
		t.Errorf("a pack built again to the same files made its facts anew: %v", statuses(r))
	}

	w.restart(func() { w.packFile("2") })
	second := w.m.PackBuild("toy")
	if second == first || second == "" {
		t.Fatalf("an updated pack is the same build: %q", second)
	}
	report := ReportKey(key, "graph", second)
	if r := w.run(ctx, w.plan(lib)); statuses(r)[graphStep] != "cache-hit" {
		t.Errorf("a build made the facts nobody asked it for: %v", statuses(r))
	}
	if b, err := readReport(t, w.cache, report, false); err == nil {
		t.Fatalf("the older build's report answers for the new one: %s", b)
	}
	if r := w.runFor(ctx, w.plan(lib)); statuses(r)[graphStep] != "succeeded" {
		t.Fatalf("a job for the facts took the cached compile without them: %v", statuses(r))
	}
	b, err := readReport(t, w.cache, report, false)
	if err != nil || strings.Contains(b, `"kept"`) || !strings.Contains(b, `"path":"src/b.txt"`) {
		t.Errorf("the new build's report holds the older one's facts, or is not there: %v\n%s", err, b)
	}
	if r := w.runFor(ctx, w.plan(lib)); statuses(r)[graphStep] != "cache-hit" {
		t.Errorf("the second job for the facts ran the compile again: %v", statuses(r))
	}
}

// While a host runs, its pack's build is the one it was started from, whatever is written into the
// pack's directory meanwhile: what it reads is not the new build's.
func TestPackBuildIsTheRunningHosts(t *testing.T) {
	ctx := context.Background()
	w, p := graphHome(t)
	w.packFile("1")
	h, err := w.m.Host("toy")
	if err != nil {
		t.Fatal(err)
	}
	h.Stop(ctx) // planned before the file was written
	if r := w.run(ctx, p); !r.Success {
		t.Fatalf("build: %v", statuses(r))
	}
	if _, err := h.Describe(ctx); err != nil {
		t.Fatal(err)
	}
	first := w.m.PackBuild("toy")
	w.packFile("2")
	if got := w.m.PackBuild("toy"); got != first {
		t.Errorf("the running host's build is %q after its files moved, was %q", got, first)
	}
	h.Stop(ctx)
	if got := w.m.PackBuild("toy"); got == first || got == "" {
		t.Errorf("the build after the host stopped is %q, the older one's is %q", got, first)
	}
}
