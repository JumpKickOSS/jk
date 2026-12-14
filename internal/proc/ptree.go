package proc

import "time"

// Entry is one row of a snapshot of the process table: a process, the parent its row names and
// when it was created (zero when it could not be read).
type Entry struct {
	PID, PPID int
	Created   time.Time
}

// TreeOf is root and every process below it in snapshot ps, root first, then breadth first. A row
// names a parent by pid alone, and on Windows a process keeps its parent's pid after that parent
// has exited, when the pid may be given to a new process: the row of a process that outlived its
// parent then names whichever process holds the pid now. So a process is taken as a child of the
// process its row names only when both creation times are known and it was created no earlier
// than that parent, and, when taken is not zero (the instant the snapshot was taken), no later
// than taken: a pid reused after the snapshot names a process that was not in it. A root whose
// creation time is unknown, or that is not in ps, has no tree: nil.
func TreeOf(root int, ps []Entry, taken time.Time) []int {
	created := map[int]time.Time{}
	kids := map[int][]Entry{}
	for _, p := range ps {
		if p.Created.IsZero() || (!taken.IsZero() && p.Created.After(taken)) {
			continue
		}
		created[p.PID] = p.Created
		if p.PID != p.PPID {
			kids[p.PPID] = append(kids[p.PPID], p)
		}
	}
	if _, ok := created[root]; !ok {
		return nil
	}
	out := []int{root}
	seen := map[int]bool{root: true}
	for i := 0; i < len(out); i++ {
		parent := out[i]
		for _, k := range kids[parent] {
			if seen[k.PID] || k.Created.Before(created[parent]) {
				continue
			}
			seen[k.PID] = true
			out = append(out, k.PID)
		}
	}
	return out
}
