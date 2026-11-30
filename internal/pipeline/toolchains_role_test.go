package pipeline

import (
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// describeOnly is an in-process host that answers pack/describe with d and nothing else.
type describeOnly struct{ d protocol.Descriptor }

func (h describeOnly) Serve(ctx context.Context, rwc io.ReadWriteCloser) error {
	mux := rpc.NewMux()
	mux.Register("pack/describe", rpc.Typed(func(_ context.Context, _ protocol.DescribeParams) (protocol.Descriptor, error) {
		return h.d, nil
	}))
	mux.Register("pack/shutdown", rpc.Typed(func(_ context.Context, _ json.RawMessage) (struct{}, error) {
		return struct{}{}, nil
	}))
	conn := rpc.NewConn(rwc, rwc, rpc.Options{Handler: mux})
	select {
	case <-conn.Done():
	case <-ctx.Done():
	}
	return nil
}

// A request with a role (a pack's tests on their own level) is bound beside the member's from its
// own request: the member's manifest request and the lock's pin do not replace it, the binding
// says its role, and one that cannot be bound (offline, nothing installed satisfies it) is left
// out with a note rather than failing the job.
func TestBinderBindsRoles(t *testing.T) {
	root := t.TempDir()
	runtimes := filepath.Join(root, "runtimes")
	for _, v := range []string{"2.1.0", "3.4.0", "3.9.1"} {
		writeFiles(t, filepath.Join(runtimes, "acme-"+v), map[string]string{"bin/acme": "#!/bin/sh\n", "VERSION": v + "\n"})
	}
	d := staticDescriptor(t, runtimes)
	d.Contract, d.Depth, d.Resolution = protocol.ContractVersion, protocol.DepthOwn, "none"
	p, err := New(Config{Home: filepath.Join(root, "home"), HelperDir: t.TempDir(),
		InProcess: []InProcessPack{{Descriptor: d, New: func() InProcessHost { return describeOnly{d} }}}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	ws := filepath.Join(root, "ws")
	mgr, err := p.managerAt(ws)
	if err != nil {
		t.Fatal(err)
	}
	h, err := mgr.Host("acme")
	if err != nil {
		t.Fatal(err)
	}
	var notes []string
	b := &binder{p: p, offline: true,
		requests: map[string]map[string]string{"app": {"acmert": "2"}},
		on:       func(s string) { notes = append(notes, s) }}
	got, err := b.Bind(context.Background(), h, "app", []protocol.ToolchainRequest{
		{Kind: "acmert", Request: "3", Level: "3"},
		{Kind: "acmert", Request: ">=3 <3.5", Level: "3", Role: "test"},
		{Kind: "acmert", Request: ">=5 <6", Level: "5", Role: "bench"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("bound %+v, want the member's and the test role's", got)
	}
	if got[0].Role != "" || got[0].Member != "app" || filepath.Base(got[0].Home) != "acme-2.1.0" {
		t.Errorf("member's binding %+v: the manifest's request 2 wins over the pack's 3", got[0])
	}
	if got[1].Role != "test" || got[1].Member != "app" || filepath.Base(got[1].Home) != "acme-3.4.0" {
		t.Errorf("test role's binding %+v: its own request (>=3 <3.5), not the manifest's", got[1])
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "bench") || !strings.Contains(notes[0], "member's own serves") {
		t.Errorf("notes %q: want one naming the unbound bench role", notes)
	}
}
