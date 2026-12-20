package output

import (
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"
)

func env(kv ...string) Env {
	m := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return MapEnv(m)
}

func ptr[T any](v T) *T { return &v }

func TestAgentRequested(t *testing.T) {
	cases := []struct {
		name      string
		explicit  bool
		env       Env
		tty, json bool
		want      bool
	}{
		{"a pipe without an agent variable stays human", false, env(), false, false, false},
		{"a terminal with a spawn variable stays human", false, env("GROK_AGENT", "1"), true, false, false},
		{"CLAUDECODE on a pipe", false, env("CLAUDECODE", "1"), false, false, true},
		{"AI_AGENT on a pipe", false, env("AI_AGENT", "1"), false, false, true},
		{"CURSOR_AGENT on a pipe", false, env("CURSOR_AGENT", "1"), false, false, true},
		{"CODEX_THREAD_ID on a pipe", false, env("CODEX_THREAD_ID", "abc"), false, false, true},
		{"CODEX_SANDBOX on a pipe", false, env("CODEX_SANDBOX", "seatbelt"), false, false, true},
		{"GEMINI_CLI on a pipe", false, env("GEMINI_CLI", "1"), false, false, true},
		{"a blank mark is no mark", false, env("CLAUDECODE", "  "), false, false, false},
		{"the flag forces it", true, env(), true, false, true},
		{"JK_AGENT=1 forces it", false, env("JK_AGENT", "1"), true, false, true},
		{"JK_AGENT=0 turns auto off", false, env("JK_AGENT", "0", "GROK_AGENT", "1"), false, false, false},
		{"JK_AGENT unrecognised falls through", false, env("JK_AGENT", "maybe", "GROK_AGENT", "1"), false, false, true},
		{"json stdout is not auto-selected", false, env("GROK_AGENT", "1"), false, true, false},
		{"json stdout with the flag", true, env("GROK_AGENT", "1"), false, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := AgentRequested(tc.explicit, tc.env, tc.tty, tc.json); got != tc.want {
				t.Fatalf("got %v", got)
			}
		})
	}
}

func TestMachineRequested(t *testing.T) {
	cases := []struct {
		flag string
		env  Env
		want bool
	}{
		{"json", env(), false}, // no one-document format: the args layer refuses it
		{" JSONL ", env(), true},
		{"text", env("JK_OUTPUT", "jsonl"), false},
		{"", env("JK_OUTPUT", "json"), false},
		{"  ", env("JK_OUTPUT", "JsonL"), true},
		{"", env("JK_OUTPUT", "xml"), false},
		{"", env(), false},
	}
	for _, tc := range cases {
		if got := MachineRequested(tc.flag, tc.env); got != tc.want {
			t.Errorf("MachineRequested(%q) = %v", tc.flag, got)
		}
	}
}

