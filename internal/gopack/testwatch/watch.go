// Package testwatch is `jk gotest`: it runs a go test -json command, passing its stream through,
// and takes a package's test binary for hung when it runs far longer than the package took before.
//
// The stream is kept as the run's result and may be read in another checkout or on another machine,
// so the file a testing.T line starts with under -fullpath is written portable (testjson.Portable).
// And a line of a test's output is one event: go gives one longer than 4 KiB in pieces, and jkd, which
// masks the secrets in the stream event by event, would not know one that lies in two (joined).
//
// go test is run as the caller wrote it: no -timeout is added, so go's own test cache keeps the
// key a plain go test run has (it keys a package's cached result on -timeout), and a -timeout the
// caller set still applies: the Go pack then asks for no watch (-unwatched).
//
// The watch reads the stream as go test writes it: a package's "start" (written as its test
// binary starts: what the go command compiled before it is not the package's time), the tests
// that run, pause, continue and end, and the package's own end. A package may run
//
//	a package with remembered walls:      max(floor, Times x the longest of them)
//	a package never timed:                4 x floor
//	a package cut before it was ever timed: 16 x floor
//
// with a floor of 90 s (JK_TEST_HUNG_FLOOR shortens it for jk's own end-to-end tests). The walls
// are what jkd remembers of the package's last ten timed runs (${testTimes}); a run cut as hung is
// never timed, so a test that hangs again is cut at the same bound.
//
// Why these numbers. A package that took seconds is taken for hung after a minute and a half:
// long enough that a loaded machine (parallel agents, a cold disk) running it many times slower
// does not cut it, short enough that an agent hears of a hang within its build's wait. Five times a
// slow package's slowest remembered run is the same room for a long suite: jk's own slowest
// packages took 91 s alone (internal/graphsvc) and 2m34s in a loaded gate, inside the 7m35s five
// times the first gives. A package never timed (a new one, or a fresh home) gets six minutes: its
// first run's length is unknown; one cut then with no timing of its own gets 24, past go test's
// own ten, so a long suite with no history is cut at most once where go test alone would not.
//
// A package's bound ends with its result: the go command's own line for it ("ok  \t<pkg>\t…" or
// "FAIL\t<pkg>\t…", written once its test binary has exited) or its final event, which follows
// after go has saved the result to its cache, a while on a loaded machine. A package whose binary
// is already gone when the bound comes (exited, its result not yet read) is not cut: it has a
// grace for its result to arrive, and only past that is it cut as before (go test then is waiting
// on output a leaked child holds, or is stuck itself, and the whole run is ended).
//
// Past its bound the watch writes a testjson.CutAction event naming the package's running tests
// and how long each has run, then stops the package's test binary, a child of go test named for
// the package (<name>.test): on Unix with SIGQUIT, whose goroutine dump says where each test is
// blocked, ending it after a grace if it does not exit; on Windows, where there is no SIGQUIT, by
// ending it (the tests are named, without where they were blocked). go test reports the package
// failed and runs the others on. When the binary cannot be told apart (two running packages'
// binaries share a name, or the platform's process table cannot be read) the watch ends the whole
// run instead: every test that had not finished is reported, the finished packages' results kept.
package testwatch

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/gopack/testjson"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/protocol"
)

// Command is the jk sub-command: `jk gotest -times FILE -- go test -json ...`.
const Command = "gotest"

// withheld are the variables that say how one jk command answers its caller and which remote cache
// it uses. They are no business of a project's tests, so the go test run here does not get them, and
// the Go pack leaves them out of the step's key: an agent's run and a person's, or the CI that
// uploads results and the machine that only reads them, share one.
var withheld = []string{"JK_AGENT", "JK_CACHE_REMOTE", "JK_CACHE_REMOTE_WRITE"}

// FreshEnv, set, asks jk gotest for a run of the tests that go's own cache does not answer: go test then
// has -count=1, ahead of the caller's flags.
const FreshEnv = "JK_GOTEST_FRESH"

// ofJk are the variables jk gives this process for itself, which the go test run here does not get.
var ofJk = []string{FreshEnv, protocol.MemoryBudgetEnv}

