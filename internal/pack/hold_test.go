package pack

import (
	"context"
	"slices"
	"testing"

	"jumpkick.build/jk/protocol"
)

// A plan's host is told that its workspace is held before the plan's first request and that it is
// not once the plan is over, whatever else the host serves in between; a job's hold spans what it
// asks after its plan too, and is the only one (ticket JK-QM0BJ).
func TestAPlanHoldsItsWorkspaceInTheHost(t *testing.T) {
	const held, freed = protocol.MethodWorkspaceHold + ":true", protocol.MethodWorkspaceHold + ":false"
	w, calls := planCacheWS(t, "", withEnv("JK_TOY_HOLDS=1"))
	req := PlanRequest{Verb: "build", Members: []Member{w.member("a", "toy", "{}", nil), w.member("b", "toy", "{}", nil)}}
	settled := func(ctx context.Context) []string {
		t.Helper()
		h, err := w.m.Host("toy")
		if err != nil {
			t.Fatal(err)
		}
		// Answered after the notifications sent before it were served.
		if err := h.Call(ctx, "test/collect", protocol.CollectParams{Format: "toy-log"}, nil); err != nil {
			t.Fatal(err)
		}
		return hostCalls(t, calls)
	}

	w.planReq(req)
	if got, want := settled(context.Background()), []string{held, "member/read", "member/read", "plan/actions", freed, "test/collect"}; !slices.Equal(got, want) {
		t.Errorf("one plan: %v, want %v", got, want)
	}

	ctx, end := HoldWorkspaces(context.Background())
	if _, err := w.m.Plan(ctx, req); err != nil {
		t.Fatal(err)
	}
	if got, want := settled(ctx), []string{held, "member/read", "member/read", "plan/actions", "test/collect"}; !slices.Equal(got, want) {
		t.Errorf("a job: %v, want %v", got, want)
	}
	end()
	if got, want := settled(ctx), []string{freed, "test/collect"}; !slices.Equal(got, want) {
		t.Errorf("a job that ended: %v, want %v", got, want)
	}
}
