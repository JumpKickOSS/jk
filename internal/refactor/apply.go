package refactor

import (
	"bytes"
	"encoding/json"
	"fmt"
	"jumpkick.build/jk/internal/callform"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/graph"
)

// changesOf is edits (each file's sorted), moves, creates (path to text, each new) and deletes as
// a write takes them, from the files as they read now under root. Every edit's span must still read
// its old text.
func changesOf(root string, edits map[string][]Edit, moves []Move, creates map[string]string, deletes []string) ([]fileChange, error) {
	to := map[string]string{}
	for p := range edits {
		to[p] = p
	}
	for _, m := range moves {
		to[m.From] = m.To
	}
	for _, d := range deletes {
		if _, ok := to[d]; ok {
			return nil, refuse("Nothing was edited: %s would be both changed and deleted.", d)
		}
		to[d] = ""
	}
	var out []fileChange
	for p, dst := range to {
		old, err := cas.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
		if err != nil {
			return nil, refuse("Nothing was edited: %s cannot be read (%s).", p, why(err))
		}
		text, err := spliced(old, edits[p])
		if err != nil {
			return nil, refuse("Nothing was edited: %s changed since its facts were read (%v); build and ask again.", p, err)
		}
		out = append(out, fileChange{path: p, to: dst, old: old, text: text})
	}
	for p, text := range creates {
		out = append(out, fileChange{to: p, text: []byte(text)})
	}
	return out, nil
}

// spliced is b with edits (byte columns; an edit may span lines) applied. In a file whose lines all
// end in CRLF, a line an edit writes ends in CRLF too.
func spliced(b []byte, edits []Edit) ([]byte, error) {
	if len(edits) == 0 {
		return b, nil
	}
	crlf := allCRLF(b)
	starts := lineStarts(b)
	type at struct {
		s, t int
		e    Edit
	}
	var es []at
	for _, e := range edits {
		s, ok1 := offsetOf(b, starts, e.Span.Start)
		t, ok2 := offsetOf(b, starts, e.Span.End)
		if !ok1 || !ok2 || t < s {
			return nil, fmt.Errorf("line %d is past the end", e.Span.Start.Line)
		}
		if string(b[s:t]) != e.Old {
			return nil, fmt.Errorf("line %d no longer reads %q at column %d", e.Span.Start.Line, e.Old, e.Span.Start.Col)
		}
		es = append(es, at{s, t, e})
	}
	// Right to left, so earlier offsets hold.
	slices.SortStableFunc(es, func(x, y at) int { return y.s - x.s })
	out := slices.Clone(b)
	for i, x := range es {
		if i > 0 && x.t > es[i-1].s {
			return nil, fmt.Errorf("line %d: overlapping edits", x.e.Span.Start.Line)
		}
		text := x.e.New
		if crlf {
			text = toCRLF(text)
		}
		out = append(out[:x.s:x.s], append([]byte(text), out[x.t:]...)...)
	}
	return out, nil
}

// allCRLF reports whether b has lines and every one of them ends in CRLF.
func allCRLF(b []byte) bool {
	n := bytes.Count(b, []byte("\n"))
	return n > 0 && bytes.Count(b, []byte("\r\n")) == n
}

// toCRLF is s with each LF that ends a line without CR ending it in CRLF.
func toCRLF(s string) string {
	if !strings.Contains(s, "\n") {
		return s
	}
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' && (i == 0 || s[i-1] != '\r') {
			sb.WriteByte('\r')
		}
		sb.WriteByte(s[i])
	}
	return sb.String()
}

// lineStarts is the byte offset each line of b starts at.
func lineStarts(b []byte) []int {
	out := []int{0}
	for i, c := range b {
		if c == '\n' {
			out = append(out, i+1)
		}
	}
	return out
}

// offsetOf is the byte offset of p (1-based line, 1-based byte column) in b.
func offsetOf(b []byte, starts []int, p graph.Pos) (int, bool) {
	if p.Line < 1 || p.Line > len(starts) || p.Col < 1 {
		return 0, false
	}
	o := starts[p.Line-1] + p.Col - 1
	end := len(b)
	if p.Line < len(starts) {
		end = starts[p.Line] // the line's newline is its last byte
	}
	if o > end {
		return 0, false
	}
	return o, true
}

// posOf is the position of byte offset o in b (1-based line, 1-based byte column).
func posOf(starts []int, o int) graph.Pos {
	i, found := slices.BinarySearch(starts, o)
	if !found {
		i--
	}
	return graph.Pos{Line: i + 1, Col: o - starts[i] + 1}
}

// pending is what the last rename left to apply: its candidates, kept for also and for the same
// call made again.
type pending struct {
	Address    string      `json:"address"`
	To         string      `json:"to"`
	Candidates []Candidate `json:"candidates,omitempty"`
	Applied    []string    `json:"applied,omitempty"`
	Said       []string    `json:"said,omitempty"`
	At         time.Time   `json:"at"`
	// Anchor says the rename was an anchor's: its candidates are applied without a build.
	Anchor bool `json:"anchor,omitempty"`
}

func readPending(dir string) *pending {
	b, err := os.ReadFile(filepath.Join(dir, "pending.json"))
	if err != nil {
		return nil
	}
	var p pending
	if json.Unmarshal(b, &p) != nil {
		return nil
	}
	return &p
}

// pend keeps p, the candidates a refactoring left, for a later also, and as its answer's record.
func (e *call) pend(dir string, p *pending) error {
	e.listed = p.Candidates
	return writePending(dir, p)
}

// again is the answer to a refactoring asked again (pending.again), its record listing what is left.
func (e *call) again(p *pending, form callform.Form) string {
	e.listed = p.Candidates
	return p.again(form)
}

func writePending(dir string, p *pending) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return cas.WriteFileAtomic(filepath.Join(dir, "pending.json"), b, 0o600)
}

// again is the answer to a rename made again after it was made: what it said, and what is left.
func (p *pending) again(form callform.Form) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Already renamed %s to %s; this call changed nothing.", p.Address, p.To)
	if len(p.Applied) > 0 {
		b.WriteString(" Applied since: " + strings.Join(p.Applied, ",") + ".")
	}
	b.WriteByte('\n')
	for _, l := range p.Said {
		if strings.HasPrefix(l, "  c") || strings.HasPrefix(l, "Matched by name") || strings.HasPrefix(l, "Left as written") || strings.HasPrefix(l, "In strings") {
			continue
		}
		b.WriteString(l + "\n")
	}
	work := slices.DeleteFunc(slices.Clone(p.Candidates), isProse)
	if len(work) == 0 {
		b.WriteString("It left nothing to apply.\n")
	} else {
		b.WriteString("Left to apply with " + form.AlsoName() + ":\n")
		for _, l := range candidateItems(work) {
			b.WriteString(l + "\n")
		}
	}
	if prose := slices.DeleteFunc(slices.Clone(p.Candidates), func(c Candidate) bool { return !isProse(c) }); len(prose) > 0 {
		b.WriteString(proseLine(prose, false, form) + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}
