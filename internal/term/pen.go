package term

import (
	"slices"
	"strconv"
	"strings"
)

// Pen is the SGR state a cell is painted in: attribute bits plus the foreground and background as
// their SGR parameters ("38;2;r;g;b", "31", "38;5;n"), empty for the terminal default. Two pens
// are equal exactly when they paint the same.
type Pen struct {
	Attrs  int
	Fg, Bg string
}

// DefaultPen is the terminal's default rendition.
var DefaultPen Pen

// penOn are the SGR attributes with an on/off pair, in emission order; index = bit.
var penOn = [8]int{1, 2, 3, 4, 5, 7, 8, 9}

// penOff clears each penOn attribute; bold and dim share 22.
var penOff = [8]int{22, 22, 23, 24, 25, 27, 28, 29}

// penInverse is the bit of SGR 7.
const penInverse = 1 << 5

// Apply returns the pen after the parameters of one SGR sequence ("1;38;2;0;0;0"; "" resets).
func (p Pen) Apply(params string) Pen {
	if params == "" {
		return DefaultPen
	}
	parts := splitSGR(params)
	a, f, b := p.Attrs, p.Fg, p.Bg
	for i := 0; i < len(parts); i++ {
		n := sgrNumber(parts[i])
		switch {
		case n == 0:
			a, f, b = 0, "", ""
		case n == 38 || n == 48:
			consumed := extendedColor(parts, i)
			if consumed == 0 {
				return Pen{a, f, b}
			}
			color := strings.Join(parts[i:i+consumed], ";")
			if n == 38 {
				f = color
			} else {
				b = color
			}
			i += consumed - 1
		case (n >= 30 && n <= 37) || (n >= 90 && n <= 97):
			f = strconv.Itoa(n)
		case (n >= 40 && n <= 47) || (n >= 100 && n <= 107):
			b = strconv.Itoa(n)
		case n == 39:
			f = ""
		case n == 49:
			b = ""
		default:
			for bit := range penOn {
				if n == penOn[bit] {
					a |= 1 << bit
				} else if n == penOff[bit] {
					a &^= 1 << bit
				}
			}
		}
	}
	return Pen{a, f, b}
}

// To is the shortest SGR sequence that turns p into next; empty when they are equal. Either only
// what changed (with the specific off codes for a dropped attribute or colour), or a reset
// followed by everything next sets, whichever is fewer bytes.
func (p Pen) To(next Pen) string {
	if p == next {
		return ""
	}
	full := ""
	if next != DefaultPen {
		full = "0;" + next.Body()
	}
	var delta []string
	dropped := p.Attrs &^ next.Attrs
	keep := 0
	for bit := range penOn {
		if dropped&(1<<bit) == 0 {
			continue
		}
		// 22 clears bold and dim together: the one that stays is set again below.
		if penOff[bit] == 22 {
			if !slices.Contains(delta, "22") {
				delta = append(delta, "22")
			}
			keep |= next.Attrs & 0b11
		} else {
			delta = append(delta, strconv.Itoa(penOff[bit]))
		}
	}
	added := (next.Attrs &^ p.Attrs) | keep
	for bit := range penOn {
		if added&(1<<bit) != 0 {
			delta = append(delta, strconv.Itoa(penOn[bit]))
		}
	}
	if p.Fg != next.Fg {
		delta = append(delta, orDefault(next.Fg, "39"))
	}
	if p.Bg != next.Bg {
		delta = append(delta, orDefault(next.Bg, "49"))
	}
	incremental := strings.Join(delta, ";")
	if len(full) <= len(incremental) {
		return CSI + full + "m"
	}
	return CSI + incremental + "m"
}

// Body is every parameter the pen sets from the default: attributes, then fg, then bg.
func (p Pen) Body() string {
	var parts []string
	for bit := range penOn {
		if p.Attrs&(1<<bit) != 0 {
			parts = append(parts, strconv.Itoa(penOn[bit]))
		}
	}
	if p.Fg != "" {
		parts = append(parts, p.Fg)
	}
	if p.Bg != "" {
		parts = append(parts, p.Bg)
	}
	return strings.Join(parts, ";")
}

// TintsErase reports whether an erase (EL/ED) under the pen fills with a colour: erases take the
// background, and inverse makes the foreground one.
func (p Pen) TintsErase() bool { return p.Bg != "" || p.Attrs&penInverse != 0 }

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// splitSGR splits SGR parameters at ';' and ':', keeping empty fields.
func splitSGR(params string) []string {
	return strings.Split(strings.ReplaceAll(params, ":", ";"), ";")
}

// extendedColor is how many parameters an extended colour at parts[i] spans (38;5;n = 3,
// 38;2;r;g;b = 5); 0 if malformed.
func extendedColor(parts []string, i int) int {
	if i+1 >= len(parts) {
		return 0
	}
	kind := sgrNumber(parts[i+1])
	if kind == 5 && i+2 < len(parts) {
		return 3
	}
	if kind == 2 && i+4 < len(parts) {
		return 5
	}
	return 0
}

// sgrNumber parses one SGR parameter; empty is 0, anything not a small number is -1.
func sgrNumber(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return -1
		}
		n = n*10 + int(c-'0')
		if n > 1_000_000 {
			return -1
		}
	}
	return n
}
