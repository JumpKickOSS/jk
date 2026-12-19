package front

import (
	"encoding/json"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/protocol"
)

// formNotices carries a form move's notice (code release.FormCode: the files a job rewrote, which
// the agent commits) from the job an MCP call started to that call's answer, whichever tool it was:
// build's verdict says it already, and a rename's check, a fresh compile before a graph answer or
// any other job a tool ran is told by the answer's postscript (mcp.Options.Postscript), an error's
// too. A notice is told once: the first answer for its directory (the job's, a directory inside it,
// or one holding it) carries it. One no answer carried goes with its job's record (settledKept).
type formNotices struct {
	mu    sync.Mutex
	byDir map[string][]heldNotice
	now   func() time.Time // time.Now when nil
}

// heldNotice is one notice and when it was heard.
type heldNotice struct {
	msg string
	at  time.Time
}

func (n *formNotices) clock() time.Time {
	if n.now != nil {
		return n.now()
	}
	return time.Now()
}

// expire drops the notices heard longer ago than a job's record is kept.
func (n *formNotices) expire() {
	now := n.clock()
	for d, held := range n.byDir {
		held = slices.DeleteFunc(held, func(h heldNotice) bool { return now.Sub(h.at) > settledKept })
		if len(held) == 0 {
			delete(n.byDir, d)
		} else {
			n.byDir[d] = held
		}
	}
}

// heard keeps a diagnostic event's message when it is a form notice of a job in dir.
func (n *formNotices) heard(dir string, raw json.RawMessage) {
	var e protocol.DiagnosticEvent
	if json.Unmarshal(raw, &e) != nil || e.Diagnostic.Code != release.FormCode || e.Diagnostic.Severity != protocol.SeverityNotice || dir == "" {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.byDir == nil {
		n.byDir = map[string][]heldNotice{}
	}
	n.expire()
	for _, h := range n.byDir[dir] {
		if h.msg == e.Diagnostic.Message {
			return
		}
	}
	n.byDir[dir] = append(n.byDir[dir], heldNotice{e.Diagnostic.Message, n.clock()})
}

// postscript is the lines that end an answer in dir: each notice held for a directory related to
// it that text does not say already, "notice: " first, as build's verdict says it. Every notice it
// matched is told and dropped.
func (n *formNotices) postscript(dir, text string) string {
	if dir == "" {
		return ""
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.expire()
	var sb strings.Builder
	for _, d := range slices.Sorted(maps.Keys(n.byDir)) {
		if !related(d, dir) {
			continue
		}
		for _, h := range n.byDir[d] {
			if !strings.Contains(text, h.msg) {
				sb.WriteString("notice: " + h.msg + "\n")
			}
		}
		delete(n.byDir, d)
	}
	return sb.String()
}

// related reports whether a and b are one directory or one holds the other.
func related(a, b string) bool {
	inside := func(x, y string) bool {
		r, err := filepath.Rel(y, x)
		return err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator))
	}
	return inside(a, b) || inside(b, a)
}

// heardForm keeps the form notice of a job an MCP call started; a shell's job told its own
// person, and no MCP answer repeats it.
func (f *Front) heardForm(j *daemon.Job, eventType string, raw json.RawMessage) {
	if eventType == protocol.EvDiagnostic && j.Origin == "mcp" {
		f.formTold.heard(j.Dir, raw)
	}
}
