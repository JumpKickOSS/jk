package journal

import (
	"testing"
)

// Memory samples are kept per workspace and key, newest first, at most MemorySamplesKept, and
// forgotten past MemoryMaxAge; a reopened journal reads them back.
func TestMemorySamples(t *testing.T) {
	t.Parallel()
	clk := &fakeClock{t: 1_700_000_000_000}
	j, err := Open(t.TempDir(), Options{Now: clk.Now})
	if err != nil {
		t.Fatal(err)
	}
	if got := j.RecallMemory("/ws", "java/javac"); len(got) != 0 {
		t.Fatalf("empty: %v", got)
	}
	for i := int64(1); i <= 12; i++ {
		clk.Set(1_700_000_000_000 + i)
		if err := j.RememberMemory("/ws", "java/javac", MemorySample{Peak: i << 20}); err != nil {
			t.Fatal(err)
		}
	}
	if err := j.RememberMemory("/other", "java/javac", MemorySample{Peak: 99}); err != nil {
		t.Fatal(err)
	}
	got := j.RecallMemory("/ws", "java/javac")
	if len(got) != MemorySamplesKept || got[0].Peak != 12<<20 || got[len(got)-1].Peak != 3<<20 {
		t.Fatalf("kept: %+v", got)
	}
	j2, err := Open(j.Root(), Options{Now: clk.Now})
	if err != nil {
		t.Fatal(err)
	}
	if got := j2.RecallMemory("/ws", "java/javac"); len(got) != MemorySamplesKept {
		t.Fatalf("reopened: %+v", got)
	}
	if got := j2.RecallMemory("/other", "java/javac"); len(got) != 1 || got[0].Peak != 99 {
		t.Fatalf("another workspace: %+v", got)
	}
	clk.Set(1_700_000_000_000 + MemoryMaxAge.Milliseconds() + 100)
	if got := j2.RecallMemory("/ws", "java/javac"); len(got) != 0 {
		t.Fatalf("past the age: %+v", got)
	}
}

// The daemon's book (a process every workspace shares: a pack host, a worker) is one, apart from
// every workspace's, kept and aged alike, and read back by a reopened journal.
func TestProcessMemorySamples(t *testing.T) {
	t.Parallel()
	clk := &fakeClock{t: 1_700_000_000_000}
	j, err := Open(t.TempDir(), Options{Now: clk.Now})
	if err != nil {
		t.Fatal(err)
	}
	for i := int64(1); i <= 12; i++ {
		clk.Set(1_700_000_000_000 + i)
		if err := j.RememberProcessMemory("java/jk-java", MemorySample{Peak: i << 20}); err != nil {
			t.Fatal(err)
		}
	}
	if got := j.RecallMemory("/ws", "java/jk-java"); len(got) != 0 {
		t.Fatalf("a workspace's book holds the daemon's: %+v", got)
	}
	j2, err := Open(j.Root(), Options{Now: clk.Now})
	if err != nil {
		t.Fatal(err)
	}
	got := j2.RecallProcessMemory("java/jk-java")
	if len(got) != MemorySamplesKept || got[0].Peak != 12<<20 {
		t.Fatalf("reopened: %+v", got)
	}
	clk.Set(1_700_000_000_000 + MemoryMaxAge.Milliseconds() + 100)
	if got := j2.RecallProcessMemory("java/jk-java"); len(got) != 0 {
		t.Fatalf("past the age: %+v", got)
	}
}
