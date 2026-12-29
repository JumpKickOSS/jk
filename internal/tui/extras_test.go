package tui

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/term"
	"jumpkick.build/jk/protocol"
)

func TestTable(t *testing.T) {
	tb := NewTable("Build history", "", "Id", "Project")
	tb.Columns[1].Align = AlignRight
	tb.Row("+", "7", "shop").Row("!", "12", "billing")
	tests := []struct {
		name  string
		theme Theme
		want  []string
	}{
		{"plain", Plain, []string{
			"jk: = Build history >",
			"+---+----+---------+",
			"|   | Id | Project |",
			"+---+----+---------+",
			"| + |  7 | shop    |",
			"| ! | 12 | billing |",
			"+---+----+---------+",
		}},
		{"ansi", Theme{ANSI: true}, []string{
			" ≡ Build history  ─╮",
			"├───┬────┬─────────┤",
			"│   │ Id │ Project │",
			"├───┼────┼─────────┤",
			"│ + │  7 │ shop    │",
			"│ ! │ 12 │ billing │",
			"╰───┴────┴─────────╯",
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := tb.Lines(tc.theme)
			for i := range got {
				got[i] = term.StripANSI(got[i])
			}
			if strings.Join(got, "\n") != strings.Join(tc.want, "\n") {
				t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(tc.want, "\n"))
			}
		})
	}
	// A title wider than the columns widens the last column (plain draws the title on its own line).
	wide := NewTable("A very long table title", "K").Row("v").Lines(Theme{ANSI: true})
	if term.Columns(term.StripANSI(wide[0])) != term.Columns(term.StripANSI(wide[1])) {
		t.Errorf("title bar and rule differ in width:\n%s\n%s", wide[0], wide[1])
	}
}

func TestSlowestRanking(t *testing.T) {
	var s Slowest
	res := func(container string, ms int64, slow ...protocol.SlowCase) protocol.TestContainerResult {
		return protocol.TestContainerResult{Container: []string{container}, DurationMs: ms, Tier: "fast", Slow: slow}
	}
	s.Add("orders", res("com.acme.OrderFlowTest", 12_300, protocol.SlowCase{Case: "ships_overnight()", DurationMs: 9_800}, protocol.SlowCase{Case: "quick()", DurationMs: 999}))
	s.Add("billing", res("com.acme.InvoiceRendererTest", 4_100, protocol.SlowCase{Case: "pdf(java.nio.file.Path)[#2]", DurationMs: 2_200}))
	s.Add("billing", res("com.acme.FastTest", 400))
	replayed := res("com.acme.ReplayedTest", 50_000)
	replayed.ReplayedFrom = 3
	s.Add("billing", replayed)
	cut := res("com.acme.HungTest", 120_000) // ran as long as its bound let it
	cut.Cut = true
	s.Add("billing", cut)
	for i := range 7 {
		s.Add("many", res("m.T"+string(rune('a'+i)), int64(1000+i)))
	}
	if len(s.Containers) != SlowTop || s.Containers[0].DurationMs != 12_300 || s.Containers[1].DurationMs != 4_100 {
		t.Fatalf("containers %+v", s.Containers)
	}
	if len(s.Cases) != 2 || s.Cases[1].Case != "pdf(java.nio.file.Path)[#2]" {
		t.Fatalf("cases %+v", s.Cases)
	}
	got := s.Lines(Plain)
	if got[0] != "Slowest tests" || !strings.HasPrefix(got[1], "  containers  12.3s  OrderFlowTest ") || !strings.HasSuffix(got[1], "orders - fast") {
		t.Errorf("first rows %q", got[:2])
	}
	if !strings.Contains(strings.Join(got, "\n"), "  cases        9.8s  OrderFlowTest#ships_overnight") ||
		!strings.Contains(strings.Join(got, "\n"), "InvoiceRendererTest#pdf[#2]") {
		t.Errorf("method rows:\n%s", strings.Join(got, "\n"))
	}
	// One member: no member column; a Go package named below its module.
	var g Slowest
	g.Add("jumpkick.build/jk", protocol.TestContainerResult{Container: []string{"jumpkick.build/jk/e2e"}, DurationMs: 19_900})
	g.Add("jumpkick.build/jk", protocol.TestContainerResult{Container: []string{"jumpkick.build/jk/internal/cas"}, DurationMs: 1_200})
	if got := g.Lines(Plain); len(got) != 3 || got[1] != "  containers  19.9s  e2e" || got[2] != "               1.2s  internal/cas" {
		t.Errorf("one member:\n%s", strings.Join(got, "\n"))
	}
	if (&Slowest{}).Lines(Plain) != nil {
		t.Error("nothing ranked prints nothing")
	}
	for _, tc := range []struct {
		ms   int64
		want string
	}{{640, "640ms"}, {1400, "1.4s"}, {125_000, "2m 05s"}, {-3, "0ms"}} {
		if got := SlowDuration(tc.ms); got != tc.want {
			t.Errorf("SlowDuration(%d) = %q, want %q", tc.ms, got, tc.want)
		}
	}
}

