package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/protocol"
)

func TestHandshake(t *testing.T) {
	h := startDaemon(t, func(c *Config) { c.BuildID = "abc"; c.Packs = []string{"go"} })
	tests := []struct {
		name     string
		version  string
		purpose  string
		wantSkew bool
	}{
		{"connect same version", testVersion, protocol.PurposeConnect, false},
		{"connect other version", "9.9.8", protocol.PurposeConnect, true},
		{"probe other version", "9.9.8", protocol.PurposeProbe, false},
		{"probe no version", "", protocol.PurposeProbe, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), hungAfter)
			defer cancel()
			conn, hr, err := transport.Dial(ctx, transport.DialOptions{Home: h.home, Version: tt.version, Purpose: tt.purpose})
			if tt.wantSkew {
				var re *rpc.Error
				if !errors.As(err, &re) || re.Code != rpc.CodeVersionSkew {
					t.Fatalf("err = %v, want version-skew", err)
				}
				var data struct{ DaemonVersion string }
				if json.Unmarshal(re.Data, &data); data.DaemonVersion != testVersion {
					t.Fatalf("skew data %s", re.Data)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if hr.Version != testVersion || hr.PID != os.Getpid() || hr.Draining {
				t.Fatalf("hello result %+v", hr)
			}
			if tt.purpose == protocol.PurposeConnect && (hr.BuildID != "abc" || len(hr.Packs) != 1) {
				t.Fatalf("connect result lacks build id or packs: %+v", hr)
			}
			if err := conn.Call(ctx, "ping", nil, nil); err != nil {
				t.Fatalf("ping: %v", err)
			}
		})
	}
}

func TestHelloFirstAndProbeLimits(t *testing.T) {
	h := startDaemon(t, nil)
	nc, err := transport.Connect(context.Background(), h.home, "")
	if err != nil {
		t.Fatal(err)
	}
	conn := rpc.NewConn(nc, nc, rpc.Options{})
	defer conn.Close()
	ctx := context.Background()
	if err := conn.Call(ctx, "ping", nil, nil); !rpc.IsCode(err, rpc.CodeInvalidRequest) {
		t.Fatalf("ping before hello: %v", err)
	}
	if err := conn.Call(ctx, "hello", protocol.HelloParams{Purpose: protocol.PurposeProbe}, nil); err != nil {
		t.Fatal(err)
	}
	if err := conn.Call(ctx, "job/submit", selftest("x", SelftestArgs{}, false), nil); !rpc.IsCode(err, rpc.CodeUnsupported) {
		t.Fatalf("submit on probe: %v", err)
	}
	var st protocol.StatusResult
	if err := conn.Call(ctx, "daemon/status", nil, &st); err != nil || st.Version != testVersion {
		t.Fatalf("status on probe: %v %+v", err, st)
	}
	if err := conn.Call(ctx, "hello", protocol.HelloParams{Purpose: "bogus"}, nil); !rpc.IsCode(err, rpc.CodeInvalidParams) {
		t.Fatalf("bogus purpose: %v", err)
	}
}

func TestSubmitStream(t *testing.T) {
	h := startDaemon(t, nil)
	c := h.dial()
	tests := []struct {
		name   string
		args   SelftestArgs
		status protocol.JobStatus
		// events: job-started, plan, member-started, steps*(started, outputs, finished), member-finished, job-finished
		events int
	}{
		{"three steps", SelftestArgs{Steps: 3}, protocol.JobSucceeded, 5 + 3*2},
		{"output lines", SelftestArgs{Steps: 2, Output: []string{"a", "b"}}, protocol.JobSucceeded, 5 + 2*4},
		{"failing", SelftestArgs{Steps: 2, Fail: true}, protocol.JobFailed, 5 + 2*2},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			origin := "o" + string(rune('a'+i))
			out := call[protocol.JobOutcome](t, c, "job/submit", selftest(origin, tt.args, false))
			if out.Status != tt.status {
				t.Fatalf("status %s, want %s (%+v)", out.Status, tt.status, out)
			}
			// Every event precedes the response: they are all here already.
			evs := c.events(out.Job)
			checkStream(t, evs, origin)
			if len(evs) != tt.events {
				t.Fatalf("%d events, want %d: %s", len(evs), tt.events, types(evs))
			}
			fin := evs[len(evs)-1].(*protocol.JobFinished)
			if fin.Outcome.Status != tt.status || fin.Outcome.Job != out.Job {
				t.Fatalf("job-finished outcome %+v", fin.Outcome)
			}
		})
	}
}

func TestUnknownVerbWithoutRunner(t *testing.T) {
	h := startDaemon(t, nil)
	c := h.dial()
	err := c.conn.Call(context.Background(), "job/submit", protocol.SubmitParams{Origin: "x", Verb: "build", Dir: "/w"}, nil)
	if !rpc.IsCode(err, rpc.CodeUnsupported) {
		t.Fatalf("err = %v", err)
	}
	err = c.conn.Call(context.Background(), "project/info", protocol.ProjectInfoParams{Dir: "/w"}, nil)
	if !rpc.IsCode(err, rpc.CodeUnsupported) {
		t.Fatalf("project/info err = %v", err)
	}
}

