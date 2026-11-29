package term

import (
	"encoding/binary"
	"unicode/utf16"
	"unicode/utf8"
)

// The Windows console's mode bits and input record layout. Kept free of build tags so the logic
// that uses them is tested on every platform.
const (
	consoleProcessedInput       = 0x1
	consoleLineInput            = 0x2
	consoleEchoInput            = 0x4
	consoleWindowInput          = 0x8
	consoleMouseInput           = 0x10
	consoleQuickEditMode        = 0x40
	consoleExtendedFlags        = 0x80
	consoleVirtualTerminalInput = 0x200
	consoleVTProcessing         = 0x4

	consoleKeyEvent = 0x1

	// inputRecordSize is sizeof(INPUT_RECORD) on x64 and arm64.
	inputRecordSize = 20

	vkLeft  = 0x25
	vkUp    = 0x26
	vkRight = 0x27
	vkDown  = 0x28
)

// consoleInputMode is the CONIN$ mode for mode, derived from the saved one. Prompt and plan keys
// drop line input, echo, mouse, window and quick-edit input (set extended flags, which a
// quick-edit change needs), so the wait handle is not left signalled by records nobody reads.
// Plan keys keep processed input (Ctrl-C is a control event, as ISIG); prompt clears it (Ctrl-C
// is 0x03). Every other bit stays as saved. Cooked and inherit-child are the saved mode.
func consoleInputMode(saved uint32, mode Mode) uint32 {
	if !mode.raw() {
		return saved
	}
	clear := uint32(consoleLineInput | consoleEchoInput | consoleMouseInput | consoleWindowInput | consoleQuickEditMode)
	next := saved&^clear | consoleExtendedFlags
	if mode == ModePrompt {
		return next &^ consoleProcessedInput
	}
	return next | consoleProcessedInput
}

// keyRecord is the part of an INPUT_RECORD the decoder reads.
type keyRecord struct {
	eventType uint16
	keyDown   bool
	repeat    uint16
	vk        uint16
	unicode   uint16
}

// parseInputRecord reads an INPUT_RECORD: EventType at 0, then the KEY_EVENT_RECORD at 4 —
// bKeyDown (4), wRepeatCount (8), wVirtualKeyCode (10), UnicodeChar (14).
func parseInputRecord(b *[inputRecordSize]byte) keyRecord {
	le := binary.LittleEndian
	return keyRecord{
		eventType: le.Uint16(b[0:]),
		keyDown:   le.Uint32(b[4:]) != 0,
		repeat:    le.Uint16(b[8:]),
		vk:        le.Uint16(b[10:]),
		unicode:   le.Uint16(b[14:]),
	}
}

// consoleKeyBytes is the UTF-8 (or CSI) bytes one key record stands for, nil to discard it
// (key-up, a bare modifier, mouse, focus, resize). A UTF-16 high surrogate is held in *high until
// the low half arrives, so a character outside the BMP comes out as one 4-byte sequence.
func consoleKeyBytes(rec keyRecord, high *uint16) []byte {
	if rec.eventType != consoleKeyEvent || !rec.keyDown {
		return nil
	}
	if u := rec.unicode; u != 0 {
		switch {
		case utf16.IsSurrogate(rune(u)) && u < 0xDC00:
			*high = u
			return nil
		case utf16.IsSurrogate(rune(u)):
			h := *high
			*high = 0
			if h == 0 {
				return nil
			}
			return utf8.AppendRune(nil, utf16.DecodeRune(rune(h), rune(u)))
		}
		*high = 0
		return utf8.AppendRune(nil, rune(u))
	}
	switch rec.vk {
	case vkUp:
		return []byte("\x1b[A")
	case vkDown:
		return []byte("\x1b[B")
	case vkRight:
		return []byte("\x1b[C")
	case vkLeft:
		return []byte("\x1b[D")
	}
	return nil
}
