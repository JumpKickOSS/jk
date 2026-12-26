package pack

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/filesum"
	"jumpkick.build/jk/internal/fstamp"
	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/protocol"
)

// runWith is w.run with the job's environment given by env.
func (w *ws) runWith(p *Plan, env map[string]string) *sched.Result {
	w.t.Helper()
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	ctx := action.Uploading(context.Background(), w.uploads)
	r, err := w.m.Run(ctx, w.s, "job", p, RunOptions{Sink: w, LookupEnv: lookup}, nil, sched.KeepGoing)
	if err != nil {
		w.t.Fatal(err)
	}
	w.sayFailures(r)
	return r
}

// TestReadsKeyTheFirstRun: an execution that reports reading what its key does not hold (a
// variable, a file, a directory's listing, readable key material) is stored under the key those
// reads give, so the very next run of the same tree and environment replays it (the first test
// after a build). From there only what was read decides: a variable never read moving replays,
// one read moving or going from set to absent re-runs, the file's edit and a new name in its
// directory re-run, and the first values back replay the first result.
func TestReadsKeyTheFirstRun(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	if err := os.MkdirAll(data, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(data, "golden.txt")
	write := func(p, s string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(file, "one\n")
	w := newWS(t, []string{"toy"}, withEnv("JK_TOY_READS=env:TOY_READ,file:"+file+",dir:"+data+",material:names",
		"JK_TOY_READABLE=names=abc"))
	lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "pub fn a\n"})
	p := w.plan(lib)
	steps := []struct {
		what string
		env  map[string]string
		edit func()
		want string
	}{
		{"first run", map[string]string{"TOY_READ": "a", "TOY_OTHER": "1"}, nil, "succeeded"},
		{"the same again", map[string]string{"TOY_READ": "a", "TOY_OTHER": "1"}, nil, "cache-hit"},
		{"a variable never read moved", map[string]string{"TOY_READ": "a", "TOY_OTHER": "2"}, nil, "cache-hit"},
		{"the variable read moved", map[string]string{"TOY_READ": "b"}, nil, "succeeded"},
		{"unchanged", map[string]string{"TOY_READ": "b"}, nil, "cache-hit"},
		{"the variable read unset", map[string]string{}, nil, "succeeded"},
		{"unset again", map[string]string{}, nil, "cache-hit"},
		{"set to empty is not unset", map[string]string{"TOY_READ": ""}, nil, "succeeded"},
		{"the first values back", map[string]string{"TOY_READ": "a"}, nil, "cache-hit"},
		{"the file edited", map[string]string{"TOY_READ": "a"}, func() { write(file, "two\n") }, "succeeded"},
		{"the file restored", map[string]string{"TOY_READ": "a"}, func() { write(file, "one\n") }, "cache-hit"},
		{"a new name beside the file", map[string]string{"TOY_READ": "a"}, func() { write(filepath.Join(data, "new.txt"), "") }, "succeeded"},
		// A file the run read and removed is keyed as absent: one put back runs it again.
		{"the file gone", map[string]string{"TOY_READ": "a"}, func() { _ = os.Remove(file) }, "succeeded"},
		{"still gone", map[string]string{"TOY_READ": "a"}, nil, "cache-hit"},
		{"put back with other content", map[string]string{"TOY_READ": "a"}, func() { write(file, "three\n") }, "succeeded"},
	}
	for i, s := range steps {
		if s.edit != nil {
			s.edit()
		}
		r := w.runWith(p, s.env)
		if !r.Success {
			t.Fatalf("run %d (%s): %v", i+1, s.what, statuses(r))
		}
		if got := statuses(r)["lib:toy:compile"]; got != s.want {
			t.Errorf("run %d (%s): lib:toy:compile %s, want %s", i+1, s.what, got, s.want)
		}
	}
}

