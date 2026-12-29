package tui

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/term"
	"jumpkick.build/jk/protocol"
)

// fakeClock is a settable clock.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *fakeClock { return &fakeClock{t: time.UnixMilli(1_767_225_600_000)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// conformanceEvents reads the job events and the submit's outcome from a transcript.
func conformanceEvents(t *testing.T, name string) ([]protocol.JobEvent, *protocol.JobOutcome) {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "..", "protocol", "conformance", name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var events []protocol.JobEvent
	var outcome *protocol.JobOutcome
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var l struct {
			From string `json:"from"`
			Msg  struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
				Result json.RawMessage `json:"result"`
			} `json:"msg"`
		}
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			t.Fatal(err)
		}
		if l.From != "jkd" {
			continue
		}
		if l.Msg.Method == protocol.MethodJobEvent {
			e, err := protocol.DecodeJobEvent(l.Msg.Params)
			if err != nil {
				t.Fatal(err)
			}
			events = append(events, e)
		}
		if l.Msg.Method == "" && len(l.Msg.Result) > 0 && bytes.Contains(l.Msg.Result, []byte(`"status"`)) {
			var o protocol.JobOutcome
			if err := json.Unmarshal(l.Msg.Result, &o); err == nil && o.Job != 0 {
				outcome = &o
			}
		}
	}
	return events, outcome
}

func plainDecision(terminal bool) output.Decision {
	return output.Decision{Out: output.Caps{Terminal: terminal, Width: 80}, Err: output.Caps{Terminal: terminal, Width: 80}}
}

func feed(r Renderer, events []protocol.JobEvent, clock *fakeClock, step time.Duration) {
	for _, e := range events {
		if clock != nil {
			clock.Advance(step)
		}
		r.Event(e)
	}
}

// The build-stream transcript on a pipe: each member's block and completion line as it
// finishes, then the settle line (the run's note is for -v and the agent channels). A tool's
// own output (the test run's "connected to …") is shown only when the tool failed, or under -v,
// as on a terminal.
func TestBuildStreamPlainPipe(t *testing.T) {
	events, outcome := conformanceEvents(t, "build-stream.jsonl")
	var out, errb bytes.Buffer
	c := NewConsole(&out, &errb, Plain, Plain)
	clock := newClock()
	r := NewRenderer(Options{Verb: "build", Decision: plainDecision(false), Console: c, Now: clock.Now, NoTicker: true})
	feed(r, events, clock, 0)
	code := r.Finish(outcome, nil)
	c.Close()
	want := strings.Join([]string{
		"",
		"lib/src/main/java/lib/Util.java:12:9: warning: [deprecation] Thread.stop() has been deprecated",
		"+ [1 of 2] lib - took 631ms",
		"Test Failure in app > 1 test failed",
		" |",
		" | FAILED MainTest.fails()",
		" |",
		" | expected 4 but was 5",
		" |",
		" |     app/src/test/java/app/MainTest.java:20",
		" |     AssertionFailedError thrown at line 20",
		" +--",
		"x [2 of 2] app -- failed",
		"jk: x Build > Failed to build app - took 2.6s",
		"",
		"",
	}, "\n")
	if out.String() != want {
		t.Errorf("pipe output\n got:\n%s\nwant:\n%s", out.String(), want)
	}
	if code != ExitTestsFailed {
		t.Errorf("exit %d, want %d (a test failed, nothing else did)", code, ExitTestsFailed)
	}
	if errb.Len() != 0 {
		t.Errorf("stderr %q", errb.String())
	}
}

