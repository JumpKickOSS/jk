package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/mcp"
	"jumpkick.build/jk/internal/mcp/mcptest"
)

// --- jobs ---

type fakeJob struct {
	spec   JobSpec
	done   chan struct{}
	status string
	prog   JobProgress
}

// JobKinds are jkd's, as the front gives them.
func (f *fakeJobs) JobKinds() []string {
	return []string{"test", "build", "compile", "check", "vet", "lint", "package", "dist"}
}

type fakeJobs struct {
	mu        sync.Mutex
	next      int64
	jobs      map[int64]*fakeJob
	submitted []JobSpec
	// hold keeps jobs running until settle; otherwise they settle at once.
	hold    bool
	status  string // the status a job settles with (default succeeded)
	refuse  string
	journal *fakeJournal
	parked  time.Duration // how long the last Wait's context let it wait at most
}

// Publishes is Publishes: the fake runs publish jobs.
func (f *fakeJobs) Publishes() bool { return true }

func newFakeJobs(j *fakeJournal) *fakeJobs {
	return &fakeJobs{next: 41, jobs: map[int64]*fakeJob{}, journal: j}
}

func (f *fakeJobs) Submit(_ context.Context, spec JobSpec) (int64, error) {
	f.mu.Lock()
	if f.refuse != "" {
		f.mu.Unlock()
		return 0, Invalid(f.refuse)
	}
	f.submitted = append(f.submitted, spec)
	for id, j := range f.jobs {
		if j.status == "" && j.spec.Kind == spec.Kind && j.spec.Dir == spec.Dir {
			f.mu.Unlock()
			return id, nil // already running: that job's id
		}
	}
	f.next++
	id := f.next
	f.jobs[id] = &fakeJob{spec: spec, done: make(chan struct{}), prog: JobProgress{Kind: spec.Kind, Percent: math.NaN()}}
	hold := f.hold
	f.mu.Unlock()
	if !hold {
		st := f.status
		if st == "" {
			st = "succeeded"
		}
		f.settle(id, st)
	}
	return id, nil
}

// settle finishes a job and writes its record.
func (f *fakeJobs) settle(id int64, status string) bool {
	f.mu.Lock()
	j := f.jobs[id]
	if j == nil || j.status != "" {
		f.mu.Unlock()
		return false
	}
	j.status = status
	f.mu.Unlock()
	if f.journal != nil {
		f.journal.add(Run{Workspace: j.spec.Dir, Job: id, Kind: j.spec.Kind, Dir: j.spec.Dir, Status: status, DurationMs: 900})
	}
	close(j.done)
	return true
}

func (f *fakeJobs) setProgress(id int64, p JobProgress) {
	f.mu.Lock()
	f.jobs[id].prog = p
	f.mu.Unlock()
}

func (f *fakeJobs) Wait(ctx context.Context, id int64) error {
	f.mu.Lock()
	j := f.jobs[id]
	if d, ok := ctx.Deadline(); ok {
		f.parked = time.Until(d)
	}
	f.mu.Unlock()
	if j == nil {
		return ErrUnknownJob
	}
	select {
	case <-j.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (f *fakeJobs) Progress(id int64) (JobProgress, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	j := f.jobs[id]
	if j == nil || j.status != "" {
		return JobProgress{}, false
	}
	return j.prog, true
}

func (f *fakeJobs) Cancel(_ context.Context, id int64) (bool, error) {
	return f.settle(id, "cancelled"), nil
}

func (f *fakeJobs) CancelDir(_ context.Context, dir string) (int, error) {
	f.mu.Lock()
	var ids []int64
	for id, j := range f.jobs {
		if j.status == "" && j.spec.Dir == dir {
			ids = append(ids, id)
		}
	}
	f.mu.Unlock()
	for _, id := range ids {
		f.settle(id, "cancelled")
	}
	return len(ids), nil
}

func (f *fakeJobs) Live() []JobRow {
	f.mu.Lock()
	defer f.mu.Unlock()
	var rows []JobRow
	for id, j := range f.jobs {
		if j.status == "" {
			rows = append(rows, JobRow{Job: id, Kind: j.spec.Kind, Dir: j.spec.Dir, State: "running"})
		}
	}
	slices.SortFunc(rows, func(a, b JobRow) int { return int(a.Job - b.Job) })
	return rows
}

func (f *fakeJobs) all() []JobSpec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.submitted)
}

func (f *fakeJobs) last() JobSpec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.submitted[len(f.submitted)-1]
}