// TestDecideStreams is the StreamCaps rule table: each stream on its own device, the force
// switches, --no-ansi over everything, TERM=dumb and CI.
func TestDecideStreams(t *testing.T) {
	type want struct{ ansi, color, live, links bool }
	cases := []struct {
		name     string
		in       Inputs
		out, err want
	}{
		{"both terminals", Inputs{Term: Fixed{Out: true, Err: true}},
			want{true, true, true, true}, want{true, true, true, true}},
		{"stdout terminal, stderr redirected", Inputs{Term: Fixed{Out: true}},
			want{true, true, true, true}, want{}},
		{"stdout redirected, stderr terminal", Inputs{Term: Fixed{Err: true}},
			want{}, want{true, true, true, true}},
		{"both redirected", Inputs{Term: Fixed{}}, want{}, want{}},
		{"force-ansi keeps colour on a redirect, never a live region", Inputs{Files: Layer{ForceAnsi: ptr(true)}},
			want{true, true, false, true}, want{true, true, false, true}},
		{"JK_FORCE_ANSI", Inputs{Env: env("JK_FORCE_ANSI", "1")},
			want{true, true, false, true}, want{true, true, false, true}},
		{"--color always forces", Inputs{Flags: Flags{Color: "always"}},
			want{true, true, false, true}, want{true, true, false, true}},
		{"--no-ansi beats a terminal and a force switch", Inputs{Term: Fixed{Out: true, Err: true}, Flags: Flags{NoAnsi: true}, Files: Layer{ForceAnsi: ptr(true)}},
			want{}, want{}},
		{"JK_NO_ANSI", Inputs{Term: Fixed{Out: true, Err: true}, Env: env("JK_NO_ANSI", "true")}, want{}, want{}},
		{"config no-ansi", Inputs{Term: Fixed{Out: true, Err: true}, Files: Layer{NoAnsi: ptr(true)}}, want{}, want{}},
		{"JK_NO_ANSI=0 outranks config no-ansi", Inputs{Term: Fixed{Out: true}, Env: env("JK_NO_ANSI", "0"), Files: Layer{NoAnsi: ptr(true)}},
			want{true, true, true, true}, want{}},
		{"agent implies no-ansi", Inputs{Term: Fixed{Out: true, Err: true}, Flags: Flags{Agent: true}}, want{}, want{}},
		{"TERM=dumb", Inputs{Term: Fixed{Out: true, Err: true}, Env: env("TERM", "dumb")}, want{}, want{}},
		{"CI=true", Inputs{Term: Fixed{Out: true, Err: true}, Env: env("CI", "true")}, want{}, want{}},
		{"CI=false is not CI", Inputs{Term: Fixed{Out: true}, Env: env("CI", "false")},
			want{true, true, true, true}, want{}},
		{"CI=no is not CI", Inputs{Term: Fixed{Out: true}, Env: env("CI", "no")},
			want{true, true, true, true}, want{}},
		{"CI=whatever is CI", Inputs{Term: Fixed{Out: true, Err: true}, Env: env("CI", "whatever")}, want{}, want{}},
		{"a CI's own variable alone changes nothing at a terminal", Inputs{Term: Fixed{Out: true}, Env: env("JENKINS_URL", "http://ci/")},
			want{true, true, true, true}, want{}},
		{"BUILD_NUMBER is not CI", Inputs{Term: Fixed{Out: true}, Env: env("BUILD_NUMBER", "17")},
			want{true, true, true, true}, want{}},
		{"force outranks CI, still no live region", Inputs{Term: Fixed{Out: true}, Env: env("CI", "1", "JK_FORCE_ANSI", "yes")},
			want{true, true, false, true}, want{true, true, false, true}},
		{"JK_NONINTERACTIVE stops the live region only", Inputs{Term: Fixed{Out: true}, Env: env("JK_NONINTERACTIVE", "x")},
			want{true, true, false, true}, want{}},
		{"NO_COLOR keeps chrome, drops colour", Inputs{Term: Fixed{Out: true}, Env: env("NO_COLOR", "1")},
			want{true, false, true, true}, want{}},
		{"empty NO_COLOR is unset", Inputs{Term: Fixed{Out: true}, Env: env("NO_COLOR", "")},
			want{true, true, true, true}, want{}},
		{"JK_COLOR outranks NO_COLOR", Inputs{Term: Fixed{Out: true}, Env: env("NO_COLOR", "1", "JK_COLOR", "auto")},
			want{true, false, true, true}, want{}},
		{"JK_COLOR=always outranks NO_COLOR and forces", Inputs{Env: env("NO_COLOR", "1", "JK_COLOR", "always")},
			want{true, true, false, true}, want{true, true, false, true}},
		{"--color never", Inputs{Term: Fixed{Out: true}, Flags: Flags{Color: "never"}},
			want{true, false, true, true}, want{}},
		{"--color auto over JK_COLOR=never", Inputs{Term: Fixed{Out: true}, Flags: Flags{Color: "auto"}, Env: env("JK_COLOR", "never")},
			want{true, true, true, true}, want{}},
		{"config color never under the flag", Inputs{Term: Fixed{Out: true}, Files: Layer{Color: ptr(ColorNever)}},
			want{true, false, true, true}, want{}},
		{"--no-osc drops links", Inputs{Term: Fixed{Out: true}, Flags: Flags{NoOsc: true}},
			want{true, true, true, false}, want{}},
		{"JK_NO_OSC", Inputs{Term: Fixed{Out: true}, Env: env("JK_NO_OSC", "on")},
			want{true, true, true, false}, want{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := Decide(tc.in)
			for _, s := range []struct {
				name string
				got  Caps
				want want
			}{{"stdout", d.Out, tc.out}, {"stderr", d.Err, tc.err}} {
				g := want{s.got.ANSI, s.got.Color, s.got.Live, s.got.Links}
				if g != s.want {
					t.Errorf("%s: got %+v, want %+v", s.name, g, s.want)
				}
				wantMode := Plain
				if s.want.ansi {
					wantMode = Interactive
				}
				if s.got.Mode != wantMode {
					t.Errorf("%s: mode %v", s.name, s.got.Mode)
				}
			}
		})
	}
}