// The same transcript on a terminal under --no-ansi: the "jk: * Build > …" cadence, member
// blocks held for the settle.
func TestBuildStreamPlainCadence(t *testing.T) {
	events, outcome := conformanceEvents(t, "build-stream.jsonl")
	var out, errb bytes.Buffer
	c := NewConsole(&out, &errb, Plain, Plain)
	clock := newClock()
	r := NewRenderer(Options{Verb: "build", Decision: plainDecision(true), Console: c, Now: clock.Now, NoTicker: true})
	feed(r, events, clock, 0)
	code := r.Finish(outcome, nil)
	c.Close()
	want := strings.Join([]string{
		"",
		"jk: * Build > starting...",
		"jk: * Build > ws :: 0% - prepare",
		"jk: * Build > ws :: 0% (ETA ~4s) - start",
		"jk: * Build > lib :: 20% (ETA 3s) - built",
		"JumpKick build paused - Waiting for system memory to become available...",
		"JumpKick build resumed after 1s on hold",
		"jk: * Build > ws :: 100% - done",
		"lib/src/main/java/lib/Util.java:12:9: warning: [deprecation] Thread.stop() has been deprecated",
		"Test Failure in app > 1 test failed",
		" |",
		" | FAILED MainTest.fails()",
		" |",
		" | expected 4 but was 5",
		" |",
		" |     app/src/test/java/app/MainTest.java:20",
		" |     AssertionFailedError thrown at line 20",
		" +--",
		"",
		"jk: x Build > Failed to build app - took 2.6s",
		"",
		"",
	}, "\n")
	if out.String() != want {
		t.Errorf("cadence output\n got:\n%s\nwant:\n%s", out.String(), want)
	}
	if code != ExitTestsFailed {
		t.Errorf("exit %d", code)
	}
	if bytes.IndexByte(out.Bytes(), 0x1b) >= 0 {
		t.Error("plain output carries an escape byte")
	}
	for _, b := range out.Bytes() {
		if b >= 0x80 {
			t.Fatalf("plain output is not ASCII: %q", out.String())
		}
	}
}

// ev stamps an event for a hand-built sequence.
func ev(job int64, seq *int64, e protocol.JobEvent) protocol.JobEvent {
	*seq++
	return protocol.Stamp(e, job, *seq)
}

// A successful two-member build whose test count ticks down: stage lines print once per family,
// built per member, the heartbeat after 30 s of silence says the fresh count.
func TestPlainCadenceStagesAndHeartbeat(t *testing.T) {
	var out bytes.Buffer
	c := NewConsole(&out, &out, Plain, Plain)
	clock := newClock()
	r := NewRenderer(Options{Verb: "build", Decision: plainDecision(true), Console: c, Now: clock.Now, NoTicker: true})
	var seq int64
	send := func(e protocol.JobEvent) { r.Event(ev(3, &seq, e)) }
	send(&protocol.JobStarted{Origin: "c", Verb: "build", Dir: "/w/shop"})
	send(&protocol.Plan{Weight: 100, Members: []protocol.PlanMember{
		{Member: "core", Name: "core", Weight: 50, Steps: []protocol.PlanStep{{Step: "compile", Kind: "go:compile", Stage: "compile"}, {Step: "test", Kind: "go:test", Stage: "test"}}},
		{Member: "cli", Name: "cli", Weight: 50, Steps: []protocol.PlanStep{{Step: "compile", Kind: "go:compile", Stage: "compile"}}},
	}})
	send(&protocol.Progress{Done: 0, Total: 100})
	send(&protocol.MemberStarted{Member: "core"})
	send(&protocol.StepStarted{StepRef: protocol.StepRef{Member: "core", Step: "compile"}, Kind: "go:compile"})
	send(&protocol.StepLabel{StepRef: protocol.StepRef{Member: "core", Step: "compile"}, Text: "compiling 12 sources"})
	send(&protocol.Progress{Done: 5, Total: 100})
	send(&protocol.StepFinished{StepRef: protocol.StepRef{Member: "core", Step: "compile"}, Status: "succeeded", DurationMs: 400})
	send(&protocol.StepStarted{StepRef: protocol.StepRef{Member: "core", Step: "test"}, Kind: "go:test"})
	send(&protocol.StepLabel{StepRef: protocol.StepRef{Member: "core", Step: "test"}, Text: "running 860 tests"})
	send(&protocol.Progress{Done: 9, Total: 100})
	send(&protocol.StepProgress{StepRef: protocol.StepRef{Member: "core", Step: "test"}, Done: 101, Total: 860})
	clock.Advance(10 * time.Second)
	r.(Ticker).Tick() // under 30 s: silent
	clock.Advance(21 * time.Second)
	r.(Ticker).Tick() // the heartbeat
	send(&protocol.StepFinished{StepRef: protocol.StepRef{Member: "core", Step: "test"}, Status: "succeeded", DurationMs: 31000})
	send(&protocol.Progress{Done: 50, Total: 100})
	send(&protocol.MemberFinished{Member: "core", Status: "succeeded", DurationMs: 31400})
	send(&protocol.MemberStarted{Member: "cli"})
	send(&protocol.StepFinished{StepRef: protocol.StepRef{Member: "cli", Step: "compile"}, Status: "cached", DurationMs: 1})
	send(&protocol.Progress{Done: 100, Total: 100})
	send(&protocol.MemberFinished{Member: "cli", Status: "succeeded", DurationMs: 2})
	o := protocol.JobOutcome{Job: 3, Status: protocol.JobSucceeded, DurationMs: 31_500}
	send(&protocol.JobFinished{Outcome: o})
	code := r.Finish(&o, nil)
	c.Close()
	want := strings.Join([]string{
		"",
		"jk: * Build > starting...",
		"jk: * Build > shop :: 0% - prepare",
		"jk: * Build > core :: 0% - compiling 12 sources",
		"jk: * Build > core :: 5% - running 860 tests",
		"jk: * Build > core :: 9% - running 759 tests",
		"jk: * Build > core :: 50% - built",
		"jk: * Build > cli :: 100% - built",
		"jk: * Build > shop :: 100% - done",
		"jk: + Build > Build successful. Built 1 member, 1 unchanged - took 31.5s",
		"",
		"",
	}, "\n")
	if out.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", out.String(), want)
	}
	if code != ExitOK {
		t.Errorf("exit %d", code)
	}
}

