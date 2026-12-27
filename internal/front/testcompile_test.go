package front

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/protocol"
)

// fakeJobs is a job registry whose jobs run until settled or cancelled.
type fakeJobs struct {
	mu        sync.Mutex
	next      int64
	live      map[int64]tools.JobSpec
	cancelled []int64
	submitted []tools.JobSpec
}

func (f *fakeJobs) JobKinds() []string { return []string{"build"} }
func (f *fakeJobs) Submit(_ context.Context, s tools.JobSpec) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	f.live[f.next] = s
	f.submitted = append(f.submitted, s)
	return f.next, nil
}
func (f *fakeJobs) Wait(context.Context, int64) error              { return nil }
func (f *fakeJobs) Progress(int64) (tools.JobProgress, bool)       { return tools.JobProgress{}, false }
func (f *fakeJobs) CancelDir(context.Context, string) (int, error) { return 0, nil }
func (f *fakeJobs) Cancel(_ context.Context, id int64) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelled = append(f.cancelled, id)
	delete(f.live, id)
	return true, nil
}
func (f *fakeJobs) Live() []tools.JobRow {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []tools.JobRow
	for id := range f.live {
		out = append(out, tools.JobRow{Job: id})
	}
	return out
}
func (f *fakeJobs) settle(id int64) { f.mu.Lock(); delete(f.live, id); f.mu.Unlock() }

// The background compile starts once jkd is idle, yields to any other job (cancelled at once),
// starts again when jkd is idle again, and asks for the test stage skipped.
func TestTestCompilesYield(t *testing.T) {
	jobs := &fakeJobs{live: map[int64]tools.JobSpec{}}
	tc := newTestCompiles(jobs, nil, func() []string { return []string{"x:test"} }, slog.New(slog.DiscardHandler))
	tc.poll, tc.idleFor = time.Millisecond, 5*time.Millisecond
	asker := map[string]string{"GOFLAGS": "-tags=a"}
	tc.envOf = func(root string) map[string]string { return map[string]map[string]string{"/ws": asker}[root] }
	user, _ := jobs.Submit(context.Background(), tools.JobSpec{Kind: "build"}) // a build is running
	line := tc.ensure("/ws", map[string][]string{"impl": {"impl/src/test/A.x", "impl/src/test/B.x"}}, nil)
	if !strings.Contains(line, "started compiling the tests of 1 member") || !strings.Contains(line, "2 files") {
		t.Errorf("first line: %s", line)
	}
	time.Sleep(30 * time.Millisecond)
	if n := len(jobs.submitted); n != 1 {
		t.Fatalf("it started while a build ran: %d submits", n)
	}
	jobs.settle(user)
	waitUntil(t, "the background compile", func() bool { jobs.mu.Lock(); defer jobs.mu.Unlock(); return len(jobs.submitted) == 2 })
	if s := jobs.submitted[1]; s.Kind != "build" || len(s.Members) != 1 || s.Members[0] != "impl" || len(s.SkipKinds) != 1 || s.SkipKinds[0] != "x:test" || s.Workers != testCompileWorkers ||
		!maps.Equal(s.Env, asker) || !s.Own { // jkd's own job: it never uploads (protocol.TriggerJkd) // the graph's environment (its last asker's), as the fresh compile
		t.Errorf("its job: %+v", s)
	}
	if line := tc.ensure("/ws", map[string][]string{"impl": {"a", "b"}}, nil); !strings.Contains(line, "is compiling") {
		t.Errorf("while it runs: %s", line)
	}
	// A build arrives: the background compile is cancelled, then started again once idle.
	user2, _ := jobs.Submit(context.Background(), tools.JobSpec{Kind: "build"})
	waitUntil(t, "the cancel", func() bool {
		jobs.mu.Lock()
		defer jobs.mu.Unlock()
		return len(jobs.cancelled) == 1 && jobs.cancelled[0] == 2
	})
	jobs.settle(user2)
	waitUntil(t, "the restart", func() bool { jobs.mu.Lock(); defer jobs.mu.Unlock(); return len(jobs.submitted) == 4 })
	jobs.settle(4)
	waitUntil(t, "the end", func() bool {
		tc.mu.Lock()
		defer tc.mu.Unlock()
		return !tc.runs["/ws"].ended.IsZero()
	})
	if r := tc.runs["/ws"]; r.yields != 1 {
		t.Errorf("yields %d", r.yields)
	}
	// The same files again soon: not tried again, and the answer says how to make them exact.
	if line := tc.ensure("/ws", map[string][]string{"impl": {"a", "b"}}, nil); !strings.Contains(line, "jk build without -S") {
		t.Errorf("after it: %s", line)
	}
}

