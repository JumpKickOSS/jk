package graphsvc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/syntactic"
	"jumpkick.build/jk/protocol"
	"jumpkick.build/jk/protocol/graphwire"
)

// fakeSource is a workspace with one member, ".", built by pack "go", whose exact tier is a
// fake extractor: one exact declaration per "func Name(" line, at the name.
type fakeSource struct {
	root   string
	exact  bool
	typed  bool               // the exact tier answers through ExtractFragments
	syntax *syntactic.Options // Workspace.Syntax
	wire   int                // Extract calls
	held   map[string]*graph.Fragment

	mu     sync.Mutex
	fail   error         // Extract fails with it
	diags  int           // Extract reports this many warnings
	diagAt string        // and, when set, one more located in this file
	gate   chan struct{} // when set, Extract waits for it
	calls  []protocol.ExtractParams
	// later are the files a Quick call leaves out (answering partial), as the Go pack leaves
	// the files only another platform builds; a call without Quick waits for full when set,
	// after telling fullStarted (when set).
	later       []string
	full        chan struct{}
	fullStarted chan struct{}
	// alwaysPartial answers partial to every call, as a pack that misreads quick would.
	alwaysPartial bool
	// cold are the files a Background call leaves out (answering partial), as the Go pack leaves
	// a nested module no build compiled.
	cold []string
	// called is closed at the next call (waitCalls), nil when nobody waits.
	called chan struct{}
	// byDigest answers through the wire form a fragment whose digest the call held by that
	// digest (ExtractResult.Same); same counts them.
	byDigest bool
	same     int
	// basis, when set, is the basis every answer names for the files it covers
	// (ExtractResult.Bases).
	basis string
	// early reads the files before waiting on gate, as a pack reads its sources when the pass
	// starts: an edit while it waits is not in its answer. waitCalls sees such a call once its
	// files are read.
	early bool
	// unasked are files every answer also covers with a fragment of no facts, as the Go pack
	// covers the files of a package it compiled that the call did not name.
	unasked []string
	// whole answers one fragment covering every file, as a pack does whose compilation unit is a
	// package.
	whole bool
	// also are files the pack reads whether or not the call names them, once they exist.
	also []string
	// silent are the files no answer covers, whatever the call names.
	silent []string
	// beside are the files every answer says it was read from (ExtractResult.Beside).
	beside []string
}

func (f *fakeSource) Workspace(ctx context.Context, dir string) (Workspace, error) {
	w := Workspace{Root: f.root, Members: []Member{{Dir: ".", Packs: []string{"go"}}}, SkipDirs: map[string][]string{"go": {"vendor"}}, AsideDirs: map[string][]string{"go": {"testdata"}}, Syntax: f.syntax,
		Installed: map[string][]string{"go": {"vendor/tool/VERSION"}}}
	if f.exact {
		w.Extract = f.extract
		w.ExactPacks = []string{"go"}
		if f.typed {
			w.ExtractFragments = func(ctx context.Context, pack string, p protocol.ExtractParams) (Typed, bool, error) {
				frags, diags, partial, err := f.fragments(ctx, pack, p)
				return Typed{Fragments: frags, Diagnostics: diags, Partial: partial}, true, err
			}
		}
	}
	return w, nil
}

var funcRE = regexp.MustCompile(`(?m)^func ([A-Za-z0-9_]+)\(`)

func (f *fakeSource) extract(ctx context.Context, pack string, p protocol.ExtractParams) (protocol.ExtractResult, error) {
	f.mu.Lock()
	f.wire++
	f.mu.Unlock()
	frags, diags, partial, err := f.fragments(ctx, pack, p)
	if err != nil {
		return protocol.ExtractResult{}, err
	}
	r, err := graphwire.Result(frags, diags)
	r.Partial, r.Beside = partial, f.beside
	if err == nil && f.byDigest {
		var sent []json.RawMessage
		for _, raw := range r.Fragments {
			sum := sha256.Sum256(raw)
			if h := hex.EncodeToString(sum[:]); slices.Contains(p.Held, h) {
				r.Same = append(r.Same, h)
				continue
			}
			sent = append(sent, raw)
		}
		r.Fragments = sent
		f.mu.Lock()
		f.same += len(r.Same)
		f.mu.Unlock()
	}
	if err == nil && f.basis != "" {
		b := protocol.FactBasis{ID: f.basis}
		for _, fr := range frags {
			for _, file := range fr.Files {
				b.Files = append(b.Files, file.Path)
			}
		}
		r.Bases = []protocol.FactBasis{b}
	}
	return r, err
}

