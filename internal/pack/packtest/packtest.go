// Package packtest checks a pack implementation against the pack and worker contracts, as jkd
// drives them. A pack's own tests call Run with its host (in process or as a descriptor of a
// process) and a few members of a fixture workspace:
//
//	func TestContract(t *testing.T) {
//		packtest.Run(t, packtest.Peer{Pack: "go", Serve: gopack.Serve}, packtest.Options{
//			Members: []pack.Member{{ID: ".", Dir: dir, Pack: "go"}},
//			Build:   true,
//		})
//	}
//
// What it checks:
//
//   - every line on the host's and its workers' connections, both ways, is a JSON-RPC message
//     whose params, result or error satisfy the contract's schemas, sent by a party allowed to
//     send it, and every request is answered once (worker and pack events name a live token);
//   - pack/describe answers a descriptor jkd accepts (name, depth, resolution, step kinds, worker
//     launches) whose optional methods are known ones;
//   - a method the pack does not serve is answered method-not-found or unsupported;
//   - with Members: member/read, deps/resolve (when the pack resolves) and plan/actions produce
//     actions that validate and join into one graph, and planning twice gives the same actions;
//   - with Build: the plan runs to success on the pack's workers and exec actions, and a second
//     run is served entirely from the cache;
//   - pack/shutdown is answered and the host stops.
package packtest

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/protocol"
	"jumpkick.build/jk/protocol/validate"
)

// Peer is the pack under test: an in-process host (Serve, with optional in-process Workers) or
// an on-disk Descriptor of a host process.
type Peer struct {
	Pack       string
	Serve      pack.Serve
	Workers    map[string]pack.Serve
	Descriptor *pack.Descriptor
}

// Options say how far to drive the pack.
type Options struct {
	// Members to read and plan; none checks only describe, unknown methods and shutdown.
	Members []pack.Member
	// Verb is plan/actions' verb (build by default).
	Verb    string
	Request *protocol.BuildRequest
	// Build runs the plan twice: the first must succeed, the second must be all cache hits.
	Build bool
	// OutputRoot receives the members' outputs (a temporary directory by default).
	OutputRoot string
	Toolchains pack.ToolchainResolver
	Bind       pack.ToolchainBinder
	Packages   pack.PackageFetcher
	// Env is the base environment of the host, workers and exec actions.
	Env     func() []string
	Timeout time.Duration
	// ResolveMode and Locks are deps/resolve's mode (frozen by default) and the lock sections
	// handed back to each pack, as a stored jk-lock.toml would give them.
	ResolveMode string
	Locks       map[string]json.RawMessage
	// Keep leaves the manager and its cache running after Run returns (Result.Manager,
	// Result.Cache), for tests that build again; they are shut down, and the wire's problems
	// reported, when the test ends.
	Keep bool
}

// Result is what Run saw, for further assertions.
type Result struct {
	Descriptor    protocol.Descriptor
	Plan          *pack.Plan
	First, Second *sched.Result
	// Manager and Cache are the pack manager and action cache Run used; with Options.Keep they
	// are still live, for further builds (Manager.Plan, Manager.Run).
	Manager *pack.Manager
	Cache   *action.Cache
}

var optional = map[string]bool{"creds/lookup": true,
	"toolchain/discover": true, "toolchain/inspect": true, "toolchain/select": true, "toolchain/catalog": true,
	"deps/resolve": true, "test/collect": true, "graph/extract": true, "refactor/verify": true,
	"deps/tree": true, "deps/why": true, "deps/outdated": true, "deps/edit": true,
	"project/templates": true, "project/new": true, "project/lint": true, "project/import": true, "project/export": true,
	"ide/model": true, "tool/resolve": true, "workspace/members": true, protocol.MethodWorkspaceHold: true,
}

