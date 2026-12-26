package action

import (
	"sync"
	"time"
)

// missKept is how long a remote miss is believed. Another machine may upload the result at any
// moment (CI builds what this one is about to), so a miss is not kept for a daemon's life; asked
// again on every build it would cost each unchanged miss a request.
const missKept = 5 * time.Minute

// misses are the keys a remote tier did not hold, and when it said so.
type misses struct {
	mu    sync.Mutex
	at    map[Key]time.Time
	swept time.Time
}

// known says whether key was missed within missKept of now.
func (m *misses) known(key Key, now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	at, ok := m.at[key]
	return ok && now.Sub(at) < missKept
}

// add records a miss, and drops the ones no longer believed at most once per missKept, so the map
// holds two such spans of keys at most.
func (m *misses) add(key Key, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.at == nil {
		m.at, m.swept = map[Key]time.Time{}, now
	}
	if now.Sub(m.swept) >= missKept {
		m.swept = now
		for k, at := range m.at {
			if now.Sub(at) >= missKept {
				delete(m.at, k)
			}
		}
	}
	m.at[key] = now
}
