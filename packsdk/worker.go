package packsdk

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// Worker is a worker's handlers. Execute is required and may be called concurrently, up to the
// concurrency the worker accepted in worker/hello.
type Worker struct {
	// MaxConcurrency is the most executions the worker runs at once (0: as many as jkd offers).
	MaxConcurrency int
	// Runtime names what the worker runs on, for jkd's logs ("go1.27.3", "node-22.11.0").
	Runtime string
	// Hello, when set, sees worker/hello first (the memory budget, the network policy).
	Hello func(context.Context, protocol.WorkerHelloParams) error
	// Execute runs one action. The result's exec token is filled in; return a status of
	// "failed" for an action that failed, an error only for a request the worker could not serve.
	Execute func(context.Context, *Execution) (protocol.ExecuteResult, error)
	// Extract, when set, answers worker/extract: a pack's exact pass (its descriptor's
	// graph.worker names the worker's pool). An error answers the request with it.
	Extract func(context.Context, protocol.WorkerExtractParams) (protocol.ExtractResult, error)
	// Report, when set, is the worker's memory now; it is sent as worker/report about once a
	// second while an execution runs, and answers worker/trim (after Trim).
	Report func() protocol.WorkerReport
	// Trim gives memory back when jkd asks: with nothing in flight (an idle wait, or the run
	// that used the worker ended: p.RunEnded), keeping what makes the next execution fast; and
	// when memory is wanted (p.MemoryWanted), that too, even while executions run.
	Trim func(ctx context.Context, p protocol.TrimParams)
}

// Execution is one worker/execute: the parameters, and the events it reports while it runs.
type Execution struct {
	Params protocol.ExecuteParams
	conn   *rpc.Conn
	ctx    context.Context
}

func (x *Execution) emit(ev protocol.WorkerEvent) {
	ev.Exec = x.Params.Exec
	_ = x.conn.Notify(x.ctx, protocol.MethodWorkerEvent, ev)
}

// Lease asks jkd for bytes more memory for the processes this execution starts (worker/lease),
// for the reason why; it blocks until jkd grants it or refuses, and says which (and why not).
func (x *Execution) Lease(bytes int64, why string) (protocol.WorkerLeaseResult, error) {
	var r protocol.WorkerLeaseResult
	err := x.conn.Call(x.ctx, "worker/lease", protocol.WorkerLeaseParams{Exec: x.Params.Exec, Bytes: bytes, Why: why}, &r)
	return r, err
}

// Logins asks jkd for the logins of registries this execution's action declared (Action.Logins,
// worker/logins), to hand them to a client of the step's own by a channel no process listing shows
// (its memory, a pipe); jkd refuses a registry the action did not declare. Never put one in an
// output, an event, an argument or a variable.
func (x *Execution) Logins(refs []protocol.LoginRef) (protocol.WorkerLoginsResult, error) {
	var r protocol.WorkerLoginsResult
	err := x.conn.Call(x.ctx, "worker/logins", protocol.WorkerLoginsParams{Exec: x.Params.Exec, Logins: refs}, &r)
	return r, err
}

// Label says what the execution is doing now.
func (x *Execution) Label(text string) {
	x.emit(protocol.WorkerEvent{Type: protocol.WevLabel, Text: text})
}

// Progress says how far it is.
func (x *Execution) Progress(done, total int64) {
	x.emit(protocol.WorkerEvent{Type: protocol.WevProgress, Done: &done, Total: total})
}

// Output forwards one line of a tool's output ("stdout" or "stderr").
func (x *Execution) Output(stream, line string) {
	x.emit(protocol.WorkerEvent{Type: protocol.WevOutput, Stream: stream, Line: &line})
}

// Diagnostic reports a compiler message or a failed check.
func (x *Execution) Diagnostic(d protocol.Diagnostic) {
	x.emit(protocol.WorkerEvent{Type: protocol.WevDiagnostic, Diagnostic: &d})
}

// TestCase reports one test case's result as it finishes.
func (x *Execution) TestCase(r protocol.TestResult) {
	x.emit(protocol.WorkerEvent{Type: protocol.WevTestCase, Case: &r})
}

// TestContainer reports a finished container's counts.
func (x *Execution) TestContainer(c protocol.TestContainerResult) {
	x.emit(protocol.WorkerEvent{Type: protocol.WevTestContainer, Container: &c})
}

// OutputPath returns the path of the declared output name ("" when there is none).
func (x *Execution) OutputPath(name string) string {
	for _, o := range x.Params.Outputs {
		if o.Name == name {
			return o.Path
		}
	}
	return ""
}