func TestDecideModes(t *testing.T) {
	cases := []struct {
		name          string
		in            Inputs
		agent         bool
		machine       bool
		out, err      Mode
		noProgress    bool
		noOsc, noAnsi bool
	}{
		{"interactive terminal", Inputs{Term: Fixed{Out: true, Err: true}}, false, false, Interactive, Interactive, false, false, false},
		{"machine on a JSONL command", Inputs{Term: Fixed{Out: true, Err: true}, Flags: Flags{Output: "jsonl"}, MachineOutput: true},
			false, true, Machine, Interactive, false, false, false},
		{"JK_OUTPUT is a preference a text command ignores", Inputs{Term: Fixed{Out: true, Err: true}, Env: env("JK_OUTPUT", "jsonl")},
			false, false, Interactive, Interactive, false, false, false},
		{"machine keeps a spawned pipe out of agent mode", Inputs{Env: env("CLAUDECODE", "1"), Flags: Flags{Output: "jsonl"}, MachineOutput: true},
			false, true, Machine, Plain, false, false, false},
		{"spawned pipe is agent: no ansi, osc or progress", Inputs{Term: Fixed{Err: true}, Env: env("CLAUDECODE", "1")},
			true, false, Plain, Plain, true, true, true},
		{"--no-progress", Inputs{Flags: Flags{NoProgress: true}}, false, false, Plain, Plain, true, false, false},
		{"JK_NO_PROGRESS", Inputs{Env: env("JK_NO_PROGRESS", "1")}, false, false, Plain, Plain, true, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := Decide(tc.in)
			if d.Agent != tc.agent || d.Machine != tc.machine || d.Out.Mode != tc.out || d.Err.Mode != tc.err ||
				d.NoProgress != tc.noProgress || d.NoOsc != tc.noOsc || d.NoAnsi != tc.noAnsi {
				t.Fatalf("got %+v", d)
			}
			if d.Machine && (d.Out.ANSI || d.Out.Live || d.Out.Color || d.Out.Links) {
				t.Fatalf("machine stdout carries chrome: %+v", d.Out)
			}
		})
	}
}

