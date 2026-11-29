package term

import (
	"fmt"
	"time"
)

// KeyKind names one decoded input event.
type KeyKind uint8

// The keys a session decodes. Anything else is [KeyUnknown] with the byte (or CSI final byte)
// that produced it.
const (
	KeyUnknown KeyKind = iota
	KeyCtrlC
	KeyCtrlO
	KeyCtrlX
	KeyEnter
	KeySpace
	KeyTab
	KeyBackspace
	KeyEscape
	KeyUp
	KeyDown
	KeyLeft
	KeyRight
	KeyChar
)

// Key is one decoded input event. Keys compare with ==.
type Key struct {
	Kind KeyKind
	// Rune is the character of a [KeyChar].
	Rune rune
	// Code is the byte of a [KeyUnknown]: the unrecognised byte, the final byte of a CSI or SS3
	// sequence that is not an arrow, or '[' for a malformed CSI sequence.
	Code int
}

// The keys with no payload.
var (
	CtrlC     = Key{Kind: KeyCtrlC}
	CtrlO     = Key{Kind: KeyCtrlO}
	CtrlX     = Key{Kind: KeyCtrlX}
	Enter     = Key{Kind: KeyEnter}
	Space     = Key{Kind: KeySpace}
	Tab       = Key{Kind: KeyTab}
	Backspace = Key{Kind: KeyBackspace}
	Escape    = Key{Kind: KeyEscape}
	Up        = Key{Kind: KeyUp}
	Down      = Key{Kind: KeyDown}
	Left      = Key{Kind: KeyLeft}
	Right     = Key{Kind: KeyRight}
)

// Char is the key for a typed character.
func Char(r rune) Key { return Key{Kind: KeyChar, Rune: r} }

// Unknown is the key for a byte or sequence the decoder does not name.
func Unknown(code int) Key { return Key{Kind: KeyUnknown, Code: code} }

func (k Key) String() string {
	switch k.Kind {
	case KeyChar:
		return fmt.Sprintf("Char(%q)", k.Rune)
	case KeyUnknown:
		return fmt.Sprintf("Unknown(%#x)", k.Code)
	}
	return [...]string{"", "CtrlC", "CtrlO", "CtrlX", "Enter", "Space", "Tab", "Backspace", "Escape",
		"Up", "Down", "Left", "Right"}[k.Kind]
}

const (
	// escPeek is how long a lone ESC waits for the rest of a sequence before it is Escape.
	escPeek = 50 * time.Millisecond
	// csiPeek is how long each further byte of a sequence or UTF-8 character may take.
	csiPeek = time.Millisecond
	// maxCSIBytes is how many parameter and intermediate bytes are read before a CSI sequence is
	// given up as malformed.
	maxCSIBytes = 32
)

// Results of byteFeed.read besides a byte.
const (
	readTimeout = -1
	readDead    = -2
)

// byteFeed is where the decoder reads the bytes after the first one of a key.
type byteFeed interface {
	// read returns the next byte, readTimeout when none came within timeout, or readDead.
	// A zero timeout waits forever.
	read(timeout time.Duration) int
	// unread pushes one byte back; only one fits.
	unread(b int)
}

// decodeKey turns the byte c, and whatever follows it on feed, into one key.
func decodeKey(c int, feed byteFeed) Key {
	switch c {
	case 0x03:
		return CtrlC
	case 0x0F:
		return CtrlO
	case 0x18:
		return CtrlX
	case 0x0A, 0x0D:
		return Enter
	case 0x09:
		return Tab
	case 0x20:
		return Space
	case 0x7F, 0x08:
		return Backspace
	case 0x1B:
		return decodeEscape(feed)
	}
	if c >= 0x21 && c <= 0x7E {
		return Char(rune(c))
	}
	switch {
	case c >= 0xC2 && c <= 0xDF:
		if r, ok := utf8Tail(feed, rune(c&0x1F), 1); ok {
			return Char(r)
		}
	case c >= 0xE0 && c <= 0xEF:
		if r, ok := utf8Tail(feed, rune(c&0x0F), 2); ok && r >= 0x800 && (r < 0xD800 || r > 0xDFFF) {
			return Char(r)
		}
	case c >= 0xF0 && c <= 0xF4:
		if r, ok := utf8Tail(feed, rune(c&0x07), 3); ok && r >= 0x10000 && r <= 0x10FFFF {
			return Char(r)
		}
	}
	return Unknown(c)
}

// utf8Tail reads n continuation bytes onto lead. A byte that is not a continuation is pushed back
// and the character is abandoned (the continuation bytes before it are dropped).
func utf8Tail(feed byteFeed, lead rune, n int) (rune, bool) {
	r := lead
	for range n {
		b := feed.read(csiPeek)
		if b < 0 || b&0xC0 != 0x80 {
			if b >= 0 {
				feed.unread(b)
			}
			return 0, false
		}
		r = r<<6 | rune(b&0x3F)
	}
	return r, true
}

// decodeEscape decodes what follows ESC: a CSI sequence (ESC [, parameter and intermediate
// bytes, one final byte, as ECMA-48 lays it out) or an SS3 one (ESC O and one final byte, the
// arrows of application cursor mode) is one key; otherwise ESC is Escape and the byte after it
// is the next key. An arrow with modifiers (ESC [ 1 ; 2 A) is the arrow.
func decodeEscape(feed byteFeed) Key {
	peek := feed.read(escPeek)
	if peek < 0 {
		return Escape
	}
	if peek == 'O' {
		fin := feed.read(escPeek)
		if isFinal(fin) {
			return finalKey(fin)
		}
		if fin >= 0 {
			// Only one byte can go back: keep the one that would otherwise be lost.
			feed.unread(fin)
			return Char('O')
		}
		feed.unread(peek)
		return Escape
	}
	if peek != '[' {
		feed.unread(peek)
		return Escape
	}
	b := feed.read(escPeek)
	if b < 0 {
		return Escape
	}
	for n := 0; n < maxCSIBytes && b >= 0; n++ {
		if isFinal(b) {
			return finalKey(b)
		}
		if b < 0x20 || b > 0x3F {
			// Not a parameter or intermediate byte: the sequence was cut short.
			feed.unread(b)
			return Unknown('[')
		}
		b = feed.read(csiPeek)
	}
	return Unknown('[')
}

func isFinal(b int) bool { return b >= 0x40 && b <= 0x7E }

func finalKey(b int) Key {
	switch b {
	case 'A':
		return Up
	case 'B':
		return Down
	case 'C':
		return Right
	case 'D':
		return Left
	}
	return Unknown(b)
}

// replyMax is the longest terminal reply kept; anything past it is a runaway, not an answer.
const replyMax = 512

// collectReply returns the bytes (as Latin-1 runes) arriving within first, then until idle passes
// with none. Empty when nothing arrived.
func collectReply(feed byteFeed, first, idle time.Duration) string {
	b := feed.read(first)
	if b < 0 {
		return ""
	}
	var out []rune
	for b >= 0 && len(out) < replyMax {
		out = append(out, rune(b&0xFF))
		b = feed.read(idle)
	}
	return string(out)
}
