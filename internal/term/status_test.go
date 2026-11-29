package term

import (
	"encoding/base64"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestAnsiConstructorsAlwaysEmit(t *testing.T) {
	tests := []struct{ got, want string }{
		{TaskbarProgress(40), "\x1b]9;4;1;40\a"},
		{TaskbarIndeterminate, "\x1b]9;4;3\a"},
		{TaskbarClear, "\x1b]9;4;0\a"},
		{WindowTitle("hi\nthere\a\x1b"), "\x1b]0;hi there\x1b\\"},
		{WindowTitleClear, "\x1b]0;\x1b\\"},
		{Hyperlink("https://x", "t"), "\x1b]8;;https://x\at\x1b]8;;\a"},
		{DesktopNotify("JumpKick Build", "hello\tworld\x07"), "\x1b]99;i=jk:d=0;JumpKick Build\x1b\\\x1b]99;i=jk:d=1:p=body;hello world\x1b\\"},
		{DesktopNotify("\x01", ""), ""},
		{CursorUp(3) + CursorDown(1) + CursorForward(2) + CursorBack(4) + CursorToColumn(5) + CursorPrevLine(6),
			"\x1b[3A\x1b[1B\x1b[2C\x1b[4D\x1b[5G\x1b[6F"},
		{SGR(BoldFgBody(1, 2, 3)), "\x1b[1;38;2;1;2;3m"},
	}
	for _, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("got %q, want %q", tt.got, tt.want)
		}
	}
}

func osc7501(t *testing.T, r Report) string {
	t.Helper()
	s, err := OSC7501(r)
	if err != nil {
		t.Fatalf("OSC7501(%+v): %v", r, err)
	}
	return s
}

func TestOSC7501AndOSC94(t *testing.T) {
	tests := []struct {
		name    string
		report  Report
		osc7501 string
		osc94   string
	}{
		{"working at a percentage", WorkingAt(42), "\x1b]7501;state=working:app=jk:progress=42\x1b\\", "\x1b]9;4;1;42\a"},
		{"working", Working(), "\x1b]7501;state=working:app=jk\x1b\\", "\x1b]9;4;3\a"},
		{"clamped high", WorkingAt(140), "\x1b]7501;state=working:app=jk:progress=100\x1b\\", "\x1b]9;4;1;100\a"},
		{"clamped low", WorkingAt(-3), "\x1b]7501;state=working:app=jk:progress=0\x1b\\", "\x1b]9;4;1;0\a"},
		{"blocked on permission", Blocked(WaitingPermission), "\x1b]7501;state=blocked:app=jk:kind=permission\x1b\\", "\x1b]9;4;4\a"},
		{"blocked on a question", Blocked(WaitingQuestion), "\x1b]7501;state=blocked:app=jk:kind=question\x1b\\", "\x1b]9;4;4\a"},
		{"blocked on auth", Blocked(WaitingAuth), "\x1b]7501;state=blocked:app=jk:kind=auth\x1b\\", "\x1b]9;4;4\a"},
		{"error", ErrorReport(), "\x1b]7501;state=error:app=jk\x1b\\", "\x1b]9;4;2\a"},
		{"done", Done(), "\x1b]7501;state=done:app=jk\x1b\\", "\x1b]9;4;0\a"},
		{"idle", Idle(), "\x1b]7501;state=idle:app=jk\x1b\\", "\x1b]9;4;0\a"},
		{"clear carries only its id", Clear("build"), "\x1b]7501;state=clear:id=build\x1b\\", ""},
		{"a child has no taskbar form", WorkingAt(10).Child("build", ""), "\x1b]7501;state=working:id=build:app=jk:progress=10\x1b\\", ""},
		{"progress and kind only where the spec reads them",
			Report{State: StateDone, Progress: 50, Kind: WaitingAuth}, "\x1b]7501;state=done:app=jk\x1b\\", "\x1b]9;4;0\a"},
		{"no kind unless blocked", Report{State: StateWorking, Progress: -1, Kind: WaitingAuth}, "\x1b]7501;state=working:app=jk\x1b\\", "\x1b]9;4;3\a"},
	}
	for _, tt := range tests {
		if got := osc7501(t, tt.report); got != tt.osc7501 {
			t.Errorf("%s: OSC7501 = %q, want %q", tt.name, got, tt.osc7501)
		}
		if got := OSC94(tt.report); got != tt.osc94 {
			t.Errorf("%s: OSC94 = %q, want %q", tt.name, got, tt.osc94)
		}
	}
	if blocked, failed := OSC94(Blocked(WaitingQuestion)), OSC94(ErrorReport()); blocked == failed {
		t.Error("blocked must not look like an error on the taskbar")
	}
}