// A live terminal gets the settle line with no ranking above it, for one project and for a
// workspace; under -v, which appends, it has the block. (The record is TestSlowestInRenderers'.)
func TestSlowestNotOnALiveTerminal(t *testing.T) {
	for _, members := range [][]string{{"app"}, {"app", "lib"}} {
		for _, verbose := range []bool{false, true} {
			var out bytes.Buffer
			th := Theme{ANSI: true, Color: true}
			c := NewConsole(&out, &out, th, th)
			r := NewRenderer(Options{Verb: "test", Verbose: verbose, Console: c, Now: newClock().Now, NoTicker: true,
				Decision: output.Decision{Out: output.Caps{Mode: output.Interactive, Terminal: true, ANSI: true, Color: true, Live: true, Width: 100}},
				Size:     func() term.Window { return term.Window{Rows: 30, Cols: 100} }})
			if _, live := r.(*liveRenderer); live == verbose {
				t.Fatalf("verbose %v: live is %v", verbose, live)
			}
			plan := &protocol.Plan{}
			for _, m := range members {
				plan.Members = append(plan.Members, protocol.PlanMember{Member: m, Name: m})
			}
			events := []protocol.JobEvent{&protocol.JobStarted{Origin: "o", Dir: "/w"}, plan}
			for _, m := range members {
				events = append(events, &protocol.TestContainer{StepRef: protocol.StepRef{Member: m, Step: "test"},
					Result: protocol.TestContainerResult{Container: []string{"pkg"}, Tests: 3, DurationMs: 2500}})
			}
			for i, e := range events {
				r.Event(protocol.Stamp(e, 7, int64(i+1)))
			}
			r.Finish(&protocol.JobOutcome{Job: 7, Status: protocol.JobSucceeded}, nil)
			c.Close()
			got := term.StripANSI(out.String())
			if strings.Contains(got, "Slowest tests") != verbose || !strings.Contains(got, "Test") {
				t.Errorf("%d members, verbose %v:\n%s", len(members), verbose, got)
			}
		}
	}
}

