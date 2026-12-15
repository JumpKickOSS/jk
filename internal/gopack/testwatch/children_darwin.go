package testwatch

import (
	"bytes"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// children are parent's child processes, from the kernel's process table: each one's parent from
// kern.proc.all, its executable's path from kern.procargs2 (the process name the table keeps is
// cut at 16 bytes).
func children(parent int) ([]child, error) {
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, err
	}
	var out []child
	for _, p := range procs {
		if int(p.Eproc.Ppid) != parent {
			continue
		}
		pid := int(p.Proc.P_pid)
		args, err := unix.SysctlRaw("kern.procargs2", pid)
		if err != nil || len(args) < 4 {
			continue
		}
		// argc (an int32), then the executable's path, NUL-terminated.
		exe := args[4:]
		if i := bytes.IndexByte(exe, 0); i >= 0 {
			exe = exe[:i]
		}
		out = append(out, child{pid: pid, name: filepath.Base(string(exe))})
	}
	return out, nil
}
