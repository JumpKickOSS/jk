package e2e

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// markedPIDs are the processes whose environment or command line names one of markers (Linux:
// /proc; another user's processes are not readable and never match).
func markedPIDs(markers []string) []int {
	ents, _ := os.ReadDir("/proc")
	var out []int
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == os.Getpid() {
			continue
		}
		env, _ := os.ReadFile(filepath.Join("/proc", e.Name(), "environ"))
		cmd, _ := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
		for _, m := range markers {
			if m != "" && (bytes.Contains(env, []byte(m)) || bytes.Contains(cmd, []byte(m))) {
				out = append(out, pid)
				break
			}
		}
	}
	return out
}

// procName is a process's command name (/proc/<pid>/comm), or "?".
func procName(pid int) string {
	b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "comm"))
	if err != nil {
		return "?"
	}
	return strings.TrimSpace(string(b))
}
