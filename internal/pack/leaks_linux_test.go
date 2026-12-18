package pack

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
)

// toyProcesses is the pids of the live processes started for the workspace whose toy log is log:
// its toy hosts and workers carry JK_TOY_LOG=log in their environment. Exited children not yet
// reaped (zombies) are not counted.
func toyProcesses(log string) []int {
	want := []byte("JK_TOY_LOG=" + log + "\x00")
	dirs, _ := filepath.Glob("/proc/[0-9]*")
	var out []int
	for _, d := range dirs {
		pid, err := strconv.Atoi(filepath.Base(d))
		if err != nil || pid == os.Getpid() {
			continue
		}
		env, err := os.ReadFile(filepath.Join(d, "environ"))
		if err != nil || !bytes.Contains(env, want) {
			continue
		}
		if stat, err := os.ReadFile(filepath.Join(d, "stat")); err == nil {
			// The state follows the parenthesised command name.
			if i := bytes.LastIndexByte(stat, ')'); i >= 0 && i+2 < len(stat) && stat[i+2] == 'Z' {
				continue
			}
		}
		out = append(out, pid)
	}
	return out
}
