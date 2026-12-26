package proc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// world is the set of processes the fake liveness check reads, shared by every daemon of a test.
type world struct {
	mu      sync.Mutex
	alive   map[int]bool
	stopped []Owner
	logs    []string
}

func newWorld() *world { return &world{alive: map[int]bool{}} }

func (w *world) isAlive(o Owner) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.alive[o.PID]
}

func (w *world) stop(ws []Owner) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, o := range ws {
		if w.alive[o.PID] {
			w.alive[o.PID] = false
			w.stopped = append(w.stopped, o)
			n++
		}
	}
	return n
}

func (w *world) log(s string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.logs = append(w.logs, s)
}

func (w *world) logged(part string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return strings.Contains(strings.Join(w.logs, "\n"), part)
}

// tick is the tests' hostPoll and hostFresh: another daemon's release is seen within a few.
const tick = 5 * time.Millisecond

func (w *world) set(pid int, alive bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.alive[pid] = alive
}

func (w *world) owner(pid int) Owner { return Owner{PID: pid, Start: strconv.Itoa(pid * 1000)} }

func (w *world) share(dir string, pid int) *HostLeases {
	w.set(pid, true)
	return NewHostLeases(HostLeasesConfig{Dir: dir, Self: w.owner(pid), Alive: w.isAlive, Stop: w.stop, Log: w.log, fresh: tick})
}

// daemon is one process's ledger sharing dir, on the real clock: the shared file is real I/O.
// It waits, at the test's end, until its line is recorded, so no write races the temp dir's removal.
func (w *world) daemon(t *testing.T, dir string, pid int, budget int64, slots int) *Leases {
	l := NewLeases(LeaseConfig{
		Capacity: func() int64 { return budget },
		Slots:    func() int { return slots },
		Host:     w.share(dir, pid),
		Log:      w.log,
		hostPoll: tick,
	})
	t.Cleanup(func() { awaitRecorded(t, l) })
	return l
}

func awaitRecorded(t *testing.T, ls ...*Leases) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for _, l := range ls {
		for !l.recorded() {
			if time.Now().After(deadline) {
				t.Fatal("a line was never recorded")
			}
			time.Sleep(time.Millisecond)
		}
	}
}

// retryFS runs f until it succeeds: on Windows a path another process (a virus scanner) holds open
// for a moment refuses a removal or a write.
func retryFS(t *testing.T, f func() error) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := f()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
}

// heldBy is the bytes the file's line of pid charges, -1 when the file is unreadable or has none.
func heldBy(t *testing.T, dir string, pid int) int64 {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, HostLeaseFile))
	if err != nil {
		return -1
	}
	for _, text := range strings.Split(string(b), "\n") {
		if o, l, ok := parseHostLine(text); ok && o.PID == pid {
			return l.Bytes
		}
	}
	return -1
}

func fileText(t *testing.T, dir string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, HostLeaseFile))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestHostLineRoundTrip(t *testing.T) {
	t.Parallel()
	tests := []struct {
		text string
		ok   bool
	}{
		{"42:1700000000000 4294967296 8 1073741824 2 1", true},
		{"42:1700000000000 4294967296 8 1073741824 2 1 43:0c5b.100 44:", true},
		{"42:1700000000000 4294967296 8", false},      // too few fields
		{"x:1700000000000 4294967296 8 1 2 1", false}, // not a number
		{"42:1700000000000 -1 8 1 2 1", false},        // negative budget
		{"0:1700000000000 1 8 1 2 1", false},          // no pid
		{"42 4294967296 8 1 2 1", false},              // no start's place
		{"42:1700000000000 1 8 1 2 1 43", false},      // worker without a start
		{"42:1700000000000 1 8 1 2 1 :5", false},      // worker without a pid
	}
	for _, tt := range tests {
		o, l, ok := parseHostLine(tt.text)
		if ok != tt.ok {
			t.Errorf("parse(%q) ok=%v", tt.text, ok)
			continue
		}
		if ok && renderHostLine(o, l) != tt.text {
			t.Errorf("round trip %q -> %q", tt.text, renderHostLine(o, l))
		}
	}
}

func TestADrainingDaemonAndItsSuccessorShareOneBudget(t *testing.T) {
	t.Parallel()
	dir, w := t.TempDir(), newWorld()
	old := w.daemon(t, dir, 1001, 4*GiB, 8)
	next := w.daemon(t, dir, 1002, 4*GiB, 8)
	held := mustAcquire(t, old, Demand{Bytes: 3 * GiB, Owner: "old build"})
	awaitRecorded(t, old)
	waiting := acquireAsync(next, Demand{Bytes: 2 * GiB, Owner: "new build"})
	awaitQueued(t, next, 1)
	if s := next.Snapshot(); s.Charged != 3*GiB || !strings.Contains(s.Waiting, "other processes 3.0 GiB") {
		t.Fatalf("successor sees %+v", s)
	}
	pending(t, waiting)
	held.Release()
	granted(t, waiting).Release()
}