// passingJournal says every job passed.
type passingJournal struct{ tools.Journal }

func (passingJournal) FindJob(_ context.Context, id int64) (tools.Run, bool, error) {
	return tools.Run{Job: id, BuildNumber: id, Status: "succeeded"}, true, nil
}

// Files a passing background compile left without facts are compiled by no build: they start no
// other compile, and the answer adds nothing about them.
func TestTestCompilesStopForFilesNoBuildCompiles(t *testing.T) {
	jobs := &fakeJobs{live: map[int64]tools.JobSpec{}}
	tc := newTestCompiles(jobs, passingJournal{}, func() []string { return []string{"x:test"} }, slog.New(slog.DiscardHandler))
	tc.poll, tc.idleFor = time.Millisecond, time.Millisecond
	tc.ensure("/ws", map[string][]string{"a": {"a/T.x", "a/package-info.x"}, "b": {"b/T.x"}}, nil)
	waitUntil(t, "the compile", func() bool { jobs.mu.Lock(); defer jobs.mu.Unlock(); return len(jobs.submitted) == 1 })
	jobs.settle(1)
	waitUntil(t, "the end", func() bool { tc.mu.Lock(); defer tc.mu.Unlock(); return !tc.runs["/ws"].ended.IsZero() })
	if line := tc.ensure("/ws", map[string][]string{"a": {"a/package-info.x"}}, nil); line != "" {
		t.Errorf("a file no build compiles: %q", line)
	}
	time.Sleep(10 * time.Millisecond)
	if n := len(jobs.submitted); n != 1 {
		t.Errorf("submits %d, want 1", n)
	}
	// A new file is another matter.
	if line := tc.ensure("/ws", map[string][]string{"a": {"a/package-info.x", "a/New.x"}}, nil); !strings.Contains(line, "started compiling") {
		t.Errorf("a new file: %q", line)
	}
}

// A build an agent asks for while the background compile of the same members runs is a job of
// its own: it runs the tests the background compile skips (a dedup by members alone would hand
// it the compile's verdict, with no test run), and it cancels the background compile. A publish
// is the same: never merged into it, and the background compile yields to it.
func TestBackgroundCompileIsNotTheAgentsBuild(t *testing.T) {
	bg := &protocol.BuildRequest{Members: []string{"impl"}, SkipKinds: []string{"java:test"}}
	if sameRequest(bg, &protocol.BuildRequest{Members: []string{"impl"}}) {
		t.Errorf("an agent's build of impl is the background compile of impl's tests")
	}
	if sameRequest(&protocol.BuildRequest{Publish: &protocol.PublishRequest{DryRun: true}}, &protocol.BuildRequest{Publish: &protocol.PublishRequest{}}) {
		t.Errorf("a publish dry run is the same job as an upload")
	}
	if !sameRequest(bg, &protocol.BuildRequest{Members: []string{"impl"}, SkipKinds: []string{"java:test"}}) {
		t.Errorf("the same request is not the same")
	}
	jobs := &fakeJobs{live: map[int64]tools.JobSpec{}}
	tc := newTestCompiles(jobs, nil, func() []string { return []string{"x:test"} }, slog.New(slog.DiscardHandler))
	tc.poll, tc.idleFor = time.Millisecond, 5*time.Millisecond
	tc.ensure("/ws", map[string][]string{"impl": {"impl/src/test/A.x"}}, nil)
	waitUntil(t, "the background compile", func() bool { jobs.mu.Lock(); defer jobs.mu.Unlock(); return len(jobs.submitted) == 1 })
	pub, _ := jobs.Submit(context.Background(), tools.JobSpec{Kind: "publish", Publish: &tools.PublishSpec{}})
	waitUntil(t, "the background compile to yield", func() bool {
		jobs.mu.Lock()
		defer jobs.mu.Unlock()
		return len(jobs.cancelled) == 1
	})
	jobs.mu.Lock()
	cancelled, publishLive := jobs.cancelled[0], jobs.live[pub].Kind == "publish"
	jobs.mu.Unlock()
	if cancelled != 1 || !publishLive {
		t.Errorf("cancelled %d (want the background compile, 1); publish still live: %v", cancelled, publishLive)
	}
	time.Sleep(30 * time.Millisecond) // the publish runs: the background compile waits
	jobs.mu.Lock()
	n := len(jobs.submitted)
	jobs.mu.Unlock()
	if n != 2 {
		t.Errorf("the background compile started again beside the publish: %d submits", n)
	}
	jobs.settle(pub)
	waitUntil(t, "the restart after the publish", func() bool { jobs.mu.Lock(); defer jobs.mu.Unlock(); return len(jobs.submitted) == 3 })
}

