package refactor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/mcp/tools"
)

// onDisk is every file under root with its mode, and every directory.
func onDisk(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == root {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			out[rel+"/"] = ""
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out[rel] = fmt.Sprintf("%v %q", info.Mode(), b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// everyKind is a tree and a write over it of every kind: an edit (CRLF with a byte order mark, a
// script's mode, bytes that are no UTF-8), a move with an edit into new directories, a move
// alone, a new file and a deletion.
func everyKind(t *testing.T) (root string, cs []fileChange) {
	t.Helper()
	root = t.TempDir()
	before := map[string]string{
		"a.x": "\ufeffone\r\ntwo\r\n", "bin/run": "#!/bin/sh\nold\n", "latin.x": "caf\xe9 old\n",
		"p/Old.x": "class Old\n", "p/Plain.x": "plain\n", "gone.x": "gone\n", "bystander.x": "me\n",
	}
	writeFiles(t, root, before)
	if err := os.Chmod(filepath.Join(root, "bin/run"), 0o755); err != nil {
		t.Fatal(err)
	}
	edit := func(p, to, text string) fileChange {
		return fileChange{path: p, to: to, old: []byte(before[p]), text: []byte(text)}
	}
	return root, []fileChange{
		edit("a.x", "a.x", "\ufeffone\r\n2\r\n"), edit("bin/run", "bin/run", "#!/bin/sh\nnew\n"), edit("latin.x", "latin.x", "caf\xe9 new\n"),
		edit("p/Old.x", "q/r/New.x", "class New\n"), edit("p/Plain.x", "p/Moved.x", "plain\n"), edit("gone.x", "", ""),
		{to: "s/fresh.x", text: []byte("fresh\n")},
	}
}

// killed is the panic a test stops a writer by: nothing of it runs after, as after a kill.
type killed struct{}

// stopAt is a writer that stops at its n-th step (from 0) by stop; ran counts the steps.
func stopAt(n int, ran *int, stop func() error) writer {
	return writer{step: func(string, string) error {
		*ran++
		if *ran-1 == n {
			return stop()
		}
		return nil
	}}
}

// A write that fails at any step leaves the tree as it was, says which file and why, and leaves no
// record; a write killed at any step (undoing one that failed included) leaves each file with its
// old or its whole new text, and the next refactoring puts all of them back and says so.
func TestWriteStoppedAtEveryStep(t *testing.T) {
	root, cs := everyKind(t)
	before, state := onDisk(t, root), t.TempDir()
	ran := 0
	u, err := stopAt(-1, &ran, nil).write(root, state, cs)
	steps := ran
	if err != nil {
		t.Fatal(err)
	}
	after := onDisk(t, root)
	for p, want := range map[string]string{
		"a.x": `"\ufeffone\r\n2\r\n"`, "latin.x": `"caf\xe9 new\n"`, "q/r/New.x": `"class New\n"`, "p/Moved.x": `"plain\n"`, "s/fresh.x": `"fresh\n"`,
	} {
		if !strings.HasSuffix(after[p], want) {
			t.Errorf("%s: %s, want %s", p, after[p], want)
		}
	}
	if runtime.GOOS != "windows" && !strings.HasPrefix(after["bin/run"], "-rwxr-xr-x") {
		t.Errorf("bin/run: %s, want its mode kept", after["bin/run"])
	}
	for _, p := range []string{"gone.x", "p/Old.x", "p/Plain.x"} {
		if _, ok := after[p]; ok {
			t.Errorf("%s is still there", p)
		}
	}
	if len(after) != len(before)-1+4 { // gone.x; q, q/r, s and the new file
		t.Errorf("left beside the files: %v", slices.Sorted(maps.Keys(after)))
	}
	if r := u.undo(); !r.whole() || !maps.Equal(onDisk(t, root), before) {
		t.Fatalf("undone (%s): %v", r.said(), onDisk(t, root))
	}
	if ents, _ := os.ReadDir(state); len(ents) != 0 {
		t.Errorf("records left: %v", ents)
	}

	full := errors.New("no space left on device")
	for n := range steps {
		t.Run(fmt.Sprintf("fails at %d", n), func(t *testing.T) {
			root, cs := everyKind(t)
			state, ran := t.TempDir(), 0
			_, err := stopAt(n, &ran, func() error { return full }).write(root, state, cs)
			var r *refusal
			if !errors.As(err, &r) || !strings.Contains(r.msg, "no space left on device") || !strings.HasPrefix(r.msg, "Nothing was ") {
				t.Errorf("answered %v", err)
			}
			if got := onDisk(t, root); !maps.Equal(got, before) {
				t.Errorf("the tree: %v", got)
			}
			if ents, _ := os.ReadDir(state); len(ents) != 0 {
				t.Errorf("records left: %v", ents)
			}
		})
	}
	// Killed at step n; or failing at step k, and killed at each step of the undo after it.
	kill := func(t *testing.T, fail, n int) (reached bool) {
		root, cs := everyKind(t)
		state, ran := t.TempDir(), 0
		w := writer{step: func(string, string) error {
			ran++
			switch ran - 1 {
			case fail:
				return full
			case n:
				panic(killed{})
			}
			return nil
		}}
		func() {
			defer func() {
				if x := recover(); x != nil {
					if _, ok := x.(killed); !ok {
						panic(x)
					}
					reached = true
				}
			}()
			_, _ = w.write(root, state, cs)
		}()
		if !reached {
			return false
		}
		cut := onDisk(t, root)
		changed := false
		for p, was := range before {
			if got, ok := cut[p]; got != was {
				changed = true
				if now, still := after[p]; ok != still || got != now {
					t.Errorf("cut short, %s is %s: neither its old text nor its new", p, got)
				}
			}
		}
		said := strings.Join(recoverUndone(root, state), "\n")
		if got := onDisk(t, root); !maps.Equal(got, before) {
			t.Errorf("recovered (%s): %v", said, got)
		}
		if changed && !strings.Contains(said, "was cut short before it was proven") {
			t.Errorf("says nothing of it: %q", said)
		}
		if again := recoverUndone(root, state); len(again) != 0 {
			t.Errorf("said twice: %v", again)
		}
		return true
	}
	for n := range steps {
		t.Run(fmt.Sprintf("killed at %d", n), func(t *testing.T) {
			if !kill(t, -1, n) {
				t.Error("not killed")
			}
		})
	}
	t.Run("killed undoing", func(t *testing.T) {
		for n := steps; kill(t, steps-1, n); n++ {
		}
	})
	t.Run("killed after the write, the proof running", func(t *testing.T) {
		root, cs := everyKind(t)
		state := t.TempDir()
		if _, err := (writer{}).write(root, state, cs); err != nil {
			t.Fatal(err)
		}
		said := strings.Join(recoverUndone(root, state), "\n")
		if got := onDisk(t, root); !maps.Equal(got, before) || !strings.Contains(said, "its 7 files were put back") {
			t.Errorf("recovered (%s): %v", said, got)
		}
		// What it had written is kept, in the directory the answer names.
		dirs, _ := filepath.Glob(filepath.Join(state, keptPrefix+"*"))
		if len(dirs) != 1 || !strings.Contains(said, dirs[0]) {
			t.Fatalf("kept %v, said %s", dirs, said)
		}
		if got := onDisk(t, dirs[0]); !strings.Contains(fmt.Sprint(got), `class New`) || !strings.Contains(fmt.Sprint(got), `class Old`) {
			t.Errorf("kept %v", got)
		}
	})
}

// After a kill, a file someone wrote since is not touched, nor any other of that write; the answer
// names it, what still reads as the write left it and where the texts before are.
func TestRecoverLeavesALaterEdit(t *testing.T) {
	root, cs := everyKind(t)
	state := t.TempDir()
	if _, err := (writer{}).write(root, state, cs); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, root, map[string]string{"q/r/New.x": "my new work\n"})
	after := onDisk(t, root)
	said := strings.Join(recoverUndone(root, state), "\n")
	if got := onDisk(t, root); !maps.Equal(got, after) {
		t.Errorf("the tree was touched: %v", got)
	}
	dirs, _ := filepath.Glob(filepath.Join(state, keptPrefix+"*"))
	if len(dirs) != 1 {
		t.Fatalf("kept %v", dirs)
	}
	for _, w := range []string{"Nothing was put back, as someone changed p/Old.x (q/r/New.x changed since)", "still as it wrote: a.x, bin/run", dirs[0]} {
		if !strings.Contains(said, w) {
			t.Errorf("lacks %q:\n%s", w, said)
		}
	}
}

// Undoing leaves what someone saved since the write, at an edited file or a moved one's new path,
// restores the rest, and says which it left, why, and where the texts before are.
func TestUndoLeavesALaterSave(t *testing.T) {
	for _, tc := range []struct {
		name, saved, left string
	}{
		{"an edited file", "a.x", "a.x (it changed since)"},
		{"a moved file's new path", "q/r/New.x", "p/Old.x (q/r/New.x changed since)"},
		{"a new file", "s/fresh.x", "s/fresh.x (it changed since)"},
		{"a deleted file's path", "gone.x", "gone.x (it changed since)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, cs := everyKind(t)
			before, state := onDisk(t, root), t.TempDir()
			u, err := writer{}.write(root, state, cs)
			if err != nil {
				t.Fatal(err)
			}
			writeFiles(t, root, map[string]string{tc.saved: "my new work\n"})
			r := u.undo()
			got := onDisk(t, root)
			if !strings.HasSuffix(got[tc.saved], `"my new work\n"`) {
				t.Errorf("%s reads %s", tc.saved, got[tc.saved])
			}
			if r.whole() || !strings.Contains(r.said(), "every file was restored but "+tc.left) || !strings.Contains(r.said(), r.dir) {
				t.Errorf("said %q", r.said())
			}
			for p, was := range before {
				if p != tc.saved && got[p] != was && !strings.HasPrefix(tc.left, p) {
					t.Errorf("%s reads %s, want %s", p, got[p], was)
				}
			}
			if kept := fmt.Sprint(onDisk(t, r.dir)); !strings.Contains(kept, `class Old`) || !strings.Contains(kept, manifest) {
				t.Errorf("kept %s", kept)
			}
			if w := u.written(); tc.saved != "gone.x" && !slices.Equal(w, []string{tc.saved}) {
				t.Errorf("written %v, want the one left", w)
			}
		})
	}
}

// An undo that cannot put a file back says so with the reason and where its text is, and does not
// call the write undone.
func TestUndoThatFailsNamesTheOriginals(t *testing.T) {
	root, cs := everyKind(t)
	state := t.TempDir()
	w := writer{step: func(step, p string) error {
		if step == "restore" && p == "a.x" {
			return &fs.PathError{Op: "open", Path: p, Err: fs.ErrPermission}
		}
		return nil
	}}
	u, err := w.write(root, state, cs)
	if err != nil {
		t.Fatal(err)
	}
	r := u.undo()
	if r.whole() || !strings.Contains(r.said(), "every file was restored but a.x (permission denied)") || !strings.Contains(r.said(), r.dir) {
		t.Errorf("said %q", r.said())
	}
	if got := u.written(); !slices.Equal(got, []string{"a.x"}) {
		t.Errorf("written %v, want a.x", got)
	}
	if b, err := os.ReadFile(filepath.Join(r.dir, "f0-a.x")); err != nil || string(b) != "\ufeffone\r\ntwo\r\n" {
		t.Errorf("the original: %q, %v", b, err)
	}
}

// A write refuses, naming the file and why, and changes nothing, when a file is not the one
// planned, cannot be written over safely, or a new path is taken: before the write, or while it
// runs.
func TestWriteRefuses(t *testing.T) {
	put := func(p, text string) func(t *testing.T, root string) {
		return func(t *testing.T, root string) { writeFiles(t, root, map[string]string{p: text}) }
	}
	for _, tc := range []struct {
		name   string
		during string // the step to do it at ("": before the write)
		at     string
		do     func(t *testing.T, root string)
		want   string
	}{
		{"changed", "", "", put("latin.x", "mine\n"), "latin.x changed since its facts were read"},
		{"gone", "", "", func(t *testing.T, root string) { os.Remove(filepath.Join(root, "latin.x")) }, "latin.x is gone since its facts were read"},
		{"read-only", "", "", func(t *testing.T, root string) { os.Chmod(filepath.Join(root, "latin.x"), 0o444) }, "latin.x is read-only"},
		{"a symbolic link", "", "", func(t *testing.T, root string) {
			fn := filepath.Join(root, "latin.x")
			if err := errors.Join(os.Rename(fn, fn+".real"), os.Symlink("latin.x.real", fn)); err != nil {
				t.Skip("no symbolic links here:", err)
			}
		}, "latin.x is a symbolic link"},
		{"a move's target taken", "", "", put("q/r/New.x", "precious\n"), "q/r/New.x exists already"},
		{"a new file's path taken", "", "", put("s/fresh.x", "precious\n"), "s/fresh.x exists already"},
		{"changed while writing", "commit", "latin.x", put("latin.x", "mine\n"), "latin.x changed since its facts were read, so every file was restored"},
		{"changed while moving", "moved", "p/Old.x", put("p/Old.x", "mine\n"), "p/Old.x changed since its facts were read"},
		{"a move's target taken while writing", "commit", "p/Old.x", put("q/r/New.x", "precious\n"), "q/r/New.x exists already"},
		{"a new file's path taken while writing", "commit", "s/fresh.x", put("s/fresh.x", "precious\n"), "s/fresh.x exists already"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, cs := everyKind(t)
			want := map[string]string{}
			w := writer{step: func(step, p string) error {
				if step == tc.during && p == tc.at {
					tc.do(t, root)
				}
				return nil
			}}
			// The tree the refusal must leave: the one before, with what was done to it.
			twin, _ := everyKind(t)
			tc.do(t, twin)
			want = onDisk(t, twin)
			if tc.during == "" {
				tc.do(t, root)
			}
			_, err := w.write(root, t.TempDir(), cs)
			var r *refusal
			if !errors.As(err, &r) || !strings.Contains(r.msg, tc.want) {
				t.Errorf("answered %v, want %q", err, tc.want)
			}
			if got := onDisk(t, root); !maps.Equal(got, want) {
				t.Errorf("the tree: %v\nwant %v", got, want)
			}
		})
	}
}