func TestPlainHeartbeatSaysWhatAWaitingStepWaitsFor(t *testing.T) {
	var out bytes.Buffer
	c := NewConsole(&out, &out, Plain, Plain)
	clock := newClock()
	r := NewRenderer(Options{Verb: "test", Decision: plainDecision(true), Console: c, Now: clock.Now, NoTicker: true})
	var seq int64
	send := func(e protocol.JobEvent) { r.Event(ev(3, &seq, e)) }
	send(&protocol.JobStarted{Verb: "test", Dir: "/w/shop"})
	send(&protocol.Eta{RemainingMs: 90_000})
	send(&protocol.Progress{Done: 0, Total: 100})
	send(&protocol.StepStarted{StepRef: protocol.StepRef{Member: "e2e", Step: "guard"}, Kind: "go:test"})
	send(&protocol.Progress{Done: 9, Total: 100})
	send(&protocol.StepWaiting{StepRef: protocol.StepRef{Member: "e2e", Step: "guard"}, For: "thread"})
	clock.Advance(31 * time.Second)
	r.(Ticker).Tick()
	r.Finish(nil, rpc.Errorf(rpc.CodeUnsupported, "test is not implemented yet"))
	got := out.String()
	for _, w := range []string{
		"jk: * Test > shop :: 0% (ETA ~1m 30s) - start",
		"jk: * Test > e2e :: waiting 31s for a free daemon thread",
		"jk: x Test > Failed to test test is not implemented yet",
	} {
		if !strings.Contains(got, w+"\n") {
			t.Errorf("missing %q in\n%s", w, got)
		}
	}
}

