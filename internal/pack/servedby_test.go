package pack

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// servingHost is an in-process pack host whose descriptor says it serves its pool itself
// (WorkerLaunch.servedBy "host"): worker/hello and worker/execute arrive on its own connection.
type servingHost struct {
	hellos, executes atomic.Int32
	wanted           atomic.Int32   // worker/trim requests that said memory is wanted
	together         sync.WaitGroup // when a test adds to it: executions that wait for each other
	mu               sync.Mutex
	execs            []string
	slots            int  // the executions a worker accepts, when not as many as offered
	strays           bool // each execution also sends two events of one that is not running
}

func (h *servingHost) serve(ctx context.Context, rwc ioRWC) error {
	mux := rpc.NewMux()
	var conn *rpc.Conn
	ready := make(chan struct{})
	mux.Register("pack/describe", rpc.Typed(func(_ context.Context, _ protocol.DescribeParams) (protocol.Descriptor, error) {
		return protocol.Descriptor{Contract: protocol.ContractVersion, Pack: "one", Version: "1", Depth: protocol.DepthOwn, Resolution: "none",
			StepKinds: []protocol.StepKindDecl{{Kind: "one:make", Label: "make", Stage: "compile"}},
			Workers: []protocol.WorkerLaunch{{Pool: "tools", Argv: []string{"unused"}, ServedBy: "host", Reuse: "warm",
				Concurrency: 4, Memory: protocol.MemorySpec{DefaultBytes: 1 << 20}}}}, nil
	}))
	mux.Register("member/read", rpc.Typed(func(_ context.Context, p protocol.MemberReadParams) (protocol.MemberReadResult, error) {
		return protocol.MemberReadResult{Name: filepath.Base(p.Dir)}, nil
	}))
	mux.Register("plan/actions", rpc.Typed(func(_ context.Context, p protocol.PlanParams) (protocol.PlanResult, error) {
		var out protocol.PlanResult
		for _, m := range p.Members {
			out.Actions = append(out.Actions, protocol.Action{
				ID: m.Member + ":one:make", Member: m.Member, Kind: "one:make",
				Inputs:  []protocol.Input{{Role: "source", Glob: "src/**"}},
				Outputs: []protocol.OutputDecl{{Name: "out", Path: "out.txt", Kind: "file"}},
				Key:     protocol.KeyMaterial{Version: "1"},
				Run:     protocol.Run{Worker: &protocol.WorkerRun{Pool: "tools"}},
			})
		}
		return out, nil
	}))
	mux.Register("worker/hello", rpc.Typed(func(_ context.Context, p protocol.WorkerHelloParams) (protocol.WorkerHelloResult, error) {
		h.hellos.Add(1)
		if h.slots > 0 {
			p.Concurrency = h.slots
		}
		return protocol.WorkerHelloResult{Contract: protocol.ContractVersion, PID: os.Getpid(), Concurrency: p.Concurrency}, nil
	}))
	mux.Register("worker/execute", rpc.Typed(func(ctx context.Context, p protocol.ExecuteParams) (protocol.ExecuteResult, error) {
		h.executes.Add(1)
		h.mu.Lock()
		h.execs = append(h.execs, p.Exec)
		h.mu.Unlock()
		<-ready
		if h.slots > 0 {
			h.together.Done()
			h.together.Wait()
			_ = conn.Notify(ctx, protocol.MethodWorkerEvent, protocol.WorkerEvent{Exec: p.Exec, Type: "label", Text: "made for " + p.Action})
		}
		if h.strays {
			for range 2 {
				_ = conn.Notify(ctx, protocol.MethodWorkerEvent, protocol.WorkerEvent{Exec: "e999", Type: "diagnostic"})
			}
		}
		_ = conn.Notify(ctx, protocol.MethodWorkerEvent, protocol.WorkerEvent{Exec: p.Exec, Type: "label", Text: "made on the host"})
		if err := os.WriteFile(p.Outputs[0].Path, []byte("made\n"), 0o644); err != nil {
			return protocol.ExecuteResult{}, err
		}
		return protocol.ExecuteResult{Exec: p.Exec, Status: "succeeded"}, nil
	}))
	mux.Register("worker/trim", rpc.Typed(func(_ context.Context, p *protocol.TrimParams) (protocol.WorkerReport, error) {
		if p != nil && p.MemoryWanted {
			h.wanted.Add(1)
		}
		return protocol.WorkerReport{RSSBytes: 1 << 20}, nil
	}))
	mux.Register("pack/shutdown", rpc.Typed(func(_ context.Context, _ json.RawMessage) (struct{}, error) {
		return struct{}{}, nil
	}))
	conn = rpc.NewConn(rwc, rwc, rpc.Options{Handler: mux})
	close(ready)
	select {
	case <-conn.Done():
	case <-ctx.Done():
	}
	return nil
}

