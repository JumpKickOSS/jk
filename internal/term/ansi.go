package term

import (
	"strconv"
	"strings"
)

// Escape-sequence alphabet. The constructors always return the sequence: whether a stream may
// carry it is the caller's policy, never decided here.
const (
	ESC = "\x1b"
	BEL = "\x07"
	CSI = ESC + "["
	OSC = ESC + "]"
	ST  = ESC + `\`

	Reset             = CSI + "0m"
	HideCursor        = CSI + "?25l"
	ShowCursor        = CSI + "?25h"
	EraseLineToEnd    = CSI + "K"
	EraseDisplayToEnd = CSI + "0J"
	ClearLine         = "\r" + EraseLineToEnd

	// TaskbarIndeterminate is OSC 9;4 with no known progress.
	TaskbarIndeterminate = OSC + "9;4;3" + BEL
	// TaskbarClear removes the OSC 9;4 indicator.
	TaskbarClear = OSC + "9;4;0" + BEL
	// WindowTitleClear sets an empty window title.
	WindowTitleClear = OSC + "0;" + ST
)

// SGR wraps an SGR parameter body: CSI body m.
func SGR(body string) string { return CSI + body + "m" }

// FgBody is the truecolor foreground parameters 38;2;r;g;b.
func FgBody(r, g, b int) string {
	return "38;2;" + strconv.Itoa(r) + ";" + strconv.Itoa(g) + ";" + strconv.Itoa(b)
}

// BoldFgBody is bold then the truecolor foreground: 1;38;2;r;g;b.
func BoldFgBody(r, g, b int) string { return "1;" + FgBody(r, g, b) }

// CursorUp moves the cursor up n rows (CUU).
func CursorUp(n int) string { return CSI + strconv.Itoa(n) + "A" }

// CursorDown moves the cursor down n rows (CUD).
func CursorDown(n int) string { return CSI + strconv.Itoa(n) + "B" }

// CursorForward moves the cursor right n columns (CUF).
func CursorForward(n int) string { return CSI + strconv.Itoa(n) + "C" }

// CursorBack moves the cursor left n columns (CUB).
func CursorBack(n int) string { return CSI + strconv.Itoa(n) + "D" }

// CursorToColumn moves the cursor to the 1-based column col (CHA).
func CursorToColumn(col int) string { return CSI + strconv.Itoa(col) + "G" }

// CursorPrevLine moves the cursor to column 1, n rows up (CPL).
func CursorPrevLine(n int) string { return CSI + strconv.Itoa(n) + "F" }

// Hyperlink is text as an OSC 8 hyperlink to url, BEL terminated.
func Hyperlink(url, text string) string {
	return OSC + "8;;" + url + BEL + text + OSC + "8;;" + BEL
}

// TaskbarProgress is OSC 9;4 at percent.
func TaskbarProgress(percent int) string { return OSC + "9;4;1;" + strconv.Itoa(percent) + BEL }

// WindowTitle sets the window title (OSC 0), with BEL and ESC removed and line breaks made spaces.
func WindowTitle(title string) string {
	t := strings.NewReplacer(BEL, "", ESC, "", "\n", " ", "\r", " ").Replace(title)
	return OSC + "0;" + t + ST
}

// DesktopNotify is a kitty OSC 99 notification (id jk, ST terminated): a title chunk then a body
// chunk. Empty when both are empty after control characters are removed.
func DesktopNotify(title, body string) string {
	t, b := oscSafe(title), oscSafe(body)
	if t == "" && b == "" {
		return ""
	}
	return OSC + "99;i=jk:d=0;" + t + ST + OSC + "99;i=jk:d=1:p=body;" + b + ST
}

// oscSafe makes s safe inside an OSC string: tab and line breaks become spaces, C0, DEL and C1
// are dropped.
func oscSafe(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			b.WriteByte(' ')
		case r < 0x20 || r == 0x7F || (r >= 0x80 && r <= 0x9F):
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
