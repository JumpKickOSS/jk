package pack

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/pack/internal/toypack"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/protocol"
)

type ioRWC = io.ReadWriteCloser

func TestMain(m *testing.M) {
	if os.Getenv("JK_TOY_ROLE") != "" {
		toypack.Main()
	}
	os.Exit(m.Run())
}

// ws is a workspace with the toy pack registered out of process (a re-executed test binary).
type ws struct {
	t     *testing.T
	root  string
	log   string
	m     *Manager
	cache *action.Cache
	s     *sched.Scheduler
	seen  int    // log lines already counted
	cfg   Config // what the manager was made with (a restart makes another from it)
	extra []string
	dir   string // the workspace's directory under root
	// uploads is the runs' upload decision (action.Uploading), as a job's would be.
	uploads bool

	mu     sync.Mutex
	events []protocol.JobEvent
}

type wsOpt func(*ws, *Config)

func withConfig(f func(*Config)) wsOpt {
	return func(_ *ws, c *Config) { f(c) }
}

func withEnv(kv ...string) wsOpt {
	return func(w *ws, _ *Config) { w.extra = append(w.extra, kv...) }
}

func newWS(t *testing.T, packs []string, opts ...wsOpt) *ws {
	t.Helper()
	root := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	store, err := cas.Open(filepath.Join(root, ".cache", "cas"))
	if err != nil {
		t.Fatal(err)
	}
	cache, err := action.New(filepath.Join(root, ".cache", "actions"), store)
	if err != nil {
		t.Fatal(err)
	}
	w := &ws{t: t, root: root, dir: "ws", log: filepath.Join(root, "exec.log"), cache: cache, s: sched.New(sched.Config{Slots: 4})}
	cfg := Config{
		JkdVersion: "9.9.9", WorkspaceRoot: filepath.Join(root, "ws"), MemoryBudget: 2 << 30,
		Cache: cache, ReapEvery: 20 * time.Millisecond,
		Logf: func(f string, a ...any) {
			line := fmt.Sprintf(f, a...)
			t.Log("pack: " + line)
			if strings.Contains(line, "its connection did not close within") {
				t.Error("a stop hung on its peer's connection until stopCloseWait ended the wait: " + line)
			}
		},
		// A roomy host, not this one: how many slots a worker is offered must not depend on what
		// else the machine running the tests holds (a busy 16 GiB Mac offered one).
		HostMemory: func() proc.HostMemory { return proc.HostMemory{Total: 64 << 30, Available: 48 << 30} },
	}
	for _, o := range opts {
		o(w, &cfg)
	}
	cfg.Env = func() []string {
		return append(os.Environ(), append([]string{"JK_TOY_LOG=" + w.log, "JK_TOY_EXE=" + exe}, w.extra...)...)
	}
	w.cfg = cfg
	w.m = New(cfg)
	// Cleanups run last first: the manager shuts down, then the shared pools, then no host or
	// worker started for w may be left, then t's directories go.
	t.Cleanup(func() {
		if pids := toyProcesses(w.log); len(pids) > 0 {
			t.Errorf("toy hosts or workers left running after the test's shutdown: pids %v", pids)
		}
	})
	if shared := cfg.Pools; shared != nil {
		// Shared pools are their creator's to shut down, as the daemon's are (Pipeline.Close),
		// before any workspace's directories go: a worker may run from them.
		t.Cleanup(shared.Shutdown)
	}
	// The manager w holds when t ends: a restart (keep_test.go) replaced the first, and the
	// replacement's host runs from t's directories (Windows cannot remove them under it).
	shutDownAtEnd(t, func() *Manager { return w.m })
	for _, p := range packs {
		w.register(p, 0)
	}
	return w
}

// checkout is another checkout of w's project, at dir under w's root: a manager of its own, under the
// same home.
func (w *ws) checkout(dir string, packs ...string) *ws {
	w.t.Helper()
	o := &ws{t: w.t, root: w.root, dir: dir, log: w.log, cache: w.cache, s: w.s, cfg: w.cfg, extra: w.extra}
	o.cfg.WorkspaceRoot = filepath.Join(w.root, dir)
	o.m = New(o.cfg)
	shutDownAtEnd(w.t, func() *Manager { return o.m })
	for _, p := range packs {
		o.register(p, 0)
	}
	return o
}

