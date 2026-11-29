package graphsvc

import (
	"fmt"
	"os"
	"testing"

	"jumpkick.build/jk/internal/cas"
)

// The test binary is its own parse helper when JKD_GRAPHSVC_PARSE_HELPER is set.
func TestMain(m *testing.M) {
	if os.Getenv("JKD_GRAPHSVC_PARSE_HELPER") == "1" {
		if err := ServeParse(os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// A bulk read's files are parsed by the helper process into the fragment cache: this process
// parses none of them, reads every one from the cache, and links the same graph as a process
// that parsed them itself. A helper that fails leaves the files to this process.
func TestParseHelper(t *testing.T) {
	t.Setenv("JKD_GRAPHSVC_PARSE_HELPER", "1")
	files := deltaTree(400)
	files["conf/app.yml"] = "port: 8080\n"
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
			if st.Extracted != 0 || st.CacheHits != int64(st.Files) || st.Files != len(files) {
				t.Errorf("with the helper: %d parsed here, %d from the cache, %d files (want 0, all, %d)", st.Extracted, st.CacheHits, st.Files, len(files))
			}
			if !sameContents(v.Graph, want) {
				t.Fatal("the graph linked from the helper's fragments differs")
			}
		})
	}
	t.Run("failing helper", func(t *testing.T) {
		root := t.TempDir()
		writeTree(t, root, files)
		want := mustGraph(t, newService(t, t.TempDir(), &fakeSource{root: root}, nil), root).Graph
		s := New(Config{StateDir: t.TempDir(), ParseCommand: []string{os.Args[0], "-test.run=^$"}}, &fakeSource{root: root})
		t.Setenv("JKD_GRAPHSVC_PARSE_HELPER", "0") // the binary runs no test and exits at once
		t.Cleanup(func() { s.Close() })
		v := mustGraph(t, s, root)
		if st := mustStatus(t, s, root); st.Extracted != int64(len(files)) {
			t.Errorf("after a failed helper this process parsed %d files, want %d", st.Extracted, len(files))
		}
		if !sameContents(v.Graph, want) {
			t.Fatal("the graph after a failed helper differs")
		}
	})
}
