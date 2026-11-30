package pack

import (
	"context"
	"strings"
	"sync"
	"testing"

	"jumpkick.build/jk/internal/journal"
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
			if d.Diagnostic.Severity != protocol.SeverityWarning {
				w.t.Errorf("a memory retry is a %s, want a warning", d.Diagnostic.Severity)
			}
			out = append(out, d.Diagnostic.Message)
		}
	}
	return out
}

// A worker that dies of memory (the toy's pool declares how) runs the compile again on a worker
// twice its size: the step is green, the run says so in one warning, and the larger ceiling is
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
// reserves its declared size; with a peak remembered it reserves that and the margin under the
// same ceiling; a ceiling a retry raised after it died of memory is where the next host starts,
// held to its maxBytes, and the host's own outOfMemory is the one its served pools die by.
func TestHostLeaseLearns(t *testing.T) {
	book := &fakeBook{}
	m := New(Config{Memory: book, MemoryBudget: 64 << 30})
	oom := &protocol.OutOfMemory{ExitCodes: []int{3}}
	spec := protocol.MemorySpec{DefaultBytes: 1 << 30, MinBytes: 512 << 20, PerSlotBytes: 192 << 20, OutOfMemory: oom}
	mem, reserved := m.hostLease("java/jk-java", 4<<30, spec)
	if mem.ceiling != 4<<30 || reserved != 4<<30 || mem.raised || mem.outOfMemory() != oom {
		t.Fatalf("nothing remembered: ceiling %d reserved %d raised %v", mem.ceiling, reserved, mem.raised)
	}
	if !m.rememberPeak(mem, 1<<30) || m.rememberPeak(mem, 1<<29) {
		t.Fatal("a peak is remembered once, when it rose")
	}
	mem, reserved = m.hostLease("java/jk-java", 4<<30, spec)
	if mem.ceiling != 4<<30 || reserved != (1<<30)+(1<<30)*15/100 {
		t.Errorf("a remembered peak: ceiling %d reserved %d MiB", mem.ceiling, reserved>>20)
	}
	m.raised.raise("java/jk-java", 8<<30)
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