// The slowest-tests line precedes the terminal job-finished line under -O jsonl, and the block
// precedes the settle line on a pipe.
func TestSlowestInRenderers(t *testing.T) {
	events := []protocol.JobEvent{
		protocol.Stamp(&protocol.JobStarted{Origin: "o", Dir: "/w"}, 7, 1),
		protocol.Stamp(&protocol.Plan{Members: []protocol.PlanMember{{Member: "app", Name: "shop"}}}, 7, 2),
		protocol.Stamp(&protocol.TestContainer{StepRef: protocol.StepRef{Member: "app", Step: "test"}, Result: protocol.TestContainerResult{Container: []string{"pkg"}, Tests: 3, DurationMs: 2500}}, 7, 3),
		protocol.Stamp(&protocol.JobFinished{Outcome: protocol.JobOutcome{Job: 7, Status: protocol.JobSucceeded}}, 7, 4),
	}
	var jl bytes.Buffer
	clock := newClock()
	m := NewRenderer(Options{Verb: "test", Decision: output.Decision{Machine: true}, Printer: output.NewPrinterClock(&jl, clock.Now), NoTicker: true})
	feed(m, events, nil, 0)
	m.Finish(&protocol.JobOutcome{Job: 7, Status: protocol.JobSucceeded}, nil)
	lines := strings.Split(strings.TrimSpace(jl.String()), "\n")
	if len(lines) != 5 || !strings.Contains(lines[3], `"type":"slowest-tests","containers":[{"member":"shop","container":"pkg","durationMs":2500}]`) ||
		!strings.Contains(lines[4], `"type":"job-finished"`) {
		t.Errorf("machine lines:\n%s", jl.String())
	}
	var out bytes.Buffer
	c := NewConsole(&out, &out, Plain, Plain)
	a := NewRenderer(Options{Verb: "test", Decision: plainDecision(false), Console: c, Now: clock.Now, NoTicker: true})
	feed(a, events, nil, 0)
	a.Finish(&protocol.JobOutcome{Job: 7, Status: protocol.JobSucceeded}, nil)
	c.Close()
	if !strings.Contains(out.String(), "Slowest tests\n  containers  2.5s  pkg\n\njk: + Test >") {
		t.Errorf("plain:\n%s", out.String())
	}
}

// A green test run that passed an outermost container only on a rerun says how many in its
// success line: green, never silently.
func TestTestTailCountsRerunContainers(t *testing.T) {
	ref := protocol.StepRef{Member: "app", Step: "test"}
	events := []protocol.JobEvent{
		protocol.Stamp(&protocol.JobStarted{Origin: "o", Dir: "/w"}, 7, 1),
		protocol.Stamp(&protocol.Plan{Members: []protocol.PlanMember{{Member: "app", Name: "shop"}}}, 7, 2),
		protocol.Stamp(&protocol.TestContainer{StepRef: ref, Result: protocol.TestContainerResult{Container: []string{"a.RaceTest"}, Tests: 1, PassedOnRerun: true}}, 7, 3),
		protocol.Stamp(&protocol.TestContainer{StepRef: ref, Result: protocol.TestContainerResult{Container: []string{"a.RaceTest", "inner"}, Tests: 1, PassedOnRerun: true}}, 7, 4),
		protocol.Stamp(&protocol.TestContainer{StepRef: ref, Result: protocol.TestContainerResult{Container: []string{"a.GreenTest"}, Tests: 2}}, 7, 5),
		protocol.Stamp(&protocol.MemberFinished{Member: "app", Status: "succeeded"}, 7, 6),
		protocol.Stamp(&protocol.JobFinished{Outcome: protocol.JobOutcome{Job: 7, Status: protocol.JobSucceeded}}, 7, 7),
	}
	var out bytes.Buffer
	c := NewConsole(&out, &out, Plain, Plain)
	a := NewRenderer(Options{Verb: "test", Decision: plainDecision(false), Console: c, Now: newClock().Now, NoTicker: true})
	feed(a, events, nil, 0)
	a.Finish(&protocol.JobOutcome{Job: 7, Status: protocol.JobSucceeded}, nil)
	c.Close()
	if !strings.Contains(out.String(), "Tests passed; 1 test container passed only on a rerun") {
		t.Errorf("plain:\n%s", out.String())
	}
}