func TestTheSlotCapCountsTheOtherDaemon(t *testing.T) {
	t.Parallel()
	dir, w := t.TempDir(), newWorld()
	a := w.daemon(t, dir, 1001, 8*GiB, 1)
	b := w.daemon(t, dir, 1002, 8*GiB, 1)
	held := mustAcquire(t, a, Demand{Bytes: MiB, Slot: true, Owner: "a"})
	awaitRecorded(t, a)
	// A resident takes no slot, so the other daemon's slot does not hold it up.
	mustAcquire(t, b, Demand{Bytes: MiB, Slot: true, Owner: "helper", Resident: newResident(true)}).Release()
	waiting := acquireAsync(b, Demand{Bytes: MiB, Slot: true, Owner: "b"})
	awaitQueued(t, b, 1)
	if s := b.Snapshot(); !strings.Contains(s.Waiting, "needs a slot (1/1 running)") {
		t.Errorf("waiting %q", s.Waiting)
	}
	held.Release()
	granted(t, waiting).Release()
}

func TestACrashedDaemonsLeasesAreReclaimedAndItsWorkersStopped(t *testing.T) {
	t.Parallel()
	dir, w := t.TempDir(), newWorld()
	w.set(999, false) // the crashed daemon
	w.set(5000, true) // a worker it left running
	w.set(5001, false)
	crashed := "999:999000 4294967296 8 3221225472 1 0 5000:5000000 5001:5001000\n"
	if err := os.WriteFile(filepath.Join(dir, HostLeaseFile), []byte(crashed), 0o600); err != nil {
		t.Fatal(err)
	}
	l := w.daemon(t, dir, 1002, 4*GiB, 8)
	g := mustAcquire(t, l, Demand{Bytes: 4 * GiB, Owner: "whole budget"})
	g.Release()
	awaitRecorded(t, l)
	if text := fileText(t, dir); strings.Contains(text, "999 ") {
		t.Errorf("the dead line stayed: %q", text)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.stopped) != 1 || w.stopped[0].PID != 5000 {
		t.Errorf("stopped %+v", w.stopped)
	}
	found := false
	for _, s := range w.logs {
		if strings.Contains(s, "reclaimed 3.0 GiB of worker leases held by process 999, which is gone; stopped 1 worker it left running") {
			found = true
		}
	}
	if !found {
		t.Errorf("logs %q", w.logs)
	}
	if c := l.cfg.Host.Counts(); c.Reclaims != 1 {
		t.Errorf("counts %+v", c)
	}
}

func TestALineThatDoesNotParseIsDropped(t *testing.T) {
	t.Parallel()
	dir, w := t.TempDir(), newWorld()
	os.WriteFile(filepath.Join(dir, HostLeaseFile), []byte("garbage here\n"), 0o600)
	h := w.share(dir, 1001)
	h.Publish(1, HostLine{Budget: GiB, SlotCap: 2})
	if text := fileText(t, dir); strings.Contains(text, "garbage") || !strings.HasPrefix(text, "1001:1001000 1073741824 2 ") {
		t.Fatalf("file %q", text)
	}
}

func TestTheFirstDaemonsBudgetAndSlotCapAreEveryones(t *testing.T) {
	t.Parallel()
	dir, w := t.TempDir(), newWorld()
	first := w.daemon(t, dir, 1001, 4*GiB, 4)
	awaitRecorded(t, first)
	second := w.daemon(t, dir, 1002, 8*GiB, 16)
	second.cfg.Host.Fresh()
	if b, s := second.CapacityBytes(), second.SlotCap(); b != 4*GiB || s != 4 {
		t.Fatalf("second leases against %s and %d slots", FormatBytes(b), s)
	}
	if b := first.CapacityBytes(); b != 4*GiB {
		t.Fatalf("first leases against %s", FormatBytes(b))
	}
	notes := strings.Join(w.logs, "\n")
	if !strings.Contains(notes, "the 4.0 GiB budget process 1001 recorded, not this process's 8.0 GiB") ||
		!strings.Contains(notes, "at most 4 slotted workers") {
		t.Errorf("notes %q", notes)
	}
	// Once the first is gone, the second's own limits hold.
	w.set(1001, false)
	second.cfg.Host.Fresh()
	if b := second.CapacityBytes(); b != 8*GiB {
		t.Errorf("after the first left: %s", FormatBytes(b))
	}
}

