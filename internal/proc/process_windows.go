package proc

import (
	"os"
	"os/exec"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// sysProc puts the child in a job object, so its whole tree can be terminated at once and dies
// with this process (the job kills what it holds when its last handle closes, unless the spec
// keeps descendants). The child starts before it is assigned, so a grandchild it spawns in that
// first instant escapes the job: os/exec does not expose a suspended start.
type sysProc struct {
	mu        sync.Mutex
	job       windows.Handle
	proc      windows.Handle // the child's: while it is open the OS gives its pid to no other process
	pid       int            // 0 once released
	keep      bool
	peakBytes int64 // the job's peak, read at release
}

func newSysProc(cmd *exec.Cmd, keep bool) *sysProc {
	// A group of its own lets a console break reach the child and not this process. The command
	// line a batch file was given (prepareBatch) stays.
	creationFlags(cmd, windows.CREATE_NEW_PROCESS_GROUP)
	return &sysProc{keep: keep}
}

func (s *sysProc) afterStart(pid int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pid = pid
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return
	}
	if !s.keep {
		var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
		info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
		_, _ = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
			uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	}
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		windows.CloseHandle(job)
		return
	}
	s.proc = h
	if err := windows.AssignProcessToJobObject(job, h); err != nil {
		windows.CloseHandle(job)
		return
	}
	s.job = job
	registerJob(pid, s)
}

// terminate sends a console break to the child's group. One on a console of its own (console.go) does not get it;
// the kill after the grace then ends it.
func (s *sysProc) terminate() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pid > 0 {
		_ = windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(s.pid))
	}
}

// awaitExit blocks until the child has ended; false when it has no handle to wait on. The handle is
// closed by release, which only wait calls, after this.
func (s *sysProc) awaitExit() bool {
	s.mu.Lock()
	h := s.proc
	s.mu.Unlock()
	if h == 0 {
		return false
	}
	ev, err := windows.WaitForSingleObject(h, windows.INFINITE)
	return err == nil && ev == windows.WAIT_OBJECT_0
}

// reaped: os/exec's wait closed its handle of the child, and there was none here to keep the pid
// from reuse, so only the job is ended from now on.
func (s *sysProc) reaped() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.proc == 0 {
		s.pid = 0
	}
}

func (s *sysProc) kill() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job != 0 {
		_ = windows.TerminateJobObject(s.job, 1)
		return
	}
	if s.pid > 0 {
		_ = killTree(s.pid)
	}
}

// release lets go of the job, the handle and the pid: nothing is signalled or ended after it.
func (s *sysProc) release() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job != 0 {
		s.peakBytes = jobPeak(s.job)
		forgetJob(s.pid, s)
		windows.CloseHandle(s.job)
		s.job = 0
	}
	if s.proc != 0 {
		windows.CloseHandle(s.proc)
		s.proc = 0
	}
	s.pid = 0
}

// peak is the job's peak committed memory, the whole tree's.
func (s *sysProc) peak(*os.ProcessState) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.peakBytes
}

func jobPeak(job windows.Handle) int64 {
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	err := windows.QueryInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil)
	if err != nil {
		return 0
	}
	return int64(info.PeakJobMemoryUsed)
}

func signalName(*os.ProcessState) string { return "" }
