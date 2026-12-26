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

	ts "github.com/odvcencio/gotreesitter"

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

// wholeAttempts is how many attempts TestLimitIsTheParsesCPUTime gives a parse that fits its limit
// to prove something: one stopped once it had used the CPU parseTree allows it was stopped as it
// should be, and one done within the limit's wall time would be whole under a wall limit too.
const wholeAttempts = 10

// The limit counts the parse's own CPU time, not the wall time a busy machine stretches it to:
// with every core busy, a file whose parse fits its limit is read whole (and is neither partial
// nor stopped); one whose parse does not is still stopped.
func TestLimitIsTheParsesCPUTime(t *testing.T) {
	// Some 350 ms of CPU on a 2026 desktop core, a quarter of it the parse the limit is for and the
	// rest the reading of its tree: a twelfth is a third of the parse, and still more than one of
	// Windows's clock ticks (15.6 ms), which is all its clock can tell apart.
	methods := 7500
	if raceEnabled {
		methods = 300 // the race detector parses some fifteen times slower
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
		{"past its limit", c / 12, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			x := NewJava(Options{Deadline: tt.limit}).(*extractor)
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			extract := func() (file graph.File, wall, cpu time.Duration) {
				t.Helper()
				start := time.Now()
				c0, _ := threadCPU()
				f, err := x.Extract("big/Big.java", src)
				c1, _ := threadCPU()
				wall, cpu = time.Since(start), c1-c0
				if err != nil {
					t.Fatal(err)
				}
				file = f.Files[0]
				t.Logf("quiet parse %v of CPU, limit %v: wall %v, CPU %v, partial %v, stopped %v", c, tt.limit, wall, cpu, file.Partial, file.Stopped)
				return file, wall, cpu
			}
			if tt.whole {
				// The CPU a parse is charged under load is not the quiet parse's: a run cut short
				// starts over, the caches are another thread's between slices, and Windows charges
				// whole clock ticks (15.6 ms) to whoever runs at the tick. parseTree stops a parse
				// whose first run used half the limit, or whose second used all of it: never
				// one that used less than half the limit. It reads the same clock inside this
				// measurement, so less than that here is less there.
				for range wholeAttempts {
					file, wall, u := extract()
					switch {
					case file.Partial && !file.Stopped:
						t.Fatalf("a parse of %v CPU under a %v limit is partial, and nothing stopped it", c, tt.limit)
					case file.Stopped && u < tt.limit/2:
						t.Fatalf("a parse was stopped at %v of CPU, under half its %v limit, after %v of wall", u, tt.limit, wall)
					case !file.Stopped && wall > tt.limit:
						return
					}
				}
				t.Fatalf("none of %d attempts says whether the limit counts CPU: each was stopped for the CPU it used or ended within the limit in wall time", wholeAttempts)
			}
			// How much CPU a stopped parse may use is TestParseCPUIsBounded's.
			if file, _, _ := extract(); !file.Partial || !file.Stopped {
				t.Errorf("a parse of %v CPU under a %v limit: partial %v, stopped %v", c, tt.limit, file.Partial, file.Stopped)
			}
		})
	}
}

// Whatever share of a core the thread gets, and however that changes between the runs, a parse uses
// at most one and a half times its limit in CPU, and what passes between two checks; it is run
// again only when it had the CPU less than half its first run; and one that fits the limit ends.
// The parse and both clocks are made up, so no machine's load changes the answer.
func TestParseCPUIsBounded(t *testing.T) {
	const limit, step = 100 * time.Millisecond, time.Millisecond
	for _, tt := range []struct {
		name   string
		needs  time.Duration // the whole parse's CPU
		shares []float64     // of a core, by run
		runs   int
		whole  bool
	}{
		{"fits, a quiet machine", 60 * time.Millisecond, []float64{1}, 1, true},
		{"fits, a starved machine", 60 * time.Millisecond, []float64{0.1, 0.1}, 2, true},
		{"too slow, a quiet machine", time.Hour, []float64{1}, 1, false},
		{"too slow, on the CPU half the time", time.Hour, []float64{0.5}, 1, false},
		{"too slow, a starved machine", time.Hour, []float64{0.1, 0.1}, 2, false},
		{"too slow, the CPU back in the second run", time.Hour, []float64{0.45, 1}, 2, false},
		{"fits, starved past the second run's wall", 60 * time.Millisecond, []float64{0.01, 0.01}, 2, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var cpu time.Duration
			runs, whole := 0, false
			underLimit(limit, func() (time.Duration, bool) { return cpu, true }, func(wall time.Duration, spent func() bool) bool {
				if runs == len(tt.shares) {
					t.Fatalf("run %d of a parse that is to run %d times", runs+1, tt.runs)
				}
				share := tt.shares[runs]
				runs++
				var at, used time.Duration
				for at < wall {
					at += time.Duration(float64(step) / share)
					used, cpu = used+step, cpu+step
					if used >= tt.needs {
						whole = true
						return false
					}
					if spent != nil && spent() {
						return false
					}
				}
				return true
			})
			if runs != tt.runs || whole != tt.whole {
				t.Errorf("%d runs, whole %v; want %d, %v", runs, whole, tt.runs, tt.whole)
			}
			if most := limit*3/2 + step; cpu > most {
				t.Errorf("%v of CPU under a limit of %v, want at most %v", cpu, limit, most)
			}
		})
	}
}

// The check underLimit gives a run stops the parser, and the tree says a limit stopped it.
func TestSpentCheckStopsTheParser(t *testing.T) {
	for _, l := range []language{langJava, langTS} {
		p := ts.NewParser(grammar(l))
		p.SetTimeoutMicros(uint64(time.Minute.Microseconds()))
		calls := 0
		p.SetProgressCallback(func(ts.ParseState) bool { calls++; return calls == 3 })
		src := bigJava(300)
		if l == langTS {
			src = []byte(strings.Repeat("export function f(a: number) { return g(a, 1); }\n", 600))
		}
		tree, err := p.Parse(src)
		if err != nil || tree == nil {
			t.Fatalf("language %v: tree %v, %v", l, tree, err)
		}
		if calls != 3 || !limitStopped(tree) {
			t.Errorf("language %v: %d calls, stopped %v (%s)", l, calls, limitStopped(tree), tree.ParseStopReason())
		}
		tree.Release()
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
