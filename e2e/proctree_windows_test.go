package e2e

import (
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"jumpkick.build/jk/internal/proc"
)

// processTable is every process, from a snapshot of the system's, with each one's creation time
// (zero for one this test may not open), and the instant before the snapshot: a process created
// after it holds the pid of one that exited since, not the one the snapshot listed.
func processTable() ([]procEntry, time.Time) {
	taken := time.Now()
	h, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, taken
	}
	defer windows.CloseHandle(h)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	var rows []procEntry
	for err = windows.Process32First(h, &e); err == nil; err = windows.Process32Next(h, &e) {
		created, _ := proc.ProcessStart(int(e.ProcessID))
		rows = append(rows, procEntry{pid: int(e.ProcessID), ppid: int(e.ParentProcessID), comm: windows.UTF16ToString(e.ExeFile[:]), created: created, start: proc.OwnerOf(int(e.ProcessID)).Start})
	}
	return rows, taken
}