// The members the question that started the compile touches are built first, in a build of
// their own; then every member. A question touching every member (or naming none) builds all at once.
func TestTestCompilesQuestionMembersFirst(t *testing.T) {
	for _, c := range []struct {
		touched func() []string
		want    [][]string
	}{
		{func() []string { return []string{"b"} }, [][]string{{"b"}, {"a", "b", "c"}}},
		{func() []string { return []string{"a", "b", "c"} }, [][]string{{"a", "b", "c"}}},
		{nil, [][]string{{"a", "b", "c"}}},
	} {
		jobs := &fakeJobs{live: map[int64]tools.JobSpec{}}
		tc := newTestCompiles(jobs, nil, func() []string { return []string{"x:test"} }, slog.New(slog.DiscardHandler))
		tc.poll, tc.idleFor = time.Millisecond, 2*time.Millisecond
		tc.ensure("/ws", map[string][]string{"a": {"a/T.x"}, "b": {"b/T.x"}, "c": {"c/T.x"}}, c.touched)
		for i, want := range c.want {
			waitUntil(t, "a build", func() bool { jobs.mu.Lock(); defer jobs.mu.Unlock(); return len(jobs.submitted) == i+1 })
			jobs.mu.Lock()
			got := jobs.submitted[i]
			jobs.mu.Unlock()
			if !slices.Equal(got.Members, want) || !slices.Equal(got.SkipKinds, []string{"x:test"}) {
				t.Errorf("build %d: members %v skip %v, want %v", i+1, got.Members, got.SkipKinds, want)
			}
			// The first of two builds the question's members alone: not their prerequisites' tests.
			if first := i+1 < len(c.want); got.MembersOnly != first {
				t.Errorf("build %d of %d: MembersOnly %v", i+1, len(c.want), got.MembersOnly)
			}
			jobs.settle(int64(i + 1))
		}
		time.Sleep(20 * time.Millisecond)
		jobs.mu.Lock()
		n := len(jobs.submitted)
		jobs.mu.Unlock()
		if n != len(c.want) {
			t.Errorf("%d builds, want %d", n, len(c.want))
		}
	}
}