// TestHostServesItsPool: a pool whose launch says servedBy "host" starts no worker process: jkd
// says worker/hello and sends worker/execute on the host's own connection, routes the execution's
// worker/event to the step, and keeps the one worker warm for the next execution (one hello).
func TestHostServesItsPool(t *testing.T) {
	w := newWS(t, nil)
	h := &servingHost{}
	if err := w.m.RegisterInProcess(InProcess{Pack: "one", Host: h.serve}); err != nil {
		t.Fatal(err)
	}
	a := w.member("a", "one", `{}`, map[string]string{"src/x.txt": "x"})
	b := w.member("b", "one", `{}`, map[string]string{"src/y.txt": "y"})
	if r := w.run(context.Background(), w.plan(a, b)); !r.Success {
		t.Fatalf("run: %+v", r.Nodes)
	}
	if got := h.executes.Load(); got != 2 {
		t.Fatalf("the host ran %d executions, want 2", got)
	}
	if got := h.hellos.Load(); got != 1 {
		t.Errorf("worker/hello sent %d times, want once (one warm worker on the host)", got)
	}
	if l := w.labels("a:one:make"); len(l) == 0 || l[len(l)-1] != "made on the host" {
		t.Errorf("the execution's worker/event did not reach the step: %v", l)
	}
	if idle, busy := w.m.Workers(); idle+busy != 1 {
		t.Errorf("workers %d idle %d busy, want the one the host serves", idle, busy)
	}
}

