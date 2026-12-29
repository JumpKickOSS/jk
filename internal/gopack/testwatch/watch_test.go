package testwatch

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/gopack/testjson"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/protocol"
)

// A package may run the floor when it took seconds, five times its slowest run when that is
// longer, four floors when never timed and sixteen when cut before it was ever timed.
func TestBound(t *testing.T) {
	const floor = 90 * time.Second
	for _, c := range []struct {
		name  string
		times protocol.ContainerTimes
		want  time.Duration
	}{
		{"never timed", protocol.ContainerTimes{}, 6 * time.Minute},
		{"a hung RPC test's package, 15 ms", protocol.ContainerTimes{WallsMs: []int64{12, 15, 9}}, 90 * time.Second},
		{"18 s: five times is the floor", protocol.ContainerTimes{WallsMs: []int64{18_000}}, 90 * time.Second},
		{"jk's graphsvc, 91 s", protocol.ContainerTimes{WallsMs: []int64{91_000}}, 455 * time.Second},
		{"the longest wall counts, not the last", protocol.ContainerTimes{WallsMs: []int64{154_000, 1_000}}, 770 * time.Second},
		{"cut before it was ever timed", protocol.ContainerTimes{Cut: true}, 24 * time.Minute},
		{"timed walls outweigh an old cut", protocol.ContainerTimes{WallsMs: []int64{15}, Cut: true}, 90 * time.Second},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := Bound(c.times, floor); got != c.want {
				t.Errorf("Bound(%+v) = %v, want %v", c.times, got, c.want)
			}
		})
	}
}

func TestBinaryName(t *testing.T) {
	for in, want := range map[string]string{
		"example.com/hung/hang": "hang.test", "hang": "hang.test", "example.com/mod/v2": "mod.test",
		"example.com/mod/v1": "v1.test", "v2": "v2.test", "example.com/a/v10": "a.test",
	} {
		if got := BinaryName(in); got != want {
			t.Errorf("BinaryName(%q) = %q, want %q", in, got, want)
		}
	}
}

// fakeProcs records what the watch asks of the process table.
type fakeProcs struct {
	pids         map[string][]int
	err          error
	quits, kills []int
	ended        bool
}

func (f *fakeProcs) binaries(name string) ([]int, error) { return f.pids[name], f.err }
func (f *fakeProcs) quit(pid int) error                  { f.quits = append(f.quits, pid); return nil }
func (f *fakeProcs) kill(pid int) error                  { f.kills = append(f.kills, pid); return nil }
func (f *fakeProcs) endAll()                             { f.ended = true }

type clock struct{ t time.Time }

func (c *clock) now() time.Time      { return c.t }
func (c *clock) add(d time.Duration) { c.t = c.t.Add(d) }
func line(action, pkg, test string) []byte {
	b, _ := json.Marshal(map[string]string{"Action": action, "Package": pkg, "Test": test})
	return append(b, '\n')
}

func newTestWatch(times map[string]protocol.ContainerTimes, p *fakeProcs, dumps bool) (*watch, *bytes.Buffer, *clock) {
	var out bytes.Buffer
	c := &clock{t: time.Unix(1_800_000_000, 0)}
	w := newWatch(&out, times, 90*time.Second, p)
	w.now, w.dumps, w.exeExt = c.now, dumps, ""
	return w, &out, c
}

// cuts are the stream's cut events.
func cuts(t *testing.T, out string) []testjson.Event {
	t.Helper()
	var evs []testjson.Event
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		var ev testjson.Event
		if err := json.Unmarshal([]byte(l), &ev); err != nil {
			t.Fatalf("%q: %v", l, err)
		}
		if ev.Action == testjson.CutAction {
			evs = append(evs, ev)
		}
	}
	return evs
}

