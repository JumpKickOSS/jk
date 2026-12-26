package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/term"
	"jumpkick.build/jk/internal/term/vtscreen"
	"jumpkick.build/jk/protocol"
)

var (
	ansi = Theme{ANSI: true, Color: true}
	nerd = Theme{ANSI: true, Color: true, Wedge: true, Pill: true}
)

const csi = "\x1b["

// The plain shapes TuiModeFixturesTest freezes.
func TestPlainWedgeShapes(t *testing.T) {
	for _, tc := range []struct {
		name, got, want string
	}{
		{"ok", OKWedge("Build", "done").Line(Plain, 0), "jk: + Build > done"},
		{"fail", FailWedge("Build", "boom").Line(Plain, 0), "jk: x Build > boom"},
		{"spinner frame", Wedge{Icon: IconSpinner, Title: "Status", Message: "working"}.Line(Plain, 7), "jk: * Status > working"},
		{"format settle", OKWedge("Format", "Already formatted "+Plain.Took(547*time.Millisecond, 0)).Line(Plain, 0),
			"jk: + Format > Already formatted - took 547ms"},
		{"failed to", FailedTo(Plain, "Build", "app - took 2.6s").Line(Plain, 0), "jk: x Build > Failed to build app - took 2.6s"},
		{"cancelled", CancelledWedge(Plain, "Build", "", true, "- took 1.0s").Line(Plain, 0),
			"jk: o Build > job was cancelled by user - took 1.0s"},
		{"menu", MenuWedge("Daemon", "").Line(Plain, 0), "jk: = Daemon >"},
		{"unicode message", OKWedge("Lock", "Locking g:n… · done").Line(Plain, 0), "jk: + Lock > Locking g:n... - done"},
		{"status working", PlainStatusLine("", "Fetching", TailWorking), "jk: * Fetching - working..."},
		{"status done", PlainStatusLine("Build", "x", TailPercentDone), "jk: * Build > 100% - done"},
	} {
		if tc.got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, tc.got, tc.want)
		}
	}
	bar := MenuWedge("Installed toolchains", "").TitleBar(Plain, 40)
	if !strings.HasPrefix(bar, "jk: = Installed toolchains > ") || !strings.HasSuffix(bar, "+") || len(bar) != 40 {
		t.Errorf("title bar %q", bar)
	}
}

func TestWedgeModesDifferOnlyWherePromised(t *testing.T) {
	n := OKWedge("Clean", "ok").Line(nerd, 0)
	a := OKWedge("Clean", "ok").Line(ansi, 0)
	if !strings.Contains(n, SegmentEndNerd) || strings.Contains(a, SegmentEndNerd) {
		t.Errorf("nerd %q / ansi %q: the cap belongs to the wedge axis only", n, a)
	}
	for _, s := range []string{n, a} {
		if !strings.Contains(s, csi) || !strings.Contains(term.StripANSI(s), "Clean") || !strings.Contains(term.StripANSI(s), "ok") {
			t.Errorf("%q", s)
		}
	}
	// Without the cap the chip carries a two-space trail; with it, one.
	if got := term.StripANSI(a); got != " ✓ Clean   ok" {
		t.Errorf("ansi geometry %q", got)
	}
	if got := term.StripANSI(n); got != " ✓ Clean "+SegmentEndNerd+" ok" {
		t.Errorf("nerd geometry %q", got)
	}
	// Exact bytes of the green chip: attribute-leading truecolor SGR, as the earlier client wrote it.
	want := "\x1b[38;2;255;255;255;48;2;0;125;73m ✓ Clean  \x1b[0m ok"
	if a != want {
		t.Errorf("ansi bytes\n got %q\nwant %q", a, want)
	}
	// Colour off (NO_COLOR) keeps the glyphs and drops every colour.
	nc := OKWedge("Clean", "ok").Line(Theme{ANSI: true}, 0)
	if nc != " ✓ Clean   ok" {
		t.Errorf("no-colour %q", nc)
	}
}