// Inputs returns the materialised inputs of role (or with that name).
func (x *Execution) Inputs(role string) []protocol.MaterialInput {
	var out []protocol.MaterialInput
	for _, in := range x.Params.Inputs {
		if in.Role == role || in.Name == role {
			out = append(out, in)
		}
	}
	return out
}

// Environ is the environment of a process the worker starts for this execution: base (the
// worker's own environment, jkd's minimal one, when nil) with the action's toolchain activation
// applied, then its keyed variables set and its keyed-unset ones removed.
func (x *Execution) Environ(base []string) []string {
	if base == nil {
		base = os.Environ()
	}
	fold := func(s string) string {
		if runtime.GOOS == "windows" {
			return strings.ToUpper(s)
		}
		return s
	}
	env := map[string]string{}
	var order []string
	for _, kv := range base {
		k, v, _ := strings.Cut(kv, "=")
		if _, ok := env[fold(k)]; !ok {
			order = append(order, k)
		}
		env[fold(k)] = v
	}
	set := func(k, v string) {
		if _, ok := env[fold(k)]; !ok {
			order = append(order, k)
		}
		env[fold(k)] = v
	}
	del := func(k string) { delete(env, fold(k)) }
	if a := x.Params.Activate; a != nil {
		for _, k := range a.Unset {
			del(k)
		}
		for k, v := range a.Set {
			set(k, v)
		}
		if len(a.Path) > 0 {
			sep := string(os.PathListSeparator)
			parts := slices.Clone(a.Path)
			for _, p := range strings.Split(env[fold("PATH")], sep) {
				if p != "" && !slices.Contains(parts, p) {
					parts = append(parts, p)
				}
			}
			set("PATH", strings.Join(parts, sep))
		}
	}
	for k, v := range x.Params.Env {
		set(k, v)
	}
	for _, k := range x.Params.Unset {
		del(k)
	}
	out := make([]string, 0, len(env))
	for _, k := range order {
		if v, ok := env[fold(k)]; ok {
			out = append(out, k+"="+v)
			delete(env, fold(k))
		}
	}
	return out
}

// ServeWorker speaks the worker contract on rwc until jkd closes it, ctx ends, or
// worker/shutdown has been answered (after the executions in flight end).
func ServeWorker(ctx context.Context, rwc io.ReadWriteCloser, w Worker) error {
	if w.Execute == nil {
		return errors.New("packsdk: a worker needs Execute")
	}
	var inflight atomic.Int64
	var running sync.WaitGroup
	done := make(chan struct{})
	var once sync.Once
	m := rpc.NewMux()
	m.Register("worker/hello", rpc.Typed(func(ctx context.Context, p protocol.WorkerHelloParams) (protocol.WorkerHelloResult, error) {
		if err := CheckContract(p.Contract); err != nil {
			return protocol.WorkerHelloResult{}, rpc.Errorf(rpc.CodeVersionSkew, "%v", err)
		}
		if w.Hello != nil {
			if err := w.Hello(ctx, p); err != nil {
				return protocol.WorkerHelloResult{}, err
			}
		}
		n := max(1, p.Concurrency)
		if w.MaxConcurrency > 0 {
			n = min(n, w.MaxConcurrency)
		}
		return protocol.WorkerHelloResult{Contract: protocol.ContractVersion, PID: os.Getpid(), Runtime: w.Runtime, Concurrency: n}, nil
	}))
	m.Register("worker/execute", rpc.HandlerFunc(func(ctx context.Context, req *rpc.Request) (any, error) {
		x := &Execution{conn: req.Conn(), ctx: ctx}
		if err := req.Decode(&x.Params); err != nil {
			return nil, err
		}
		running.Add(1)
		inflight.Add(1)
		defer func() {
			inflight.Add(-1)
			running.Done()
		}()
		res, err := w.Execute(ctx, x)
		if err != nil {
			return nil, err
		}
		res.Exec = x.Params.Exec
		if res.Status == "" {
			res.Status = "succeeded"
		}
		return res, nil
	}))
	if w.Extract != nil {
		m.Register("worker/extract", rpc.HandlerFunc(func(ctx context.Context, req *rpc.Request) (any, error) {
			var p protocol.WorkerExtractParams
			if err := req.Decode(&p); err != nil {
				return nil, err
			}
			running.Add(1)
			inflight.Add(1)
			defer func() {
				inflight.Add(-1)
				running.Done()
			}()
			res, err := w.Extract(ctx, p)
			if err != nil {
				return nil, err
			}
			return sendFragments(ctx, req.Conn(), p.Exec, res, fragmentPartBytes)
		}))
	}
	m.Register("worker/trim", rpc.Typed(func(ctx context.Context, p *protocol.TrimParams) (protocol.WorkerReport, error) {
		if w.Trim != nil {
			var tp protocol.TrimParams
			if p != nil {
				tp = *p
			}
			w.Trim(ctx, tp)
		}
		r := protocol.WorkerReport{}
		if w.Report != nil {
			r = w.Report()
		}
		r.Inflight = int(inflight.Load())
		return r, nil
	}))
	m.Register("worker/shutdown", rpc.Typed(func(ctx context.Context, _ protocol.WorkerShutdownParams) (protocol.WorkerShutdownResult, error) {
		running.Wait()
		once.Do(func() { close(done) })
		return protocol.WorkerShutdownResult{}, nil
	}))
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var report func(*rpc.Conn)
	if w.Report != nil {
		report = func(c *rpc.Conn) {
			t := time.NewTicker(time.Second)
			defer t.Stop()
			for {
				select {
				case <-sctx.Done():
					return
				case <-c.Done():
					return
				case <-t.C:
					if n := inflight.Load(); n > 0 {
						r := w.Report()
						r.Inflight = int(n)
						_ = c.Notify(sctx, "worker/report", r)
					}
				}
			}
		}
	}
	conn := rpc.NewConn(rwc, rwc, rpc.Options{Handler: m, Closer: rwc})
	if report != nil {
		go report(conn)
	}
	select {
	case <-conn.Done():
	case <-sctx.Done():
		_ = conn.Close()
	case <-done:
		tctx, tcancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = conn.Shutdown(tctx)
		tcancel()
	}
	conn.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return nil
}