// TestAStrayEventIsSaid: an event that names no running execution reaches no report, so jkd's log
// says it was dropped, once for the execution it names.
func TestAStrayEventIsSaid(t *testing.T) {
	var mu sync.Mutex
	var said []string
	w := newWS(t, nil, func(_ *ws, c *Config) {
		log := c.Logf
		c.Logf = func(f string, a ...any) {
			log(f, a...)
			if line := fmt.Sprintf(f, a...); strings.Contains(line, "dropped") {
				mu.Lock()
				said = append(said, line)
				mu.Unlock()
			}
		}
	})
	if err := w.m.RegisterInProcess(InProcess{Pack: "one", Host: (&servingHost{strays: true}).serve}); err != nil {
		t.Fatal(err)
	}
	if r := w.run(context.Background(), w.plan(w.member("a", "one", `{}`, map[string]string{"src/x.txt": "x"}))); !r.Success {
		t.Fatalf("run: %+v", r.Nodes)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(said) != 1 || !strings.Contains(said[0], "a diagnostic event of execution e999 was dropped") {
		t.Errorf("the log says %q, want once that e999's diagnostic was dropped", said)
	}
}

// TestHostServesSeveralWorkers: a host whose workers take one execution each serves two at once
// over its one connection, and each execution's worker/event reaches its own step. Both executions
// had the token "e2", and every event went to the worker served last: a suite's diagnostics and
// all it printed were dropped while another execution's worker was the last one up.
func TestHostServesSeveralWorkers(t *testing.T) {
	w := newWS(t, nil)
	h := &servingHost{slots: 1}
	h.together.Add(2)
	if err := w.m.RegisterInProcess(InProcess{Pack: "one", Host: h.serve}); err != nil {
		t.Fatal(err)
	}
	a := w.member("a", "one", `{}`, map[string]string{"src/x.txt": "x"})
	b := w.member("b", "one", `{}`, map[string]string{"src/y.txt": "y"})
	if r := w.run(context.Background(), w.plan(a, b)); !r.Success {
		t.Fatalf("run: %+v", r.Nodes)
	}
	if got := h.hellos.Load(); got != 2 {
		t.Fatalf("worker/hello sent %d times, want twice: the test proves nothing", got)
	}
	if h.execs[0] == h.execs[1] {
		t.Errorf("two executions on one connection are both %s", h.execs[0])
	}
	for _, id := range []string{"a:one:make", "b:one:make"} {
		if l := w.labels(id); !slices.Contains(l, "made for "+id) {
			t.Errorf("%s: its worker/event did not reach the step: %v", id, l)
		}
	}
}

// TestHostServedWorkerOfARestartedHost: the host that serves a pool stops between an execution's
// worker lease and its worker/execute (as a waiting memory lease asked an idle host to yield, on
// a retest under memory pressure): the execution runs on a worker of the restarted host instead
// of failing "worker one/tools was replaced by a restarted host". A host whose served worker is
// leased does not yield its memory meanwhile.
func TestHostServedWorkerOfARestartedHost(t *testing.T) {
	w := newWS(t, nil)
	h := &servingHost{}
	if err := w.m.RegisterInProcess(InProcess{Pack: "one", Host: h.serve}); err != nil {
		t.Fatal(err)
	}
	a := w.member("a", "one", `{}`, map[string]string{"src/x.txt": "x"})
	if r := w.run(context.Background(), w.plan(a)); !r.Success {
		t.Fatalf("first run: %+v", r.Nodes)
	}
	host, err := w.m.Host("one")
	if err != nil {
		t.Fatal(err)
	}
	var yielded, stopped atomic.Bool
	afterWorkerLease = func(wk *worker) {
		if !stopped.CompareAndSwap(false, true) {
			return
		}
		// The leased worker pins its host: the ledger's yield leaves it running.
		hostResident{host.current()}.Yield()
		yielded.Store(host.Status().Starts == 1 && host.Status().Inflight > 0)
		host.Stop(context.Background())
	}
	t.Cleanup(func() { afterWorkerLease = nil })
	b := w.member("b", "one", `{}`, map[string]string{"src/y.txt": "y"})
	if r := w.run(context.Background(), w.plan(b)); !r.Success {
		t.Fatalf("run after the host restarted: %+v", r.Nodes)
	}
	if !yielded.Load() {
		t.Errorf("an idle-memory yield stopped the host while its served worker was leased")
	}
	if got := h.executes.Load(); got != 2 {
		t.Errorf("the host ran %d executions, want 2 (the second on the restarted host)", got)
	}
	if got := host.Status().Starts; got != 2 {
		t.Errorf("host started %d times, want 2", got)
	}
}

// A busy host the lease ledger asks to yield exits only when its last request ends; meanwhile the
// pool it serves gives back what it keeps warm (worker/trim with memoryWanted), since the waiter
// needs the room now.
func TestABusyHostAskedToYieldGivesBackWhatItsPoolKeepsWarm(t *testing.T) {
	w := newWS(t, nil)
	h := &servingHost{}
	if err := w.m.RegisterInProcess(InProcess{Pack: "one", Host: h.serve}); err != nil {
		t.Fatal(err)
	}
	a := w.member("a", "one", `{}`, map[string]string{"src/x.txt": "x"})
	if r := w.run(context.Background(), w.plan(a)); !r.Success {
		t.Fatalf("run: %+v", r.Nodes)
	}
	host, err := w.m.Host("one")
	if err != nil {
		t.Fatal(err)
	}
	release, err := host.Hold(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	hostResident{host.current()}.Yield()
	if got := h.wanted.Load(); got != 1 {
		t.Errorf("%d memory-wanted trims reached the busy host's pool, want 1", got)
	}
	if !host.Status().Running {
		t.Error("the busy host stopped before its request ended")
	}
	release()
}