func TestBar(t *testing.T) {
	plain := Plain.Bar(50, 100, 0, false)
	if plain != strings.Repeat("#", 20)+strings.Repeat("-", 20)+" 50%" {
		t.Errorf("plain bar %q", plain)
	}
	a := ansi.Bar(50, 100, 0, false)
	vis := term.StripANSI(a)
	if !strings.HasPrefix(vis, strings.Repeat("█", 20)) || !strings.HasSuffix(vis, " 50%") || term.Columns(vis) != 44 {
		t.Errorf("ansi bar %q", vis)
	}
	// An eighth-block frontier: 41/100 of 40 cells is 16.4 cells, 3 eighths.
	if v := term.StripANSI(ansi.Bar(41, 100, 0, false)); !strings.HasPrefix(v, strings.Repeat("█", 16)+"▍") {
		t.Errorf("frontier %q", v)
	}
	for _, tc := range []struct {
		num, den int64
		want     int
	}{{0, 0, 0}, {1, 3, 33}, {2, 3, 67}, {5, 0, 0}, {150, 100, 100}, {-3, 10, 0}} {
		if got := Percent(tc.num, tc.den); got != tc.want {
			t.Errorf("Percent(%d,%d) = %d, want %d", tc.num, tc.den, got, tc.want)
		}
	}
}

func TestDurations(t *testing.T) {
	for _, tc := range []struct{ got, want string }{
		{Clock(0), "0s"}, {Clock(14), "14s"}, {Clock(59), "59s"}, {Clock(60), "1m 00s"}, {Clock(62), "1m 02s"},
		{Clock(3600), "1h 00m 00s"}, {Clock(3909), "1h 05m 09s"}, {Clock(-5), "0s"},
		{ClockMillis(999), "0s"}, {ClockMillis(1000), "1s"}, {ClockMillis(-1), "0s"},
		{Human(712 * time.Millisecond), "712ms"}, {Human(999 * time.Millisecond), "999ms"},
		{Human(time.Second), "1.0s"}, {Human(3100 * time.Millisecond), "3.1s"}, {Human(59 * time.Second), "59.0s"},
		{Human(60 * time.Second), "1m 0s"}, {Human(124 * time.Second), "2m 4s"}, {Human(time.Hour), "1h 0m 0s"},
		{Human(36*time.Hour + 13*time.Minute + 5*time.Second), "1d 12h 13m 5s"},
		{Human(240*time.Hour + 7*time.Second), "10d 0h 0m 7s"}, {Human(0), "0ms"},
		{Human(59_999 * time.Millisecond), "60.0s"}, {Human(86_399 * time.Second), "23h 59m 59s"},
		{Human(2250 * time.Millisecond), "2.3s"},
		{Plain.Took(547*time.Millisecond, 0), "- took 547ms"}, {Plain.Took(1200*time.Millisecond, 0), "- took 1.2s"},
		{Plain.Took(time.Second, 274_000), "- took 1.0s, suspended 4m 34s"},
		{Plain.TookWaiting(15400*time.Millisecond, 14900), "- took 15.4s, 14.9s waiting"},
		{CoarseFloor(0), "<1s"}, {CoarseFloor(999), "<1s"}, {CoarseFloor(1000), "1s"}, {CoarseFloor(8_400), "8s"},
		{CoarseFloor(59_999), "59s"}, {CoarseFloor(60_000), "1m 0s"}, {CoarseFloor(80_000), "1m 20s"},
		{CoarseFloor(3_600_000), "60m 0s"},
		{OmitZero(-1), "—"}, {OmitZero(0), "0ms"}, {OmitZero(999), "999ms"}, {OmitZero(1000), "1s"},
		{OmitZero(60_000), "1m"}, {OmitZero(62_000), "1m 2s"}, {OmitZero(3_600_000), "1h"},
		{OmitZero(86_400_000 + 4*3_600_000 + 12_000), "1d 4h 12s"},
		{Uptime(4_000), "4s"}, {Uptime(184_000), "3m 4s"}, {Uptime(7_204_000), "2h 0m 4s"},
		{Size(812 * 1024), "812 KiB"}, {Size(3_565_158), "3.4 MiB"},
	} {
		if tc.got != tc.want {
			t.Errorf("got %q, want %q", tc.got, tc.want)
		}
	}
	if took := ansi.Took(100*time.Millisecond, 0); strings.HasPrefix(took, "- ") || !strings.Contains(took, csi) || !strings.Contains(took, "took 100ms") {
		t.Errorf("ansi took %q", took)
	}
}

