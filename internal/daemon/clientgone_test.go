package daemon

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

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

// waitSettled fails unless j settles within the bound (cancelled, its runner blocked until then).
func waitSettled(t *testing.T, j *Job, what string) {
	t.Helper()
	select {
	case <-j.Done():
		if out, _ := j.Outcome(); out.Status != protocol.JobCancelled {
			t.Fatalf("%s: the job ended %+v, want cancelled", what, out)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("%s: the job still runs 10 s later: nothing cancelled it", what)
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
	select {
	case <-returned:
	case <-time.After(10 * time.Second):
		t.Fatal("the submit did not return when its connection closed")
	}
	cancel() // what rpc did next, too late for the old submit
	waitSettled(t, j, "a submit whose connection closed before its context ended")
}

// TestSessionEndCancelsItsJobs: whatever path a submit took, a connection that has closed leaves
// none of the jobs it submitted (and did not detach) running.
func TestSessionEndCancelsItsJobs(t *testing.T) {
	h := startDaemon(t, nil)
	ours, theirs := net.Pipe()
	go func() { _, _ = io.Copy(io.Discard, theirs) }()
	h.d.openSession(ours)
	var s *session
	h.d.mu.Lock()
	for x := range h.d.sessions {
		s = x
	}
	h.d.mu.Unlock()
	// A job the session owns whose submit is not following it (as after the race above).
	j, _, err := h.d.submit(s, selftest("owned", SelftestArgs{Steps: 1, Block: true}, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.owned = append(s.owned, j)
	s.mu.Unlock()
	theirs.Close()
	waitSettled(t, j, "a job whose submitting connection closed")
}
