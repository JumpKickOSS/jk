package pack

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/protocol"
)

// fakeBook is a MemoryBook in memory.
type fakeBook struct {
	mu sync.Mutex
	m  map[string][]journal.MemorySample
}

func (b *fakeBook) Recall(key string) []journal.MemorySample {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]journal.MemorySample(nil), b.m[key]...)
}

func (b *fakeBook) Remember(key string, s journal.MemorySample) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.m == nil {
		b.m = map[string][]journal.MemorySample{}
	}
	b.m[key] = append([]journal.MemorySample{s}, b.m[key]...)
}

func (w *ws) memoryRetries() []string {
	var out []string
	for _, e := range w.events {
		if d, ok := e.(*protocol.DiagnosticEvent); ok && d.Diagnostic.Code == CodeMemoryRetry {
			if d.Diagnostic.Severity != protocol.SeverityInfo {
				w.t.Errorf("a memory retry is a %s, want an info: it worked", d.Diagnostic.Severity)
			}
			out = append(out, d.Diagnostic.Message)
		}
	}
	return out
}

// A worker that dies of memory (the toy's pool declares how) runs the compile again on a worker
// twice its size: the step is green, the run says so in one info line, and the larger ceiling is
// remembered, so the next manager's workers of the pool start there with no retry.
func TestOutOfMemoryRunsAgainWithMore(t *testing.T) {
	book := &fakeBook{}
	w := newWS(t, []string{"toy"}, withConfig(func(c *Config) { c.Memory = book }))
	lib := w.member("lib", "toy", `{"op":"needs:100"}`, map[string]string{"src/a.txt": "pub fn a\n"})
	r := w.run(context.Background(), w.plan(lib))
	if !r.Success {
		t.Fatalf("run: %v", statuses(r))
	}
	got := w.memoryRetries()
	want := "worker toy/toyc ran out of memory at 64 MiB running lib:toy:compile; ran it again at 128 MiB (retry 1 of 3)"
	if len(got) != 1 || got[0] != want {
		t.Fatalf("memory retries: %q, want one %q", got, want)
	}
	if n := len(w.executed()); n != 2 {
		t.Errorf("executions: %d, want the one that died and the one that passed", n)
	}
	if c := raisedCeiling(book.Recall("toy/toyc")); c != 128<<20 {
		t.Fatalf("remembered: %+v", book.Recall("toy/toyc"))
	}

	// A fresh manager (the next daemon) with the same book: the pool starts at 128 MiB.
	w2 := newWS(t, []string{"toy"}, withConfig(func(c *Config) { c.Memory = book }))
	lib2 := w2.member("lib", "toy", `{"op":"needs:100"}`, map[string]string{"src/a.txt": "pub fn a\n"})
	r = w2.run(context.Background(), w2.plan(lib2))
	if !r.Success {
		t.Fatalf("second run: %v", statuses(r))
	}
	if got := w2.memoryRetries(); len(got) != 0 {
		t.Errorf("the second run retried again: %q", got)
	}
	if n := len(w2.executed()); n != 1 {
		t.Errorf("second run's executions: %d, want 1", n)
	}
}

// A compile that needs more than any rung of the ladder fails after three retries, saying so.
func TestOutOfMemoryGivesUp(t *testing.T) {
	w := newWS(t, []string{"toy"})
	lib := w.member("lib", "toy", `{"op":"needs:100000"}`, map[string]string{"src/a.txt": "pub fn a\n"})
	r := w.run(context.Background(), w.plan(lib))
	if r.Success {
		t.Fatal("a compile no ceiling fits passed")
	}
	if got := w.memoryRetries(); len(got) != MemoryRetries {
		t.Fatalf("retries: %q", got)
	}
	var why string
	for _, n := range r.Nodes {
		if n.Err != nil {
			why = n.Err.Error()
		}
	}
	if !strings.Contains(why, "ran out of memory running lib:toy:compile at 64 MiB, 128 MiB, 256 MiB, 512 MiB; not run again: the retries are spent (3)") {
		t.Errorf("failure: %q", why)
	}
}

// A death the pool does not declare as one of memory is not run again.
func TestOtherDeathIsNotRetried(t *testing.T) {
	w := newWS(t, []string{"toy"})
	lib := w.member("lib", "toy", `{"op":"crash"}`, map[string]string{"src/a.txt": "pub fn a\n"})
	r := w.run(context.Background(), w.plan(lib))
	if r.Success {
		t.Fatal("a crash passed")
	}
	if got := w.memoryRetries(); len(got) != 0 {
		t.Errorf("a crash was retried: %q", got)
	}
}