// A test tool that names its packages and finds no test in any had nothing to run: the answer is no
// pass, whether it ran now or before.
func TestTestTailOfNoTests(t *testing.T) {
	ref := protocol.StepRef{Member: "app", Step: "test"}
	for _, status := range []string{"succeeded", "cached"} {
		for tests, want := range map[int]string{0: "No tests to run", 2: "Tests passed"} {
			events := []protocol.JobEvent{
				protocol.Stamp(&protocol.JobStarted{Origin: "o", Dir: "/w"}, 7, 1),
				protocol.Stamp(&protocol.Plan{Members: []protocol.PlanMember{{Member: "app", Name: "shop", Steps: []protocol.PlanStep{{Step: "test", Kind: "x:test"}}}}}, 7, 2),
				protocol.Stamp(&protocol.TestContainer{StepRef: ref, Result: protocol.TestContainerResult{Container: []string{"shop/a"}}}, 7, 3),
				protocol.Stamp(&protocol.TestContainer{StepRef: ref, Result: protocol.TestContainerResult{Container: []string{"shop/b"}, Tests: tests}}, 7, 4),
				protocol.Stamp(&protocol.StepFinished{StepRef: ref, Status: status}, 7, 5),
				protocol.Stamp(&protocol.MemberFinished{Member: "app", Status: "succeeded"}, 7, 6),
				protocol.Stamp(&protocol.JobFinished{Outcome: protocol.JobOutcome{Job: 7, Status: protocol.JobSucceeded}}, 7, 7),
			}
			var out bytes.Buffer
			c := NewConsole(&out, &out, Plain, Plain)
			a := NewRenderer(Options{Verb: "test", Decision: plainDecision(false), Console: c, Now: newClock().Now, NoTicker: true})
			feed(a, events, nil, 0)
			a.Finish(&protocol.JobOutcome{Job: 7, Status: protocol.JobSucceeded}, nil)
			c.Close()
			if !strings.Contains(out.String(), want) {
				t.Errorf("%s, %d tests: want %q:\n%s", status, tests, want, out.String())
			}
		}
	}
}

func liveFixture(t *testing.T, o Options) (*liveRenderer, *bytes.Buffer, *fakeClock) {
	t.Helper()
	var out bytes.Buffer
	th := Theme{ANSI: true, Color: true}
	c := NewConsole(&out, &out, th, th)
	clock := newClock()
	o.Verb, o.Console, o.Now, o.NoTicker = "build", c, clock.Now, true
	o.Decision = output.Decision{Out: output.Caps{Mode: output.Interactive, Terminal: true, ANSI: true, Color: true, Live: true, Width: 100}}
	o.Size = func() term.Window { return term.Window{Rows: 30, Cols: 100} }
	r, ok := NewRenderer(o).(*liveRenderer)
	if !ok {
		t.Fatal("not a live renderer")
	}
	return r, &out, clock
}

func TestLiveDownloadRows(t *testing.T) {
	r, out, _ := liveFixture(t, Options{})
	r.Event(protocol.Stamp(&protocol.JobStarted{Origin: "o", Dir: "/w"}, 7, 1))
	r.Event(protocol.Stamp(&protocol.Downloads{Files: 9, Settled: 2, Bytes: 3 << 20, Rows: []protocol.DownloadRow{
		{Name: "guava-33.jar", Bytes: 512 << 10, TotalBytes: 1 << 20},
		{Name: "index.json", Bytes: 40 << 10},
		{Name: "a.jar", Bytes: 1}, {Name: "b.jar", Bytes: 1}, {Name: "c.jar", Bytes: 1}, {Name: "d.jar", Bytes: 1},
		{Name: "e.jar", Bytes: 1}, {Name: "f.jar", Bytes: 1},
	}}, 7, 2))
	sc := screen(t, 30, 100, out.String()).String()
	for _, w := range []string{
		"╰─ ○ Download › 2/9 · 3.0 MiB",
		"├─ ○ ▰▰▰▰▰▱▱▱▱▱  50% guava-33.jar",
		"├─ ○          40 KiB index.json",
		"╰─ … 2 more in flight",
	} {
		if !strings.Contains(sc, w) {
			t.Errorf("screen lacks %q:\n%s", w, sc)
		}
	}
	if strings.Contains(sc, "f.jar") {
		t.Errorf("rows past maxRows shown:\n%s", sc)
	}
	r.Finish(&protocol.JobOutcome{Status: protocol.JobSucceeded}, nil)
}

