package proc

import (
	"os"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// sysProc puts the child in a job object, so its whole tree can be terminated at once and dies
// with this process (the job kills what it holds when its last handle closes, unless the spec
// keeps descendants). The child starts before it is assigned, so a grandchild it spawns in that
// first instant escapes the job: os/exec does not expose a suspended start.
type sysProc struct {
	mu   sync.Mutex
	job  windows.Handle
	pid  int
	keep bool
}

func newSysProc(cmd *exec.Cmd, keep bool) *sysProc {
	// A group of its own lets a console break reach the child and not this process. The command
	// line a batch file was given (prepareBatch) stays.
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NEW_PROCESS_GROUP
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
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		windows.CloseHandle(job)
		return
	}
	defer windows.CloseHandle(h)
	if err := windows.AssignProcessToJobObject(job, h); err != nil {
		windows.CloseHandle(job)
		return
	}
	s.job = job
	registerJob(pid, s)
}

// terminate sends a console break to the child's group. A child without this console ignores it;
// the kill after the grace then ends it.
func (s *sysProc) terminate() {
	s.mu.Lock()
	pid := s.pid
	s.mu.Unlock()
	if pid > 0 {
		_ = windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(pid))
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

func (s *sysProc) release() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job != 0 {
		forgetJob(s.pid, s)
		windows.CloseHandle(s.job)
		s.job = 0
	}
}

// peak is the job's peak committed memory, the whole tree's.
func (s *sysProc) peak(*os.ProcessState) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job == 0 {
		return 0
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	err := windows.QueryInformationJobObject(s.job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil)
	if err != nil {
		return 0
	}
	return int64(info.PeakJobMemoryUsed)
}

func signalName(*os.ProcessState) string { return "" }