// TestReadableMaterialKeysOnlyWhenRead: readable key material the plan gives enters the key only
// for a run that reported reading it; a new plan with another value then re-runs, and the old
// value back replays.
func TestReadableMaterialKeysOnlyWhenRead(t *testing.T) {
	for _, read := range []bool{true, false} {
		reads := "env:TOY_READ"
		if read {
			reads += ",material:names"
		}
		w := newWS(t, []string{"toy"}, withEnv("JK_TOY_READS="+reads, "JK_TOY_READABLE=names=abc"))
		lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "pub fn a\n"})
		env := map[string]string{"TOY_READ": "a"}
		if r := w.runWith(w.plan(lib), env); !r.Success {
			t.Fatal(statuses(r))
		}
		p := w.plan(lib)
		p.Graph.Node("lib:toy:compile").Data.(*PlannedAction).Key.Readable[0].Value = ptr("xyz")
		want := map[string]string{"lib:toy:compile": "cache-hit"}
		if read {
			want["lib:toy:compile"] = "succeeded"
		}
		if got := statuses(w.runWith(p, env)); !reflect.DeepEqual(got, want) {
			t.Errorf("read=%v: another readable value: %v, want %v", read, got, want)
		}
	}
}

// TestReadsRefuseAFileChangedDuringTheRun: a file the run reports reading that changed after it
// started may hold what the run did not see, so its key is refused (the result is not stored);
// one older than the start is keyed by content, an absent one as absent, and a path under the
// workspace by its workspace spelling.
func TestReadsRefuseAFileChangedDuringTheRun(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "data", "late.txt")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	x := &Executor{opts: RunOptions{LookupEnv: func(string) (string, bool) { return "", false }}}
	pa := &PlannedAction{Root: root, Dir: filepath.Join(root, "m")}
	pa.ID = "m:t"
	rs := &protocol.ExecReads{Files: []string{file, filepath.Join(root, "gone.txt")}}
	fi, _ := os.Stat(file)
	if _, why := x.readsWith(pa, action.Spec{}, rs, fi.ModTime().Add(-time.Second)); !strings.Contains(why, "data/late.txt changed while m:t ran") {
		t.Errorf("a file changed after the start: why %q", why)
	}
	spec, why := x.readsWith(pa, action.Spec{}, rs, fi.ModTime().Add(time.Second))
	if why != "" {
		t.Fatalf("a file older than the start: why %q", why)
	}
	if spec.Inputs["read:gone.txt"] != "absent" || spec.Inputs["read:data/late.txt"] == "" || spec.Env["X"] != "" {
		t.Errorf("inputs %v", spec.Inputs)
	}
	if !spec.HostOnly {
		t.Error("a key over read sets is shared")
	}
}

func ptr(s string) *string { return &s }