func TestPlainASCII(t *testing.T) {
	for in, want := range map[string]string{
		"plain":        "plain",
		"Locking g:n…": "Locking g:n...",
		"● ○ • · ✓ ✘ ‼ ▶ ■ ≡ □": "* o - - + x ! > o = [ ]",
		"a — b – c → d ➜ e":     "a -- b - c -> d -> e",
		"⊛ ⠒↑ ▰▱ › │":           "o -^ #- > |",
		"naïve":                 "naïve",
	} {
		if got := PlainASCII(in); got != want {
			t.Errorf("PlainASCII(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPlainPhaseVocabulary(t *testing.T) {
	for in, want := range map[string]string{
		"compile": "compiling", "test": "running tests", "resolve": "resolving", "package": "packaging",
		"native": "native compiling", "image": "building image", "publish": "publishing", "": "prepare",
		"something-new": "prepare", "LOCK": "locking",
	} {
		if got := phaseStatus(in); got != want {
			t.Errorf("phaseStatus(%q) = %q, want %q", in, got, want)
		}
	}
	if n, ok := runningTestsCount("app :: running 80 tests"); !ok || n != 80 {
		t.Errorf("runningTestsCount = %d %v", n, ok)
	}
	if s, ok := compileSourcesStatus("compiling 12 Go sources"); !ok || s != "compiling 12 Go sources" {
		t.Errorf("compileSourcesStatus = %q %v", s, ok)
	}
	if !sameFamily("running 80 tests", "running 50 tests") || !sameFamily("compiling 1 sources", "compiling 9 sources") ||
		sameFamily("compiling 1 sources", "running 2 tests") {
		t.Error("sameFamily")
	}
	if got := stripLabel("app", "app :: running 3 tests"); got != "running 3 tests" {
		t.Errorf("stripLabel %q", got)
	}
	if got := stripLabel("lib", "app :: x"); got != "app :: x" {
		t.Errorf("stripLabel other subject %q", got)
	}
}

func TestDiagnostics(t *testing.T) {
	warn := protocol.Diagnostic{
		Severity: protocol.SeverityWarning, Message: "[deprecation] Thread.stop() has been deprecated", Code: "compile",
		Location: &protocol.Location{File: "lib/src/Util.x", Line: 12, Col: 9},
		Snippet:  &protocol.Snippet{Start: 11, Lines: []string{"  // stop it", "    t.stop();", "  }"}},
	}
	got := RenderDiagnostic(Plain, "lib", "compile", warn)
	want := []string{
		"lib/src/Util.x:12:9: warning: [deprecation] Thread.stop() has been deprecated",
		"    t.stop();",
		"        ^",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("plain located\n got %q\nwant %q", got, want)
	}
	unlocated := protocol.Diagnostic{Severity: protocol.SeverityError, Message: "error: no such toolchain\n  wanted 25\n", Code: "toolchain"}
	got = RenderDiagnostic(Plain, "app", "ensure-toolchain", unlocated)
	if strings.Join(got, "\n") != "error: Ensure Toolchain in app: no such toolchain\n    wanted 25" {
		t.Errorf("plain unlocated %q", got)
	}
	a := RenderDiagnostic(ansi, "lib", "compile", warn)
	if !strings.Contains(term.StripANSI(a[0]), " Compile  Warning in lib") || !strings.Contains(term.StripANSI(a[len(a)-1]), footer) {
		t.Errorf("ansi report %q", a)
	}
	if !strings.Contains(term.StripANSI(RenderDiagnostic(nerd, "lib", "compile", warn)[0]), PillLeftNerd+"Compile"+PillRightNerd) {
		t.Error("the pill axis paints half circles")
	}
	if DiagTitle("", "test-failure") != "Test Failure" || DiagTitle("", "core:unclaimed") != "Unclaimed" || DiagTitle("parse-build@ab12", "") != "Parse-build@ab12" && DiagTitle("parse-build", "") != "Parse Build" {
		t.Error("DiagTitle")
	}
	fails := []protocol.Diagnostic{{
		Severity: protocol.SeverityError, Message: "expected 4 but was 5", Code: "test-failure",
		Test:      &protocol.TestID{Container: []string{"app.MainTest"}, Case: "fails()"},
		Exception: "org.opentest4j.AssertionFailedError",
		Location:  &protocol.Location{File: "app/src/test/MainTest.x", Line: 20},
	}}
	block := RenderTestFailures(Plain, "app", fails)
	wantBlock := []string{
		"Test Failure in app > 1 test failed",
		" |",
		" | FAILED MainTest.fails()",
		" |",
		" | expected 4 but was 5",
		" |",
		" |     app/src/test/MainTest.x:20",
		" |     AssertionFailedError thrown at line 20",
		" +--",
	}
	if strings.Join(block, "\n") != strings.Join(wantBlock, "\n") {
		t.Errorf("test failure block\n got %q\nwant %q", block, wantBlock)
	}
}

func TestDetailRowAndEnvAnswer(t *testing.T) {
	if got := DetailRow(Plain, "Version", "1.2.3"); got != " Version....: 1.2.3" {
		t.Errorf("%q", got)
	}
	if got := DetailRow(Plain, "Uptime", ""); got != " Uptime.....: --" {
		t.Errorf("%q", got)
	}
	env := []string{"HOME=/h", "DB_URL=jdbc:h2:mem:t", "Path=C:\\bin", "EMPTY="}
	r := EnvAnswer(protocol.EnvAskParams{Names: []string{"DB_URL", "NOPE", "EMPTY"}}, env, false)
	if len(r.Vars) != 2 || r.Vars["DB_URL"] != "jdbc:h2:mem:t" || r.Vars["EMPTY"] != "" {
		t.Errorf("names %+v", r)
	}
	if r := EnvAnswer(protocol.EnvAskParams{Names: []string{"PATH"}}, env, true); r.Vars["PATH"] != "C:\\bin" {
		t.Errorf("windows case %+v", r)
	}
	if r := EnvAnswer(protocol.EnvAskParams{Names: []string{"PATH"}}, env, false); r.Vars != nil {
		t.Errorf("posix is case-sensitive %+v", r)
	}
	if r := EnvAnswer(protocol.EnvAskParams{What: "names"}, env, false); strings.Join(r.Names, ",") != "DB_URL,EMPTY,HOME,Path" || r.Vars != nil {
		t.Errorf("what=names %+v", r)
	}
	if r := EnvAnswer(protocol.EnvAskParams{What: "all"}, env, false); len(r.Vars) != 4 {
		t.Errorf("what=all %+v", r)
	}
}

func TestConsoleEnvelope(t *testing.T) {
	var out, errb strings.Builder
	c := NewConsole(&out, &errb, Plain, Plain)
	c.Out("● Status", "ok")
	c.Err("‼ warned")
	c.Close()
	if out.String() != "\n* Status\nok\n" || errb.String() != "! warned\n\n" {
		t.Errorf("out %q err %q", out.String(), errb.String())
	}
	var o2 strings.Builder
	c2 := NewConsole(&o2, &errb, Plain, Plain)
	c2.Close()
	if o2.String() != "" {
		t.Errorf("an empty command prints no envelope: %q", o2.String())
	}
	var o3 strings.Builder
	c3 := NewConsole(&o3, &errb, Plain, Plain)
	c3.Script()
	c3.Out("•raw")
	c3.Close()
	if o3.String() != "•raw\n" {
		t.Errorf("script mode %q", o3.String())
	}
	var o4, e4 strings.Builder
	c4 := NewConsole(&o4, &e4, Plain, Plain)
	c4.Bare()
	c4.Out("● Status")
	c4.Err("‼ warned")
	c4.Close()
	if o4.String() != "* Status\n" || e4.String() != "! warned\n" {
		t.Errorf("bare: out %q err %q", o4.String(), e4.String())
	}
}

func TestTerminalStatus(t *testing.T) {
	s := NewTerminalStatus(StatusOSC94)
	if got := s.Exit(0); got != "" {
		t.Errorf("nothing before a report: %q", got)
	}
	if got := s.Working(40); got != term.TaskbarProgress(40) {
		t.Errorf("%q", got)
	}
	if got := s.Working(40); got != "" {
		t.Errorf("a repeat is not sent: %q", got)
	}
	if got := s.Exit(ExitInterrupted); got != term.OSC94(term.Idle()) {
		t.Errorf("interrupt leaves idle: %q", got)
	}
	s7 := NewTerminalStatus(StatusOSC7501)
	if got := s7.Working(-1); !strings.HasPrefix(got, term.OSC+"7501;state=working") {
		t.Errorf("%q", got)
	}
	var none *TerminalStatus
	if none.Working(3) != "" {
		t.Error("nil reporter")
	}
	if DetectStatusProtocol(false, true, nil) != StatusNone || DetectStatusProtocol(true, false, nil) != StatusOSC94 {
		t.Error("detect without a probe")
	}
	mem := term.NewMemory(nil)
	mem.FeedAfter(5*time.Millisecond, []byte("\x1b]7501;?state=idle\x1b\\\x1b[?62;c"))
	if got := DetectStatusProtocol(true, true, mem); got != StatusOSC7501 {
		t.Errorf("probe answered: %v", got)
	}
	if !strings.Contains(string(mem.Written()), term.StatusQuery+term.DeviceAttributes) {
		t.Errorf("probe wrote %q", mem.Written())
	}
	mem2 := term.NewMemory(nil)
	mem2.FeedAfter(5*time.Millisecond, []byte("\x1b[?62;c"))
	if got := DetectStatusProtocol(true, true, mem2); got != StatusOSC94 {
		t.Errorf("probe unanswered: %v", got)
	}
}

// screen feeds s to a vtscreen and returns the rows it shows.
func screen(t *testing.T, rows, cols int, s string) *vtscreen.Screen {
	t.Helper()
	sc := vtscreen.New(rows, cols)
	if _, err := sc.WriteString(s); err != nil {
		t.Fatalf("vtscreen: %v in %q", err, s)
	}
	return sc
}

func TestThemeForCaps(t *testing.T) {
	if ThemeFor(output.Caps{}, output.NerdAll) != Plain {
		t.Error("no ANSI is plain whatever the font")
	}
	got := ThemeFor(output.Caps{ANSI: true, Color: true, Links: true}, output.WedgeOnly)
	if !got.ANSI || !got.Color || !got.Wedge || got.Pill || !got.Links {
		t.Errorf("%+v", got)
	}
}

// A failed member shows the raw output of its failed tool steps only: a build that keeps going
// past one member's failed tool prints no other member's, nor a failed test run's, output.
func TestToolEvidence(t *testing.T) {
	plan := &protocol.Plan{Members: []protocol.PlanMember{
		{Member: "server", Steps: []protocol.PlanStep{{Step: "build", Kind: "x:build", Stage: "compile"}, {Step: "test", Kind: "x:test", Stage: "test"}}},
		{Member: "web", Steps: []protocol.PlanStep{{Step: "check", Kind: "y:check", Stage: "compile"}, {Step: "test", Kind: "y:test", Stage: "test"}}},
		{Member: "cli", Steps: []protocol.PlanStep{{Step: "test", Kind: "x:test", Stage: "test"}}},
	}}
	ref := func(m, s string) protocol.StepRef { return protocol.StepRef{Member: m, Step: s} }
	r := NewRun("Build", time.Now)
	for _, e := range []protocol.JobEvent{plan,
		&protocol.Output{Member: "server", Step: "build", Line: "build: cannot link"},
		&protocol.Output{Member: "server", Line: "server: no step"},
		&protocol.StepFinished{StepRef: ref("server", "build"), Status: "failed"},
		&protocol.Output{Member: "web", Step: "check", Line: "check: clean"},
		&protocol.Output{Member: "web", Step: "test", Line: "test: 2 failed"},
		&protocol.StepFinished{StepRef: ref("web", "check"), Status: "succeeded"},
		&protocol.StepFinished{StepRef: ref("web", "test"), Status: "failed"},
		&protocol.Output{Member: "cli", Step: "test", Line: "cli test: 1 failed"},
		&protocol.StepFinished{StepRef: ref("cli", "test"), Status: "failed"},
	} {
		r.Apply(e)
	}
	cases := []struct {
		member string
		want   []string
	}{
		{"server", []string{"server: no step", "build: cannot link"}},
		{"web", nil},
		{"cli", nil},
	}
	for _, c := range cases {
		if got := r.toolEvidence(c.member); !slices.Equal(got, c.want) {
			t.Errorf("%s: evidence %q, want %q", c.member, got, c.want)
		}
	}
}
