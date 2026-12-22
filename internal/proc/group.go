package proc

import (
	"os"
	"os/exec"
)

// OwnGroup has cmd (made with a context, not started) run in a process group of its own: a
// terminal's Ctrl-C does not reach it, and the end of its context asks the whole group to stop,
// softly, so git removes its lock files. The command's WaitDelay bounds what follows; sweep, called
// once it was waited for, kills what is left of the group. On Windows the end of the context ends
// the command alone, and what it started is left to WaitDelay.
func OwnGroup(cmd *exec.Cmd) (sweep func()) {
	ownGroup(cmd)
	if groupsSupported && cmd.Cancel != nil {
		cmd.Cancel = func() error {
			if !softStop(cmd.Process.Pid) {
				return os.ErrProcessDone
			}
			return nil
		}
	}
	return func() {
		if cmd.Process != nil {
			killGroup(cmd.Process.Pid)
		}
	}
}