// A run whose every step waits says so within seconds, with the reason, on a terminal and in a log
// alike; one with a step at work, and -q, say nothing.
func TestAPlainRunSaysWhatItWaitsFor(t *testing.T) {
	const reason = "slot: kept for big:java:test, which waited longer and starts after slow:build"
	for _, tt := range []struct {
		name     string
		terminal bool
		quiet    bool
		working  bool
		want     []string
	}{
		{name: "on a terminal", terminal: true, want: []string{"5s", "35s"}},
		{name: "in a log", want: []string{"5s", "35s"}},
		{name: "a step works", working: true},
		{name: "quiet", quiet: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			clock := newClock()
			r := newAppend(Options{Title: "Build", Quiet: tt.quiet, Console: NewConsole(&out, &out, Plain, Plain), Now: clock.Now, NoTicker: true}, tt.terminal)
			var seq int64
			send := func(e protocol.JobEvent) { r.Event(ev(3, &seq, e)) }
			send(&protocol.JobStarted{Verb: "build", Dir: "/w/shop"})
			if tt.working {
				send(&protocol.StepStarted{StepRef: protocol.StepRef{Member: "m2", Step: "compile"}, Kind: "go:build"})
			}
			send(&protocol.StepWaiting{StepRef: protocol.StepRef{Member: "m1", Step: "compile"}, For: reason})
			for range 40 {
				clock.Advance(time.Second)
				if !tt.quiet { // no ticker under -q
					r.Tick()
				}
			}
			var got []string
			for line := range strings.Lines(out.String()) {
				if line = strings.TrimSuffix(line, "\n"); strings.Contains(line, "waiting ") {
					if len(line) > 80 || !strings.Contains(line, "for a free slot: kept for big:java:test") {
						t.Errorf("line %q", line)
					}
					_, after, _ := strings.Cut(line, "waiting ")
					got = append(got, strings.Fields(after)[0])
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("told at %q, want %q, in\n%s", got, tt.want, out.String())
			}
		})
	}
}

// Tests that say nothing are told of after a minute, and again each minute, with how long they have run: a
// runner that waits for ever, or a slow one. A line or a result of theirs starts the minute again.
func TestAPlainRunSaysThatQuietTestsStillRun(t *testing.T) {
	ref := protocol.StepRef{Member: "web", Step: "test"}
	for _, tt := range []struct {
		name  string
		quiet bool
		kind  string
		at    map[int]protocol.JobEvent // by second
		want  []string
	}{
		{name: "never a word", kind: "node:test", want: []string{"tests still running after 1m 00s, silent so far", "tests still running after 2m 00s, silent so far"}},
		{name: "one line, then a result", kind: "node:test", at: map[int]protocol.JobEvent{30: &protocol.Output{Member: "web", Step: "test", Line: "x"}, 80: &protocol.TestCase{StepRef: ref}},
			want: []string{"tests still running after 2m 20s, silent for 1m 00s"}},
		{name: "waits, then runs", kind: "node:test", at: map[int]protocol.JobEvent{1: &protocol.StepWaiting{StepRef: ref, For: "memory"}, 70: &protocol.StepWaiting{StepRef: ref}},
			want: []string{"tests still running after 1m 00s, silent so far"}},
		{name: "ended", kind: "node:test", at: map[int]protocol.JobEvent{30: &protocol.StepFinished{StepRef: ref, Status: "succeeded"}}},
		{name: "no tests", kind: "node:build"},
		{name: "quiet", kind: "node:test", quiet: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for _, terminal := range []bool{true, false} {
				var out bytes.Buffer
				clock := newClock()
				r := newAppend(Options{Title: "Test", Quiet: tt.quiet, Console: NewConsole(&out, &out, Plain, Plain), Now: clock.Now, NoTicker: true}, terminal)
				var seq int64
				send := func(e protocol.JobEvent) { r.Event(ev(3, &seq, e)) }
				send(&protocol.JobStarted{Verb: "test", Dir: "/w/shop"})
				send(&protocol.StepStarted{StepRef: ref, Kind: tt.kind})
				for s := 1; s <= 145; s++ {
					clock.Advance(time.Second)
					if e := tt.at[s]; e != nil {
						send(e)
					}
					if !tt.quiet { // no ticker under -q
						r.Tick()
					}
				}
				var got []string
				for line := range strings.Lines(out.String()) {
					if _, after, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "jk: * Test > web :: tests"); ok {
						got = append(got, "tests"+after)
					}
				}
				if !slices.Equal(got, tt.want) {
					t.Errorf("terminal %v: told %q, want %q, in\n%s", terminal, got, tt.want, out.String())
				}
			}
		})
	}
}

