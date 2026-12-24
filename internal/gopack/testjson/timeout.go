package testjson

import (
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/protocol"
)

// A package is stopped as hung in one of two ways. jk's watch of the run (jk gotest) writes a
// CutAction event naming the tests still running and how long each had run, then sends the
// package's test binary SIGQUIT, which dumps every goroutine's stack and exits (where there is no
// SIGQUIT it ends the binary, and there is no dump):
//
//	SIGQUIT: quit
//	PC=0x494861 m=0 sigcode=0
//
//	goroutine 9 gp=0x3185f9fa25a0 m=nil [chan receive]:
//	runtime.gopark(...)
//		/usr/lib/go/src/runtime/proc.go:460 +0xce fp=0x... sp=0x... pc=0x...
//	example.com/p.TestRoundTrip.func1(0x3185f9fd0b48?)
//		/src/p/rpc_test.go:58 +0x25 fp=0x... sp=0x... pc=0x...
//	testing.tRunner(...)
//
// Or the caller's own go test -timeout stops the binary, which panics with the tests still running
// and every goroutine's stack:
//
//	panic: test timed out after 2m0s
//		running tests:
//			TestRoundTrip (2m0s)
//			TestRoundTrip/log_find (2m0s)
//
//	goroutine 9 [chan receive, 2 minutes]:
//	net/rpc.(*Client).Call(...)
//		/usr/lib/go/src/net/rpc/client.go:321 +0x9b
//
// test2json gives the dump to whichever test wrote last, and no test a final event. Each running
// test without a running subtest is a cut case: how long it had run, the goroutine running it
// (the one under testing.tRunner whose first frame outside the runtime is not the testing
// package's own wait for subtests, named for the test's function where several are), where that
// goroutine is blocked as the case's message, the frame in a _test.go file as its location, and
// the goroutine's stack. Its package is a cut container.

// cutTest is what the dump says of one running test.
type cutTest struct {
	ran       time.Duration
	bound     time.Duration // the watch's bound; 0 for go test's own -timeout
	goroutine *goroutine
}

type goroutine struct {
	header string // "goroutine 9 [chan receive, 2 minutes]:"
	state  string // "chan receive"
	frames []frame
}

type frame struct {
	fn, file string // "net/rpc.(*Client).Call", "/usr/lib/go/src/net/rpc/client.go"
	line     int
}

const (
	timedOut = "panic: test timed out after "
	quitDump = "SIGQUIT: quit"
)

