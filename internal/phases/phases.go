// Package phases is an opt-in trace of where a command's wall goes, for measuring the cheap paths
// (a no-op build, a replayed test) by phase. JK_PHASES=<file> makes jk and the jkd it starts (which
// inherits the variable) append one line per phase to the file:
//
//	<who> <pid> <start, Unix µs> <duration µs> <phase> [key=value ...]
//
// who is jk or jkd. Off (the variable unset) every call is a load and a branch; nothing changes
// behaviour either way.
package phases

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	path = os.Getenv("JK_PHASES")
	who  = "jk"
	mu   sync.Mutex
	f    *os.File
	bad  bool
)

// On reports whether phases are traced.
func On() bool { return path != "" }

// SetWho names the process in its lines (default jk).
func SetWho(name string) { who = name }

// Mark writes one phase that started at start and ends now, with kv as key=value pairs.
func Mark(name string, start time.Time, kv ...any) {
	if path == "" {
		return
	}
	end := time.Now()
	var b strings.Builder
	fmt.Fprintf(&b, "%s %d %d %d %s", who, os.Getpid(), start.UnixMicro(), end.Sub(start).Microseconds(), name)
	for i := 0; i+1 < len(kv); i += 2 {
		fmt.Fprintf(&b, " %v=%v", kv[i], kv[i+1])
	}
	b.WriteByte('\n')
	mu.Lock()
	defer mu.Unlock()
	if f == nil && !bad {
		var err error
		if f, err = os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err != nil {
			bad = true
		}
	}
	if f != nil {
		_, _ = f.WriteString(b.String())
	}
}

// Counter is a running count a phase reports the change of (files hashed, bytes read).
type Counter struct{ n atomic.Int64 }

// Add adds d when phases are traced.
func (c *Counter) Add(d int64) {
	if path != "" {
		c.n.Add(d)
	}
}

// Load is the count so far.
func (c *Counter) Load() int64 { return c.n.Load() }

// Since adds the time since t, a Clock's, in nanoseconds.
func (c *Counter) Since(t time.Time) {
	if path != "" {
		c.n.Add(int64(time.Since(t)))
	}
}

// Clock is the time now when phases are traced, else the zero time, which costs nothing to read.
func Clock() time.Time {
	if path == "" {
		return time.Time{}
	}
	return time.Now()
}

// Kept is the work of keeping outputs in the store, in nanoseconds over every goroutine that did
// it (so over a parallel stretch it is more than its wall): opening and reading files, hashing
// them, asking whether the store holds a blob, and writing a blob to its place.
var Kept struct{ Read, Hash, Lookup, Write Counter }

// Hashed counts the files a jkd hashed by content (Files) and their bytes (Bytes).
var Hashed struct{ Files, Bytes Counter }
