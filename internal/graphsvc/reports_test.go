package graphsvc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
	"jumpkick.build/jk/protocol/graphwire"
)

// reportSource is a Java workspace with one member whose compile writes a fact report.
type reportSource struct {
	root   string
	report string
	listed bool // Workspace lists the report (a plan declared it)
	// reads, when set, counts the reads of the report.
	reads *int
}

func (r *reportSource) Workspace(ctx context.Context, dir string) (Workspace, error) {
	w := Workspace{Root: r.root, Members: []Member{{Dir: "m", Packs: []string{"java"}}}}
	if r.listed {
		w.Reports = []Report{fileReport("m:java:compile", filepath.Join(r.root, "m"))}
	}
	w.ReportKey, w.OpenReport = fileReportKey(r.report), openFileReport
	if r.reads != nil {
		w.OpenReport = func(ctx context.Context, key string) (io.ReadCloser, time.Time, error) {
			*r.reads++
			return openFileReport(ctx, key)
		}
	}
	return w, nil
}

// fileReport is the report of action as a pipeline lists it.
func fileReport(action, dir string) Report {
	return Report{Action: action, Member: filepath.Base(dir), Dir: dir, Pack: "java", Output: "graph"}
}

// fileReportKey is Workspace.ReportKey for one report file: a key naming the file and its content
// (as a cache record's key changes with what the compile wrote), "" while it is not there.
func fileReportKey(path string) func(action, output, build string) string {
	return func(action, output, build string) string {
		b, err := os.ReadFile(path)
		if err != nil {
			return ""
		}
		return fmt.Sprintf("%s\x00%x", path, sha256.Sum256(b))
	}
}

// openFileReport is Workspace.OpenReport for fileReport's keys: the file, while it holds that
// content, and its modification time.
func openFileReport(_ context.Context, key string) (io.ReadCloser, time.Time, error) {
	path, sum, _ := strings.Cut(key, "\x00")
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, time.Time{}, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(b)) != sum {
		return nil, time.Time{}, os.ErrNotExist
	}
	fi, err := os.Stat(path)
	if err != nil {
		return nil, time.Time{}, err
	}
	return io.NopCloser(bytes.NewReader(b)), fi.ModTime(), nil
}

const (
	jA    = "java . . . p/A#"
	jRun  = "java . . . p/A#run()."
	jRunI = "java . . . p/A#run(int)."
	jB    = "java . . . p/B#"
	jGo   = "java . . . p/B#go()."
)

const (
	srcA = "package p;\nclass A {\n  void run() {}\n  void run(int n) {}\n}\n"
	srcB = "package p;\nclass B {\n  void go() { new A().run(); }\n}\n"
)

