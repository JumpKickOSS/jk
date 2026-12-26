package e2e

import (
	"time"

	"jumpkick.build/jk/internal/proc"
)

// procEntry is one process of the process table: its pid, parent, executable name, creation time
// (zero when unknown) and start (proc.Owner.Start).
type procEntry struct {
	pid, ppid int
	comm      string
	created   time.Time
	start     string
}

// owner names the process this entry read, so a pid reused since is not taken for it.
func (p procEntry) owner() proc.Owner {
	return proc.Owner{PID: p.pid, Start: p.start}
}

// descendants are the processes below pid (none where processTable reads nothing), by the
// product's rule (proc.TreeOf): a process whose creation time is unknown, or that is older than
// the parent its row names (on Windows, a row keeps a dead parent's pid, which a later process may
// hold), is not below it.
func descendants(pid int) []procEntry {
	rows, taken := processTable()
	ps := make([]proc.Entry, len(rows))
	byPID := map[int]procEntry{}
	for i, r := range rows {
		ps[i] = proc.Entry{PID: r.pid, PPID: r.ppid, Created: r.created}
		byPID[r.pid] = r
	}
	var out []procEntry
	for _, p := range proc.TreeOf(pid, ps, taken) {
		if p != pid {
			out = append(out, byPID[p])
		}
	}
	return out
}