// A package past its bound is cut: an event naming its running tests (not a paused one) with how
// long each ran, then SIGQUIT to its binary alone, and the end of the binary after the grace when
// it did not exit. The stream passes through unchanged; a package that finishes is never cut.
func TestWatchCutsAPackagePastItsBound(t *testing.T) {
	p := &fakeProcs{pids: map[string][]int{"hang.test": {41}, "slow.test": {42}}}
	w, out, c := newTestWatch(map[string]protocol.ContainerTimes{"ex/hang": {WallsMs: []int64{15}}, "ex/slow": {WallsMs: []int64{30_000}}}, p, true)
	in := [][]byte{line("start", "ex/hang", ""), line("start", "ex/slow", ""), line("run", "ex/hang", "TestQuick"), line("pass", "ex/hang", "TestQuick"),
		line("run", "ex/hang", "TestRoundTrip"), line("run", "ex/hang", "TestPar"), line("pause", "ex/hang", "TestPar"), line("run", "ex/slow", "TestSlow")}
	for _, l := range in {
		w.line(l)
	}
	c.add(2 * time.Second)
	w.line(line("run", "ex/hang", "TestRoundTrip/log_find"))
	c.add(87 * time.Second)
	w.tick()
	if len(cuts(t, out.String())) != 0 || len(p.quits) != 0 {
		t.Fatalf("cut before the bound: %s %v", out, p.quits)
	}
	c.add(time.Second)
	w.tick()
	evs := cuts(t, out.String())
	if len(evs) != 1 || evs[0].Package != "ex/hang" || evs[0].BoundMs != 90_000 {
		t.Fatalf("cuts %+v", evs)
	}
	want := map[string]int64{"TestRoundTrip": 90_000, "TestRoundTrip/log_find": 88_000}
	if fmt.Sprint(evs[0].Running) != fmt.Sprint(want) {
		t.Errorf("running %v, want %v", evs[0].Running, want)
	}
	if fmt.Sprint(p.quits) != "[41]" || len(p.kills) != 0 || p.ended {
		t.Errorf("quits %v kills %v ended %v", p.quits, p.kills, p.ended)
	}
	if !strings.HasPrefix(out.String(), string(bytes.Join(in, nil))) {
		t.Errorf("the stream is not passed through:\n%s", out)
	}
	c.add(grace)
	w.tick()
	w.tick()
	if fmt.Sprint(p.kills) != "[41]" {
		t.Errorf("kills %v, want the binary that outlived its grace once", p.kills)
	}
	// The slow package (bound 150 s) finishes inside its bound.
	w.line(line("pass", "ex/slow", "TestSlow"))
	w.line(line("pass", "ex/slow", ""))
	c.add(10 * time.Minute)
	w.tick()
	if len(cuts(t, out.String())) != 1 || w.endedAll() {
		t.Errorf("a finished package was cut: %s", out)
	}
}

func output(pkg, out string) []byte {
	b, _ := json.Marshal(map[string]string{"Action": "output", "Package": pkg, "Output": out})
	return append(b, '\n')
}

// A package's bound ends with its result. The go command writes its "ok" (or "FAIL") line once the
// binary has exited and the package's final event only after it saved the result to its cache, a
// while on a loaded machine: a bound that comes between the two does not cut. A bound that finds
// the binary gone with no result read yet (exited, its lines still in the pipe) waits a grace for
// them; one that finds the binary still running mid-test cuts it as ever. Every case, in a gate:
// a 6 s test allowed 7.585 s, its ok line read at 6.03 s, its final event 1.6 s later.
func TestWatchDoesNotCutAPackageThatReported(t *testing.T) {
	const pkg = "example.com/hung/slow"
	for _, c := range []struct {
		name   string
		pids   []int
		before [][]byte // read before the bound
		after  [][]byte // read after it, inside the grace
		cut    bool     // a cut event and a stop
		ended  bool     // the whole run ended
	}{
		{"its ok line, its final event behind go's cache", []int{42}, [][]byte{output(pkg, "PASS\n"), output(pkg, "ok  \t"+pkg+"\t6.029s\n")}, nil, false, false},
		{"its FAIL line", []int{42}, [][]byte{output(pkg, "FAIL\t"+pkg+"\t6.029s\n")}, nil, false, false},
		{"its final event", []int{42}, [][]byte{line("pass", pkg, "")}, nil, false, false},
		{"the binary gone, its result still in the pipe", nil, nil, [][]byte{output(pkg, "ok  \t"+pkg+"\t6.029s\n"), line("pass", pkg, "")}, false, false},
		{"the binary gone, no result past the grace", nil, nil, nil, true, true},
		{"a test's own output naming ok is no result", []int{42}, [][]byte{output(pkg, "ok  \texample.com/hung/other\t1s\n")}, nil, true, false},
		{"the binary running mid-test", []int{42}, nil, nil, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := &fakeProcs{pids: map[string][]int{"slow.test": c.pids}}
			w, out, clk := newTestWatch(map[string]protocol.ContainerTimes{pkg: {WallsMs: []int64{1517}}}, p, true)
			w.floor = 2 * time.Second
			w.line(line("start", pkg, ""))
			w.line(line("run", pkg, "TestSlow"))
			clk.add(6020 * time.Millisecond)
			w.line(line("pass", pkg, "TestSlow"))
			for _, l := range c.before {
				w.line(l)
			}
			clk.add(1600 * time.Millisecond) // past the 7.585 s bound
			w.tick()
			for _, l := range c.after {
				w.line(l)
			}
			for range 3 {
				clk.add(grace)
				w.tick()
			}
			if got := len(cuts(t, out.String())) == 1; got != c.cut {
				t.Errorf("cut %v, want %v: %s", got, c.cut, out)
			}
			stopped := len(p.quits) > 0 || p.ended
			if stopped != c.cut || p.ended != c.ended || w.endedAll() != c.ended {
				t.Errorf("quits %v kills %v ended %v, want cut %v ended %v", p.quits, p.kills, p.ended, c.cut, c.ended)
			}
		})
	}
}

