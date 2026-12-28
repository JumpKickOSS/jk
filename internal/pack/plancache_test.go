package pack

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/filesum"
	"jumpkick.build/jk/internal/fstamp"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// planCacheWS is a toy workspace whose pack declares decl for the plan cache, with its host's
// method calls logged.
func planCacheWS(t *testing.T, decl string, opts ...wsOpt) (*ws, string) {
	return planCacheWSIdle(t, decl, 0, opts...)
}

// planCacheWSIdle is planCacheWS with the toy host idling out after idleMs (set before the
// manager's reaper can read it).
func planCacheWSIdle(t *testing.T, decl string, idleMs int64, opts ...wsOpt) (*ws, string) {
	t.Helper()
	// Files the tests write are a moment old; let the cache keep what it read of them.
	defer filesum.SetRacyWindow(0)()
	calls := filepath.Join(t.TempDir(), "calls.log")
	env := []string{"JK_TOY_CALLS=" + calls}
	if decl != "" {
		env = append(env, "JK_TOY_PLANCACHE="+decl)
	}
	w := newWS(t, nil, append([]wsOpt{withEnv(env...)}, opts...)...)
	w.register("toy", idleMs)
	return w, calls
}

func hostCalls(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(path)
	return strings.Fields(string(b))
}

func (w *ws) planReq(req PlanRequest) *Plan {
	w.t.Helper()
	if req.Verb == "" {
		req.Verb = "build"
	}
	p, err := w.m.Plan(context.Background(), req)
	if err != nil {
		w.t.Fatal(err)
	}
	return p
}

// A no-op after the host idled out is planned from the cache, with test/collect answers replayed
// from it too: the host is not started again, and every action is a hit.
func TestPlanCacheNoHostAfterIdleOut(t *testing.T) {
	defer filesum.SetRacyWindow(0)()
	// Both set before the manager's reaper reads them (it runs from New on).
	w, calls := planCacheWSIdle(t, `{"files":[{"path":"jk.toml"},{"path":"jk-lock.toml","base":"workspace"}]}`, 200,
		func(_ *ws, c *Config) { c.HostIdle = 0 })
	lib := w.member("lib", "toy", `{"tests":"pass a\npass b"}`, map[string]string{"src/a.txt": "pub fn a\n", "jk.toml": "[toy]\n"})
	p := w.plan(lib)
	if p.Asked == 0 || p.Reused != 0 {
		t.Fatalf("first plan: asked %d reused %d", p.Asked, p.Reused)
	}
	if r := w.run(context.Background(), p); !r.Success {
		t.Fatalf("run: %+v", r.Nodes)
	}
	w.executed()
	starts := w.m.Status()[0].Starts
	waitUntil(t, "exit of the idle host", func() bool { return !w.m.Status()[0].Running })
	hostCalls(t, calls)

	p = w.plan(lib)
	if p.Asked != 0 || p.Reused == 0 {
		t.Fatalf("no-op plan: asked %d reused %d", p.Asked, p.Reused)
	}
	w.events = nil
	if r := w.run(context.Background(), p); !r.Success {
		t.Fatalf("run: %+v", r.Nodes)
	}
	if got := w.executed(); len(got) != 0 {
		t.Fatalf("a no-op ran %v", got)
	}
	if got := hostCalls(t, calls); len(got) != 0 {
		t.Fatalf("host calls on a no-op: %v", got)
	}
	if st := w.m.Status()[0]; st.Running || st.Starts != starts {
		t.Fatalf("the host was started for a no-op: %+v (starts before %d)", st, starts)
	}
	cases := 0
	for _, e := range w.events {
		if tr, ok := e.(*protocol.TestCase); ok && tr.Result.ReplayedFrom > 0 {
			cases++
		}
	}
	if cases != 2 {
		t.Fatalf("replayed test cases from the cached collect: %d, want 2", cases)
	}
}

