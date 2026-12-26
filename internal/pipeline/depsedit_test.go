package pipeline

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// editingPack is a pack that adds a line per package to its member's manifest, reading it as deps/edit
// begins and calling meanwhile before it answers.
func editingPack(meanwhile func()) InProcessPack {
	host := &includingHost{d: protocol.Descriptor{Pack: "demo", Version: "1", Contract: protocol.ContractVersion, Depth: protocol.DepthIntercept, Resolution: "none",
		NativeFiles: []protocol.NativeFile{{Pattern: "a.demo", Role: "marker"}},
		Methods:     []string{"member/read", "deps/edit"}}}
	// Where jkd says the member is: it resolves the folder it was asked in (a short name on Windows).
	var dir atomic.Value
	host.read = func(p protocol.MemberReadParams) (r protocol.MemberReadResult) { dir.Store(p.Dir); return r }
	host.more = func(mux *rpc.Mux) {
		mux.Register("deps/edit", rpc.Typed(func(_ context.Context, p protocol.DepsEditParams) (r protocol.DepsEditResult, err error) {
			f := filepath.Join(dir.Load().(string), "jk.toml")
			b, err := os.ReadFile(f)
			meanwhile()
			r.Edits = []protocol.FileEdit{{File: f, Text: string(b) + "# " + p.Remove[0] + "\n"}}
			return r, err
		}))
	}
	return InProcessPack{Descriptor: host.d, New: func() InProcessHost { return host }}
}

func editingPipeline(t *testing.T, meanwhile func(manifest string)) (*Pipeline, string) {
	t.Helper()
	dir := t.TempDir()
	manifest := filepath.Join(dir, "jk.toml")
	writeFiles(t, dir, map[string]string{"jk.toml": "name = \"app\"\npack = \"demo\"\n", "a.demo": ""})
	p, err := New(Config{Home: t.TempDir(), HelperDir: t.TempDir(), InProcess: []InProcessPack{editingPack(func() { meanwhile(manifest) })}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close(context.Background()) })
	return p, manifest
}

// Edits of one workspace asked for at once (an agent's two calls in one turn) are each made of what the
// one before wrote: none is lost.
func TestConcurrentEditsKeepEachOther(t *testing.T) {
	p, manifest := editingPipeline(t, func(string) {})
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			r, err := p.DepsEdit(context.Background(), protocol.DepsEditParams{Dir: filepath.Dir(manifest), Remove: []string{fmt.Sprint("dep", i)}})
			if err != nil || len(r.Edits) != 1 {
				t.Errorf("edit %d: %+v, %v", i, r, err)
			}
		})
	}
	wg.Wait()
	b, _ := os.ReadFile(manifest)
	for i := range 8 {
		if !strings.Contains(string(b), fmt.Sprint("# dep", i, "\n")) {
			t.Errorf("dep%d's edit is lost:\n%s", i, b)
		}
	}
}

// A manifest another program wrote while the pack made its edit is left as that program wrote it.
func TestAnEditDoesNotWriteOverAnother(t *testing.T) {
	p, manifest := editingPipeline(t, func(f string) {
		b, _ := os.ReadFile(f)
		_ = os.WriteFile(f, append(b, "# theirs\n"...), 0o644)
	})
	r, err := p.DepsEdit(context.Background(), protocol.DepsEditParams{Dir: filepath.Dir(manifest), Remove: []string{"mine"}})
	if err == nil || !strings.Contains(err.Error(), "changed while it was being edited") || len(r.Edits) != 0 {
		t.Errorf("%+v, %v", r, err)
	}
	if b, _ := os.ReadFile(manifest); !strings.HasSuffix(string(b), "# theirs\n") {
		t.Errorf("the other program's change is gone:\n%s", b)
	}
}
