package pipeline

import (
	"sync"

	"jumpkick.build/jk/internal/journal"
)

// memoryBook is a workspace's remembered memory figures (pack.MemoryBook) in the journal, beside
// its step walls, with what was read kept in memory: a worker is sized on every execution's way
// in, and the file changes only through this book.
type memoryBook struct {
	j  *journal.Journal
	ws string

	mu   sync.Mutex
	read map[string][]journal.MemorySample
}

func newMemoryBook(j *journal.Journal, ws string) *memoryBook {
	if j == nil {
		return nil
	}
	return &memoryBook{j: j, ws: ws, read: map[string][]journal.MemorySample{}}
}

func (b *memoryBook) Recall(key string) []journal.MemorySample {
	b.mu.Lock()
	defer b.mu.Unlock()
	if s, ok := b.read[key]; ok {
		return s
	}
	s := b.j.RecallMemory(b.ws, key)
	b.read[key] = s
	return s
}

func (b *memoryBook) Remember(key string, s journal.MemorySample) {
	b.mu.Lock()
	defer b.mu.Unlock()
	_ = b.j.RememberMemory(b.ws, key, s)
	b.read[key] = b.j.RecallMemory(b.ws, key)
}
