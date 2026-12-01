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
	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/protocol"
)

// runWith is w.run with the job's environment given by env.
func (w *ws) runWith(p *Plan, env map[string]string) *sched.Result {
	w.t.Helper()
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	r, err := w.m.Run(context.Background(), w.s, "job", p, RunOptions{Sink: w, LookupEnv: lookup}, nil, sched.KeepGoing)
	if err != nil {
		w.t.Fatal(err)
	}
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