// Where SIGQUIT is not there, the binary is ended at once; when its binary cannot be told apart
// (two of one name, or no process table) the whole run is ended.
func TestWatchEndsWhatItCannotQuit(t *testing.T) {
	for _, c := range []struct {
		name         string
		procs        *fakeProcs
		dumps        bool
		quits, kills string
		ended        bool
	}{
		{"no SIGQUIT", &fakeProcs{pids: map[string][]int{"hang.test": {41}}}, false, "[41]", "[]", false},
		{"two binaries of one name", &fakeProcs{pids: map[string][]int{"hang.test": {41, 43}}}, true, "[]", "[]", true},
		{"no binary", &fakeProcs{}, true, "[]", "[]", true},
		{"no process table", &fakeProcs{err: errors.New("no")}, true, "[]", "[]", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, out, clk := newTestWatch(nil, c.procs, c.dumps)
			w.line(line("start", "ex/hang", ""))
			w.line(line("run", "ex/hang", "TestRoundTrip"))
			clk.add(6 * time.Minute)
			w.tick()
			clk.add(grace)
			w.tick()
			if evs := cuts(t, out.String()); len(evs) != 1 || evs[0].BoundMs != 360_000 {
				t.Errorf("cuts %+v, want one at the 6 min of a package never timed", evs)
			}
			if fmt.Sprint(c.procs.quits) != c.quits || fmt.Sprint(c.procs.kills) != c.kills || c.procs.ended != c.ended || w.endedAll() != c.ended {
				t.Errorf("quits %v kills %v ended %v", c.procs.quits, c.procs.kills, c.procs.ended)
			}
		})
	}
}

