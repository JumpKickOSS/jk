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

// An edit of several members, the last of which cannot be made, leaves every manifest as it was; one
// that is made is one edit to its lock job, which takes all of it back.
func TestAnEditOfSeveralMembersIsWholeOrNothing(t *testing.T) {
	before := map[string]string{"lib/jk.toml": "name = \"lib\"\npack = \"demo\"\n", "app/jk.toml": "name = \"app\"\npack = \"demo\" # kept\n"}
	for _, c := range []struct {
		name string
		fail func(ctx context.Context, cancel func(), app string) (protocol.DepsEditResult, error) // the second member's answer; nil: it is edited
		said string
	}{
		{"both edited", nil, ""},
		{"an error", func(context.Context, func(), string) (r protocol.DepsEditResult, _ error) {
			return r, fmt.Errorf("no such package")
		}, "no such package"},
		{"a diagnostic", func(context.Context, func(), string) (r protocol.DepsEditResult, _ error) {
			r.Diagnostics = []protocol.Diagnostic{{Severity: protocol.SeverityError, Code: "demo:edit", Message: "no table to write"}}
			return r, nil
		}, "no table to write"},
		{"a file that is not there", func(_ context.Context, _ func(), app string) (r protocol.DepsEditResult, _ error) {
			r.Edits = []protocol.FileEdit{{File: app, Text: "x"}}
			return r, os.Remove(app)
		}, "changed while it was being edited"},
		{"cancelled", func(ctx context.Context, cancel func(), _ string) (r protocol.DepsEditResult, _ error) {
			cancel()
			<-ctx.Done()
			return r, ctx.Err()
		}, "cancel"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			writeFiles(t, root, before)
			writeFiles(t, root, map[string]string{"jk.toml": "name = \"ws\"\n\n[workspace]\nmembers = [\"lib\", \"app\"]\n", "lib/a.demo": "", "app/a.demo": ""})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			host := &includingHost{d: protocol.Descriptor{Pack: "demo", Version: "1", Contract: protocol.ContractVersion, Depth: protocol.DepthIntercept, Resolution: "none",
				NativeFiles: []protocol.NativeFile{{Pattern: "a.demo", Role: "marker"}},
				Methods:     []string{"member/read", "deps/edit"}}}
			var dirs sync.Map // where jkd says each member is
			host.read = func(p protocol.MemberReadParams) (r protocol.MemberReadResult) {
				dirs.Store(filepath.Base(p.Dir), p.Dir)
				return r
			}
			host.more = func(mux *rpc.Mux) {
				mux.Register("deps/edit", rpc.Typed(func(rctx context.Context, p protocol.DepsEditParams) (r protocol.DepsEditResult, err error) {
					dir, _ := dirs.Load(filepath.Base(p.Member))
					f := filepath.Join(dir.(string), "jk.toml")
					if c.fail != nil && filepath.Base(p.Member) == "app" {
						if b, _ := os.ReadFile(filepath.Join(root, "lib", "jk.toml")); string(b) == before["lib/jk.toml"] {
							t.Error("lib is not edited yet: this proves nothing")
						}
						return c.fail(rctx, cancel, f)
					}
					b, err := os.ReadFile(f)
					r.Edits = []protocol.FileEdit{{File: f, Text: string(b) + "# " + p.Add[0].Package + "\n"}}
					r.Declared, r.Changed = []string{p.Add[0].Package + " 2"}, []string{p.Add[0].Package}
					return r, err
				}))
			}
			p, err := New(Config{Home: t.TempDir(), HelperDir: t.TempDir(), InProcess: []InProcessPack{{Descriptor: host.d, New: func() InProcessHost { return host }}}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { p.Close(context.Background()) })
			one := []protocol.DepChange{{Package: "one", Version: "2"}}
			r, err := p.DepsEdit(ctx, protocol.DepsEditParams{Dir: root, Update: true, Members: []protocol.MemberChange{{Member: "lib", Add: one}, {Member: "app", Add: one}}})
			said := fmt.Sprint(err)
			for _, d := range r.Diagnostics {
				said += d.Message
			}
			if !strings.Contains(said, c.said) {
				t.Errorf("said %q, want %q", said, c.said)
			}
			if c.fail == nil {
				if len(r.Edits) != 2 || len(r.Declared) != 1 || len(r.Changed) != 1 || len(r.Members) != 2 || r.Undo == "" {
					t.Fatalf("%+v", r)
				}
				p.settleEdits(root, []string{r.Undo}, false, func(protocol.JobEvent) {})
			} else if len(r.Edits) != 0 || r.Undo != "" {
				t.Errorf("answered as edited: %+v", r)
			}
			for f, want := range before {
				if c.name == "a file that is not there" && f == "app/jk.toml" {
					continue
				}
				if b, err := os.ReadFile(filepath.Join(root, f)); err != nil || string(b) != want {
					t.Errorf("%s: %q, %v; want it as before", f, b, err)
				}
			}
		})
	}
}

// A member a manifest lists before it exists is made: the root does not load until it is there.
func TestNewMakesAMemberTheRootAlreadyLists(t *testing.T) {
	root := t.TempDir()
	t.Setenv("JK_CEILING_DIRECTORIES", filepath.Dir(root))
	host := &includingHost{d: protocol.Descriptor{Pack: "demo", Version: "1", Contract: protocol.ContractVersion, Depth: protocol.DepthIntercept, Resolution: "none",
		Methods: []string{"member/read", "project/new"}}}
	host.more = func(mux *rpc.Mux) {
		mux.Register("project/new", rpc.Typed(func(_ context.Context, p protocol.NewProjectParams) (r protocol.NewProjectResult, err error) {
			return r, os.MkdirAll(p.Target, 0o755)
		}))
	}
	p, err := New(Config{Home: t.TempDir(), HelperDir: t.TempDir(), InProcess: []InProcessPack{{Descriptor: host.d, New: func() InProcessHost { return host }}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close(context.Background()) })
	for _, c := range []struct {
		name, members string
		made          bool
	}{
		{"listed", `["core", "app"]`, true},
		{"not listed", `["lib"]`, false}, // another member is missing: the manifest is to be mended
	} {
		manifest := "name = \"ws\"\n\n[workspace]\nmembers = " + c.members + "\n"
		writeFiles(t, root, map[string]string{"jk.toml": manifest})
		r, err := p.ProjectNew(context.Background(), protocol.NewProjectParams{Target: filepath.Join(root, "core")})
		if made := err == nil && r.Member == "core"; made != c.made {
			t.Errorf("%s: %+v, %v; want it made %v", c.name, r, err, c.made)
		}
		if b, _ := os.ReadFile(filepath.Join(root, "jk.toml")); string(b) != manifest {
			t.Errorf("%s: the manifest is now\n%s", c.name, b)
		}
		_ = os.Remove(filepath.Join(root, "core"))
	}
}

// A name jk update is given that no pack knows is an error naming it; one a pack knows, or that a
// pack did not say of, is not.
func TestUnknownPackages(t *testing.T) {
	got := unknownPackages([]string{"nosuch", "known", "partly"}, map[string]int{"nosuch": 2, "partly": 1}, 2)
	if len(got) != 1 || got[0].Severity != protocol.SeverityError || !strings.Contains(got[0].Message, "`nosuch`") {
		t.Errorf("%+v", got)
	}
	if got := unknownPackages([]string{"x"}, nil, 0); len(got) != 0 {
		t.Errorf("no pack was asked: %+v", got)
	}
}
