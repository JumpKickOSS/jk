package ledger

import "strings"

// Journal is a free-text log of what happened. It is not the ledger: its Post takes a line.
type Journal struct {
	lines []string
}

// Post appends one line to the journal.
func (j *Journal) Post(line string) {
	j.lines = append(j.lines, strings.TrimSpace(line))
}

// Lines returns the journal's lines.
func (j *Journal) Lines() []string {
	return append([]string(nil), j.lines...)
}
