package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/rpc"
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
