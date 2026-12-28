package graphsvc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// failRig is a workspace whose first exact pass failed, on a clock tests move.
type failRig struct {
	root   string
	src    *fakeSource
	s      *Service
	state  string
	offset *atomic.Int64 // the clock is read by the service's background work too
}

// frozen is the rig's clock: it moves only when a case moves it, so two events in one tick of a
// coarse clock (Windows) read the same time, and no decision may rest on their order.
var frozen = time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

// service opens a Service over the rig's state, closed with the test.
func (r *failRig) service(t *testing.T) *Service {
	s := New(Config{StateDir: r.state, AnswerWait: -1, BuildWait: -1, Now: func() time.Time { return frozen.Add(time.Duration(r.offset.Load())) }}, r.src)
	t.Cleanup(func() { s.Close() })
	return s
}

func (r *failRig) settle(t *testing.T) View {
	t.Helper()
	v, err := r.s.Settled(context.Background(), r.root)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// A failed exact pass runs again when something that could change its outcome did, and its
// answer and jk code status lead with the failure and say what runs it again (failed.go): never
// "ask again" for a pass that would fail the same way on the same inputs (a compiler that
// overflows its stack on the project), which cost an agent a turn and a doomed pass per question.
func TestFailedExactPass(t *testing.T) {
	const lead = "tier syntactic: the type-checked pass failed (below)"
	ctx := context.Background()
	open := func(t *testing.T, fail error) *failRig {
		r := &failRig{root: t.TempDir(), state: t.TempDir(), offset: new(atomic.Int64)}
		writeTree(t, r.root, fixture)
		r.src = &fakeSource{root: r.root, exact: true, fail: fail}
		r.s = r.service(t)
		if v := r.settle(t); v.Exact || v.Failed["."] == "" {
			t.Fatalf("first pass: exact %v failed %v", v.Exact, v.Failed)
		}
		r.src.set(func(f *fakeSource) { f.fail = nil }) // a pass run again would now land
		return r
	}
	for _, c := range []struct {
		name string
		fail error
		// then is what happens after the failure; asks is whether the next question runs the
		// pass again; note and status are what the answer's note and the member's status say
		// before it does (gated, the pass held running when it does).
		then   func(t *testing.T, r *failRig)
		asks   bool
		note   string
		status string
	}{
		{
			name:   "the compiler failed, nothing changed",
			fail:   errors.New("the compiler failed on this project (RangeError: Maximum call stack size exceeded)"),
			then:   func(t *testing.T, r *failRig) { r.offset.Store(int64(10 * failedRetry)) },
			note:   "it failed on the files as they are, so asking again changes nothing, and it runs again when they or the settings change or a build passes",
			status: "it runs again when the files or settings change or a build passes",
		},
		{
			name: "the toolchain was not found, nothing changed",
			fail: errors.New("toolchain k is not bound to an install"),
			then: func(t *testing.T, r *failRig) { r.offset.Store(int64(failedRetry + time.Second)) },
			note: "asking again changes nothing", status: "it runs again when the files or settings change or a build passes",
		},
		{
			name: "the compiler failed, then a file changed",
			fail: errors.New("the compiler failed"),
			then: func(t *testing.T, r *failRig) {
				writeFile(t, r.root, "b.go", "package m\n\nfunc World() string { return \"w2\" }\n")
			},
			asks: true, note: "until the pass on what changed since lands", status: "running again on what changed since",
		},
		{
			name: "the compiler failed, then a file the pack does not read changed",
			fail: errors.New("the compiler failed"),
			then: func(t *testing.T, r *failRig) { writeFile(t, r.root, "config.yml", "server:\n  port: 8081\n") },
			asks: true, note: "until the pass on what changed since lands", status: "running again on what changed since",
		},
		{
			name: "the compiler failed, then another was installed, where the graph does not walk",
			fail: errors.New("the compiler lacks a function"),
			then: func(t *testing.T, r *failRig) { writeFile(t, r.root, "vendor/tool/VERSION", "7.1.2\n") },
			asks: true, note: "until the pass on what changed since lands", status: "running again on what changed since",
		},
		{
			name: "the compiler failed, then a build passed",
			fail: errors.New("toolchain k is not bound to an install"),
			then: func(t *testing.T, r *failRig) {
				r.s.JobStarted(r.root)
				r.s.JobFinished(r.root, true)
			},
			asks: true, note: "until the pass on what changed since lands", status: "running again on what changed since",
		},
		{
			name: "the compiler failed, then a build failed",
			fail: errors.New("the compiler failed"),
			then: func(t *testing.T, r *failRig) {
				r.s.JobStarted(r.root)
				r.s.JobFinished(r.root, false)
			},
			note: "asking again changes nothing", status: "it runs again when the files or settings change or a build passes",
		},
		{
			name: "the compiler failed under an earlier daemon",
			fail: errors.New("the compiler failed"),
			then: func(t *testing.T, r *failRig) {
				r.s.Close()
				r.s = r.service(t) // in the same tick of the clock
			},
			asks: true, note: "until the pass on what changed since lands", status: "running again on what changed since",
		},
		{
			name:   "the pass ran out its deadline, just now",
			fail:   fmt.Errorf("node exact pass of .: %w", context.DeadlineExceeded),
			then:   func(t *testing.T, r *failRig) {},
			note:   "before its end; its files answer from syntactic facts, and a question in ~30 s runs it again",
			status: "it did not reach its end; a question in ~30 s runs it again",
		},
		{
			name: "the pack's connection closed, a while ago",
			fail: fmt.Errorf("pack node: %w", rpc.ErrClosed),
			then: func(t *testing.T, r *failRig) { r.offset.Store(int64(failedRetry + time.Second)) },
			asks: true, note: "until the pass on what changed since lands", status: "running again on what changed since",
		},
		{
			name: "the daemon was shutting down, a while ago",
			fail: rpc.Errorf(rpc.CodeShuttingDown, "draining"),
			then: func(t *testing.T, r *failRig) { r.offset.Store(int64(failedRetry + time.Second)) },
			asks: true, note: "until the pass on what changed since lands", status: "running again on what changed since",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := open(t, c.fail)
			calls := r.src.callCount()
			c.then(t, r)
			// The question that would run the pass again holds it running, so the answer is
			// the one given while it runs.
			gate := make(chan struct{})
			r.src.set(func(f *fakeSource) { f.gate = gate })
			v, err := r.s.Answer(ctx, r.root)
			if err != nil {
				close(gate)
				t.Fatal(err)
			}
			st, err := r.s.Status(ctx, r.root)
			close(gate)
			if err != nil {
				t.Fatal(err)
			}
			if c.asks {
				r.src.waitCalls(t, "the pass run again", func(cs []protocol.ExtractParams) bool { return len(cs) > calls })
			} else if n := r.src.callCount(); n != calls {
				t.Errorf("a question ran the pass again (%d calls, was %d)", n, calls)
			}
			if !strings.HasPrefix(v.Note, lead) || !strings.Contains(v.Note, "the exact pass of member . failed (go: ") || !strings.Contains(v.Note, c.note) {
				t.Errorf("note %q\nwant it to begin %q and say %q", v.Note, lead, c.note)
			}
			if again := strings.Contains(v.Note, "ask again"); again != c.asks {
				t.Errorf("says to ask again: %v, want %v (note %q)", again, c.asks, v.Note)
			}
			if len(st.Members) != 1 || st.Members[0].ExactErr == "" || st.Members[0].Again != c.status || st.Members[0].Pending != c.asks {
				t.Errorf("status %+v\nwant Again %q, pending %v", st.Members, c.status, c.asks)
			}
			if c.asks {
				if v := r.settle(t); !v.Exact || len(v.Failed) != 0 {
					t.Errorf("the pass run again did not land: exact %v failed %v note %q", v.Exact, v.Failed, v.Note)
				}
			}
		})
	}
}

