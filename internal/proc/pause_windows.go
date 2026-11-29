package proc

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procSuspendThread = windows.NewLazySystemDLL("kernel32.dll").NewProc("SuspendThread")

// Pause suspends every thread of pid and of its descendants (by parent pid, from a snapshot of
// the processes): Windows has no stop signal. A descendant started after the snapshot is not
// reached. Vetted, not run.
func Pause(pid int) error { return eachThread(pid, suspendThread) }

// Continue resumes the threads Pause suspended.
func Continue(pid int) error {
	return eachThread(pid, func(h windows.Handle) error { _, err := windows.ResumeThread(h); return err })
}

func suspendThread(h windows.Handle) error {
	r, _, err := procSuspendThread.Call(uintptr(h))
	if int32(r) == -1 {
		return err
	}
	return nil
}

// eachThread applies f to every thread of pid's tree.
func eachThread(pid int, f func(windows.Handle) error) error {
	if pid <= 0 {
		return errors.New("proc: no pid")
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS|windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snap)
	children := map[uint32][]uint32{}
	pe := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err := windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		children[pe.ParentProcessID] = append(children[pe.ParentProcessID], pe.ProcessID)
	}
	tree := map[uint32]bool{}
	stack := []uint32{uint32(pid)}
	for len(stack) > 0 {
		p := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if tree[p] {
			continue
		}
		tree[p] = true
		stack = append(stack, children[p]...)
	}
	var first error
	te := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	for err := windows.Thread32First(snap, &te); err == nil; err = windows.Thread32Next(snap, &te) {
		if !tree[te.OwnerProcessID] {
			continue
		}
		h, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, te.ThreadID)
		if err != nil {
			first = errors.Join(first, err)
			continue
		}
		if err := f(h); err != nil && first == nil {
			first = err
		}
		windows.CloseHandle(h)
	}
	return first
}