func TestGlyphModes(t *testing.T) {
	all := func() NerdCaps { return NerdAll }
	wedge := func() NerdCaps { return WedgeOnly }
	cases := []struct {
		name     string
		in       Inputs
		nerd     NerdCaps
		out, err GlyphMode
	}{
		{"plain when the stream is not a terminal", Inputs{Env: env("JK_NERD_FONT", "true")}, NerdAll, GlyphPlain, GlyphPlain},
		{"--no-ansi: no nerd caps at all", Inputs{Term: Fixed{Out: true}, Flags: Flags{NoAnsi: true}, Env: env("JK_NERD_FONT", "true")}, NerdNone, GlyphPlain, GlyphPlain},
		{"auto without a detector is ansi", Inputs{Term: Fixed{Out: true}}, NerdNone, GlyphANSI, GlyphPlain},
		{"auto detects", Inputs{Term: Fixed{Out: true, Err: true}, DetectNerd: all}, NerdAll, GlyphNerd, GlyphNerd},
		{"JK_NERD_FONT=false beats detection", Inputs{Term: Fixed{Out: true}, Env: env("JK_NERD_FONT", "false"), DetectNerd: all}, NerdNone, GlyphANSI, GlyphPlain},
		{"JK_NERD_FONT=wedge", Inputs{Term: Fixed{Out: true}, Env: env("JK_NERD_FONT", "wedge")}, WedgeOnly, GlyphNerd, GlyphPlain},
		{"JK_NERD_FONT=pill", Inputs{Term: Fixed{Out: true}, Env: env("JK_NERD_FONT", "PILL")}, PillOnly, GlyphNerd, GlyphPlain},
		{"JK_NERD_FONT=auto detects", Inputs{Term: Fixed{Out: true}, Env: env("JK_NERD_FONT", "auto"), NerdFont: "false", DetectNerd: wedge}, WedgeOnly, GlyphNerd, GlyphPlain},
		{"NERD_FONT boolean", Inputs{Term: Fixed{Out: true}, Env: env("NERD_FONT", "1")}, NerdAll, GlyphNerd, GlyphPlain},
		{"NERD_FONT mode word ignored, config used", Inputs{Term: Fixed{Out: true}, Env: env("NERD_FONT", "wedge"), NerdFont: `"pill"`}, PillOnly, GlyphNerd, GlyphPlain},
		{"JK_NERD_FONT beats NERD_FONT", Inputs{Term: Fixed{Out: true}, Env: env("JK_NERD_FONT", "off", "NERD_FONT", "1")}, NerdNone, GlyphANSI, GlyphPlain},
		{"config nerd-font", Inputs{Term: Fixed{Out: true}, NerdFont: "true"}, NerdAll, GlyphNerd, GlyphPlain},
		{"NO_COLOR turns nerd caps off", Inputs{Term: Fixed{Out: true}, Env: env("NO_COLOR", "1", "JK_NERD_FONT", "true")}, NerdNone, GlyphANSI, GlyphPlain},
		{"CI turns nerd caps off", Inputs{Term: Fixed{Out: true}, Env: env("CI", "1", "JK_NERD_FONT", "true")}, NerdNone, GlyphPlain, GlyphPlain},
		{"force outranks CI for nerd caps", Inputs{Term: Fixed{Out: true}, Env: env("CI", "1", "JK_FORCE_ANSI", "1", "JK_NERD_FONT", "true")}, NerdAll, GlyphNerd, GlyphNerd},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := Decide(tc.in)
			if d.Nerd != tc.nerd || d.Out.Glyphs != tc.out || d.Err.Glyphs != tc.err {
				t.Fatalf("nerd %+v out %v err %v", d.Nerd, d.Out.Glyphs, d.Err.Glyphs)
			}
		})
	}
}

func TestParseNerdMode(t *testing.T) {
	cases := []struct {
		raw  string
		mode NerdMode
		ok   bool
	}{
		{"auto", NerdAuto, true}, {" Wedge ", NerdWedge, true}, {`"pill"`, NerdPill, true}, {"'auto'", NerdAuto, true},
		{"on", NerdOn, true}, {"0", NerdOff, true}, {"", NerdAuto, false}, {"bogus", NerdAuto, false},
	}
	for _, tc := range cases {
		if m, ok := ParseNerdMode(tc.raw); m != tc.mode || ok != tc.ok {
			t.Errorf("ParseNerdMode(%q) = %v %v", tc.raw, m, ok)
		}
	}
}