// The ceiling a book remembers raised is where a run starts; the reservation is the remembered
// peak, not the declared size.
func TestCeilingFromTheBook(t *testing.T) {
	book := &fakeBook{}
	book.Remember("p/w", journal.MemorySample{Peak: 200 << 20, Ceiling: 2 << 30, Raised: true})
	m := New(Config{Memory: book})
	samples := m.recall("p/w")
	c, raised := m.ceilingFor("p/w", 1<<30, samples)
	if c != 2<<30 || !raised {
		t.Errorf("ceiling %d raised %v", c, raised)
	}
	if r := reservation(c, c, 0, samples, 0); r != 264<<20 {
		t.Errorf("reservation %d MiB", r>>20)
	}
}

// A manager that replaces another for the same workspace (its output tree moved) starts where
// the other's retries ended, with no book to remember them.
func TestReplacingManagerInheritsRaisedCeilings(t *testing.T) {
	old := New(Config{})
	old.raised.raise("java/jk-java", 8<<30)
	m := New(Config{})
	m.raised.raise("java/javac", 2<<30)
	m.InheritRaised(old)
	m.InheritRaised(nil)
	if c, raised := m.ceilingFor("java/jk-java", 4<<30, nil); c != 8<<30 || !raised {
		t.Errorf("inherited: ceiling %d raised %v", c, raised)
	}
	if c, _ := m.ceilingFor("java/javac", 1<<30, nil); c != 2<<30 {
		t.Errorf("its own kept: ceiling %d", c)
	}
}

// The pack host that serves pools (jk-java) learns as a worker does: with nothing remembered it
// reserves its declared size for one slot (its ceiling adds the others' room); with a peak remembered it reserves that and the margin under the
// same ceiling; a ceiling a retry raised after it died of memory is where the next host starts,
// held to its maxBytes, and the host's own outOfMemory is the one its served pools die by.
func TestHostLeaseLearns(t *testing.T) {
	book := &fakeBook{}
	m := New(Config{Memory: book, MemoryBudget: 64 << 30})
	oom := &protocol.OutOfMemory{ExitCodes: []int{3}}
	spec := protocol.MemorySpec{DefaultBytes: 1 << 30, MinBytes: 512 << 20, PerSlotBytes: 192 << 20, OutOfMemory: oom}
	mem, reserved := m.hostLease("java/jk-java", 4<<30, spec)
	if mem.ceiling != 4<<30 || reserved != 1<<30 || mem.raised || mem.outOfMemory() != oom {
		t.Fatalf("nothing remembered: ceiling %d reserved %d raised %v", mem.ceiling, reserved, mem.raised)
	}
	if !m.rememberPeak(mem, 1<<30) || m.rememberPeak(mem, 1<<29) {
		t.Fatal("a peak is remembered once, when it rose")
	}
	mem, reserved = m.hostLease("java/jk-java", 4<<30, spec)
	if mem.ceiling != 4<<30 || reserved != (1<<30)+(1<<30)*15/100 {
		t.Errorf("a remembered peak: ceiling %d reserved %d MiB", mem.ceiling, reserved>>20)
	}
	m.cfg.Hosts.raised.raise("java/jk-java", 8<<30) // a host's ceilings are the daemon's
	mem, _ = m.hostLease("java/jk-java", 4<<30, spec)
	if mem.ceiling != 8<<30 || !mem.raised {
		t.Errorf("a raised ceiling: %d raised %v", mem.ceiling, mem.raised)
	}
	spec.MaxBytes = 6 << 30
	mem, _ = m.hostLease("java/jk-java", 4<<30, spec)
	if mem.ceiling != 6<<30 || mem.limit != 6<<30 {
		t.Errorf("held to maxBytes: ceiling %d limit %d", mem.ceiling, mem.limit)
	}
}

// A ceiling is not a reservation: with nothing remembered a process reserves its declared size for
// one slot, its other slots being room to grow into; a ceiling a retry raised is reserved whole.
func TestFirstReservation(t *testing.T) {
	spec := protocol.MemorySpec{DefaultBytes: 1 << 30, MinBytes: 512 << 20, PerSlotBytes: 192 << 20}
	for _, c := range []struct {
		name    string
		spec    protocol.MemorySpec
		ceiling int64
		guess   int64
		raised  bool
		want    int64
	}{
		{"slots beyond the first are room", spec, 5 << 30, 0, false, 1 << 30},
		{"never past the ceiling", spec, 768 << 20, 0, false, 768 << 20},
		{"at least minBytes", protocol.MemorySpec{DefaultBytes: 256 << 20, MinBytes: 512 << 20}, 2 << 30, 0, false, 512 << 20},
		{"a raised ceiling whole", spec, 8 << 30, 0, true, 8 << 30},
		{"nothing declared: the ceiling", protocol.MemorySpec{}, 3 << 30, 0, false, 3 << 30},
		// A generous ceiling reserves the action's estimate (cost.reserveBytes), not itself.
		{"the action's estimate under a generous ceiling", protocol.MemorySpec{DefaultBytes: 4 << 30}, 4 << 30, 600 << 20, false, 600 << 20},
		{"an estimate never under minBytes", spec, 5 << 30, 100 << 20, false, 512 << 20},
		{"an estimate never past the ceiling", spec, 2 << 30, 3 << 30, false, 2 << 30},
		{"an estimate with nothing declared", protocol.MemorySpec{}, 3 << 30, 1 << 30, false, 1 << 30},
		{"a raised ceiling whole, whatever the estimate", spec, 8 << 30, 600 << 20, true, 8 << 30},
	} {
		if got := firstReservation(c.spec, c.ceiling, c.guess, c.raised); got != c.want {
			t.Errorf("%s: %d MiB, want %d", c.name, got>>20, c.want>>20)
		}
	}
}

