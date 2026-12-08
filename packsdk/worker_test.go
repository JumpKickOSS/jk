package packsdk

import (
	"context"
	"io"
	"net"
	"testing"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// Trim sees what worker/trim says: nothing (an idle wait), the run ended, or memory is wanted.
func TestWorkerTrimSeesWhatTheTrimSays(t *testing.T) {
	for _, tc := range []struct {
		name   string
		params any
		want   protocol.TrimParams
	}{
		{"idle: no params", nil, protocol.TrimParams{}},
		{"the run ended", protocol.TrimParams{RunEnded: true}, protocol.TrimParams{RunEnded: true}},
		{"memory is wanted", protocol.TrimParams{MemoryWanted: true}, protocol.TrimParams{MemoryWanted: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			jkd, worker := net.Pipe()
			got := make(chan protocol.TrimParams, 1)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go func() {
				_ = ServeWorker(ctx, worker, Worker{
					Execute: func(context.Context, *Execution) (protocol.ExecuteResult, error) {
						return protocol.ExecuteResult{}, nil
					},
					Trim: func(_ context.Context, p protocol.TrimParams) { got <- p },
				})
			}()
			conn := rpc.NewConn(jkd, jkd, rpc.Options{})
			defer func() { _ = io.Closer(jkd).Close() }()
			var r protocol.WorkerReport
			if err := conn.Call(ctx, "worker/trim", tc.params, &r); err != nil {
				t.Fatal(err)
			}
			if p := <-got; p != tc.want {
				t.Fatalf("Trim saw %+v, want %+v", p, tc.want)
			}
		})
	}
}
