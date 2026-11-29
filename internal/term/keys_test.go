package term

import (
	"slices"
	"testing"
	"time"
)

// readAll decodes every key in input through a Memory session, stopping at the first timeout.
func readAll(t *testing.T, input []byte) []Key {
	t.Helper()
	m := NewMemory(input)
	defer m.Close()
	var keys []Key
	for {
		k, ok := m.ReadKey(60 * time.Millisecond)
		if !ok {
			return keys
		}
		keys = append(keys, k)
	}
}

func TestKeyDecoding(t *testing.T) {
	tests := []struct {
		name  string
		input []byte
		want  []Key
	}{
		{"ctrl-c", []byte{0x03}, []Key{CtrlC}},
		{"ctrl-o", []byte{0x0F}, []Key{CtrlO}},
		{"ctrl-x", []byte{0x18}, []Key{CtrlX}},
		{"line feed is enter", []byte{0x0A}, []Key{Enter}},
		{"carriage return is enter", []byte{0x0D}, []Key{Enter}},
		{"space", []byte{0x20}, []Key{Space}},
		{"tab", []byte{0x09}, []Key{Tab}},
		{"delete is backspace", []byte{0x7F}, []Key{Backspace}},
		{"ctrl-h is backspace", []byte{0x08}, []Key{Backspace}},
		{"printable", []byte("aZ~"), []Key{Char('a'), Char('Z'), Char('~')}},
		{"csi up", []byte("\x1b[A"), []Key{Up}},
		{"csi down", []byte("\x1b[B"), []Key{Down}},
		{"csi right", []byte("\x1b[C"), []Key{Right}},
		{"csi left", []byte("\x1b[D"), []Key{Left}},
		// Application cursor mode (DECCKM) sends arrows as SS3.
		{"ss3 up", []byte("\x1bOA"), []Key{Up}},
		{"ss3 down", []byte("\x1bOB"), []Key{Down}},
		{"ss3 right", []byte("\x1bOC"), []Key{Right}},
		{"ss3 left", []byte("\x1bOD"), []Key{Left}},
		{"an ss3 sequence is one key and leaves the next intact", []byte("\x1bOPx"), []Key{Unknown('P'), Char('x')}},
		// Shift, Alt and Ctrl with an arrow: ESC [ 1 ; <mod> A, one key, nothing left behind.
		{"shift-up", []byte("\x1b[1;2Ax"), []Key{Up, Char('x')}},
		{"ctrl-left", []byte("\x1b[1;5D"), []Key{Left}},
		{"a tilde sequence is one key", []byte("\x1b[3~x"), []Key{Unknown('~'), Char('x')}},
		{"a modified tilde sequence is one key", []byte("\x1b[15;2~q"), []Key{Unknown('~'), Char('q')}},
		{"esc then O with nothing after is escape then the letter", []byte("\x1bO"), []Key{Escape, Char('O')}},
		{"alt-x is escape then x", []byte("\x1bx"), []Key{Escape, Char('x')}},
		{"a cut-short csi is unknown and keeps the next byte", []byte("\x1b[1\x03"), []Key{Unknown('['), CtrlC}},
		{"bracketed paste markers are single keys around the text", []byte("\x1b[200~hi\x1b[201~"),
			[]Key{Unknown('~'), Char('h'), Char('i'), Unknown('~')}},
		{"two-byte utf-8", []byte("é"), []Key{Char('é')}},
		{"three-byte utf-8", []byte("中"), []Key{Char('中')}},
		{"four-byte utf-8", []byte("😀"), []Key{Char('😀')}},
		{"a lead byte without its continuation is unknown and keeps the next", []byte{0xC3, 'a'}, []Key{Unknown(0xC3), Char('a')}},
		{"an encoded surrogate is refused", []byte{0xED, 0xA0, 0x80}, []Key{Unknown(0xED)}},
		{"a stray continuation byte is unknown", []byte{0x80}, []Key{Unknown(0x80)}},
		{"nul is unknown", []byte{0x00}, []Key{Unknown(0)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := readAll(t, tt.input); !slices.Equal(got, tt.want) {
				t.Errorf("decode %q = %v, want %v", tt.input, got, tt.want)
			}
		})
	}
}

func TestBareEscapeWaitsOutThePeek(t *testing.T) {
	m := NewMemory([]byte{0x1b})
	defer m.Close()
	start := time.Now()
	k, ok := m.ReadKey(80 * time.Millisecond)
	if !ok || k != Escape {
		t.Fatalf("ReadKey = %v, %v; want Escape", k, ok)
	}
	if elapsed := time.Since(start); elapsed < 40*time.Millisecond {
		t.Errorf("bare ESC decided after %v; the peek is 50ms", elapsed)
	}
}

func TestAnArrowTypedSlowlyWithinThePeekIsStillAnArrow(t *testing.T) {
	m := NewMemory([]byte{0x1b})
	defer m.Close()
	m.FeedAfter(10*time.Millisecond, []byte("[A"))
	if k, ok := m.ReadKey(time.Second); !ok || k != Up {
		t.Fatalf("ReadKey = %v, %v; want Up", k, ok)
	}
}

func TestKeyStrings(t *testing.T) {
	for k, want := range map[Key]string{CtrlO: "CtrlO", Char('x'): `Char('x')`, Unknown('~'): "Unknown(0x7e)", Right: "Right"} {
		if got := k.String(); got != want {
			t.Errorf("%#v.String() = %q, want %q", k, got, want)
		}
	}
}
