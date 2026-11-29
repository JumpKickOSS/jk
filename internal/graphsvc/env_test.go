package graphsvc

import (
	"context"
	"maps"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/protocol"
)

// envSource is fakeSource whose pack asks for the GO* variables of the asker's environment;
// an asker without one stands for {GOPATH: /min} (jkd's minimal environment).
type envSource struct{ *fakeSource }

func (e envSource) Workspace(ctx context.Context, dir string) (Workspace, error) {
	w, err := e.fakeSource.Workspace(ctx, dir)
	w.PackEnv = func(pack string, env map[string]string) map[string]string {
		if env == nil {
			env = map[string]string{"GOPATH": "/min", "TERM": "dumb"}
		}
		out := map[string]string{}
		for k, v := range env {
			if strings.HasPrefix(k, "GO") {
				out[k] = v
			}
		}
		return out
	}
	return w, err
}

func (f *fakeSource) lastCall(t *testing.T) protocol.ExtractParams {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		t.Fatal("no exact call")
	}
	return f.calls[len(f.calls)-1]
}

// exactFiles counts the files with exact facts in g.
func exactFiles(g *graph.Graph) int {
	n := 0
	for _, p := range []string{"a.go", "b.go"} {
		if nd, ok := g.Node("file:" + p); ok && nd.Tier == graph.Exact {
			n++
		}
	}
	return n
}

// The exact pass runs in the asker's environment as far as the pack asks for it; that part is
// the identity of the facts: another asker's value drops them (answers are syntactic until the
// pass in its environment lands), a variable the pack does not ask for changes nothing, a
// question without an environment takes the last asker's, and the identity survives a restart.
func TestExactPassRunsInTheAskersEnvironment(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeTree(t, root, fixture)
	src := &fakeSource{root: root, exact: true, typed: true}
	s := newService(t, state, envSource{src}, nil)
	bg := context.Background()
	settled := func(ctx context.Context) View {
		t.Helper()
		v, err := s.Settled(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	wantEnv := func(want map[string]string) {
		t.Helper()
		if got := src.lastCall(t).Env; !maps.Equal(got, want) {
			t.Fatalf("the exact pass got env %v, want %v", got, want)
		}
	}

	// No asker gave one: jkd's minimal environment, as far as the pack asks.
	if v := settled(bg); !v.Exact {
		t.Fatalf("first pass: %q", v.Note)
	}
	wantEnv(map[string]string{"GOPATH": "/min"})

	alice := map[string]string{"GOFLAGS": "-tags=a", "TERM": "xterm", "SECRET": "s3"}
	v := settled(WithEnv(bg, alice))
	wantEnv(map[string]string{"GOFLAGS": "-tags=a"})
	if !v.Exact || src.callCount() != 2 {
		t.Fatalf("alice: exact %v, %d calls", v.Exact, src.callCount())
	}

	// The same keyed values from another shell, and a question with no environment: the facts
	// are current, no pass.
	settled(WithEnv(bg, map[string]string{"GOFLAGS": "-tags=a", "TERM": "screen"}))
	settled(bg)
	if n := src.callCount(); n != 2 {
		t.Fatalf("%d calls: an unkeyed variable or no environment re-ran the pass", n)
	}

	// Bob's GOFLAGS differ: alice's facts are gone at once, even while his pass is held.
	gate := make(chan struct{})
	src.set(func(f *fakeSource) { f.gate = gate })
	bob := map[string]string{"GOFLAGS": "-tags=b"}
	v, err := s.Graph(WithEnv(bg, bob), root)
	if err != nil {
		t.Fatal(err)
	}
	if n := exactFiles(v.Graph); n != 0 || v.Exact || v.Tier != "syntactic" {
		t.Fatalf("bob's answer during his pass: %d files exact, tier %s: alice's facts answered him", n, v.Tier)
	}
	close(gate)
	src.set(func(f *fakeSource) { f.gate = nil })
	if v = settled(bg); !v.Exact || exactFiles(v.Graph) != 2 {
		t.Fatalf("after bob's pass: %q", v.Note)
	}
	wantEnv(bob)

	// An edit asked about with no environment re-runs in the last asker's (bob's).
	writeFile(t, root, "b.go", "package m\n\nfunc World() string { return \"w\" }\n")
	settled(bg)
	wantEnv(bob)

	// A pass that lands after the asker's environment changed is not applied.
	gate = make(chan struct{})
	src.set(func(f *fakeSource) { f.gate = gate })
	writeFile(t, root, "a.go", "package m\n\nfunc Hello() string { return \"hi\" }\n")
	if _, err := s.Graph(WithEnv(bg, alice), root); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); src.lastCall(t).Env["GOFLAGS"] != "-tags=a"; {
		if time.Now().After(deadline) {
			t.Fatal("alice's pass did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := s.Graph(WithEnv(bg, bob), root); err != nil {
		t.Fatal(err)
	}
	// Alice's pass lands; bob's is held: nothing exact may answer meanwhile.
	gate2 := make(chan struct{})
	src.set(func(f *fakeSource) { f.gate = gate2 })
	close(gate)
	for deadline := time.Now().Add(5 * time.Second); src.lastCall(t).Env["GOFLAGS"] != "-tags=b"; {
		if time.Now().After(deadline) {
			t.Fatal("bob's pass did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	// Status does not refresh (a refresh would drop alice's facts again): what the pass applied.
	if m := mustStatus(t, s, root).Members[0]; m.ExactFiles != 0 {
		t.Fatalf("%d files have facts from alice's pass, which landed after bob asked", m.ExactFiles)
	}
	close(gate2)
	src.set(func(f *fakeSource) { f.gate = nil })
	if v = settled(bg); !v.Exact {
		t.Fatalf("after the switch: %q", v.Note)
	}
	wantEnv(bob)
	st := wsOf(s, root)
	st.mu.Lock()
	got := st.members["."].Env["go"]
	st.mu.Unlock()
	if want := envKey(map[string]string{"GOFLAGS": "-tags=b"}); got != want {
		t.Fatalf("the member's facts are recorded under %s, want bob's %s", got, want)
	}
	waitPersisted(t, s)

	// After a restart: a question without an environment is answered from the facts on disk; one
	// with bob's keeps them; alice's re-runs the pass.
	src2 := &fakeSource{root: root, exact: true, typed: true}
	s2 := newService(t, state, envSource{src2}, nil)
	for _, ctx := range []context.Context{bg, WithEnv(bg, bob)} {
		if v, err := s2.Settled(ctx, root); err != nil || !v.Exact {
			t.Fatalf("after a restart: %v %q", err, v.Note)
		}
	}
	if n := src2.callCount(); n != 0 {
		t.Fatalf("%d exact calls after a restart with the same environment", n)
	}
	if v, err := s2.Settled(WithEnv(bg, alice), root); err != nil || !v.Exact {
		t.Fatalf("alice after a restart: %v %q", err, v.Note)
	}
	wantEnv2 := src2.lastCall(t).Env
	if !maps.Equal(wantEnv2, map[string]string{"GOFLAGS": "-tags=a"}) {
		t.Fatalf("alice's pass after a restart got %v", wantEnv2)
	}
}