func TestRunnerPanicFailsJob(t *testing.T) {
	h := startDaemon(t, func(c *Config) {
		c.Runner = RunnerFunc(func(ctx context.Context, j *Job, emit func(protocol.JobEvent)) (protocol.JobOutcome, error) {
			emit(&protocol.Note{Text: "about to fail"})
			panic("boom")
		})
	})
	c := h.dial()
	out := call[protocol.JobOutcome](t, c, "job/submit", protocol.SubmitParams{Origin: "p", Verb: "build", Dir: "/w"})
	if out.Status != protocol.JobFailed || out.Error == nil || !strings.Contains(out.Error.Message, "boom") {
		t.Fatalf("outcome %+v", out)
	}
	checkStream(t, c.events(out.Job), "p")
}

func TestCancelSubmitRequest(t *testing.T) {
	h := startDaemon(t, nil)
	c := h.dial()
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() {
		errc <- c.conn.Call(ctx, "job/submit", selftest("c1", SelftestArgs{Steps: 2, Block: true}, false), nil)
	}()
	started := c.waitEvent(t, 1, func(e protocol.JobEvent) bool {
		s, ok := e.(*protocol.StepStarted)
		return ok && s.Step == "s2"
	})
	_ = started
	cancel() // Ctrl-C: $/cancel of the submit
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Fatalf("submit err = %v", err)
	}
	// The job was cancelled, and its events still reached this client in order.
	fin := c.waitEvent(t, 1, ofType(protocol.EvJobFinished)).(*protocol.JobFinished)
	if fin.Outcome.Status != protocol.JobCancelled {
		t.Fatalf("outcome %+v", fin.Outcome)
	}
	checkStream(t, c.events(1), "c1")
}

func TestJobCancel(t *testing.T) {
	h := startDaemon(t, nil)
	c := h.dial()
	a := call[protocol.JobOutcome](t, c, "job/submit", selftest("a", SelftestArgs{Steps: 1, Block: true}, true))
	b := call[protocol.JobOutcome](t, c, "job/submit", selftest("b", SelftestArgs{Steps: 1, Block: true}, true))
	if a.Status != protocol.JobDetached {
		t.Fatalf("detached submit answered %+v", a)
	}
	other := protocol.SubmitParams{Origin: "o", Verb: VerbSelftest, Dir: "/elsewhere", Args: json.RawMessage(`{"block":true,"steps":1}`), Detach: true}
	o := call[protocol.JobOutcome](t, c, "job/submit", other)

	tests := []struct {
		name string
		p    protocol.CancelParams
		want protocol.CancelResult
	}{
		{"unknown job", protocol.CancelParams{Job: 99}, protocol.CancelResult{Note: "unknown or already finished job"}},
		{"idle dir", protocol.CancelParams{Dir: "/nothing"}, protocol.CancelResult{Note: "no running jobs for dir"}},
		{"by id", protocol.CancelParams{Job: o.Job}, protocol.CancelResult{Jobs: []int64{o.Job}, Cancelled: true}},
		{"by dir", protocol.CancelParams{Dir: "/work"}, protocol.CancelResult{Jobs: []int64{a.Job, b.Job}, Cancelled: true}},
		{"again", protocol.CancelParams{Job: o.Job}, protocol.CancelResult{Note: "unknown or already finished job"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := call[protocol.CancelResult](t, c, "job/cancel", tt.p)
			if tt.name == "again" {
				// The first cancel's job must have settled first.
				out := call[protocol.JobOutcome](t, c, "job/attach", protocol.AttachParams{Job: o.Job, FromSeq: 1 << 40})
				if out.Status != protocol.JobCancelled {
					t.Fatalf("cancelled job outcome %+v", out)
				}
				got = call[protocol.CancelResult](t, c, "job/cancel", tt.p)
			}
			gb, _ := json.Marshal(got)
			wb, _ := json.Marshal(tt.want)
			if string(gb) != string(wb) {
				t.Fatalf("got %s, want %s", gb, wb)
			}
		})
	}
	if err := c.conn.Call(context.Background(), "job/cancel", protocol.CancelParams{}, nil); !rpc.IsCode(err, rpc.CodeInvalidParams) {
		t.Fatalf("empty cancel: %v", err)
	}
}