func TestALeaseWaitingInOneDaemonIsCountedByTheOthers(t *testing.T) {
	t.Parallel()
	dir, w := t.TempDir(), newWorld()
	a := w.daemon(t, dir, 1001, GiB, 8)
	b := w.daemon(t, dir, 1002, GiB, 8)
	held := mustAcquire(t, a, Demand{Bytes: GiB, Owner: "a"})
	waiting := acquireAsync(a, Demand{Bytes: GiB, Owner: "a2"})
	awaitQueued(t, a, 1)
	awaitRecorded(t, a)
	if r := b.cfg.Host.Fresh(); r.Waiting != 1 || r.Bytes != GiB {
		t.Fatalf("b reads %+v", r)
	}
	held.Release()
	granted(t, waiting).Release()
}

func TestAWatchedWorkerIsNamedOnItsDaemonsLine(t *testing.T) {
	t.Parallel()
	dir, w := t.TempDir(), newWorld()
	l := w.daemon(t, dir, 1001, GiB, 8)
	g := mustAcquire(t, l, Demand{Bytes: MiB, Owner: "w"})
	g.Watch(selfPID())
	awaitRecorded(t, l)
	me := OwnerOf(selfPID())
	want := " " + strconv.Itoa(me.PID) + ":"
	if text := fileText(t, dir); !strings.Contains(text, want) {
		t.Fatalf("file %q lacks %q", text, want)
	}
	g.Release()
	awaitRecorded(t, l)
	if text := fileText(t, dir); strings.Contains(text, want) {
		t.Fatalf("released worker still named: %q", text)
	}
}

// Two daemons racing for the last room: each grant is confirmed under the file lock, so it is
// granted once. 3 GiB and 3 GiB of 4 never both fit: the loser queues, and is then cancelled.
func TestTwoDaemonsRacingForTheLastRoomGrantItOnce(t *testing.T) {
	t.Parallel()
	type result struct {
		l *Leases
		g *Grant
	}
	for round := 0; round < 5; round++ {
		dir, w := t.TempDir(), newWorld()
		a := w.daemon(t, dir, 1001, 4*GiB, 8)
		b := w.daemon(t, dir, 1002, 4*GiB, 8)
		ctx, cancel := context.WithCancel(context.Background())
		results := make(chan result, 2)
		for _, l := range []*Leases{a, b} {
			go func() {
				g, err := l.Acquire(ctx, Demand{Bytes: 3 * GiB, Owner: "racer"})
				if err != nil {
					g = nil
				}
				results <- result{l, g}
			}()
		}
		first := <-results
		if first.g == nil {
			t.Fatal("neither racer was granted")
		}
		loser := a
		if first.l == a {
			loser = b
		}
		// The loser queues (or, wrongly, is granted too). Cancelled, it returns and is waited
		// for, so it is not writing the shared file when the round's directory is removed (under
		// load the cleanup met it: "directory not empty").
		deadline := time.Now().Add(5 * time.Second)
		var second *result
		for second == nil && loser.Queued() == 0 {
			select {
			case r := <-results:
				second = &r
			case <-time.After(time.Millisecond):
			}
			if time.Now().After(deadline) {
				t.Fatalf("round %d: the loser neither queued nor returned", round)
			}
		}
		cancel()
		if second == nil {
			r := <-results
			second = &r
		}
		if second.g != nil {
			t.Fatalf("round %d: both racers were granted 3 GiB of a 4 GiB budget", round)
		}
		first.g.Release()
	}
}

// A release the shared file could not take is recorded once it can: left unrecorded, every other
// daemon would keep counting it.
func TestAReleaseTheFileCouldNotTakeIsRecordedOnceItCan(t *testing.T) {
	t.Parallel()
	dir, w := t.TempDir(), newWorld()
	a := w.daemon(t, dir, 1001, 4*GiB, 8)
	b := w.daemon(t, dir, 1002, 4*GiB, 8)
	g := mustAcquire(t, a, Demand{Bytes: 3 * GiB, Owner: "a"})
	awaitRecorded(t, a)
	file := filepath.Join(dir, HostLeaseFile)
	text := fileText(t, dir)
	// Both swaps are made under the file's lock, as a daemon's exchange reads and writes it: on
	// Windows a directory an offer holds open (its read of the file) cannot be removed, and an
	// unchecked removal left it in place, the file unreadable for good (JK-14Z92); and an offer
	// between the removal and the write would be overwritten by the old text.
	swap := func(f func() error) {
		unlock, err := lockFile(filepath.Join(dir, HostLeaseFile+".lock"))
		if err != nil {
			t.Fatal(err)
		}
		defer unlock()
		retryFS(t, func() error { return os.Remove(file) })
		retryFS(t, f)
	}
	swap(func() error { return os.Mkdir(file, 0o700) }) // a directory in its place: every read and write fails
	g.Release()
	// An offer of the release failed (the note says so) before the file is readable again.
	deadline := time.Now().Add(5 * time.Second)
	for !w.logged("unreadable") {
		if time.Now().After(deadline) {
			t.Fatalf("no note of the unreadable file: %q", w.logs)
		}
		time.Sleep(time.Millisecond)
	}
	swap(func() error { return os.WriteFile(file, []byte(text), 0o600) })
	// The file itself, not b's reading of it: a reading that fails answers the last one b took,
	// from before a held anything.
	deadline = time.Now().Add(5 * time.Second)
	for heldBy(t, dir, 1001) != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("the release never reached the file: %q", fileText(t, dir))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := b.cfg.Host.Fresh().Bytes; got != 0 {
		t.Fatalf("b reads %d bytes held by others after a's release", got)
	}
	if !strings.Contains(strings.Join(w.logs, "\n"), "unreadable") {
		t.Errorf("no note of the unreadable file: %q", w.logs)
	}
}