// TestReadSetsValueEachFileOncePerLookup: the read sets of one key mostly name the same files;
// one lookup values each file once, whatever the number of sets, and a later lookup values it
// again (an action earlier in the job may have written it).
func TestReadSetsValueEachFileOncePerLookup(t *testing.T) {
	root := t.TempDir()
	shared := filepath.Join(root, "shared.txt")
	if err := os.WriteFile(shared, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	x := &Executor{opts: RunOptions{LookupEnv: func(k string) (string, bool) { return k, true }}}
	pa := &PlannedAction{Root: root, Dir: root}
	sets := []*protocol.ExecReads{
		{Env: []string{"A"}, Files: []string{shared}},
		{Env: []string{"B"}, Files: []string{shared}},
		{Env: []string{"C"}, Files: []string{shared}},
	}
	before := readsValued.Load()
	memo := readMemo{}
	for _, rs := range sets {
		if _, why := x.readsWithMemo(pa, action.Spec{}, rs, time.Time{}, memo); why != "" {
			t.Fatal(why)
		}
	}
	if n := readsValued.Load() - before; n != 1 {
		t.Errorf("one lookup over %d sets naming one file valued it %d times", len(sets), n)
	}
	before = readsValued.Load()
	if _, why := x.readsWithMemo(pa, action.Spec{}, sets[0], time.Time{}, readMemo{}); why != "" || readsValued.Load()-before != 1 {
		t.Errorf("a second lookup did not value the file again")
	}
}

// TestReadSetLookupSeesEveryChange: the stat shortcuts of a lookup (the digest memo, the listing
// memo) never answer for what moved between runs: a read file rewritten with the same size and its
// old modification time put back, inside its file system's window and after it was remembered; a
// variable the set read changing value or going unset; a name added to a listed directory.
func TestReadSetLookupSeesEveryChange(t *testing.T) {
	defer filesum.SetRacyWindow(-1)()
	root := t.TempDir()
	w := fstamp.Probe(root)
	file := filepath.Join(root, "data", "golden.txt")
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(s string, at time.Time) {
		t.Helper()
		if err := os.WriteFile(file, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
		if !at.IsZero() {
			if err := os.Chtimes(file, at, at); err != nil {
				t.Fatal(err)
			}
		}
	}
	env := map[string]string{"READ": "a"}
	x := &Executor{opts: RunOptions{LookupEnv: func(k string) (string, bool) { v, ok := env[k]; return v, ok }}}
	pa := &PlannedAction{Root: root, Dir: root}
	rs := &protocol.ExecReads{Env: []string{"READ"}, Files: []string{file}, Dirs: []protocol.ReadDir{{Path: dir}}}
	key := func() action.Key {
		t.Helper()
		spec, why := x.readsWithMemo(pa, action.Spec{}, rs, time.Time{}, readMemo{})
		if why != "" {
			t.Fatal(why)
		}
		return spec.Key
	}
	write("aaaa", time.Time{})
	fi, _ := os.Stat(file)
	mtime := fi.ModTime()
	k1 := key()
	write("bbbb", mtime) // inside the window: same size, same time
	k2 := key()
	if k2 == k1 {
		t.Fatal("a same-size rewrite inside the window kept the key")
	}
	time.Sleep(min(w, 2*time.Second) + 50*time.Millisecond)
	if key() != k2 {
		t.Fatal("an unchanged file moved the key")
	}
	listed := listingsRead.Load()
	if key() != k2 {
		t.Fatal("unchanged again moved the key")
	}
	if listingsRead.Load() != listed {
		t.Error("an unchanged directory, past its window, was listed again")
	}
	write("cccc", mtime) // remembered by now: the change time still moves
	k3 := key()
	if k3 == k2 {
		t.Fatal("a same-size rewrite of a remembered file kept the key")
	}
	env["READ"] = "b"
	k4 := key()
	if k4 == k3 {
		t.Fatal("the variable read changed and the key did not")
	}
	delete(env, "READ")
	if k5 := key(); k5 == k4 || k5 == k3 {
		t.Fatal("the variable read went unset and the key did not move")
	}
	env["READ"] = "b"
	if err := os.WriteFile(filepath.Join(dir, "new.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if key() == k4 {
		t.Fatal("a name added to the listed directory kept the key")
	}
}

// TestInterfaceInputReadByContent: an action that takes an input by interface keeps its result
// through a change the interface does not show, unless its run said it depended on the whole
// input (ExecReads.Inputs): then that change runs it again.
func TestInterfaceInputReadByContent(t *testing.T) {
	for _, tc := range []struct {
		what, reads string
		body, api   string // the dependent's status after a change of lib's body, and of its API
	}{
		{"by interface", "input:nothing", "cache-hit", "succeeded"},
		{"by content", "input:lib:toy:compile", "succeeded", "succeeded"},
	} {
		t.Run(tc.what, func(t *testing.T) {
			w := newWS(t, []string{"toy"}, withEnv("JK_TOY_READS="+tc.reads))
			lib, app := libApp(w, "toy")
			run := func(what, want string) {
				t.Helper()
				r := w.run(context.Background(), w.plan(lib, app))
				if !r.Success {
					t.Fatalf("%s: %v", what, statuses(r))
				}
				if got := statuses(r)["app:toy:compile"]; got != want {
					t.Errorf("%s: app:toy:compile %s, want %s", what, got, want)
				}
			}
			run("first run", "succeeded")
			run("the same again", "cache-hit")
			w.write("lib", "src/body.txt", "a line that is not of the API\n")
			run("the body changed", tc.body)
			run("unchanged", "cache-hit")
			w.write("lib", "src/body.txt", "pub fn more\n")
			run("the API changed", tc.api)
		})
	}
}
