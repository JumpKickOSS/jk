package graphsvc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
)

// A pass whose fragment (a whole package's) was laid in for only some of its files leaves nothing
// for a later pass to take as already applied: when the same fragment comes again, every file it
// covers gets its facts from it. A file misses its part when it was written after the refresh the
// pass runs for and before the pack read it (a rename's edits, one file after the other), or when
// its facts went and came back around a pass that did not land.
func TestPartlyAppliedFragmentIsReadAgain(t *testing.T) {
	const (
		aNew = "package m\n\nfunc Hi() string { return Earth() }\n"
		bNew = "package m\n\nfunc Earth() string { return \"earth\" }\n"
	)
	type rig struct {
		root string
		src  *fakeSource
		s    *Service
	}
	settle := func(t *testing.T, r rig) View {
		t.Helper()
		v, err := r.s.Settled(context.Background(), r.root)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	// pass runs a pass for a.go's edit, calls meanwhile before the pack reads the files, and waits
	// until the pass has landed; during writes p meanwhile.
	pass := func(t *testing.T, r rig, meanwhile func()) {
		t.Helper()
		gate := make(chan struct{})
		r.src.set(func(f *fakeSource) { f.gate = gate })
		n := r.src.callCount()
		writeFile(t, r.root, "a.go", aNew)
		mustGraph(t, r.s, r.root)
		r.src.waitCallCount(t, n+1)
		meanwhile()
		st := wsOf(r.s, r.root)
		st.mu.Lock()
		idle := st.idle
		st.mu.Unlock()
		r.src.set(func(f *fakeSource) { f.gate = nil })
		close(gate)
		<-idle
		if st.mu.Lock(); st.members["."].Behind {
			if v := st.view(); v.Exact || len(v.Pending) != 1 {
				t.Errorf("a pass left a file out: exact %v, pending %v", v.Exact, v.Pending)
			}
		}
		st.mu.Unlock()
	}
	during := func(t *testing.T, r rig, p, body string) {
		t.Helper()
		pass(t, r, func() { writeFile(t, r.root, p, body) })
	}
	// absent is a pass whose pack finds no p, put back with body before anyone looks.
	absent := func(t *testing.T, r rig, p, body string) {
		t.Helper()
		pass(t, r, func() {
			if err := os.Remove(filepath.Join(r.root, p)); err != nil {
				t.Fatal(err)
			}
		})
		writeFile(t, r.root, p, body)
	}
	halfWritten := func(t *testing.T, r rig) { during(t, r, "b.go", bNew) }
	created := func(t *testing.T, r rig) {
		r.src.set(func(f *fakeSource) { f.also = []string{"c.go"} })
		during(t, r, "c.go", "package m\n\nfunc Mars() {}\n")
	}
	cases := []struct {
		name string
		do   func(t *testing.T, r rig)
		want []string
	}{
		{"a file written while the pass ran", halfWritten, []string{"Hi", "Earth"}},
		{"a file edited while the pass ran and put back before anyone looked", func(t *testing.T, r rig) {
			writeFile(t, r.root, "b.go", bNew) // the pass is for this edit too: no facts of it stand yet
			during(t, r, "b.go", "package m\n\nfunc Mars() {}\n")
			writeFile(t, r.root, "b.go", bNew)
		}, []string{"Hi", "Earth"}},
		{"a file gone while the pack read and put back as it was", func(t *testing.T, r rig) {
			absent(t, r, "b.go", fixture["b.go"])
		}, []string{"Hi", "World"}},
		{"a new file gone while the pack read and put back as it was", func(t *testing.T, r rig) {
			writeFile(t, r.root, "c.go", "package m\n\nfunc Mars() {}\n")
			absent(t, r, "c.go", "package m\n\nfunc Mars() {}\n")
		}, []string{"Hi", "World", "Mars"}},
		{"a file created while the pass ran, which the call did not name", created, []string{"Hi", "World", "Mars"}},
		{"and every file put back", func(t *testing.T, r rig) {
			halfWritten(t, r)
			writeFile(t, r.root, "a.go", fixture["a.go"])
			writeFile(t, r.root, "b.go", fixture["b.go"])
		}, []string{"Hello", "World"}},
		{"a file deleted and put back around a failed pass", func(t *testing.T, r rig) {
			r.src.set(func(f *fakeSource) { f.fail = errors.New("no toolchain") })
			if err := os.Remove(filepath.Join(r.root, "b.go")); err != nil {
				t.Fatal(err)
			}
			settle(t, r)
			r.src.set(func(f *fakeSource) { f.fail = nil })
			writeFile(t, r.root, "b.go", fixture["b.go"])
		}, []string{"Hello", "World"}},
	}
	for _, form := range []struct {
		name            string
		typed, byDigest bool
	}{{"typed", true, false}, {"wire", false, false}, {"by digest", false, true}} {
		for _, c := range cases {
			t.Run(form.name+"/"+c.name, func(t *testing.T) {
				r := rig{root: t.TempDir()}
				writeTree(t, r.root, fixture)
				r.src = &fakeSource{root: r.root, exact: true, whole: true, typed: form.typed, byDigest: form.byDigest}
				r.s = newService(t, t.TempDir(), r.src, nil)
				settle(t, r)
				c.do(t, r)
				v := settle(t, r)
				for _, name := range c.want {
					if d, ok := findDecl(t, v.Graph, name); !ok || d.Tier != graph.Exact {
						t.Errorf("%s: %+v (found %v); want its exact declaration", name, d, ok)
					}
				}
				if !v.Exact {
					t.Errorf("tier %s: %s", v.Tier, v.Note)
				}
			})
		}
	}
}

// TestUnansweredFileWrittenInTheFuture: a file the pack never answers for, written "in the future"
// (a clock set back, an archive), asks for one more pass at most, not one with every question.
func TestUnansweredFileWrittenInTheFuture(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, fixture)
	writeFile(t, root, "gen/odd.go", "package gen\n")
	src := &fakeSource{root: root, exact: true, silent: []string{"gen/odd.go", "odd.go"}}
	writeFile(t, root, "odd.go", "package m\n")
	later := time.Now().Add(48 * time.Hour)
	if err := os.Chtimes(filepath.Join(root, "odd.go"), later, later); err != nil {
		t.Fatal(err)
	}
	s := newService(t, t.TempDir(), src, nil)
	for range 4 {
		v, err := s.Settled(context.Background(), root)
		if err != nil {
			t.Fatal(err)
		}
		if !v.Exact {
			t.Errorf("not exact: %s", v.Note)
		}
	}
	if n := src.callCount(); n > 2 {
		t.Errorf("%d passes for four questions with nothing changed", n)
	}
}

