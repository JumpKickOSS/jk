package graphsvc

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
)

func TestReportLines(t *testing.T) {
	key := "sha256:" + strings.Repeat("ab", 32)
	blob := strings.Repeat("cd", 32)
	for _, c := range []struct {
		name string
		i    int
		es   []spooled
	}{
		{"nothing spooled", 7, nil},
		{"one fragment", 0, []spooled{{key, blob, 0, 12}}},
		{"two fragments", 2199, []spooled{{key, blob, 4096, 1}, {key, blob, 1 << 40, 0}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			line := formatReport(c.i, c.es)
			if !strings.HasSuffix(line, "\n") || strings.Count(line, "\n") != 1 {
				t.Fatalf("not one line: %q", line)
			}
			i, es, ok := parseReport(strings.TrimSuffix(line, "\n"))
			if !ok || i != c.i || !slices.Equal(es, c.es) {
				t.Errorf("%q read back as %d %v %v", line, i, es, ok)
			}
		})
	}
	for _, bad := range []string{
		"", "x", "-1", "3 " + key, "3 " + key + " " + blob + " 0",
		"3 nokey " + blob + " 0 1", "3 " + key + " notablob 0 1", "3 " + key + " " + blob + " -1 1", "3 " + key + " " + blob + " 0 x",
		// A line cut off part way, a bare key, a short digest, a size past any fragment, an end
		// past what an offset can name.
		"3 " + key + " " + blob[:20],
		"3 sha256: " + blob + " 0 1",
		"3 sha256:abcd " + blob + " 0 1",
		"3 " + key + " " + blob + " 0 " + strconv.Itoa(maxSpooled+1),
		"3 " + key + " " + blob + " 9223372036854775807 1",
		"3 " + key + " " + blob + " 0 99999999999999999999",
	} {
		if _, _, ok := parseReport(bad); ok {
			t.Errorf("%q read as a report", bad)
		}
	}
}

// helperTree is a tree a first index hands to the parse helper, and its fragment count
// (conf/app.yml makes two: the env and config scanner's, and its outline).
func helperTree() (map[string]string, int) {
	files := deltaTree(400)
	files["conf/app.yml"] = "port: 8080\n"
	return files, len(files) + 1
}

// freshGraph is the graph a service with no parse helper and an empty state links of root; the
// service is closed before it returns, its writes done.
func freshGraph(t *testing.T, root string) *graph.Graph {
	t.Helper()
	s := New(Config{StateDir: t.TempDir()}, &fakeSource{root: root})
	defer s.Close()
	return mustGraph(t, s, root).Graph
}

