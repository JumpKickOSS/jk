package e2e

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// processTable is every process, from a snapshot of the system's.
func processTable() []procEntry {
	h, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(h)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	var rows []procEntry
	for err = windows.Process32First(h, &e); err == nil; err = windows.Process32Next(h, &e) {
		rows = append(rows, procEntry{pid: int(e.ProcessID), ppid: int(e.ParentProcessID), comm: windows.UTF16ToString(e.ExeFile[:])})
	}
	return rows
}