// Withheld reports whether name is a variable the go test run here does not get, in any case.
func Withheld(name string) bool {
	return slices.ContainsFunc(withheld, func(w string) bool { return strings.EqualFold(w, name) })
}

// Times is how many times a package's slowest remembered run it may take before it is taken for
// hung, above the floor.
const Times = 5

// DefaultFloor is the least a package with remembered walls may run.
const DefaultFloor = 90 * time.Second

// grace is how long a package's test binary has to dump its goroutines and exit after SIGQUIT
// before it is ended.
const grace = 10 * time.Second

// Bound is how long a package that took t before may run.
func Bound(t protocol.ContainerTimes, floor time.Duration) time.Duration {
	switch {
	case len(t.WallsMs) > 0:
		return max(floor, time.Duration(Times*slices.Max(t.WallsMs))*time.Millisecond)
	case t.Cut:
		return 16 * floor
	}
	return 4 * floor
}

// Floor is the floor of this process: JK_TEST_HUNG_FLOOR (a duration) when set, else
// DefaultFloor.
func Floor() time.Duration {
	if d, err := time.ParseDuration(os.Getenv("JK_TEST_HUNG_FLOOR")); err == nil && d > 0 {
		return d
	}
	return DefaultFloor
}

// Main is `jk gotest` with args, the arguments after the sub-command: it runs the command after
// "--" and returns its exit status.
func Main(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("jk "+Command, flag.ContinueOnError)
	fs.SetOutput(stderr)
	timesFile := fs.String("times", "", "a TestTimes file: what each package took before")
	unwatched := fs.Bool("unwatched", false, "cut no package: the command bounds its own run")
	goroot := fs.String("goroot", "", "the toolchain's GOROOT")
	unset := fs.String("withhold", "", "a variable the command does not get")
	modcache := fs.String("modcache", "", "the module cache (GOMODCACHE)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	argv := fs.Args()
	if len(argv) == 0 {
		fmt.Fprintln(stderr, "jk "+Command+": no command after --")
		return 2
	}
	var times protocol.TestTimes
	if *timesFile != "" {
		if b, err := os.ReadFile(*timesFile); err == nil {
			if err := json.Unmarshal(b, &times); err != nil {
				fmt.Fprintf(stderr, "jk %s: %s: %v\n", Command, *timesFile, err)
				return 2
			}
		}
	}
	if os.Getenv(FreshEnv) != "" && len(argv) > 1 && argv[1] == "test" {
		argv = slices.Insert(slices.Clone(argv), 2, "-count=1")
	}
	cmd := proc.Command(argv[0], argv[1:]...)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return Withheld(name) || slices.Contains(ofJk, name) || name == *unset
	})
	cmd.Stderr = stderr
	cmd.Stdin = os.Stdin
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		fmt.Fprintf(stderr, "jk %s: %v\n", Command, err)
		return 1
	}
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(stderr, "jk %s: %v\n", Command, err)
		return 1
	}
	w := newWatch(stdout, times.Containers, Floor(), osProcs{parent: cmd.Process.Pid, end: func() { _ = cmd.Process.Kill() }})
	if wd, err := os.Getwd(); err == nil {
		w.dirs = testjson.NewDirs(wd, *goroot, *modcache)
	}
	done := make(chan struct{})
	go func() {
		if *unwatched {
			return
		}
		tick := time.NewTicker(250 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				w.tick()
			}
		}
	}()
	r := bufio.NewReaderSize(pipe, 64<<10)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			w.line(line)
		}
		if err != nil {
			break
		}
	}
	close(done)
	w.finish()
	err = cmd.Wait()
	var exit *exec.ExitError
	switch {
	case err == nil:
		if w.endedAll() {
			return 1
		}
		return 0
	case errors.As(err, &exit) && exit.ExitCode() > 0:
		return exit.ExitCode()
	}
	fmt.Fprintf(stderr, "jk %s: %v\n", Command, err)
	return 1
}

// procs finds and stops a run's test binaries.
type procs interface {
	// binaries are the pids of the run's processes named name.
	binaries(name string) ([]int, error)
	// quit stops pid with its goroutine dump where the platform can (dumps).
	quit(pid int) error
	kill(pid int) error
	// endAll ends the whole run.
	endAll()
}