// settledGraph is the graph a service with no parse helper answers of root once its exact passes
// (src's) have landed.
func settledGraph(t *testing.T, state string, src Source, root string) *graph.Graph {
	t.Helper()
	s := New(Config{StateDir: state}, src)
	defer s.Close()
	v, err := s.Settled(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	return v.Graph
}

// releaseThenKill makes the test helper hold its stores until release is called, then die at
// its first store: every file is reported and none stored.
func releaseThenKill(t *testing.T) (release func()) {
	t.Helper()
	hold := filepath.Join(t.TempDir(), "release")
	t.Setenv("JKD_GRAPHSVC_PARSE_HOLD", hold)
	t.Setenv("JKD_GRAPHSVC_PARSE_KILL_AFTER", "0")
	return func() {
		if err := os.WriteFile(hold, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// setHook sets one of a service's test seams.
func setHook[F any](p interface{ Store(*F) }, f F) { p.Store(&f) }

// checkState holds the fragment cache and tables under a state directory to what any process
// may find there: every table names only blobs that are there and read back whole, and every
// key names a blob that is there (a key is written after its blob).
func checkState(t *testing.T, state string) {
	t.Helper()
	base := filepath.Join(state, "graph")
	blobs := dirBlobs{dir: filepath.Join(base, "blobs")}
	tables, _ := filepath.Glob(filepath.Join(base, "*", "table.json"))
	for _, p := range tables {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		var tb table
		if err := json.Unmarshal(b, &tb); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		for _, rec := range tb.Files {
			for _, r := range append(slices.Clip(rec.Syn), rec.Exact...) {
				if r.Blob == "" {
					continue
				}
				if _, err := decode(blobs, r.Blob); err != nil {
					t.Errorf("the table names blob %s of %s, which does not read back: %v", r.Blob, rec.Path, err)
				}
			}
		}
	}
	keys := keyIndex{dir: filepath.Join(base, "keys")}
	_ = filepath.WalkDir(keys.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(p, ".tmp") {
			return nil
		}
		rel, _ := filepath.Rel(keys.dir, p)
		blob, ok := keys.get("sha256:" + strings.ReplaceAll(filepath.ToSlash(rel), "/", ""))
		if !ok || !blobs.has(blob) {
			t.Errorf("key %s names blob %q, which is not there", rel, blob)
		}
		return nil
	})
}

// copyState copies what is under a state directory now, as a process started at this moment
// would find it: the workspaces' tables and snapshots first, then the keys, then the blobs, so
// whatever names a blob was written after it and is copied before it. Files that go meanwhile
// are skipped.
func copyState(t *testing.T, state string) string {
	t.Helper()
	dst := t.TempDir()
	base := filepath.Join(state, "graph")
	entries, _ := os.ReadDir(base)
	var dirs []string
	for _, e := range entries {
		if n := e.Name(); e.IsDir() && n != "keys" && n != "blobs" && n != "owned" {
			dirs = append(dirs, n)
		}
	}
	for _, d := range append(dirs, "keys", "blobs") {
		root := filepath.Join(base, d)
		_ = filepath.WalkDir(root, func(p string, de fs.DirEntry, err error) error {
			if err != nil || de.IsDir() {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			rel, _ := filepath.Rel(state, p)
			to := filepath.Join(dst, rel)
			if os.MkdirAll(filepath.Dir(to), 0o700) == nil {
				_ = os.WriteFile(to, b, 0o600)
			}
			return nil
		})
	}
	return dst
}

// reopened is the graph a new process (no parse helper) answers with from state.
func reopened(t *testing.T, state, root string) *graph.Graph {
	t.Helper()
	s := New(Config{StateDir: state}, &fakeSource{root: root})
	defer s.Close()
	return mustGraph(t, s, root).Graph
}

func countFiles(dir string) int {
	n := 0
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return nil
	})
	return n
}

// The answer of a first index does not wait for its fragments to be stored: with every store of
// the parse helper held back, the graph is answered, a fragment the linker reads back comes from
// the spool, and an edit is answered too; no table is written until the stores land, and then the
// state reloads as a fresh index of the edited tree.
func TestAnswerBeforeFragmentStores(t *testing.T) {
	t.Setenv("JKD_GRAPHSVC_PARSE_HELPER", "1")
	release := filepath.Join(t.TempDir(), "release")
	t.Setenv("JKD_GRAPHSVC_PARSE_HOLD", release)
	files, fragments := helperTree()
	root, state := t.TempDir(), t.TempDir()
	writeTree(t, root, files)
	want := freshGraph(t, root)
	s := New(Config{StateDir: state, ParseCommand: []string{os.Args[0]}}, &fakeSource{root: root})
	t.Cleanup(func() { s.Close() })

	v := mustGraph(t, s, root)
	if !sameContents(v.Graph, want) {
		t.Fatal("the graph linked from the spool differs from a fresh index")
	}
	if st := mustStatus(t, s, root); st.Extracted != 0 || st.CacheHits != int64(fragments) {
		t.Errorf("%d parsed here, %d from the helper (want 0, %d)", st.Extracted, st.CacheHits, fragments)
	}
	graphDir := filepath.Join(state, "graph")
	if n := countFiles(filepath.Join(graphDir, "keys")) + countFiles(filepath.Join(graphDir, "blobs")); n != 0 {
		t.Fatalf("%d keys and blobs stored while the stores are held", n)
	}
	w := wsOf(s, root)
	w.mu.Lock()
	blob := w.units[synUnit(w.reg.For("conf/app.yml")[0], "conf/app.yml")]
	w.mu.Unlock()
	if s.blobs.has(blob) {
		t.Fatal("a held blob is stored")
	}
	if _, err := s.decode(blob); err != nil {
		t.Fatalf("a held blob does not read back from the spool: %v", err)
	}

	writeFile(t, root, "p0/f0000.go", "package p0\n\n// F0 is edited.\nfunc F0() {\n\tEdited()\n}\n\nfunc Edited() {}\n")
	edited := freshGraph(t, root)
	if v := mustGraph(t, s, root); !sameContents(v.Graph, edited) {
		t.Fatal("the edit's answer differs from a fresh index of the edited tree")
	}
	if _, err := os.Stat(filepath.Join(s.stateDirOf(root), "table.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a table was written before the blobs it names: %v", err)
	}

	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitWritten(t, s, root)
	checkState(t, state)
	if spools, _ := filepath.Glob(filepath.Join(graphDir, "spool-*")); len(spools) != 0 {
		t.Errorf("spools left after the stores: %v", spools)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if !sameContents(reopened(t, state, root), edited) {
		t.Fatal("the state written after the stores reloads other than a fresh index")
	}
}

// Closing the service while the helper's stores wait ends the helper, stores what it left from
// the spool, and writes the table: the next process loads the index without parsing.
func TestCloseStoresWhatTheHelperLeft(t *testing.T) {
	t.Setenv("JKD_GRAPHSVC_PARSE_HELPER", "1")
	t.Setenv("JKD_GRAPHSVC_PARSE_HOLD", filepath.Join(t.TempDir(), "never"))
	files, _ := helperTree()
	root, state := t.TempDir(), t.TempDir()
	writeTree(t, root, files)
	want := freshGraph(t, root)
	s := New(Config{StateDir: state, ParseCommand: []string{os.Args[0]}}, &fakeSource{root: root})
	mustGraph(t, s, root)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.stateDirOf(root), "table.json")); err != nil {
		t.Fatalf("no table after Close: %v", err)
	}
	checkState(t, state)
	s2 := New(Config{StateDir: state}, &fakeSource{root: root})
	defer s2.Close()
	if !sameContents(mustGraph(t, s2, root).Graph, want) {
		t.Fatal("the state Close wrote reloads other than a fresh index")
	}
	if st := mustStatus(t, s2, root); st.Extracted != 0 {
		t.Errorf("the next process parsed %d fragments, want none", st.Extracted)
	}
}

// A crash at any point between the answer and the table: the helper is killed after n of its
// stores (each blob, each key) and the state directory copied at that moment, as this process
// dying with it would leave it, and once more when every fragment is stored, before the table is
// written. Every copy holds only tables and keys whose blobs are there, and loads as a fresh
// index; so does the state this process goes on to write.
func TestCrashBetweenAnswerAndStores(t *testing.T) {
	t.Setenv("JKD_GRAPHSVC_PARSE_HELPER", "1")
	files, fragments := helperTree()
	root := t.TempDir()
	writeTree(t, root, files)
	want := freshGraph(t, root)
	steps := 2 * fragments
	for _, n := range []int{0, 1, 2, 3, fragments, fragments + 1, steps - 1, steps} {
		t.Run(fmt.Sprintf("killed after %d of %d stores", n, steps), func(t *testing.T) {
			t.Setenv("JKD_GRAPHSVC_PARSE_KILL_AFTER", strconv.Itoa(n))
			state := t.TempDir()
			var mu sync.Mutex
			var copies []string
			at := func() {
				c := copyState(t, state)
				mu.Lock()
				copies = append(copies, c)
				mu.Unlock()
			}
			s := New(Config{StateDir: state, ParseCommand: []string{os.Args[0]}}, &fakeSource{root: root})
			setHook(&s.helperExited, at)
			setHook(&s.storesDone, at)
			if !sameContents(mustGraph(t, s, root).Graph, want) {
				t.Fatal("the answer differs from a fresh index")
			}
			waitWritten(t, s, root)
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			if len(copies) < 2 {
				t.Fatalf("%d copies, want one when the helper exited and one before the table", len(copies))
			}
			for i, c := range append(copies, state) {
				checkState(t, c)
				if !sameContents(reopened(t, c, root), want) {
					t.Errorf("copy %d of %d loads other than a fresh index", i+1, len(copies)+1)
				}
			}
		})
	}
}

// Fragments neither the helper nor this process could store are never named by a table: the
// state stays in memory, and the next question reads again the files whose blobs are missing and
// writes a table naming only blobs that are there. An exact pass that lands between the lost stores
// and that question reads those files again itself: what is lost again keeps the table from being
// written, and what this process read and stored is in the table, whole. Neither records a file as
// read without its facts: no later refresh would read it again.
func TestLostStoresAreParsedAgain(t *testing.T) {
	const none, lostAgain, readHere = "no pass", "a pass whose reading is lost again", "a pass that reads them here"
	for _, pass := range []string{none, lostAgain, readHere} {
		t.Run(pass, func(t *testing.T) {
			exact := pass != none
			t.Setenv("JKD_GRAPHSVC_PARSE_HELPER", "1")
			release := releaseThenKill(t)
			files, _ := helperTree()
			root, state := t.TempDir(), t.TempDir()
			writeTree(t, root, files)
			src := &fakeSource{root: root, exact: exact}
			want := settledGraph(t, t.TempDir(), src, root)
			gate := make(chan struct{})
			if exact {
				src.set(func(f *fakeSource) { f.gate = gate })
			}
			s := New(Config{StateDir: state, ParseCommand: []string{os.Args[0]}}, src)
			t.Cleanup(func() { s.Close() })
			setHook(&s.storeRestHook, func() error { return errors.New("no space left on device") })
			mustGraph(t, s, root)
			release()
			w := wsOf(s, root)
			allLost := func() {
				t.Helper()
				waitState(t, w, "the lost stores told", func() bool {
					w.mu.Lock()
					defer w.mu.Unlock()
					return len(w.parsers) == 0 && len(w.reread) == len(files) && w.inFlight.Load() == 0
				})
			}
			allLost()
			if exact {
				w.mu.Lock()
				if pass == readHere {
					s.cfg.ParseCommand = nil
				} else if err := os.Remove(os.Getenv("JKD_GRAPHSVC_PARSE_HOLD")); err != nil {
					t.Error(err) // the pass's helper reports every file before it is killed
				}
				w.mu.Unlock()
				close(gate)
				src.set(func(f *fakeSource) { f.gate = nil })
				waitState(t, w, "the exact pass's end", func() bool {
					w.mu.Lock()
					defer w.mu.Unlock()
					return !w.working && len(w.reread) == 0
				})
				if n := src.callCount(); n == 0 {
					t.Fatal("no exact pass ran between the lost stores and the next question")
				}
				if pass == lostAgain {
					release()
					allLost()
				}
			}
			if pass == readHere {
				waitWritten(t, s, root)
				next := New(Config{StateDir: copyState(t, state)}, src)
				defer next.Close()
				if v, err := next.Settled(t.Context(), root); err != nil || !sameContents(v.Graph, want) {
					t.Fatalf("the table the exact pass wrote reloads other than a fresh index (%v)", err)
				}
				if st := mustStatus(t, next, root); st.Extracted != 0 {
					t.Errorf("the next process parsed %d fragments the table should name", st.Extracted)
				}
			} else if _, err := os.Stat(filepath.Join(s.stateDirOf(root), "table.json")); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("a table was written over lost blobs: %v", err)
			}
			checkState(t, state)

			s.storeRestHook.Store(nil)
			t.Setenv("JKD_GRAPHSVC_PARSE_KILL_AFTER", "")
			t.Setenv("JKD_GRAPHSVC_PARSE_HOLD", "")
			if _, err := s.Settled(t.Context(), root); err != nil {
				t.Fatal(err)
			}
			waitWritten(t, s, root)
			checkState(t, state)
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			if !sameContents(settledGraph(t, state, src, root), want) {
				t.Fatal("the state written after lost stores reloads other than a fresh index")
			}
		})
	}
}