func TestLiveTitleSuspendAndNotify(t *testing.T) {
	var note bytes.Buffer
	r, out, clock := liveFixture(t, Options{WindowTitle: "JumpKick - Building shop...", Notify: &Notifier{Policy: NotifyAuto, Out: &note}})
	if !strings.Contains(out.String(), term.WindowTitle("◐ JumpKick - Building shop...")) {
		t.Fatalf("no title: %q", out.String())
	}
	clock.Advance(200 * time.Millisecond)
	r.Tick()
	if strings.Contains(out.String(), "◑") {
		t.Error("the glyph swapped before 500ms")
	}
	clock.Advance(400 * time.Millisecond)
	r.Tick()
	if !strings.Contains(out.String(), term.WindowTitle("◑ JumpKick - Building shop...")) {
		t.Error("the glyph did not swap")
	}
	r.Suspend()
	mark := out.Len()
	r.Tick()
	r.Event(protocol.Stamp(&protocol.JobStarted{Origin: "o", Dir: "/w/shop"}, 7, 1))
	if out.Len() != mark {
		t.Errorf("painted while suspended: %q", out.String()[mark:])
	}
	if !strings.HasSuffix(out.String(), term.ShowCursor) {
		t.Error("suspend did not show the cursor")
	}
	r.Resume()
	if out.Len() == mark || !strings.Contains(out.String()[mark:], term.HideCursor) {
		t.Error("resume did not repaint")
	}
	clock.Advance(90 * time.Second)
	r.Finish(&protocol.JobOutcome{Status: protocol.JobSucceeded, DurationMs: 90_000}, nil)
	if !strings.Contains(out.String(), term.WindowTitleClear) {
		t.Error("the title was not cleared")
	}
	if want := term.DesktopNotify(NotifyTitle, "Build complete for shop (took 1m 30s)"); note.String() != want {
		t.Errorf("notification %q, want %q", note.String(), want)
	}
}

func TestNotifyPolicy(t *testing.T) {
	for _, tc := range []struct {
		p                 NotifyPolicy
		estimate, elapsed time.Duration
		want              bool
	}{
		{NotifyAuto, 0, 59 * time.Second, false},
		{NotifyAuto, 0, time.Minute, true},
		{NotifyAuto, 2 * time.Minute, time.Second, true},
		{NotifyAlways, 0, 0, true},
		{NotifyNever, time.Hour, time.Hour, false},
	} {
		if got := ShouldNotify(tc.p, tc.estimate, tc.elapsed); got != tc.want {
			t.Errorf("%+v: %v", tc, got)
		}
	}
	for _, tc := range []struct {
		word, subject string
		d             time.Duration
		want          string
	}{
		{"failed", "", 712 * time.Millisecond, "Build failed for project (took 712ms)"},
		{"complete", "shop", 18 * time.Second, "Build complete for shop (took 18s)"},
		{"cancelled", "shop", 3723 * time.Second, "Build cancelled for shop (took 1h 2m 3s)"},
	} {
		if got := NotifyMessage(tc.word, tc.subject, tc.d); got != tc.want {
			t.Errorf("%q, want %q", got, tc.want)
		}
	}
	if VerbTitle("test", "shop") != "JumpKick - Testing shop..." || VerbTitle("lint", "") != "JumpKick - Lint..." {
		t.Error("verb titles")
	}
}

