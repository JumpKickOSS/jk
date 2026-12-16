package graphsvc

import (
	"os"
	"path/filepath"
	"testing"

	"jumpkick.build/jk/internal/osfile"
)

// Declared reads the committed state without the service, from a directory in the workspace: the
// snapshot's declarations, then the delta's over it; a name only used, a state that is not there
// and a damaged snapshot are told apart from a declaration.
func TestDeclared(t *testing.T) {
	root, state := osfile.RealPath(t.TempDir()), t.TempDir() // jkd's roots have their links resolved
	writeTree(t, root, deltaTree(10))
	s := newService(t, state, &fakeSource{root: root}, nil)
	mustGraph(t, s, root)
	waitWritten(t, s, root)
	names := []string{"F3", "G", "H", "f3"}
	for _, tc := range []struct {
		name string
		edit func()
		want map[string]bool
	}{
		{"snapshot", func() {}, map[string]bool{"F3": true}},
		{"delta over it", func() {
			writeFile(t, root, "p3/f0003.go", "package p3\n\nfunc F3() {\n\tH()\n}\n\nfunc H() {}\n")
			mustGraph(t, s, root)
			waitWritten(t, s, root)
			if readTable(t, s, root).Delta == "" {
				t.Fatal("no delta written")
			}
		}, map[string]bool{"F3": true, "H": true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.edit()
			got, ok := Declared(state, "", filepath.Join(root, "p3"), names)
			if !ok || len(got) != len(tc.want) {
				t.Fatalf("Declared: %v %v, want %v", got, ok, tc.want)
			}
			for n := range tc.want {
				if !got[n] {
					t.Errorf("%s not declared: %v", n, got)
				}
			}
		})
	}
	if got, ok := Declared(state, "other", root, names); ok {
		t.Errorf("another key's state: %v", got)
	}
	if got, ok := Declared(state, "", t.TempDir(), names); ok {
		t.Errorf("a workspace never indexed: %v", got)
	}
	snap := filepath.Join(StateDirOf(state, "", root), readTable(t, s, root).Snapshot)
	// A new file in its place: the service's mapping keeps the old one.
	if err := os.Remove(snap); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(snap, []byte("not a snapshot"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, ok := Declared(state, "", root, names); ok {
		t.Errorf("a damaged snapshot: %v", got)
	}
}
