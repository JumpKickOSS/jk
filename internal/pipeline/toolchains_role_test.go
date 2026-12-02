package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/pack"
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

// A role's request with a stage binds from what is installed; one nothing installed satisfies is
// neither downloaded nor noted until the plan holds the member's actions of that stage
// (fetchStaged), when the next Bind tries the download: a build that runs no tests fetches no
// tests' toolchain.
func TestBinderFetchesAStagedRoleOnlyForItsStage(t *testing.T) {
	root := t.TempDir()
	runtimes := filepath.Join(root, "runtimes")
	writeFiles(t, filepath.Join(runtimes, "acme-3.4.0"), map[string]string{"bin/acme": "#!/bin/sh\n", "VERSION": "3.4.0\n"})
	d := staticDescriptor(t, runtimes)
	d.Contract, d.Depth, d.Resolution = protocol.ContractVersion, protocol.DepthOwn, "none"
	p, err := New(Config{Home: filepath.Join(root, "home"), HelperDir: t.TempDir(),
		InProcess: []InProcessPack{{Descriptor: d, New: func() InProcessHost { return describeOnly{d} }}}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	mgr, err := p.managerAt(filepath.Join(root, "ws"))
	if err != nil {
		t.Fatal(err)
	}
	h, err := mgr.Host("acme")
	if err != nil {
		t.Fatal(err)
	}
	var notes []string
	b := &binder{p: p, on: func(s string) { notes = append(notes, s) }}
	reqs := []protocol.ToolchainRequest{
		{Kind: "acmert", Request: "3", Level: "3"},
		{Kind: "acmert", Request: ">=3 <3.5", Level: "3", Role: "test", Stage: "test"},
		{Kind: "acmert", Request: ">=5 <6", Level: "5", Role: "test", Stage: "test"},
	}
	got, err := b.Bind(context.Background(), h, "app", reqs)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[1].Role != "test" || filepath.Base(got[1].Home) != "acme-3.4.0" {
		t.Fatalf("bound %+v, want the member's and the installed staged role", got)
	}
	if len(notes) != 0 {
		t.Errorf("notes %q before the plan: a staged role nothing installed satisfies waits silently", notes)
	}
	plan := func(stage string) *pack.Plan {
		a := &pack.PlannedAction{}
		a.ID, a.Member, a.Stage = "app:x", "app", stage
		return &pack.Plan{Actions: map[string]*pack.PlannedAction{a.ID: a}}
	}
	if b.fetchStaged(plan("compile")) {
		t.Fatal("a plan with no test-stage action fetched the staged role")
	}
	if _, err := b.Bind(context.Background(), h, "app", reqs); err != nil || len(notes) != 0 {
		t.Fatalf("second bind without the stage: err %v, notes %q", err, notes)
	}
	if !b.fetchStaged(plan("test")) {
		t.Fatal("a plan running the member's tests did not ask for the staged role")
	}
	if b.fetchStaged(plan("test")) {
		t.Fatal("the same staged role asked for twice: the job would plan forever")
	}
	if _, err := b.Bind(context.Background(), h, "app", reqs); err != nil {
		t.Fatal(err)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], ">=5 <6") {
		t.Errorf("notes %q: the fetch is tried (and, with no catalog, noted)", notes)
	}
}

// toolchain-download = false (the job's JK_TOOLCHAIN_DOWNLOAD=0) refuses a staged role's
// download as it refuses a host's: the fetch path binds offline and notes why, and nothing is
// prefetched in the background.
func TestBinderStagedRoleHonoursToolchainDownload(t *testing.T) {
	root := t.TempDir()
	d := staticDescriptor(t, filepath.Join(root, "runtimes"))
	d.Contract, d.Depth, d.Resolution = protocol.ContractVersion, protocol.DepthOwn, "none"
	p, err := New(Config{Home: filepath.Join(root, "home"), HelperDir: t.TempDir(),
		InProcess: []InProcessPack{{Descriptor: d, New: func() InProcessHost { return describeOnly{d} }}}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	mgr, err := p.managerAt(filepath.Join(root, "ws"))
	if err != nil {
		t.Fatal(err)
	}
	h, err := mgr.Host("acme")
	if err != nil {
		t.Fatal(err)
	}
	var notes []string
	b := &binder{p: p, on: func(s string) { notes = append(notes, s) }, jobEnv: map[string]string{"JK_TOOLCHAIN_DOWNLOAD": "0"}}
	reqs := []protocol.ToolchainRequest{{Kind: "acmert", Request: ">=5 <6", Level: "5", Role: "test", Stage: "test"}}
	if _, err := b.Bind(context.Background(), h, "app", reqs); err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	prefetched := len(p.prefetched)
	p.mu.Unlock()
	if prefetched != 0 {
		t.Errorf("a staged role was prefetched with downloads off")
	}
	a := &pack.PlannedAction{}
	a.ID, a.Member, a.Stage = "app:t", "app", "test"
	if !b.fetchStaged(&pack.Plan{Actions: map[string]*pack.PlannedAction{a.ID: a}}) {
		t.Fatal("a plan running the tests did not ask for the staged role")
	}
	if _, err := b.Bind(context.Background(), h, "app", reqs); err != nil {
		t.Fatal(err)
	}
	if len(notes) == 0 || !strings.Contains(notes[0], "not downloaded") || !strings.Contains(notes[0], "toolchain-download") {
		t.Errorf("notes %q: want the refusal, naming toolchain-download", notes)
	}
}

// A job without hints (the graph's fresh compile, an MCP submit) takes the install an earlier
// job's hints bound for the same request instead of looking for a download (ticket JK-EW7EM: on a
// Mac whose only JDK the client's JAVA_HOME named, every fresh compile downloaded a JDK); an
// install it finds by itself still wins.
func TestBinderTakesAHintedBindingWithoutHints(t *testing.T) {
	t.Setenv("JK_TOOLCHAIN_DISCOVER", "")
	root := t.TempDir()
	rt := filepath.Join(root, "client", "rt")
	writeFiles(t, rt, map[string]string{"bin/acme": "#!/bin/sh\n", "VERSION": "3.2.0\n"})
	runtimes := filepath.Join(root, "runtimes")
	d := staticDescriptor(t, runtimes)
	d.Toolchains[0].Discover.Env = []string{"ACME_HOME"}
	d.Contract, d.Depth, d.Resolution = protocol.ContractVersion, protocol.DepthOwn, "none"
	p, err := New(Config{Home: filepath.Join(root, "home"), HelperDir: t.TempDir(),
		InProcess: []InProcessPack{{Descriptor: d, New: func() InProcessHost { return describeOnly{d} }}}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	mgr, err := p.managerAt(filepath.Join(root, "ws"))
	if err != nil {
		t.Fatal(err)
	}
	h, err := mgr.Host("acme")
	if err != nil {
		t.Fatal(err)
	}
	bind := func(ctx context.Context) (string, error) {
		b := &binder{p: p, on: func(string) {}}
		got, err := b.Bind(ctx, h, "app", []protocol.ToolchainRequest{{Kind: "acmert", Request: "3", Level: "3"}})
		if err != nil || len(got) != 1 {
			return "", fmt.Errorf("%v %+v", err, got)
		}
		return got[0].Home, nil
	}
	bg := context.Background()
	if home, err := bind(bg); err == nil {
		t.Fatalf("nothing installed, no hints, no binding yet: bound %s", home)
	}
	if home, err := bind(pack.WithJobEnv(bg, map[string]string{"ACME_HOME": rt})); err != nil || home != rt {
		t.Fatalf("the client's ACME_HOME: %s %v", home, err)
	}
	if home, err := bind(bg); err != nil || home != rt {
		t.Fatalf("a job without hints after it: %s %v, want %s", home, err, rt)
	}
	// One installed where discovery looks wins over the hinted binding.
	writeFiles(t, filepath.Join(runtimes, "acme-3.9.1"), map[string]string{"bin/acme": "#!/bin/sh\n", "VERSION": "3.9.1\n"})
	if home, err := bind(bg); err != nil || filepath.Base(home) != "acme-3.9.1" {
		t.Fatalf("a job without hints with an install of its own: %s %v", home, err)
	}
}
