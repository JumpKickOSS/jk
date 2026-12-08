package pipeline

import (
	"sync"

	"jumpkick.build/jk/internal/journal"
)

// memoryBook is remembered memory figures (pack.MemoryBook) in the journal, with what was read
// kept in memory: a worker is sized on every execution's way in, and the file changes only through
// this book. A workspace's (what one action's processes held) sits beside its step walls; the
// daemon's (what a pack host or worker process held, which every workspace shares) at the
// journal's root.
type memoryBook struct {
	j      *journal.Journal
	ws     string
	daemon bool

	mu   sync.Mutex
	read map[string][]journal.MemorySample
}

func newMemoryBook(j *journal.Journal, ws string) *memoryBook {
	if j == nil {
		return nil
	}
	return &memoryBook{j: j, ws: ws, read: map[string][]journal.MemorySample{}}
}

// newProcessBook is the daemon's book: the memory of the processes every workspace shares.
func newProcessBook(j *journal.Journal) *memoryBook {
	if j == nil {
		return nil
	}
	return &memoryBook{j: j, daemon: true, read: map[string][]journal.MemorySample{}}
}

func (b *memoryBook) recall(key string) []journal.MemorySample {
	if b.daemon {
		return b.j.RecallProcessMemory(key)
	}
	return b.j.RecallMemory(b.ws, key)
}

func (b *memoryBook) Recall(key string) []journal.MemorySample {
	b.mu.Lock()
	defer b.mu.Unlock()
	if s, ok := b.read[key]; ok {
		return s
	}
	s := b.recall(key)
	b.read[key] = s
	return s
}

func (b *memoryBook) Remember(key string, s journal.MemorySample) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.daemon {
		_ = b.j.RememberProcessMemory(key, s)
	} else {
		_ = b.j.RememberMemory(b.ws, key, s)
	}
	b.read[key] = b.recall(key)
}
