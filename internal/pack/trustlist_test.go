package pack

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"jumpkick.build/jk/internal/filesum"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/trust"
	"jumpkick.build/jk/protocol"
)

// trustAskingHost is an in-process pack host whose plan/actions asks jkd for the plugin trust
// list (trust/plugins), as the Java pack's planner does before it runs a third-party plugin.
type trustAskingHost struct {
	mu      sync.Mutex
	answers []protocol.TrustPluginsResult
	errs    []error
}

func (h *trustAskingHost) serve(ctx context.Context, rwc ioRWC) error {
	mux := rpc.NewMux()
	var conn *rpc.Conn
	ready := make(chan struct{})
	mux.Register("pack/describe", rpc.Typed(func(_ context.Context, _ protocol.DescribeParams) (protocol.Descriptor, error) {
		return protocol.Descriptor{Contract: protocol.ContractVersion, Pack: "tr", Version: "1", Depth: protocol.DepthOwn, Resolution: "none",
			StepKinds: []protocol.StepKindDecl{{Kind: "tr:x", Label: "x"}}}, nil
	}))
	mux.Register("member/read", rpc.Typed(func(_ context.Context, p protocol.MemberReadParams) (protocol.MemberReadResult, error) {
		return protocol.MemberReadResult{Name: filepath.Base(p.Dir)}, nil
	}))
	mux.Register("plan/actions", rpc.Typed(func(ctx context.Context, _ protocol.PlanParams) (protocol.PlanResult, error) {
		<-ready
		var r protocol.TrustPluginsResult
		err := conn.Call(ctx, "trust/plugins", protocol.TrustPluginsParams{}, &r)
		h.mu.Lock()
		h.answers = append(h.answers, r)
		h.errs = append(h.errs, err)
		h.mu.Unlock()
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

func (h *trustAskingHost) last(t *testing.T) (protocol.TrustPluginsResult, error) {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.answers) == 0 {
		t.Fatal("the host never asked trust/plugins")
	}
	return h.answers[len(h.answers)-1], h.errs[len(h.errs)-1]
}

// A pack never reads the plugin trust list itself: jkd checks it (owner and mode here, owner and
// ACL on Windows) and answers trust/plugins with the entries it read from the file it checked; a
// list another account may write is answered with the refusal, naming the file, and no entry; no
// list is an empty one. jkd without a home serves no list, so the pack trusts nothing (JK-Q69V6).
func TestTrustPluginsIsJkdsCheckedRead(t *testing.T) {
	home := t.TempDir()
	state := filepath.Join(home, "state")
	if err := osfile.MkdirPrivate(state); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(state, "trusted-plugins.toml")
	key := "sha256:" + strings.Repeat("a", 64)
	w := newWS(t, nil, func(_ *ws, c *Config) { c.Home = home })
	h := &trustAskingHost{}
	if err := w.m.RegisterInProcess(InProcess{Pack: "tr", Host: h.serve}); err != nil {
		t.Fatal(err)
	}
	m := w.member("app", "tr", `{}`, map[string]string{"a.txt": "x"})
	plan := func() {
		t.Helper()
		if _, err := w.m.Plan(context.Background(), PlanRequest{Verb: "build", Members: []Member{m}, NoCache: true}); err != nil {
			t.Fatal(err)
		}
	}

	plan()
	if r, err := h.last(t); err != nil || r.File != file || len(r.Entries) != 0 || r.Refused != "" {
		t.Fatalf("no list: %+v %v, want an empty list at %s", r, err, file)
	}

	if err := os.WriteFile(file, []byte("plugins = [\n  \""+key+"\",\n]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	plan()
	if r, err := h.last(t); err != nil || len(r.Entries) != 1 || r.Entries[0] != key || r.Refused != "" {
		t.Fatalf("a private list: %+v %v, want [%s]", r, err, key)
	}

	if runtime.GOOS != "windows" {
		if err := os.Chmod(file, 0o666); err != nil {
			t.Fatal(err)
		}
		plan()
		r, err := h.last(t)
		if err != nil || len(r.Entries) != 0 || !strings.Contains(r.Refused, file) || !strings.Contains(r.Refused, "jk trusts nothing") {
			t.Fatalf("a list others may write: %+v %v, want a refusal naming %s and no entry", r, err, file)
		}
	}

	// No home: jkd serves no list.
	w2 := newWS(t, nil)
	h2 := &trustAskingHost{}
	if err := w2.m.RegisterInProcess(InProcess{Pack: "tr", Host: h2.serve}); err != nil {
		t.Fatal(err)
	}
	m2 := w2.member("app", "tr", `{}`, map[string]string{"a.txt": "x"})
	if _, err := w2.m.Plan(context.Background(), PlanRequest{Verb: "build", Members: []Member{m2}, NoCache: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := h2.last(t); err == nil {
		t.Fatal("trust/plugins answered with no home")
	}
}

// Who may write the plugin trust list is part of an answer that read it: a permission change alone,
// which moves no byte, plans again, both when it opens the list to others and when it closes it.
func TestATrustListsPermissionPlansAgain(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a mode is no ACL: e2e's TestThirdPartyPlugin opens the list there")
	}
	defer filesum.SetRacyWindow(0)()
	state := t.TempDir()
	if err := os.Chmod(state, 0o700); err != nil {
		t.Fatal(err)
	}
	list := filepath.Join(state, trust.PluginsFileName)
	if err := os.WriteFile(list, []byte("plugins = []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w, _ := planCacheWS(t, `{}`, withEnv("JK_TOY_READS="+list))
	lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "x\n"})
	w.plan(lib)
	for i, step := range []struct {
		mode  os.FileMode
		asked int
	}{{0o600, 0}, {0o666, 1}, {0o666, 0}, {0o600, 1}, {0o600, 0}} {
		if err := os.Chmod(list, step.mode); err != nil {
			t.Fatal(err)
		}
		if p := w.plan(lib); p.Asked != step.asked {
			t.Errorf("plan %d, the list %o: asked the host %d times, want %d", i+1, step.mode, p.Asked, step.asked)
		}
	}
}
