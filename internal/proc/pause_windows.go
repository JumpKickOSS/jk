package proc

import (
	"errors"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	procSuspendThread        = kernel32.NewProc("SuspendThread")
	procIsProcessInJob       = kernel32.NewProc("IsProcessInJob")
	procGetProcessIdOfThread = kernel32.NewProc("GetProcessIdOfThread")
)

// Pause suspends every thread of pid's tree: Windows has no stop signal. A process this package
// started is in a job object of its own (sysProc), and its tree is the job's processes: the job
// holds every descendant (bar one started in the instant before the child joined it), and nothing
// else. Any other pid's tree is found by parent pid in a snapshot of the processes, a child taken
// only when created after its parent (TreeOf), since Windows keeps a dead parent's pid in its
// children's rows and hands that pid to new processes. A process started after the job was read
// or the snapshot taken is not reached.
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

// jobs maps the pid of a child this package started to its sysProc while that holds a job.
var jobs struct {
	mu sync.Mutex
	of map[int]*sysProc
}

func registerJob(pid int, s *sysProc) {
	jobs.mu.Lock()
	defer jobs.mu.Unlock()
	if jobs.of == nil {
		jobs.of = map[int]*sysProc{}
	}
	jobs.of[pid] = s
}

func forgetJob(pid int, s *sysProc) {
	jobs.mu.Lock()
	defer jobs.mu.Unlock()
	if jobs.of[pid] == s {
		delete(jobs.of, pid)
	}
}

func jobOf(pid int) *sysProc {
	jobs.mu.Lock()
	defer jobs.mu.Unlock()
	return jobs.of[pid]
}

// eachThread applies f to every thread of pid's tree. Each process of the tree is held open while
// its threads are reached, so its pid names it throughout; a thread is reached only when its
// handle says it belongs to that process, so a thread id reused meanwhile is not.
func eachThread(pid int, f func(windows.Handle) error) error {
	if pid <= 0 || pid > pidMax {
		return errors.New("proc: no pid")
	}
	held, err := treeHandles(pid)
	defer func() {
		for _, h := range held {
			windows.CloseHandle(h)
		}
	}()
	if err != nil {
		return err
	}
	if len(held) == 0 {
		return errors.New("proc: no such process")
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snap)
	var first error
	te := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	for err := windows.Thread32First(snap, &te); err == nil; err = windows.Thread32Next(snap, &te) {
		if _, ok := held[te.OwnerProcessID]; !ok {
			continue
		}
		h, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME|windows.THREAD_QUERY_LIMITED_INFORMATION, false, te.ThreadID)
		if err != nil {
			continue // exited since the snapshot
		}
		if owner, _, _ := procGetProcessIdOfThread.Call(uintptr(h)); uint32(owner) == te.OwnerProcessID {
			if err := f(h); err != nil && first == nil {
				first = err
			}
		}
		windows.CloseHandle(h)
	}
	return first
}

// treeHandles opens every process of pid's tree: the job's processes when pid is a child this
// package started and holds a job for, else the tree TreeOf finds in a snapshot.
func treeHandles(pid int) (map[uint32]windows.Handle, error) {
	if s := jobOf(pid); s != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.job != 0 {
			return jobHandles(s.job), nil
		}
	}
	return walkHandles(pid)
}

// jobHandles opens the processes in job, each confirmed in it once open (a pid listed may have
// exited and gone to another process before it was opened).
func jobHandles(job windows.Handle) map[uint32]windows.Handle {
	held := map[uint32]windows.Handle{}
	for _, p := range jobPIDs(job) {
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, p)
		if err != nil {
			continue
		}
		var in int32
		if r, _, _ := procIsProcessInJob.Call(uintptr(h), uintptr(job), uintptr(unsafe.Pointer(&in))); r == 0 || in == 0 {
			windows.CloseHandle(h)
			continue
		}
		held[p] = h
	}
	return held
}

// walkHandles opens the processes of pid's tree by parent pid. Every process in the snapshot is
// opened to read its creation time (one that cannot be opened is not taken), and those outside
// the tree are closed again.
func walkHandles(pid int) (map[uint32]windows.Handle, error) {
	// Read before the snapshot: a process created later, which may hold the pid of one in the
	// snapshot that has exited since, is not taken for it (nor is one created in between).
	taken := time.Now()
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)
	open := map[uint32]windows.Handle{}
	var ps []Entry
	pe := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err := windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pe.ProcessID)
		if err != nil {
			continue
		}
		var created, exited, kernel, user windows.Filetime
		if windows.GetProcessTimes(h, &created, &exited, &kernel, &user) != nil {
			windows.CloseHandle(h)
			continue
		}
		open[pe.ProcessID] = h
		ps = append(ps, Entry{PID: int(pe.ProcessID), PPID: int(pe.ParentProcessID), Created: time.Unix(0, created.Nanoseconds())})
	}
	held := map[uint32]windows.Handle{}
	for _, p := range TreeOf(pid, ps, taken) {
		held[uint32(p)] = open[uint32(p)]
		delete(open, uint32(p))
	}
	for _, h := range open {
		windows.CloseHandle(h)
	}
	return held, nil
}