// A move that changes only a name's case works where the file system takes both names for one file,
// and is undone. A hard link stands for such a file system: both names are one file.
func TestMoveChangingCaseOnly(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeFiles(t, root, map[string]string{"p/Foo.x": "class Foo\n", "a/x.x": "x\n"})
	if !exists(root, "p/FOO.x") {
		if err := os.Link(filepath.Join(root, "p/Foo.x"), filepath.Join(root, "p/FOO.x")); err != nil {
			t.Skip("no hard links here:", err)
		}
	}
	if taken(root, "p/Foo.x", "p/FOO.x") {
		t.Error("p/FOO.x is said to be another file")
	}
	u, err := writer{}.write(root, state, []fileChange{{path: "p/Foo.x", to: "p/FOO.x", old: []byte("class Foo\n"), text: []byte("class FOO\n")}})
	if err != nil {
		t.Fatal(err)
	}
	names := func() (out []string) {
		ents, _ := os.ReadDir(filepath.Join(root, "p"))
		for _, e := range ents {
			b, _ := os.ReadFile(filepath.Join(root, "p", e.Name()))
			out = append(out, e.Name()+" "+string(b))
		}
		return out
	}
	if got := names(); !slices.Equal(got, []string{"FOO.x class FOO\n"}) {
		t.Errorf("moved: %q", got)
	}
	if r := u.undo(); !r.whole() || !slices.Equal(names(), []string{"Foo.x class Foo\n"}) {
		t.Errorf("undone (%s): %q", r.said(), names())
	}
	// A directory that differs by case only, on a file system that tells them apart.
	if exists(root, "A") {
		t.Skip("this file system ignores case")
	}
	if _, err := (writer{}).write(root, state, []fileChange{{path: "a/x.x", to: "A/x.x", old: []byte("x\n"), text: []byte("x\n")}}); err != nil {
		t.Fatal(err)
	}
	if !exists(root, "A/x.x") || exists(root, "a/x.x") {
		t.Errorf("A/x.x: %v", onDisk(t, root))
	}
}