// --- journal ---

type fakeJournal struct {
	mu     sync.Mutex
	runs   []Run // oldest first
	events []json.RawMessage
	flaky  []FlakyRequest
}

func (j *fakeJournal) add(r Run) {
	j.mu.Lock()
	defer j.mu.Unlock()
	r.BuildNumber = int64(len(j.runs) + 1)
	j.runs = append(j.runs, r)
}

func (j *fakeJournal) FindJob(_ context.Context, job int64) (Run, bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, r := range j.runs {
		if r.Job == job {
			return r, true, nil
		}
	}
	return Run{}, false, nil
}

func (j *fakeJournal) Find(_ context.Context, dir, id string) (Run, bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for i := len(j.runs) - 1; i >= 0; i-- {
		r := j.runs[i]
		if dir != "" && r.Dir != dir {
			continue
		}
		switch id {
		case IDLatest:
			return r, true, nil
		case IDLastFail:
			if !r.Success() {
				return r, true, nil
			}
		default:
			if r.ID() == id {
				return r, true, nil
			}
		}
	}
	return Run{}, false, nil
}

func (j *fakeJournal) List(_ context.Context, q RunQuery) ([]Run, bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	var match []Run
	for i := len(j.runs) - 1; i >= 0; i-- {
		r := j.runs[i]
		if (q.Dir == "" || r.Dir == q.Dir) && (q.Kind == "" || r.Kind == q.Kind) && (q.Success == nil || *q.Success == r.Success()) {
			match = append(match, r)
		}
	}
	if q.Skip >= len(match) {
		return nil, false, nil
	}
	match = match[q.Skip:]
	if len(match) > q.Limit {
		return match[:q.Limit], true, nil
	}
	return match, false, nil
}

func (j *fakeJournal) Verdict(_ context.Context, r Run) (string, error) {
	if r.Success() {
		return fmt.Sprintf("OK %s %s · 2 tests · 900ms", r.Kind, filepath.Base(r.Dir)), nil
	}
	if r.Status == "cancelled" {
		return fmt.Sprintf("FAIL %s %s · cancelled · 900ms", r.Kind, filepath.Base(r.Dir)), nil
	}
	return fmt.Sprintf("FAIL %s %s · 1 error · 900ms\nE src/app/main.x:3:8 undefined: handler\n  3|\tuse handler", r.Kind, filepath.Base(r.Dir)), nil
}

func (j *fakeJournal) Diagnostics(_ context.Context, r Run, file string, limit int) (string, error) {
	if file == "" {
		return fmt.Sprintf("E src/app/main.x:3:8 undefined: handler (run %s, at most %d)\n", r.ID(), limit), nil
	}
	return fmt.Sprintf("E %s:3:8 undefined: handler (at most %d)\n", file, limit), nil
}

// Details pages the fake transcript from its newest end, as the journal does.
func (j *fakeJournal) Details(_ context.Context, r Run, q DetailsQuery) (DetailsPage, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	all := j.events
	end := max(0, len(all)-q.Next)
	start := max(0, end-q.Tail)
	used := 0
	first := end
	for i := end - 1; i >= start; i-- {
		if used+len(all[i]) > q.MaxBytes && first < end {
			break
		}
		used += len(all[i])
		first = i
	}
	page := DetailsPage{Path: "/runs/" + r.ID() + "/details.jsonl", Types: []string{"diagnostic", "step-finished"},
		Count: len(all), Events: all[first:end]}
	if first > 0 {
		page.Truncated, page.Next = true, q.Next+(end-first)
	}
	return page, nil
}

func (j *fakeJournal) FlakyActions() []string { return []string{"list", "show", "issue", "release"} }

func (j *fakeJournal) Slowest(_ context.Context, q SlowestQuery) (map[string]any, error) {
	if q.Steps {
		return map[string]any{"rows": []any{map[string]any{"member": "app", "step": "compile", "medianMs": 900}}}, nil
	}
	return map[string]any{"rows": []any{map[string]any{"member": "app", "test": "ShopTest#buys", "medianMs": 1200}, map[string]any{"member": "app", "test": "CartTest", "medianMs": 300}}}, nil
}

func (j *fakeJournal) Flaky(_ context.Context, req FlakyRequest) (map[string]any, error) {
	j.mu.Lock()
	j.flaky = append(j.flaky, req)
	j.mu.Unlock()
	if req.Action == "list" {
		return map[string]any{"flakes": 3, "runs": 20, "classes": []any{}}, nil
	}
	return map[string]any{req.Action: []any{map[string]any{"test": req.Test}}}, nil
}

