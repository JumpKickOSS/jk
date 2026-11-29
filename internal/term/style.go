package term

import (
	"strconv"
	"strings"
)

// RGB is a 24-bit colour.
type RGB struct{ R, G, B uint8 }

// Attribute bits of a Style.
const (
	attrBold uint8 = 1 << iota
	attrDim
	attrItalic
	attrUnderline
	attrStrike
)

// Style is an immutable SGR style: attributes plus an optional truecolor foreground and
// background. It renders attribute-leading SGR (1, 2, 3, 4, 9, then 38;2;r;g;b, then 48;2;r;g;b)
// and never rewrites the text it wraps. The zero value is the empty style. Styles compare with ==.
type Style struct {
	attrs        uint8
	hasFg, hasBg bool
	fg, bg       RGB
}

// Plain is the empty style: rendering text in it returns the text unchanged.
var Plain Style

// Bold adds SGR 1.
func (s Style) Bold() Style { s.attrs |= attrBold; return s }

// Faint adds SGR 2.
func (s Style) Faint() Style { s.attrs |= attrDim; return s }

// Dim is Faint.
func (s Style) Dim() Style { return s.Faint() }

// Italic adds SGR 3.
func (s Style) Italic() Style { s.attrs |= attrItalic; return s }

// Underline adds SGR 4.
func (s Style) Underline() Style { s.attrs |= attrUnderline; return s }

// CrossedOut adds SGR 9.
func (s Style) CrossedOut() Style { s.attrs |= attrStrike; return s }

// Foreground sets the foreground colour.
func (s Style) Foreground(r, g, b uint8) Style {
	s.hasFg, s.fg = true, RGB{r, g, b}
	return s
}

// Background sets the background colour.
func (s Style) Background(r, g, b uint8) Style {
	s.hasBg, s.bg = true, RGB{r, g, b}
	return s
}

// IsBold reports SGR 1.
func (s Style) IsBold() bool { return s.attrs&attrBold != 0 }

// IsDim reports SGR 2.
func (s Style) IsDim() bool { return s.attrs&attrDim != 0 }

// IsItalic reports SGR 3.
func (s Style) IsItalic() bool { return s.attrs&attrItalic != 0 }

// IsUnderline reports SGR 4.
func (s Style) IsUnderline() bool { return s.attrs&attrUnderline != 0 }

// IsStrike reports SGR 9.
func (s Style) IsStrike() bool { return s.attrs&attrStrike != 0 }

// Fg returns the foreground colour, if set.
func (s Style) Fg() (RGB, bool) { return s.fg, s.hasFg }

// Bg returns the background colour, if set.
func (s Style) Bg() (RGB, bool) { return s.bg, s.hasBg }

// Merge returns s overlaid with over: a colour over sets wins, attribute flags combine.
func (s Style) Merge(over Style) Style {
	s.attrs |= over.attrs
	if over.hasFg {
		s.hasFg, s.fg = true, over.fg
	}
	if over.hasBg {
		s.hasBg, s.bg = true, over.bg
	}
	return s
}

// SGRBody is the SGR parameters with truecolor colours, no CSI wrapper; empty for the empty style.
func (s Style) SGRBody() string { return s.SGRBodyAt(DepthTrue) }

// SGRBodyAt is the SGR parameters with colours brought down to depth: nearest 256-colour index
// (38;5;n), nearest of the 16 ANSI colours (30–37, 90–97), or none.
func (s Style) SGRBodyAt(depth ColorDepth) string {
	var parts []string
	for i, code := range []string{"1", "2", "3", "4", "9"} {
		if s.attrs&(1<<i) != 0 {
			parts = append(parts, code)
		}
	}
	if s.hasFg {
		if c := colorParams(s.fg, depth, false); c != "" {
			parts = append(parts, c)
		}
	}
	if s.hasBg {
		if c := colorParams(s.bg, depth, true); c != "" {
			parts = append(parts, c)
		}
	}
	return strings.Join(parts, ";")
}