// TestJobDirIsReal: a job submitted from a directory reached through a symbolic link takes the
// directory by its real path, as jkd names a workspace (its job-started record names it so), and
// a cancel by either spelling of the directory finds it.
func TestJobDirIsReal(t *testing.T) {
	real := filepath.Join(t.TempDir(), "real")
	if err := os.MkdirAll(filepath.Join(real, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	err := os.Symlink(real, link)
	if err != nil && runtime.GOOS == "windows" {
		err = osfile.MakeJunction(real, link) // a symbolic link takes a privilege there
	}
	if err != nil {
		t.Skipf("no symbolic links or junctions here: %v", err)
	}
	real = osfile.RealPath(real)
	h := startDaemon(t, func(c *Config) {
		c.Secrets = func(j *Job) *secrets.Set {
			if want := filepath.Join(link, "app"); j.Given != want || j.Dir != filepath.Join(real, "app") {
				t.Errorf("the job's directory is %s, given as %s; want it given as %s", j.Dir, j.Given, want)
			}
			return nil
		}
	})
	c := h.dial()
	for _, tt := range []struct{ name, cancel string }{{"cancel through the link", link}, {"cancel by the real path", real}} {
		t.Run(tt.name, func(t *testing.T) {
			p := selftest("l", SelftestArgs{Steps: 1, Block: true}, true)
			p.Dir = filepath.Join(link, "app")
			o := call[protocol.JobOutcome](t, c, "job/submit", p)
			if got := call[protocol.CancelResult](t, c, "job/cancel", protocol.CancelParams{Dir: tt.cancel}); !got.Cancelled || !slices.Equal(got.Jobs, []int64{o.Job}) {
				t.Fatalf("cancel by %s: %+v", tt.cancel, got)
			}
			_ = call[protocol.JobOutcome](t, c, "job/attach", protocol.AttachParams{Job: o.Job, FromSeq: 1})
			if s := c.waitEvent(t, o.Job, ofType(protocol.EvJobStarted)).(*protocol.JobStarted); s.Dir != filepath.Join(real, "app") {
				t.Errorf("job-started dir %s, want %s", s.Dir, filepath.Join(real, "app"))
			}
		})
	}
}

func TestAttachReplay(t *testing.T) {
	h := startDaemon(t, nil)
	c := h.dial()
	out := call[protocol.JobOutcome](t, c, "job/submit", selftest("r", SelftestArgs{Steps: 2, Output: []string{"x"}}, false))
	want := c.events(out.Job)

	late := h.dial()
	tests := []struct {
		from  int64
		first int64
	}{{0, 1}, {1, 1}, {4, 4}, {int64(len(want)), int64(len(want))}}
	for _, tt := range tests {
		got := call[protocol.JobOutcome](t, late, "job/attach", protocol.AttachParams{Job: out.Job, FromSeq: tt.from})
		if got.Status != protocol.JobSucceeded {
			t.Fatalf("attach outcome %+v", got)
		}
		evs := late.events(out.Job)
		late.mu.Lock()
		late.evs = nil
		late.mu.Unlock()
		if len(evs) == 0 || evs[0].Header().Seq != tt.first || evs[len(evs)-1].Header().Seq != int64(len(want)) {
			t.Fatalf("from %d: replay %s", tt.from, types(evs))
		}
		for i, e := range evs {
			if e.Header().Seq != tt.first+int64(i) {
				t.Fatalf("from %d: gap at %d", tt.from, i)
			}
		}
	}
	if err := late.conn.Call(context.Background(), "job/attach", protocol.AttachParams{Job: 42}, nil); !rpc.IsCode(err, rpc.CodeUnknownJob) {
		t.Fatalf("attach unknown: %v", err)
	}
}

func TestAttachLiveTwoClients(t *testing.T) {
	h := startDaemon(t, nil)
	a, b := h.dial(), h.dial()
	outA := make(chan protocol.JobOutcome, 1)
	go func() {
		outA <- call[protocol.JobOutcome](t, a, "job/submit", selftest("ca", SelftestArgs{Steps: 5, StepMs: 30}, false))
	}()
	first := a.waitEvent(t, 1, ofType(protocol.EvJobStarted))
	job := first.Header().Job
	// b watches a's job while it runs, and runs one of its own at the same time.
	attached := make(chan protocol.JobOutcome, 1)
	go func() {
		attached <- call[protocol.JobOutcome](t, b, "job/attach", protocol.AttachParams{Job: job})
	}()
	outB := call[protocol.JobOutcome](t, b, "job/submit", selftest("cb", SelftestArgs{Steps: 2}, false))
	oa, ob := <-outA, <-attached
	if !reflect.DeepEqual(oa, ob) || oa.Status != protocol.JobSucceeded {
		t.Fatalf("submit outcome %+v, attach outcome %+v", oa, ob)
	}
	if outB.Job == job {
		t.Fatal("two submits got one job id")
	}
	checkStream(t, a.events(job), "ca")
	checkStream(t, b.events(job), "ca")
	checkStream(t, b.events(outB.Job), "cb")
	if len(a.events(job)) != len(b.events(job)) {
		t.Fatalf("watcher saw %d events, submitter %d", len(b.events(job)), len(a.events(job)))
	}
	if n := len(a.events(outB.Job)); n != 0 {
		t.Fatalf("a received %d events of b's job", n)
	}
}