// --- the rest ---

type fakeDaemon struct{}

func (fakeDaemon) Vitals(context.Context) (map[string]any, error) {
	return map[string]any{"pid": 4242, "version": "0.1.0-test", "rssBytes": 1 << 20}, nil
}

type fakeProjects struct{ edits []MemberEdit }

func (f *fakeProjects) Card(_ context.Context, dir string) (ProjectCard, error) {
	return ProjectCard{Dir: dir, Name: "shop", Version: "1.2.0", Members: []MemberRow{{Dir: ".", Name: "shop", Packs: []string{"lang"}}},
		Toolchains: []string{"toolchain:lang:1.0"}}, nil
}

func (f *fakeProjects) EditMembers(_ context.Context, e MemberEdit) (map[string]any, error) {
	f.edits = append(f.edits, e)
	return map[string]any{"changed": e.Apply, "relock": true, "members": []string{e.Path}}, nil
}

type fakeDeps struct {
	edits   []DepsEdit
	updates []DepsUpdate
	res     DepsResult
	plan    DepsUpdatePlan
}

func (f *fakeDeps) Edit(_ context.Context, e DepsEdit) (DepsResult, error) {
	f.edits = append(f.edits, e)
	return f.res, nil
}
func (f *fakeDeps) Why(_ context.Context, _ string, p string) (string, error) {
	return p + " 2.0.13\n  picked by jk.toml\n  a\n  b\n  c\n  d", nil
}
func (f *fakeDeps) Outdated(context.Context, string, bool) (map[string]any, error) {
	return map[string]any{"rows": []any{map[string]any{"package": "maven:g:a", "current": "1", "latest": "2"}}, "checked": 4}, nil
}
func (f *fakeDeps) Update(_ context.Context, u DepsUpdate) (DepsUpdatePlan, error) {
	f.updates = append(f.updates, u)
	return f.plan, nil
}
func (f *fakeDeps) Tree(_ context.Context, _ string, _ []string, transitive bool) ([]string, error) {
	if transitive {
		return []string{"app:", "  g:a 1.0 [main]", "    g:b 2.0"}, nil
	}
	return []string{"app:", "  g:a 1.0 [main]"}, nil
}

type fakeToolchains struct {
	mu   sync.Mutex
	reqs []ToolchainRequest
}

func (f *fakeToolchains) Kinds() []string { return []string{"jdk", "node", "go"} }
func (f *fakeToolchains) Do(_ context.Context, r ToolchainRequest) (map[string]any, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, r)
	f.mu.Unlock()
	if r.Action == "uninstall" && !r.Confirm {
		return nil, Invalid("uninstall requires confirm=true")
	}
	return map[string]any{"action": r.Action, "kind": r.Kind, "installs": []any{map[string]any{"token": "toolchain:go:1.27.3"}}}, nil
}

func (f *fakeToolchains) calls() []ToolchainRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.reqs)
}

type fakeConfig struct{ m map[string]any }

func (f *fakeConfig) Get(context.Context) (map[string]any, error) { return f.m, nil }
func (f *fakeConfig) Set(_ context.Context, k, v string) (map[string]any, error) {
	if k == "bogus" {
		return nil, Invalid("unknown key bogus; keys: nerd-font, daemon.max-heap-mb")
	}
	f.m[k] = v
	return map[string]any{k: v}, nil
}
func (f *fakeConfig) ApplyPreset(_ context.Context, name string) (map[string]any, error) {
	return map[string]any{"preset": name, "applied": true}, nil
}

type fakeApps struct{ reqs []AppRequest }

func (f *fakeApps) Run(_ context.Context, r AppRequest) (string, bool, error) {
	f.reqs = append(f.reqs, r)
	return "READY app shop pid 4242 · http://localhost:8080 · 7.3s", false, nil
}

type fakeRefactor struct{ reqs []RefactorRequest }

func (f *fakeRefactor) Available(op string) bool { return op == "rename" || op == "signature" }
func (f *fakeRefactor) Refactor(_ context.Context, r RefactorRequest) (RefactorResult, error) {
	f.reqs = append(f.reqs, r)
	return RefactorResult{Text: "Renamed Shop.total to sum: 3 uses in 2 files. Checked by JumpKick: OK test. The task is done."}, nil
}

// --- graph fixture ---

