package main

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/bsp"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// bspJobs serves job/submit: every submission is a job of its own, which reports a diagnostic named
// for its member as it starts and, once released, another.
type bspJobs struct {
	mu       sync.Mutex
	next     int64
	accepted chan string
	release  chan struct{}
}

func (j *bspJobs) submit(ctx context.Context, req *rpc.Request, p protocol.SubmitParams) (any, error) {
	j.mu.Lock()
	j.next++
	id := j.next
	j.mu.Unlock()
	head := func(typ string, seq int64) protocol.EventHeader {
		return protocol.EventHeader{Type: typ, Job: id, Seq: seq}
	}
	say := func(e protocol.JobEvent) {
		_ = req.Conn().Notify(ctx, protocol.MethodJobEvent, e)
	}
	diag := func(when string, seq int64) *protocol.DiagnosticEvent {
		return &protocol.DiagnosticEvent{EventHeader: head(protocol.EvDiagnostic, seq), Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityError, Message: p.Build.Members[0] + " " + when,
			Location: &protocol.Location{File: p.Build.Members[0] + "/A.x", Line: 1}}}
	}
	say(&protocol.JobStarted{EventHeader: head(protocol.EvJobStarted, 1), Origin: p.Origin})
	say(diag("first", 2))
	j.accepted <- p.Build.Members[0]
	select {
	case <-j.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	say(diag("last", 3))
	return protocol.JobOutcome{Job: id, Status: protocol.JobFailed, ExitCode: 1}, nil
}

// Two BSP builds at once each hear their own diagnostics, all of them.
func TestBspRunsAtOnceKeepTheirDiagnostics(t *testing.T) {
	h := newHarness(t, nil)
	jobs := &bspJobs{accepted: make(chan string, 2), release: make(chan struct{})}
	h.d.submit = jobs.submit
	dir := t.TempDir()
	b := &bspBackend{c: h.c, dir: dir}
	defer b.close()
	var wg sync.WaitGroup
	heard := map[string]*[]string{}
	for _, m := range []string{"lib", "svc"} {
		got := &[]string{}
		heard[m] = got
		wg.Add(1)
		go func() {
			defer wg.Done()
			var mu sync.Mutex
			code, err := b.Run(context.Background(), bsp.Job{Verb: "build", Dirs: []string{filepath.Join(dir, m)}}, func(e protocol.DiagnosticEvent) {
				mu.Lock()
				*got = append(*got, e.Diagnostic.Message)
				mu.Unlock()
			})
			if err != nil || code != 1 {
				t.Errorf("%s: %d, %v", m, code, err)
			}
		}()
		<-jobs.accepted // the first is running when the second is submitted
	}
	close(jobs.release)
	wg.Wait()
	for m, got := range heard {
		if want := []string{m + " first", m + " last"}; !slices.Equal(*got, want) {
			t.Errorf("%s heard %q, want %q", m, *got, want)
		}
	}
}

// A daemon that stopped between two requests is dialed again; a job jkd had accepted when it went
// is not run twice.
func TestBspReconnects(t *testing.T) {
	h := newHarness(t, nil)
	jobs := &bspJobs{accepted: make(chan string, 8), release: make(chan struct{})}
	h.d.submit = jobs.submit
	dir := t.TempDir()
	b := &bspBackend{c: h.c, dir: dir}
	defer b.close()
	run := func() (int, error) {
		return b.Run(context.Background(), bsp.Job{Verb: "build", Dirs: []string{filepath.Join(dir, "lib")}}, func(protocol.DiagnosticEvent) {})
	}
	stop := func() {
		h.d.mu.Lock()
		conns := h.d.conns
		h.d.conns, h.d.running = nil, false
		h.d.mu.Unlock()
		for _, c := range conns {
			_ = c.Close()
		}
	}
	released := make(chan struct{})
	go func() { <-jobs.accepted; close(jobs.release); close(released) }()
	if code, err := run(); err != nil || code != 1 {
		t.Fatalf("the first build: %d, %v", code, err)
	}
	<-released
	stop()
	if code, err := run(); err != nil || code != 1 {
		t.Fatalf("a build after jkd restarted: %d, %v", code, err)
	}
	<-jobs.accepted
	jobs.release = make(chan struct{})
	go func() { <-jobs.accepted; time.Sleep(20 * time.Millisecond); stop() }()
	before := len(h.d.submits)
	if _, err := run(); err == nil || !strings.Contains(err.Error(), "clos") {
		t.Fatalf("a build jkd died under: %v", err)
	}
	if n := len(h.d.submits) - before; n != 1 {
		t.Fatalf("a job jkd had accepted was submitted %d times", n)
	}
}
