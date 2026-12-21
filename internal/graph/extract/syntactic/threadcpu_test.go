package syntactic

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
)

// quietCPU is the CPU time one whole parse of src takes on this thread, warm, the least of three.
func quietCPU(t *testing.T, x *extractor, src []byte) time.Duration {
	t.Helper()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	least := time.Duration(-1)
	for range 3 {
		c0, ok := threadCPU()
		f, _ := x.Extract("big/Big.java", src)
		c1, ok1 := threadCPU()
		if !ok || !ok1 {
			t.Skip("this platform does not say a thread's CPU time")
		}
		if f.Files[0].Partial {
			t.Fatal("the quiet parse is partial")
		}
		if d := c1 - c0; least < 0 || d < least {
			least = d
		}
	}
	return least
}

// busy runs n goroutines that only spin, on one P, until the test ends: the parse then gets about
// one share in n+1 of the wall time, as on a machine every core of which is busy.
func busy(t *testing.T, n int) {
	prev := runtime.GOMAXPROCS(1)
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() {
			for ctx.Err() == nil {
				for i := 0; i < 1e5; i++ {
				}
			}
		})
	}
	t.Cleanup(func() {
		cancel()
		wg.Wait()
		runtime.GOMAXPROCS(prev)
	})
}

// stoppedAttempts is how many times a stopped parse may reach a whole parse's CPU before
// TestLimitIsTheParsesCPUTime fails.
const stoppedAttempts = 3

// The limit counts the parse's own CPU time, not the wall time a busy machine stretches it to:
// with every core busy, a file whose parse fits its limit is read whole (and is neither partial
// nor stopped); one whose parse does not is still stopped, its runs' CPU under its own parse's.
func TestLimitIsTheParsesCPUTime(t *testing.T) {
	methods := 300 // some 20 ms of CPU on a 2026 desktop core
	if raceEnabled {
		methods = 60 // the race detector parses some fifteen times slower
	}
	src := bigJava(methods)
	// The measuring parse has a limit no runner reaches: under the race detector on a slow one
	// the default limit stopped it.
	warm := NewJava(Options{Deadline: time.Minute}).(*extractor)
	c := quietCPU(t, warm, src)
	if c < 10*time.Millisecond {
		t.Skipf("a whole parse took %v of CPU: too little to measure against its clock", c)
	}
	busy(t, 9)
	for _, tt := range []struct {
		name  string
		limit time.Duration
		whole bool
	}{
		{"fits its limit", 3 * c, true},
		{"past its limit", c / 4, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			x := NewJava(Options{Deadline: tt.limit}).(*extractor)
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			// A stopped parse's CPU is its runs' together, each from the start of the file, and
			// the last run is bounded by its wall time only (parseTree): a runner whose load
			// changes mid-parse (starved in the early runs, the CPU back in the last) spends up
			// to a whole parse's CPU, once. Runs that add up without limit do so every time.
			var used []time.Duration
			for range stoppedAttempts {
				start := time.Now()
				c0, _ := threadCPU()
				f, err := x.Extract("big/Big.java", src)
				c1, _ := threadCPU()
				wall, u := time.Since(start), c1-c0
				if err != nil {
					t.Fatal(err)
				}
				file := f.Files[0]
				t.Logf("quiet parse %v of CPU, limit %v: wall %v, CPU %v, partial %v, stopped %v", c, tt.limit, wall, u, file.Partial, file.Stopped)
				if tt.whole && (file.Partial || file.Stopped) {
					t.Errorf("a parse of %v CPU under a %v limit, %v of wall: partial %v, stopped %v", c, tt.limit, wall, file.Partial, file.Stopped)
				}
				if tt.whole {
					return
				}
				if !file.Partial || !file.Stopped {
					t.Errorf("a parse of %v CPU under a %v limit: partial %v, stopped %v", c, tt.limit, file.Partial, file.Stopped)
				}
				if used = append(used, u); u < c {
					return
				}
			}
			t.Errorf("a stopped parse used %v of CPU in %d attempts, as much as a whole one (%v) each time", used, len(used), c)
		})
	}
}

// A grammar's first use in a process is paid off the clock: it builds what every later parse
// reuses (12 ms of CPU for TypeScript, 9 ms for Java, ten times that under the race detector,
// against well under a millisecond after), and it counted against the limit of whichever file came
// first (a 90-byte TypeScript file stopped under -race on a busy machine). In a fresh process
// (any earlier test warmed the grammars), the first file of each language parses whole under a
// limit its grammar's first use would overrun.
func TestFirstParseIsWarm(t *testing.T) {
	const childEnv = "JK_SYNTACTIC_FIRST_PARSE"
	limit := 4 * time.Millisecond
	if raceEnabled {
		limit = 40 * time.Millisecond
	}
	files := []struct {
		path string
		x    func(Options) graph.Extractor
		src  string
	}{
		{"a.ts", NewTypeScript, "import { Router } from \"express\";\nconst r = Router();\nr.get(\"/:id\", h);\nexport default r;\n"},
		{"A.java", NewJava, "package p;\n\n@RestController\nclass A {\n  @GetMapping(\"/{id}\")\n  String a(String id) { return id; }\n}\n"},
	}
	if os.Getenv(childEnv) == "1" {
		for _, f := range files {
			out, _ := f.x(Options{Deadline: limit}).Extract(f.path, []byte(f.src))
			fmt.Printf("FIRSTPARSE %s %v\n", f.path, out.Files[0].Stopped)
		}
		return
	}
	if _, ok := threadCPU(); !ok {
		t.Skip("this platform does not say a thread's CPU time")
	}
	// A starved machine charges a parse more CPU than it used (its thread's caches are another's
	// between slices), so one child over the limit proves nothing: a grammar whose first use
	// counted is over it in every child.
	const attempts = 3
	var stoppedIn []string
	for i := 0; i < attempts; i++ {
		cmd := exec.Command(os.Args[0], "-test.run=^TestFirstParseIsWarm$", "-test.count=1")
		cmd.Env = append(os.Environ(), childEnv+"=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("child: %v\n%s", err, out)
		}
		seen := 0
		var stopped []string
		for _, l := range strings.Split(string(out), "\n") {
			var path string
			var was bool
			if n, _ := fmt.Sscanf(l, "FIRSTPARSE %s %t", &path, &was); n != 2 {
				continue
			}
			seen++
			if was {
				stopped = append(stopped, path)
			}
		}
		if seen != len(files) {
			t.Fatalf("child said %d of %d files:\n%s", seen, len(files), out)
		}
		if len(stopped) == 0 {
			return
		}
		stoppedIn = append(stoppedIn, strings.Join(stopped, " "))
	}
	t.Errorf("the process's first file of its language stopped at a %v limit in %d children running (%s): its grammar's first use counted", limit, attempts, strings.Join(stoppedIn, "; "))
}