// Run checks peer against the contracts. Failures are reported on t.
func Run(t testing.TB, peer Peer, opts Options) *Result {
	t.Helper()
	if opts.Timeout <= 0 {
		opts.Timeout = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), opts.Timeout)
	defer cancel()
	v, err := validate.New()
	if err != nil {
		t.Fatal(err)
	}
	wire := &wireCheck{v: v, peers: map[string]*peerState{}}
	tmp := t.TempDir()
	if opts.OutputRoot == "" {
		opts.OutputRoot = filepath.Join(tmp, "out")
	}
	var cache *action.Cache
	if opts.Build || opts.Keep {
		store, err := cas.Open(filepath.Join(tmp, "cas"))
		if err != nil {
			t.Fatal(err)
		}
		if cache, err = action.New(filepath.Join(tmp, "actions"), store); err != nil {
			t.Fatal(err)
		}
	}
	m := pack.New(pack.Config{
		JkdVersion: "0.0.0-packtest", WorkspaceRoot: tmp, OutputRoot: opts.OutputRoot, Cache: cache,
		Toolchains: opts.Toolchains, Env: opts.Env, Tap: wire.tap,
		Logf: func(f string, a ...any) { t.Logf("packtest: "+f, a...) },
	})
	finish := func() {
		sctx, scancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer scancel()
		_ = m.Shutdown(sctx)
		for _, p := range wire.problems() {
			t.Error(p)
		}
	}
	if opts.Keep {
		t.Cleanup(finish)
	} else {
		defer finish()
	}
	switch {
	case peer.Serve != nil:
		err = m.RegisterInProcess(pack.InProcess{Pack: peer.Pack, Host: peer.Serve, Workers: peer.Workers})
	case peer.Descriptor != nil:
		err = m.Register(*peer.Descriptor)
		peer.Pack = peer.Descriptor.Pack
	default:
		t.Fatal("packtest: a Peer needs Serve or Descriptor")
	}
	if err != nil {
		t.Fatal(err)
	}
	h, err := m.Host(peer.Pack)
	if err != nil {
		t.Fatal(err)
	}
	res := &Result{Manager: m, Cache: cache}
	res.Descriptor, err = h.Describe(ctx)
	if err != nil {
		t.Fatalf("pack/describe: %v", err)
	}
	for _, meth := range res.Descriptor.Methods {
		if !optional[meth] {
			t.Errorf("descriptor lists method %q, which is not an optional pack method", meth)
		}
	}
	if res.Descriptor.Resolution != "none" && !slices.Contains(res.Descriptor.Methods, "deps/resolve") {
		t.Errorf("resolution %q but deps/resolve is not among the methods served", res.Descriptor.Resolution)
	}
	err = h.Call(ctx, "packtest/noSuchMethod", nil, nil)
	if !rpc.IsCode(err, rpc.CodeMethodNotFound) && !rpc.IsCode(err, rpc.CodeUnsupported) {
		t.Errorf("an unknown method should be answered method-not-found or unsupported, got %v", err)
	}
	if len(opts.Members) > 0 {
		req := pack.PlanRequest{Verb: opts.Verb, Members: opts.Members, Request: opts.Request, Bind: opts.Bind,
			ResolveMode: opts.ResolveMode, Locks: opts.Locks}
		if req.Verb == "" {
			req.Verb = "build"
		}
		res.Plan, err = m.Plan(ctx, req)
		if err != nil {
			t.Fatalf("plan: %v", err)
		}
		again, err := m.Plan(ctx, req)
		if err != nil {
			t.Fatalf("second plan: %v", err)
		}
		if a, b := actionsOf(res.Plan), actionsOf(again); !reflect.DeepEqual(a, b) {
			t.Errorf("planning the same tree twice gave different actions:\n%s\n%s", a, b)
		}
		if opts.Build {
			s := sched.New(sched.Config{})
			ro := pack.RunOptions{Packages: opts.Packages}
			res.First, err = m.Run(ctx, s, "packtest-1", res.Plan, ro, nil, sched.KeepGoing)
			if err != nil {
				t.Fatal(err)
			}
			if !res.First.Success {
				for id, n := range res.First.Nodes {
					if !n.Status.OK() {
						t.Errorf("first build: %s %s: %v", id, n.Status, n.Err)
					}
				}
			} else {
				res.Second, err = m.Run(ctx, s, "packtest-2", res.Plan, ro, nil, sched.KeepGoing)
				if err != nil {
					t.Fatal(err)
				}
				for id, n := range res.Second.Nodes {
					if n.Status != sched.CachedHit {
						t.Errorf("second build: %s is %s, want a cache hit", id, n.Status)
					}
				}
			}
		}
	}
	h.Stop(ctx)
	if st := h.Status(); st.Running || st.LastGone != "" {
		t.Errorf("host after pack/shutdown: %+v", st)
	}
	return res
}