// jk gotest over a real go test: the hung package's binary is stopped near the floor and dumps
// where its test is blocked, the other package passes, go test's argv is the caller's, and the
// stream is go test's with the cut event in it.
func TestMainCutsAHungPackage(t *testing.T) {
	if testing.Short() {
		t.Skip("-short: runs go test")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the dump is a Unix SIGQUIT's; Windows ends the binary (TestWatchEndsWhatItCannotQuit)")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go on PATH")
	}
	dir := t.TempDir()
	files := map[string]string{
		"go.mod":            "module example.com/w\n\ngo 1.24\n",
		"hang/hang_test.go": "package hang\n\nimport \"testing\"\n\nfunc TestQuick(t *testing.T) {}\n\nfunc TestRoundTrip(t *testing.T) {\n\tch := make(chan int)\n\t<-ch\n}\n",
		"ok/ok_test.go":     "package ok\n\nimport \"testing\"\n\nfunc TestOK(t *testing.T) {}\n",
	}
	for p, text := range files {
		f := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	times := filepath.Join(dir, "times.json")
	if err := os.WriteFile(times, []byte(`{"containers":{"example.com/w/hang":{"wallsMs":[5]}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JK_TEST_HUNG_FLOOR", "2s")
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOCACHE", filepath.Join(t.TempDir(), "gocache"))
	wd, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(wd)
	var out, errOut bytes.Buffer
	start := time.Now()
	code := Main([]string{"-times", times, "--", goBin, "test", "-json", "./..."}, &out, &errOut)
	if code == 0 {
		t.Fatalf("a hung package: exit 0\n%s\n%s", out.String(), errOut.String())
	}
	r, err := testjson.Parse(&out, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var hung, ok *protocol.TestResult
	for i, c := range r.Cases {
		switch c.Test.Case {
		case "TestRoundTrip":
			hung = &r.Cases[i]
		case "TestOK":
			ok = &r.Cases[i]
		}
	}
	if hung == nil || hung.Cut == nil || hung.Cut.BoundMs != 2000 || !strings.HasPrefix(hung.Message, "blocked (chan receive) in hang.TestRoundTrip at hang_test.go:9") {
		t.Fatalf("hung case %+v\n%s", hung, errOut.String())
	}
	if ok == nil || ok.Outcome != protocol.TestPassed {
		t.Errorf("the other package's test %+v", ok)
	}
	t.Logf("cut after %v (bound 2 s, compiling included)", time.Since(start))
}

// The go test run here is not given the variables the Go pack leaves out of the step's key
// (secrets.OfCommand), nor what jk tells jk gotest alone, and is given every other.
func TestMainWithholdsJksOwn(t *testing.T) {
	sh, err := exec.LookPath("env")
	if err != nil {
		t.Skip("no env command")
	}
	for _, n := range slices.Concat(secrets.OfCommand, ofJk) {
		t.Setenv(n, "withheld-value")
	}
	t.Setenv("TESTWATCH_PROBE", "given")
	t.Setenv("GOROOT", "withheld-value")
	var out, errs bytes.Buffer
	if code := Main([]string{"-unwatched", "-withhold", "GOROOT", "--", sh}, &out, &errs); code != 0 {
		t.Fatalf("exit %d: %s", code, &errs)
	}
	if strings.Contains(out.String(), "withheld-value") || !strings.Contains(out.String(), "TESTWATCH_PROBE=given") {
		t.Errorf("the run's environment:\n%s", &out)
	}
}

// Asked for a fresh run, go test is given -count=1 ahead of the caller's flags, and nothing in its
// environment says so.
func TestMainRunsTheTestsFresh(t *testing.T) {
	echo, err := exec.LookPath("echo")
	if err != nil {
		t.Skip("no echo command")
	}
	for value, want := range map[string]string{"": "test -json -count=2 .\n", "1": "test -count=1 -json -count=2 .\n"} {
		t.Setenv(FreshEnv, value)
		var out, errs bytes.Buffer
		if code := Main([]string{"-unwatched", "--", echo, "test", "-json", "-count=2", "."}, &out, &errs); code != 0 || out.String() != want {
			t.Errorf("%s=%q: exit %d, ran go %q, want %q (%s)", FreshEnv, value, code, &out, want, &errs)
		}
	}
}

// A line of output go gives in pieces is one event, so that what reads the stream event by event sees a
// word whole; one with no end waits for no more than the package's next event, or the stream's end.
func TestWatchJoinsALineGivenInPieces(t *testing.T) {
	out := func(test, text string) testjson.Event {
		return testjson.Event{Action: "output", Package: "ex/a", Test: test, Output: text}
	}
	run := testjson.Event{Action: "run", Package: "ex/a", Test: "TestB"}
	long := strings.Repeat("x", longestEvent-10) + " "
	for _, c := range []struct {
		name     string
		in, want []testjson.Event
	}{
		{"whole lines", []testjson.Event{out("TestA", "a\n"), out("TestA", "b\n")}, []testjson.Event{out("TestA", "a\n"), out("TestA", "b\n")}},
		{"pieces", []testjson.Event{out("TestA", "hunt"), out("TestA", "er-"), out("TestA", "22\n")}, []testjson.Event{out("TestA", "hunter-22\n")}},
		{"another test", []testjson.Event{out("TestA", "a"), out("TestB", "b\n")}, []testjson.Event{out("TestA", "a"), out("TestB", "b\n")}},
		{"no end", []testjson.Event{out("TestA", "a"), run}, []testjson.Event{out("TestA", "a"), run}},
		{"the stream's end", []testjson.Event{out("TestA", "a")}, []testjson.Event{out("TestA", "a")}},
		{"too long", []testjson.Event{out("TestA", long), out("TestA", "hunter-22-hunter\n")}, []testjson.Event{out("TestA", long+secrets.Cut), out("TestA", secrets.Cut+"hunter-22-hunter\n")}},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, got, _ := newTestWatch(nil, &fakeProcs{}, false)
			for _, ev := range c.in {
				b, _ := json.Marshal(ev)
				w.line(append(b, '\n'))
			}
			w.finish()
			var want bytes.Buffer
			for _, ev := range c.want {
				b, _ := json.Marshal(ev)
				want.Write(append(b, '\n'))
			}
			if got.String() != want.String() {
				t.Errorf("got\n%.300s\nwant\n%.300s", got, &want)
			}
		})
	}
}
