package proc

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// clockTicks is USER_HZ. Reading it needs sysconf, which needs cgo; every Linux ABI Go supports
// reports 100.
const clockTicks = 100

func selfPID() int { return os.Getpid() }

// ProcessAlive reports whether pid names a live process. A zombie is not alive.
func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	if err := syscall.Kill(pid, 0); err != nil && !errors.Is(err, syscall.EPERM) {
		return false
	}
	_, state, ok := statFields(pid)
	return !ok || state != "Z"
}

// ProcessStart reports when pid started.
func ProcessStart(pid int) (time.Time, bool) {
	fields, _, ok := statFields(pid)
	if !ok || len(fields) < 20 {
		return time.Time{}, false
	}
	ticks, err := strconv.ParseInt(fields[19], 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	boot, ok := bootTime()
	if !ok {
		return time.Time{}, false
	}
	return boot.Add(time.Duration(ticks) * time.Second / clockTicks), true
}

// statFields splits /proc/<pid>/stat after the command name: fields[0] is the state (field 3).
func statFields(pid int) ([]string, string, bool) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return nil, "", false
	}
	return parseStat(string(b))
}

func parseStat(text string) ([]string, string, bool) {
	i := strings.LastIndexByte(text, ')')
	if i < 0 {
		return nil, "", false
	}
	f := strings.Fields(text[i+1:])
	if len(f) == 0 {
		return nil, "", false
	}
	return f, f[0], true
}

func bootTime() (time.Time, bool) {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return time.Time{}, false
	}
	for _, line := range strings.Split(string(b), "\n") {
		if rest, ok := strings.CutPrefix(line, "btime "); ok {
			s, err := strconv.ParseInt(strings.TrimSpace(rest), 10, 64)
			if err == nil {
				return time.Unix(s, 0), true
			}
		}
	}
	return time.Time{}, false
}
