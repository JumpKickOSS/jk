package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"

	xterm "golang.org/x/term"

	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// runProgram starts what jk run built, in jk's working directory with jk's environment and
// streams (the terminal, when there is one), the user's arguments appended, and returns its exit
// status: a signal's 128+n on Unix, as the shell reports it. While it runs, jk does not exit on
// an interrupt: the program gets it (from the terminal, as the foreground process group's member;
// forwarded by jk when there is no terminal) and decides.
func (c *client) runProgram(cmd *protocol.RunCommand, args []string) int {
	argv := append(append([]string{}, cmd.Argv...), args...)
	if c.startProgram != nil {
		return c.startProgram(argv)
	}
	p := exec.Command(argv[0], argv[1:]...)
	p.Stdin = c.stdinFile()
	p.Stdout, p.Stderr = c.stdout, c.stderr
	if err := p.Start(); err != nil {
		_, _ = fmt.Fprintf(c.stderr, "jk: run %s: %v\n", cmd.Program, err)
		return tui.ExitFailure
	}
	f, isFile := p.Stdin.(*os.File)
	tty := isFile && xterm.IsTerminal(int(f.Fd()))
	restore := c.handleSignals(func(s os.Signal) {
		if !tty || !isInterrupt(s) {
			_ = p.Process.Signal(s)
		}
	})
	defer restore()
	err := p.Wait()
	var ee *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &ee):
		return exitStatus(ee.ProcessState)
	default:
		_, _ = fmt.Fprintf(c.stderr, "jk: run %s: %v\n", cmd.Program, err)
		return tui.ExitFailure
	}
}

// stdinFile is the program's standard input: jk's own.
func (c *client) stdinFile() io.Reader {
	if c.stdin != nil {
		return c.stdin
	}
	return os.Stdin
}
