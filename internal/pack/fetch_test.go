package pack

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// resolvingHost is an in-process pack host that resolves: its deps/resolve records the params it
// was sent and, when jkd said it serves fetch/get, fetches one document through jkd.
type resolvingHost struct {
	mu       sync.Mutex
	describe protocol.DescribeParams
	resolves []protocol.ResolveParams
	reads    []bool // member/read's offline, in order
	fetched  protocol.FetchResult
	fetchErr error
	// hold, when set, keeps deps/resolve from answering until it is closed (after its fetch).
	hold chan struct{}
}

func (h *resolvingHost) serve(ctx context.Context, rwc ioRWC) error {
	mux := rpc.NewMux()
	var conn *rpc.Conn
	ready := make(chan struct{}) // conn is set
	mux.Register("pack/describe", rpc.Typed(func(_ context.Context, p protocol.DescribeParams) (protocol.Descriptor, error) {
		h.mu.Lock()
		h.describe = p
		h.mu.Unlock()
		return protocol.Descriptor{Contract: protocol.ContractVersion, Pack: "reg", Version: "1", Depth: protocol.DepthOwn,
			Resolution: "own", StepKinds: []protocol.StepKindDecl{{Kind: "reg:x", Label: "x"}}}, nil
	}))
	mux.Register("member/read", rpc.Typed(func(_ context.Context, p protocol.MemberReadParams) (protocol.MemberReadResult, error) {
		h.mu.Lock()
		h.reads = append(h.reads, p.Offline)
		h.mu.Unlock()
		return protocol.MemberReadResult{Name: filepath.Base(p.Dir)}, nil
	}))
	mux.Register("deps/resolve", rpc.Typed(func(ctx context.Context, p protocol.ResolveParams) (protocol.ResolveResult, error) {
		h.mu.Lock()
		h.resolves = append(h.resolves, p)
		fetch := h.describe.Fetch
		h.mu.Unlock()
		if fetch {
			<-ready
			var r protocol.FetchResult
			err := conn.Call(ctx, "fetch/get", protocol.FetchParams{URL: "https://registry.example/index.json", Realm: "corp", Token: p.Token}, &r)
			h.mu.Lock()
			h.fetchErr = err
			if err == nil {
				h.fetched = r
			}
			h.mu.Unlock()
		}
		if h.hold != nil {
			<-h.hold
		}
		return protocol.ResolveResult{}, nil
	}))
	mux.Register("plan/actions", rpc.Typed(func(_ context.Context, _ protocol.PlanParams) (protocol.PlanResult, error) {
		return protocol.PlanResult{}, nil
	}))
	mux.Register("pack/shutdown", rpc.Typed(func(_ context.Context, _ json.RawMessage) (struct{}, error) {
		return struct{}{}, nil
	}))
	conn = rpc.NewConn(rwc, rwc, rpc.Options{Handler: mux})
	close(ready)
	select {
	case <-conn.Done():
	case <-ctx.Done():
	}
	return nil
}

