package e2e

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// processTable is every process, from /proc.
func processTable() []procEntry {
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
		rows = append(rows, procEntry{pid: pid, ppid: ppid, comm: s[open+1 : end]})
	}
	return rows
}
