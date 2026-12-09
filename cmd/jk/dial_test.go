package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

type closedDaemon struct{ err error }

func (c closedDaemon) Call(context.Context, string, any, any) error { return c.err }
func (c closedDaemon) Notify(context.Context, string, any) error    { return c.err }
func (c closedDaemon) Close() error                                 { return nil }

// A daemon that dies under a request is named as such, with its log (review C13); the rpc
// error ("connection closed: peer closed") said neither.
func TestALostDaemonIsNamed(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("%w: peer closed", rpc.ErrClosed), "jkd exited before it answered"},
		{context.Canceled, "context canceled"},
		{errors.New("other"), "other"},
	} {
		d := lostDaemon{closedDaemon{tc.err}, "/var/tmp/home/daemon/jkd.log"}
		err := d.Call(context.Background(), "job/submit", nil, nil)
		if err == nil || !strings.Contains(err.Error(), tc.want) || !errors.Is(err, tc.err) {
			t.Errorf("%v: got %v", tc.err, err)
		}
		if strings.Contains(tc.want, "jkd exited") && !strings.Contains(err.Error(), "jkd.log") {
			t.Errorf("no log named: %v", err)
		}
	}
}

// The daemon's progress (a pack fetched, a JDK downloaded while it serves jk new) is shown as
// it arrives whatever the verb, and every other message still reaches the verb's own handler.
func TestProgressDialShowsTheDaemonsProgress(t *testing.T) {
	var got rpc.Handler
	var out, errOut strings.Builder
	c := &client{stdout: &out, stderr: &errOut}
	dial := c.progressDial(func(_ context.Context, r DialRequest) (Daemon, *protocol.HelloResult, error) {
		got = r.Handler
		return closedDaemon{}, nil, nil
	})
	var seen []string
	inner := rpc.HandlerFunc(func(_ context.Context, req *rpc.Request) (any, error) {
		seen = append(seen, req.Method)
		return nil, nil
	})
	if _, _, err := dial(context.Background(), DialRequest{Handler: inner}); err != nil {
		t.Fatal(err)
	}
	note := &rpc.Request{Method: protocol.MethodProgress, Params: []byte(`{"id":"java-0.70.1","title":"java pack 0.70.1","phase":"download","total":108000000,"detail":"https://jumpkick.build/releases/0.70.1/x.tar.gz"}`)}
	if _, err := got.Handle(context.Background(), note); err != nil {
		t.Fatal(err)
	}
	if _, err := got.Handle(context.Background(), &rpc.Request{Method: protocol.MethodJobEvent, Params: []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}
	// No command made a console yet: plain milestones on stderr.
	if want := "\njk: * Download > java pack 0.70.1: 103.0 MiB from jumpkick.build\n"; errOut.String() != want || out.Len() != 0 {
		t.Errorf("written: %q, stdout %q", errOut.String(), out.String())
	}
	if len(seen) != 1 || seen[0] != protocol.MethodJobEvent {
		t.Errorf("the verb's handler saw %v, want only %s", seen, protocol.MethodJobEvent)
	}
	// With no handler of its own, a verb's dial answers a request it cannot serve as before.
	if _, _, err := dial(context.Background(), DialRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := got.Handle(context.Background(), &rpc.Request{ID: []byte("1"), Method: "env/ask"}); err == nil {
		t.Error("a request with no handler was answered")
	}
}