// Refactorings of two workspaces run beside each other; two of one take turns, in one jkd or in
// two of one home, and a cancelled wait ends.
func TestTurns(t *testing.T) {
	state := t.TempDir()
	e, other := New(Config{StateDir: state}), New(Config{StateDir: state})
	ctx := context.Background()
	done, err := e.turn(ctx, "/a")
	if err != nil {
		t.Fatal(err)
	}
	doneB, err := e.turn(ctx, "/b")
	if err != nil {
		t.Fatal(err)
	}
	doneB()
	for name, x := range map[string]*Engine{"this jkd": e, "another": other} {
		cctx, cancel := context.WithCancel(ctx)
		defer cancel()
		got := make(chan error, 1)
		go func() {
			_, err := x.turn(cctx, "/a")
			got <- err
		}()
		select {
		case err := <-got:
			t.Errorf("%s: did not wait (%v)", name, err)
			continue
		case <-time.After(20 * time.Millisecond):
		}
		cancel()
		if err := <-got; !errors.Is(err, context.Canceled) {
			t.Errorf("%s: the cancelled wait: %v", name, err)
		}
	}
	done()
	for _, x := range []*Engine{e, other} {
		done, err := x.turn(ctx, "/a")
		if err != nil {
			t.Fatal(err)
		}
		done()
	}
}

