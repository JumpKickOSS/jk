package front

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/protocol"
)

// formNotices carries a form move's notice (code release.FormCode: the files a job rewrote, which
// the agent commits) from the job an MCP call started to that call's answer, whichever tool it was:
// build's verdict says it already, and a rename's check, a fresh compile before a graph answer or
// any other job a tool ran is told by the answer's postscript (mcp.Options.Postscript). A notice is
// told once: the first answer for its directory (the job's, a directory inside it, or one holding
// it) carries it.
type formNotices struct {
	mu    sync.Mutex
	byDir map[string][]string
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
		n.byDir = map[string][]string{}
	}
	for _, m := range n.byDir[dir] {
		if m == e.Diagnostic.Message {
			return
		}
	}
	n.byDir[dir] = append(n.byDir[dir], e.Diagnostic.Message)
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
	var sb strings.Builder
	for d, msgs := range n.byDir {
		if !related(d, dir) {
			continue
		}
		for _, m := range msgs {
			if !strings.Contains(text, m) {
				sb.WriteString("notice: " + m + "\n")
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
