package pack

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// askingWorker is an in-process worker whose executions ask jkd for a document (fetch/get) and
// send one (fetch/put). An execution's spec says whether to name itself in them, and its two
// channels hold it at the asking: started says it runs, ask lets it go on.
type askingWorker struct {
	started, ask chan struct{}
}

func (a askingWorker) serve(ctx context.Context, rwc ioRWC) error {
	mux := rpc.NewMux()
	var conn *rpc.Conn
	ready := make(chan struct{})
	mux.Register("worker/hello", rpc.Typed(func(_ context.Context, p protocol.WorkerHelloParams) (protocol.WorkerHelloResult, error) {
		return protocol.WorkerHelloResult{Contract: protocol.ContractVersion, Runtime: "asking", Concurrency: p.Concurrency}, nil
	}))
	mux.Register("worker/execute", rpc.Typed(func(ctx context.Context, p protocol.ExecuteParams) (protocol.ExecuteResult, error) {
		<-ready
		token := p.Exec
		if string(p.Spec) == `"unnamed"` {
			token = ""
		}
		a.started <- struct{}{}
		<-a.ask
		var got protocol.FetchResult
		if err := conn.Call(ctx, "fetch/get", protocol.FetchParams{URL: "https://repo.example/a.pom", Realm: "corp", Token: token}, &got); err != nil {
			return protocol.ExecuteResult{}, err
		}
		var put protocol.PutResult
		if err := conn.Call(ctx, "fetch/put", protocol.PutParams{URL: "https://repo.example/b.pom", Realm: "corp", Path: "/b.pom", Token: token}, &put); err != nil {
			return protocol.ExecuteResult{}, err
		}
		return protocol.ExecuteResult{Exec: p.Exec, Status: "succeeded", Outputs: []protocol.ProducedOutput{{Name: got.Path, Digest: fmt.Sprint(put.Status)}}}, nil
	}))
	mux.Register("worker/shutdown", rpc.Typed(func(context.Context, json.RawMessage) (struct{}, error) { return struct{}{}, nil }))
	conn = rpc.NewConn(rwc, rwc, rpc.Options{Handler: mux})
	close(ready)
	select {
	case <-conn.Done():
	case <-ctx.Done():
	}
	return nil
}

// The worker pools are the daemon's: one warm worker runs executions of every workspace. What an
// execution fetches or sends is answered by the workspace it runs for (its repositories, logins
// and offline setting), not by the workspace that started the process; a request that names no
// execution is answered only while every running one is of one workspace.
func TestAWorkersFetchIsAnsweredByTheWorkspaceItRunsFor(t *testing.T) {
	pools := NewPools()
	ctx, cancel := context.WithTimeout(context.Background(), hungAfter)
	defer cancel()
	a := askingWorker{started: make(chan struct{}, 2), ask: make(chan struct{})}
	caches := filepath.Join(t.TempDir(), "packs")
	launch := protocol.WorkerLaunch{Pool: "ask", Reuse: "warm", Concurrency: 4, Memory: protocol.MemorySpec{DefaultBytes: 1 << 20}}
	statuses := map[string]int{"one": 201, "two": 202, "off": 203} // a put's answer says whose it is
	workspace := func(name string, offline bool) *ws {
		w := newWS(t, nil, func(_ *ws, c *Config) {
			c.Pools, c.PackCaches, c.Offline = pools, caches, offline
			c.Fetch = func(context.Context, string, protocol.FetchParams) (protocol.FetchResult, error) {
				return protocol.FetchResult{Path: name}, nil
			}
			c.Put = func(context.Context, protocol.PutParams) (protocol.PutResult, error) {
				return protocol.PutResult{Status: statuses[name]}, nil
			}
		})
		if err := w.m.RegisterInProcess(InProcess{Pack: "asks", Host: (&resolvingHost{}).serve, Workers: map[string]Serve{"ask": a.serve}}); err != nil {
			t.Fatal(err)
		}
		return w
	}
	one, two, off := workspace("one", false), workspace("two", false), workspace("off", true)

	type answer struct {
		by, put string
		err     error
	}
	// run leases the pool's worker for w and executes on it, up to the point where it asks.
	var procs []*worker
	run := func(w *ws, spec string) <-chan answer {
		t.Helper()
		h, err := w.m.Host("asks")
		if err != nil {
			t.Fatal(err)
		}
		lease, err := w.m.workerFor(ctx, h, launch, "", 1<<20, 0, nil)
		if err != nil {
			t.Fatal(err)
		}
		procs = append(procs, lease.Worker())
		out := make(chan answer, 1)
		go func() {
			defer lease.Done(true)
			r, err := lease.Worker().execute(ctx, protocol.ExecuteParams{Action: "x", Spec: json.RawMessage(spec), Offline: w.m.cfg.Offline}, nil, nil, nil, callJob{by: w.m})
			if err != nil {
				out <- answer{err: err}
				return
			}
			out <- answer{by: r.Outputs[0].Name, put: r.Outputs[0].Digest}
		}()
		select {
		case <-a.started:
		case <-ctx.Done():
			t.Fatal("the execution did not start")
		}
		return out
	}
	want := func(out <-chan answer, by string) {
		t.Helper()
		if r := <-out; r.err != nil || r.by != by {
			t.Errorf("fetch/get answered by %q (%v), want workspace %s", r.by, r.err, by)
		} else if r.put != fmt.Sprint(statuses[by]) {
			t.Errorf("fetch/put answered with %s, want workspace %s's %d", r.put, by, statuses[by])
		}
	}
	refused := func(out <-chan answer, why string) {
		t.Helper()
		if r := <-out; r.err == nil || !strings.Contains(r.err.Error(), why) {
			t.Errorf("answered by %q (%v), want a refusal: %s", r.by, r.err, why)
		}
	}

	// One after the other, then both at once, on the worker workspace one started.
	r1 := run(one, `"named"`)
	a.ask <- struct{}{}
	want(r1, "one")
	r2 := run(two, `"named"`)
	a.ask <- struct{}{}
	want(r2, "two")
	r1, r2 = run(one, `"named"`), run(two, `"named"`)
	a.ask <- struct{}{}
	a.ask <- struct{}{}
	want(r2, "two")
	want(r1, "one")

	// Naming no execution: the only workspace running is the one it is for; two are a guess.
	r2 = run(two, `"unnamed"`)
	a.ask <- struct{}{}
	want(r2, "two")
	r1, r2 = run(one, `"unnamed"`), run(two, `"unnamed"`)
	a.ask <- struct{}{}
	refused(r1Or(r1, r2), "several workspaces")
	a.ask <- struct{}{}

	// An offline workspace's execution sends nothing through a worker an online one started.
	r3 := run(off, `"named"`)
	a.ask <- struct{}{}
	refused(r3, "offline")

	for _, w := range procs {
		if w != procs[0] {
			t.Fatal("the workspaces ran on two workers: the test shows nothing")
		}
	}
}

// r1Or is the first answer of two.
func r1Or[T any](a, b <-chan T) <-chan T {
	out := make(chan T, 1)
	select {
	case v := <-a:
		out <- v
	case v := <-b:
		out <- v
	}
	return out
}