func actionsOf(p *pack.Plan) string {
	var b strings.Builder
	for _, id := range sortedIDs(p) {
		j, _ := json.Marshal(p.Actions[id].Action)
		b.Write(j)
		b.WriteByte('\n')
	}
	return b.String()
}

func sortedIDs(p *pack.Plan) []string {
	ids := make([]string, 0, len(p.Actions))
	for id := range p.Actions {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// wireCheck validates every tapped line against the contract schemas.
type wireCheck struct {
	v     *validate.Validator
	mu    sync.Mutex
	peers map[string]*peerState
	probs []string
}

type peerState struct {
	contract protocol.Contract
	// outstanding requests by sender ("jkd" or the peer) and id.
	pending map[string]protocol.Method
}

type envelope struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}

func (w *wireCheck) problems() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	for name, p := range w.peers {
		for k, m := range p.pending {
			if m.Name == "pack/shutdown" || m.Name == "worker/shutdown" {
				continue // a peer stopped right after its shutdown may lose the race to answer
			}
			w.probs = append(w.probs, fmt.Sprintf("%s: request %s (%s) never answered", name, k, m.Name))
		}
	}
	return w.probs
}

func (w *wireCheck) tap(peer string, fromJkd bool, line []byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	st := w.peers[peer]
	if st == nil {
		c := protocol.ContractPack
		if strings.HasPrefix(peer, "worker") {
			c = protocol.ContractWorker
		}
		st = &peerState{contract: c, pending: map[string]protocol.Method{}}
		w.peers[peer] = st
	}
	from, to := protocol.PartyJkd, st.contract.Peer(protocol.PartyJkd)
	if !fromJkd {
		from, to = to, from
	}
	bad := func(f string, a ...any) {
		w.probs = append(w.probs, fmt.Sprintf("%s: %s: %s: %.300s", peer, from, fmt.Sprintf(f, a...), line))
	}
	if err := w.v.ValidateJSON("envelope.schema.json", line); err != nil {
		bad("not a JSON-RPC message: %v", err)
		return
	}
	var e envelope
	if err := json.Unmarshal(line, &e); err != nil {
		bad("%v", err)
		return
	}
	if e.Method != "" {
		m, ok := protocol.Lookup(st.contract, e.Method)
		sender := from
		if !ok && st.contract == protocol.ContractPack {
			// A host that serves pools itself (WorkerLaunch.ServedBy "host") speaks the worker
			// contract on its own connection: worker/hello, worker/execute, worker/report.
			if wm, wok := protocol.Lookup(protocol.ContractWorker, e.Method); wok {
				m, ok = wm, true
				if !fromJkd {
					sender = protocol.ContractWorker.Peer(protocol.PartyJkd)
				}
			}
		}
		if !ok {
			if !strings.HasPrefix(e.Method, "packtest/") {
				bad("method %s is not in the %s contract", e.Method, st.contract)
			}
			if len(e.ID) > 0 {
				st.pending[string(from)+" "+string(e.ID)] = protocol.Method{Name: e.Method}
			}
			return
		}
		if !m.SentBy(sender) {
			bad("%s may not send %s", sender, e.Method)
		}
		if len(e.Params) > 0 && m.Params != "" {
			if err := w.v.ValidateJSON(m.Params, e.Params); err != nil {
				bad("%s params: %v", e.Method, err)
			}
		}
		if len(e.ID) > 0 {
			st.pending[string(from)+" "+string(e.ID)] = m
		}
		return
	}
	key := string(to) + " " + string(e.ID)
	m, ok := st.pending[key]
	if !ok {
		if string(e.ID) != "null" {
			bad("response to id %s, which is not outstanding", e.ID)
		}
		return
	}
	delete(st.pending, key)
	if len(e.Result) > 0 && m.Result != "" {
		if err := w.v.ValidateJSON(m.Result, e.Result); err != nil {
			bad("%s result: %v", m.Name, err)
		}
	}
}
