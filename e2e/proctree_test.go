package e2e

// procEntry is one process of the process table: its pid, parent and executable name.
type procEntry struct {
	pid, ppid int
	comm      string
}

// descendants are the processes below pid (none where processTable reads nothing).
func descendants(pid int) []procEntry {
	kids := map[int][]procEntry{}
	for _, p := range processTable() {
		if p.pid != p.ppid {
			kids[p.ppid] = append(kids[p.ppid], p)
		}
	}
	var out []procEntry
	seen := map[int]bool{pid: true}
	for queue := []int{pid}; len(queue) > 0; queue = queue[1:] {
		for _, k := range kids[queue[0]] {
			if !seen[k.pid] {
				seen[k.pid] = true
				out = append(out, k)
				queue = append(queue, k.pid)
			}
		}
	}
	return out
}