func TestDrainView(t *testing.T) {
	var out bytes.Buffer
	th := Theme{ANSI: true, Color: true}
	c := NewConsole(&out, &out, th, th)
	clock := newClock()
	v := NewDrainView(c, 2, clock.Now, func() term.Window { return term.Window{Rows: 10, Cols: 80} })
	clock.Advance(14 * time.Second)
	v.SetJobs(1)
	v.Tick()
	sc := screen(t, 10, 80, out.String()).String()
	for _, w := range []string{"Daemon", "Draining 1 job… +14s", "Wait for jobs to finish, or press Ctrl-X to stop the daemon now"} {
		if !strings.Contains(sc, w) {
			t.Errorf("screen lacks %q:\n%s", w, sc)
		}
	}
	v.Settle("stopped line")
	c.Close()
	sc = screen(t, 10, 80, out.String()).String()
	if strings.Contains(sc, "Draining") || !strings.Contains(sc, "stopped line") {
		t.Errorf("settled screen:\n%s", sc)
	}
	if got := DrainingMessage(1, time.Time{}); got != "Daemon is stopping after 1 running job; `jk daemon stop -n` stops it now" {
		t.Error(got)
	}
}

// A failed case is named with its message even when the pack reports it only as a case (the Go
// pack), once when a diagnostic says the same, in plain and ANSI output.
func TestFailedCasesAreNamed(t *testing.T) {
	failed := protocol.TestResult{Test: protocol.TestID{Container: []string{"example.com/tiny/calc", "TestMul"}, Case: "small"},
		Outcome: protocol.TestFailed, Message: "Mul(2, 3) = 6, want 7", Location: &protocol.Location{File: "calc/calc_test.go", Line: 22}}
	for _, tc := range []struct {
		name  string
		theme Theme
		diag  bool
	}{{"plain", Plain, false}, {"plain with a diagnostic too", Plain, true}, {"ansi", Theme{ANSI: true, Color: true}, false}} {
		t.Run(tc.name, func(t *testing.T) {
			events := []protocol.JobEvent{
				protocol.Stamp(&protocol.JobStarted{Origin: "o", Dir: "/w"}, 7, 1),
				protocol.Stamp(&protocol.Plan{Members: []protocol.PlanMember{{Member: ".", Name: "tiny"}}}, 7, 2),
				protocol.Stamp(&protocol.TestCase{StepRef: protocol.StepRef{Member: ".", Step: "go:test:calc"}, Result: failed}, 7, 3),
				protocol.Stamp(&protocol.TestCase{StepRef: protocol.StepRef{Member: ".", Step: "go:test:calc"}, Result: protocol.TestResult{Test: protocol.TestID{Container: []string{"example.com/tiny/calc"}, Case: "TestAdd"}, Outcome: protocol.TestPassed}}, 7, 4),
			}
			if tc.diag {
				test := failed.Test
				events = append(events, protocol.Stamp(&protocol.DiagnosticEvent{Member: ".", Step: "go:test:calc", Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityError, Code: "test-failure", Message: failed.Message, Test: &test}}, 7, 5))
			}
			events = append(events, protocol.Stamp(&protocol.MemberFinished{Member: ".", Status: "failed"}, 7, 6),
				protocol.Stamp(&protocol.JobFinished{Outcome: protocol.JobOutcome{Job: 7, Status: protocol.JobFailed, ExitCode: ExitTestsFailed}}, 7, 7))
			var out bytes.Buffer
			c := NewConsole(&out, &out, tc.theme, tc.theme)
			a := NewRenderer(Options{Verb: "test", Decision: plainDecision(false), Console: c, Now: newClock().Now, NoTicker: true})
			feed(a, events, nil, 0)
			code := a.Finish(&protocol.JobOutcome{Job: 7, Status: protocol.JobFailed, ExitCode: ExitTestsFailed}, nil)
			c.Close()
			s := out.String()
			if !strings.Contains(s, "TestMul.small") || !strings.Contains(s, "Mul(2, 3) = 6, want 7") || !strings.Contains(s, "calc/calc_test.go:22") ||
				!strings.Contains(s, "1 test failed") || strings.Count(s, "Mul(2, 3) = 6, want 7") != 1 || strings.Contains(s, "TestAdd") || code != ExitTestsFailed {
				t.Errorf("exit %d, output:\n%s", code, s)
			}
		})
	}
}
