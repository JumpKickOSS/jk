package testwatch

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// children are parent's child processes, from a snapshot of the process table: each one's parent
// and executable's name.
func children(parent int) ([]child, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	var out []child
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if int(e.ParentProcessID) == parent && int(e.ProcessID) != parent {
			out = append(out, child{pid: int(e.ProcessID), name: windows.UTF16ToString(e.ExeFile[:])})
		}
	}
	return out, nil
}
