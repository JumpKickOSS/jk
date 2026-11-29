package output

import "strings"

// ColorChoice is the --color choice.
type ColorChoice int

// Colour choices; ColorAuto is the default.
const (
	ColorAuto ColorChoice = iota
	ColorAlways
	ColorNever
)

// ParseColor reads auto, always or never, any case; ok is false otherwise.
func ParseColor(s string) (ColorChoice, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "auto":
		return ColorAuto, true
	case "always":
		return ColorAlways, true
	case "never":
		return ColorNever, true
	}
	return ColorAuto, false
}

// Layer is one configuration layer of the output settings; nil means the layer leaves the
// setting to the layers below it.
type Layer struct {
	Color      *ColorChoice
	NoAnsi     *bool
	ForceAnsi  *bool
	NoOsc      *bool
	NoProgress *bool
}

// Over is l laid over lower: each setting l has wins.
func (l Layer) Over(lower Layer) Layer {
	pick := func(a, b *bool) *bool {
		if a != nil {
			return a
		}
		return b
	}
	out := Layer{
		NoAnsi: pick(l.NoAnsi, lower.NoAnsi), ForceAnsi: pick(l.ForceAnsi, lower.ForceAnsi),
		NoOsc: pick(l.NoOsc, lower.NoOsc), NoProgress: pick(l.NoProgress, lower.NoProgress),
		Color: l.Color,
	}
	if out.Color == nil {
		out.Color = lower.Color
	}
	return out
}

// EnvLayer is the environment's layer: JK_COLOR (else a non-empty NO_COLOR means never),
// JK_NO_ANSI, JK_FORCE_ANSI, JK_NO_OSC and JK_NO_PROGRESS as booleans; an unrecognised value
// leaves the setting unset.
func EnvLayer(env Env) Layer {
	var l Layer
	if c, ok := ParseColor(env.get("JK_COLOR")); ok {
		l.Color = &c
	} else if env.get("NO_COLOR") != "" {
		never := ColorNever
		l.Color = &never
	}
	b := func(key string) *bool {
		if v, ok := env.boolean(key); ok {
			return &v
		}
		return nil
	}
	l.NoAnsi, l.ForceAnsi, l.NoOsc, l.NoProgress = b("JK_NO_ANSI"), b("JK_FORCE_ANSI"), b("JK_NO_OSC"), b("JK_NO_PROGRESS")
	return l
}

// Flags are what the parsed command line said about output.
type Flags struct {
	NoAnsi, Agent, NoOsc, NoProgress bool
	// Color is the --color value and Output the -O value, "" when not given.
	Color, Output string
}

// FlagsOf reads Flags from a parse through its accessors (args.Invocation's IsSet and Value),
// using jk's global option names.
func FlagsOf(isSet func(string) bool, value func(string) (string, bool)) Flags {
	color, _ := value("color")
	out, _ := value("output")
	return Flags{
		NoAnsi: isSet("no-ansi"), Agent: isSet("agent"), NoOsc: isSet("no-osc"), NoProgress: isSet("no-progress"),
		Color: color, Output: out,
	}
}

// Inputs is everything the decision reads.
type Inputs struct {
	Env  Env
	Term Terminal
	// Files is the config-file layers already merged (project over user), below the environment.
	Files Layer
	// NerdFont is the config file's nerd-font value as written, "" when absent.
	NerdFont string
	Flags    Flags
	// MachineOutput reports whether the command prints JSON lines; a -O jsonl the command does not
	// print leaves stdout human.
	MachineOutput bool
	// DetectNerd answers nerd-font auto; nil means no private-use glyphs.
	DetectNerd func() NerdCaps
}

// Mode is a stream's output mode.
type Mode int

// The three modes.
const (
	Plain Mode = iota
	Interactive
	Machine
)

func (m Mode) String() string {
	switch m {
	case Interactive:
		return "interactive"
	case Machine:
		return "machine"
	}
	return "plain"
}

// DefaultWidth is the width assumed when the device does not say.
const DefaultWidth = 80

// Caps is what one stream may carry.
type Caps struct {
	Mode Mode
	// Terminal is the device fact.
	Terminal bool
	// ANSI allows colour attributes, glyph chrome and hyperlinks.
	ANSI bool
	// Color allows foreground colour.
	Color bool
	// Live allows a live region and terminal-only OSC (progress, title, notification).
	Live bool
	// Links allows OSC 8 hyperlinks.
	Links  bool
	Glyphs GlyphMode
	Width  int
}