// shutDownAtEnd shuts down, when t ends, the manager m returns then: what it runs in the
// background logs through t, and its hosts run from t's directories.
func shutDownAtEnd(t *testing.T, m func() *Manager) {
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), hungAfter)
		defer cancel()
		_ = m().Shutdown(ctx)
	})
}

// register writes <root>/packs/<name>/pack.json for the toy host and registers it.
func (w *ws) register(name string, idleMs int64) {
	w.t.Helper()
	exe, _ := os.Executable()
	dir := filepath.Join(w.root, "packs", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		w.t.Fatal(err)
	}
	d := map[string]any{"pack": name, "host": map[string]any{
		"argv": []string{exe, "-toy.pack=${pack}"}, "env": map[string]string{"JK_TOY_ROLE": "host", "JK_TOY_PACK": name},
		"memory": map[string]any{"defaultBytes": 32 << 20}, "idleMs": idleMs,
	}}
	b, _ := json.Marshal(d)
	if err := os.WriteFile(filepath.Join(dir, DescriptorFile), b, 0o644); err != nil {
		w.t.Fatal(err)
	}
	desc, err := ReadDescriptor(filepath.Join(dir, DescriptorFile))
	if err != nil {
		w.t.Fatal(err)
	}
	if err := w.m.Register(desc); err != nil {
		w.t.Fatal(err)
	}
}

// member writes the member's files and returns it.
func (w *ws) member(id, pack, table string, files map[string]string) Member {
	w.t.Helper()
	dir := filepath.Join(w.root, w.dir, filepath.FromSlash(id))
	for rel, body := range files {
		w.write(id, rel, body)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		w.t.Fatal(err)
	}
	return Member{ID: id, Dir: dir, Pack: pack, Tables: json.RawMessage(`{"` + pack + `":` + table + `}`)}
}

func (w *ws) write(member, rel, body string) {
	w.t.Helper()
	p := filepath.Join(w.root, w.dir, filepath.FromSlash(member), filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

func (w *ws) out(member, rel string) string {
	w.t.Helper()
	b, err := os.ReadFile(filepath.Join(w.root, w.dir, "target", filepath.FromSlash(member), filepath.FromSlash(rel)))
	if err != nil {
		w.t.Fatal(err)
	}
	return string(b)
}

func (w *ws) plan(members ...Member) *Plan {
	w.t.Helper()
	p, err := w.m.Plan(context.Background(), PlanRequest{Verb: "build", Members: members})
	if err != nil {
		w.t.Fatal(err)
	}
	return p
}

func (w *ws) Event(e protocol.JobEvent) {
	w.mu.Lock()
	w.events = append(w.events, e)
	w.mu.Unlock()
}

func (w *ws) run(ctx context.Context, p *Plan) *sched.Result {
	w.t.Helper()
	r, err := w.m.Run(action.Uploading(ctx, w.uploads), w.s, "job", p, RunOptions{Sink: w}, nil, sched.KeepGoing)
	if err != nil {
		w.t.Fatal(err)
	}
	w.sayFailures(r)
	return r
}

// sayFailures logs why each failed step of r failed: a test that wanted another status prints the
// statuses alone.
func (w *ws) sayFailures(r *sched.Result) {
	for _, id := range slices.Sorted(maps.Keys(r.Nodes)) {
		if n := r.Nodes[id]; n.Err != nil {
			w.t.Logf("%s %s: %v", id, n.Status, n.Err)
		}
	}
}

// executed returns the executions logged since the last call, sorted as logged.
func (w *ws) executed() []string {
	b, _ := os.ReadFile(w.log)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) == 1 && lines[0] == "" {
		lines = nil
	}
	fresh := lines[w.seen:]
	w.seen = len(lines)
	return fresh
}

func statuses(r *sched.Result) map[string]string {
	out := map[string]string{}
	for id, n := range r.Nodes {
		out[id] = n.Status.String()
	}
	return out
}

// labels are the label texts step has said so far.
func (w *ws) labels(step string) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []string
	for _, e := range w.events {
		if l, ok := e.(*protocol.StepLabel); ok && l.Step == step {
			out = append(out, l.Text)
		}
	}
	return out
}