// TestOfflineAndFetchReachTheResolvingPack proves a job's --offline reaches deps/resolve (it was
// only ever the manager's), and that a pack's fetch/get is served by Config.Fetch with the
// pack's cache directory, after pack/describe said jkd serves it.
func TestOfflineAndFetchReachTheResolvingPack(t *testing.T) {
	var asked []protocol.FetchParams
	var mu sync.Mutex
	caches := filepath.Join(t.TempDir(), "packs")
	w := newWS(t, nil, func(_ *ws, c *Config) {
		c.PackCaches = caches
		c.Fetch = func(_ context.Context, dir string, p protocol.FetchParams) (protocol.FetchResult, error) {
			mu.Lock()
			asked = append(asked, p)
			mu.Unlock()
			f, err := os.CreateTemp(dir, "f-*")
			if err != nil {
				return protocol.FetchResult{}, err
			}
			defer f.Close()
			_, _ = f.WriteString("{}")
			return protocol.FetchResult{Path: f.Name(), SizeBytes: 2}, nil
		}
	})
	h := &resolvingHost{}
	if err := w.m.RegisterInProcess(InProcess{Pack: "reg", Host: h.serve}); err != nil {
		t.Fatal(err)
	}
	m := w.member("app", "reg", `{}`, map[string]string{"a.txt": "x"})
	var offlineErr error
	for _, offline := range []bool{false, true} {
		if _, err := w.m.Plan(context.Background(), PlanRequest{Verb: "build", Members: []Member{m}, ResolveMode: protocol.ResolveLock,
			Request: &protocol.BuildRequest{Offline: offline, Force: !offline}}); err != nil {
			t.Fatal(err)
		}
		h.mu.Lock()
		if offline {
			offlineErr = h.fetchErr
		} else if h.fetchErr != nil {
			t.Errorf("online fetch/get: %v", h.fetchErr)
		}
		h.mu.Unlock()
	}
	// The offline resolve's fetch/get (it names the request's token) is refused before anything
	// reaches Config.Fetch: an offline job sends nothing to a registry.
	if offlineErr == nil || !strings.Contains(offlineErr.Error(), "offline") {
		t.Errorf("fetch/get of an offline resolve: %v, want a refusal naming offline", offlineErr)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.resolves) != 2 || h.resolves[0].Offline || !h.resolves[1].Offline {
		t.Fatalf("deps/resolve offline: %+v, want false then true", h.resolves)
	}
	// jk -F reaches the resolve the same way: no list the pack kept is believed.
	if !h.resolves[0].Force || h.resolves[1].Force {
		t.Errorf("deps/resolve force: %+v, want true then false", h.resolves)
	}
	// member/read too: a pack fetching what reading a manifest needs (a library registry) is told.
	if !slices.Equal(h.reads, []bool{false, true}) {
		t.Errorf("member/read offline: %v, want false then true", h.reads)
	}
	if !h.describe.Fetch {
		t.Fatalf("pack/describe did not say jkd serves fetch/get: %+v", h.describe)
	}
	want := filepath.Join(caches, "reg", "fetch")
	if filepath.Dir(h.fetched.Path) != want || h.fetched.SizeBytes != 2 {
		t.Fatalf("fetch/get answered %+v, want a file in %s", h.fetched, want)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(asked) != 1 || asked[0].Realm != "corp" || asked[0].URL != "https://registry.example/index.json" {
		t.Fatalf("Config.Fetch asked %+v", asked)
	}
}

// TestHostAwaitingFetchIsNotShed proves a host whose deps/resolve waits on jkd's fetch/get counts
// as busy, so memory pressure never stops it mid-solve (ShedFor stops idle hosts only; the
// lease ledger's Yield asks idle ones). (Two workspaces' hosts share the pack's fetch directory;
// each answer is its own os.CreateTemp file there, so they cannot collide.)
func TestHostAwaitingFetchIsNotShed(t *testing.T) {
	caches := filepath.Join(t.TempDir(), "packs")
	entered := make(chan struct{})
	release := make(chan struct{})
	w := newWS(t, nil, func(_ *ws, c *Config) {
		c.PackCaches = caches
		c.Fetch = func(_ context.Context, dir string, p protocol.FetchParams) (protocol.FetchResult, error) {
			close(entered)
			<-release
			f, err := os.CreateTemp(dir, "f-*")
			if err != nil {
				return protocol.FetchResult{}, err
			}
			defer f.Close()
			return protocol.FetchResult{Path: f.Name()}, nil
		}
	})
	h := &resolvingHost{}
	if err := w.m.RegisterInProcess(InProcess{Pack: "reg", Host: h.serve}); err != nil {
		t.Fatal(err)
	}
	m := w.member("app", "reg", `{}`, map[string]string{"a.txt": "x"})
	done := make(chan error, 1)
	go func() {
		_, err := w.m.Plan(context.Background(), PlanRequest{Verb: "build", Members: []Member{m}, ResolveMode: protocol.ResolveLock})
		done <- err
	}()
	<-entered
	host := w.m.hosts["reg"].current()
	far := w.m.cfg.Clock.Now().Add(time.Hour)
	if host.stopIdle(far, 0, "test") {
		t.Fatal("a host waiting on fetch/get was stopped as idle")
	}
	if (hostResident{host}).Idle() {
		t.Fatal("a host waiting on fetch/get reads as idle to the lease ledger")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.fetchErr != nil {
		t.Fatalf("fetch/get: %v", h.fetchErr)
	}
}

// TestSilentPlanSaysWhatItWaitsOn: a deps/resolve jkd hears nothing of for silentAfter is said, in
// jkd's log and as a note of the job: the URL of the registry request it waits on through jkd,
// or, with none in flight, that the host is busy or stuck on its own work.
func TestSilentPlanSaysWhatItWaitsOn(t *testing.T) {
	was := silentAfter
	silentAfter = 80 * time.Millisecond
	t.Cleanup(func() { silentAfter = was })
	for _, tc := range []struct {
		name  string
		fetch bool // the host fetches through jkd, which never answers until released
		want  string
	}{
		{"waiting on a fetch", true, "; it waits on GET https://registry.example/index.json (for "},
		{"busy on its own", false, "; no registry request of it is in flight through jkd: the host is busy or stuck on its own work"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			release := make(chan struct{})
			var logged []string
			var mu sync.Mutex
			w := newWS(t, nil, func(_ *ws, c *Config) {
				c.PackCaches = filepath.Join(t.TempDir(), "packs")
				c.Logf = func(format string, args ...any) {
					mu.Lock()
					logged = append(logged, fmt.Sprintf(format, args...))
					mu.Unlock()
				}
				if tc.fetch {
					c.Fetch = func(ctx context.Context, dir string, p protocol.FetchParams) (protocol.FetchResult, error) {
						<-release
						return protocol.FetchResult{NotFound: true}, nil
					}
				}
			})
			h := &resolvingHost{}
			if !tc.fetch {
				h.hold = release
			}
			if err := w.m.RegisterInProcess(InProcess{Pack: "reg", Host: h.serve}); err != nil {
				t.Fatal(err)
			}
			m := w.member("app", "reg", `{}`, map[string]string{"a.txt": "x"})
			notes := make(chan string, 16)
			ctx := WithNotes(context.Background(), func(s string) { notes <- s })
			done := make(chan error, 1)
			go func() {
				_, err := w.m.Plan(ctx, PlanRequest{Verb: "build", Members: []Member{m}, ResolveMode: protocol.ResolveLock})
				done <- err
			}()
			note := waitRecv(t, notes, "note from a silent deps/resolve")
			close(release)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(note, "pack reg: deps/resolve has heard nothing for ") || !strings.Contains(note, tc.want) {
				t.Errorf("note %q, want one naming %q", note, tc.want)
			}
			mu.Lock()
			defer mu.Unlock()
			if !slices.Contains(logged, note) {
				t.Errorf("jkd's log lacks the note %q: %q", note, logged)
			}
		})
	}
}

// Every request to a host carries a token, so what the pack asks jkd while it answers one that
// streams nothing (a tool's, a dependency question's) is answered with that caller's environment,
// where a login may be, and an offline one's is refused. A token the caller made up is not used.
func TestEveryRequestIsAnsweredForItsCaller(t *testing.T) {
	var logins []string
	w := newWS(t, nil, func(_ *ws, c *Config) {
		c.PackCaches = t.TempDir()
		c.Fetch = func(ctx context.Context, _ string, _ protocol.FetchParams) (protocol.FetchResult, error) {
			logins = append(logins, JobEnvOf(ctx)["REPO_TOKEN"])
			return protocol.FetchResult{NotFound: true}, nil
		}
	})
	serve := func(ctx context.Context, rwc ioRWC) error {
		mux := rpc.NewMux()
		var conn *rpc.Conn
		ready := make(chan struct{})
		mux.Register("pack/describe", rpc.Typed(func(context.Context, protocol.DescribeParams) (protocol.Descriptor, error) {
			return protocol.Descriptor{Contract: protocol.ContractVersion, Pack: "reg", Version: "1", Depth: protocol.DepthOwn, Resolution: "own"}, nil
		}))
		for _, method := range []string{"tool/resolve", "deps/tree", "toolchain/catalog"} {
			mux.Register(method, rpc.Typed(func(ctx context.Context, p struct {
				Token string `json:"token"`
				Root  string `json:"root"`
			}) (struct{}, error) {
				<-ready
				var r protocol.FetchResult
				return struct{}{}, conn.Call(ctx, "fetch/get", protocol.FetchParams{URL: "https://r.example/a", Token: p.Token, Root: p.Root}, &r)
			}))
		}
		conn = rpc.NewConn(rwc, rwc, rpc.Options{Handler: mux})
		close(ready)
		select {
		case <-conn.Done():
		case <-ctx.Done():
		}
		return nil
	}
	if err := w.m.RegisterInProcess(InProcess{Pack: "reg", Host: serve}); err != nil {
		t.Fatal(err)
	}
	h, err := w.m.Host("reg")
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithJobEnv(context.Background(), map[string]string{"REPO_TOKEN": "made-up"})
	call, release, err := h.Ready(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	for _, c := range []struct {
		method  string
		params  any
		by      func(context.Context, string, any, any) error
		offline bool
	}{
		{"tool/resolve", protocol.ToolResolveParams{Spec: "x"}, h.Call, false},
		{"deps/tree", protocol.DepsParams{Token: "r999"}, h.Call, false},
		{"toolchain/catalog", protocol.CatalogParams{Kind: "x"}, call, false},
		{"tool/resolve", protocol.ToolResolveParams{Spec: "x", Offline: true}, h.Call, true},
	} {
		logins = nil
		err := c.by(ctx, c.method, c.params, nil)
		if c.offline {
			if err == nil || !strings.Contains(err.Error(), "offline") || len(logins) > 0 {
				t.Errorf("offline %s: %v, sent %d", c.method, err, len(logins))
			}
			continue
		}
		if err != nil || len(logins) != 1 || logins[0] != "made-up" {
			t.Errorf("%s: %v, answered with the logins %q, want the caller's", c.method, err, logins)
		}
	}
}