// What runs a failed pass again is decided by counts and names, never by comparing clock
// readings: every case here fails in the same instant it is asked about.
func TestRetryFailed(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	here := failure{at: now, in: "d1", daemon: "d1", after: 3, builds: 3}
	for _, c := range []struct {
		name string
		edit func(f *failure)
		now  time.Time
		want bool
	}{
		{"nothing since", func(f *failure) {}, now, false},
		{"nothing since, long ago", func(f *failure) {}, now.Add(time.Hour), false},
		{"a build passed before it was taken", func(f *failure) { f.after, f.builds = 3, 3 }, now, false},
		{"a build passed since, in the same tick", func(f *failure) { f.builds = 4 }, now, true},
		{"failed in another daemon, in the same tick", func(f *failure) { f.in = "d0" }, now, true},
		{"failed in a daemon before any recorded one", func(f *failure) { f.in = "" }, now, true},
		{"did not reach its end, just now", func(f *failure) { f.transient = true }, now, false},
		{"did not reach its end, a while ago", func(f *failure) { f.transient = true }, now.Add(failedRetry), true},
	} {
		f := here
		c.edit(&f)
		if got := retryFailed(f, c.now); got != c.want {
			t.Errorf("%s: retryFailed = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestTransientPass(t *testing.T) {
	for _, c := range []struct {
		err  error
		want bool
	}{
		{context.DeadlineExceeded, true},
		{fmt.Errorf("pass: %w", context.Canceled), true},
		{fmt.Errorf("host: %w", rpc.ErrClosed), true},
		{fmt.Errorf("call: %w", rpc.Errorf(rpc.CodeDeadline, "wall deadline")), true},
		{rpc.Errorf(rpc.CodeQueueWait, "waited for memory"), true},
		{rpc.Errorf(rpc.CodeInternalError, "TypeScript 6.0.3's compiler failed on this project"), false},
		{errors.New("TypeScript 6.0.3's compiler failed on this project"), false},
		{errors.New("toolchain node is not bound to an install"), false},
	} {
		if got := transientPass(c.err); got != c.want {
			t.Errorf("transientPass(%v) = %v, want %v", c.err, got, c.want)
		}
	}
}
