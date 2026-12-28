package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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

// What a plan needs for a role the member's read asked for too replaces the read's binding: one
// toolchain a role.
func TestBinderReplacesARoleWithWhatThePlanNeeds(t *testing.T) {
	root := t.TempDir()
	runtimes := filepath.Join(root, "runtimes")
	for _, v := range []string{"2.1.0", "3.4.0", "5.0.0"} {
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
	mgr, err := p.managerAt(filepath.Join(root, "ws"))
	if err != nil {
		t.Fatal(err)
	}
	h, err := mgr.Host("acme")
	if err != nil {
		t.Fatal(err)
	}
	b := &binder{p: p, offline: true}
	reqs := []protocol.ToolchainRequest{{Kind: "acmert", Request: "5"}, {Kind: "acmert", Request: ">=2 <3", Role: "test"}}
	need := func(request string) *pack.Plan {
		return &pack.Plan{Needs: []pack.Need{{Pack: "acme", ToolchainNeed: protocol.ToolchainNeed{Member: "app",
			Request: protocol.ToolchainRequest{Kind: "acmert", Request: request, Role: "test"}}}}}
	}
	for _, c := range []struct{ needs, want string }{{">=3 <4", "acme-3.4.0"}, {">=9", "acme-3.4.0"}} {
		if !b.takeNeeds(need(c.needs)) || b.takeNeeds(need(c.needs)) {
			t.Fatalf("%s: a need is taken once", c.needs)
		}
		got, err := b.Bind(context.Background(), h, "app", reqs)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 || got[0].Role != "" || got[1].Role != "test" || filepath.Base(got[1].Home) != c.want {
			t.Errorf("needing %s: bound %+v, want the member's and %s for the tests", c.needs, got, c.want)
		}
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

// The background fetch of a request that an install answers by the time it runs (another request's
// download made it) says nothing: only a download is a fetch.
func TestPrefetchOfAnInstalledToolchainIsNoFetch(t *testing.T) {
	root := t.TempDir()
	runtimes := filepath.Join(root, "runtimes")
	writeFiles(t, filepath.Join(runtimes, "acme-3.4.0"), map[string]string{"bin/acme": "#!/bin/sh\n", "VERSION": "3.4.0\n"})
	d := staticDescriptor(t, runtimes)
	d.Contract, d.Depth, d.Resolution = protocol.ContractVersion, protocol.DepthOwn, "none"
	var logs bytes.Buffer
	p, err := New(Config{Home: filepath.Join(root, "home"), HelperDir: t.TempDir(), Logger: slog.New(slog.NewTextHandler(&logs, nil)),
		InProcess: []InProcessPack{{Descriptor: d, New: func() InProcessHost { return describeOnly{d} }}}})
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := p.managerAt(filepath.Join(root, "ws"))
	if err != nil {
		t.Fatal(err)
	}
	h, err := mgr.Host("acme")
	if err != nil {
		t.Fatal(err)
	}
	(&binder{p: p}).prefetch(context.Background(), h, protocol.ToolchainRequest{Kind: "acmert", Request: ">=3 <3.5", Level: "3", Role: "test", Stage: "test"})
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		p.mu.Lock()
		bound := len(p.bindings) > 0
		p.mu.Unlock()
		if bound {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the background bind did not run")
		}
	}
	p.Close(context.Background()) // waits for the background work
	if strings.Contains(logs.String(), "in the background") {
		t.Errorf("an installed toolchain was logged as fetched:\n%s", logs.String())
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

// gatedDescribe is describeOnly whose pack/describe waits for gate first: a host start that does
// not end yet (in jkd, one waiting for a memory lease).
type gatedDescribe struct {
	describeOnly
	asked func() // told when the describe arrives
	gate  <-chan struct{}
}

func (h gatedDescribe) Serve(ctx context.Context, rwc io.ReadWriteCloser) error {
	mux := rpc.NewMux()
	mux.Register("pack/describe", rpc.Typed(func(ctx context.Context, _ protocol.DescribeParams) (protocol.Descriptor, error) {
		h.asked()
		select {
		case <-h.gate:
		case <-ctx.Done():
		}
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

// A bind whose host is still starting holds no bind of the same request: another workspace's job
// binding it on its running host binds at once rather than waiting for that start. In jkd the
// start may wait for a memory lease that the waiting jobs' own held hosts keep, and they let go
// only when their binds end (ticket JK-ZTP8N: a background fetch of a staged request whose host
// had idled out, and a plan of the same request behind it).
func TestABindWaitingForItsHostToStartHoldsNoOtherBind(t *testing.T) {
	root := t.TempDir()
	runtimes := filepath.Join(root, "runtimes")
	writeFiles(t, filepath.Join(runtimes, "acme-3.4.0"), map[string]string{"bin/acme": "#!/bin/sh\n", "VERSION": "3.4.0\n"})
	d := staticDescriptor(t, runtimes)
	d.Contract, d.Depth, d.Resolution = protocol.ContractVersion, protocol.DepthOwn, "none"
	gate, starting := make(chan struct{}), make(chan struct{})
	defer close(gate)
	var made atomic.Int32
	p, err := New(Config{Home: filepath.Join(root, "home"), HelperDir: t.TempDir(),
		InProcess: []InProcessPack{{Descriptor: d, New: func() InProcessHost {
			if made.Add(1) == 1 { // the first host made: the first workspace's
				return gatedDescribe{describeOnly{d}, func() { close(starting) }, gate}
			}
			return describeOnly{d}
		}}}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	host := func(ws string) *pack.Host {
		mgr, err := p.managerAt(filepath.Join(root, ws))
		if err != nil {
			t.Fatal(err)
		}
		h, err := mgr.Host("acme")
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	slow, ready := host("a"), host("b")
	ctx, cancel := context.WithTimeout(context.Background(), hungAfter)
	defer cancel()
	r := protocol.ToolchainRequest{Kind: "acmert", Request: "3", Level: "3"}
	go func() { _, _ = (&binder{p: p}).bind(ctx, slow, r, nil, true) }()
	waitRecv(t, starting, "start of the first host")
	done := make(chan error, 1)
	go func() {
		bt, err := (&binder{p: p}).bind(ctx, ready, r, nil, true)
		if err == nil && filepath.Base(bt.Home) != "acme-3.4.0" {
			err = fmt.Errorf("bound %+v", bt)
		}
		done <- err
	}()
	// The first host finishes starting only when the test ends: a bind that waited for it would not end before.
	if err := waitRecv(t, done, "bind on a running host beside a bind whose host has not started"); err != nil {
		t.Fatal(err)
	}
}

// A pack that asks for a toolchain kind no installed pack declares (a delegate pack's runtime,
// with the pack that serves it missing) fails the bind naming the kind and the pack that asked,
// whatever the request.
func TestBinderRefusesAKindNoPackProvides(t *testing.T) {
	for _, r := range []protocol.ToolchainRequest{{Kind: "ghostrt", Request: "3"}, {Kind: "ghostrt"}} {
		t.Run(fmt.Sprintf("request %q", r.Request), func(t *testing.T) {
			root := t.TempDir()
			d := protocol.Descriptor{Contract: protocol.ContractVersion, Pack: "acme", Version: "1.0.0",
				Depth: protocol.DepthDelegate, Resolution: "none"}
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
			b := &binder{p: p, offline: true}
			_, err = b.Bind(context.Background(), h, "app", []protocol.ToolchainRequest{r})
			if err == nil || !strings.Contains(err.Error(), `no installed pack provides toolchain kind "ghostrt", which pack acme needs`) {
				t.Errorf("Bind = %v, want the missing kind named", err)
			}
		})
	}
}

// A toolchain a plan says it needs and was not given (PlanResult.Needs) is bound beside the
// member's own from the next Bind on, by its features; one that cannot be had is asked for once,
// so the job ends on the plan's own error; toolchain-download = false forbids its download.
func TestBinderBindsWhatAPlanNeeds(t *testing.T) {
	root := t.TempDir()
	runtimes := filepath.Join(root, "runtimes")
	writeFiles(t, filepath.Join(runtimes, "acme-3.4.0"), map[string]string{"bin/acme": "#!/bin/sh\n", "VERSION": "3.4.0\n"})
	writeFiles(t, filepath.Join(runtimes, "acme-3.2.0"), map[string]string{"bin/acme": "#!/bin/sh\n", "bin/press": "", "VERSION": "3.2.0\n"})
	d := staticDescriptor(t, runtimes)
	d.Contract, d.Depth, d.Resolution = protocol.ContractVersion, protocol.DepthOwn, "none"
	d.Toolchains[0].Inspect.Features = []protocol.ToolchainFeature{{Name: "press", Marker: "bin/press"}}
	fetched := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fetched = true; w.WriteHeader(http.StatusNotFound) }))
	defer srv.Close()
	here := protocol.Platform{OS: runtime.GOOS, Arch: runtime.GOARCH}
	d.Toolchains[0].Catalog.Entries = []protocol.ToolchainCatalogEntry{{Version: "5.0.0", Platform: here, Features: []string{"press"},
		URL: srv.URL + "/acme.tar.gz", SHA256: strings.Repeat("a", 64), Archive: "tar.gz"}}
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
	b := &binder{p: p, on: func(s string) { notes = append(notes, s) },
		jobEnv: map[string]string{"JK_TOOLCHAIN_DOWNLOAD": "false"}}
	own := []protocol.ToolchainRequest{{Kind: "acmert", Request: "3", Level: "3"}}
	plan := func(request string) *pack.Plan {
		return &pack.Plan{Needs: []pack.Need{{Pack: "acme", ToolchainNeed: protocol.ToolchainNeed{Member: "app",
			Request: protocol.ToolchainRequest{Kind: "acmert", Request: request, Role: "press", Features: []string{"press"}}}}}}
	}
	if b.takeNeeds(nil) || b.takeNeeds(&pack.Plan{}) {
		t.Error("a plan without needs plans again")
	}
	if !b.takeNeeds(plan("3")) {
		t.Fatal("a plan's need did not plan again")
	}
	got, err := b.Bind(context.Background(), h, "app", own)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || filepath.Base(got[0].Home) != "acme-3.4.0" || got[1].Role != "press" || got[1].Member != "app" || filepath.Base(got[1].Home) != "acme-3.2.0" {
		t.Fatalf("bound %+v, want the member's own 3.4.0 and 3.2.0, the one with the feature", got)
	}
	if b.takeNeeds(plan("3")) {
		t.Error("the same need asked for twice: the job would plan forever")
	}
	if other, err := b.Bind(context.Background(), h, "lib", own); err != nil || len(other) != 1 {
		t.Errorf("another member got the need too: %+v, %v", other, err)
	}
	if !b.takeNeeds(plan("5")) {
		t.Fatal("another request of the role did not plan again")
	}
	if _, err := b.Bind(context.Background(), h, "app", own); err != nil {
		t.Fatal(err)
	}
	if fetched || !strings.Contains(strings.Join(notes, "\n"), "not downloaded") {
		t.Errorf("toolchain-download = false: fetched %v, notes %q", fetched, notes)
	}
}

// An install made while the daemon runs is taken by the next job whose role's request it meets
// and nothing did: one no install satisfied, and one an install of another line served. A request
// already met on its own line is not looked for again.
func TestBinderTakesAnInstallMadeSince(t *testing.T) {
	root := t.TempDir()
	runtimes := filepath.Join(root, "runtimes")
	install := func(v string) {
		writeFiles(t, filepath.Join(runtimes, "acme-"+v), map[string]string{"bin/acme": "#!/bin/sh\n", "VERSION": v + "\n"})
	}
	install("3.4.0")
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
	// Each call is a job of its own.
	bound := func(request, level string) string {
		t.Helper()
		got, err := (&binder{p: p}).Bind(context.Background(), h, "app", []protocol.ToolchainRequest{
			{Kind: "acmert", Request: request, Level: level, Role: "test", Stage: "test"}})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) == 0 {
			return ""
		}
		return filepath.Base(got[0].Home)
	}
	for range 2 {
		if other, none, own := bound("2", "2"), bound(">=5 <6", "5"), bound(">=3 <4", "3"); other != "acme-3.4.0" || none != "" || own != "acme-3.4.0" {
			t.Fatalf("bound %q, %q and %q with only 3.4.0 installed", other, none, own)
		}
	}
	install("5.0.0")
	if got := bound(">=3 <4", "3"); got != "acme-3.4.0" {
		t.Errorf("the request 3.4.0 meets is bound to %q", got)
	}
	if got := bound(">=5 <6", "5"); got != "acme-5.0.0" {
		t.Errorf("the request nothing met is bound to %q once 5.0.0 is there", got)
	}
	install("2.1.0")
	if got := bound("2", "2"); got != "acme-2.1.0" {
		t.Errorf("the request another line served is bound to %q once 2.1.0 is there", got)
	}
}