// A submit the daemon refused renders one failure wedge, in every mode, with the exit code of the
// refusal.
func TestRefusedSubmit(t *testing.T) {
	refusal := rpc.Errorf(rpc.CodeUnsupported, "build is not implemented yet")
	var out bytes.Buffer
	c := NewConsole(&out, &out, Plain, Plain)
	r := NewRenderer(Options{Verb: "build", Decision: plainDecision(false), Console: c, NoTicker: true})
	if code := r.Finish(nil, refusal); code != ExitSoftware {
		t.Errorf("exit %d", code)
	}
	c.Close()
	if out.String() != "\njk: x Build > Failed to build build is not implemented yet\n\n" {
		t.Errorf("%q", out.String())
	}
	var jl bytes.Buffer
	clock := newClock()
	m := NewRenderer(Options{Verb: "build", Decision: output.Decision{Machine: true}, Printer: output.NewPrinterClock(&jl, clock.Now), NoTicker: true})
	if code := m.Finish(nil, refusal); code != ExitSoftware {
		t.Errorf("machine exit %d", code)
	}
	want := `{"schema":1,"ts":1767225600000,"type":"job-finished","job":0,"seq":1,"outcome":{"job":0,"status":"failed","exitCode":70,"error":{"code":-32010,"message":"build is not implemented yet"}}}` + "\n"
	if jl.String() != want {
		t.Errorf("machine\n got %s\nwant %s", jl.String(), want)
	}
}

// -O jsonl: one line per event under the envelope, the event's own fields in protocol order.
func TestBuildStreamMachine(t *testing.T) {
	events, outcome := conformanceEvents(t, "build-stream.jsonl")
	var jl bytes.Buffer
	clock := newClock()
	m := NewRenderer(Options{Verb: "build", Decision: output.Decision{Machine: true}, Printer: output.NewPrinterClock(&jl, clock.Now), NoTicker: true})
	feed(m, events, nil, 0)
	if code := m.Finish(outcome, nil); code != ExitTestsFailed {
		t.Errorf("exit %d", code)
	}
	lines := strings.Split(strings.TrimSuffix(jl.String(), "\n"), "\n")
	if len(lines) != len(events) {
		t.Fatalf("%d lines for %d events", len(lines), len(events))
	}
	for _, want := range []string{
		`{"schema":1,"ts":1767225600000,"type":"job-queued","job":7,"seq":1,"origin":"c1","reason":"memory","ahead":1,"waitedMs":0,"holders":[{"job":6,"verb":"test","dir":"/contract/other","since":1767225601000}]}`,
		`{"schema":1,"ts":1767225600000,"type":"step-finished","job":7,"seq":11,"t":640,"member":"lib","step":"compile","status":"succeeded","durationMs":629,"label":"12 files","predictedMs":700,"rung":"history"}`,
		`{"schema":1,"ts":1767225600000,"type":"job-finished","job":7,"seq":29,"t":2610,"outcome":{"job":7,"status":"failed","exitCode":4,"buildNumber":27,"durationMs":2610,"errors":1,"resultsPath":"/contract/ws/target/jk-results.md"}}`,
	} {
		found := false
		for _, l := range lines {
			if l == want {
				found = true
			}
		}
		if !found {
			t.Errorf("missing line %s", want)
		}
	}
	if !strings.HasPrefix(lines[len(lines)-1], `{"schema":1,"ts":1767225600000,"type":"job-finished"`) {
		t.Error("the terminal line is last")
	}
	for _, l := range lines {
		var v map[string]any
		if err := json.Unmarshal([]byte(l), &v); err != nil {
			t.Errorf("not JSON: %s", l)
		}
	}
	// An event type this build does not know passes through whole.
	var jl2 bytes.Buffer
	m2 := NewRenderer(Options{Decision: output.Decision{Machine: true}, Printer: output.NewPrinterClock(&jl2, clock.Now), NoTicker: true})
	u, _ := protocol.DecodeJobEvent([]byte(`{"job":1,"seq":1,"type":"future-thing","x":[1,2],"html":"<a&b>"}`))
	m2.Event(u)
	if got := jl2.String(); got != `{"schema":1,"ts":1767225600000,"type":"future-thing","job":1,"seq":1,"x":[1,2],"html":"<a&b>"}`+"\n" {
		t.Errorf("unknown event %s", got)
	}
}