// The made-up language "lang" of the query package's tests, with sources on
// disk so read can quote them:
//
//	a/Shop.x  type Shop (inherits Base), total(+1), total(+2), field items
//	a/Base.x  type Base, run()
//	a/Cart.x  type Cart, checkout() calling Shop#total twice and run; reads env TOKEN (syntactic)
//	app.env   defines TOKEN
const (
	sShop     = "lang . . . a/Shop#"
	sTotal1   = "lang . . . a/Shop#total(+1)."
	sTotal2   = "lang . . . a/Shop#total(+2)."
	sItems    = "lang . . . a/Shop#items."
	sBase     = "lang . . . a/Base#"
	sRun      = "lang . . . a/Base#run()."
	sCart     = "lang . . . a/Cart#"
	sCheckout = "lang . . . a/Cart#checkout()."
)

var sources = map[string]string{
	"a/Shop.x": "public class Shop extends Base {\n  // the total\n  int total() { return 0; }\n\n\n  int total(int n) { return n; }\n\n\n  List items;\n\n\n}\n",
	"a/Base.x": "class Base {\n  void run() {}\n}\n",
	"a/Cart.x": "class Cart {\n  void checkout() {\n    var n = 1;\n    shop.total();\n    shop.total();\n    shop.run();\n    env(\"TOKEN\");\n  }\n}\n",
	"app.env":  "TOKEN=1\n",
}

func frag(p string, tier graph.Tier, kind string) *graph.Fragment {
	return &graph.Fragment{Unit: p, Tier: tier, Extractor: "t", Version: "1",
		Files: []graph.File{{Path: p, Digest: "sha256:" + strings.ReplaceAll(p, "/", "_"), Kind: kind}}}
}

func fixtureGraph(t *testing.T, exact bool) GraphView {
	t.Helper()
	root := t.TempDir()
	writeSources(t, root)
	l := graph.NewLinker("tools-test")
	for _, f := range fixtureFragmentsTier(exact) {
		if err := l.Put(f); err != nil {
			t.Fatal(err)
		}
	}
	return GraphView{Graph: l.Graph(), Root: root}
}

func fixtureFragments() []*graph.Fragment { return fixtureFragmentsTier(false) }