// Render is CSI body m, text, then Reset; text alone when the style is empty. Box drawing and
// every other glyph pass through untouched.
func (s Style) Render(text string) string { return s.RenderAt(text, DepthTrue) }

// RenderAt is Render with colours brought down to depth.
func (s Style) RenderAt(text string, depth ColorDepth) string {
	body := s.SGRBodyAt(depth)
	if body == "" {
		return text
	}
	return SGR(body) + text + Reset
}

func (s Style) String() string { return "Style[" + s.SGRBody() + "]" }

// dropsTo reports whether painting next over s needs a reset: next lacks something s sets.
func (s Style) dropsTo(next Style) bool {
	return s.attrs&^next.attrs != 0 || (s.hasFg && !next.hasFg) || (s.hasBg && !next.hasBg)
}

// RenderRuns paints glyphs[i] in styles[i] back to back: one SGR per change of style and one
// reset at the end, where a Render per cell pays an open and a reset for every glyph. SGR only
// adds, so a change that drops an attribute or a colour resets first.
func RenderRuns(glyphs []rune, styles []Style) string {
	var b strings.Builder
	b.Grow(len(glyphs) * 4)
	current := Plain
	for i, g := range glyphs {
		next := styles[i]
		if next != current {
			if current.dropsTo(next) {
				b.WriteString(Reset)
			}
			if body := next.SGRBody(); body != "" {
				b.WriteString(SGR(body))
			}
			current = next
		}
		b.WriteRune(g)
	}
	if current.SGRBody() != "" {
		b.WriteString(Reset)
	}
	return b.String()
}

// Span is text in one style.
type Span struct {
	Text  string
	Style Style
}

// Styled is a list of styled spans. Append returns a new value; the receiver is unchanged.
type Styled struct{ spans []Span }

// StyledOf is text in style.
func StyledOf(text string, style Style) Styled { return Styled{spans: []Span{{text, style}}} }

// Append returns s followed by text in style.
func (s Styled) Append(text string, style Style) Styled {
	return Styled{spans: append(s.Spans(), Span{text, style})}
}

// AppendStyled returns s followed by o.
func (s Styled) AppendStyled(o Styled) Styled { return Styled{spans: append(s.Spans(), o.spans...)} }

// Spans returns a copy of the spans.
func (s Styled) Spans() []Span { return append([]Span(nil), s.spans...) }

// ANSI concatenates each span's Render.
func (s Styled) ANSI() string {
	var b strings.Builder
	for _, sp := range s.spans {
		b.WriteString(sp.Style.Render(sp.Text))
	}
	return b.String()
}

// PlainText is the text without styles.
func (s Styled) PlainText() string {
	var b strings.Builder
	for _, sp := range s.spans {
		b.WriteString(sp.Text)
	}
	return b.String()
}

// Columns is the display width.
func (s Styled) Columns() int { return Columns(s.PlainText()) }

func (s Styled) String() string { return s.PlainText() }

// ColorDepth is how many colours a terminal can show.
type ColorDepth uint8

const (
	// DepthNone shows no colour; attributes still render.
	DepthNone ColorDepth = iota
	// Depth16 is the 8 ANSI colours and their bright forms.
	Depth16
	// Depth256 is the xterm 256-colour palette.
	Depth256
	// DepthTrue is 24-bit colour.
	DepthTrue
)

func (d ColorDepth) String() string {
	return [...]string{"none", "16", "256", "truecolor"}[d]
}