func TestOwnerAliveTellsAReusedPidApart(t *testing.T) {
	t.Parallel()
	me := OwnerOf(selfPID())
	if me.Start == "" {
		t.Skip("this OS does not report start instants")
	}
	tests := []struct {
		name  string
		o     Owner
		alive bool
	}{
		{"this process", me, true},
		{"start unknown", Owner{PID: me.PID}, true},
		{"another start: another process had the pid", Owner{PID: me.PID, Start: me.Start + "1"}, false},
		{"no such pid", Owner{PID: 1 << 30}, false},
		{"pid zero", Owner{}, false},
	}
	for _, tt := range tests {
		if got := tt.o.Alive(); got != tt.alive {
			t.Errorf("%s: Alive = %v", tt.name, got)
		}
	}
	if StopOwner(me) {
		t.Error("StopOwner signalled this process")
	}
}

func TestRetryPause(t *testing.T) {
	t.Parallel()
	tests := []struct {
		failures int
		want     time.Duration
	}{{1, 50 * time.Millisecond}, {2, 100 * time.Millisecond}, {4, 400 * time.Millisecond}, {7, 3200 * time.Millisecond}, {8, 5 * time.Second}, {30, 5 * time.Second}}
	for _, tt := range tests {
		if got := RetryPause(tt.failures); got != tt.want {
			t.Errorf("RetryPause(%d) = %v", tt.failures, got)
		}
	}
}

// A shared file that can be read and not written (a full disk) decides a grant once: a lease that
// another process's line leaves no room for waits, in line once, and once granted and released
// nothing of it is left charged (JK-VEZAS).
func TestAGrantIsDecidedOnceWhenTheLineCannotBeWritten(t *testing.T) {
	dir, w := t.TempDir(), newWorld()
	b := w.daemon(t, dir, 1002, 4*GiB, 8)
	var full atomic.Bool
	w.set(1001, true)
	a := NewLeases(LeaseConfig{
		Capacity: func() int64 { return 4 * GiB },
		Slots:    func() int { return 8 },
		Log:      w.log,
		hostPoll: tick,
		Host: NewHostLeases(HostLeasesConfig{Dir: dir, Self: w.owner(1001), Alive: w.isAlive, Stop: w.stop, Log: w.log,
			fresh: time.Hour, // the reading taken before b's lease stands until an exchange
			replace: func(path, text string) error {
				if full.Load() {
					return errors.New("no space left on device")
				}
				return replaceFile(path, text)
			}}),
	})
	mustAcquire(t, a, Demand{Bytes: GiB, Slot: true, Owner: "first"}).Release()
	awaitRecorded(t, a)
	held := mustAcquire(t, b, Demand{Bytes: 3 * GiB, Owner: "b"})
	awaitRecorded(t, b)

	full.Store(true)
	waiting := acquireAsync(a, Demand{Bytes: 2 * GiB, Slot: true, Owner: "second"})
	awaitQueued(t, a, 1)
	a.mu.Lock()
	queued, leased, running := len(a.queue), a.leased, a.running
	a.mu.Unlock()
	if queued != 1 || leased != 0 || running != 0 {
		t.Errorf("a lease with no room: in line %d times, %s charged, %d slots", queued, FormatBytes(leased), running)
	}
	if !w.logged("not written") {
		t.Errorf("no note of the unwritable file: %q", w.logs)
	}
	held.Release()
	awaitRecorded(t, b) // a reads b's release when it offers its line again, and not later: its reading stands an hour
	full.Store(false)
	granted(t, waiting).Release()
	awaitRecorded(t, a, b)
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.queue) != 0 || len(a.held) != 0 || a.leased != 0 || a.running != 0 {
		t.Errorf("after the release: %d in line, %d held, %s charged, %d slots", len(a.queue), len(a.held), FormatBytes(a.leased), a.running)
	}
}
