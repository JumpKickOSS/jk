package graphsvc

import (
	"context"
	"errors"
	"maps"
	"strings"
	"sync/atomic"
	"testing"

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
	if e := s.Env(root); e != nil {
		t.Fatalf("Env before any asker gave one: %v", e)
	}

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
	// Env, what jkd's own builds for the graph run in, is the last asker's whole environment.
	if e := s.Env(root); !maps.Equal(e, map[string]string{"GOFLAGS": "-tags=a", "TERM": "screen"}) {
		t.Fatalf("Env %v, want the last asker's", e)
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
	src.waitCalls(t, "alice's pass", func(c []protocol.ExtractParams) bool {
		return len(c) > 0 && c[len(c)-1].Env["GOFLAGS"] == "-tags=a"
	})
	if _, err := s.Graph(WithEnv(bg, bob), root); err != nil {
		t.Fatal(err)
	}
	// Alice's pass lands; bob's is held: nothing exact may answer meanwhile.
	gate2 := make(chan struct{})
	src.set(func(f *fakeSource) { f.gate = gate2 })
	close(gate)
	src.waitCalls(t, "bob's pass", func(c []protocol.ExtractParams) bool {
		return len(c) > 0 && c[len(c)-1].Env["GOFLAGS"] == "-tags=b"
	})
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

// buildSource is fakeSource whose pack's extractor is of a build.
type buildSource struct {
	*fakeSource
	build string
}

func (b buildSource) Workspace(ctx context.Context, dir string) (Workspace, error) {
	w, err := b.fakeSource.Workspace(ctx, dir)
	w.ExtractorBuild = func(string) string { return b.build }
	return w, err
}

// A daemon with another build of the pack's extractor makes the stored exact facts anew, with no
// digest or basis of them offered as held; one with the same build answers from them.
func TestAnotherExtractorMakesTheFactsAnew(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeTree(t, root, fixture)
	ctx := context.Background()
	for i, c := range []struct {
		build string
		calls int
	}{{"one", 1}, {"one", 0}, {"two", 1}, {"two", 0}} {
		src := &fakeSource{root: root, exact: true, typed: true}
		s := newService(t, state, buildSource{src, c.build}, nil)
		v, err := s.Settled(ctx, root)
		if err != nil || !v.Exact || exactFiles(v.Graph) != 2 {
			t.Fatalf("daemon %d: %v, exact %v %q", i, err, v.Exact, v.Note)
		}
		if n := src.callCount(); n != c.calls {
			t.Errorf("daemon %d with extractor %s: %d exact passes, want %d", i, c.build, n, c.calls)
		}
		if c.calls > 0 {
			if in := src.lastCall(t); len(in.Held) > 0 || len(in.HeldBases) > 0 {
				t.Errorf("daemon %d: the pass was offered the other extractor's facts: %v %v", i, in.Held, in.HeldBases)
			}
		}
		waitPersisted(t, s)
		s.Close()
	}
}

// A question in the environment of the pass running (the member's first, so no facts carry an
// identity yet) waits for that pass instead of queueing another behind it: the pass's facts, or
// its failure, land as this asker's. Before, every question during a first pass queued a second
// pass, and a failure was followed at once by a doomed pass and an answer saying "ask again".
// A question in another environment still queues its own.
func TestQuestionDuringPassInItsEnvironment(t *testing.T) {
	for _, c := range []struct {
		name  string
		fail  error
		other map[string]string // the second asker's environment
		calls int
	}{
		{"the pass lands", nil, map[string]string{"GOFLAGS": "-tags=x"}, 1},
		{"the pass fails", errors.New("the compiler failed"), map[string]string{"GOFLAGS": "-tags=x"}, 1},
		{"another environment", nil, map[string]string{"GOFLAGS": "-tags=y"}, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			writeTree(t, root, fixture)
			gate := make(chan struct{})
			src := &fakeSource{root: root, exact: true, fail: c.fail, gate: gate}
			s := New(Config{StateDir: t.TempDir(), AnswerWait: -1, BuildWait: -1}, envSource{src})
			t.Cleanup(func() { s.Close() })
			ctx := context.Background()
			asker := map[string]string{"GOFLAGS": "-tags=x", "HOME": "/a"}
			if _, err := s.Answer(WithEnv(ctx, asker), root); err != nil {
				t.Fatal(err)
			}
			src.waitCalls(t, "the first pass", func(cs []protocol.ExtractParams) bool { return len(cs) == 1 })
			v, err := s.Answer(WithEnv(ctx, c.other), root)
			if err != nil {
				t.Fatal(err)
			}
			if len(v.Passes) != 1 || !v.Passes[0].Running {
				t.Errorf("the answer during the pass: passes %+v", v.Passes)
			}
			close(gate)
			v, err = s.Settled(WithEnv(ctx, c.other), root)
			if err != nil {
				t.Fatal(err)
			}
			if n := src.callCount(); n != c.calls {
				t.Errorf("%d passes, want %d", n, c.calls)
			}
			if (c.fail == nil) != v.Exact {
				t.Errorf("exact %v, failed %v", v.Exact, v.Failed)
			}
		})
	}
}

// identSource is envSource whose pack answers the identity of its facts (Workspace.EnvIdentity):
// the GOFLAGS the environment resolves to, whatever else it holds, or ident's error.
type identSource struct {
	envSource
	asked *atomic.Int32
	err   *atomic.Pointer[error]
}

func (e identSource) Workspace(ctx context.Context, dir string) (Workspace, error) {
	w, err := e.envSource.Workspace(ctx, dir)
	pe := w.PackEnv
	w.PackEnv = func(pack string, env map[string]string) map[string]string {
		out := pe(pack, env)
		if v, ok := env["HOME"]; ok {
			out["HOME"] = v // handed, so in the raw key, but resolved away by the identity
		}
		return out
	}
	w.EnvIdentity = func(ctx context.Context, pack string, env map[string]string) (string, bool, error) {
		e.asked.Add(1)
		if p := e.err.Load(); p != nil {
			return "", true, *p
		}
		return "flags:" + env["GOFLAGS"], true, nil
	}
	return w, err
}

// A pack that answers its facts' identity keeps them for an asker whose environment differs only
// where the pack resolves it alike, and is asked once per distinct environment; an asker whose
// settings differ has them set aside, and the answer says why until its pass lands; a pack that
// fails to answer is keyed on the environment's values (JK-1ZNDZ).
func TestFactsKeyedOnThePacksIdentity(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, fixture)
	src := &fakeSource{root: root, exact: true, typed: true}
	is := identSource{envSource{src}, &atomic.Int32{}, &atomic.Pointer[error]{}}
	s := newService(t, t.TempDir(), is, nil)
	bg := context.Background()
	settled := func(env map[string]string) View {
		t.Helper()
		v, err := s.Settled(WithEnv(bg, env), root)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	shell := map[string]string{"GOFLAGS": "-tags=a", "HOME": "/shell"}
	if v := settled(shell); !v.Exact || src.callCount() != 1 {
		t.Fatalf("the shell's pass: %q, %d calls", v.Note, src.callCount())
	}
	asked := is.asked.Load()
	settled(shell)
	if n := is.asked.Load(); n != asked {
		t.Errorf("the identity was asked again for the same environment (%d times, was %d)", n, asked)
	}

	agent := map[string]string{"GOFLAGS": "-tags=a", "HOME": "/agent"}
	gate := make(chan struct{})
	src.set(func(f *fakeSource) { f.gate = gate })
	v, err := s.Graph(WithEnv(bg, agent), root)
	if err != nil {
		t.Fatal(err)
	}
	if !v.Exact || len(v.Passes) != 0 || exactFiles(v.Graph) != 2 {
		t.Fatalf("the agent's question, HOME differing: tier %s, %d passes, %q", v.Tier, len(v.Passes), v.Note)
	}

	other := map[string]string{"GOFLAGS": "-tags=b", "HOME": "/agent"}
	v, err = s.Graph(WithEnv(bg, other), root)
	if err != nil {
		t.Fatal(err)
	}
	if v.Exact || exactFiles(v.Graph) != 0 || !strings.Contains(v.Note, "read in another environment") {
		t.Fatalf("a question under other settings: exact %v, %d files exact, %q", v.Exact, exactFiles(v.Graph), v.Note)
	}
	close(gate)
	src.set(func(f *fakeSource) { f.gate = nil })
	if v = settled(other); !v.Exact || strings.Contains(v.Note, "another environment") {
		t.Fatalf("after its pass: %q", v.Note)
	}

	// The pack cannot answer: the environment's values key the facts, so a HOME that differs
	// re-runs the pass, and the identity is asked again next time.
	failed := errors.New("no go command")
	is.err.Store(&failed)
	calls := src.callCount()
	if v = settled(map[string]string{"GOFLAGS": "-tags=b", "HOME": "/third"}); !v.Exact || src.callCount() != calls+1 {
		t.Fatalf("with no identity: %q, %d calls (was %d)", v.Note, src.callCount(), calls)
	}
	asked = is.asked.Load()
	is.err.Store(nil)
	settled(map[string]string{"GOFLAGS": "-tags=b", "HOME": "/third"})
	if is.asked.Load() == asked {
		t.Error("a failed identity was remembered")
	}
}