// DetectColorDepth reads the environment (through getenv) for the colours the terminal can
// show. It never queries the terminal. jk has always sent truecolor and relied on the
// terminal to degrade it, so a caller that wants the same bytes renders at DepthTrue regardless.
func DetectColorDepth(getenv func(string) string, windows bool) ColorDepth {
	term := strings.ToLower(getenv("TERM"))
	colorterm := strings.ToLower(getenv("COLORTERM"))
	switch {
	case term == "dumb":
		return DepthNone
	case colorterm == "truecolor" || colorterm == "24bit":
		return DepthTrue
	case strings.Contains(term, "truecolor") || strings.Contains(term, "24bit") || strings.HasSuffix(term, "-direct"):
		return DepthTrue
	case getenv("WT_SESSION") != "":
		return DepthTrue
	}
	switch getenv("TERM_PROGRAM") {
	case "iTerm.app", "WezTerm", "ghostty", "vscode", "Hyper", "Tabby", "rio", "WarpTerminal":
		return DepthTrue
	case "Apple_Terminal":
		return Depth256
	}
	switch {
	case getenv("KITTY_WINDOW_ID") != "" || getenv("GHOSTTY_RESOURCES_DIR") != "" || getenv("WEZTERM_PANE") != "":
		return DepthTrue
	case strings.Contains(term, "256color"):
		return Depth256
	case term == "linux" || strings.HasPrefix(term, "vt") || term == "ansi" || term == "cygwin":
		return Depth16
	case term == "" && windows:
		// A Windows console with virtual-terminal processing renders 24-bit colour.
		return DepthTrue
	case term == "":
		return DepthNone
	}
	return Depth256
}

// colorParams is one colour's SGR parameters at depth.
func colorParams(c RGB, depth ColorDepth, bg bool) string {
	switch depth {
	case DepthTrue:
		lead := "38;2;"
		if bg {
			lead = "48;2;"
		}
		return lead + strconv.Itoa(int(c.R)) + ";" + strconv.Itoa(int(c.G)) + ";" + strconv.Itoa(int(c.B))
	case Depth256:
		lead := "38;5;"
		if bg {
			lead = "48;5;"
		}
		return lead + strconv.Itoa(Nearest256(c))
	case Depth16:
		n := Nearest16(c)
		base := 30
		if n >= 8 {
			base, n = 90, n-8
		}
		if bg {
			base += 10
		}
		return strconv.Itoa(base + n)
	}
	return ""
}

// cubeLevels are the channel values of the xterm 6x6x6 colour cube.
var cubeLevels = [6]int{0, 95, 135, 175, 215, 255}

// Nearest256 is the xterm palette index (16–255) nearest to c: the colour cube or the grey ramp,
// whichever is closer.
func Nearest256(c RGB) int {
	cube := func(v uint8) int {
		best := 0
		for i, l := range cubeLevels {
			if abs(int(v)-l) < abs(int(v)-cubeLevels[best]) {
				best = i
			}
		}
		return best
	}
	ri, gi, bi := cube(c.R), cube(c.G), cube(c.B)
	cubeIndex := 16 + 36*ri + 6*gi + bi
	cubeDist := dist(c, RGB{uint8(cubeLevels[ri]), uint8(cubeLevels[gi]), uint8(cubeLevels[bi])})

	avg := (int(c.R) + int(c.G) + int(c.B)) / 3
	grey := (avg - 8 + 5) / 10
	grey = max(0, min(23, grey))
	gv := uint8(8 + 10*grey)
	if dist(c, RGB{gv, gv, gv}) < cubeDist {
		return 232 + grey
	}
	return cubeIndex
}

// ansi16 is the xterm default palette of the 16 ANSI colours.
var ansi16 = [16]RGB{
	{0, 0, 0}, {205, 0, 0}, {0, 205, 0}, {205, 205, 0}, {0, 0, 238}, {205, 0, 205}, {0, 205, 205}, {229, 229, 229},
	{127, 127, 127}, {255, 0, 0}, {0, 255, 0}, {255, 255, 0}, {92, 92, 255}, {255, 0, 255}, {0, 255, 255}, {255, 255, 255},
}

// Nearest16 is the ANSI colour (0–15, 8 and up bright) nearest to c in the xterm palette.
func Nearest16(c RGB) int {
	best, bestDist := 0, -1
	for i, p := range ansi16 {
		if d := dist(c, p); bestDist < 0 || d < bestDist {
			best, bestDist = i, d
		}
	}
	return best
}

func dist(a, b RGB) int {
	dr, dg, db := int(a.R)-int(b.R), int(a.G)-int(b.G), int(a.B)-int(b.B)
	// Weighted toward green, as the eye is: a cheap stand-in for a perceptual distance.
	return 2*dr*dr + 4*dg*dg + 3*db*db
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