// watch is the state of one run's stream.
type watch struct {
	mu     sync.Mutex
	out    io.Writer
	now    func() time.Time
	times  map[string]protocol.ContainerTimes
	floor  time.Duration
	procs  procs
	dumps  bool // quit dumps goroutines (Unix)
	pkgs   map[string]*pkgRun
	order  []string
	ended  bool
	exeExt string
	dirs   *testjson.Dirs // nil: files as go names them
	// part is, by package, the output of a line still without its end.
	part map[string]*testjson.Event
}

type pkgRun struct {
	start   time.Time
	bound   time.Duration
	running map[string]time.Time // tests running (not paused), by when they started
	paused  map[string]bool
	done    bool
	cutAt   time.Time
	pid     int
	killed  bool
	goneAt  time.Time // when the bound found the binary gone, its result not yet read
}

func newWatch(out io.Writer, times map[string]protocol.ContainerTimes, floor time.Duration, p procs) *watch {
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	return &watch{out: out, now: time.Now, times: times, floor: floor, procs: p, dumps: quitDumps,
		pkgs: map[string]*pkgRun{}, exeExt: ext, part: map[string]*testjson.Event{}}
}

// longestEvent bounds the output one event is joined to: a longer line without an end is several, cut
// between words, each end marked: jkd, which masks the project's secrets, then knows one that the cut goes
// through. Its JSON stays under the longest line jkd reads (proc.DefaultMaxLine).
const longestEvent = 128 << 10

// joined passes b, the event ev of the stream, through, unless it is a part of a line: that waits for the
// rest, which is any next event of its package but more output of its test and kind.
func (w *watch) joined(b []byte, ev *testjson.Event) {
	was := w.part[ev.Package]
	ends := ev.Action != "output" || strings.HasSuffix(ev.Output, "\n")
	if was == nil && ends {
		w.write(b)
		return
	}
	if was != nil {
		if ev.Action != "output" || was.Test != ev.Test || was.OutputType != ev.OutputType {
			w.flush(ev.Package)
			w.joined(b, ev)
			return
		}
		was.Output += ev.Output
	} else {
		was = ev
		w.part[ev.Package] = ev
	}
	for len(was.Output) > longestEvent {
		head := *was
		n := proc.CutLine([]byte(was.Output), longestEvent)
		head.Output, was.Output = was.Output[:n]+secrets.Cut, secrets.Cut+was.Output[n:]
		w.encode(&head)
	}
	if ends {
		w.flush(ev.Package)
	}
}

// flush passes on what waits of pkg's output.
func (w *watch) flush(pkg string) {
	if ev := w.part[pkg]; ev != nil {
		delete(w.part, pkg)
		w.encode(ev)
	}
}

// finish passes on what waits of any package's, once the stream has ended.
func (w *watch) finish() {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, pkg := range slices.Sorted(maps.Keys(w.part)) {
		w.flush(pkg)
	}
}

func (w *watch) encode(ev *testjson.Event) {
	if b, err := json.Marshal(ev); err == nil {
		w.write(append(b, '\n'))
	}
}

// write writes one line of the stream, its files portable (dirs).
func (w *watch) write(b []byte) { _, _ = w.out.Write(w.dirs.Portable(b)) }

// line passes one line of the stream through and follows it.
func (w *watch) line(b []byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	var ev testjson.Event
	if len(b) == 0 || b[0] != '{' || json.Unmarshal(b, &ev) != nil || ev.Package == "" {
		w.write(b)
		return
	}
	pass := ev // joined may keep it
	w.joined(b, &pass)
	now := w.now()
	p := w.pkgs[ev.Package]
	if p == nil {
		if ev.Action != "start" {
			return
		}
		p = &pkgRun{start: now, bound: Bound(w.times[ev.Package], w.floor), running: map[string]time.Time{}, paused: map[string]bool{}}
		w.pkgs[ev.Package] = p
		w.order = append(w.order, ev.Package)
		return
	}
	if ev.Test == "" {
		switch ev.Action {
		case "pass", "fail", "skip":
			p.done = true
		case "output":
			if resultLine(ev.Package, ev.Output) {
				p.done = true
			}
		}
		return
	}
	switch ev.Action {
	case "run":
		p.running[ev.Test] = now
	case "pause":
		p.paused[ev.Test] = true
	case "cont":
		delete(p.paused, ev.Test)
	case "pass", "fail", "skip":
		delete(p.running, ev.Test)
		delete(p.paused, ev.Test)
	}
}

