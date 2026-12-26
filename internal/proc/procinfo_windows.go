package proc

import (
	"os"
	"strconv"
	"time"

	"golang.org/x/sys/windows"
)

// stillActive is STILL_ACTIVE, the exit code GetExitCodeProcess reports for a running process.
const stillActive = 259

func selfPID() int { return os.Getpid() }

// ProcessAlive reports whether pid names a live process.
func ProcessAlive(pid int) bool {
	if pid <= 0 || pid > pidMax {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		// A process we may not open still exists.
		return err == windows.ERROR_ACCESS_DENIED
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == stillActive
}

// startWord is pid's creation time in nanoseconds, as the system noted it when the process
// started; "" when unknown.
func startWord(pid int) string {
	t, ok := ProcessStart(pid)
	if !ok {
		return ""
	}
	return strconv.FormatInt(t.UnixNano(), 10)
}

// ProcessStart reports when pid started.
func ProcessStart(pid int) (time.Time, bool) {
	if pid <= 0 || pid > pidMax {
		return time.Time{}, false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return time.Time{}, false
	}
	defer windows.CloseHandle(h)
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return time.Time{}, false
	}
	return time.Unix(0, created.Nanoseconds()), true
}

// killTree terminates pid. Its descendants are not reachable from a pid alone; a worker this
// package started sits in a job object that kills them when the job's last handle closes.
func killTree(pid int) error {
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return windows.TerminateProcess(h, 1)
}

// groupsSupported: a child's tree is a job object that dies with this process; nothing is
// recorded for a successor to reap.
const groupsSupported = false

func killGroup(int) bool { return false }

// ownSpace is "": the processes of this OS see each other by one set of numbers.
func ownSpace() string { return "" }