func writeSources(t *testing.T, root string) {
	for p, text := range sources {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func fixtureFragmentsTier(exact bool) []*graph.Fragment {
	cartTier := graph.Syntactic
	if exact {
		cartTier = graph.Exact
	}
	shop := frag("a/Shop.x", graph.Exact, "code")
	shop.Decls = []graph.Decl{
		{Symbol: sShop, Kind: graph.KindType, Subkind: "class", Name: "Shop", Visibility: "public", Span: graph.SpanOn(1, 14, 18),
			Extent: graph.Span{Start: graph.Pos{Line: 1, Col: 1}, End: graph.Pos{Line: 12, Col: 2}}, Signature: "public class Shop extends Base"},
		{Symbol: sTotal1, Kind: graph.KindMethod, Name: "total", Parent: sShop, Span: graph.SpanOn(3, 7, 12), Signature: "int total()",
			Extent: graph.Span{Start: graph.Pos{Line: 3, Col: 3}, End: graph.Pos{Line: 3, Col: 28}}},
		{Symbol: sTotal2, Kind: graph.KindMethod, Name: "total", Parent: sShop, Span: graph.SpanOn(6, 7, 12), Signature: "int total(int)"},
		{Symbol: sItems, Kind: graph.KindField, Name: "items", Parent: sShop, Span: graph.SpanOn(9, 8, 13)},
	}
	shop.Refs = []graph.Ref{{From: sShop, To: sBase, Rel: graph.RelInherits, Span: graph.SpanOn(1, 27, 31)}}
	base := frag("a/Base.x", graph.Exact, "code")
	base.Decls = []graph.Decl{
		{Symbol: sBase, Kind: graph.KindType, Subkind: "class", Name: "Base", Span: graph.SpanOn(1, 7, 11)},
		{Symbol: sRun, Kind: graph.KindMethod, Name: "run", Parent: sBase, Span: graph.SpanOn(2, 8, 11)},
	}
	cart := frag("a/Cart.x", cartTier, "code")
	cart.Decls = []graph.Decl{
		{Symbol: sCart, Kind: graph.KindType, Subkind: "class", Name: "Cart", Span: graph.SpanOn(1, 7, 11)},
		{Symbol: sCheckout, Kind: graph.KindMethod, Name: "checkout", Parent: sCart, Span: graph.SpanOn(2, 8, 16)},
	}
	if exact {
		cart.Refs = []graph.Ref{
			{From: sCheckout, To: sTotal1, Rel: graph.RelCall, Span: graph.SpanOn(4, 10, 15)},
			{From: sCheckout, To: sTotal1, Rel: graph.RelCall, Span: graph.SpanOn(5, 10, 15)},
			{From: sCheckout, To: sRun, Rel: graph.RelCall, Span: graph.SpanOn(6, 10, 13)},
		}
	} else {
		cart.Mentions = []graph.Mention{
			{From: sCheckout, Kind: graph.MentionMember, Text: "a.Shop#total", Disambiguator: "+1", Span: graph.SpanOn(4, 10, 15)},
			{From: sCheckout, Kind: graph.MentionMember, Text: "a.Shop#total", Disambiguator: "+1", Span: graph.SpanOn(5, 10, 15)},
			{From: sCheckout, Kind: graph.MentionMember, Text: "a.Shop#run", Span: graph.SpanOn(6, 10, 13)},
		}
	}
	cart.Mentions = append(cart.Mentions, graph.Mention{From: sCheckout, Kind: graph.MentionAnchor, AnchorKind: graph.AnchorEnv, Text: "TOKEN", Span: graph.SpanOn(7, 10, 15)})
	env := frag("app.env", graph.Syntactic, "env")
	env.Anchors = []graph.AnchorFact{{Kind: graph.AnchorEnv, Name: "TOKEN", Rel: graph.RelDefines, Grade: graph.Declared, Span: graph.LineSpan(1)}}
	return []*graph.Fragment{shop, base, cart, env}
}

type fakeGraphs struct{ v GraphView }

func (f fakeGraphs) Graph(context.Context, string) (GraphView, error) { return f.v, nil }

// --- harness ---

type rig struct {
	jobs    *fakeJobs
	journal *fakeJournal
	deps    *fakeDeps
	tools   *fakeToolchains
	config  *fakeConfig
	apps    *fakeApps
	proj    *fakeProjects
	b       Backends
	dir     string
}

func newRig(t *testing.T) *rig {
	j := &fakeJournal{}
	r := &rig{journal: j, jobs: newFakeJobs(j), deps: &fakeDeps{res: DepsResult{Notes: []string{"added maven:g:a 1.0"}, Changed: true}},
		tools: &fakeToolchains{}, config: &fakeConfig{m: map[string]any{"nerd-font": false}}, apps: &fakeApps{}, proj: &fakeProjects{},
		dir: t.TempDir()}
	r.b = Backends{Jobs: r.jobs, Journal: j, Daemon: fakeDaemon{}, Projects: r.proj, Deps: r.deps, Toolchains: r.tools,
		Config: r.config, Graphs: fakeGraphs{fixtureGraph(t, false)}, Apps: r.apps, Refactor: listedRefactor{},
		Timing: Timing{Second: 20 * time.Millisecond, Tick: 2 * time.Millisecond, ChangeGap: 5 * time.Millisecond,
			Heartbeat: 20 * time.Millisecond, HeldEvery: 10 * time.Millisecond, JournalSettle: 200 * time.Millisecond}}
	return r
}

func (r *rig) server(t *testing.T) *mcp.Server {
	t.Helper()
	s, err := mcp.NewServer(mcp.Options{Catalog: New(r.b), Version: "0.1.0-test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

// client is an initialized client over transport ("http" or "stdio").
func (r *rig) client(t *testing.T, transport string, init map[string]any) (*mcptest.Client, *mcptest.HTTP) {
	t.Helper()
	s := r.server(t)
	var c *mcptest.Client
	var h *mcptest.HTTP
	if transport == "http" {
		c, h = mcptest.NewHTTP(t, s)
	} else {
		c, _ = mcptest.NewStdio(t, func(ctx context.Context, rd io.Reader, w io.Writer) error {
			return s.ServeStdio(ctx, rd, w, "")
		})
	}
	if m := c.Initialize(init); m.Error != nil {
		t.Fatalf("initialize: %s", m.Raw)
	}
	return c, h
}

func both(t *testing.T, f func(t *testing.T, transport string)) {
	for _, tr := range []string{"http", "stdio"} {
		t.Run(tr, func(t *testing.T) { f(t, tr) })
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// listedRefactor lists every refactoring but has no engine behind it: each answers
// ErrRefactorUnavailable, so a call falls back to the uses to edit by hand.
type listedRefactor struct{ NoRefactor }

func (listedRefactor) Available(string) bool { return true }