// The live region on a terminal, read back through a virtual screen.
func TestBuildStreamLive(t *testing.T) {
	events, outcome := conformanceEvents(t, "build-stream.jsonl")
	var out, errb bytes.Buffer
	th := Theme{ANSI: true, Color: true, Wedge: true}
	c := NewConsole(&out, &errb, th, th)
	clock := newClock()
	d := output.Decision{Out: output.Caps{Mode: output.Interactive, Terminal: true, ANSI: true, Color: true, Live: true, Width: 100}}
	size := func() term.Window { return term.Window{Rows: 30, Cols: 100} }
	status := NewTerminalStatus(StatusOSC94)
	r := NewRenderer(Options{Verb: "build", Decision: d, Console: c, Now: clock.Now, Size: size, Status: status, NoTicker: true})
	sc := func() string {
		s := screen(t, 30, 100, out.String())
		return s.String()
	}
	// Mid-build: after lib finished and app's test step is waiting.
	var mid string
	for _, e := range events {
		clock.Advance(100 * time.Millisecond)
		r.Event(e)
		if e.Header().Seq == 18 {
			mid = sc()
		}
	}
	for _, w := range []string{
		" ● Build " + SegmentEndNerd,
		" 20% · ETA 2s · 1s",
		" ╰─ ○ app › Test › Waiting for memory lease…",
		"    ✓ [1 of 2] lib took 631ms",
	} {
		if !strings.Contains(mid, w) {
			t.Errorf("mid-build screen lacks %q:\n%s", w, mid)
		}
	}
	if !strings.Contains(out.String(), term.TaskbarProgress(20)) {
		t.Error("the taskbar was not told the percent")
	}
	code := r.Finish(outcome, nil)
	c.Close()
	final := sc()
	wantTail := []string{
		" ┃ lib/src/main/java/lib/Util.java:12:9",
		"Test Failure in app › 1 test failed",
		" ✘ Build " + SegmentEndNerd + " Failed to build app took 2.6s",
	}
	for _, w := range wantTail {
		if !strings.Contains(final, w) {
			t.Errorf("settled screen lacks %q:\n%s", w, final)
		}
	}
	if strings.Contains(final, "├─") || strings.Contains(final, "ETA") {
		t.Errorf("the region was not wiped:\n%s", final)
	}
	if code != ExitTestsFailed {
		t.Errorf("exit %d", code)
	}
	if !strings.HasSuffix(out.String(), "\n\n") {
		t.Error("the envelope's closing blank")
	}
}

