package proc

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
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
	return processAlive(pid, signal0, statFields)
}

func signal0(pid int) error { return syscall.Kill(pid, 0) }

// processAlive is ProcessAlive over its two probes. A zombie answers the signal and its stat says
// "Z"; one its parent reaps between the probes answers the signal and then has no stat: it is
// gone, not alive, unless it still answers (a stat this process may not read). Taken as alive,
// such a group leader made the reaper skip what a dead daemon's child left in its group (a
// zombie the user's service manager reaps late under load: "reaped 0 groups; grandchild alive").
func processAlive(pid int, signal func(int) error, stat func(int) ([]string, string, bool)) bool {
	answers := func() bool {
		err := signal(pid)
		return err == nil || errors.Is(err, syscall.EPERM)
	}
	if !answers() {
		return false
	}
	if _, state, ok := stat(pid); ok {
		return state != "Z"
	}
	return answers()
}

// startWord is pid's start in clock ticks since the boot, after the space its number counts in
// (spaceIn): "" when unknown. Both stand still when the clock is stepped (a VM's resume, WSL after
// the host slept), as the boot time ProcessStart adds the ticks to does not.
func startWord(pid int) string { return startWordIn("/proc", ownSpace(), pid) }

// ownSpace is this process's space, which it never leaves.
var ownSpace = sync.OnceValue(func() string { return spaceIn("/proc") })

// spaceIn names the processes proc shows, whose pids are apart from every other's: the boot's id,
// the PID namespace's number and the start of its first process, for the kernel gives the number
// of a namespace that is gone to a new one. "" when unknown.
func spaceIn(proc string) string {
	boot, err := os.ReadFile(filepath.Join(proc, "sys/kernel/random/boot_id"))
	if err != nil {
		return ""
	}
	ns, _ := os.Readlink(filepath.Join(proc, "self/ns/pid")) // "pid:[4026531836]"
	first := "0"
	if f := statOf(proc, 1); len(f) >= 20 {
		first = f[19]
	}
	return strings.ReplaceAll(strings.TrimSpace(string(boot)), "-", "") + "." + strings.Trim(ns, "pid:[]") + "." + first
}

// statOf is /proc/<pid>/stat's fields after the command name (statFields); nil when unreadable.
func statOf(proc string, pid int) []string {
	b, err := os.ReadFile(filepath.Join(proc, strconv.Itoa(pid), "stat"))
	if err != nil {
		return nil
	}
	fields, _, _ := parseStat(string(b))
	return fields
}

func startWordIn(proc, space string, pid int) string {
	if fields := statOf(proc, pid); space != "" && len(fields) >= 20 {
		return space + "." + fields[19]
	}
	return ""
}

// ProcessStart reports when pid started, by the clock as it is now set.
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