// Members no build planned yet (graphsvc.View.Unplanned: hoplite's twenty of twenty-four that the
// build's -m left out) are compiled by the same background build as the uncompiled tests of built
// members, which the answer names; a run that settles without making them exact is not tried
// again soon, and the answer says how to build them.
func TestTestCompilesUnplannedMembers(t *testing.T) {
	jobs := &fakeJobs{live: map[int64]tools.JobSpec{}}
	tc := newTestCompiles(jobs, nil, func() []string { return []string{"x:test"} }, slog.New(slog.DiscardHandler))
	tc.poll, tc.idleFor = time.Millisecond, 5*time.Millisecond
	uncompiled := map[string][]string{"impl": {"impl/src/test/A.x"}}
	unplanned := map[string][]string{"ext": {"ext/src/main/E.x", "ext/src/test/T.x"}, "more": {"more/src/M.x"}}
	line := tc.ensureFor("/ws", uncompiled, unplanned, nil)
	if !strings.Contains(line, "started compiling 2 members this jk has not compiled yet and the tests of 1 more") || !strings.Contains(line, "4 files") {
		t.Errorf("first line: %s", line)
	}
	waitUntil(t, "the background compile", func() bool { jobs.mu.Lock(); defer jobs.mu.Unlock(); return len(jobs.submitted) == 1 })
	if s := jobs.submitted[0]; !slices.Equal(s.Members, []string{"ext", "impl", "more"}) || !slices.Equal(s.SkipKinds, []string{"x:test"}) {
		t.Errorf("its job: %+v", s)
	}
	if line := tc.ensureFor("/ws", uncompiled, unplanned, nil); !strings.Contains(line, "is compiling 2 members this jk has not compiled yet") {
		t.Errorf("while it runs: %s", line)
	}
	jobs.settle(1)
	waitUntil(t, "the end", func() bool {
		tc.mu.Lock()
		defer tc.mu.Unlock()
		return !tc.runs["/ws"].ended.IsZero()
	})
	if line := tc.ensureFor("/ws", uncompiled, unplanned, nil); !strings.Contains(line, "until a build of them passes (jk build -m ext,more)") {
		t.Errorf("after it: %s", line)
	}
	if n := len(jobs.submitted); n != 1 {
		t.Errorf("tried again at once: %d submits", n)
	}
}

// Facts dropped after an update of their pack (graphsvc.View.Outdated) are made anew by a compile of
// their own: that a compile of the same files passed before the drop does not say no build compiles
// them. One that ended after the drop does.
func TestTestCompilesRunAgainAfterAPackUpdate(t *testing.T) {
	jobs := &fakeJobs{live: map[int64]tools.JobSpec{}}
	tc := newTestCompiles(jobs, passingJournal{}, func() []string { return []string{"x:test"} }, slog.New(slog.DiscardHandler))
	tc.poll, tc.idleFor = time.Millisecond, 5*time.Millisecond
	unplanned := map[string][]string{"m": {"m/src/A.x"}}
	pass := func(n int) {
		t.Helper()
		waitUntil(t, "the background compile", func() bool { jobs.mu.Lock(); defer jobs.mu.Unlock(); return len(jobs.submitted) == n })
		jobs.settle(int64(n))
		waitUntil(t, "the end", func() bool {
			tc.mu.Lock()
			defer tc.mu.Unlock()
			return !tc.runs["/ws"].ended.IsZero()
		})
	}
	tc.ensureFor("/ws", nil, unplanned, nil)
	pass(1)
	if !tc.noBuild("/ws", "m/src/A.x") {
		t.Error("a passing compile that left a file without facts does not count")
	}
	dropped := tc.runs["/ws"].ended // the clock's same tick, as Windows gives two close events
	tc.outdated("/ws", dropped)
	if tc.noBuild("/ws", "m/src/A.x") {
		t.Error("the compile before the update still says no build compiles the file")
	}
	if line := tc.ensureFor("/ws", nil, unplanned, nil); !strings.Contains(line, "jkd started compiling 1 member") {
		t.Errorf("after the update: %q", line)
	}
	waitUntil(t, "the clock's next tick", func() bool { return time.Now().After(dropped) })
	pass(2)
	tc.outdated("/ws", dropped) // the same drop, seen by a later question
	if line := tc.ensureFor("/ws", nil, unplanned, nil); line != "" {
		t.Errorf("after the compile that followed the update: %q", line)
	}
}

// A background compile that did not pass, over members whose build wrote no facts (the answer's
// graphsvc.View.Unwritten), is said with its outcome; a passing one, or other members, add nothing.
func TestTestCompilesFailedOver(t *testing.T) {
	jobs := &fakeJobs{live: map[int64]tools.JobSpec{}}
	tc := newTestCompiles(jobs, nil, func() []string { return []string{"x:test"} }, slog.New(slog.DiscardHandler))
	tc.poll, tc.idleFor = time.Millisecond, 5*time.Millisecond
	tc.ensureFor("/ws", nil, map[string][]string{"gwt": {"gwt/src/E.x"}}, nil)
	if line := tc.failedOver("/ws", map[string][]string{"gwt": {"gwt/src/E.x"}}); line != "" {
		t.Errorf("before it ended: %s", line)
	}
	waitUntil(t, "the background compile", func() bool { jobs.mu.Lock(); defer jobs.mu.Unlock(); return len(jobs.submitted) == 1 })
	jobs.settle(1)
	waitUntil(t, "the end", func() bool { tc.mu.Lock(); defer tc.mu.Unlock(); return !tc.runs["/ws"].ended.IsZero() })
	if line := tc.failedOver("/ws", map[string][]string{"gwt": {"gwt/src/E.x"}}); !strings.Contains(line, "background compile of gwt did not pass (job 1 settled)") {
		t.Errorf("after it failed: %s", line)
	}
	if line := tc.failedOver("/ws", map[string][]string{"other": {"other/O.x"}}); line != "" {
		t.Errorf("for another member: %s", line)
	}
}

