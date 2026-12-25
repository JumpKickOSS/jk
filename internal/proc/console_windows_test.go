package proc

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func windowState() string {
	h, _, _ := getConsoleWindow.Call()
	return fmt.Sprintf("window=%v", h != 0)
}

// consoleHelper is what this binary does as a parent or a child of the tests below.
func consoleHelper(name string) int {
	self := func(as string) []string { return append(os.Environ(), helperEnv+"="+as) }
	switch name {
	case "console-child":
		fmt.Println(windowState())
	case "console-break":
		// Every process on this console, whatever its group.
		_ = windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, 0)
		time.Sleep(200 * time.Millisecond)
	case "console-parent", "console-daemon":
		if name == "console-daemon" {
			OwnConsoles()
		}
		sigs := make(chan os.Signal, 1)
		signal.Notify(sigs, os.Interrupt)
		c := Command(os.Args[0])
		c.Env = self("console-child")
		out, err := c.Output()
		fmt.Println("Command", strings.TrimSpace(string(out)), err)
		d := exec.Command(os.Args[0])
		Detach(d)
		d.Env = self("console-child")
		out, err = d.Output()
		fmt.Println("Detach", strings.TrimSpace(string(out)), err)
		ex, err := Run(context.Background(), Spec{Argv: []string{os.Args[0]}, Env: self("console-child"), Stdout: func(l string) { fmt.Println("Start", l) }})
		fmt.Println("Start", ex.Success(), err)
		_, _ = Run(context.Background(), Spec{Argv: []string{os.Args[0]}, Env: self("console-break")})
		select {
		case <-sigs:
			fmt.Println("a child's break reached this process")
		case <-time.After(300 * time.Millisecond):
			fmt.Println("no break")
		}
	}
	return 0
}

// TestChildrenOpenNoWindow: a child started here has no console window, whatever console this
// process has when it is not at a terminal, and a break it sends to its console stays there.
func TestChildrenOpenNoWindow(t *testing.T) {
	const quiet = "Command window=false <nil>\nDetach window=false <nil>\nStart window=false\nStart true <nil>\nno break"
	for _, c := range []struct {
		name, as string
		flags    uint32
	}{
		{"no console (started by a desktop program)", "console-parent", windows.DETACHED_PROCESS},
		{"a console without a window", "console-parent", windows.CREATE_NO_WINDOW},
		{"the daemon at a terminal", "console-daemon", windows.CREATE_NEW_CONSOLE},
	} {
		t.Run(c.name, func(t *testing.T) {
			cmd := exec.Command(os.Args[0])
			cmd.Env = append(os.Environ(), helperEnv+"="+c.as)
			cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: c.flags, HideWindow: true}
			out, err := cmd.CombinedOutput()
			if got := strings.TrimSpace(strings.ReplaceAll(string(out), "\r", "")); err != nil || got != quiet {
				t.Errorf("%v; got\n%s\nwant\n%s", err, got, quiet)
			}
		})
	}
}

// TestTerminalIsShared: a child of a process at a terminal is on that terminal.
func TestTerminalIsShared(t *testing.T) {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), helperEnv+"=console-parent")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_CONSOLE, HideWindow: true}
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.HasPrefix(string(out), "Command window=true") {
		t.Errorf("%v %s", err, out)
	}
}