// failingGraphs answers its views in turn, then err.
type failingGraphs struct {
	views []graphsvc.View
	err   error
}

func (g *failingGraphs) Settled(context.Context, string) (graphsvc.View, error) {
	if len(g.views) == 0 {
		return graphsvc.View{}, g.err
	}
	v := g.views[0]
	g.views = g.views[1:]
	return v, nil
}

// The files a delete, a move or a pull up writes are the ones it planned: one saved between the plan
// and the write refuses it and keeps the save; one saved while the build runs is kept when the
// build fails, and the answer says so.
func TestProvenKeepsLaterSaves(t *testing.T) {
	for _, tc := range []struct {
		name          string
		before, built bool // saved before the write; while the build runs
		want          string
	}{
		{"before the write", true, false, "a.x changed since its facts were read"},
		{"while it builds", false, true, "so every file was restored but a.x (it changed since)"},
		{"never", false, false, "after the move the build failed, so every file was restored."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeFiles(t, root, map[string]string{"a.x": "one\n", "b.x": "two\n"})
			save := func() { writeFiles(t, root, map[string]string{"a.x": "my new work\n"}) }
			jobs := &scriptedJobs{script: []testRun{{status: "failed"}}}
			hooked := &savingJobs{scriptedJobs: jobs}
			if tc.built {
				hooked.save = save
			}
			if tc.before {
				save()
			}
			e := New(Config{Graphs: &failingGraphs{}, Jobs: hooked, Journal: scriptedJournal{jobs: jobs}, StateDir: t.TempDir()}).newCall()
			_, err := e.proven(context.Background(), tools.RefactorRequest{}, []fileChange{
				{path: "a.x", to: "a.x", old: []byte("one\n"), text: []byte("1\n")}, {path: "b.x", to: "b.x", old: []byte("two\n"), text: []byte("2\n")},
			}, false, check{v: graphsvc.View{Root: root}, what: "the move"})
			var r *refusal
			if !errors.As(err, &r) || !strings.Contains(r.msg, tc.want) {
				t.Errorf("answered %v, want %q", err, tc.want)
			}
			want := "one\n"
			if tc.before || tc.built {
				want = "my new work\n"
			}
			if a, b := readTree(t, root, "a.x"), readTree(t, root, "b.x"); a != want || b != "two\n" {
				t.Errorf("a.x %q, b.x %q", a, b)
			}
		})
	}
}