// writeReport writes the member's report: one exact fragment per file, paths relative to the
// member, digests of the given contents.
func writeReport(t *testing.T, path string, files map[string]string) {
	t.Helper()
	var b strings.Builder
	for _, p := range []string{"src/A.java", "src/B.java"} {
		body, ok := files[p]
		if !ok {
			continue
		}
		f := &graph.Fragment{Unit: p, Tier: graph.Exact, Extractor: "javac", Version: "1",
			Files: []graph.File{{Path: p, Digest: graph.Digest([]byte(body)), Kind: "code"}}}
		switch p {
		case "src/A.java":
			f.Decls = []graph.Decl{
				{Symbol: jA, Kind: graph.KindType, Name: "A", Span: graph.SpanOn(2, 7, 8)},
				{Symbol: jRun, Kind: graph.KindMethod, Name: "run", Parent: jA, Span: graph.SpanOn(3, 8, 11)},
				{Symbol: jRunI, Kind: graph.KindMethod, Name: "run", Parent: jA, Span: graph.SpanOn(4, 8, 11)},
			}
		case "src/B.java":
			f.Decls = []graph.Decl{
				{Symbol: jB, Kind: graph.KindType, Name: "B", Span: graph.SpanOn(2, 7, 8)},
				{Symbol: jGo, Kind: graph.KindMethod, Name: "go", Parent: jB, Span: graph.SpanOn(3, 8, 10)},
			}
			f.Refs = []graph.Ref{{From: jGo, To: jRun, Rel: graph.RelCall, Span: graph.SpanOn(3, 23, 26)}}
		}
		raw, err := graphwire.Encode(f)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(raw)
		b.WriteByte('\n')
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A file a report covers that names a web framework is parsed all the same: the route its
// annotation declares is an anchor no compiler reports, and it stands beside the exact facts,
// defined by the exact tier's method. The file that names none is not parsed.
func TestReportFactsKeepAnchors(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	// srcB's lines and columns, so the report's spans fit it.
	web := "package p; import org.springframework.web.bind.annotation.GetMapping;\nclass B { @GetMapping(\"/b\")\n  void go() { new A().run(); }\n}\n"
	writeFile(t, root, "m/src/A.java", srcA)
	writeFile(t, root, "m/src/B.java", web)
	report := filepath.Join(root, "target", "m", "compile-graph.jsonl")
	writeReport(t, report, map[string]string{"src/A.java": srcA, "src/B.java": web})
	s := newService(t, state, &reportSource{root: root, report: report, listed: true}, nil)
	ctx := context.Background()
	v, err := s.Graph(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	r := query.Usages(v.Graph, "route:GET /b")
	if len(r.Targets) != 1 || len(r.Rows) != 1 || r.Rows[0].Holder.ID != jGo || r.Rows[0].Rel != graph.RelDefines {
		t.Errorf("the route beside the exact facts: targets %d rows %+v", len(r.Targets), r.Rows)
	}
	if r := query.Usages(v.Graph, "A.run()"); len(r.Rows) != 1 || r.Rows[0].Holder.ID != jGo {
		t.Errorf("the exact call: rows %+v", r.Rows)
	}
	if st, _ := s.Status(ctx, root); st.Extracted != 1 {
		t.Errorf("%d files parsed, want 1 (B, which names a web framework)", st.Extracted)
	}
}

// A file the project's ignore files name is no source, but one a build's report says the compile
// read is unread: a use in it is not in the graph, so usages is not complete.
func TestReportedIgnoredFileIsUnread(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeFile(t, root, "m/src/A.java", srcA)
	writeFile(t, root, "m/src/B.java", srcB)
	writeFile(t, root, "m/.gitignore", "/src/B.java\n")
	report := filepath.Join(root, "target", "m", "compile-graph.jsonl")
	writeReport(t, report, map[string]string{"src/A.java": srcA, "src/B.java": srcB})
	s := newService(t, state, &reportSource{root: root, report: report, listed: true}, nil)
	v, err := s.Graph(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, u := range v.Graph.Unread() {
		if !u.Unsearched {
			got = append(got, u.Path+" ("+u.Reason+")")
		}
	}
	if want := []string{"m/src/B.java (" + reasonIgnoredCompiled + ")"}; !slices.Equal(got, want) {
		t.Errorf("unread %v, want %v", got, want)
	}
	if r := query.Usages(v.Graph, "A.run()"); r.Complete || r.Coverage.Unread != 1 {
		t.Errorf("usages beside a compiled ignored file: complete %v coverage %+v", r.Complete, r.Coverage)
	}
}

// Exact facts from a build's report: the files they cover answer exactly and are not parsed; an
// edit not yet built answers from its syntactic parse and says so; the next report makes it exact
// again; a report that is gone (a failed compile) leaves the facts that still fit; a later daemon
// keeps them without being told of the report again.
func TestReportFacts(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeFile(t, root, "m/src/A.java", srcA)
	writeFile(t, root, "m/src/B.java", srcB)
	report := filepath.Join(root, "target", "m", "compile-graph.jsonl")
	writeReport(t, report, map[string]string{"src/A.java": srcA, "src/B.java": srcB})
	src := &reportSource{root: root, report: report, listed: true}
	s := newService(t, state, src, nil)
	ctx := context.Background()

	usages := func(q string) query.UsagesResult {
		t.Helper()
		v, err := s.Graph(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		return query.Usages(v.Graph, q)
	}
	r := usages("A.run()")
	if !r.Complete || len(r.Rows) != 1 || r.Rows[0].Holder.ID != jGo {
		t.Fatalf("usages of A.run from the report: complete %v rows %+v", r.Complete, r.Rows)
	}
	if r := usages("A.run(int)"); len(r.Targets) != 1 || len(r.Rows) != 0 || !r.Complete {
		t.Errorf("the other overload: targets %d rows %d complete %v", len(r.Targets), len(r.Rows), r.Complete)
	}
	st, _ := s.Status(ctx, root)
	if st.Extracted != 0 {
		t.Errorf("%d files parsed; the report's facts cover both", st.Extracted)
	}
	v, _ := s.Graph(ctx, root)
	if v.Tier != "exact" || !v.Exact {
		t.Errorf("view: tier %s exact %v note %q", v.Tier, v.Exact, v.Note)
	}

	// An edit not built yet: B is parsed, its answer syntactic, and the view says why.
	edited := srcB + "// edited\n"
	writeFile(t, root, "m/src/B.java", edited)
	if r := usages("A.run()"); r.Complete {
		t.Errorf("an edited, unbuilt file still counts as exact: %+v", r.Coverage)
	}
	v, _ = s.Graph(ctx, root)
	if v.Tier != "mixed" || !strings.Contains(v.Note, "since its last build") || !strings.Contains(v.Note, "m/src/B.java") {
		t.Errorf("view after the edit: tier %s note %q", v.Tier, v.Note)
	}
	if st, _ := s.Status(ctx, root); st.Extracted != 1 {
		t.Errorf("%d files parsed after the edit, want 1 (B)", st.Extracted)
	}

	// The next build's report: exact again.
	writeReport(t, report, map[string]string{"src/A.java": srcA, "src/B.java": edited})
	if r := usages("A.run()"); !r.Complete || len(r.Rows) != 1 {
		t.Errorf("after the rebuild: complete %v rows %+v", r.Complete, r.Rows)
	}

	// A failed compile removes the report: the facts that fit stay.
	if err := os.Remove(report); err != nil {
		t.Fatal(err)
	}
	if r := usages("A.run()"); !r.Complete {
		t.Errorf("a removed report dropped facts that still fit: %+v", r.Coverage)
	}
	s.Close()

	// A later daemon: the facts persist, and the report it was not told of again is still read.
	// A report that no longer covers A (never parsed: its facts were exact): A is parsed now.
	writeReport(t, report, map[string]string{"src/B.java": edited})
	src.listed = false
	s = newService(t, state, src, nil)
	r = usages("A.run()")
	if r.Complete || len(r.Targets) == 0 {
		t.Errorf("a report that no longer covers A left A's facts, or A is gone: complete %v targets %d", r.Complete, len(r.Targets))
	}
	if st, _ := s.Status(ctx, root); st.Extracted != 1 {
		t.Errorf("%d files parsed by the later daemon, want 1 (A, whose facts went)", st.Extracted)
	}
}

// A workspace becomes graph-active by a question (Graph; Answer, as jk code and the MCP tools
// ask; Settled, as a refactoring asks), or by Activate (an MCP session's first call), and not by
// a build's Background or a status: Background on a workspace that is not does nothing (no index, no fact
// report read); once it is, Background refreshes it.
func TestOnlyAGraphActiveWorkspaceIsRefreshedAfterABuild(t *testing.T) {
	for _, how := range []string{"question", "answer", "refactor", "activate"} {
		t.Run(how, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			writeFile(t, root, "m/src/A.java", srcA)
			writeFile(t, root, "m/src/B.java", srcB)
			report := filepath.Join(root, "target", "m", "compile-graph.jsonl")
			writeReport(t, report, map[string]string{"src/A.java": srcA, "src/B.java": srcB})
			reads := 0
			src := &reportSource{root: root, report: report, listed: true, reads: &reads}
			s := newService(t, state, src, nil)
			ctx := context.Background()
			if _, ran, err := s.Background(ctx, root); err != nil || ran {
				t.Fatalf("background before any question: ran %v, %v", ran, err)
			}
			if st, _ := s.Status(ctx, root); st.Indexed || st.Active || reads != 0 {
				t.Fatalf("a build indexed a workspace nobody asked about: %+v, %d reads", st, reads)
			}
			if s.Active(root) {
				t.Fatal("a status made the workspace active")
			}
			switch how {
			case "question":
				if _, err := s.Graph(ctx, root); err != nil {
					t.Fatal(err)
				}
			case "answer":
				if _, err := s.Answer(ctx, root); err != nil {
					t.Fatal(err)
				}
			case "refactor":
				if _, err := s.Settled(ctx, root); err != nil {
					t.Fatal(err)
				}
			case "activate":
				if err := s.Activate(ctx, root); err != nil {
					t.Fatal(err)
				}
			}
			if !s.Active(root) {
				t.Fatalf("%s did not make the workspace active", how)
			}
			if _, ran, err := s.Background(ctx, root); err != nil || !ran {
				t.Fatalf("background on an active workspace: ran %v, %v", ran, err)
			}
			if st, _ := s.Status(ctx, root); !st.Active || st.ActiveUntil.Sub(st.LastActive) != DefaultActiveWindow || reads == 0 {
				t.Errorf("status after %s: %+v, %d reads", how, st, reads)
			}
		})
	}
}

// A graph unused for the window is deleted at the next expiry, as is one whose root is gone,
// while all three are loaded in the one service (one jkd has one): their mapped snapshots,
// deltas and frozen linkers do not keep their state, nor the deleted root (Windows); an active
// one stays.
func TestExpireDeletesUnusedAndOrphanedGraphs(t *testing.T) {
	ctx := context.Background()
	state := t.TempDir()
	now := time.Now()
	clock := func() time.Time { return now }
	srcs := rootSources{}
	var roots []string
	for _, name := range []string{"used", "unused", "gone"} {
		root := filepath.Join(t.TempDir(), name)
		writeFile(t, root, "m/src/A.java", srcA)
		report := filepath.Join(root, "target", "m", "compile-graph.jsonl")
		writeReport(t, report, map[string]string{"src/A.java": srcA})
		srcs[root] = &reportSource{root: root, report: report, listed: true}
		roots = append(roots, root)
	}
	s := New(Config{StateDir: state, Now: clock, SweepEvery: -1}, srcs)
	t.Cleanup(func() { s.Close() })
	for _, root := range roots {
		if _, err := s.Graph(ctx, root); err != nil {
			t.Fatal(err)
		}
		waitWritten(t, s, root)
	}
	// 15 days later: "used" was asked about yesterday, "unused" 15 days ago, "gone" was deleted.
	now = now.Add(15 * 24 * time.Hour)
	mustActivate(t, s, roots[0])
	if err := os.RemoveAll(roots[2]); err != nil {
		t.Fatalf("a root whose graph is loaded: %v", err)
	}
	if s.Active(roots[1]) {
		t.Fatal("a graph unused for 15 days is still active")
	}
	rep, err := s.Expire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Unused != 1 || rep.Gone != 1 || rep.Bytes == 0 {
		t.Errorf("expiry: %+v, want one unused and one gone", rep)
	}
	for i, root := range roots {
		_, err := os.Stat(s.stateDirOf(root))
		if kept := err == nil; kept != (i == 0) {
			t.Errorf("%s: state kept %v", filepath.Base(root), kept)
		}
	}
	if !s.Active(roots[0]) {
		t.Error("the used graph is no longer active")
	}
	// A question about the unused one indexes it again.
	if _, err := s.Graph(ctx, roots[1]); err != nil {
		t.Fatalf("a question after expiry: %v", err)
	}
	if !s.Active(roots[1]) {
		t.Error("a question after expiry did not make the graph active again")
	}
}

// rootSources is a Source over several workspaces, by root.
type rootSources map[string]*reportSource

func (r rootSources) Workspace(ctx context.Context, dir string) (Workspace, error) {
	for root, src := range r {
		if dir == root || strings.HasPrefix(dir, root+string(filepath.Separator)) {
			return src.Workspace(ctx, dir)
		}
	}
	return Workspace{}, fmt.Errorf("%s: no workspace", dir)
}

// Expire judges each state directory by its mark and its root: a root gone deletes the graph, one
// it cannot stat for another reason keeps an active graph (with a log line) and never deletes it
// for that, an unused graph goes whatever its root, and a state directory with a file held open
// (Windows refuses to delete it) keeps its marks so that the next pass, once the file is closed,
// finishes it.
func TestExpireJudgesEachRoot(t *testing.T) {
	now := time.Now()
	day := 24 * time.Hour
	cases := []struct {
		name string
		// root is the root the mark names, under a fresh directory (it is made unless gone).
		root     func(t *testing.T, dir string) string
		age      time.Duration // since the last activation
		held     bool          // a file of the state is open during the first pass
		first    expirePass
		kept     bool       // the state survives the first pass
		logged   string     // a line the first pass logs
		second   expirePass // a second pass, after the held file is closed
		keptLast bool
	}{
		{name: "active, root there", root: madeRoot, age: day, kept: true, keptLast: true},
		{name: "active, root gone", root: goneRoot, age: day, first: expirePass{gone: 1}},
		{name: "unused, root there", root: madeRoot, age: 15 * day, first: expirePass{unused: 1}},
		{name: "unused, root gone", root: goneRoot, age: 15 * day, first: expirePass{gone: 1}},
		{name: "active, root unreadable", root: badRoot, age: day, kept: true, keptLast: true,
			logged: "cannot tell whether a root is gone"},
		{name: "unused, root unreadable", root: badRoot, age: 15 * day, first: expirePass{unused: 1}},
		{name: "root gone, a state file held", root: goneRoot, age: day, held: true,
			first: heldPass(expirePass{gone: 1}), kept: runtime.GOOS == "windows",
			logged: heldLog(), second: heldPass2(expirePass{gone: 1})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state := t.TempDir()
			var log strings.Builder
			var mu sync.Mutex
			s := New(Config{StateDir: state, Now: func() time.Time { return now }, SweepEvery: -1,
				Logger: slog.New(slog.NewTextHandler(lockedWriter{&mu, &log}, nil))}, rootSources{})
			t.Cleanup(func() { s.Close() })
			root := tc.root(t, t.TempDir())
			dir := s.stateDirOf(root)
			for name, body := range map[string]string{activeFile: root + "\n", "table.json": "{}", "snapshot-1.bin": "snap", "linker-1.frozen": "frozen"} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			at := now.Add(-tc.age)
			if err := os.Chtimes(filepath.Join(dir, activeFile), at, at); err != nil {
				t.Fatal(err)
			}
			var held *os.File
			if tc.held {
				f, err := os.Open(filepath.Join(dir, "snapshot-1.bin")) // shares no delete on Windows
				if err != nil {
					t.Fatal(err)
				}
				held = f
				t.Cleanup(func() { held.Close() })
			}
			check := func(when string, want expirePass, kept bool) {
				t.Helper()
				rep, err := s.Expire(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				if rep.Unused != want.unused || rep.Gone != want.gone {
					t.Errorf("%s pass: %+v, want %+v", when, rep, want)
				}
				if _, err := os.Stat(dir); (err == nil) != kept {
					t.Errorf("%s pass: state kept %v, want %v (%v)", when, err == nil, kept, err)
				}
				if kept && !isStateDir(dir) {
					t.Errorf("%s pass: the state kept lost its marks; no later pass would take it", when)
				}
			}
			check("first", tc.first, tc.kept)
			mu.Lock()
			got := log.String()
			mu.Unlock()
			if tc.logged != "" && !strings.Contains(got, tc.logged) {
				t.Errorf("the first pass did not log %q:\n%s", tc.logged, got)
			}
			if held != nil {
				held.Close()
			}
			check("second", tc.second, tc.keptLast)
		})
	}
}

// expirePass is what one Expire deleted.
type expirePass struct{ unused, gone int }

// heldPass is the first pass over a state with a file held open: Windows cannot delete it, so
// nothing is; elsewhere an open file is no obstacle.
func heldPass(p expirePass) expirePass {
	if runtime.GOOS == "windows" {
		return expirePass{}
	}
	return p
}

// heldPass2 is the second pass, after the file is closed: it deletes on Windows what the first
// could not; elsewhere the first already did.
func heldPass2(p expirePass) expirePass {
	if runtime.GOOS == "windows" {
		return p
	}
	return expirePass{}
}

func heldLog() string {
	if runtime.GOOS == "windows" {
		return "could not be deleted; tried again at the next pass"
	}
	return ""
}

func madeRoot(t *testing.T, dir string) string {
	root := filepath.Join(dir, "ws")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

func goneRoot(_ *testing.T, dir string) string { return filepath.Join(dir, "ws") }

// badRoot is a root no stat answers with not-exist: a name the file system refuses.
func badRoot(_ *testing.T, dir string) string { return filepath.Join(dir, "ws\x00") }

type lockedWriter struct {
	mu *sync.Mutex
	b  *strings.Builder
}

func (w lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

// mustActivate marks root graph-active, as an agent's MCP session's first call does.
func mustActivate(t *testing.T, s *Service, root string) {
	t.Helper()
	if err := s.Activate(context.Background(), root); err != nil {
		t.Fatal(err)
	}
}

// streamLines hashes and hands over lines longer than its buffer, holds back surrounding white
// space, skips empty lines, and materialises only the lines asked for.
func TestStreamLines(t *testing.T) {
	long := `{"unit":"x","symbols":[` + strings.Repeat(`"a",`, 100_000) + `"b"]}`
	body := "  first \r\n\n" + long + "\nlast"
	open := func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(body)), nil }
	var got []string
	err := streamLines(open, func(i int) bool { return i != 0 }, func(i int, head []byte, sum [32]byte, full []byte) error {
		want := []string{"first", long, "last"}[i]
		if sha256.Sum256([]byte(want)) != sum {
			t.Errorf("line %d: digest of another text", i)
		}
		if i == 0 && full != nil || i > 0 && string(full) != want {
			t.Errorf("line %d: whole %d bytes", i, len(full))
		}
		if len(head) > headMax || !strings.HasPrefix(want, string(head)) {
			t.Errorf("line %d: head %q", i, head[:min(len(head), 20)])
		}
		got = append(got, string(head[:min(len(head), 5)]))
		return nil
	})
	if err != nil || strings.Join(got, "|") != `first|{"uni|last` {
		t.Errorf("lines %q, err %v", got, err)
	}
}

// A note quotes a checker's first problem by its first line, at most 200 bytes: a type
// checker's chain of reasons is not the note's to repeat.
func TestDiagHead(t *testing.T) {
	long := strings.Repeat("é", 150)
	for _, tc := range []struct{ in, want string }{
		{"web/a.ts: Cannot find module './X.vue'.", "web/a.ts: Cannot find module './X.vue'."},
		{"web/eslint.config.js: Argument of type 'A' is not assignable.\n  Type 'B' is not assignable to type 'C'.\n    Types of property 'rules' are incompatible.", "web/eslint.config.js: Argument of type 'A' is not assignable."},
		{"  \n", ""},
		{long, strings.Repeat("é", 100) + "…"},
	} {
		if got := diagHead(tc.in); got != tc.want {
			t.Errorf("diagHead(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
