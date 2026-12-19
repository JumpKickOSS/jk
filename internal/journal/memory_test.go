package journal

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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

// Two versions of jk share a home and so its memory files: what this one does not read (a sample
// of another shape, a field it does not know, a key that is not a list) survives its writes, and
// only the samples it reads are recalled.
func TestMemorySamplesOfAnotherVersionSurvive(t *testing.T) {
	t.Parallel()
	const now = 1_700_000_000_000
	other := `{
 "java/javac": [{"peak": 7, "at": 1699999999000, "lease": {"heap": 3}}, {"peak": "big", "at": 1699999998000}],
 "other/key": [{"peak": {"rss": 1}, "at": 1699999997000}],
 "shaped": {"samples": []}
}`
	for _, c := range []struct {
		name     string
		path     func(j *Journal) string
		remember func(j *Journal, key string, s MemorySample) error
		recall   func(j *Journal, key string) []MemorySample
	}{
		{"workspace", func(j *Journal) string { return filepath.Join(j.wsDir(WorkspaceKey("/ws")), memoryFile) },
			func(j *Journal, key string, s MemorySample) error { return j.RememberMemory("/ws", key, s) },
			func(j *Journal, key string) []MemorySample { return j.RecallMemory("/ws", key) }},
		{"process", func(j *Journal) string { return filepath.Join(j.Root(), memoryFile) },
			func(j *Journal, key string, s MemorySample) error { return j.RememberProcessMemory(key, s) },
			func(j *Journal, key string) []MemorySample { return j.RecallProcessMemory(key) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			clk := &fakeClock{t: now}
			j, err := Open(t.TempDir(), Options{Now: clk.Now})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := j.workspace("/ws", true); err != nil {
				t.Fatal(err)
			}
			path := c.path(j)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(other), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := c.recall(j, "java/javac"); len(got) != 1 || got[0].Peak != 7 {
				t.Fatalf("recalled %+v, want the one sample this jk reads", got)
			}
			if err := c.remember(j, "java/javac", MemorySample{Peak: 9}); err != nil {
				t.Fatal(err)
			}
			if got := c.recall(j, "java/javac"); len(got) != 2 || got[0].Peak != 9 || got[1].Peak != 7 {
				t.Fatalf("after a write, recalled %+v", got)
			}
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var back map[string]any
			if err := json.Unmarshal(b, &back); err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{`"lease"`, `"big"`, `"rss"`, `"shaped"`} {
				if !strings.Contains(string(b), want) {
					t.Errorf("the write dropped another version's %s:\n%s", want, b)
				}
			}
			if l, _ := back["java/javac"].([]any); len(l) != 3 {
				t.Errorf("java/javac holds %d samples, want 3:\n%s", len(l), b)
			}
		})
	}
}