// fragments is the fake pack's answer. Typed, it hands over the same fragment value for a file
// whose content did not change, as an extractor in process that keeps its answers does.
func (f *fakeSource) fragments(ctx context.Context, pack string, p protocol.ExtractParams) (_ []*graph.Fragment, _ []protocol.Diagnostic, partial bool, _ error) {
	// record makes the call seen by waitCalls (caller holds f.mu): at once, or with early once
	// the files are read, so that an edit made after waitCalls returns is never in the answer.
	record := func() {
		f.calls = append(f.calls, p)
		if f.called != nil {
			close(f.called)
			f.called = nil
		}
	}
	f.mu.Lock()
	early := f.early
	if !early {
		record()
	}
	fail, gate, ndiag, at, later := f.fail, f.gate, f.diags, f.diagAt, f.later
	if !p.Quick && f.full != nil {
		gate = f.full
		if f.fullStarted != nil {
			close(f.fullStarted)
			f.fullStarted = nil
		}
	}
	f.mu.Unlock()
	wait := func() error {
		if gate != nil {
			select {
			case <-gate:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	}
	if !early {
		if err := wait(); err != nil {
			return nil, nil, false, err
		}
	}
	if fail != nil {
		return nil, nil, false, fail
	}
	if pack != "go" || p.Tier != "exact" {
		return nil, nil, false, fmt.Errorf("unexpected %s %+v", pack, p)
	}
	var frags []*graph.Fragment
	files := slices.Clone(p.Files)
	for _, path := range f.also {
		if !slices.Contains(files, path) {
			files = append(files, path)
		}
	}
	for _, path := range files {
		if !strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, ".brk") {
			continue
		}
		if p.Quick && slices.Contains(later, path) || p.Background && slices.Contains(f.cold, path) {
			partial = true
			continue
		}
		if slices.Contains(f.silent, path) {
			continue
		}
		if f.alwaysPartial {
			partial = true
		}
		src, err := os.ReadFile(filepath.Join(f.root, filepath.FromSlash(path)))
		if err != nil {
			continue
		}
		key := path + "\x00" + graph.Digest(src)
		f.mu.Lock()
		held := f.held[key]
		f.mu.Unlock()
		if f.typed && held != nil {
			frags = append(frags, held)
			continue
		}
		fr := &graph.Fragment{Unit: "example.com/m", Tier: graph.Exact, Extractor: "fake-types", Version: "1",
			Files: []graph.File{{Path: path, Digest: graph.Digest(src), Kind: "code"}}}
		for _, m := range funcRE.FindAllSubmatchIndex(src, -1) {
			line := 1 + strings.Count(string(src[:m[2]]), "\n")
			col := m[2] - (strings.LastIndex(string(src[:m[2]]), "\n") + 1) + 1
			name := string(src[m[2]:m[3]])
			fr.Decls = append(fr.Decls, graph.Decl{Symbol: "go gomod example.com/m . `example.com/m`/" + name + "().",
				Kind: graph.KindFunction, Name: name, Span: graph.SpanOn(line, col, col+len(name)), Extent: graph.SpanOn(line, 1, col+len(name))})
		}
		fr.Canonicalize()
		frags = append(frags, fr)
		f.mu.Lock()
		if f.held == nil {
			f.held = map[string]*graph.Fragment{}
		}
		f.held[key] = fr
		f.mu.Unlock()
	}
	if f.whole {
		one := &graph.Fragment{Unit: "example.com/m", Tier: graph.Exact, Extractor: "fake-types", Version: "1"}
		for i, fr := range frags {
			one.Files = append(one.Files, fr.Files[0])
			for _, d := range fr.Decls {
				d.File = i
				one.Decls = append(one.Decls, d)
			}
		}
		one.Canonicalize()
		frags = []*graph.Fragment{one}
	}
	for _, path := range f.unasked {
		if src, err := os.ReadFile(filepath.Join(f.root, filepath.FromSlash(path))); err == nil {
			frags = append(frags, &graph.Fragment{Unit: "unasked", Tier: graph.Exact, Extractor: "fake-types", Version: "1",
				Files: []graph.File{{Path: path, Digest: graph.Digest(src), Kind: "code"}}})
		}
	}
	if early {
		f.mu.Lock()
		record()
		f.mu.Unlock()
		if err := wait(); err != nil {
			return nil, nil, false, err
		}
	}
	var diags []protocol.Diagnostic
	for i := range ndiag {
		diags = append(diags, protocol.Diagnostic{Severity: protocol.SeverityWarning, Message: fmt.Sprintf("problem %d", i)})
	}
	if at != "" {
		diags = append(diags, protocol.Diagnostic{Severity: protocol.SeverityError, Message: "undefined: x", Location: &protocol.Location{File: at, Line: 3}})
	}
	return frags, diags, partial, nil
}

func (f *fakeSource) set(fn func(f *fakeSource)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

// waitCalls waits until the calls made so far satisfy cond, woken by each call.
func (f *fakeSource) waitCalls(t *testing.T, what string, cond func([]protocol.ExtractParams) bool) {
	t.Helper()
	deadline := time.After(hungAfter)
	for {
		f.mu.Lock()
		ok := cond(f.calls)
		if f.called == nil {
			f.called = make(chan struct{})
		}
		called := f.called
		f.mu.Unlock()
		if ok {
			return
		}
		select {
		case <-called:
		case <-deadline:
			t.Fatalf("no %s after %v: hung%s", what, hungAfter, loadNote())
		}
	}
}

// waitCallCount waits for at least n calls.
func (f *fakeSource) waitCallCount(t *testing.T, n int) {
	t.Helper()
	f.waitCalls(t, fmt.Sprintf("%d exact calls", n), func(c []protocol.ExtractParams) bool { return len(c) >= n })
}

func (f *fakeSource) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

var fixture = map[string]string{
	"go.mod":     "module example.com/m\n\ngo 1.27\n",
	"a.go":       "package m\n\n// Hello greets.\nfunc Hello() string { return World() }\n",
	"b.go":       "package m\n\nfunc World() string { return \"world\" }\n",
	"config.yml": "server:\n  port: 8080\n",
	"NOTES.txt":  "not extracted\n",
	// Ignored:
	".hidden/x.go":         "package hidden\n\nfunc Hidden() {}\n",
	"node_modules/y.js":    "function nm() {}\n",
	"gen/skip.go":          "package gen\n\nfunc Generated() {}\n",
	".gitignore":           "gen/\n*.tmp.go\nnode_modules/\n",
	"scratch.tmp.go":       "package m\n\nfunc Scratch() {}\n",
	"vendor/v/v.go":        "package v\n\nfunc Vendored() {}\n",
	"target/out/Main.go":   "package out\n\nfunc Built() {}\n",
	"target/jk-results.md": "# Results\n\n## Notes\n",
}

// trackedFixture is how many fixture files the extractors read: a.go, b.go, config.yml;
// fixtureFragments how many fragments they make (config.yml's env and config scanner, and its
// outline).
const (
	trackedFixture   = 3
	fixtureFragments = 4
)

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for p, body := range files {
		writeFile(t, root, p, body)
	}
}

func writeFile(t *testing.T, root, p, body string) {
	t.Helper()
	fn := filepath.Join(root, filepath.FromSlash(p))
	if err := os.MkdirAll(filepath.Dir(fn), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fn, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newService(t *testing.T, state string, src Source, store *cas.Store) *Service {
	t.Helper()
	s := New(Config{StateDir: state, Store: store}, src)
	t.Cleanup(func() { s.Close() })
	return s
}

func findDecl(t *testing.T, g *graph.Graph, name string) (graph.Node, bool) {
	t.Helper()
	nodes, _ := g.Find(name, 10)
	for _, n := range nodes {
		if n.Name == name && n.Declared() && n.Kind != "" {
			return n, true
		}
	}
	return graph.Node{}, false
}

func mustGraph(t *testing.T, s *Service, dir string) View {
	t.Helper()
	v, err := s.Graph(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func mustStatus(t *testing.T, s *Service, dir string) Status {
	t.Helper()
	st, err := s.Status(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// waitPersisted closes s, which waits for snapshot writes in flight.
func waitPersisted(t *testing.T, s *Service) {
	t.Helper()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestIndexCacheAndSnapshot(t *testing.T) {
	for _, withStore := range []bool{false, true} {
		t.Run(fmt.Sprintf("store=%v", withStore), func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			writeTree(t, root, fixture)
			var store *cas.Store
			if withStore {
				var err error
				if store, err = cas.Open(t.TempDir()); err != nil {
					t.Fatal(err)
				}
			}
			src := &fakeSource{root: root}

			// First index: every tracked file parsed, nothing ignored slips in.
			s1 := newService(t, state, src, store)
			if st := mustStatus(t, s1, root); st.Indexed {
				t.Fatalf("indexed before the first Graph: %+v", st)
			}
			v := mustGraph(t, s1, root)
			for _, name := range []string{"Hello", "World"} {
				if _, ok := findDecl(t, v.Graph, name); !ok {
					t.Errorf("no declaration %s", name)
				}
			}
			for _, name := range []string{"Hidden", "Generated", "Scratch", "Vendored", "Built", "Results", "Notes"} {
				if _, ok := findDecl(t, v.Graph, name); ok {
					t.Errorf("%s comes from an ignored file", name)
				}
			}
			// jk's own outputs (the output tree's results) are no file of the graph at any tier.
			if _, ok := v.Graph.Node(graph.FileID("target/jk-results.md")); ok {
				t.Error("the output tree's jk-results.md is a file of the graph")
			}
			if v.Root != root || !strings.HasPrefix(v.Note, "tier syntactic: no pack offers") || v.Exact || v.Tier != "syntactic" {
				t.Errorf("view root %q note %q exact %v", v.Root, v.Note, v.Exact)
			}
			st := mustStatus(t, s1, root)
			if st.Files != trackedFixture || st.Extracted != fixtureFragments || st.CacheHits != 0 || st.Nodes == 0 || st.IndexWall <= 0 {
				t.Errorf("first index status %+v", st)
			}
			if len(st.Members) != 1 || st.Members[0].Dir != "." || st.Members[0].Files != trackedFixture || !slices.Equal(st.Members[0].Tiers, []string{"syntactic"}) {
				t.Errorf("members %+v", st.Members)
			}
			// A second Graph with nothing changed parses nothing.
			mustGraph(t, s1, root)
			if st := mustStatus(t, s1, root); st.Extracted != fixtureFragments {
				t.Errorf("an unchanged refresh parsed: %+v", st)
			}
			nodes, edges := v.Graph.Size()
			waitPersisted(t, s1)

			// Restart: the snapshot is the graph; nothing parsed, no fragment read.
			s2 := newService(t, state, src, store)
			st = mustStatus(t, s2, root)
			if !st.Indexed || st.Snapshot == "" || st.Files != trackedFixture {
				t.Errorf("status from disk %+v", st)
			}
			v2 := mustGraph(t, s2, root)
			if n, e := v2.Graph.Size(); n != nodes || e != edges {
				t.Errorf("reloaded %d nodes %d edges, want %d %d", n, e, nodes, edges)
			}
			if st := mustStatus(t, s2, root); st.Extracted != 0 || st.CacheHits != 0 {
				t.Errorf("snapshot reload parsed or read fragments: %+v", st)
			}
			waitPersisted(t, s2)

			// Another checkout of the same files, never indexed: every fragment from the cache.
			root2 := t.TempDir()
			writeTree(t, root2, fixture)
			s3 := newService(t, state, &fakeSource{root: root2}, store)
			v3 := mustGraph(t, s3, root2)
			if st := mustStatus(t, s3, root2); st.Extracted != 0 || st.CacheHits != fixtureFragments {
				t.Errorf("second checkout: %+v", st)
			}
			if n, e := v3.Graph.Size(); n != nodes || e != edges {
				t.Errorf("second checkout %d nodes %d edges, want %d %d", n, e, nodes, edges)
			}
		})
	}
}

func TestRefresh(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeTree(t, root, fixture)
	src := &fakeSource{root: root}
	s := newService(t, state, src, nil)
	mustGraph(t, s, root)

	steps := []struct {
		name      string
		edit      func()
		has, lack []string
		parsed    int64 // syntactic parses this step
		files     int
	}{
		{"edit", func() {
			writeFile(t, root, "b.go", "package m\n\nfunc World() string { return \"w\" }\n\nfunc Moon() {}\n")
		},
			[]string{"World", "Moon", "Hello"}, nil, 1, trackedFixture},
		{"add", func() { writeFile(t, root, "sub/c.go", "package sub\n\nfunc Comet() {}\n") },
			[]string{"Comet"}, nil, 1, trackedFixture + 1},
		{"delete", func() { os.Remove(filepath.Join(root, "a.go")) },
			[]string{"World", "Comet"}, []string{"Hello"}, 0, trackedFixture},
		{"touch without change", func() {
			now := time.Now().Add(time.Minute)
			os.Chtimes(filepath.Join(root, "b.go"), now, now)
		}, []string{"Moon"}, nil, 0, trackedFixture},
		{"newly ignored", func() { writeFile(t, root, ".gitignore", "gen/\n*.tmp.go\nnode_modules/\nsub/\n") },
			nil, []string{"Comet"}, 0, trackedFixture - 1},
	}
	for _, step := range steps {
		before := mustStatus(t, s, root).Extracted
		step.edit()
		v := mustGraph(t, s, root)
		for _, n := range step.has {
			if _, ok := findDecl(t, v.Graph, n); !ok {
				t.Errorf("%s: no %s", step.name, n)
			}
		}
		for _, n := range step.lack {
			if _, ok := findDecl(t, v.Graph, n); ok {
				t.Errorf("%s: %s still there", step.name, n)
			}
		}
		st := mustStatus(t, s, root)
		if got := st.Extracted - before; got != step.parsed || st.Files != step.files {
			t.Errorf("%s: parsed %d files (want %d), tracking %d (want %d)", step.name, got, step.parsed, st.Files, step.files)
		}
	}

	// A restart after edits made while no service ran: the linker is thawed from the files the
	// first froze and only the edited file is parsed.
	waitPersisted(t, s)
	writeFile(t, root, "b.go", "package m\n\nfunc Sun() {}\n")
	s2 := newService(t, state, src, nil)
	v := mustGraph(t, s2, root)
	if _, ok := findDecl(t, v.Graph, "Sun"); !ok {
		t.Error("no Sun after restart")
	}
	if _, ok := findDecl(t, v.Graph, "Moon"); ok {
		t.Error("Moon survived its edit across a restart")
	}
	if st := mustStatus(t, s2, root); st.Extracted != 1 {
		t.Errorf("restart parsed %d files, want 1", st.Extracted)
	}
	// The new process thawed the linker the first one froze with its snapshot.
	st := wsOf(s2, root)
	st.mu.Lock()
	thaws := st.thaws
	st.mu.Unlock()
	if thaws != 1 {
		t.Errorf("%d linkers thawed after the restart, want 1", thaws)
	}
}

func TestLostBlobsAreExtractedAgain(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeTree(t, root, fixture)
	src := &fakeSource{root: root}
	s := newService(t, state, src, nil)
	mustGraph(t, s, root)
	waitPersisted(t, s)
	if err := os.RemoveAll(filepath.Join(state, "graph", "blobs")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "b.go", "package m\n\nfunc Moon() {}\n")
	s2 := newService(t, state, src, nil)
	v := mustGraph(t, s2, root)
	for _, n := range []string{"Hello", "Moon"} {
		if _, ok := findDecl(t, v.Graph, n); !ok {
			t.Errorf("no %s", n)
		}
	}
	if st := mustStatus(t, s2, root); st.Extracted != fixtureFragments {
		t.Errorf("parsed %d, want every fragment (%d)", st.Extracted, fixtureFragments)
	}
}

func fileTier(t *testing.T, g *graph.Graph, p string) graph.Tier {
	t.Helper()
	n, ok := g.Node("file:" + p)
	if !ok {
		t.Fatalf("no file node %s", p)
	}
	return n.Tier
}

// A pack answers the fragments jkd holds by digest: the call names what jkd holds still current,
// the facts of a file so answered stay, and one answered by digest that changed while the pass
// ran keeps its facts and is read again by the next pass.
func TestExactTierByDigest(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeTree(t, root, fixture)
	src := &fakeSource{root: root, exact: true, byDigest: true}
	s := newService(t, state, src, nil)
	ctx := context.Background()
	if _, err := s.Settled(ctx, root); err != nil {
		t.Fatal(err)
	}
	if held := src.calls[0].Held; len(held) != 0 {
		t.Fatalf("the first pass held %v", held)
	}

	writeFile(t, root, "b.go", "package m\n\nfunc World() string { return \"w\" }\n\nfunc Moon() {}\n")
	v, err := s.Settled(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if n := src.callCount(); n != 2 || len(src.calls[1].Held) != 1 {
		t.Fatalf("%d calls, the second holding %v (want a.go's fragment, not b.go's)", n, src.calls[len(src.calls)-1].Held)
	}
	if src.same != 1 {
		t.Errorf("%d answered by digest, want 1", src.same)
	}
	for _, name := range []string{"Hello", "Moon"} {
		if d, ok := findDecl(t, v.Graph, name); !ok || d.Tier != graph.Exact {
			t.Errorf("%s %+v", name, d)
		}
	}

	// a.go edited while a pass that read it holds: its fragment, answered by digest, is stale.
	gate := make(chan struct{})
	src.set(func(f *fakeSource) { f.gate, f.early = gate, true })
	writeFile(t, root, "b.go", "package m\n\nfunc World() string { return \"w\" }\n")
	mustGraph(t, s, root)
	src.waitCalls(t, "the third pass", func(c []protocol.ExtractParams) bool { return len(c) >= 3 })
	b, err := os.ReadFile(filepath.Join(root, "a.go"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "a.go", string(b)+"\nfunc Sun() {}\n")
	mustGraph(t, s, root) // sees the edit: the member is pending again
	next := make(chan struct{})
	src.set(func(f *fakeSource) { f.gate, f.early = next, false })
	close(gate)
	// Between the stale answer and the pass after it, a.go's earlier exact facts are kept (listed
	// stale), not dropped.
	src.waitCalls(t, "the fourth pass", func(c []protocol.ExtractParams) bool { return len(c) >= 4 })
	if v = mustGraph(t, s, root); !slices.ContainsFunc(v.Graph.Stale(), func(u graph.StaleUnit) bool { return u.Path == "a.go" }) {
		t.Errorf("stale files %v, want a.go's kept exact facts among them", v.Graph.Stale())
	}
	src.set(func(f *fakeSource) { f.gate = nil })
	close(next)
	if v, err = s.Settled(ctx, root); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Hello", "Sun", "World"} {
		if d, ok := findDecl(t, v.Graph, name); !ok || d.Tier != graph.Exact {
			t.Errorf("after the stale answer: %s %+v", name, d)
		}
	}
	if !v.Exact || len(v.Pending) != 0 {
		t.Errorf("exact %v pending %v", v.Exact, v.Pending)
	}
}

// The basis a pack names for its answer's files goes back with each fragment held of them
// (ExtractParams.HeldBases): not for a file the answer located a problem in (an answer by digest
// drops problems), not for one changed since, and also from a daemon that starts (the table keeps
// what each file's facts were read from).
func TestExactTierHeldBases(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeTree(t, root, fixture)
	src := &fakeSource{root: root, exact: true, byDigest: true, basis: "b1", diagAt: "b.go"}
	s := newService(t, state, src, nil)
	ctx := context.Background()
	if _, err := s.Settled(ctx, root); err != nil {
		t.Fatal(err)
	}
	if c := src.calls[0]; len(c.Held) != 0 || len(c.HeldBases) != 0 {
		t.Fatalf("the first pass held %v %v", c.Held, c.HeldBases)
	}
	digestOf := func(c protocol.ExtractParams, path string) string {
		t.Helper()
		for _, b := range c.HeldBases {
			if d, ok := b.Files[path]; ok {
				if !slices.Contains(c.Held, d) {
					t.Errorf("%s held under %s by %s, which Held does not name", path, b.ID, d)
				}
				return b.ID
			}
		}
		return ""
	}
	writeFile(t, root, "c.go", "package m\n\nfunc C() {}\n")
	if _, err := s.Settled(ctx, root); err != nil {
		t.Fatal(err)
	}
	second := src.calls[len(src.calls)-1]
	if len(second.Held) != 2 || digestOf(second, "a.go") != "b1" || digestOf(second, "b.go") != "" {
		t.Fatalf("the second pass held %v under %+v; want a.go's and b.go's fragments, only a.go's under b1", second.Held, second.HeldBases)
	}
	waitPersisted(t, s)

	src2 := &fakeSource{root: root, exact: true, byDigest: true, basis: "b2"}
	s2 := newService(t, state, src2, nil)
	writeFile(t, root, "c.go", "package m\n\nfunc C() {}\n\nfunc D() {}\n")
	if _, err := s2.Settled(ctx, root); err != nil {
		t.Fatal(err)
	}
	if len(src2.calls) == 0 {
		t.Fatal("no pass after the restart")
	}
	after := src2.calls[0]
	if digestOf(after, "a.go") != "b1" || digestOf(after, "c.go") != "" || len(after.Held) != 2 {
		t.Fatalf("after a restart: held %v under %+v; want a.go's and b.go's, a.go's under b1, not c.go's (edited)", after.Held, after.HeldBases)
	}
	if _, err := s2.Settled(ctx, root); err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "c.go", "package m\n\nfunc C() {}\n")
	if _, err := s2.Settled(ctx, root); err != nil {
		t.Fatal(err)
	}
	if last := src2.calls[len(src2.calls)-1]; digestOf(last, "a.go") != "b2" {
		t.Errorf("a.go held under %+v after b2's answer, want b2", last.HeldBases)
	}
}

// The exact tier through the wire form (Extract) and handed over typed by a pack in process
// (ExtractFragments, which returns the same fragment values again for unchanged files).
func TestExactTier(t *testing.T) {
	for _, typed := range []bool{false, true} {
		t.Run(map[bool]string{false: "wire", true: "typed"}[typed], func(t *testing.T) { exactTierCase(t, typed) })
	}
}

func exactTierCase(t *testing.T, typed bool) {
	root, state := t.TempDir(), t.TempDir()
	writeTree(t, root, fixture)
	src := &fakeSource{root: root, exact: true, typed: typed}
	s := newService(t, state, src, nil)
	ctx := context.Background()

	// First index: syntactic at once, the exact pass behind it.
	v, err := s.Settled(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if !v.Exact || v.Note != "tier exact: type-checked facts" || len(v.Pending) != 0 {
		t.Fatalf("settled view: exact %v note %q pending %v", v.Exact, v.Note, v.Pending)
	}
	if n := src.callCount(); n != 1 {
		t.Fatalf("%d exact calls", n)
	}
	call := src.calls[0]
	if call.Member != "." || !slices.Equal(call.Files, []string{"a.go", "b.go", "config.yml"}) {
		t.Errorf("exact call %+v", call)
	}
	hello, ok := findDecl(t, v.Graph, "Hello")
	if !ok || hello.Tier != graph.Exact {
		t.Fatalf("Hello %+v: exact facts did not supersede syntactic ones", hello)
	}
	if fileTier(t, v.Graph, "a.go") != graph.Exact || fileTier(t, v.Graph, "config.yml") != graph.Outline {
		t.Error("file tiers")
	}
	st := mustStatus(t, s, root)
	if m := st.Members[0]; m.ExactFiles != 2 || !slices.Equal(m.Tiers, []string{"syntactic", "exact"}) || m.Pending || m.ExactAt.IsZero() {
		t.Errorf("member status %+v", m)
	}

	// An edit while the pass is held: the changed file answers syntactically, the other keeps
	// its exact facts, and the view says a pass is pending.
	gate := make(chan struct{})
	src.set(func(f *fakeSource) { f.gate = gate })
	writeFile(t, root, "b.go", "package m\n\nfunc World() string { return \"w\" }\n\nfunc Moon() {}\n")
	v = mustGraph(t, s, root)
	if v.Exact || !slices.Equal(v.Pending, []string{"."}) || !strings.Contains(v.Note, "tier mixed") || !strings.Contains(v.Note, "; exact pass ") {
		t.Errorf("view during the pass: exact %v pending %v note %q", v.Exact, v.Pending, v.Note)
	}
	if fileTier(t, v.Graph, "b.go") != graph.Syntactic || fileTier(t, v.Graph, "a.go") != graph.Exact {
		t.Error("tiers during the pass")
	}
	if moon, ok := findDecl(t, v.Graph, "Moon"); !ok || moon.Tier != graph.Syntactic {
		t.Errorf("Moon %+v", moon)
	}
	if len(v.Graph.Stale()) == 0 {
		t.Error("the changed file's old exact facts are not listed stale")
	}
	close(gate)
	src.set(func(f *fakeSource) { f.gate = nil })
	v, err = s.Settled(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if moon, ok := findDecl(t, v.Graph, "Moon"); !ok || moon.Tier != graph.Exact || !v.Exact {
		t.Errorf("after the pass: Moon %+v exact %v", moon, v.Exact)
	}

	// A failing pass keeps the syntactic facts and says why.
	src.set(func(f *fakeSource) { f.fail = errors.New("does not compile") })
	writeFile(t, root, "b.go", "package m\n\nfunc World() string { return \"w\" }\n\nfunc Star() {\n")
	v, err = s.Settled(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if v.Exact || v.Failed["."] == "" || !strings.Contains(v.Note, "does not compile") {
		t.Errorf("failed pass view: exact %v failed %v note %q", v.Exact, v.Failed, v.Note)
	}
	if star, ok := findDecl(t, v.Graph, "Star"); !ok || star.Tier != graph.Syntactic {
		t.Errorf("Star %+v: syntactic facts lost on an exact failure", star)
	}
	if hello, ok := findDecl(t, v.Graph, "Hello"); !ok || hello.Tier != graph.Exact {
		t.Errorf("Hello %+v: an unchanged file lost its exact facts on a failed pass", hello)
	}
	if st := mustStatus(t, s, root); st.Members[0].ExactErr == "" {
		t.Errorf("status hides the failure: %+v", st.Members[0])
	}

	// Recovery, with diagnostics reported.
	src.set(func(f *fakeSource) { f.fail, f.diags = nil, 2 })
	writeFile(t, root, "b.go", "package m\n\nfunc Star() {}\n")
	v, err = s.Settled(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if !v.Exact || len(v.Failed) != 0 || !strings.Contains(v.Note, "2 problems") {
		t.Errorf("recovered view: exact %v failed %v note %q", v.Exact, v.Failed, v.Note)
	}

	// The exact state survives a restart.
	waitPersisted(t, s)
	s2 := newService(t, state, src, nil)
	v = mustGraph(t, s2, root)
	if star, ok := findDecl(t, v.Graph, "Star"); !ok || star.Tier != graph.Exact || len(v.Pending) != 0 {
		t.Errorf("after restart: Star %+v pending %v", star, v.Pending)
	}
	src.mu.Lock()
	wire := src.wire
	src.mu.Unlock()
	if typed && wire != 0 {
		t.Errorf("%d calls through the wire form with a typed path", wire)
	}
	for k, fr := range src.held {
		if fr.Unit != "example.com/m" {
			t.Errorf("the service changed a fragment the pack handed over (%s: unit %q)", k, fr.Unit)
		}
	}
}

// Queries from many goroutines while files change: one refresh at a time, no race.
func TestConcurrentQueries(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeTree(t, root, fixture)
	src := &fakeSource{root: root, exact: true}
	s := newService(t, state, src, nil)
	var wg sync.WaitGroup
	var fails atomic.Int64
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range 5 {
				if i == 0 {
					writeFile(t, root, fmt.Sprintf("gen%d.go", j), fmt.Sprintf("package m\n\nfunc G%d() {}\n", j))
				}
				v, err := s.Graph(context.Background(), root)
				if err != nil || v.Graph == nil {
					fails.Add(1)
				}
			}
		}()
	}
	wg.Wait()
	if fails.Load() > 0 {
		t.Fatalf("%d failed queries", fails.Load())
	}
	v, err := s.Settled(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	for j := range 5 {
		if n, ok := findDecl(t, v.Graph, fmt.Sprintf("G%d", j)); !ok || n.Tier != graph.Exact {
			t.Errorf("G%d: %+v", j, n)
		}
	}
}

func TestClosed(t *testing.T) {
	root := t.TempDir()
	s := New(Config{StateDir: t.TempDir()}, &fakeSource{root: root})
	s.Close()
	if _, err := s.Graph(context.Background(), root); !errors.Is(err, ErrClosed) {
		t.Errorf("Graph after Close: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Errorf("second Close: %v", err)
	}
}

func TestMemberOf(t *testing.T) {
	members := []Member{{Dir: "."}, {Dir: "svc"}, {Dir: "svc/api/"}, {Dir: "./web"}}
	tests := []struct{ path, want string }{
		{"a.go", "."},
		{"svc/x.go", "svc"},
		{"svc/api/y.go", "svc/api"},
		{"svcx/z.go", "."},
		{"web/app.ts", "web"},
	}
	for _, tt := range tests {
		if got := (Workspace{Members: members}).memberOf(tt.path); got != tt.want {
			t.Errorf("memberOf(%q) = %q, want %q", tt.path, got, tt.want)
		}
	}
	if got := (Workspace{Members: []Member{{Dir: "svc"}}}).memberOf("other/a.go"); got != "" {
		t.Errorf("outside every member: %q", got)
	}
}

// Nested .gitignore files apply below their directory, deeper ones and later lines winning;
// .git/info/exclude applies like the root's.
func TestWalkNestedGitignore(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		".gitignore":             "*.gen.go\nout/\n",
		".git/info/exclude":      "local.go\n",
		"local.go":               "package m\n",
		"a.go":                   "package m\n",
		"x.gen.go":               "package m\n",
		"out/o.go":               "package out\n",
		"sub/.gitignore":         "/fixtures/\n!keep.gen.go\n*.tmp\n",
		"sub/keep.gen.go":        "package sub\n",
		"sub/drop.gen.go":        "package sub\n",
		"sub/b.go":               "package sub\n",
		"sub/c.tmp":              "x\n",
		"sub/fixtures/f.go":      "package f\n",
		"sub/deep/fixtures/g.go": "package g\n",
		"sub/deep/d.tmp":         "x\n",
		"other/c.tmp":            "x\n",
		"__pycache__/m.py":       "x = 1\n",
	})
	all, _, _, err := walk(root, walkOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for p := range all {
		got = append(got, p)
	}
	slices.Sort(got)
	// No directory is skipped by name in the core (packs name theirs): __pycache__ is walked.
	want := []string{".gitignore", "__pycache__/m.py", "a.go", "other/c.tmp", "sub/.gitignore", "sub/b.go", "sub/deep/fixtures/g.go", "sub/keep.gen.go"}
	if !slices.Equal(got, want) {
		t.Errorf("walk = %v\nwant   %v", got, want)
	}
}

// sameContents reports whether a and b hold the same nodes and edges (or are both nil).
func sameContents(a, b *graph.Graph) bool {
	if a == nil || b == nil {
		return a == b
	}
	dump := func(g *graph.Graph) []string {
		var out []string
		g.Nodes(func(n graph.Node) bool { out = append(out, fmt.Sprint(n)); return true })
		g.Edges(func(e graph.Edge) bool { out = append(out, fmt.Sprint(e)); return true })
		return out
	}
	return slices.Equal(dump(a), dump(b))
}

func TestOnRefreshAndIndexed(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeTree(t, root, fixture)
	type call struct {
		before, after *graph.Graph
		changed       []string
	}
	var calls []call
	hook := func(r string, before, after *graph.Graph, changed []string) {
		if r != root {
			t.Errorf("hook root %q", r)
		}
		calls = append(calls, call{before, after, changed})
	}
	src := &fakeSource{root: root}
	s := New(Config{StateDir: state, OnRefresh: hook}, src)
	if s.Indexed(root) {
		t.Fatal("indexed before anything ran")
	}
	v1 := mustGraph(t, s, root)
	mustGraph(t, s, root) // nothing changed: no call
	writeFile(t, root, "b.go", "package m\n\nfunc Moon() {}\n")
	os.Remove(filepath.Join(root, "config.yml"))
	v2 := mustGraph(t, s, root)
	if !s.Indexed(root) {
		t.Error("not indexed after Graph")
	}
	s.Close()
	tests := []struct {
		before, after *graph.Graph
		changed       []string
	}{
		{nil, v1.Graph, []string{"a.go", "b.go", "config.yml"}},
		{v1.Graph, v2.Graph, []string{"b.go", "config.yml"}},
	}
	if len(calls) != len(tests) {
		t.Fatalf("%d calls, want %d", len(calls), len(tests))
	}
	for i, tt := range tests {
		c := calls[i]
		// The graph before may be the snapshot of the one returned, mapped back in its place.
		if !sameContents(c.before, tt.before) || c.after != tt.after || !slices.Equal(c.changed, tt.changed) {
			t.Errorf("call %d: before %p after %p changed %v; want %p %p %v", i, c.before, c.after, c.changed, tt.before, tt.after, tt.changed)
		}
	}
	// A new process sees the graph on disk before its first Graph.
	s2 := newService(t, state, src, nil)
	if !s2.Indexed(root) || !mustStatus(t, s2, root).Indexed {
		t.Error("a table on disk is not reported indexed")
	}
}

// Answer never waits for a long exact pass: it answers from what is ready, says which tier did
// and how the pass is doing, and the next Answer after the pass lands is exact.
func TestAnswerDoesNotBlock(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeTree(t, root, fixture)
	gate := make(chan struct{})
	src := &fakeSource{root: root, exact: true, gate: gate}
	s := New(Config{StateDir: state, AnswerWait: 50 * time.Millisecond}, src)
	t.Cleanup(func() { s.Close() })
	ctx := context.Background()

	start := time.Now()
	v, err := s.Answer(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if wall := time.Since(start); wall > quick {
		t.Errorf("Answer blocked %v on a held pass%s", wall, loadNote())
	}
	if v.Tier != "syntactic" || v.Exact || len(v.Passes) != 1 || !v.Passes[0].First {
		t.Fatalf("first answer: tier %q exact %v passes %+v", v.Tier, v.Exact, v.Passes)
	}
	if !strings.Contains(v.Note, "ask again shortly for the type-checked answer") || !strings.HasPrefix(v.Note, "tier syntactic: no type-checked pass has landed yet") || v.AskAgain != 0 {
		t.Errorf("note %q", v.Note)
	}
	if _, ok := findDecl(t, v.Graph, "Hello"); !ok {
		t.Error("the syntactic answer lacks Hello")
	}
	// The question's wait counts from when it was asked, so on a slow machine the answer can come
	// back while the pass is still starting: the status is read once the pass is running.
	st := mustStatus(t, s, root)
	for deadline := time.Now().Add(hungAfter); !st.Members[0].Pass.Running && time.Now().Before(deadline); st = mustStatus(t, s, root) {
		time.Sleep(5 * time.Millisecond)
	}
	if m := st.Members[0]; !m.Pending || !strings.HasPrefix(m.Progress, "exact pass running") || !m.Pass.Running {
		t.Errorf("status during the pass: %+v", m)
	}

	close(gate)
	src.set(func(f *fakeSource) { f.gate = nil })
	if _, err := s.Settled(ctx, root); err != nil {
		t.Fatal(err)
	}
	v, err = s.Answer(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if v.Tier != "exact" || !v.Exact || len(v.Passes) != 0 || v.Note != "tier exact: type-checked facts" {
		t.Fatalf("after the pass: tier %q exact %v passes %+v note %q", v.Tier, v.Exact, v.Passes, v.Note)
	}

	// A quick pass (the last one took milliseconds) is waited for within AnswerWait: half an hour,
	// so the pass expected to take an hour below would hold the answer that long, were it waited
	// for.
	s2 := New(Config{StateDir: state, AnswerWait: 30 * time.Minute}, src)
	t.Cleanup(func() { s2.Close() })
	if _, err := s2.Settled(ctx, root); err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "b.go", "package m\n\nfunc World() string { return \"w\" }\n\nfunc Quick() {}\n")
	v, err = s2.Answer(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if v.Tier != "exact" {
		t.Errorf("a quick pass was not waited for: tier %q note %q", v.Tier, v.Note)
	}

	// A pass expected to take longer than AnswerWait is not waited for at all.
	s2.mu.Lock()
	w := s2.ws[filepath.Clean(root)]
	s2.mu.Unlock()
	w.mu.Lock()
	w.members["."].LaterWall = time.Hour
	w.passes["."] = 1
	w.mu.Unlock()
	gate = make(chan struct{})
	src.set(func(f *fakeSource) { f.gate = gate })
	defer close(gate)
	writeFile(t, root, "b.go", "package m\n\nfunc World() string { return \"w\" }\n\nfunc Slow() {}\n")
	start = time.Now()
	v, err = s2.Answer(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if wall := time.Since(start); wall > quick {
		t.Errorf("Answer waited %v for a pass expected to take an hour%s", wall, loadNote())
	}
	if v.Tier != "mixed" || len(v.Passes) != 1 || v.Passes[0].Expected != time.Hour || v.Passes[0].First {
		t.Errorf("slow pass view: tier %q passes %+v", v.Tier, v.Passes)
	}
	if !strings.Contains(v.Note, "about 1h0m0s") || !strings.Contains(v.Note, "files changed since the last exact pass") || !strings.Contains(v.Note, "ask again in ~3600 s") || v.AskAgain != time.Hour {
		t.Errorf("slow pass note %q", v.Note)
	}
}

// Fixture files the toolchain reports as never built (an exact fragment with no facts) keep
// their syntactic declarations and count as read by the exact tier.
func TestExactFileWithoutFactsKeepsSyntacticDecls(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeTree(t, root, map[string]string{
		"go.mod":              "module example.com/m\n\ngo 1.27\n",
		"a.go":                "package m\n\nfunc A() {}\n",
		"testdata/fixture.go": "package fixture\n\nfunc Fixture() {}\n",
	})
	src := &neverBuiltSource{root: root}
	s := newService(t, state, src, nil)
	v, err := s.Settled(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	n, ok := findDecl(t, v.Graph, "Fixture")
	if !ok || n.Tier != graph.Syntactic {
		t.Fatalf("Fixture %+v %v: the fixture lost its syntactic declaration", n, ok)
	}
	if fileTier(t, v.Graph, "testdata/fixture.go") != graph.Exact {
		t.Error("the never-built file does not count as read by the exact tier")
	}
	if m := mustStatus(t, s, root).Members[0]; m.ExactFiles != 2 || m.Files != 2 {
		t.Errorf("member status %+v", m)
	}
}

// neverBuiltSource's exact tier reports every file under testdata with its digest and no facts.
type neverBuiltSource struct{ root string }

func (n *neverBuiltSource) Workspace(ctx context.Context, dir string) (Workspace, error) {
	return Workspace{Root: n.root, Members: []Member{{Dir: ".", Packs: []string{"go"}}}, ExactPacks: []string{"go"}, Extract: n.extract}, nil
}

func (n *neverBuiltSource) extract(ctx context.Context, pack string, p protocol.ExtractParams) (protocol.ExtractResult, error) {
	var frags []*graph.Fragment
	nb := &graph.Fragment{Unit: "go:never-built", Tier: graph.Exact, Extractor: "fake", Version: "1"}
	for _, path := range p.Files {
		b, err := os.ReadFile(filepath.Join(n.root, filepath.FromSlash(path)))
		if err != nil || !strings.HasSuffix(path, ".go") {
			continue
		}
		if strings.HasPrefix(path, "testdata/") {
			nb.Files = append(nb.Files, graph.File{Path: path, Digest: graph.Digest(b), Kind: "code"})
			continue
		}
		f := &graph.Fragment{Unit: "example.com/m", Tier: graph.Exact, Extractor: "fake", Version: "1",
			Files: []graph.File{{Path: path, Digest: graph.Digest(b), Kind: "code"}}}
		frags = append(frags, f)
	}
	if len(nb.Files) > 0 {
		frags = append(frags, nb)
	}
	return graphwire.Result(frags, nil)
}

// The status counts the code files a checker here should have read: another language's are none of
// them in a member with no checker for it, and are when a checker of theirs landed with nothing.
func TestStatusCountsUncheckedFiles(t *testing.T) {
	for _, c := range []struct {
		name string
		web  bool // a member of its own, whose pack's pass gives nothing
		want int
	}{{"no checker for it", false, 0}, {"its checker gave nothing", true, 2}} {
		root := t.TempDir()
		writeTree(t, root, map[string]string{
			"go.mod":              "module example.com/m\n\ngo 1.27\n",
			"a.go":                "package m\n\nfunc A() { x := 1; _ = x }\n",
			"testdata/fixture.go": "package fixture\n\nfunc Fixture() {}\n",
			"web/a.ts":            "export function a(): number { const x = 1; return x }\n",
			"web/b.config.ts":     "export default {}\n",
			"web/README.md":       "# Web\n",
		})
		src := &webSource{neverBuiltSource{root: root}, c.web}
		s := newService(t, t.TempDir(), src, nil)
		if _, err := s.Settled(context.Background(), root); err != nil {
			t.Fatal(err)
		}
		if st := mustStatus(t, s, root); st.UncheckedFiles != c.want || st.Members[0].ExactFiles != 2 {
			t.Errorf("%s: %d unchecked, want %d: %+v", c.name, st.UncheckedFiles, c.want, st.Members)
		}
	}
}

// webSource is neverBuiltSource, with web as a member of its own pack when own.
type webSource struct {
	neverBuiltSource
	own bool
}

func (w *webSource) Workspace(ctx context.Context, dir string) (Workspace, error) {
	ws, err := w.neverBuiltSource.Workspace(ctx, dir)
	ws.Extract = func(ctx context.Context, pack string, p protocol.ExtractParams) (protocol.ExtractResult, error) {
		if pack != "go" {
			return protocol.ExtractResult{}, nil
		}
		return w.extract(ctx, pack, p)
	}
	if w.own {
		ws.Members, ws.ExactPacks = append(ws.Members, Member{Dir: "web", Packs: []string{"node"}}), append(ws.ExactPacks, "node")
	}
	return ws, err
}

// wsOf is the service's state of root.
func wsOf(s *Service, root string) *wsState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ws[filepath.Clean(root)]
}

// waitState waits until cond holds of st, woken by the end of each of its passes and of each of
// its background goroutines (persisting, warming): what changes what the tests wait for.
func waitState(t *testing.T, st *wsState, what string, cond func() bool) {
	t.Helper()
	deadline := time.After(hungAfter)
	for {
		ended := st.inFlight.ended()
		st.mu.Lock()
		working, idle := st.working, st.idle
		st.mu.Unlock()
		if cond() {
			return
		}
		var passEnd <-chan struct{}
		if working {
			passEnd = idle
		}
		select {
		case <-ended:
		case <-passEnd:
		case <-deadline:
			t.Fatalf("no %s after %v: hung%s", what, hungAfter, loadNote())
		}
	}
}

// waitOnDisk waits for root's state to reach the disk.
func waitOnDisk(t *testing.T, s *Service, root string) {
	t.Helper()
	w := wsOf(s, root)
	waitState(t, w, "the state on disk", func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.onDisk() && !w.working
	})
}

// An idle workspace's graph leaves memory and comes back from the snapshot on the next question.
func TestIdleUnload(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeTree(t, root, fixture)
	src := &fakeSource{root: root, exact: true}
	s := New(Config{StateDir: state, IdleUnload: -1}, src)
	t.Cleanup(func() { s.Close() })
	v, err := s.Settled(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	nodes, edges := v.Graph.Size()
	waitOnDisk(t, s, root)
	s.unloadIdle(time.Now(), time.Hour) // not idle long enough
	w := wsOf(s, root)
	w.mu.Lock()
	inUse := w.graph != nil
	w.mu.Unlock()
	if !inUse {
		t.Fatal("unloaded a workspace in use")
	}
	s.unloadIdle(time.Now().Add(2*time.Hour), time.Hour)
	w.mu.Lock()
	unloaded := w.graph == nil && w.linker == nil && len(w.files) == 0 && !w.loaded
	w.mu.Unlock()
	if !unloaded {
		t.Fatal("an idle workspace kept its graph")
	}
	if !s.Indexed(root) {
		t.Error("an unloaded workspace is not indexed")
	}
	calls := src.callCount()
	v, err = s.Answer(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if n, e := v.Graph.Size(); n != nodes || e != edges || v.Tier != "exact" {
		t.Errorf("reloaded graph: %d nodes %d edges tier %q, want %d %d exact", n, e, v.Tier, nodes, edges)
	}
	if src.callCount() != calls {
		t.Error("the reload ran an exact pass")
	}
	// The janitor unloads by itself.
	s2 := New(Config{StateDir: state, IdleUnload: 20 * time.Millisecond}, src)
	t.Cleanup(func() { s2.Close() })
	if _, err := s2.Graph(context.Background(), root); err != nil {
		t.Fatal(err)
	}
	waitOnDisk(t, s2, root)
	w2 := wsOf(s2, root)
	for range 400 {
		w2.mu.Lock()
		gone := w2.graph == nil
		w2.mu.Unlock()
		if gone {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Error("the janitor never unloaded the idle workspace")
}

// Sweep deletes the fragments and cache keys no table names, and nothing else. In a store whose
// own retention sweeps (StoreSwept: jkd's) it only drops its marks on those fragments: that
// retention deletes each unless another user names the same digest.
func TestSweep(t *testing.T) {
	for _, mode := range []struct{ withStore, storeSwept bool }{{false, false}, {true, false}, {true, true}} {
		withStore := mode.withStore
		t.Run(fmt.Sprintf("store=%v,swept=%v", withStore, mode.storeSwept), func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			writeTree(t, root, fixture)
			var store *cas.Store
			var foreign cas.Info
			if withStore {
				var err error
				if store, err = cas.Open(t.TempDir()); err != nil {
					t.Fatal(err)
				}
				if foreign, err = store.PutBytes([]byte("someone else's blob")); err != nil {
					t.Fatal(err)
				}
			}
			src := &fakeSource{root: root, exact: true}
			// No grace: the old entries are swept however recently the clock says they were written.
			s := New(Config{StateDir: state, Store: store, StoreSwept: mode.storeSwept, SweepGrace: -time.Hour, SweepEvery: -1}, src)
			t.Cleanup(func() { s.Close() })
			ctx := context.Background()
			if _, err := s.Settled(ctx, root); err != nil {
				t.Fatal(err)
			}
			w := wsOf(s, root)
			w.mu.Lock()
			old := w.files["b.go"]
			w.mu.Unlock()
			oldSyn, oldExact := old.Syn[0], old.Exact[0]
			writeFile(t, root, "b.go", "package m\n\nfunc World() string { return \"w\" }\n\nfunc Moon() {}\n")
			if _, err := s.Settled(ctx, root); err != nil {
				t.Fatal(err)
			}
			waitOnDisk(t, s, root)
			rep, err := s.Sweep(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if mode.storeSwept {
				if rep.Keys != 1 || rep.Blobs != 0 || rep.Unmarked != 2 {
					t.Errorf("sweep %+v: want the old b.go key gone and its two blobs unmarked, not deleted", rep)
				}
				for _, h := range []string{oldSyn.Blob, oldExact.Blob} {
					d, _ := cas.ParseDigest(h)
					if !store.Has(d) {
						t.Errorf("blob %s deleted: the store's retention decides", h)
					}
					var marked bool
					_ = MarkedBlobs(ctx, state, func(m cas.Digest) { marked = marked || m == d })
					if marked {
						t.Errorf("blob %s still marked as the graph's", h)
					}
				}
				return
			}
			if rep.Keys != 1 || rep.Blobs != 2 {
				t.Errorf("sweep %+v: want the old b.go key and its syntactic and exact blobs", rep)
			}
			if _, err := s.blobs.get(oldSyn.Blob); err == nil {
				t.Error("the old syntactic blob survived")
			}
			if _, err := s.blobs.get(oldExact.Blob); err == nil {
				t.Error("the old exact blob survived")
			}
			if _, ok := s.keys.get(oldSyn.Key); ok {
				t.Error("the old key survived")
			}
			if withStore && !store.Has(foreign.Digest) {
				t.Error("the sweep deleted a blob it did not store")
			}
			// Everything live is still there: a restart relinks from the cache without parsing.
			again, err := s.Sweep(ctx)
			if err != nil || again.Keys+again.Blobs != 0 {
				t.Errorf("second sweep %+v %v", again, err)
			}
			s.Close()
			s2 := New(Config{StateDir: state, Store: store, SweepEvery: -1}, src)
			t.Cleanup(func() { s2.Close() })
			writeFile(t, root, "a.go", "package m\n\n// Hello greets.\nfunc Hello() string { return World() + \"!\" }\n")
			v, err := s2.Graph(ctx, root)
			if err != nil {
				t.Fatal(err)
			}
			if st := mustStatus(t, s2, root); st.Extracted != 1 {
				t.Errorf("after the sweep a restart parsed %d files, want only the edited one", st.Extracted)
			}
			if _, ok := findDecl(t, v.Graph, "Moon"); !ok {
				t.Error("Moon lost")
			}
		})
	}
}

// An idle workspace's linker goes; its graph answers, and the next edit relinks from the cache.
func TestDropIdleLinker(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeTree(t, root, fixture)
	src := &fakeSource{root: root, exact: true}
	s := New(Config{StateDir: state, IdleUnload: -1, LinkerIdle: -1}, src)
	t.Cleanup(func() { s.Close() })
	if _, err := s.Settled(context.Background(), root); err != nil {
		t.Fatal(err)
	}
	waitOnDisk(t, s, root)
	s.dropIdleLinkers(time.Now().Add(time.Hour), time.Minute)
	w := wsOf(s, root)
	w.mu.Lock()
	dropped := w.linker == nil && w.graph != nil
	w.mu.Unlock()
	if !dropped {
		t.Fatal("the idle linker was kept")
	}
	if v := mustGraph(t, s, root); v.Tier != "exact" {
		t.Errorf("tier %q after the drop", v.Tier)
	}
	writeFile(t, root, "b.go", "package m\n\nfunc World() string { return \"w\" }\n\nfunc Sun() {}\n")
	v, err := s.Settled(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if n, ok := findDecl(t, v.Graph, "Sun"); !ok || n.Tier != graph.Exact {
		t.Errorf("Sun %+v %v after relinking", n, ok)
	}
	if _, ok := findDecl(t, v.Graph, "Hello"); !ok {
		t.Error("Hello lost after relinking")
	}
	if st := mustStatus(t, s, root); st.Extracted != fixtureFragments+1 {
		t.Errorf("relinking parsed again: %d extracted, want the %d of the index and the edit", st.Extracted, fixtureFragments)
	}
	// The relinked linker took the snapshot as its base and laid the edit over it: the graph is
	// the one a fresh index of the tree builds.
	fresh := New(Config{StateDir: t.TempDir(), IdleUnload: -1}, &fakeSource{root: root, exact: true})
	t.Cleanup(func() { fresh.Close() })
	want, err := fresh.Settled(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if !sameContents(v.Graph, want.Graph) {
		t.Error("the graph relinked over the snapshot differs from a fresh index")
	}
}

// An edit that relinks a few hundred files (a widely used declaration changes the ids the
// name-matched uses link to) starts no background compaction: the snapshot the refresh writes is
// merged into the mapped base and becomes the linker's base, so a second copy of the whole graph
// in the heap buys nothing. On jk's tree that copy took jkd from 230 MiB to 0.9–1.1 GiB.
func TestWideRelinkStartsNoCompaction(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	files := map[string]string{"h.go": "package m\n\nfunc F() {}\n\nfunc K() {}\n"}
	for i := range 2000 {
		callee := "K"
		if i < 300 {
			callee = "F"
		}
		files[fmt.Sprintf("u%04d.go", i)] = fmt.Sprintf("package m\n\nfunc U%d() {\n%s}\n", i, strings.Repeat("\t"+callee+"()\n", 20))
	}
	writeTree(t, root, files)
	s := newService(t, state, &fakeSource{root: root}, nil)
	mustGraph(t, s, root)
	writeFile(t, root, "h.go", "package m\n\nfunc G() {}\n\nfunc K() {}\n")
	v := mustGraph(t, s, root)
	if _, ok := findDecl(t, v.Graph, "G"); !ok {
		t.Fatal("the edit is not in the graph")
	}
	st := wsOf(s, root)
	st.mu.Lock()
	bg, now := -1, -1
	if st.linker != nil {
		bg, now = st.linker.Compactions()
	}
	st.mu.Unlock()
	if bg != 0 || now != 0 {
		t.Fatalf("compactions: %d in the background, %d at once; want none (and a linker)", bg, now)
	}
}

// A member's first pass asks for the pack's quick facts (what the build compiled), answers from
// them at once and completes with the full pass; only the full pass is a wall to estimate from,
// and later passes are full ones.
func TestQuickFactsFirst(t *testing.T) {
	for _, typed := range []bool{true, false} {
		t.Run(fmt.Sprintf("typed=%v", typed), func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			writeTree(t, root, fixture)
			started := make(chan struct{})
			src := &fakeSource{root: root, exact: true, typed: typed, later: []string{"b.go"},
				full: make(chan struct{}), fullStarted: started}
			s := New(Config{StateDir: state, IdleUnload: -1, SweepEvery: -1}, src)
			t.Cleanup(func() { s.Close() })
			ctx := context.Background()
			mustGraph(t, s, root)
			<-started // the quick answer landed and the full pass asked
			v := mustGraph(t, s, root)
			if fileTier(t, v.Graph, "a.go") != graph.Exact || fileTier(t, v.Graph, "b.go") != graph.Syntactic {
				t.Errorf("after the quick answer: a.go %v, b.go %v", fileTier(t, v.Graph, "a.go"), fileTier(t, v.Graph, "b.go"))
			}
			if v.Tier != "mixed" || len(v.Pending) != 1 || v.Exact {
				t.Errorf("after the quick answer: tier %q pending %v", v.Tier, v.Pending)
			}
			if !strings.HasPrefix(v.Note, "tier mixed: the type-checked facts of what the build compiled have landed") {
				t.Errorf("note after the quick answer: %q", v.Note)
			}
			close(src.full)
			v, err := s.Settled(ctx, root)
			if err != nil {
				t.Fatal(err)
			}
			if v.Tier != "exact" || fileTier(t, v.Graph, "b.go") != graph.Exact {
				t.Errorf("after the full pass: tier %q, b.go %v", v.Tier, fileTier(t, v.Graph, "b.go"))
			}
			st := wsOf(s, root)
			st.mu.Lock()
			passes, m := st.passes["."], *st.members["."]
			st.mu.Unlock()
			if passes != 1 || m.FirstWall == 0 || m.LaterWall != 0 {
				t.Errorf("passes %d, first wall %v, later wall %v: the quick half counted as a pass", passes, m.FirstWall, m.LaterWall)
			}
			writeFile(t, root, "b.go", "package m\n\nfunc Moon() {}\n")
			if _, err := s.Settled(ctx, root); err != nil {
				t.Fatal(err)
			}
			src.mu.Lock()
			calls := slices.Clone(src.calls)
			src.mu.Unlock()
			var quick []bool
			for _, c := range calls {
				quick = append(quick, c.Quick)
			}
			if !slices.Equal(quick, []bool{true, false, false}) {
				t.Errorf("quick per call %v, want [true false false]", quick)
			}
		})
	}
}

// A pack that answers partial to a full call does not keep the member pending: the full call's
// answer is whole.
func TestPartialOnlyAfterQuick(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, fixture)
	src := &fakeSource{root: root, exact: true, alwaysPartial: true}
	s := New(Config{StateDir: t.TempDir(), IdleUnload: -1, SweepEvery: -1}, src)
	t.Cleanup(func() { s.Close() })
	v, err := s.Settled(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if v.Tier != "exact" || src.callCount() != 2 {
		t.Errorf("tier %q after %d calls, want exact after 2 (quick, then full)", v.Tier, src.callCount())
	}
}
