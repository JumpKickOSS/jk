package term

import (
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// Window is a terminal's size in character cells.
type Window struct{ Rows, Cols int }

// DefaultWindow is the size assumed when nothing better is known.
var DefaultWindow = Window{Rows: 24, Cols: 80}

// The process-wide size cache. A resize only bumps the generation and drops the cache; the next
// reader pays the one probe, and a probe that raced a resize is not cached over it.
var (
	cachedSize     atomic.Pointer[Window]
	sizeGeneration atomic.Uint64
	resizeOnce     sync.Once
	watchMu        sync.Mutex
	watchers       = map[int]func(){}
	nextWatcher    int

	// sizeProbe finds the size: the terminal, then $LINES/$COLUMNS, then 24x80. A test seam.
	sizeProbe = probeSize
)

// CurrentSize is the terminal's size, probed once and cached until the terminal is resized.
// Cheap enough for every frame of an animation.
func CurrentSize() Window {
	ensureResizeWatch()
	if w := cachedSize.Load(); w != nil {
		return *w
	}
	gen := sizeGeneration.Load()
	w := sizeProbe()
	if sizeGeneration.Load() == gen {
		cachedSize.Store(&w)
	}
	return w
}

// RefreshSize probes again and caches the answer: at a plan's start, never on a paint path.
func RefreshSize() Window {
	ensureResizeWatch()
	gen := sizeGeneration.Load()
	w := sizeProbe()
	if sizeGeneration.Load() == gen {
		cachedSize.Store(&w)
	}
	return w
}

// SizeGeneration counts the resizes seen so far. A painter that saw it change invalidates its
// region, since every row was clipped to the old width.
func SizeGeneration() uint64 { return sizeGeneration.Load() }

// OnResize records a resize: the cache is dropped and every watcher is told. The platform calls
// it on SIGWINCH (POSIX) or when the console's window changes (Windows).
func OnResize() {
	sizeGeneration.Add(1)
	cachedSize.Store(nil)
	watchMu.Lock()
	fns := make([]func(), 0, len(watchers))
	for _, fn := range watchers {
		fns = append(fns, fn)
	}
	watchMu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

// WatchResize calls fn after each resize, on a goroutine of the package's, until stop is called.
// fn must not block.
func WatchResize(fn func()) (stop func()) {
	ensureResizeWatch()
	watchMu.Lock()
	id := nextWatcher
	nextWatcher++
	watchers[id] = fn
	watchMu.Unlock()
	return func() {
		watchMu.Lock()
		delete(watchers, id)
		watchMu.Unlock()
	}
}

func ensureResizeWatch() { resizeOnce.Do(func() { startResizeWatch(OnResize) }) }

func probeSize() Window {
	if w, ok := probeNativeSize(); ok {
		return w
	}
	return EnvSize(os.Getenv)
}

// EnvSize is $LINES by $COLUMNS, each falling back to 24x80 when absent or not a positive number.
func EnvSize(getenv func(string) string) Window {
	return Window{Rows: envInt(getenv, "LINES", DefaultWindow.Rows), Cols: envInt(getenv, "COLUMNS", DefaultWindow.Cols)}
}

func envInt(getenv func(string) string, name string, fallback int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(getenv(name))); err == nil && n > 0 {
		return n
	}
	return fallback
}