var (
	runningLine   = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^\s+(\S.*) \(([0-9a-zµ.]+)\)$`) })
	goroutineLine = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^goroutine \d+(?: [^\[]*)? \[([^\],]+)[^\]]*\]:$`) })
	frameFileLine = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^\t(.+?):(\d+)(?: \+0x[0-9a-f]+)?(?: fp=\S+ sp=\S+ pc=\S+)?$`)
	})
)

// goroutineLimit is how many frames of the cut goroutine the case's stack keeps.
const goroutineLimit = 40

// markCut marks p and its cut tests when p was stopped as hung: by jk's watch (a CutAction
// event, then the binary's SIGQUIT dump, if any) or by go test -timeout (its panic).
//
// A package that passed was not stopped, whatever the watch wrote: its binary exited on its own
// before the cut reached it.
func markCut(p *pkgState) {
	if p.action == "pass" || p.action == "skip" {
		return
	}
	marker := timedOut
	if p.cutBy != nil {
		marker = quitDump
	}
	dump := ""
	if i := strings.Index(p.output.String(), marker); i >= 0 {
		dump = p.output.String()[i:]
	}
	for _, t := range p.tests {
		if dump != "" {
			break
		}
		if i := strings.Index(t.output.String(), marker); i >= 0 {
			dump = t.output.String()[i:]
		}
	}
	if dump == "" && p.cutBy == nil {
		return
	}
	p.cut = true
	running, gs := parseDump(dump)
	var bound time.Duration
	if p.cutBy != nil {
		bound = time.Duration(p.cutBy.BoundMs) * time.Millisecond
		running = map[string]time.Duration{}
		for name, ms := range p.cutBy.Running {
			running[name] = time.Duration(ms) * time.Millisecond
		}
	}
	used := map[*goroutine]bool{}
	for _, name := range leaves(running) {
		t := p.tests[name]
		if t == nil || t.action != "" {
			continue
		}
		g := testGoroutine(gs, name, used)
		if g != nil {
			used[g] = true
		}
		t.cut = &cutTest{ran: running[name], bound: bound, goroutine: g}
	}
	// A test that had not finished and was not running (a parallel one waiting its turn) was
	// stopped with the binary: aborted, not failed.
	for _, t := range p.tests {
		if len(running) > 0 && t.action == "" && t.cut == nil && len(t.children) == 0 {
			t.stopped = true
		}
	}
}

// parseDump reads the running tests (name to how long it ran) and the goroutines of a dump.
func parseDump(dump string) (map[string]time.Duration, []*goroutine) {
	running := map[string]time.Duration{}
	var gs []*goroutine
	var g *goroutine
	inRunning := false
	lines := strings.Split(dump, "\n")
	for i, l := range lines {
		l = strings.TrimRight(l, "\r")
		switch {
		case strings.TrimSpace(l) == "running tests:":
			inRunning = true
			continue
		case strings.TrimSpace(l) == "":
			inRunning, g = false, nil
			continue
		}
		if inRunning {
			if m := runningLine().FindStringSubmatch(l); m != nil {
				d, _ := time.ParseDuration(m[2])
				running[m[1]] = d
			}
			continue
		}
		if m := goroutineLine().FindStringSubmatch(l); m != nil {
			g = &goroutine{header: l, state: m[1]}
			gs = append(gs, g)
			continue
		}
		if g == nil || strings.HasPrefix(l, "\t") || strings.HasPrefix(l, "created by ") {
			continue
		}
		f := frame{fn: l}
		if j := strings.LastIndexByte(l, '('); j > 0 {
			f.fn = l[:j]
		}
		if i+1 < len(lines) {
			if m := frameFileLine().FindStringSubmatch(strings.TrimRight(lines[i+1], "\r")); m != nil {
				f.file = m[1]
				f.line, _ = strconv.Atoi(m[2])
			}
		}
		g.frames = append(g.frames, f)
	}
	return running, gs
}

// leaves are the running tests no other running test extends, sorted.
func leaves(running map[string]time.Duration) []string {
	var out []string
	for n := range running {
		leaf := true
		for o := range running {
			if strings.HasPrefix(o, n+"/") {
				leaf = false
				break
			}
		}
		if leaf {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

// testGoroutine is the goroutine running test name: under testing.tRunner, its first frame
// outside the runtime not the testing package's (a parent waits for its subtests there), the
// one with the test's function in its frames first; nil when none is.
func testGoroutine(gs []*goroutine, name string, used map[*goroutine]bool) *goroutine {
	top, _, _ := strings.Cut(name, "/")
	var any *goroutine
	for _, g := range gs {
		if used[g] || !g.runsTest() {
			continue
		}
		for _, f := range g.frames {
			fn := f.fn[strings.LastIndexByte(f.fn, '/')+1:]
			if strings.HasSuffix(fn, "."+top) || strings.Contains(fn, "."+top+".") {
				return g
			}
		}
		if any == nil {
			any = g
		}
	}
	return any
}

func (g *goroutine) runsTest() bool {
	tRunner := false
	for _, f := range g.frames {
		if f.fn == "testing.tRunner" {
			tRunner = true
		}
	}
	if !tRunner {
		return false
	}
	f := g.blocked()
	return f != nil && !strings.HasPrefix(f.fn, "testing.")
}

// blocked is the goroutine's first frame outside the runtime.
func (g *goroutine) blocked() *frame {
	for i := range g.frames {
		if !strings.HasPrefix(g.frames[i].fn, "runtime.") && !strings.HasPrefix(g.frames[i].fn, "internal/") {
			return &g.frames[i]
		}
	}
	return nil
}

// apply makes r a cut case, its location the first frame in a _test.go file that in finds.
func (c *cutTest) apply(r *protocol.TestResult, in func(file string) string) {
	r.Cut = &protocol.TestCut{BoundMs: c.bound.Milliseconds()}
	r.Exception = ""
	if c.ran > 0 {
		r.DurationMs = c.ran.Milliseconds()
	}
	g := c.goroutine
	if g == nil {
		r.Message, r.Stack, r.Location = "", "", nil
		return
	}
	r.Message = ""
	if f := g.blocked(); f != nil {
		r.Message = "blocked (" + g.state + ") in " + shortFunc(f.fn)
		if f.file != "" {
			r.Message += " at " + path.Base(f.file) + ":" + strconv.Itoa(f.line)
		}
	}
	r.Location = nil
	for _, f := range g.frames {
		if !strings.HasSuffix(f.file, "_test.go") {
			continue
		}
		if file := in(f.file); file != "" {
			r.Location = &protocol.Location{File: file, Line: f.line}
			break
		}
	}
	var sb strings.Builder
	sb.WriteString(g.header)
	for i, f := range g.frames {
		if i == goroutineLimit {
			sb.WriteString("\n…")
			break
		}
		sb.WriteString("\n" + f.fn + "\n\t" + f.file + ":" + strconv.Itoa(f.line))
	}
	r.Stack = sb.String()
}

// shortFunc is a function's name from its package's last element: rpc.(*Client).Call.
func shortFunc(fn string) string {
	head := fn
	if i := strings.IndexAny(head, "(["); i >= 0 {
		head = head[:i]
	}
	return fn[strings.LastIndexByte(head, '/')+1:]
}