// tick cuts each package past its bound, and ends a cut one's binary that outlived its grace.
func (w *watch) tick() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ended {
		return
	}
	now := w.now()
	for _, name := range w.order {
		p := w.pkgs[name]
		switch {
		case p.done:
		case p.cutAt.IsZero() && now.Sub(p.start) >= p.bound:
			w.cut(name, p, now)
		case !p.cutAt.IsZero() && !p.killed && p.pid != 0 && now.Sub(p.cutAt) >= grace:
			p.killed = true
			_ = w.procs.kill(p.pid)
		}
		if w.ended {
			return
		}
	}
}

// cut says which of p's tests were running and stops its binary, or the whole run when the
// binary cannot be told apart.
func (w *watch) cut(name string, p *pkgRun, now time.Time) {
	pids, err := w.procs.binaries(BinaryName(name) + w.exeExt)
	if err == nil && len(pids) == 0 {
		// The binary has exited and its result is on its way: in the pipe still, or behind go's
		// write of its cache. It is cut only when no result comes within the grace.
		if p.goneAt.IsZero() {
			p.goneAt = now
		}
		if now.Sub(p.goneAt) < grace {
			return
		}
	}
	p.cutAt = now
	running := map[string]int64{}
	for t, at := range p.running {
		if !p.paused[t] {
			running[t] = now.Sub(at).Milliseconds()
		}
	}
	ev := testjson.Event{Action: testjson.CutAction, Package: name, BoundMs: p.bound.Milliseconds(), Running: running}
	ev.Time = &now
	w.flush(name)
	w.encode(&ev)
	if err != nil || len(pids) != 1 {
		w.ended = true
		w.procs.endAll()
		return
	}
	p.pid = pids[0]
	if err := w.procs.quit(p.pid); err != nil || !w.dumps {
		p.killed = true
	}
}

// resultLine reports whether out is the go command's line of pkg's result, written after its
// test binary exited: "ok  \t<pkg>\t0.012s" or "FAIL\t<pkg>\t0.012s".
func resultLine(pkg, out string) bool {
	return strings.HasPrefix(out, "ok  \t"+pkg+"\t") || strings.HasPrefix(out, "FAIL\t"+pkg+"\t")
}

// endedAll reports whether the watch ended the whole run.
func (w *watch) endedAll() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ended
}

var versionElem = regexp.MustCompile(`^v([2-9]|[1-9][0-9]+)$`)

// BinaryName is the name go test gives the test binary of the package at importPath (without
// the platform's executable extension): its last element, the one before a major version's.
func BinaryName(importPath string) string {
	dir, elem := path.Split(importPath)
	if dir != "" && versionElem.MatchString(elem) {
		elem = path.Base(path.Clean(dir))
	}
	return elem + ".test"
}

// osProcs finds the run's test binaries among the children of go test (parent).
type osProcs struct {
	parent int
	end    func()
}

func (o osProcs) binaries(name string) ([]int, error) {
	kids, err := children(o.parent)
	if err != nil {
		return nil, err
	}
	var out []int
	for _, k := range kids {
		if k.name == name {
			out = append(out, k.pid)
		}
	}
	return out, nil
}

func (o osProcs) quit(pid int) error { return quit(pid) }
func (o osProcs) kill(pid int) error { return kill(pid) }

// endAll ends go test's children, then go test.
func (o osProcs) endAll() {
	if kids, err := children(o.parent); err == nil {
		for _, k := range kids {
			_ = kill(k.pid)
		}
	}
	o.end()
}

// child is a process and the base name of its executable.
type child struct {
	pid  int
	name string
}
