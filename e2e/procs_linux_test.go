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

// isDaemon reports whether pid is a daemon: jk's `daemon run` role (its process name is jk's).
func isDaemon(pid int) bool {
	b, _ := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cmdline"))
	argv := strings.Split(strings.TrimRight(string(b), "\x00"), "\x00")
	return len(argv) >= 3 && argv[1] == "daemon" && argv[2] == "run"
}

// procCmdline is a process's command line, its arguments joined by spaces; "" when unreadable.
func procCmdline(pid int) string {
	b, _ := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cmdline"))
	return strings.TrimSpace(string(bytes.ReplaceAll(b, []byte{0}, []byte{' '})))
}