// A hold stands the work rows down to one waiting line and paints the bar gray; Ctrl-O shows the
// process output above the region under a rule, and the settle keeps it in scrollback.
func TestLiveHoldAndPeek(t *testing.T) {
	out := &lockedBuffer{}
	th := Theme{ANSI: true, Color: true}
	c := NewConsole(out, out, th, th)
	clock := newClock()
	d := output.Decision{Out: output.Caps{Mode: output.Interactive, Terminal: true, ANSI: true, Color: true, Live: true, Width: 80}}
	size := func() term.Window { return term.Window{Rows: 20, Cols: 80} }
	r := NewRenderer(Options{Verb: "build", Decision: d, Console: c, Now: clock.Now, Size: size, NoTicker: true})
	keys := term.NewMemory(nil)
	r.(interface{ ListenKeys(term.Session) }).ListenKeys(keys)
	var seq int64
	send := func(e protocol.JobEvent) { r.Event(ev(4, &seq, e)) }
	send(&protocol.JobStarted{Verb: "build", Dir: "/w/shop"})
	send(&protocol.Plan{Weight: 10, Members: []protocol.PlanMember{{Member: "core", Name: "core", Steps: []protocol.PlanStep{{Step: "compile", Kind: "go:compile", Stage: "compile"}}}}})
	send(&protocol.Progress{Done: 5, Total: 10})
	send(&protocol.StepStarted{StepRef: protocol.StepRef{Member: "core", Step: "compile"}, Kind: "go:compile"})
	send(&protocol.StepLabel{StepRef: protocol.StepRef{Member: "core", Step: "compile"}, Text: "compiling 12 sources"})
	send(&protocol.Output{Member: "core", Step: "compile", Line: "tool says hello"})
	shown := screen(t, 20, 80, out.String()).String()
	if strings.Contains(shown, "tool says hello") {
		t.Errorf("output shows before Ctrl-O:\n%s", shown)
	}
	if !strings.Contains(shown, " ╰─ ◎ core › Compile › compiling 12 sources") && !strings.Contains(shown, " ╰─ ○ core › Compile › compiling 12 sources") {
		t.Errorf("work row:\n%s", shown)
	}
	keys.Feed([]byte{0x0f}) // Ctrl-O
	// The key reader paints the window in more than one write: wait for the whole of it (the
	// line and the rule under it), not the first part. A loaded machine showed the line alone
	// (CI run 47529940645, inside TestRepository).
	opened := func(s string) bool {
		return strings.Contains(s, "tool says hello") && strings.Contains(s, "↑ output ↑")
	}
	deadline := time.Now().Add(10 * time.Second)
	for !opened(screen(t, 20, 80, out.String()).String()) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	shown = screen(t, 20, 80, out.String()).String()
	if !opened(shown) {
		t.Fatalf("Ctrl-O did not open the window:\n%s", shown)
	}
	send(&protocol.Output{Member: "core", Step: "compile", Line: "and again"})
	send(&protocol.HoldStarted{NeedBytes: 1 << 30, FreeBytes: 1 << 29})
	clock.Advance(3 * time.Second)
	r.(Ticker).Tick()
	shown = screen(t, 20, 80, out.String()).String()
	for _, w := range []string{"and again", " ■ Build ", "On hold 3s", HoldLine} {
		if !strings.Contains(shown, w) {
			t.Errorf("on hold, the screen lacks %q:\n%s", w, shown)
		}
	}
	if strings.Contains(shown, "compiling 12 sources") {
		t.Errorf("the hold line stands in for the rows:\n%s", shown)
	}
	send(&protocol.HoldEnded{HeldMs: 3000})
	o := protocol.JobOutcome{Job: 4, Status: protocol.JobSucceeded, DurationMs: 4000}
	send(&protocol.StepFinished{StepRef: protocol.StepRef{Member: "core", Step: "compile"}, Status: "succeeded", DurationMs: 3800})
	send(&protocol.MemberFinished{Member: "core", Status: "succeeded", DurationMs: 3900})
	send(&protocol.JobFinished{Outcome: o})
	if code := r.Finish(&o, nil); code != 0 {
		t.Errorf("exit %d", code)
	}
	shown = screen(t, 20, 80, out.String()).String()
	if !strings.Contains(shown, "tool says hello") || !strings.Contains(shown, "Build successful. Built 1 member took 4.0s") || strings.Contains(shown, "↑ output ↑") {
		t.Errorf("settled:\n%s", shown)
	}
}

// --no-progress on a colour terminal: no region, the same lines as a pipe, painted.
func TestAppendWithColour(t *testing.T) {
	events, outcome := conformanceEvents(t, "build-stream.jsonl")
	var out bytes.Buffer
	th := Theme{ANSI: true, Color: true}
	c := NewConsole(&out, &out, th, th)
	d := output.Decision{NoProgress: true, Out: output.Caps{Mode: output.Interactive, Terminal: true, ANSI: true, Color: true, Live: true, Width: 80}}
	r := NewRenderer(Options{Verb: "build", Decision: d, Console: c, NoTicker: true})
	feed(r, events, nil, 0)
	r.Finish(outcome, nil)
	shown := screen(t, 40, 100, out.String()).String()
	for _, w := range []string{"✓ [1 of 2] lib took 631ms", "✘ [2 of 2] app — failed", " ✘ Build   Failed to build app took 2.6s"} {
		if !strings.Contains(shown, w) {
			t.Errorf("lacks %q:\n%s", w, shown)
		}
	}
	if strings.Contains(out.String(), term.HideCursor) {
		t.Error("no region, no cursor games")
	}
}

// lockedBuffer is a bytes.Buffer safe to write from a renderer's goroutines and read from a test.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}