// A fragment that also covers a file the walk leaves out (one the ignore files name) is held all
// the same: that file has no facts to lay in, so a pass does not read the fragment again for it.
// Once the ignore files name it no more it is the member's, and the fragment, unchanged through
// passes that did not read it again, is read for its facts.
func TestFragmentCoveringAnIgnoredFileIsHeld(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, fixture)
	src := &fakeSource{root: root, exact: true, whole: true, byDigest: true, also: []string{"scratch.tmp.go"}}
	s := newService(t, t.TempDir(), src, nil)
	for pass := range 3 {
		writeFile(t, root, "config.yml", fmt.Sprintf("server:\n  port: %d\n", 9000+pass)) // a pass, the sources as they were
		if _, err := s.Settled(context.Background(), root); err != nil {
			t.Fatal(err)
		}
		if n := src.callCount(); n != pass+1 || src.same != pass {
			t.Fatalf("after pass %d: %d calls, %d answered by digest; want %d and %d", pass+1, n, src.same, pass+1, pass)
		}
	}
	writeFile(t, root, ".gitignore", "gen/\nnode_modules/\n")
	v, err := s.Settled(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Hello", "World", "Scratch"} {
		if d, ok := findDecl(t, v.Graph, name); !ok || d.Tier != graph.Exact {
			t.Errorf("no longer ignored: %s: %+v (found %v); want its exact declaration", name, d, ok)
		}
	}
}
