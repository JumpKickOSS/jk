package term

import (
	"encoding/binary"
	"slices"
	"testing"
)

func yes() bool { return true }
func no() bool  { return false }

func TestControllingIsTTY(t *testing.T) {
	tests := []struct {
		name                  string
		windows               bool
		live, stdin, attended func() bool
		want                  bool
	}{
		// Windows: a console nearly always exists, so stdin must be it and someone must be at it.
		{"windows, an ssh session or < NUL: the console is live, stdin is not it", true, yes, no, yes, false},
		{"windows, a console stdin someone is at", true, yes, yes, yes, true},
		{"windows, no console", true, no, yes, yes, false},
		{"windows, WMI or a scheduled task: nobody sees the console", true, yes, yes, no, false},
		// POSIX: the controlling terminal answers whatever stdin is.
		{"posix, stdin redirected", false, yes, no, no, true},
		{"posix, no terminal", false, no, yes, yes, false},
	}
	for _, tt := range tests {
		if got := controllingIsTTY(tt.windows, tt.live, tt.stdin, tt.attended); got != tt.want {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestConsoleAttended(t *testing.T) {
	tests := []struct {
		name               string
		class              string
		hasWindow, visible bool
		want               bool
	}{
		{"Windows Terminal, ssh -t, an IDE: a pseudoconsole is never visible", pseudoConsoleWindow, true, false, true},
		{"a classic conhost window on the desktop", "ConsoleWindowClass", true, true, true},
		{"the same window on WMI's invisible window station", "ConsoleWindowClass", true, false, false},
		{"CREATE_NO_WINDOW: no window at all", "", false, false, false},
	}
	for _, tt := range tests {
		if got := consoleAttended(tt.class, tt.hasWindow, tt.visible); got != tt.want {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestConsoleInputMode(t *testing.T) {
	const typicalCooked = consoleProcessedInput | consoleLineInput | consoleEchoInput | consoleMouseInput |
		consoleWindowInput | consoleQuickEditMode | consoleExtendedFlags | 0x20 // insert mode
	plan := consoleInputMode(typicalCooked, ModePlanKeys)
	for _, bit := range []uint32{consoleLineInput, consoleEchoInput, consoleMouseInput, consoleWindowInput, consoleQuickEditMode, consoleVirtualTerminalInput} {
		if plan&bit != 0 {
			t.Errorf("plan keys kept bit %#x", bit)
		}
	}
	if plan&consoleProcessedInput == 0 || plan&consoleExtendedFlags == 0 || plan&0x20 == 0 {
		t.Errorf("plan keys = %#x: processed input, extended flags and insert mode must stay", plan)
	}
	prompt := consoleInputMode(typicalCooked, ModePrompt)
	if prompt&(consoleLineInput|consoleProcessedInput|consoleEchoInput) != 0 {
		t.Errorf("prompt = %#x: line, processed and echo must be off", prompt)
	}
	for _, m := range []Mode{ModeCooked, ModeInheritChild} {
		if got := consoleInputMode(typicalCooked, m); got != typicalCooked {
			t.Errorf("%v = %#x, want the saved mode", m, got)
		}
	}
}

func TestConsoleKeyBytes(t *testing.T) {
	key := func(down bool, u, vk uint16) keyRecord {
		return keyRecord{eventType: consoleKeyEvent, keyDown: down, unicode: u, vk: vk, repeat: 1}
	}
	tests := []struct {
		name string
		recs []keyRecord
		want []byte
	}{
		{"a letter", []keyRecord{key(true, 'a', 0x41)}, []byte("a")},
		{"ctrl-o", []keyRecord{key(true, 0x0F, 0)}, []byte{0x0F}},
		{"enter", []keyRecord{key(true, 0x0D, 0x0D)}, []byte{0x0D}},
		{"a non-ASCII character", []keyRecord{key(true, 'é', 0)}, []byte("é")},
		{"up", []keyRecord{key(true, 0, vkUp)}, []byte("\x1b[A")},
		{"down", []keyRecord{key(true, 0, vkDown)}, []byte("\x1b[B")},
		{"right", []keyRecord{key(true, 0, vkRight)}, []byte("\x1b[C")},
		{"left", []keyRecord{key(true, 0, vkLeft)}, []byte("\x1b[D")},
		{"key up is discarded", []keyRecord{key(false, 'a', 0x41)}, nil},
		{"a bare modifier is discarded", []keyRecord{key(true, 0, 0x10)}, nil},
		{"a mouse record is discarded", []keyRecord{{eventType: 0x2, keyDown: true}}, nil},
		{"a surrogate pair is one character", []keyRecord{key(true, 0xD83D, 0), key(true, 0xDE00, 0)}, []byte("😀")},
		{"a lone low surrogate is dropped", []keyRecord{key(true, 0xDE00, 0)}, nil},
	}
	for _, tt := range tests {
		var high uint16
		var got []byte
		for _, r := range tt.recs {
			got = append(got, consoleKeyBytes(r, &high)...)
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestParseInputRecord(t *testing.T) {
	var b [inputRecordSize]byte
	le := binary.LittleEndian
	le.PutUint16(b[0:], consoleKeyEvent)
	le.PutUint32(b[4:], 1)
	le.PutUint16(b[8:], 3)
	le.PutUint16(b[10:], vkLeft)
	le.PutUint16(b[14:], 'q')
	want := keyRecord{eventType: consoleKeyEvent, keyDown: true, repeat: 3, vk: vkLeft, unicode: 'q'}
	if got := parseInputRecord(&b); got != want {
		t.Errorf("parse = %+v, want %+v", got, want)
	}
}

func TestShutdownWithNothingOpenIsSafe(t *testing.T) {
	Shutdown()
	Shutdown()
	RestoreForChild()
	SuspendForStop()
	ResumeAfterStop()
}

func TestRestoreOnPanicRepanics(t *testing.T) {
	defer func() {
		if r := recover(); r != "boom" {
			t.Errorf("recovered %v, want the original value", r)
		}
	}()
	func() {
		defer RestoreOnPanic()
		panic("boom")
	}()
}

func TestCancelSignalsIncludeInterrupt(t *testing.T) {
	sigs := CancelSignals()
	if len(sigs) == 0 || sigs[0].String() != "interrupt" {
		t.Errorf("cancel signals %v", sigs)
	}
}
