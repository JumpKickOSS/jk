package pack

import (
	"context"
	"slices"
	"sync"

	"jumpkick.build/jk/protocol"
)

// A host answers a request from what earlier ones told it: the members a plan read, their
// resolution. Two things could take that away before the work it was told for ended. The process
// could exit, idle or asked to yield (planHolds), and a host that serves many workspaces could
// forget this one, having served others since (workspaceHolds, ticket JK-QM0BJ).

// workspaceHolds are the hosts one piece of work has called about its workspace, each told on its
// first call that the workspace is held (workspace/hold) and, when the work ends, that it is not.
type workspaceHolds struct {
	mu    sync.Mutex
	ended bool
	told  []heldWorkspace
}

type heldWorkspace struct {
	c    *hostConn
	root string
}

type workspaceHoldsKey struct{}

// HoldWorkspaces has every host that the calls under the returned context reach keep what it was
// told of the workspace until end is called. Under a context that holds already, that one holds.
// It does not keep the host's process running: work that waits for other leases must not.
func HoldWorkspaces(ctx context.Context) (held context.Context, end func()) {
	if ctx.Value(workspaceHoldsKey{}) != nil {
		return ctx, func() {}
	}
	wh := &workspaceHolds{}
	return context.WithValue(ctx, workspaceHoldsKey{}, wh), wh.end
}

// HoldHosts is HoldWorkspaces with the hosts' processes held too (planHolds): for a question that
// plans and then asks the hosts more, and waits for nothing else.
func HoldHosts(ctx context.Context) (held context.Context, end func()) {
	ctx, forget := HoldWorkspaces(ctx)
	if planHoldsFrom(ctx) != nil {
		return ctx, forget
	}
	ph := &planHolds{}
	return withPlanHolds(ctx, ph), func() { forget(); ph.end() }
}

// tell says once to c's host that root is held, before the call c was acquired for is sent: a
// second call beside it waits here until it was said.
func (wh *workspaceHolds) tell(ctx context.Context, c *hostConn, root string) {
	if !slices.Contains(c.desc.Methods, protocol.MethodWorkspaceHold) {
		return
	}
	wh.mu.Lock()
	defer wh.mu.Unlock()
	w := heldWorkspace{c, root}
	if wh.ended || slices.Contains(wh.told, w) {
		return
	}
	// A host that cannot be told is gone: the call itself says so.
	if c.conn.Notify(ctx, protocol.MethodWorkspaceHold, protocol.WorkspaceHoldParams{Root: root, Held: true}) == nil {
		wh.told = append(wh.told, w)
	}
}

func (wh *workspaceHolds) end() {
	wh.mu.Lock()
	told := wh.told
	wh.ended, wh.told = true, nil
	wh.mu.Unlock()
	for _, w := range told {
		_ = w.c.conn.Notify(context.Background(), protocol.MethodWorkspaceHold, protocol.WorkspaceHoldParams{Root: w.root})
	}
}
