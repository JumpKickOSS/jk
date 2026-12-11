package proc

import (
	"os/exec"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

// prepareBatch makes cmd run a batch file as the command interpreter with a command line built by
// its rules, or makes cmd fail to start when an argument cannot be passed. Anything that is not
// a batch file is left alone.
func prepareBatch(cmd *exec.Cmd) {
	if cmd.Err != nil || cmd.Path == "" || cmd.SysProcAttr != nil && cmd.SysProcAttr.CmdLine != "" {
		return
	}
	script := cmd.Path
	if !filepath.IsAbs(script) && cmd.Dir != "" {
		script = filepath.Join(cmd.Dir, script)
	}
	if filepath.Ext(script) == "" {
		// As Start would: a path without an extension is tried with each of PATHEXT's.
		if p, err := exec.LookPath(script); err == nil {
			script = p
		}
	}
	if !IsBatch(script) {
		return
	}
	if abs, err := filepath.Abs(script); err == nil {
		script = abs
	}
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		cmd.Err = err
		return
	}
	interp := filepath.Join(sys, "cmd.exe")
	line, err := BatchCommandLine(interp, script, cmd.Args[1:])
	if err != nil {
		cmd.Err = err
		return
	}
	cmd.Path = interp
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CmdLine = line
}
