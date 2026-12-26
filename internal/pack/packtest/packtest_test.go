package packtest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/pack/internal/toypack"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

func TestMain(m *testing.M) {
	if os.Getenv("JK_TOY_ROLE") != "" {
		toypack.Main()
	}
	os.Exit(m.Run())
}

func members(t *testing.T, pk string) []pack.Member {
	root := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("lib/src/a.txt", "pub fn a\n")
	write("app/src/b.txt", "pub fn b\n")
	tables := func(s string) json.RawMessage { return json.RawMessage(`{"` + pk + `":` + s + `}`) }
	return []pack.Member{
		{ID: "lib", Dir: filepath.Join(root, "lib"), Pack: pk, Tables: tables(`{}`)},
		{ID: "app", Dir: filepath.Join(root, "app"), Pack: pk, Tables: tables(`{"deps":["lib"],"package":true}`)},
	}
}

func TestToyInProcess(t *testing.T) {
	opt := toypack.Options{Pack: "toy", InProcess: true}
	res := Run(t, Peer{
		Pack:    "toy",
		Serve:   func(ctx context.Context, rwc io.ReadWriteCloser) error { return toypack.ServeHost(ctx, rwc, opt) },
		Workers: map[string]pack.Serve{"toyc": func(ctx context.Context, rwc io.ReadWriteCloser) error { return toypack.ServeWorker(ctx, rwc, opt) }},
	}, Options{Members: members(t, "toy"), Build: true})
	if len(res.Plan.Actions) != 3 || !res.Second.Success {
		t.Fatalf("result %+v", res)
	}
}

func TestToyProcess(t *testing.T) {
	exe, _ := os.Executable()
	d := &pack.Descriptor{Pack: "toy", Dir: t.TempDir(), Host: pack.HostLaunch{
		Argv: []string{exe}, Env: map[string]string{"JK_TOY_ROLE": "host", "JK_TOY_PACK": "toy"},
	}}
	Run(t, Peer{Descriptor: d}, Options{Members: members(t, "toy"), Build: true,
		Env: func() []string { return append(os.Environ(), "JK_TOY_EXE="+exe) }})
}

// recorder is a testing.TB that keeps failures instead of failing the test.
type recorder struct {
	testing.TB
	mu   sync.Mutex
	msgs []string
}

func (r *recorder) add(s string)              { r.mu.Lock(); r.msgs = append(r.msgs, s); r.mu.Unlock() }
func (r *recorder) Helper()                   {}
func (r *recorder) Error(a ...any)            { r.add(fmt.Sprint(a...)) }
func (r *recorder) Errorf(f string, a ...any) { r.add(fmt.Sprintf(f, a...)) }
func (r *recorder) Fatal(a ...any)            { r.add(fmt.Sprint(a...)); runtime.Goexit() }
func (r *recorder) Fatalf(f string, a ...any) { r.add(fmt.Sprintf(f, a...)); runtime.Goexit() }

func runRecorded(t *testing.T, peer Peer, opts Options) []string {
	r := &recorder{TB: t}
	done := make(chan struct{})
	go func() { defer close(done); Run(r, peer, opts) }()
	<-done
	return r.msgs
}

// badHost answers like a pack host with the given flaws.
func badHost(desc protocol.Descriptor, actions []protocol.Action, answerUnknown bool) pack.Serve {
	return func(ctx context.Context, rwc io.ReadWriteCloser) error {
		mux := rpc.NewMux()
		mux.Register("pack/describe", rpc.Typed(func(context.Context, protocol.DescribeParams) (protocol.Descriptor, error) { return desc, nil }))
		mux.Register("member/read", rpc.Typed(func(_ context.Context, p protocol.MemberReadParams) (protocol.MemberReadResult, error) {
			return protocol.MemberReadResult{Name: p.Member}, nil
		}))
		mux.Register("plan/actions", rpc.Typed(func(context.Context, protocol.PlanParams) (protocol.PlanResult, error) {
			return protocol.PlanResult{Actions: actions}, nil
		}))
		mux.Register("pack/shutdown", rpc.HandlerFunc(func(_ context.Context, req *rpc.Request) (any, error) {
			c := req.Conn()
			go func() { _ = c.Shutdown(context.Background()) }()
			return struct{}{}, nil
		}))
		if answerUnknown {
			mux.Fallback(rpc.HandlerFunc(func(context.Context, *rpc.Request) (any, error) { return struct{}{}, nil }))
		}
		c := rpc.NewConn(rwc, rwc, rpc.Options{Handler: mux})
		<-c.Done()
		return nil
	}
}

func TestFlawedPacksAreReported(t *testing.T) {
	good := protocol.Descriptor{Contract: protocol.ContractVersion, Pack: "bad", Version: "1", Depth: "intercept", Resolution: "none",
		StepKinds: []protocol.StepKindDecl{{Kind: "bad:run"}}}
	okAction := protocol.Action{ID: "m:run", Member: "m", Kind: "bad:run", Key: protocol.KeyMaterial{Version: "1"},
		Outputs: []protocol.OutputDecl{{Name: "o", Path: "o", Kind: "file"}},
		Run:     protocol.Run{Exec: &protocol.Exec{Argv: []string{"true"}}}}
	mem := []pack.Member{{ID: "m", Dir: t.TempDir(), Pack: "bad"}}
	cases := []struct {
		name    string
		desc    func(*protocol.Descriptor)
		action  func(*protocol.Action)
		unknown bool
		members []pack.Member
		want    string
	}{
		{name: "clean", want: ""},
		{name: "bad depth", desc: func(d *protocol.Descriptor) { d.Depth = "deep" }, want: "depth"},
		{name: "unknown optional method", desc: func(d *protocol.Descriptor) { d.Methods = []string{"bogus/x"} }, want: "bogus/x"},
		{name: "resolution without deps/resolve", desc: func(d *protocol.Descriptor) { d.Resolution = "own" }, want: "deps/resolve"},
		{name: "answers unknown methods", unknown: true, want: "method-not-found"},
		{name: "action fails validation", members: mem, action: func(a *protocol.Action) { a.Run = protocol.Run{} }, want: "exactly one of worker and exec"},
		{name: "action breaks the schema", members: mem, action: func(a *protocol.Action) { a.Outputs[0].Kind = "socket" }, want: "plan/actions result"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d, a := good, okAction
			a.Outputs = append([]protocol.OutputDecl{}, okAction.Outputs...)
			if c.desc != nil {
				c.desc(&d)
			}
			if c.action != nil {
				c.action(&a)
			}
			msgs := runRecorded(t, Peer{Pack: "bad", Serve: badHost(d, []protocol.Action{a}, c.unknown)}, Options{Members: c.members})
			all := strings.Join(msgs, "\n")
			if c.want == "" {
				if len(msgs) > 0 {
					t.Fatalf("clean pack reported: %s", all)
				}
				return
			}
			if !strings.Contains(all, c.want) {
				t.Fatalf("reports %q lack %q", all, c.want)
			}
		})
	}
}