// Decision is the output decision for one invocation.
type Decision struct {
	Agent bool
	// MachineRequested is -O jsonl or JK_OUTPUT=jsonl, whatever the command prints.
	MachineRequested bool
	// Machine is stdout carrying JSON lines for this command.
	Machine    bool
	NoAnsi     bool
	NoOsc      bool
	NoProgress bool
	Color      ColorChoice
	Nerd       NerdCaps
	Out, Err   Caps
}

// Stream is s's caps.
func (d Decision) Stream(s Stream) Caps {
	if s == Stderr {
		return d.Err
	}
	return d.Out
}

// CLILayer is the command line as the top configuration layer. A switch given means true; one
// not given means unset, never false, so it does not outrank the layers below. Agent mode means no
// ANSI, no OSC and no progress.
func CLILayer(f Flags, agent bool) Layer {
	set := func(b bool) *bool {
		if b {
			t := true
			return &t
		}
		return nil
	}
	l := Layer{NoAnsi: set(f.NoAnsi || agent), NoOsc: set(f.NoOsc || agent), NoProgress: set(f.NoProgress || agent)}
	if c, ok := ParseColor(f.Color); ok {
		l.Color = &c
	}
	return l
}

func on(b *bool) bool { return b != nil && *b }

// Decide applies the rules in order (see the package comment).
func Decide(in Inputs) Decision {
	env, t := in.Env, in.Term
	if t == nil {
		t = Fixed{}
	}
	var d Decision
	d.MachineRequested = MachineRequested(in.Flags.Output, env)
	d.Agent = AgentRequested(in.Flags.Agent, env, t.IsTerminal(Stdout), d.MachineRequested)
	cfg := CLILayer(in.Flags, d.Agent).Over(EnvLayer(env)).Over(in.Files)
	d.NoAnsi, d.NoOsc, d.NoProgress = on(cfg.NoAnsi), on(cfg.NoOsc), on(cfg.NoProgress)
	if cfg.Color != nil {
		d.Color = *cfg.Color
	}
	forced := on(cfg.ForceAnsi) || d.Color == ColorAlways
	suppressed := env.get("TERM") == "dumb" || IsCI(env)
	colorChoice := func() bool {
		switch d.Color {
		case ColorAlways:
			return true
		case ColorNever:
			return false
		}
		return env.get("NO_COLOR") == ""
	}
	// Nerd glyphs need colour to be allowed at all: suppression and the colour choice, judged
	// without the device (that is the per-stream question).
	colorEnabled := !d.NoAnsi && (on(cfg.ForceAnsi) || !suppressed) && colorChoice()
	if colorEnabled {
		d.Nerd = nerdCaps(env, in.NerdFont, in.DetectNerd)
	}
	nonInteractive := ForcedNonInteractive(env)
	caps := func(s Stream) Caps {
		c := Caps{Terminal: t.IsTerminal(s), Width: t.Width(s)}
		if c.Width <= 0 {
			c.Width = DefaultWidth
		}
		switch {
		case d.NoAnsi:
			c.ANSI = false
		case forced:
			c.ANSI = true
		case suppressed:
			c.ANSI = false
		default:
			c.ANSI = c.Terminal
		}
		c.Color = c.ANSI && colorChoice()
		c.Live = c.ANSI && c.Terminal && !nonInteractive
		c.Links = c.ANSI && !d.NoOsc
		c.Glyphs = glyphs(c.ANSI, d.Nerd)
		if c.ANSI {
			c.Mode = Interactive
		}
		return c
	}
	d.Out, d.Err = caps(Stdout), caps(Stderr)
	d.Machine = d.MachineRequested && in.MachineOutput
	if d.Machine {
		// Stdout carries JSON lines only: no escape, no chrome, no live region.
		d.Out = Caps{Mode: Machine, Terminal: d.Out.Terminal, Width: d.Out.Width, Glyphs: GlyphPlain}
	}
	return d
}

// nerdCaps resolves the declared mode (JK_NERD_FONT, else a boolean NERD_FONT, else the config's
// nerd-font, else auto) and detects auto.
func nerdCaps(env Env, file string, detect func() NerdCaps) NerdCaps {
	mode, ok := ParseNerdMode(env.get("JK_NERD_FONT"))
	if !ok {
		mode, ok = parseNerdBoolOnly(env.get("NERD_FONT"))
	}
	if !ok {
		mode, ok = ParseNerdMode(file)
	}
	if !ok || mode == NerdAuto {
		if detect == nil {
			return NerdNone
		}
		return detect()
	}
	return mode.Caps()
}
