package proc

import (
	"errors"
	"os"
	"os/exec"
	"sync/atomic"
	"time"
)

// groupDrain is the WaitDelay of a command RunGroup runs that sets none: how long it may take to
// end once asked, and how long its output may stay open once it ended.
const groupDrain = 2 * time.Second

// RunGroup runs cmd as StartGroup starts it, to its end.
func RunGroup(cmd *exec.Cmd) error {
	wait, err := StartGroup(cmd)
	if err != nil {
		return err
	}
	return wait()
}

// StartGroup starts cmd (made with a context) as the head of a group of its own, so the end of its
// context ends everything it started: git fetches by helpers that would go on without it. A
// terminal's Ctrl-C does not reach the group. When the context ends, the whole group is asked to
// stop, so git removes its lock files (Windows has no such question: the group is ended), and what
// is left of it once cmd ended, or WaitDelay ran out, is killed.
//
// wait is cmd.Wait and must be called. A command that ended well while something it left behind
// still holds its output open (a hook's daemon) ended well.
func StartGroup(cmd *exec.Cmd) (wait func() error, err error) {
	ownGroup(cmd)
	if cmd.WaitDelay == 0 {
		cmd.WaitDelay = groupDrain
	}
	group := &sysProc{keep: true} // what cmd leaves behind on purpose outlives a good end
	grouped := make(chan struct{})
	var stopped atomic.Bool
	if cmd.Cancel != nil {
		cmd.Cancel = func() error {
			<-grouped
			stopped.Store(true)
			if !groupsSupported {
				group.kill()
				return nil
			}
			if !softStop(cmd.Process.Pid) {
				return os.ErrProcessDone
			}
			return nil
		}
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	group.afterStart(cmd.Process.Pid)
	close(grouped)
	return func() error {
		err := cmd.Wait()
		if stopped.Load() {
			if groupsSupported {
				killGroup(cmd.Process.Pid)
			} else {
				group.kill()
			}
		} else if errors.Is(err, exec.ErrWaitDelay) {
			err = nil
		}
		group.release()
		return err
	}, nil
}