func TestLayerAndFlags(t *testing.T) {
	low := Layer{NoAnsi: ptr(true), Color: ptr(ColorNever), NoOsc: ptr(true)}
	high := Layer{NoAnsi: ptr(false)}
	got := high.Over(low)
	if *got.NoAnsi || *got.Color != ColorNever || !*got.NoOsc || got.ForceAnsi != nil {
		t.Fatalf("over: %+v", got)
	}
	if l := CLILayer(Flags{}, false); l.NoAnsi != nil || l.Color != nil {
		t.Fatalf("an unset switch is unset, never false: %+v", l)
	}
	if l := CLILayer(Flags{Color: "bogus"}, true); l.Color != nil || !*l.NoAnsi || !*l.NoOsc || !*l.NoProgress {
		t.Fatalf("agent layer: %+v", l)
	}
	set := map[string]bool{"no-ansi": true, "agent": true}
	vals := map[string]string{"color": "never", "output": "jsonl"}
	f := FlagsOf(func(k string) bool { return set[k] }, func(k string) (string, bool) { v, ok := vals[k]; return v, ok })
	if f != (Flags{NoAnsi: true, Agent: true, Color: "never", Output: "jsonl"}) {
		t.Fatalf("FlagsOf: %+v", f)
	}
}

func TestWidthAndSystem(t *testing.T) {
	if d := Decide(Inputs{Term: Fixed{Out: true, Columns: 132}}); d.Out.Width != 132 || d.Err.Width != 132 {
		t.Fatalf("width %+v", d.Out)
	}
	if d := Decide(Inputs{}); d.Out.Width != DefaultWidth {
		t.Fatalf("default width %d", d.Out.Width)
	}
	// Under go test stdout is not a terminal; the answer must at least be stable.
	s := System()
	if s.IsTerminal(Stdout) != s.IsTerminal(Stdout) {
		t.Fatal("unstable")
	}
	_ = s.Width(Stderr)
}

func TestPrinter(t *testing.T) {
	var b bytes.Buffer
	at := time.UnixMilli(1721664000123)
	p := NewPrinterClock(&b, func() time.Time { return at })
	if err := p.Emit("node-list", F("version", "24.21.0"), F("current", true), F("home", "a<b&c"), F("n", nil)); err != nil {
		t.Fatal(err)
	}
	type row struct {
		Zeta  string `json:"zeta"`
		Alpha int    `json:"alpha"`
		Skip  string `json:"skip,omitempty"`
	}
	if err := p.EmitObject("doctor", row{Zeta: "z", Alpha: 1}); err != nil {
		t.Fatal(err)
	}
	if err := p.EmitObject("empty", struct{}{}); err != nil {
		t.Fatal(err)
	}
	want := `{"schema":1,"ts":1721664000123,"type":"node-list","version":"24.21.0","current":true,"home":"a<b&c","n":null}` + "\n" +
		`{"schema":1,"ts":1721664000123,"type":"doctor","zeta":"z","alpha":1}` + "\n" +
		`{"schema":1,"ts":1721664000123,"type":"empty"}` + "\n"
	if b.String() != want {
		t.Fatalf("got\n%s", b.String())
	}
	if err := p.Emit("x", F("type", "y")); err == nil {
		t.Fatal("reserved key accepted")
	}
	if err := p.EmitObject("x", map[string]int{"ts": 1}); err == nil {
		t.Fatal("reserved key in object accepted")
	}
	if err := p.EmitObject("x", []int{1}); err == nil {
		t.Fatal("non-object accepted")
	}
}

func TestPrinterConcurrentLinesStayWhole(t *testing.T) {
	var b bytes.Buffer
	p := NewPrinter(&b)
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				_ = p.Emit("tick", F("worker", i), F("pad", strings.Repeat("x", 100)))
			}
		}()
	}
	wg.Wait()
	lines := strings.Split(strings.TrimSuffix(b.String(), "\n"), "\n")
	if len(lines) != 32*50 {
		t.Fatalf("%d lines", len(lines))
	}
	for _, l := range lines {
		if !strings.HasPrefix(l, `{"schema":1,"ts":`) || !strings.HasSuffix(l, `}`) {
			t.Fatalf("torn line %q", l)
		}
	}
}
