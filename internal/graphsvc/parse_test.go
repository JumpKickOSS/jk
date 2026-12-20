package graphsvc

import (
	"context"
	"fmt"
	"maps"
	"os"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/protocol"
)

// compiledOnlySource is fakeSource with a pack whose members compile sources no extractor reads.
type compiledOnlySource struct{ *fakeSource }

func (c compiledOnlySource) Workspace(ctx context.Context, dir string) (Workspace, error) {
	w, err := c.fakeSource.Workspace(ctx, dir)
	w.Unextracted = map[string]protocol.UnextractedSources{"jvm": {Suffixes: []string{".kt", ".scala"}}}
	return w, err
}

// The test binary is its own parse helper when JKD_GRAPHSVC_PARSE_HELPER is set: one that kills
// itself after JKD_GRAPHSVC_PARSE_KILL_AFTER stores (each blob, each key) when that is set, and
// stores nothing until the file JKD_GRAPHSVC_PARSE_HOLD names exists when that is.
func TestMain(m *testing.M) {
	if os.Getenv("JKD_GRAPHSVC_PARSE_HELPER") == "1" {
		helperHooks()
		if err := ServeParse(os.Stdin, os.Stdout, nil); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// helperHooks installs the stores' hooks the environment asks the test helper for.
func helperHooks() {
	var steps atomic.Int64
	after, err := strconv.Atoi(os.Getenv("JKD_GRAPHSVC_PARSE_KILL_AFTER"))
	killAt := func() {
		if err == nil && steps.Load() >= int64(after) {
			if p, err := os.FindProcess(os.Getpid()); err == nil {
				p.Kill()
			}
			select {}
		}
	}
	hold := os.Getenv("JKD_GRAPHSVC_PARSE_HOLD")
	testHookStoreWait = func() {
		for hold != "" {
			if _, err := os.Stat(hold); err == nil {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		killAt()
	}
	testHookStored = func() {
		steps.Add(1)
		killAt()
	}
}

// A bulk read's files are parsed by the helper process: this process parses none of them,
// reads every one from what the helper reported, and links the same graph as a process that
// parsed them itself. A helper that fails leaves the files to this process.
func TestParseHelper(t *testing.T) {
	t.Setenv("JKD_GRAPHSVC_PARSE_HELPER", "1")
	files := deltaTree(400)
	files["conf/app.yml"] = "port: 8080\n"
	// fragments counts conf/app.yml twice: the env and config scanner reads it, and the outline.
	fragments := int64(len(files) + 1)
	for _, withStore := range []bool{false, true} {
		t.Run(fmt.Sprintf("store=%v", withStore), func(t *testing.T) {
			root := t.TempDir()
			writeTree(t, root, files)
			var store *cas.Store
			if withStore {
				var err error
				if store, err = cas.Open(t.TempDir()); err != nil {
					t.Fatal(err)
				}
			}
			want := mustGraph(t, newService(t, t.TempDir(), &fakeSource{root: root}, nil), root).Graph
			s := New(Config{StateDir: t.TempDir(), Store: store, ParseCommand: []string{os.Args[0]}}, &fakeSource{root: root})
			t.Cleanup(func() { s.Close() })
			v := mustGraph(t, s, root)
			st := mustStatus(t, s, root)
			if st.Extracted != 0 || st.CacheHits != fragments || st.Files != len(files) {
				t.Errorf("with the helper: %d parsed here, %d from the cache, %d files (want 0, %d, %d)", st.Extracted, st.CacheHits, st.Files, fragments, len(files))
			}
			if !sameContents(v.Graph, want) {
				t.Fatal("the graph linked from the helper's fragments differs")
			}
		})
	}
	// A workspace whose packs compile sources no syntactic tier reads: the helper registers the
	// same compiled-only extractor, so it parses (was refused: "another set of extractors").
	t.Run("compiled-only sources", func(t *testing.T) {
		root := t.TempDir()
		withKt := maps.Clone(files)
		for i := range 300 {
			withKt[fmt.Sprintf("k/K%d.kt", i)] = fmt.Sprintf("package k\nfun f%d() = %d\n", i, i)
		}
		writeTree(t, root, withKt)
		want := mustGraph(t, newService(t, t.TempDir(), compiledOnlySource{&fakeSource{root: root}}, nil), root).Graph
		s := New(Config{StateDir: t.TempDir(), ParseCommand: []string{os.Args[0]}}, compiledOnlySource{&fakeSource{root: root}})
		t.Cleanup(func() { s.Close() })
		v := mustGraph(t, s, root)
		if st := mustStatus(t, s, root); st.Extracted != 0 || st.Files != len(withKt) {
			t.Errorf("with the helper: %d parsed here, %d files (want 0, %d)", st.Extracted, st.Files, len(withKt))
		}
		if !sameContents(v.Graph, want) {
			t.Fatal("the graph linked from the helper's fragments differs")
		}
	})
	t.Run("failing helper", func(t *testing.T) {
		root := t.TempDir()
		writeTree(t, root, files)
		want := mustGraph(t, newService(t, t.TempDir(), &fakeSource{root: root}, nil), root).Graph
		s := New(Config{StateDir: t.TempDir(), ParseCommand: []string{os.Args[0], "-test.run=^$"}}, &fakeSource{root: root})
		t.Setenv("JKD_GRAPHSVC_PARSE_HELPER", "0") // the binary runs no test and exits at once
		t.Cleanup(func() { s.Close() })
		v := mustGraph(t, s, root)
		if st := mustStatus(t, s, root); st.Extracted != fragments {
			t.Errorf("after a failed helper this process parsed %d fragments, want %d", st.Extracted, fragments)
		}
		if !sameContents(v.Graph, want) {
			t.Fatal("the graph after a failed helper differs")
		}
	})
}
