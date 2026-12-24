package graphsvc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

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
	// halfWritten runs a pass for a.go's edit alone whose answer also read b.go's, and waits
	// until it has landed.
	halfWritten := func(t *testing.T, r rig) {
		t.Helper()
		gate := make(chan struct{})
		r.src.set(func(f *fakeSource) { f.gate = gate })
		n := r.src.callCount()
		writeFile(t, r.root, "a.go", aNew)
		mustGraph(t, r.s, r.root)
		r.src.waitCallCount(t, n+1)
		writeFile(t, r.root, "b.go", bNew)
		st := wsOf(r.s, r.root)
		st.mu.Lock()
		idle := st.idle
		st.mu.Unlock()
		r.src.set(func(f *fakeSource) { f.gate = nil })
		close(gate)
		<-idle
	}
	cases := []struct {
		name string
		do   func(t *testing.T, r rig)
		want []string
	}{
		{"a file written while the pass ran", halfWritten, []string{"Hi", "Earth"}},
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