// This process dying while it stores what a killed helper left (storeRest): the state copied
// before each of its stores reloads as a fresh index, and holds only tables and keys whose blobs
// are there.
func TestCrashDuringStoreRest(t *testing.T) {
	t.Setenv("JKD_GRAPHSVC_PARSE_HELPER", "1")
	release := releaseThenKill(t)
	files, fragments := helperTree()
	root, state := t.TempDir(), t.TempDir()
	writeTree(t, root, files)
	want := freshGraph(t, root)
	s := New(Config{StateDir: state, ParseCommand: []string{os.Args[0]}}, &fakeSource{root: root})
	t.Cleanup(func() { s.Close() })
	var copies []string
	calls := 0
	at := map[int]bool{0: true, 1: true, fragments / 2: true, fragments - 1: true}
	setHook(&s.storeRestHook, func() error {
		if at[calls] {
			copies = append(copies, copyState(t, state))
		}
		calls++
		return nil
	})
	mustGraph(t, s, root)
	release()
	waitWritten(t, s, root)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if calls != fragments || len(copies) != len(at) {
		t.Fatalf("storeRest stored %d of %d fragments, %d copies (want every one, %d)", calls, fragments, len(copies), len(at))
	}
	for i, c := range append(copies, state) {
		checkState(t, c)
		if !sameContents(reopened(t, c, root), want) {
			t.Errorf("copy %d of %d loads other than a fresh index", i+1, len(copies)+1)
		}
	}
}

