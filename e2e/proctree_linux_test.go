package e2e

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/proc"
)

// processTable is every process, from /proc, and no instant bounding their creation times: a
// start read from /proc is rounded to the boot time's whole second, and a Linux parent pid is
// never stale (an orphan is reparented).
func processTable() ([]procEntry, time.Time) {
	ents, _ := os.ReadDir("/proc")
	var rows []procEntry
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join("/proc", e.Name(), "stat"))
		if err != nil {
			continue
		}
		// pid (comm) state ppid ...: comm may hold spaces and parentheses.
		s := string(b)
		open, end := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
		if open < 0 || end < open {
			continue
		}
		f := strings.Fields(s[end+1:])
		if len(f) < 2 {
			continue
		}
		ppid, _ := strconv.Atoi(f[1])
		created, _ := proc.ProcessStart(pid)
		rows = append(rows, procEntry{pid: pid, ppid: ppid, comm: s[open+1 : end], created: created, start: proc.OwnerOf(pid).Start})
	}
	return rows, time.Time{}
}