func TestEveryReportButAClearCarriesTheApp(t *testing.T) {
	for _, r := range []Report{Working(), WorkingAt(3), Blocked(WaitingAuth), ErrorReport(), Done(), Idle(), Working().Child("build/test", "Tests")} {
		if s := osc7501(t, r); !strings.Contains(s, ":app=jk") {
			t.Errorf("%q lacks app=jk", s)
		}
	}
}

func TestAnIDOutsideTheGrammarIsRefused(t *testing.T) {
	for _, r := range []Report{
		Working().Child("a:b", ""),
		Working().Child(strings.Repeat("x", 33), ""),
		Clear("a/b/c/d/e/f/g/h/i"),
	} {
		if s, err := OSC7501(r); err == nil {
			t.Errorf("id %q accepted: %q", r.ID, s)
		}
	}
}

var statusValue = regexp.MustCompile(`[;:](\w+)=([^:\x1b]*)`)

func statusField(t *testing.T, seq, key string) string {
	t.Helper()
	for _, m := range statusValue.FindAllStringSubmatch(seq, -1) {
		if m[1] == key {
			return m[2]
		}
	}
	t.Fatalf("%s not in %q", key, seq)
	return ""
}

func decodedField(t *testing.T, seq, key string) string {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(statusField(t, seq, key))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestMsgAndTitleAreBase64OfOneSafeLine(t *testing.T) {
	seq := osc7501(t, Working().WithMsg("Building acme:api").Child("build", "Build ✓"))
	if got := decodedField(t, seq, "msg"); got != "Building acme:api" {
		t.Errorf("msg = %q", got)
	}
	if got := decodedField(t, seq, "title"); got != "Build ✓" {
		t.Errorf("title = %q", got)
	}
	if v := statusField(t, seq, "msg"); !regexp.MustCompile(`^[A-Za-z0-9+/=]+$`).MatchString(v) {
		t.Errorf("msg value %q is not base64", v)
	}

	msg := decodedField(t, osc7501(t, ErrorReport().WithMsg("line one\nline two\ttab\abell\u009b c1\x7f")), "msg")
	if msg != "line one line two tab bell  c1" {
		t.Errorf("control characters: %q", msg)
	}
}

func TestMsgAndTitleAreCutOnACharacterBoundary(t *testing.T) {
	msg := decodedField(t, osc7501(t, Working().WithMsg(strings.Repeat("é", 2000))), "msg")
	if len(msg) != StatusMsgMaxBytes || msg != strings.Repeat("é", 1024) {
		t.Errorf("msg is %d bytes", len(msg))
	}
	title := decodedField(t, osc7501(t, Working().Child("build", "a"+strings.Repeat("€", 100))), "title")
	if title != "a"+strings.Repeat("€", 63) || !utf8.ValidString(title) {
		t.Errorf("title = %q (%d bytes)", title, len(title))
	}
}

func TestTheLargestReportFitsTheSequenceLimit(t *testing.T) {
	big := Report{State: StateBlocked, Progress: 99, Kind: WaitingPermission, ID: strings.Repeat("a", 32)}.
		Child(strings.Repeat("a", 32), strings.Repeat("t", 500)).WithMsg(strings.Repeat("m", 5000))
	seq := osc7501(t, big)
	if len(seq) > 4096 || len(statusField(t, seq, "msg")) > 2732 || len(statusField(t, seq, "title")) > 256 {
		t.Errorf("sequence %d bytes", len(seq))
	}
}

func TestStatusProbeAnswers(t *testing.T) {
	if StatusQuery != "\x1b]7501;?\x1b\\" || DeviceAttributes != "\x1b[c" {
		t.Fatal("probe sequences changed")
	}
	noise := "\x1b]11;rgb:0000/0000/0000\a\x1b[12;40R"
	tests := []struct {
		replies  string
		want     StatusAnswer
		answered bool
	}{
		{"\x1b]7501;?:states=idle,working,done,blocked,error\x1b\\\x1b[?62;22c", StatusSupported, true},
		{"\x1b[?1;2c", StatusUnsupported, true},
		{"\x1b[?65;1c\x1b]7501;?\a", StatusUnsupported, true}, // a late 7501 reply does not count
		{noise, StatusPending, false},
		{noise + "\x1b]7501;?\x1b\\\x1b[?62c", StatusSupported, true},
		{noise + "\x1b[?62c", StatusUnsupported, true},
		{"", StatusPending, false},
	}
	for _, tt := range tests {
		if got := AnswerStatusProbe(tt.replies); got != tt.want {
			t.Errorf("AnswerStatusProbe(%q) = %v, want %v", tt.replies, got, tt.want)
		}
		if got := AnsweredAttributes(tt.replies); got != tt.answered {
			t.Errorf("AnsweredAttributes(%q) = %v", tt.replies, got)
		}
	}
}