// A frozen linker's units name blobs; one of them gone (swept, or never stored) makes the next
// linker relink from the cache and read that file again, not thaw facts it cannot read back.
func TestThawWithABlobMissing(t *testing.T) {
	files, _ := helperTree()
	root, state := t.TempDir(), t.TempDir()
	writeTree(t, root, files)
	s := New(Config{StateDir: state}, &fakeSource{root: root})
	mustGraph(t, s, root)
	waitWritten(t, s, root)
	dir := s.stateDirOf(root)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	frozen, _ := filepath.Glob(filepath.Join(dir, "linker-*.units"))
	if len(frozen) != 1 {
		t.Fatalf("frozen linkers: %v, want one", frozen)
	}
	b, err := os.ReadFile(frozen[0])
	if err != nil {
		t.Fatal(err)
	}
	var units map[string]string
	if err := json.Unmarshal(b, &units); err != nil {
		t.Fatal(err)
	}
	blobs := dirBlobs{dir: filepath.Join(state, "graph", "blobs")}
	gone := ""
	for unit, blob := range units {
		if strings.HasPrefix(unit, "syn:") && strings.HasSuffix(unit, ":p0/f0007.go") {
			gone = blob
		}
	}
	if gone == "" || !blobs.has(gone) {
		t.Fatalf("no stored blob for p0/f0007.go among the frozen units (%d)", len(units))
	}
	if err := os.Remove(blobs.path(gone)); err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "p1/f0001.go", "package p1\n\n// F1 is edited.\nfunc F1() {}\n")
	want := freshGraph(t, root)
	s2 := New(Config{StateDir: state}, &fakeSource{root: root})
	defer s2.Close()
	if !sameContents(mustGraph(t, s2, root).Graph, want) {
		t.Fatal("the graph after an edit with a frozen unit's blob gone differs from a fresh index")
	}
	w := wsOf(s2, root)
	w.mu.Lock()
	thaws := w.thaws
	w.mu.Unlock()
	if thaws != 0 {
		t.Errorf("thawed %d linkers over a missing blob", thaws)
	}
	waitWritten(t, s2, root)
	if err := s2.Close(); err != nil {
		t.Fatal(err)
	}
	checkState(t, state)
}

// Sweep removes a spool no running helper owns once it is older than the grace.
func TestSweepRemovesLeftSpools(t *testing.T) {
	state := t.TempDir()
	s := New(Config{StateDir: state, SweepGrace: time.Minute, SweepEvery: -1}, &fakeSource{root: t.TempDir()})
	defer s.Close()
	base := filepath.Join(state, "graph")
	if err := os.MkdirAll(base, 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	live := s.spoolPath()
	s.spools = map[string]bool{live: true}
	cases := []struct {
		name    string
		path    string
		mod     time.Time
		removed bool
	}{
		{"left, old", filepath.Join(base, "spool-1-x-1.tmp"), old, true},
		{"left, young", filepath.Join(base, "spool-1-x-2.tmp"), time.Now(), false},
		{"a running helper's", live, old, false},
		{"not a spool", filepath.Join(base, "spooled.txt"), old, false},
	}
	for _, c := range cases {
		if err := os.WriteFile(c.path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(c.path, c.mod, c.mod); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		_, err := os.Stat(c.path)
		if gone := errors.Is(err, fs.ErrNotExist); gone != c.removed {
			t.Errorf("%s: removed %v, want %v", c.name, gone, c.removed)
		}
	}
}
