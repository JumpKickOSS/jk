package term

import (
	"encoding/base64"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// Program status: what a program tells its terminal it is doing, in either wire form a terminal
// may read — the Program Status Protocol, OSC 7501 (rev 0.4,
// https://www.superlogical.com/rex/docs/build/program-status), or the older OSC 9;4 taskbar
// progress. Pure encoding and reply parsing; whether and where to send them is the caller's policy.
const (
	// StatusApp is the app key of every OSC 7501 report: the command id, not the product name.
	StatusApp = "jk"
	// StatusMsgMaxBytes is the most UTF-8 bytes a msg may decode to; a longer one is cut first.
	StatusMsgMaxBytes = 2048
	// StatusTitleMaxBytes is the most UTF-8 bytes a title may decode to.
	StatusTitleMaxBytes = 192
	// StatusQuery is the feature query, answered by ESC ]7501;? on a terminal that reads OSC 7501.
	StatusQuery = OSC + "7501;?" + ST
	// DeviceAttributes is the primary device attributes request. Every terminal answers it, so its
	// reply arriving first marks the status query unanswered.
	DeviceAttributes = CSI + "c"
)

// StatusState is an OSC 7501 state; StateClear removes a record instead of setting one.
type StatusState uint8

const (
	StateIdle StatusState = iota
	StateWorking
	StateBlocked
	StateError
	StateDone
	StateClear
)

func (s StatusState) String() string {
	return [...]string{"idle", "working", "blocked", "error", "done", "clear"}[s]
}

// Waiting is what the user must do before a blocked program goes on.
type Waiting uint8

const (
	// WaitingNone is no kind given.
	WaitingNone Waiting = iota
	// WaitingPermission is a yes/no confirmation.
	WaitingPermission
	// WaitingQuestion is an answer to type or pick.
	WaitingQuestion
	// WaitingAuth is a login, token or credential.
	WaitingAuth
)

func (w Waiting) String() string {
	return [...]string{"", "permission", "question", "auth"}[w]
}

// Report is one status report. Progress is 0–100, or -1 for none; Kind is read only when
// blocked; an empty ID addresses the root record; Title and Msg are plain text, made safe when
// encoded, and sent only when HasTitle / HasMsg.
type Report struct {
	State    StatusState
	Progress int
	Kind     Waiting
	ID       string
	Title    string
	HasTitle bool
	Msg      string
	HasMsg   bool
}

// Working is a working report with no progress.
func Working() Report { return Report{State: StateWorking, Progress: -1} }

// WorkingAt is a working report at percent, clamped to 0–100.
func WorkingAt(percent int) Report {
	return Report{State: StateWorking, Progress: max(0, min(100, percent))}
}

// Blocked is a blocked report waiting for kind.
func Blocked(kind Waiting) Report { return Report{State: StateBlocked, Progress: -1, Kind: kind} }

// ErrorReport is an error report.
func ErrorReport() Report { return Report{State: StateError, Progress: -1} }

// Done is a done report.
func Done() Report { return Report{State: StateDone, Progress: -1} }

// Idle is an idle report.
func Idle() Report { return Report{State: StateIdle, Progress: -1} }

// Clear removes the record id and every record beneath it.
func Clear(id string) Report { return Report{State: StateClear, Progress: -1, ID: id} }

// WithMsg returns r with msg set.
func (r Report) WithMsg(msg string) Report {
	r.Msg, r.HasMsg = msg, true
	return r
}

// Child returns r for the child record id ("build", "build/test"), titled label when label is
// not empty.
func (r Report) Child(id, label string) Report {
	r.ID = id
	r.Title, r.HasTitle = label, label != ""
	return r
}

// statusID is the spec's id grammar: up to 8 segments of 1–32 characters, 128 in all.
var statusID = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^[A-Za-z0-9_.+-]{1,32}(/[A-Za-z0-9_.+-]{1,32}){0,7}$`)
})

// OSC7501 encodes r as OSC 7501, ST terminated. Every report but a clear carries app=jk. An ID
// outside the spec's grammar is an error and nothing is encoded.
func OSC7501(r Report) (string, error) {
	var b strings.Builder
	b.WriteString(OSC + "7501;state=" + r.State.String())
	if r.ID != "" {
		if len(r.ID) > 128 || !statusID().MatchString(r.ID) {
			return "", fmt.Errorf("term: not a program status id: %q", r.ID)
		}
		b.WriteString(":id=" + r.ID)
	}
	if r.State == StateClear {
		return b.String() + ST, nil
	}
	b.WriteString(":app=" + StatusApp)
	measured := r.State == StateWorking || r.State == StateBlocked
	if measured && r.Progress >= 0 {
		b.WriteString(":progress=" + strconv.Itoa(r.Progress))
	}
	if r.State == StateBlocked && r.Kind != WaitingNone {
		b.WriteString(":kind=" + r.Kind.String())
	}
	if r.HasTitle {
		b.WriteString(":title=" + statusText(r.Title, StatusTitleMaxBytes))
	}
	if r.HasMsg {
		b.WriteString(":msg=" + statusText(r.Msg, StatusMsgMaxBytes))
	}
	return b.String() + ST, nil
}

// OSC94 encodes r as OSC 9;4, or empty for a child record or a clear: the taskbar has one
// indicator per terminal, so only the root record maps onto it.
func OSC94(r Report) string {
	if r.ID != "" {
		return ""
	}
	switch r.State {
	case StateWorking:
		if r.Progress >= 0 {
			return TaskbarProgress(r.Progress)
		}
		return TaskbarIndeterminate
	case StateBlocked:
		return OSC + "9;4;4" + BEL
	case StateError:
		return OSC + "9;4;2" + BEL
	case StateDone, StateIdle:
		return TaskbarClear
	}
	return ""
}

// statusText is s as a msg or title value: one line, control characters replaced by spaces, cut
// to at most maxBytes of UTF-8 on a character boundary, trimmed, then base64.
func statusText(s string, maxBytes int) string {
	var line strings.Builder
	n := 0
	for _, r := range s {
		if isStatusControl(r) {
			r = ' '
		}
		size := utf8.RuneLen(r)
		if n+size > maxBytes {
			break
		}
		line.WriteRune(r)
		n += size
	}
	trimmed := strings.TrimFunc(line.String(), isStripSpace)
	return base64.StdEncoding.EncodeToString([]byte(trimmed))
}

// isStatusControl reports the characters the spec refuses in decoded text: C0, DEL and C1.
func isStatusControl(r rune) bool { return r <= 0x1F || (r >= 0x7F && r <= 0x9F) }

// isStripSpace is the white space a status text is trimmed of: any but the no-break spaces.
func isStripSpace(r rune) bool {
	return unicode.IsSpace(r) && r != 0xA0 && r != 0x2007 && r != 0x202F && r != 0x85
}

// StatusAnswer is what the replies to StatusQuery then DeviceAttributes say so far.
type StatusAnswer uint8

const (
	// StatusPending: neither reply has arrived yet.
	StatusPending StatusAnswer = iota
	// StatusSupported: the OSC 7501 reply came before the device attributes.
	StatusSupported
	// StatusUnsupported: the device attributes came first, so the query went unanswered.
	StatusUnsupported
)

var deviceReply = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`\x1b\[\?[0-9;]*c`) })

// AnswerStatusProbe reads replies, everything the terminal sent since the probe was written (as
// from ReadReply). Whichever reply comes first decides; anything else in between is ignored.
func AnswerStatusProbe(replies string) StatusAnswer {
	query := strings.Index(replies, OSC+"7501;?")
	attrs := -1
	if loc := deviceReply().FindStringIndex(replies); loc != nil {
		attrs = loc[0]
	}
	switch {
	case query >= 0 && (attrs < 0 || query < attrs):
		return StatusSupported
	case attrs >= 0:
		return StatusUnsupported
	}
	return StatusPending
}

// AnsweredAttributes reports whether replies hold the device attributes reply, the last one a
// probe waits for.
func AnsweredAttributes(replies string) bool { return deviceReply().MatchString(replies) }