// Every input a plan depends on invalidates it; edits it does not depend on leave it reused.
func TestPlanCacheInvalidation(t *testing.T) {
	type env struct {
		w    *ws
		lib  Member
		req  PlanRequest
		read string // the file the plan reads and reports
	}
	cases := []struct {
		name   string
		decl   string
		change func(t *testing.T, e *env)
		replan bool
		// want, when set, checks the plan after the change.
		want func(t *testing.T, p *Plan)
	}{
		{name: "nothing", decl: `{}`, change: func(*testing.T, *env) {}},
		{name: "a declared member file", decl: `{"files":[{"path":"jk.toml"}]}`, replan: true,
			change: func(_ *testing.T, e *env) { e.w.write("lib", "jk.toml", "[toy]\nx = 2\n") }},
		{name: "a declared member file appears", decl: `{"files":[{"path":"extra.toml"}]}`, replan: true,
			change: func(_ *testing.T, e *env) { e.w.write("lib", "extra.toml", "x\n") }},
		{name: "the lock at the root", decl: `{"files":[{"path":"jk-lock.toml","base":"workspace"}]}`, replan: true,
			change: func(_ *testing.T, e *env) { e.w.write(".", "jk-lock.toml", "# v2\n") }},
		{name: "an undeclared file", decl: `{"files":[{"path":"jk.toml"}]}`,
			change: func(_ *testing.T, e *env) { e.w.write("lib", "notes.txt", "x\n") }},
		{name: "the manifest tables in the request", decl: `{}`, replan: true,
			change: func(_ *testing.T, e *env) { e.req.Members[0].Tables = json.RawMessage(`{"toy":{"package":true}}`) }},
		{name: "a plan environment variable", decl: `{}`, replan: true,
			change: func(_ *testing.T, e *env) { e.req.Env = map[string]string{"TOY_FLAVOUR": "sour"} },
			want: func(t *testing.T, p *Plan) {
				if l := p.Actions["lib:toy:compile"].Label; !strings.Contains(l, "TOY_FLAVOUR=sour") {
					t.Fatalf("label %q", l)
				}
			}},
		{name: "a variable the plan does not read", decl: `{}`,
			change: func(_ *testing.T, e *env) { e.req.Env = map[string]string{"TOY_FLAVOUR": "sweet", "TERM": "dumb"} }},
		{name: "a reported read", decl: `{}`, replan: true,
			change: func(_ *testing.T, e *env) { _ = os.WriteFile(e.read, []byte("blue\n"), 0o644) },
			want: func(t *testing.T, p *Plan) {
				if l := p.Actions["lib:toy:compile"].Label; !strings.Contains(l, "blue") {
					t.Fatalf("label %q", l)
				}
			}},
		{name: "a new source file in a declared tree", decl: `{"trees":[{"path":"src"}]}`, replan: true,
			change: func(_ *testing.T, e *env) { e.w.write("lib", "src/deep/b.txt", "pub fn b\n") }},
		{name: "a source file listed by the plan", decl: `{"trees":[{"path":"src"}]}`, replan: true,
			change: func(_ *testing.T, e *env) { e.w.write("lib", "src/c.txt", "pub fn c\n") },
			want: func(t *testing.T, p *Plan) {
				if _, ok := p.Actions["lib:toy:file:c.txt"]; !ok {
					t.Fatalf("the new file is not planned: %v", slices.Sorted(maps.Keys(p.Actions)))
				}
			}},
		{name: "a source edit in a declared tree", decl: `{"trees":[{"path":"src"}]}`,
			change: func(_ *testing.T, e *env) { e.w.write("lib", "src/a.txt", "pub fn a2\n") }},
		{name: "a source file removed from a declared tree", decl: `{"trees":[{"path":"src"}]}`, replan: true,
			change: func(t *testing.T, e *env) {
				if err := os.Remove(filepath.Join(e.lib.Dir, "src", "a.txt")); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "a file added to a declared dir", decl: `{"dirs":[{"path":".hooks"}]}`, replan: true,
			change: func(_ *testing.T, e *env) { e.w.write("lib", ".hooks/after.sh", "echo after\n") }},
		{name: "a file in a declared dir edited", decl: `{"dirs":[{"path":".hooks"}]}`, replan: true,
			change: func(_ *testing.T, e *env) { e.w.write("lib", ".hooks/before.sh", "echo before, edited\n") }},
		{name: "a file removed from a declared dir", decl: `{"dirs":[{"path":".hooks"}]}`, replan: true,
			change: func(t *testing.T, e *env) {
				if err := os.Remove(filepath.Join(e.lib.Dir, ".hooks", "before.sh")); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "a file made executable in a declared dir", decl: `{"dirs":[{"path":".hooks"}]}`,
			change: func(t *testing.T, e *env) {
				if err := os.Chmod(filepath.Join(e.lib.Dir, ".hooks", "before.sh"), 0o755); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "a file below a declared dir's subdirectory", decl: `{"dirs":[{"path":".hooks"}]}`,
			change: func(_ *testing.T, e *env) { e.w.write("lib", ".hooks/old/new.sh", "echo\n") }},
		{name: "a declared dir appears", decl: `{"dirs":[{"path":".scripts"},{"path":".scripts","base":"workspace"}]}`, replan: true,
			change: func(_ *testing.T, e *env) { e.w.write("lib", ".scripts/after.sh", "echo\n") }},
		{name: "a declared dir at the root appears", decl: `{"dirs":[{"path":".scripts"},{"path":".scripts","base":"workspace"}]}`, replan: true,
			change: func(_ *testing.T, e *env) { e.w.write(".", ".scripts/after.sh", "echo\n") }},
		{name: "the pack's files", decl: `{}`, replan: true,
			change: func(_ *testing.T, e *env) {
				_ = os.WriteFile(filepath.Join(e.w.root, "packs", "toy", "lib.jar"), []byte("v2"), 0o644)
			}},
		{name: "the bound toolchain", decl: `{}`, replan: true,
			change: func(_ *testing.T, e *env) { e.req.Bind = fakeBind{"toolchain:toy:v2"} },
			want: func(t *testing.T, p *Plan) {
				if l := p.Actions["lib:toy:compile"].Label; !strings.Contains(l, "toolchain:toy:v2") {
					t.Fatalf("label %q", l)
				}
			}},
		{name: "the request's test selection", decl: `{}`, replan: true,
			change: func(_ *testing.T, e *env) {
				e.req.Request = &protocol.BuildRequest{Tests: &protocol.TestSelection{Cases: []string{"a"}}}
			}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer filesum.SetRacyWindow(0)()
			read := filepath.Join(t.TempDir(), "colour.txt")
			if err := os.WriteFile(read, []byte("red\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			w, calls := planCacheWS(t, c.decl, withEnv("JK_TOY_READS="+read, "JK_TOY_PLANENV=TOY_FLAVOUR"))
			w.write(".", "jk-lock.toml", "# v1\n")
			lib := w.member("lib", "toy", `{"listed":true,"toolchain":"toy"}`, map[string]string{"src/a.txt": "pub fn a\n", "src/b.txt": "pub fn b\n", "jk.toml": "[toy]\n",
				".hooks/before.sh": "echo before\n", ".hooks/old/keep.sh": "echo\n"})
			e := &env{w: w, lib: lib, read: read,
				req: PlanRequest{Members: []Member{lib}, Env: map[string]string{"TOY_FLAVOUR": "sweet"}, Bind: fakeBind{"toolchain:toy:v1"}}}
			clockPast(t, read)
			first := w.planReq(e.req)
			if first.Asked != 2 {
				t.Fatalf("first plan asked the host %d times, want 2", first.Asked)
			}
			again := w.planReq(e.req)
			if again.Asked != 0 || !reflect.DeepEqual(slices.Sorted(maps.Keys(again.Actions)), slices.Sorted(maps.Keys(first.Actions))) {
				t.Fatalf("an unchanged plan: asked %d, actions %v", again.Asked, slices.Sorted(maps.Keys(again.Actions)))
			}
			hostCalls(t, calls)
			e.req.Members = []Member{lib}
			fsClockPast(t, t.TempDir(), w.root, read)
			c.change(t, e)
			clockPast(t, read)
			p := w.planReq(e.req)
			if got := p.Asked > 0; got != c.replan {
				t.Fatalf("after the change the host was asked %d times (calls %v); want a new plan: %v", p.Asked, hostCalls(t, calls), c.replan)
			}
			if c.want != nil {
				c.want(t, p)
			}
			if c.replan {
				if p2 := w.planReq(e.req); p2.Asked != 0 {
					t.Fatalf("the new plan was not cached: asked %d", p2.Asked)
				}
			}
		})
	}
}

// clockPast waits until the clock reads later than path's last change, as it does for a file
// written any real time before a plan. With the racy window at 0 a reported read changed at or
// after the plan's start is "written during the plan" and its answer is not kept, rightly: equal
// clock readings cannot be ordered. On Windows time.Now and NTFS's file times both read the
// system's cached time, which moves in steps of 0.5 to 15.6 ms, so a write followed at once by a
// plan often reads the same instant as the plan's start (JK-P20K5: 80 of 150 runs of
// a_reported_read on a Windows 11 host kept no plan without this wait).
func clockPast(t *testing.T, path string) {
	t.Helper()
	st, _, err := fstamp.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(hungAfter); !time.Now().After(st.Changed()); {
		if time.Now().After(deadline) {
			t.Fatalf("the clock did not pass %s's change time %v: %s", path, st.Changed(), hung("tick of the clock"))
		}
		time.Sleep(time.Millisecond)
	}
}

// fsClockPast waits until a file written in probeDir is stamped later than the last change of any
// file or directory under roots, as a change made any real time after a plan is. With the racy
// window at 0 an entry the plan stamped is vouched for by its stamp alone, but a file system that
// stamps from a coarse clock (a kernel tick of 4 ms, Linux's before multigrain timestamps, a guest
// whose tick lags, NTFS through WSL's drvfs) gives a change in the same tick the same times: the
// setup's writes, the plans and the change here are 3 ms apart, so a source file removed from a
// declared tree can leave the tree's stamp as it was (JK-A18GG). The product's window is never
// below 50 ms (fstamp's probe), so it reads such an entry's listing or content instead.
func fsClockPast(t *testing.T, probeDir string, roots ...string) {
	t.Helper()
	var last time.Time
	for _, root := range roots {
		err := filepath.WalkDir(root, func(p string, _ fs.DirEntry, err error) error {
			if err == nil {
				var st fstamp.Stamp
				if st, _, err = fstamp.Stat(p); err == nil && st.Changed().After(last) {
					last = st.Changed()
				}
			}
			if errors.Is(err, fs.ErrNotExist) {
				return nil // gone while walked: nothing left to stamp
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	probe := filepath.Join(probeDir, "clock")
	for deadline := time.Now().Add(hungAfter); ; {
		if err := os.WriteFile(probe, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		st, _, err := fstamp.Stat(probe)
		if err != nil {
			t.Fatal(err)
		}
		if st.Changed().After(last) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the file system's clock did not pass %v: %s", last, hung("tick of the file system's clock"))
		}
		time.Sleep(time.Millisecond)
	}
}

type fakeBind struct{ token string }

func (f fakeBind) Bind(_ context.Context, _ *Host, member string, _ []protocol.ToolchainRequest) ([]protocol.BoundToolchain, error) {
	return []protocol.BoundToolchain{{Member: member, Toolchain: f.token, Home: "/opt/toy"}}, nil
}

// A pack that declares nothing is planned by its host every time; an answer that says it is
// uncacheable is not kept.
func TestPlanCacheOptOut(t *testing.T) {
	for _, c := range []struct {
		name, decl string
		env        []string
	}{
		{name: "no declaration"},
		{name: "uncacheable answer", decl: `{}`, env: []string{"JK_TOY_PLAN_UNCACHEABLE=read the network"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, _ := planCacheWS(t, c.decl, withEnv(c.env...))
			lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "x\n"})
			w.plan(lib)
			p := w.plan(lib)
			want := 2
			if c.decl != "" {
				want = 1 // member/read is still cached; the plan is not
			}
			if p.Asked != want {
				t.Fatalf("second plan asked the host %d times, want %d", p.Asked, want)
			}
		})
	}
}

// A reported read written while the pack planned, or too close before it to tell, is not trusted;
// one written before the plan by more than the racy window is. The window is set for each case:
// the default one is the file system's, and once a test in the process has probed it
// (fstamp.Probe) it is tens of milliseconds, which a loaded machine passes between the test's write
// and the plan (the case once relied on the default and failed so). A write during the plan is
// judged under the file system's window: its change time comes from a clock coarser than the
// one the request was timed by, and can read up to a tick before the request.
func TestPlanCacheRefusesAReadWrittenDuringThePlan(t *testing.T) {
	for _, c := range []struct {
		name    string
		window  time.Duration // racyWindow; -1: the file system's
		rewrite bool          // the plan writes the file again after reading it
		asked   int
	}{
		{"written during the plan", -1, true, 1},
		{"written just before, inside the window", time.Hour, false, 1},
		{"written before, past the window", 0, false, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			defer filesum.SetRacyWindow(c.window)()
			read := filepath.Join(t.TempDir(), "colour.txt")
			if err := os.WriteFile(read, []byte("red\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			env := []string{"JK_TOY_READS=" + read}
			if c.rewrite {
				env = append(env, "JK_TOY_READS_REWRITE=1")
			}
			w, _ := planCacheWS(t, `{}`, withEnv(env...))
			lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "x\n"})
			w.plan(lib)
			if p := w.plan(lib); p.Asked != c.asked {
				t.Fatalf("the second plan asked the host %d times, want %d", p.Asked, c.asked)
			}
		})
	}
}

// A racy directory stamp is checked by its listing: a file added in the same clock tick is seen.
func TestStampSetRacyTreeIsListed(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "src", "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	st := newStampSet(time.Now(), "")
	if !st.addTree(filepath.Join(root, "src")) {
		t.Fatal("tree not stamped")
	}
	if len(st.dirs) != 2 || !st.holds() {
		t.Fatalf("dirs %d holds %v", len(st.dirs), st.holds())
	}
	// Put the directory's times back after the add, as a same-tick write would leave them.
	d := filepath.Join(root, "src", "a")
	fi, _ := os.Stat(d)
	if err := os.WriteFile(filepath.Join(d, "new.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(d, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}
	if st.holds() {
		t.Fatal("a file added under a racy directory stamp was not seen")
	}
}

// A directory whose stamp moved holds while its entries are the same names of the same kinds: a
// file saved by a rename over it (sed -i, most editors) moves its directory's stamp and nothing a
// tree or listing answers. An entry added, removed or turned into a directory or a link does not.
func TestStampSetMovedDirectoryIsListed(t *testing.T) {
	defer filesum.SetRacyWindow(0)()
	for _, c := range []struct {
		name  string
		edit  func(t *testing.T, dir string)
		holds bool
	}{
		{"a file renamed over", func(t *testing.T, dir string) {
			tmp := filepath.Join(dir, ".A.java.swp")
			if err := os.WriteFile(tmp, []byte("class A { int x; }"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(tmp, filepath.Join(dir, "A.java")); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"only the times", func(t *testing.T, dir string) {}, true},
		{"a file added", func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "C.java"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"a file removed", func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, "B.java")); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"a file turned into a directory", func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, "B.java")); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(dir, "B.java"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"a file turned into a link", func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, "B.java")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("A.java", filepath.Join(dir, "B.java")); err != nil {
				t.Skip("no symbolic links here:", err)
			}
		}, false},
	} {
		for _, how := range []string{"tree", "listing"} {
			t.Run(c.name+"/"+how, func(t *testing.T) {
				root := t.TempDir()
				dir := filepath.Join(root, "src")
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				for _, f := range []string{"A.java", "B.java"} {
					if err := os.WriteFile(filepath.Join(dir, f), []byte("class X {}"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				old := time.Now().Add(-time.Hour)
				if err := os.Chtimes(dir, old, old); err != nil {
					t.Fatal(err)
				}
				st := newStampSet(time.Now(), "")
				if ok := map[string]func(string) bool{"tree": st.addTree, "listing": st.addListing}[how](dir); !ok {
					t.Fatal("not stamped")
				}
				c.edit(t, dir)
				moved := time.Now().Add(-30 * time.Minute) // the stamp moves whatever the clock's tick
				if err := os.Chtimes(dir, moved, moved); err != nil {
					t.Fatal(err)
				}
				// The check comes a second later: a directory's change time is the moment of the
				// edit, and Windows' clock reads the same tick for both, which leaves the stamp racy
				// (held, as it must be, but not renewed).
				st.now = func() time.Time { return time.Now().Add(time.Second) }
				ok, fresh := st.check()
				if ok != c.holds {
					t.Fatalf("holds %v, want %v (moved: %s)", ok, c.holds, st.moved())
				}
				if ok && (fresh == nil || fresh.dirs[dir].listing != st.dirs[dir].listing) {
					t.Fatal("the renewed set does not keep the listing for the next check")
				}
				if ok {
					if ok, again := fresh.check(); !ok || again != nil {
						t.Fatalf("the renewed set: holds %v, renewed again %v", ok, again != nil)
					}
				}
			})
		}
	}
}

// Every way a directory's entries stay the same while what an answer read moved: a moved stamp
// with an unchanged listing holds only where the declaration says the answer read names alone (a
// tree, a listing). A file whose content an answer read is stamped as a file and judged by its
// content (an edit renamed over it, an edit that kept its modification time); a dir's files are;
// a stamp tree's directories are judged by their stamps (git renames a ref into place); and a
// case-only rename changes the names.
func TestStampSetListingNeverHidesAChange(t *testing.T) {
	defer filesum.SetRacyWindow(0)()
	renameOver := func(t *testing.T, p, body string) {
		t.Helper()
		tmp := filepath.Join(filepath.Dir(p), ".tmp-save")
		if err := os.WriteFile(tmp, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, p); err != nil {
			t.Fatal(err)
		}
	}
	type stamp func(st *stampSet, dir string) bool
	tree := func(st *stampSet, dir string) bool { return st.addTree(dir) }
	treeAndFile := func(st *stampSet, dir string) bool {
		return st.addTree(dir) && st.addFile(filepath.Join(dir, "A.java"))
	}
	treeAndBoth := func(st *stampSet, dir string) bool {
		return treeAndFile(st, dir) && st.addFile(filepath.Join(dir, "B.java"))
	}
	asDir := func(st *stampSet, dir string) bool { return st.addDir(dir) }
	stampTree := func(st *stampSet, dir string) bool { return st.addStampTree(dir) }
	both := func(st *stampSet, dir string) bool { return st.addTree(dir) && st.addStampTree(dir) }
	viaDecl := func(st *stampSet, dir string) bool {
		decl := &protocol.PlanCacheDecl{Trees: []protocol.PlanPath{{Path: "src"}},
			StampTrees: []protocol.PlanPath{{Path: "src"}}}
		return st.addDecl(decl, []string{filepath.Dir(dir)}, filepath.Dir(dir), "")
	}
	kept := func(inner stamp) stamp {
		return func(st *stampSet, dir string) bool {
			if !inner(st, dir) {
				return false
			}
			*st = *keptStampsOf(st).set()
			return true
		}
	}
	for _, c := range []struct {
		name  string
		stamp stamp
		edit  func(t *testing.T, dir string)
		holds bool
	}{
		{"tree: new content renamed over a file", tree, func(t *testing.T, dir string) {
			renameOver(t, filepath.Join(dir, "A.java"), "class A { int changed; }")
		}, true},
		{"tree and the file: new content renamed over it", treeAndFile, func(t *testing.T, dir string) {
			renameOver(t, filepath.Join(dir, "A.java"), "class A { int changed; }")
		}, false},
		{"tree and the file: the same content renamed over it", treeAndFile, func(t *testing.T, dir string) {
			renameOver(t, filepath.Join(dir, "A.java"), "class X {}")
		}, true},
		{"tree and the file: new content of the same size, its time put back", treeAndFile, func(t *testing.T, dir string) {
			p := filepath.Join(dir, "A.java")
			fi, _ := os.Stat(p)
			if err := os.WriteFile(p, []byte("class Y {}"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(p, fi.ModTime(), fi.ModTime()); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"tree and both files: two files swapped by renames", treeAndBoth, func(t *testing.T, dir string) {
			renameOver(t, filepath.Join(dir, "A.java"), "class B { int b; }")
			renameOver(t, filepath.Join(dir, "B.java"), "class A { int a; }")
		}, false},
		{"dir: new content renamed over a file", asDir, func(t *testing.T, dir string) {
			renameOver(t, filepath.Join(dir, "A.java"), "class A { int changed; }")
		}, false},
		{"dir: the same content renamed over a file", asDir, func(t *testing.T, dir string) {
			renameOver(t, filepath.Join(dir, "A.java"), "class X {}")
		}, true},
		{"tree: a case-only rename", tree, func(t *testing.T, dir string) {
			if err := os.Rename(filepath.Join(dir, "A.java"), filepath.Join(dir, "a.java")); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"stamp tree: a ref renamed into place", stampTree, func(t *testing.T, dir string) {
			renameOver(t, filepath.Join(dir, "A.java"), "0123abcd")
		}, false},
		{"stamp tree over a tree: a ref renamed into place", both, func(t *testing.T, dir string) {
			renameOver(t, filepath.Join(dir, "A.java"), "0123abcd")
		}, false},
		{"stamp tree from a declaration", viaDecl, func(t *testing.T, dir string) {
			renameOver(t, filepath.Join(dir, "A.java"), "0123abcd")
		}, false},
		{"stamp tree, kept across daemons", kept(stampTree), func(t *testing.T, dir string) {
			renameOver(t, filepath.Join(dir, "A.java"), "0123abcd")
		}, false},
		{"tree, kept across daemons", kept(tree), func(t *testing.T, dir string) {
			renameOver(t, filepath.Join(dir, "A.java"), "class A { int changed; }")
		}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "src")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			for _, f := range []string{"A.java", "B.java"} {
				if err := os.WriteFile(filepath.Join(dir, f), []byte("class X {}"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			old := time.Now().Add(-time.Hour)
			for _, p := range []string{dir, filepath.Join(dir, "A.java"), filepath.Join(dir, "B.java")} {
				if err := os.Chtimes(p, old, old); err != nil {
					t.Fatal(err)
				}
			}
			st := newStampSet(time.Now(), "")
			if !c.stamp(st, dir) {
				t.Fatal("not stamped")
			}
			c.edit(t, dir)
			moved := time.Now().Add(-30 * time.Minute) // the directory's stamp moves whatever the clock's tick
			if err := os.Chtimes(dir, moved, moved); err != nil {
				t.Fatal(err)
			}
			if ok, _ := st.check(); ok != c.holds {
				t.Fatalf("holds %v, want %v", ok, c.holds)
			}
		})
	}
}

// A tree reaches through a link to a directory, as the planner does (a linked src/test/java whose
// module-info.java it reads): retargeting the link, or a name added or removed beyond it, moves the
// tree though the linking directory's own entries keep their names.
func TestStampSetTreeFollowsLinks(t *testing.T) {
	defer filesum.SetRacyWindow(0)()
	for _, c := range []struct {
		name  string
		edit  func(t *testing.T, root string)
		holds bool
	}{
		{"nothing changed", func(t *testing.T, root string) {}, true},
		{"the link retargeted by a rename", func(t *testing.T, root string) {
			tmp := filepath.Join(root, "src", "test", ".java-new")
			if err := os.Symlink(filepath.Join(root, "two"), tmp); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(root, "src", "test", "java")
			if err := os.Rename(tmp, link); err != nil {
				// Windows renames no link to a directory over another: remove it, then rename.
				if runtime.GOOS != "windows" {
					t.Fatal(err)
				}
				if err := os.Remove(link); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(tmp, link); err != nil {
					t.Fatal(err)
				}
			}
		}, false},
		{"a file added beyond the link", func(t *testing.T, root string) {
			if err := os.WriteFile(filepath.Join(root, "one", "module-info.java"), []byte("module m {}"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"a file beyond the link rewritten", func(t *testing.T, root string) {
			if err := os.WriteFile(filepath.Join(root, "one", "A.java"), []byte("class A { int b; }"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			for _, d := range []string{"src/test", "one", "two"} {
				if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			for _, f := range []string{"one/A.java", "two/A.java", "two/module-info.java"} {
				if err := os.WriteFile(filepath.Join(root, f), []byte("class A {}"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			link := filepath.Join(root, "src", "test", "java")
			if err := os.Symlink(filepath.Join(root, "one"), link); err != nil {
				t.Skipf("no symlinks here: %v", err)
			}
			old := time.Now().Add(-time.Hour)
			for _, d := range []string{"src", "src/test", "one", "two"} {
				if err := os.Chtimes(filepath.Join(root, d), old, old); err != nil {
					t.Fatal(err)
				}
			}
			st := newStampSet(time.Now(), "")
			if !st.addTree(filepath.Join(root, "src")) {
				t.Fatal("not stamped")
			}
			c.edit(t, root)
			moved := time.Now().Add(-30 * time.Minute)
			if err := os.Chtimes(filepath.Join(root, "src", "test"), moved, moved); err != nil {
				t.Fatal(err)
			}
			if ok, _ := st.check(); ok != c.holds {
				t.Fatalf("holds %v, want %v", ok, c.holds)
			}
		})
	}
}

// A host asked something after the cache answered earlier requests is first told them (member/read
// before plan/actions), as a host planning from the start would be; a replay whose answer differs
// from the cached one plans everything again without the cache.
func TestPlanCacheReplaysToARestartedHost(t *testing.T) {
	defer filesum.SetRacyWindow(0)()
	read := filepath.Join(t.TempDir(), "colour.txt")
	if err := os.WriteFile(read, []byte("red\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w, calls := planCacheWS(t, `{}`, withEnv("JK_TOY_READS="+read))
	lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "x\n"})
	w.plan(lib)
	w.m.hosts["toy"].Stop(context.Background())
	hostCalls(t, calls)

	_ = os.WriteFile(read, []byte("blue\n"), 0o644) // only the plan read it
	p := w.plan(lib)
	if got := hostCalls(t, calls); !reflect.DeepEqual(got, []string{"member/read", "plan/actions"}) {
		t.Fatalf("calls to the restarted host = %v, want the cached member/read replayed first", got)
	}
	if p.Reused != 1 || p.Asked != 1 || !strings.Contains(p.Actions["lib:toy:compile"].Label, "blue") {
		t.Fatalf("reused %d asked %d label %q", p.Reused, p.Asked, p.Actions["lib:toy:compile"].Label)
	}

	// A cached answer the host no longer gives (here: tampered with) is caught by the replay.
	w.m.memo.mu.Lock()
	for _, e := range w.m.memo.entries {
		if strings.Contains(string(e.result), `"name":"lib"`) {
			e.result = []byte(strings.Replace(string(e.result), `"version":"1"`, `"version":"0"`, 1))
		}
	}
	w.m.memo.mu.Unlock()
	_ = os.WriteFile(read, []byte("green\n"), 0o644)
	p = w.plan(lib)
	if got := hostCalls(t, calls); !reflect.DeepEqual(got, []string{"member/read", "member/read", "plan/actions"}) {
		t.Fatalf("calls = %v, want the replay, then a plan without the cache", got)
	}
	if v := p.Members["lib"].Read.Version; v != "1" {
		t.Fatalf("the stale cached answer was used: version %q", v)
	}
}

// An input given by digest is content the plan read: a plan holding one is kept only when it
// reports its reads. One that holds an error is never kept: what it rests on may be named nowhere.
func TestPlanCacheKeepsOnlyWhatItCanJudge(t *testing.T) {
	pc := &protocol.PlanResult{Actions: []protocol.Action{{ID: "a", Kind: "toy:compile",
		Inputs: []protocol.Input{{Role: "source", Name: "outside:x", Digest: "sha256:00"}}}}}
	for _, c := range []struct {
		name  string
		reads *protocol.PlanReads
		kinds []string
		diag  protocol.Severity
		lacks []string
		kept  bool
	}{
		{name: "no reads", kept: false},
		{name: "reads reported", reads: &protocol.PlanReads{}, kept: true},
		{name: "a warning", reads: &protocol.PlanReads{}, diag: protocol.SeverityWarning, kept: true},
		{name: "an error", reads: &protocol.PlanReads{}, diag: protocol.SeverityError, kept: false},
		{name: "a suite asked for and not there", reads: &protocol.PlanReads{}, lacks: []string{"perf"}, kept: true},
		{name: "uncached kind", reads: &protocol.PlanReads{}, kinds: []string{"toy:compile"}, kept: false},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := New(Config{WorkspaceRoot: t.TempDir()})
			defer m.Shutdown(context.Background())
			h := &Host{m: m, name: "toy", disk: &Descriptor{PlanCache: &protocol.PlanCacheDecl{UncachedKinds: c.kinds}}}
			var r protocol.PlanResult
			_, err := m.planCall(context.Background(), &planSession{deferred: map[string][]deferredCall{}}, h, protocol.Descriptor{}, "id", "plan/actions", nil, struct{}{}, &r,
				true, func() bool { return true }, func(context.Context) error {
					r = *pc
					r.Reads, r.UnknownSuites = c.reads, c.lacks
					if c.diag != "" {
						r.Diagnostics = []protocol.Diagnostic{{Severity: c.diag, Message: "x"}}
					}
					return nil
				},
				func() *protocol.PlanReads { return r.Reads })
			if err != nil {
				t.Fatal(err)
			}
			if got := m.PlanCacheStats().Stored == 1; got != c.kept {
				t.Fatalf("kept %v, want %v", got, c.kept)
			}
		})
	}
}

// Stamps taken too close to the files' writes are re-read on every check until a check finds them
// out of the window; then they are stamped afresh and checked by stat alone. The window is an hour
// and the check's clock is moved past it: the files' change times are real and nothing waits.
func TestStampSetRenewsRacyStamps(t *testing.T) {
	defer filesum.SetRacyWindow(time.Hour)()
	root := t.TempDir()
	f := filepath.Join(root, "jk.toml")
	if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	taken := time.Now()
	st := newStampSet(taken, "")
	if !st.addFile(f) || !st.addTree(root) {
		t.Fatal("not stamped")
	}
	if !st.dirs[root].listed {
		t.Fatal("a just-written directory is not listed")
	}
	clock := taken.Add(time.Hour - time.Second)
	st.now = func() time.Time { return clock }
	if ok, fresh := st.check(); !ok || fresh != nil {
		t.Fatalf("inside the window: ok %v, renewed %v", ok, fresh != nil)
	}
	// Written again with the same bytes: its stamp moves, its content vouches for it.
	if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	now, _, err := fstamp.Stat(f)
	if err != nil {
		t.Fatal(err)
	}
	clock = taken.Add(time.Hour + time.Second)
	ok, fresh := st.check()
	if !ok || fresh == nil {
		t.Fatalf("past the window: ok %v, renewed %v", ok, fresh != nil)
	}
	if fresh.files[f].stamp != now {
		t.Fatal("the renewed set keeps the file's old stamp")
	}
	if !fresh.taken.Equal(clock) {
		t.Fatalf("renewed set taken %v, want the check's clock %v", fresh.taken, clock)
	}
	if fresh.dirs[root].listed || fresh.files[f].stamp.Racy(fresh.taken, filesum.RacyWindow()) {
		t.Fatal("the renewed set still re-reads")
	}
	// The test's clock put the renewed set past the window while the file system's clock has
	// not ticked since the directory was stamped (a tick is up to 16 ms on Windows): a file made
	// in that same tick would leave the directory's stamp as it was. Wait for the tick.
	stamped, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; ; i++ {
		probe := filepath.Join(t.TempDir(), "probe")
		if err := os.WriteFile(probe, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		fi, err := os.Stat(probe)
		if err != nil {
			t.Fatal(err)
		}
		if fi.ModTime().After(stamped.ModTime()) {
			break
		}
		if i > 1000 {
			t.Fatal("the file system's clock does not move")
		}
		time.Sleep(time.Millisecond)
	}
	if err := os.WriteFile(filepath.Join(root, "new"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if fresh.holds() {
		t.Fatal("the renewed set misses a new file")
	}
}

// An answer stored with inputs written just before the plan read them (a tree copied or checked
// out right before the build) is settled in the background once they leave the racy window, so the
// next build's check is one stat per input and reads no content or listing again; an input that
// moved meanwhile is not settled, and the next lookup misses. The settle runs when the test fires
// its countdown, on a clock past the window.
func TestPlanCacheSettlesRacyInputs(t *testing.T) {
	const win = time.Hour
	defer filesum.SetRacyWindow(win)()
	root := t.TempDir()
	f := filepath.Join(root, "jk.toml")
	if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	past := func() time.Time { return time.Now().Add(win + time.Second) }
	stamp := func() *stampSet {
		st := newStampSet(time.Now(), "")
		if !st.addFile(f) || !st.addTree(root) || !st.racy() {
			t.Fatal("just-written inputs are not stamped as racy")
		}
		st.now = past
		return st
	}
	// memo is a plan memo whose settle countdowns are kept for the test to fire.
	memo := func() (*planMemo, func() []func()) {
		pm := newPlanMemo()
		var mu sync.Mutex
		var due []func()
		pm.after = func(d time.Duration, f func()) *time.Timer {
			if d < win {
				t.Errorf("settle due after %s, inside the %s window", d, win)
			}
			mu.Lock()
			due = append(due, f)
			mu.Unlock()
			return nil
		}
		return pm, func() []func() {
			mu.Lock()
			defer mu.Unlock()
			fs := due
			due = nil
			return fs
		}
	}
	pm, taken := memo()
	pm.put("k", []byte("{}"), stamp(), time.Now(), false)
	settles := taken()
	if len(settles) != 1 {
		t.Fatalf("%d settles due, want 1", len(settles))
	}
	settles[0]()
	if pm.stats.Settled != 1 {
		t.Fatal("the racy entry was not settled")
	}
	if more := taken(); len(more) != 0 {
		t.Fatalf("a settled entry is settled again (%d due)", len(more))
	}
	pm.mu.Lock()
	st := pm.entries["k"].stamps
	pm.mu.Unlock()
	if st.racy() {
		t.Fatal("the settled set still re-reads an input")
	}
	if ok, fresh := st.check(); !ok || fresh != nil {
		t.Fatalf("the settled set's check: ok %v, re-read %v", ok, fresh != nil)
	}
	if _, ok := pm.get("k", time.Now()); !ok {
		t.Fatal("the settled entry missed")
	}

	// Moved before the settle: same size, inside the window, so only the content tells.
	if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	pm2, taken2 := memo()
	pm2.put("k", []byte("{}"), stamp(), time.Now(), false)
	if err := os.WriteFile(f, []byte("y"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, settle := range taken2() {
		settle()
	}
	pm2.mu.Lock()
	n := pm2.stats.Settled
	pm2.mu.Unlock()
	if n != 0 {
		t.Fatal("an entry whose input moved was settled")
	}
	if _, ok := pm2.get("k", time.Now()); ok {
		t.Fatal("an entry whose input moved was answered")
	}
}

// The job's --offline reaches deps/resolve (it was never set before: the manager's own Offline
// is not).
func TestOfflineReachesResolve(t *testing.T) {
	w, calls := planCacheWS(t, "", withEnv("JK_TOY_RESOLVE=1"))
	lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "x\n"})
	w.planReq(PlanRequest{Members: []Member{lib}, Offline: true})
	if got := strings.Join(hostCalls(t, calls), " "); !strings.Contains(got, "deps/resolve:frozen:offline=true") {
		t.Fatalf("calls %q", got)
	}
}

// A resolution is reused when it moved nothing (frozen, or a lock answer keeping its lock); one in
// update mode never is, nor the plan made with it.
func TestPlanCacheResolveModes(t *testing.T) {
	for _, c := range []struct {
		mode   string
		reused bool
	}{
		{protocol.ResolveFrozen, true},
		{protocol.ResolveLock, true}, // the toy answers no lock and no changes: nothing moved
		{protocol.ResolveUpdate, false},
	} {
		t.Run(c.mode, func(t *testing.T) {
			w, calls := planCacheWS(t, `{}`, withEnv("JK_TOY_RESOLVE=1"))
			lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "x\n"})
			req := PlanRequest{Members: []Member{lib}, ResolveMode: c.mode}
			w.planReq(req)
			hostCalls(t, calls)
			p := w.planReq(req)
			got := hostCalls(t, calls)
			if (p.Asked == 0) != c.reused {
				t.Fatalf("second plan asked %d (%v), want reused: %v", p.Asked, got, c.reused)
			}
			if !c.reused && !slices.Contains(got, "plan/actions") {
				t.Fatalf("the plan after an update was reused: %v", got)
			}
		})
	}
}

// A pack that refuses to build from the lock it made hands the lock over with its error; the same
// resolve with no plan to follow is answered, and a lock-mode answer with an error is asked for again.
func TestALockAPackRefusesToBuildFromIsHandedOver(t *testing.T) {
	w, calls := planCacheWS(t, `{}`, withEnv("JK_TOY_RESOLVE=1", "JK_TOY_RESOLVE_REFUSED=lib"))
	lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "x\n"})
	made := json.RawMessage(`{"made":true}`)
	req := PlanRequest{Verb: "build", Members: []Member{lib}, ResolveMode: protocol.ResolveLock, Locks: map[string]json.RawMessage{"toy": made}}
	for range 2 {
		hostCalls(t, calls)
		_, err := w.m.Plan(context.Background(), req)
		var pe *PlanError
		if !errors.As(err, &pe) || pe.Resolved == nil || string(pe.Resolved.Locks["toy"]) != string(made) || !strings.Contains(err.Error(), "lib cannot be built here") {
			t.Fatalf("a refused build: %v, want the refusal and the lock", err)
		}
		if got := strings.Join(hostCalls(t, calls), " "); !strings.Contains(got, "deps/resolve:lock") || strings.Contains(got, "plan/actions") {
			t.Fatalf("calls %q, want the resolve asked for and no plan", got)
		}
	}
	req.ResolveOnly = true
	if p := w.planReq(req); string(p.Locks["toy"]) != string(made) {
		t.Fatalf("a resolve nothing is built from: locks %s", p.Locks)
	}
}

// A reported listing stamps one directory's entries: an entry added or removed is seen, a file
// changed or added below a subdirectory is not its business; an absent directory that appears is
// seen; and a tree over a directory first stamped as a listing still walks below it.
func TestStampSetListings(t *testing.T) {
	defer filesum.SetRacyWindow(0)()
	root := t.TempDir()
	dir := filepath.Join(root, "bin")
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tool"), []byte("1"), 0o755); err != nil {
		t.Fatal(err)
	}
	// With no racy window, a change and the stamp must fall on different clock readings: Windows'
	// file times and time.Now tick apart (by up to a scheduler tick, the file's ahead), so every
	// stamp steps past them.
	listed := func() *stampSet {
		time.Sleep(20 * time.Millisecond)
		st := newStampSet(time.Now(), "")
		if why := st.addReported(&protocol.PlanReads{Listings: []string{dir, filepath.Join(root, "absent")}}); why != "" {
			t.Fatal("listing not stamped")
		}
		return st
	}
	st := listed()
	if len(st.dirs) != 2 || !st.holds() {
		t.Fatalf("dirs %d holds %v", len(st.dirs), st.holds())
	}
	if err := os.WriteFile(filepath.Join(sub, "below.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !st.holds() {
		t.Fatal("a file added below a listed directory's subdirectory broke the listing")
	}
	bump := func(p string) { // another tick than the stamp's, whatever the file system's granularity
		earlier := time.Now().Add(-time.Hour)
		if err := os.Chtimes(p, earlier, earlier); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "tool2"), []byte("2"), 0o755); err != nil {
		t.Fatal(err)
	}
	bump(dir)
	if st.holds() {
		t.Fatal("an entry added to a listed directory was not seen")
	}
	st = listed()
	if err := os.Mkdir(filepath.Join(root, "absent"), 0o755); err != nil {
		t.Fatal(err)
	}
	if st.holds() {
		t.Fatal("a listed directory that appeared was not seen")
	}

	st = newStampSet(time.Now(), "")
	if !st.addListing(dir) || !st.addTree(dir) {
		t.Fatal("not stamped")
	}
	if _, ok := st.dirs[sub]; !ok {
		t.Fatal("a tree over a listed directory did not walk below it")
	}
}

// A reported search holds while the same directories hold the entry, whatever else comes and goes
// there; a directory that refuses to say is a state of its own. It is the same once kept on disk.
func TestStampSetHolders(t *testing.T) {
	defer filesum.SetRacyWindow(0)()
	closing := func(rel string) func(t *testing.T, root string) {
		return func(t *testing.T, root string) { closeDir(t, filepath.Join(root, rel)) }
	}
	mkdir := func(rel string) func(t *testing.T, root string) {
		return func(t *testing.T, root string) {
			if err := os.MkdirAll(filepath.Join(root, rel), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, c := range []struct {
		name         string
		before, edit func(t *testing.T, root string)
		refused      bool // a, which holds src, refuses to say so
		holds        bool
	}{
		{name: "nothing", edit: func(*testing.T, string) {}, holds: true},
		{name: "a file beside them", edit: func(t *testing.T, root string) { writeAt(t, filepath.Join(root, "notes.md"), "x") }, holds: true},
		{name: "a file named as the entry", edit: func(t *testing.T, root string) { writeAt(t, filepath.Join(root, "src"), "x") }, holds: true},
		{name: "a directory without it", edit: mkdir("out/deep/src"), holds: true},
		{name: "below one that holds it", edit: mkdir("a/src/more"), holds: true},
		{name: "a directory with it", edit: mkdir("b/src")},
		{name: "one that gets it", before: mkdir("b"), edit: mkdir("b/src")},
		{name: "a file of that name", before: mkdir("b"), edit: func(t *testing.T, root string) { writeAt(t, filepath.Join(root, "b", "src"), "x") }, holds: true},
		{name: "a file that becomes a directory", before: func(t *testing.T, root string) {
			mkdir("b")(t, root)
			writeAt(t, filepath.Join(root, "b", "src"), "x")
		}, edit: func(t *testing.T, root string) {
			if err := os.Remove(filepath.Join(root, "b", "src")); err != nil {
				t.Fatal(err)
			}
			mkdir("b/src")(t, root)
		}},
		{name: "one of a name outside ASCII", edit: mkdir("donn\u00e9es/src")},
		{name: "beside one of a name outside ASCII", before: mkdir("re\u0301sume\u0301s/src"), edit: mkdir("out"), holds: true},
		{name: "one that loses it", edit: func(t *testing.T, root string) {
			if err := os.RemoveAll(filepath.Join(root, "a", "src")); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "one that closes", edit: closing("a")},
		{name: "one that opens", before: closing("a"), refused: true, edit: func(t *testing.T, root string) {
			if err := os.Chmod(filepath.Join(root, "a"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "beside a closed one", before: closing("a"), refused: true, edit: mkdir("out"), holds: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			mkdir("a/src")(t, root)
			if c.before != nil {
				c.before(t, root)
			}
			time.Sleep(20 * time.Millisecond)
			st := newStampSet(time.Now(), "")
			held := []string{"a"}
			if c.refused {
				held = nil
			}
			if why := st.addReported(&protocol.PlanReads{Holders: []protocol.PlanHolders{{Dir: root, Entry: "src", Held: held}, {Dir: filepath.Join(root, "absent"), Entry: "src"}}}); why != "" {
				t.Fatal(why)
			}
			back := keptStampsOf(st).set()
			c.edit(t, root)
			if st.holds() != c.holds || back.holds() != c.holds {
				t.Fatalf("holds %v, read back %v, want %v (moved: %s)", st.holds(), back.holds(), c.holds, st.moved())
			}
		})
	}
}

// A search is not kept when what it found changed during the plan: a directory's own times say it,
// or a link's, or that the pack found other directories than are there after its answer.
func TestStampSetHoldersChangedDuringThePlan(t *testing.T) {
	defer filesum.SetRacyWindow(0)()
	link := func(t *testing.T, target, at string) {
		if err := os.Symlink(target, at); err != nil {
			t.Skipf("no links here: %v", err)
		}
	}
	for _, c := range []struct {
		name           string
		before, during func(t *testing.T, root, elsewhere string)
		held           []string // by the pack's search
		why            string   // "" when the answer is kept
	}{
		{name: "nothing", during: func(*testing.T, string, string) {}, held: []string{"b", "a"}},
		{name: "one made", during: func(t *testing.T, root, _ string) {
			if err := os.MkdirAll(filepath.Join(root, "c", "src"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, held: []string{"a", "b", "c"}, why: "changed during the plan"},
		{name: "one linked in after the search", during: func(t *testing.T, root, elsewhere string) {
			link(t, elsewhere, filepath.Join(root, "c"))
		}, held: []string{"a", "b"}, why: "hold src changed"},
		{name: "one linked in before the search", during: func(t *testing.T, root, elsewhere string) {
			link(t, elsewhere, filepath.Join(root, "c"))
		}, held: []string{"a", "b", "c"}, why: "changed during the plan"},
		{name: "a link pointed elsewhere", before: func(t *testing.T, root, elsewhere string) {
			link(t, filepath.Join(root, "a"), filepath.Join(root, "c"))
		}, during: func(t *testing.T, root, elsewhere string) {
			if err := os.Remove(filepath.Join(root, "c")); err != nil {
				t.Fatal(err)
			}
			link(t, elsewhere, filepath.Join(root, "c"))
		}, held: []string{"a", "b", "c"}, why: "changed during the plan"},
		{name: "one removed after the search", during: func(t *testing.T, root, _ string) {
			if err := os.RemoveAll(filepath.Join(root, "b")); err != nil {
				t.Fatal(err)
			}
		}, held: []string{"a", "b"}, why: "hold src changed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, elsewhere := t.TempDir(), t.TempDir()
			for _, d := range []string{filepath.Join(root, "a"), filepath.Join(root, "b"), elsewhere} {
				if err := os.MkdirAll(filepath.Join(d, "src"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if c.before != nil {
				c.before(t, root, elsewhere)
			}
			time.Sleep(20 * time.Millisecond)
			st := newStampSet(time.Now(), "")
			time.Sleep(20 * time.Millisecond)
			c.during(t, root, elsewhere)
			why := st.addReported(&protocol.PlanReads{Holders: []protocol.PlanHolders{{Dir: root, Entry: "src", Held: c.held}}})
			if c.why == "" && why != "" || !strings.Contains(why, c.why) {
				t.Fatalf("not kept because %q, want %q", why, c.why)
			}
		})
	}
}

// A tree with a link back to a directory above it ends, and the tree is still seen to change.
func TestStampSetTreeLinkCycle(t *testing.T) {
	defer filesum.SetRacyWindow(0)()
	for _, to := range []string{"", "sub"} { // from sub/back: the root, and sub itself
		t.Run("back to /"+to, func(t *testing.T) {
			root := t.TempDir()
			sub := filepath.Join(root, "sub")
			if err := os.MkdirAll(filepath.Join(sub, "deep"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(root, to), filepath.Join(sub, "back")); err != nil {
				t.Skipf("no links here: %v", err)
			}
			time.Sleep(20 * time.Millisecond)
			st := newStampSet(time.Now(), "")
			if why := st.addReported(&protocol.PlanReads{Trees: []string{root}}); why != "" {
				t.Fatal(why)
			}
			if back := keptStampsOf(st).set(); !st.holds() || !back.holds() {
				t.Fatalf("unchanged: holds %v, read back %v (moved: %s)", st.holds(), back.holds(), st.moved())
			}
			writeAt(t, filepath.Join(sub, "deep", "New.x"), "x")
			if st.holds() {
				t.Fatal("a file below the link was not seen")
			}
		})
	}
}

// Two links side by side to one directory are no cycle: the tree below each is stamped.
func TestStampSetTreeSharedByLinks(t *testing.T) {
	defer filesum.SetRacyWindow(0)()
	root, shared := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(shared, "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"a", "b"} {
		if err := os.Symlink(shared, filepath.Join(root, n)); err != nil {
			t.Skipf("no links here: %v", err)
		}
	}
	time.Sleep(20 * time.Millisecond)
	st := newStampSet(time.Now(), "")
	if why := st.addReported(&protocol.PlanReads{Trees: []string{root}}); why != "" {
		t.Fatal(why)
	}
	for _, rel := range []string{"a", "a/deep", "b", "b/deep"} {
		if !st.dirs[filepath.Join(root, rel)].exists {
			t.Errorf("%s is not stamped", rel)
		}
	}
}

// A file system that gives no identity, or the one that stands for none, says nothing of cycles.
func TestIdentityOf(t *testing.T) {
	for _, c := range []struct {
		ino uint64
		ok  bool
	}{{0, false}, {math.MaxUint64, false}, {1, true}, {math.MaxUint64 - 1, true}} {
		if id, ok := identityOf(fstamp.Stamp{Dev: 7, Ino: c.ino}); ok != c.ok || ok && id != (identity{7, c.ino}) {
			t.Errorf("identityOf(ino %d) = %v, %v; want %v", c.ino, id, ok, c.ok)
		}
	}
}

// A reported tree that is a link made during the plan names a directory whose own times are old.
func TestStampSetTreeLinkedDuringThePlan(t *testing.T) {
	defer filesum.SetRacyWindow(0)()
	elsewhere, at := t.TempDir(), filepath.Join(t.TempDir(), "it")
	time.Sleep(20 * time.Millisecond)
	st := newStampSet(time.Now(), "")
	time.Sleep(20 * time.Millisecond)
	if err := os.Symlink(elsewhere, at); err != nil {
		t.Skipf("no links here: %v", err)
	}
	if why := st.addReported(&protocol.PlanReads{Trees: []string{at}}); !strings.Contains(why, "changed during the plan") {
		t.Fatalf("kept (%q)", why)
	}
}

// A directory that may not be read is stamped as that: the set holds while it refuses, on disk
// too, and not once it can be read.
func TestStampSetRefusals(t *testing.T) {
	defer filesum.SetRacyWindow(0)()
	for _, how := range []string{"tree", "listing"} {
		for _, closed := range []string{"data", "data/inner"} {
			t.Run(how+" "+closed, func(t *testing.T) {
				root := t.TempDir()
				inner := filepath.Join(root, "data", "inner")
				if err := os.MkdirAll(inner, 0o755); err != nil {
					t.Fatal(err)
				}
				closeDir(t, filepath.Join(root, closed))
				time.Sleep(20 * time.Millisecond)
				st := newStampSet(time.Now(), "")
				reads := &protocol.PlanReads{Trees: []string{inner}}
				if how == "listing" {
					reads = &protocol.PlanReads{Listings: []string{inner}}
				}
				if why := st.addReported(reads); why != "" {
					t.Fatal(why)
				}
				back := keptStampsOf(st).set()
				if !st.holds() || !back.holds() {
					t.Fatalf("still closed: holds %v, read back %v (moved: %s)", st.holds(), back.holds(), st.moved())
				}
				if err := os.Chmod(filepath.Join(root, closed), 0o755); err != nil {
					t.Fatal(err)
				}
				if st.holds() || back.holds() {
					t.Fatal("readable again: still held")
				}
			})
		}
	}
}

// closeDir takes every permission from dir until the test ends; the test is skipped where that
// refuses nothing.
func closeDir(t *testing.T, dir string) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("no directory refuses")
	}
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
}

func writeAt(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A reported dir is stamped by its entries and its files' content, not the directories below,
// and an absent one by one stat: a file added, edited or removed is seen, a directory that
// appears is seen, a file in a subdirectory is not.
func TestStampSetDirs(t *testing.T) {
	defer filesum.SetRacyWindow(0)()
	root := t.TempDir()
	dir := filepath.Join(root, "scripts")
	absent := filepath.Join(root, "absent")
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "after-build.sh")
	if err := os.WriteFile(script, []byte("echo 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bump := func(p string) { // another tick than the stamp's, whatever the file system's granularity
		earlier := time.Now().Add(-time.Hour)
		if err := os.Chtimes(p, earlier, earlier); err != nil {
			t.Fatal(err)
		}
	}
	bump(script)
	bump(dir)
	stamped := func() *stampSet {
		time.Sleep(20 * time.Millisecond)
		st := newStampSet(time.Now(), "")
		if why := st.addReported(&protocol.PlanReads{Dirs: []string{dir, absent}}); why != "" {
			t.Fatal(why)
		}
		return st
	}
	st := stamped()
	if len(st.dirs) != 2 || len(st.files) != 1 || !st.holds() {
		t.Fatalf("dirs %d files %d holds %v", len(st.dirs), len(st.files), st.holds())
	}
	if err := os.WriteFile(filepath.Join(sub, "below.sh"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !st.holds() {
		t.Fatal("a file added in a dir's subdirectory broke the dir")
	}
	if err := os.WriteFile(script, []byte("echo 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bump(script)
	if st.holds() {
		t.Fatal("a file edited in a dir was not seen")
	}
	st = stamped()
	if err := os.WriteFile(filepath.Join(dir, "guard.sh"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	bump(dir)
	if st.holds() {
		t.Fatal("a file added to a dir was not seen")
	}
	st = stamped()
	if err := os.Remove(script); err != nil {
		t.Fatal(err)
	}
	bump(dir)
	if st.holds() {
		t.Fatal("a file removed from a dir was not seen")
	}
	st = stamped()
	if err := os.Mkdir(absent, 0o755); err != nil {
		t.Fatal(err)
	}
	if st.holds() {
		t.Fatal("a dir that appeared was not seen")
	}
}

// A plan answered from the cache leaves a restarted host knowing nothing; Prime replays the
// cached member reads to it before jkd asks it a method the plan did not make (ide/model,
// deps/tree), and a replay the host no longer agrees with is ErrStalePlan.
func TestPlanCachePrimeReplaysToTheHost(t *testing.T) {
	defer filesum.SetRacyWindow(0)()
	w, calls := planCacheWS(t, `{"files":[{"path":"jk.toml"}]}`)
	lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "x\n", "jk.toml": "[toy]\n"})
	w.planReq(PlanRequest{Verb: "lock", Members: []Member{lib}, ResolveOnly: true})
	w.m.hosts["toy"].Stop(context.Background())
	hostCalls(t, calls)

	p := w.planReq(PlanRequest{Verb: "lock", Members: []Member{lib}, ResolveOnly: true})
	if got := hostCalls(t, calls); len(got) != 0 || p.Asked != 0 {
		t.Fatalf("a cached plan asked the host %v (asked %d)", got, p.Asked)
	}
	if err := w.m.Prime(context.Background(), p, "toy"); err != nil {
		t.Fatal(err)
	}
	if got := hostCalls(t, calls); !reflect.DeepEqual(got, []string{"member/read"}) {
		t.Fatalf("Prime sent %v, want the cached member/read", got)
	}
	if err := w.m.Prime(context.Background(), p, "toy"); err != nil || len(hostCalls(t, calls)) != 0 {
		t.Fatalf("a second Prime replayed again (%v)", err)
	}

	// A cached answer the host no longer gives is caught.
	w.m.hosts["toy"].Stop(context.Background())
	w.m.memo.mu.Lock()
	for _, e := range w.m.memo.entries {
		e.result = []byte(strings.Replace(string(e.result), `"version":"1"`, `"version":"0"`, 1))
	}
	w.m.memo.mu.Unlock()
	p = w.planReq(PlanRequest{Verb: "lock", Members: []Member{lib}, ResolveOnly: true})
	if err := w.m.Prime(context.Background(), p, "toy"); !errors.Is(err, ErrStalePlan) {
		t.Fatalf("Prime over a stale cache: %v, want ErrStalePlan", err)
	}
	hostCalls(t, calls)
	p = w.planReq(PlanRequest{Verb: "lock", Members: []Member{lib}, ResolveOnly: true, NoCache: true})
	if got := hostCalls(t, calls); !reflect.DeepEqual(got, []string{"member/read"}) || p.Reused != 0 {
		t.Fatalf("NoCache: calls %v, reused %d", got, p.Reused)
	}
}

// A package copy a resolution names is kept by the digest the answer gives it, not by its file's
// times: the same bytes placed again (another member's resolve, a new inode and times) hold, and
// the check after that is a stat again; other bytes, or the copy gone, do not. A copy given no
// digest jkd reads is judged by its stat alone.
func TestStampSetPackageCopiesByDigest(t *testing.T) {
	defer filesum.SetRacyWindow(0)()
	dir := t.TempDir()
	jar := filepath.Join(dir, "lib-1.0.jar")
	bare := filepath.Join(dir, "bare-1.0.jar")
	place := func(p, body string) { // a new file moved into place, as a store publishes one
		tmp := p + ".part"
		if err := os.WriteFile(tmp, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		earlier := time.Now().Add(-time.Hour) // a stamp unlike the replaced one's, on any file system
		if err := os.Chtimes(tmp, earlier, earlier); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, p); err != nil {
			t.Fatal(err)
		}
	}
	place(jar, "the jar")
	place(bare, "no digest")
	sum := cas.Sum([]byte("the jar"))
	res := &protocol.ResolveResult{Packages: []protocol.ResolvedPackage{{Package: "g:lib", Version: "1.0", Files: []protocol.PackageFile{
		{Name: "lib-1.0.jar", URL: fileURL(jar), Digest: "sha256:" + sum.String()},
		{Name: "bare-1.0.jar", URL: fileURL(bare)},
	}}}}
	stamped := func() *stampSet {
		time.Sleep(20 * time.Millisecond)
		st := newStampSet(time.Now(), "")
		if !st.addPackageFiles(res) {
			t.Fatal("copies not stamped")
		}
		return st
	}
	st := stamped()
	if !st.holds() {
		t.Fatal("untouched copies do not hold")
	}
	before := st.copies[jar].stamp
	place(jar, "the jar")
	// Out of the racy window before the check: with a window of zero a stamp is still racy when
	// the check's clock reads no later than the file's change time, as Windows' coarser clock does
	// right after the rename, and a racy copy is verified but not stamped again.
	time.Sleep(20 * time.Millisecond)
	ok, fresh := st.check()
	if !ok {
		t.Fatalf("the same bytes placed again broke the answer: %s", st.moved())
	}
	if fresh == nil || fresh.copies[jar].stamp == before {
		t.Fatal("the copy verified by its digest was not stamped again")
	}
	place(jar, "other bytes")
	if fresh.holds() {
		t.Fatal("a copy holding other bytes than its digest held")
	}
	st = stamped()
	if err := os.Remove(jar); err != nil {
		t.Fatal(err)
	}
	if st.holds() {
		t.Fatal("a copy that went away held")
	}
	place(jar, "the jar")
	st = stamped()
	place(bare, "no digest")
	if st.holds() {
		t.Fatal("a copy with no digest was judged by more than its stat")
	}
}

// fileURL is path as a file: URL, as a pack names a copy on this machine.
func fileURL(path string) string {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p // C:/x is file:///C:/x
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

// The host answers about a member from its reading of it, so a later answer over the member (its
// resolution, its plan) depends on what its member/read reported reading: when that file changes,
// the plan is asked again with the read, not served from what the earlier read gave it.
func TestPlanCacheLaterAnswersTakeTheMemberReads(t *testing.T) {
	defer filesum.SetRacyWindow(0)()
	read := filepath.Join(t.TempDir(), "catalog.txt")
	if err := os.WriteFile(read, []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w, _ := planCacheWS(t, `{"files":[{"path":"jk.toml"}]}`, withEnv("JK_TOY_MEMBER_READS="+read))
	lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "x\n", "jk.toml": "[toy]\n"})
	clockPast(t, read)
	if p := w.plan(lib); p.Asked != 2 {
		t.Fatalf("first plan asked %d, want 2", p.Asked)
	}
	if p := w.plan(lib); p.Asked != 0 {
		t.Fatalf("unchanged: asked %d, want 0", p.Asked)
	}
	if err := os.WriteFile(read, []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	clockPast(t, read)
	p := w.plan(lib)
	if p.Asked != 2 {
		t.Fatalf("after the member's read changed: asked %d, want the read and the plan asked (2)", p.Asked)
	}
	for _, a := range p.Actions {
		if a.Kind == "toy:compile" && !strings.Contains(a.Label, "two") {
			t.Errorf("the plan holds %q, made from the earlier read", a.Label)
		}
	}
	if p := w.plan(lib); p.Asked != 0 {
		t.Fatalf("again: asked %d, want 0", p.Asked)
	}
}

// A reported read that gives the content it read is judged by that content, not by when it was
// written: a file written just before the plan read it (another request's write) keeps the answer
// while the file holds what the pack read, and a change to it is seen.
func TestPlanCacheKeepsAReadByTheContentItRead(t *testing.T) {
	read := filepath.Join(t.TempDir(), "colour.txt")
	if err := os.WriteFile(read, []byte("red\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w, _ := planCacheWS(t, `{}`, withEnv("JK_TOY_READS="+read, "JK_TOY_READ_DIGESTS=1"))
	// The default window: the file was written just now.
	lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "x\n"})
	w.plan(lib)
	if p := w.plan(lib); p.Asked != 0 {
		t.Fatalf("a plan over a just-written read it gave the content of was not reused (asked %d)", p.Asked)
	}
	if err := os.WriteFile(read, []byte("blue\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if p := w.plan(lib); p.Asked != 1 {
		t.Fatalf("after the read changed: asked %d, want 1", p.Asked)
	}
}

// A cached answer replayed to the host is the host's answer when they differ only in what they say
// they read: a member's read that names a file which appeared since (empty, so the answer is the
// same) does not make the plan start again without the cache.
func TestPlanCacheReplayLeavesTheReadsOut(t *testing.T) {
	defer filesum.SetRacyWindow(0)()
	dir := t.TempDir()
	catalog, colour := filepath.Join(dir, "catalog.txt"), filepath.Join(dir, "colour.txt")
	if err := os.WriteFile(colour, []byte("red\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	clockPast(t, colour)
	w, _ := planCacheWS(t, `{"files":[{"path":"jk.toml"}]}`, withEnv("JK_TOY_MEMBER_READS="+catalog, "JK_TOY_READS="+colour))
	lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "x\n", "jk.toml": "[toy]\n"})
	w.plan(lib)
	if p := w.plan(lib); p.Asked != 0 {
		t.Fatalf("unchanged: asked %d, want 0", p.Asked)
	}
	// The member's read now finds the catalog, which adds nothing; the plan's own read changes.
	if err := os.WriteFile(catalog, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(colour, []byte("blue\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	clockPast(t, catalog)
	clockPast(t, colour)
	if p := w.plan(lib); p.Asked != 1 {
		t.Fatalf("after the plan's read changed: asked %d, want the plan alone (1)", p.Asked)
	}
}

// memberReadOf is the member/read request a plan sends for mem.
func memberReadOf(mem Member) protocol.MemberReadParams {
	return protocol.MemberReadParams{Member: mem.ID, Dir: mem.Dir, Name: mem.Name, Version: mem.Version, Description: mem.Description,
		Tables: mem.Tables, RootTables: mem.RootTables, NativeFiles: mem.NativeFiles, Workspace: mem.Workspace}
}

// A member read outside a plan (project/info, the AGENTS.md card) after a build planned it is the
// plan's answer, byte for byte what the live host says, with no host started once it idled out;
// when a declared input moved, the host is started and asked, as a plan would (JK-XHNTM: 29-30 of
// a group root's 33-34 host starts in the build after its first were these reads).
func TestReadMemberThroughThePlanCache(t *testing.T) {
	defer filesum.SetRacyWindow(0)()
	w, calls := planCacheWSIdle(t, `{"files":[{"path":"jk.toml"}]}`, 200, func(_ *ws, c *Config) { c.HostIdle = 0 })
	lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "pub fn a\n", "jk.toml": "[toy]\n"})
	w.plan(lib)
	h, err := w.m.Host("toy")
	if err != nil {
		t.Fatal(err)
	}
	live, err := h.ReadMember(context.Background(), memberReadOf(lib))
	if err != nil {
		t.Fatal(err)
	}
	liveJSON, _ := json.Marshal(live)
	waitUntil(t, "exit of the idle host", func() bool { return !w.m.Status()[0].Running })
	hostCalls(t, calls)
	starts := w.m.Status()[0].Starts

	cases := []struct {
		name   string
		change func()
		asked  bool // the host is started and asked
	}{
		{name: "unchanged", change: func() {}},
		{name: "unchanged again", change: func() {}},
		{name: "a declared input moved", change: func() { w.write("lib", "jk.toml", "[toy]\nx = 2\n") }, asked: true},
	}
	for _, c := range cases {
		c.change()
		got, err := w.m.ReadMember(context.Background(), "toy", memberReadOf(lib))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		gotJSON, _ := json.Marshal(got)
		hc, st := hostCalls(t, calls), w.m.Status()[0].Starts
		if !c.asked {
			if string(gotJSON) != string(liveJSON) {
				t.Errorf("%s: the cached read differs from the live host's:\n%s\n%s", c.name, gotJSON, liveJSON)
			}
			if len(hc) != 0 || st != starts {
				t.Errorf("%s: host calls %v, starts %d (before %d)", c.name, hc, st, starts)
			}
			continue
		}
		if !slices.Contains(hc, "member/read") || st != starts+1 {
			t.Errorf("%s: host calls %v, starts %d (before %d): the moved input was not read again", c.name, hc, st, starts)
		}
	}
}

// A login asked for on behalf of a plan that came from the cache tells the host of the plan's
// members first, once however many ask at the same time; a plan nothing is fetched for, and a request
// that names no plan, ask the host nothing. A read the host answers otherwise by then does not stop
// the download, and Prime still says the plan is stale (ticket JK-23JPW).
func TestALoginForACachedPlanTellsTheHostItsMembers(t *testing.T) {
	defer filesum.SetRacyWindow(0)()
	w, calls := planCacheWS(t, `{"files":[{"path":"jk.toml"}]}`, withEnv("JK_TOY_CREDS=1"))
	files := map[string]string{"src/a.txt": "x\n", "jk.toml": "[toy]\n"}
	req := PlanRequest{Members: []Member{w.member("a", "toy", "{}", files), w.member("b", "toy", "{}", files)}}
	w.planReq(req)
	cached := func() *Plan {
		t.Helper()
		w.m.hosts["toy"].Stop(context.Background())
		hostCalls(t, calls)
		p := w.planReq(req)
		if got := hostCalls(t, calls); len(got) != 0 || p.Asked != 0 {
			t.Fatalf("a cached plan asked the host %v (asked %d)", got, p.Asked)
		}
		return p
	}
	ask := func(p *Plan, refused bool) {
		// The toy says it answers creds/lookup and does not: what it was told before is the test.
		var gone *rpc.Error
		_, err := w.m.LookupCreds(WithPlan(context.Background(), p), "toy", protocol.CredsLookupParams{URL: "https://x", Refused: refused})
		if !errors.As(err, &gone) || gone.Code != rpc.CodeMethodNotFound {
			t.Errorf("creds/lookup: %v", err)
		}
	}
	reads := []string{"member/read", "member/read"}

	cached()
	job, end := context.WithCancel(context.Background())
	p, err := w.m.Plan(job, PlanRequest{Verb: "build", Members: req.Members})
	end() // a background download goes on after its job
	if err != nil || p.Asked != 0 {
		t.Fatalf("planned again: %v, %d asked", err, p.Asked)
	}
	ask(nil, false)
	ask(p, true)
	if got := hostCalls(t, calls); len(got) != 0 {
		t.Errorf("a login for no plan, or another for a refused one, sent %v first", got)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { ask(p, false) })
	}
	wg.Wait()
	if got := hostCalls(t, calls); !slices.Equal(got, reads) {
		t.Errorf("eight logins at once sent %v first, want %v", got, reads)
	}
	if err := w.m.Prime(context.Background(), p, "toy"); err != nil {
		t.Fatal(err)
	}
	if got := hostCalls(t, calls); !slices.Equal(got, []string{"plan/actions"}) {
		t.Errorf("Prime after a login sent %v, want what the login did not", got)
	}

	w.m.memo.mu.Lock()
	for _, e := range w.m.memo.entries {
		e.result = []byte(strings.Replace(string(e.result), `"version":"1"`, `"version":"0"`, 1))
	}
	w.m.memo.mu.Unlock()
	p = cached()
	ask(p, false)
	if got := hostCalls(t, calls); !slices.Equal(got, reads) {
		t.Errorf("a login over a stale cache sent %v first, want %v", got, reads)
	}
	if err := w.m.Prime(context.Background(), p, "toy"); !errors.Is(err, ErrStalePlan) {
		t.Errorf("Prime after it: %v, want ErrStalePlan", err)
	}
}