// RunWorker serves w on the process's channel and exits.
func RunWorker(w Worker) {
	serveChannel(func(c io.ReadWriteCloser) error { return ServeWorker(context.Background(), c, w) })
}

// ReportWriter writes a report in the neutral jk:jsonl format (protocol.ReportJSONL), which jkd
// reads itself (and, for an exec action, while it runs): one line per test case, container or
// diagnostic. A tool wrapped by an exec action writes it to the output the action declares as
// its report. It is safe for concurrent use.
type ReportWriter struct {
	mu sync.Mutex
	w  io.Writer
}

// NewReportWriter writes jk:jsonl lines to w (each written whole, so a reader tailing the file
// sees complete lines).
func NewReportWriter(w io.Writer) *ReportWriter { return &ReportWriter{w: w} }

func (r *ReportWriter) line(ev protocol.WorkerEvent) error {
	b, err := json.Marshal(reportLine(ev))
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	_, err = r.w.Write(append(b, '\n'))
	return err
}

// reportLine is a worker event without its exec token, as a jk:jsonl line holds it.
func reportLine(ev protocol.WorkerEvent) map[string]any {
	b, _ := json.Marshal(ev)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	delete(m, "exec")
	return m
}

// TestCase writes one case's result.
func (r *ReportWriter) TestCase(res protocol.TestResult) error {
	return r.line(protocol.WorkerEvent{Type: protocol.WevTestCase, Case: &res})
}

// TestContainer writes a finished container's counts.
func (r *ReportWriter) TestContainer(c protocol.TestContainerResult) error {
	return r.line(protocol.WorkerEvent{Type: protocol.WevTestContainer, Container: &c})
}

// Diagnostic writes one diagnostic.
func (r *ReportWriter) Diagnostic(d protocol.Diagnostic) error {
	return r.line(protocol.WorkerEvent{Type: protocol.WevDiagnostic, Diagnostic: &d})
}

// fragmentPartBytes bounds the fragments one fragments event carries: an answer whose fragments
// are more is sent as such events before its result (sendFragments), so that every message stays
// one line well under the framing's bound (64 MiB), which a large member's answer passes.
const fragmentPartBytes = 8 << 20

// sendFragments sends res's fragments ahead of its result as fragments events of at most part
// bytes each (one fragment alone may be more) when they are more than part in all, and returns the
// result without them; else res as it is. Writes are in order on the connection, so jkd has every
// event before the result.
func sendFragments(ctx context.Context, conn *rpc.Conn, exec string, res protocol.ExtractResult, part int) (protocol.ExtractResult, error) {
	total := 0
	for _, f := range res.Fragments {
		total += len(f)
	}
	if total <= part {
		return res, nil
	}
	frags := res.Fragments
	for len(frags) > 0 {
		n, size := 1, len(frags[0])
		for n < len(frags) && size+len(frags[n]) <= part {
			size += len(frags[n])
			n++
		}
		if err := conn.Notify(ctx, protocol.MethodWorkerEvent, protocol.WorkerEvent{Exec: exec, Type: protocol.WevFragments, Fragments: frags[:n]}); err != nil {
			return protocol.ExtractResult{}, err
		}
		frags = frags[n:]
	}
	res.Fragments = nil
	return res, nil
}
