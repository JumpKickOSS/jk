package proc

import (
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The daemon's own job object (holdTree): every process it starts from then on is in it, with its
// descendants, whether started through this package or not (a go command that go/packages runs,
// the compiles that go command starts). A process ended by TerminateProcess leaves its children
// running on Windows, and a running process's working directory cannot be removed: the go
// command a cancelled listing killed left its compiles holding the module's directory after the
// daemon had stopped. endTree ends what is left before the daemon stops; the job's kill on close
// ends it when the daemon dies without stopping.
var tree struct {
	mu  sync.Mutex
	job windows.Handle
}

// treeStopWait bounds endTree's wait for what it ended to exit.
const treeStopWait = 10 * time.Second

// holdTree puts this process in a job of its own that kills what it holds when its last handle
// closes: the handle is never closed here, so that is when this process exits. A job is nested in
// the one this process is already in, if any.
func holdTree() error {
	tree.mu.Lock()
	defer tree.mu.Unlock()
	if tree.job != 0 {
		return nil
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(job)
		return err
	}
	if err := windows.AssignProcessToJobObject(job, windows.CurrentProcess()); err != nil {
		windows.CloseHandle(job)
		return err
	}
	tree.job = job
	return nil
}

// endTree terminates every process in this process's job but itself, and waits for them to exit
// (their handles, a working directory among them, closed), again for what they started meanwhile.
func endTree() {
	tree.mu.Lock()
	defer tree.mu.Unlock()
	if tree.job == 0 {
		return
	}
	self := uint32(windows.GetCurrentProcessId())
	deadline := time.Now().Add(treeStopWait)
	for time.Now().Before(deadline) {
		var hs []windows.Handle
		for _, pid := range jobPIDs(tree.job) {
			if pid == self {
				continue
			}
			h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, pid)
			if err != nil {
				continue // gone already
			}
			_ = windows.TerminateProcess(h, 1)
			hs = append(hs, h)
		}
		if len(hs) == 0 {
			return
		}
		for _, h := range hs {
			left := time.Until(deadline)
			if left > 0 {
				_, _ = windows.WaitForSingleObject(h, uint32(left/time.Millisecond))
			}
			windows.CloseHandle(h)
		}
	}
}

// jobPIDs lists the processes in job (JOBOBJECT_BASIC_PROCESS_ID_LIST: two ULONGs, then the
// ids as ULONG_PTRs).
func jobPIDs(job windows.Handle) []uint32 {
	const head = 8
	word := unsafe.Sizeof(uintptr(0))
	for n := 64; n <= 1<<16; n *= 4 {
		buf := make([]byte, head+uintptr(n)*word)
		err := windows.QueryInformationJobObject(job, windows.JobObjectBasicProcessIdList,
			uintptr(unsafe.Pointer(&buf[0])), uint32(len(buf)), nil)
		if err == windows.ERROR_MORE_DATA {
			continue
		}
		if err != nil {
			return nil
		}
		listed := *(*uint32)(unsafe.Pointer(&buf[4]))
		pids := make([]uint32, 0, listed)
		for i := uintptr(0); i < uintptr(listed); i++ {
			pids = append(pids, uint32(*(*uintptr)(unsafe.Pointer(&buf[head+i*word]))))
		}
		return pids
	}
	return nil
}
