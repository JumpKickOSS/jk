package daemon

import (
	"context"
	"io"
	"net"
	"runtime"
	"slices"
	"testing"
	"time"
	"weak"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// pipeConn is jkd's end of a connection over net.Pipe, its peer read to the end (a pipe write
// blocks until the other end reads), and the peer's end, to close as a killed client would.
func pipeConn(t *testing.T) (conn *rpc.Conn, peer net.Conn) {
	t.Helper()
	ours, theirs := net.Pipe()
	go func() { _, _ = io.Copy(io.Discard, theirs) }()
	conn = rpc.NewConn(ours, ours, rpc.Options{Closer: ours})
	t.Cleanup(func() { conn.Close(); theirs.Close() })
	return conn, theirs
}

// waitSettled fails unless j settles (cancelled, its runner blocked until then).
func waitSettled(t *testing.T, j *Job, what string) {
	t.Helper()
	select {
	case <-j.Done():
		if out, _ := j.Outcome(); out.Status != protocol.JobCancelled {
			t.Fatalf("%s: the job ended %+v, want cancelled", what, out)
		}
	case <-time.After(hungAfter):
		t.Fatalf("%s: %s: nothing cancelled it", what, hung("end of the job"))
	}
}

// TestSubmitWhoseConnectionClosesFirstCancelsItsJob forces the interleaving CI's dev sessions hit
// (JK-AMXFZ): the submitting client's connection is closed and the submit's stream sees it before
// the request's context is cancelled. rpc.Conn closed Done before cancelling its handlers'
// contexts, so on a loaded machine the stream returned, the submit's deferred unhook disarmed the
// AfterFunc that cancels the job, and the cancel that followed reached nothing: the job (a dev
// session, its app and sidecars) ran on with no client. Here the request's context is never
// cancelled at all, the extreme of that window; the job must end anyway.
func TestSubmitWhoseConnectionClosesFirstCancelsItsJob(t *testing.T) {
	h := startDaemon(t, nil)
	conn, peer := pipeConn(t)
	s := &session{d: h.d, conn: conn}
	got := make(chan *Job, 1)
	testHookSubmitted = func(j *Job) { got <- j }
	t.Cleanup(func() { testHookSubmitted = nil })
	ctx, cancel := context.WithCancel(context.Background()) // the request's: cancelled only after the submit returned
	defer cancel()
	returned := make(chan error, 1)
	go func() {
		_, err := s.submit(ctx, conn, selftest("gone", SelftestArgs{Steps: 1, Block: true}, false))
		returned <- err
	}()
	j := <-got
	peer.Close() // the client is killed: jkd's reader sees EOF and closes the Conn
	recv(t, returned, "return of the submit whose connection closed")
	cancel() // what rpc did next, too late for the old submit
	waitSettled(t, j, "a submit whose connection closed before its context ended")
}

// TestSessionEndCancelsItsJobs: a connection that closes leaves none of the jobs it submitted (and
// did not detach) running, and a job it detached runs on.
func TestSessionEndCancelsItsJobs(t *testing.T) {
	h := startDaemon(t, nil)
	c := h.dial()
	detached := call[protocol.JobOutcome](t, c, "job/submit", selftest("detached", SelftestArgs{Steps: 1, Block: true}, true))
	for range 2 {
		go func() {
			_ = c.conn.Call(context.Background(), "job/submit", selftest("owned", SelftestArgs{Steps: 1, Block: true}, false), nil)
		}()
	}
	var owned []*Job
	waitUntil(t, "two jobs of the connection", func() bool {
		owned = slices.DeleteFunc(h.d.LiveJobs(), func(j *Job) bool { return j.ID == detached.Job })
		return len(owned) == 2
	})
	_ = c.conn.Close()
	for _, j := range owned {
		waitSettled(t, j, "a job whose submitting connection closed")
	}
	h.waitSessions(0)
	if _, done := h.d.Job(detached.Job).Outcome(); done {
		t.Error("the detached job ended with the connection that submitted it")
	}
}

// A connection that stays open (an IDE's build server) keeps none of the settled jobs the daemon
// has forgotten: they and their event logs are collected (JK-D12HY).
func TestAnOpenConnectionLetsGoOfForgottenJobs(t *testing.T) {
	h := startDaemon(t, func(c *Config) { c.Retain = 1 })
	c := h.dial()
	submit := func() weak.Pointer[Job] {
		out := call[protocol.JobOutcome](t, c, "job/submit", selftest("ide", SelftestArgs{Steps: 1}, false))
		return weak.Make(h.d.Job(out.Job))
	}
	first := submit()
	submit()
	waitUntil(t, "the first job forgotten", func() bool { return h.d.Job(1) == nil })
	waitUntil(t, "the first job collected", func() bool { runtime.GC(); return first.Value() == nil })
	if n := h.sessions(); n != 1 {
		t.Fatalf("%d sessions, want the one that is still open", n)
	}
}