// A build an agent asks for joins a running job only when that job is the one asked for: every field
// of the request counts, one added later too, and the project is compared by its real path.
func TestJoinOnlyTheSameJob(t *testing.T) {
	dir := t.TempDir()
	base := func() protocol.SubmitParams {
		return protocol.SubmitParams{Verb: "build", Dir: dir, Env: map[string]string{"A": "1"}, Build: &protocol.BuildRequest{Members: []string{"impl"}, Tests: &protocol.TestSelection{Suites: []string{"unit"}}}}
	}
	if live := base(); !sameJob(live, base()) {
		t.Errorf("the same job is not the same")
	}
	// How a client writes nothing, and who asked, change nothing.
	live := base()
	live.Build.SkipKinds, live.Origin, live.Trigger, live.Detach = []string{}, "cli", "manual", false
	if !sameJob(live, base()) {
		t.Errorf("an empty list is another job")
	}
	none, empty := base(), base()
	none.Build, empty.Build = nil, &protocol.BuildRequest{}
	if !sameJob(none, empty) {
		t.Errorf("no request is not the empty one")
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err == nil {
		live := base()
		live.Dir = link
		if !sameJob(live, base()) {
			t.Errorf("the project named through a link is another job")
		}
	}
	for name, change := range map[string]func(p *protocol.SubmitParams){
		"verb": func(p *protocol.SubmitParams) { p.Verb = "test" },
		"dir":  func(p *protocol.SubmitParams) { p.Dir = filepath.Join(dir, "x") },
		"env":  func(p *protocol.SubmitParams) { p.Env = nil },
		"args": func(p *protocol.SubmitParams) { p.Args = json.RawMessage(`{"a":1}`) },
	} {
		live := base()
		change(&live)
		if sameJob(live, base()) {
			t.Errorf("another %s is the same job", name)
		}
	}
	// Each field of the request and of its test selection, set in the running job alone.
	each := func(typ reflect.Type, field func(*protocol.BuildRequest) reflect.Value) {
		for i := range typ.NumField() {
			live := base()
			f := field(live.Build).Field(i)
			f.Set(another(f))
			if sameJob(live, base()) {
				t.Errorf("a job with another %s.%s is taken for this one", typ.Name(), typ.Field(i).Name)
			}
		}
	}
	each(reflect.TypeFor[protocol.BuildRequest](), func(r *protocol.BuildRequest) reflect.Value { return reflect.ValueOf(r).Elem() })
	each(reflect.TypeFor[protocol.TestSelection](), func(r *protocol.BuildRequest) reflect.Value { return reflect.ValueOf(r.Tests).Elem() })
}

// another is a value of v's type that v does not hold.
func another(v reflect.Value) reflect.Value {
	n := reflect.New(v.Type()).Elem()
	switch v.Kind() {
	case reflect.Bool:
		n.SetBool(!v.Bool())
	case reflect.Int:
		n.SetInt(v.Int() + 1)
	case reflect.String:
		n.SetString(v.String() + "x")
	case reflect.Slice:
		n.Set(reflect.MakeSlice(v.Type(), v.Len()+1, v.Len()+1))
	case reflect.Map:
		n.Set(reflect.MakeMap(v.Type()))
		n.SetMapIndex(reflect.ValueOf("x"), reflect.ValueOf(json.RawMessage(`1`)))
	case reflect.Pointer:
		if v.IsNil() {
			n.Set(reflect.New(v.Type().Elem()))
		}
	}
	return n
}