// savingJobs saves a file when a job starts, as an editor may.
type savingJobs struct {
	*scriptedJobs
	save func()
}

func (j *savingJobs) Submit(ctx context.Context, spec tools.JobSpec) (int64, error) {
	if j.save != nil {
		j.save()
	}
	return j.scriptedJobs.Submit(ctx, spec)
}

// A delete that built but whose graph could not be read after it says that check did not run.
func TestDeleteSaysTheGraphWasNotChecked(t *testing.T) {
	tr, g := shapes(t)
	jobs := &scriptedJobs{script: []testRun{{status: "succeeded"}, {status: "succeeded"}}}
	graphs := &failingGraphs{views: []graphsvc.View{{Graph: g, Root: tr.root, Members: []graphsvc.Member{{Dir: "."}}, Refactor: langRules}}, err: errors.New("the graph's file is locked")}
	e := New(Config{Graphs: graphs, Jobs: jobs, Journal: scriptedJournal{jobs: jobs}, StateDir: t.TempDir()})
	res, err := e.Refactor(context.Background(), tools.RefactorRequest{Op: "delete", Dir: tr.root, Address: "Sq.grow"})
	if err != nil || res.IsError {
		t.Fatalf("%v %s", err, res.Text)
	}
	if !strings.Contains(res.Text, "Not checked: whether the graph still finds") || !strings.Contains(res.Text, "the graph's file is locked") {
		t.Errorf("says %s", res.Text)
	}
}