// JK-6H5AZ: on an 8 GiB machine (a 6 GiB budget, 8 cores), a workspace's build holds its jk-java
// host and 3 GiB of test JVMs; a planning-only command in another workspace starts a second host,
// which is admitted at once. Reserving the second host's ceiling, as before, it waited.
func TestAPlanningHostIsAdmittedBesideABuildOnASmallMachine(t *testing.T) {
	const budget = 6 << 30
	host := func() proc.HostMemory { return proc.HostMemory{Total: 8 << 30, Available: budget} }
	leases := proc.NewLeases(proc.LeaseConfig{
		Capacity: func() int64 { return budget }, Slots: func() int { return 8 }, WaitAtMost: 200 * time.Millisecond,
	})
	spec := protocol.MemorySpec{DefaultBytes: 1 << 30, MinBytes: 512 << 20, PerSlotBytes: 192 << 20}
	declared := hostMemory(spec, 8, budget, 0, host())
	if declared <= 1<<30 {
		t.Fatalf("the host is declared at %d MiB, want its slots' room above 1 GiB", declared>>20)
	}
	building := New(Config{Memory: &fakeBook{}, MemoryBudget: budget, Leases: leases, HostMemory: host})
	mem, reserved := building.hostLease("java/jk-java", declared, spec)
	a, err := leases.Acquire(context.Background(), proc.Demand{Bytes: reserved, Ceiling: mem.ceiling, Owner: "jk-java (build)"})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Release()
	tests, err := leases.Acquire(context.Background(), proc.Demand{Bytes: 3 << 30, Ceiling: 4 << 30, Owner: "test JVMs"})
	if err != nil {
		t.Fatal(err)
	}
	defer tests.Release()

	planning := New(Config{Memory: &fakeBook{}, MemoryBudget: budget, Leases: leases, HostMemory: host})
	mem, reserved = planning.hostLease("java/jk-java", declared, spec)
	if reserved != 1<<30 {
		t.Errorf("the planning host reserves %d MiB, want its declared 1 GiB", reserved>>20)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	b, err := leases.Acquire(ctx, proc.Demand{Bytes: reserved, Ceiling: mem.ceiling, Owner: "jk-java (plan)"})
	if err != nil {
		t.Fatalf("the planning host was not admitted beside the build: %v", err)
	}
	b.Release()
	// The ceiling as the reservation does not fit beside the build.
	if g, err := leases.Acquire(ctx, proc.Demand{Bytes: mem.ceiling, Ceiling: mem.ceiling, Owner: "jk-java (ceiling)"}); err == nil {
		g.Release()
		t.Errorf("a %d MiB reservation was admitted beside %d MiB held: the test shows nothing", mem.ceiling>>20, (1<<30+3<<30)>>20)
	}
}

// What one of an execution's processes needed (childDemandBytes) is remembered with the action's
// size and basis and handed back to the next run (ExecuteParams.childDemandBytes): grown when the
// next run is larger, not handed back under another basis (another runtime line), and nothing on
// the first run. The worker sizes its processes by it; nothing else of the lease changes.
func TestChildDemandIsRememberedAndHandedBack(t *testing.T) {
	got := filepath.Join(t.TempDir(), "demand")
	book := &fakeBook{}
	w := newWS(t, []string{"toy"}, withEnv("JK_TOY_CHILDDEMAND="+got), withConfig(func(c *Config) { c.Memory = book }))
	run := func(table, edit string) string {
		t.Helper()
		lib := w.member("lib", "toy", table, map[string]string{"src/a.txt": "x\n"})
		w.write("lib", "src/a.txt", edit)
		if r := w.run(context.Background(), w.plan(lib)); !r.Success {
			t.Fatalf("run: %v", statuses(r))
		}
		b, _ := os.ReadFile(got)
		return string(b)
	}
	mibs := func(n int64) string { return strconv.FormatInt(n<<20, 10) }
	if d := run(`{"childMiB":2048,"childDemandMiB":300,"childSize":100,"childBasis":"jdk17"}`, "1\n"); d != "0" {
		t.Fatalf("the first run was handed childDemandBytes %s, want none: nothing is remembered", d)
	}
	s := book.Recall(childMemoryKey("toy", "toyc", "lib:toy:compile"))
	if len(s) == 0 || s[0].Demand != 300<<20 || s[0].Size != 100 || s[0].Basis != basisDigest("jdk17") {
		t.Fatalf("remembered %+v, want the 300 MiB demand at size 100 under jdk17", s)
	}
	if d := run(`{"childMiB":2048,"childDemandMiB":200,"childSize":100,"childBasis":"jdk17"}`, "2\n"); d != mibs(300) {
		t.Fatalf("the second run was handed %s, want the remembered 300 MiB", d)
	}
	if d := run(`{"childMiB":2048,"childDemandMiB":200,"childSize":150,"childBasis":"jdk17"}`, "3\n"); d != mibs(450) {
		t.Fatalf("a run half as large again was handed %s, want 300 MiB grown to 450", d)
	}
	if d := run(`{"childMiB":2048,"childDemandMiB":200,"childSize":150,"childBasis":"jdk21"}`, "4\n"); d != "0" {
		t.Fatalf("a run under another basis was handed %s, want none", d)
	}
}

// A worker that dies of a limit apart from its memory ceiling (the toy's stack, set by its own
// launch, said on stdout outside the protocol) is not run again on twice the ceiling, which would
// not cure it: once with the limit doubled, and the doubled limit is where the pool's later
// workers start in this daemon. One that needs more than twice its limit fails on the second death,
// saying what ran out and the remedy; a limit a person's added argument sets too, or one the launch
// does not set (the toy's handles), fails at once.
func TestALimitApartFromTheCeiling(t *testing.T) {
	compile := func(op string) string { return `{"op":"` + op + `"}` }
	t.Run("raised once and kept", func(t *testing.T) {
		w := newWS(t, []string{"toy"})
		lib := w.member("lib", "toy", compile("stack:1536"), map[string]string{"src/a.txt": "pub fn a\n"})
		r := w.run(context.Background(), w.plan(lib))
		if !r.Success {
			t.Fatalf("run: %v", statuses(r))
		}
		want := "worker toy/toyc ran out of stack at 1 MiB running lib:toy:compile; ran it again with -toy.stack=2m (a larger memory ceiling does not cure it)"
		if got := w.memoryRetries(); len(got) != 1 || got[0] != want {
			t.Fatalf("retries: %q, want one %q", got, want)
		}
		if n := len(w.executed()); n != 2 {
			t.Errorf("executions: %d, want the one that died and the one that passed", n)
		}
		w.events = nil
		app := w.member("app", "toy", compile("stack:1536"), map[string]string{"src/a.txt": "pub fn b\n"})
		if r := w.run(context.Background(), w.plan(app)); !r.Success {
			t.Fatalf("second run: %v", statuses(r))
		}
		if got := w.memoryRetries(); len(got) != 0 {
			t.Errorf("a later worker did not start at the raised limit: %q", got)
		}
	})
	for _, c := range []struct {
		name, op, env, why string
		retries            int
	}{
		{"twice is not enough", "stack:3000", "",
			"worker toy/toyc ran out of stack running lib:toy:compile; not run again: a larger memory ceiling does not cure it, and it ran out again at 2 MiB, raised once already (raise -toy.stack in JK_TOY_STACK_ARG)", 1},
		{"a person set it", "stack:1536", "JK_TOY_STACK_ARG=-toy.stack=1m",
			"worker toy/toyc ran out of stack running lib:toy:compile; not run again: a larger memory ceiling does not cure it (raise -toy.stack in JK_TOY_STACK_ARG)", 0},
		{"the launch does not set it", "handles", "",
			"worker toy/toyc ran out of handles running lib:toy:compile; not run again: a larger memory ceiling does not cure it (the machine's handle limit)", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			var opts []wsOpt
			if c.env != "" {
				opts = append(opts, withEnv(c.env))
			}
			w := newWS(t, []string{"toy"}, opts...)
			lib := w.member("lib", "toy", compile(c.op), map[string]string{"src/a.txt": "pub fn a\n"})
			r := w.run(context.Background(), w.plan(lib))
			if r.Success {
				t.Fatal("a compile its limit does not fit passed")
			}
			if got := w.memoryRetries(); len(got) != c.retries {
				t.Errorf("retries: %q, want %d", got, c.retries)
			}
			var why string
			for _, n := range r.Nodes {
				if n.Err != nil {
					why = n.Err.Error()
				}
			}
			if !strings.Contains(why, c.why) {
				t.Errorf("failure: %q\nwant it to hold %q", why, c.why)
			}
			if strings.Contains(why, "ran out of memory") {
				t.Errorf("a limit's death read as the ceiling's: %q", why)
			}
		})
	}
}
