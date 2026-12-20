package main

import (
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"unsafe"

	"golang.org/x/sys/windows"
)

// runHome runs the home's jk exe as a child, given argv (argv[0] kept: jkx stays jkx) and this process's environment,
// on this process's streams, and returns its exit code: Windows has no exec. The child is in a job
// object that kills it when this process ends (the job's last handle is this process's, never
// closed), and only it: a process it starts (its daemon) is not held by the job. A Ctrl-C reaches
// both, as they share the console: this process ignores it and waits for the child's answer.
func runHome(exe string, argv []string) (int, error) {
	cmd := exec.Command(exe)
	cmd.Args = append([]string{argv[0]}, argv[1:]...)
	cmd.Env = os.Environ()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	ints := make(chan os.Signal, 1)
	signal.Notify(ints, os.Interrupt)
	defer signal.Stop(ints)
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	holdChild(cmd.Process.Pid)
	err := cmd.Wait()
	var ee *exec.ExitError
	switch {
	case errors.As(err, &ee):
		return ee.ExitCode(), nil
	case cmd.ProcessState != nil:
		return cmd.ProcessState.ExitCode(), nil
	}
	return 1, err
}

// holdChild puts process pid in a job that kills it when this process ends, letting what it
// starts break away silently. A failure leaves the child unheld (it outlives a killed parent).
func holdChild(pid int) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(job)
		return
	}
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		windows.CloseHandle(job)
		return
	}
	defer windows.CloseHandle(h)
	if err := windows.AssignProcessToJobObject(job, h); err != nil {
		windows.CloseHandle(job)
	}
}
