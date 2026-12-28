package proc

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// helperEnv selects what the re-executed test binary does instead of running tests.
const helperEnv = "PROC_TEST_HELPER"

func TestMain(m *testing.M) {
	if name := os.Getenv(helperEnv); name != "" {
		os.Exit(runHelper(name, os.Args[1:]))
	}
	os.Exit(m.Run())
}

// helper returns argv and env that re-run this test binary as the named helper.
func helper(name string, args ...string) ([]string, []string) {
	argv := append([]string{os.Args[0]}, args...)
	// Under -race a binary sleeps a second at exit unless told not to.
	env := append(os.Environ(), helperEnv+"="+name, "GORACE=atexit_sleep_ms=0")
	return argv, env
}

// argvReport is what the argv helper prints.
type argvReport struct {
	Args   []string `json:"args"`
	Line   string   `json:"line"`
	System []string `json:"system"`
}

func runHelper(name string, args []string) int {
	if strings.HasPrefix(name, "console-") {
		return consoleHelper(name)
	}
	switch name {
	case "channel":
		return channelHelper(args)
	case "echo":
		// args: lines for stdout, then "--", lines for stderr; exit code in HELPER_EXIT.
		out := os.Stdout
		for _, a := range args {
			if a == "--" {
				out = os.Stderr
				continue
			}
			fmt.Fprintln(out, a)
		}
		code, _ := strconv.Atoi(os.Getenv("HELPER_EXIT"))
		return code
	case "partial":
		fmt.Fprint(os.Stdout, "first\r\nno newline at end")
		return 0
	case "longline":
		n, _ := strconv.Atoi(args[0])
		fmt.Fprintln(os.Stdout, strings.Repeat("x", n))
		fmt.Fprintln(os.Stdout, "after")
		return 0
	case "sleep":
		fmt.Fprintln(os.Stdout, "ready")
		time.Sleep(time.Hour)
		return 0
	case "trap":
		// Answers the soft signal: says so and exits 3.
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGTERM)
		fmt.Fprintln(os.Stdout, "ready")
		<-sig
		fmt.Fprintln(os.Stdout, "bye")
		return 3
	case "deaf":
		// Ignores the soft signal; only the kill ends it.
		signal.Ignore(syscall.SIGTERM)
		fmt.Fprintln(os.Stdout, "ready")
		time.Sleep(time.Hour)
		return 0
	case "family":
		// Starts a grandchild in its own process group, says both pids, then sleeps.
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), helperEnv+"=sleep")
		if err := cmd.Start(); err != nil {
			return 9
		}
		fmt.Fprintf(os.Stdout, "family %d %d\n", os.Getpid(), cmd.Process.Pid)
		time.Sleep(time.Hour)
		return 0
	case "daemon":
		// Plays a daemon: tracks its children under args[0] (when given), starts a family through
		// Start, relays its pids, then sleeps until killed.
		if len(args) > 0 && args[0] != "" {
			if _, err := TrackChildren(args[0], ""); err != nil {
				return 8
			}
		}
		argv, env := helper("family")
		_, err := Start(context.Background(), Spec{Argv: argv, Env: env, Stdout: func(l string) { fmt.Println(l) }})
		if err != nil {
			return 9
		}
		time.Sleep(time.Hour)
		return 0
	case "tick":
		// Says "tick" every 20 ms until killed.
		for {
			fmt.Fprintln(os.Stdout, "tick")
			time.Sleep(20 * time.Millisecond)
		}
	case "ticker":
		// Starts the tick helper on this process's stdout, then sleeps: the output is all the
		// grandchild's.
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), helperEnv+"=tick")
		cmd.Stdout = os.Stdout
		if err := cmd.Start(); err != nil {
			return 9
		}
		time.Sleep(time.Hour)
		return 0
	case "orphan":
		// Starts a grandchild that inherits stdout and outlives this process, then exits.
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), helperEnv+"=sleep")
		cmd.Stdout = os.Stdout
		if err := cmd.Start(); err != nil {
			return 9
		}
		fmt.Fprintf(os.Stdout, "grandchild %d\n", cmd.Process.Pid)
		return 0
	case "tracker":
		// Plays a daemon that tracks its children (under args[0]) and stops: starts the orphan
		// helper in args[1] with os/exec, not through this package (as go/packages starts the go
		// command), relays its grandchild's pid, and on a line of stdin stops tracking, says so,
		// and waits for stdin's end.
		if _, err := TrackChildren(args[0], ""); err != nil {
			return 8
		}
		cmd := exec.Command(os.Args[0])
		cmd.Dir = args[1]
		cmd.Env = append(os.Environ(), helperEnv+"=orphan")
		out, err := cmd.StdoutPipe()
		if err != nil {
			return 9
		}
		if err := cmd.Start(); err != nil {
			return 9
		}
		rd := bufio.NewReader(out)
		line, err := rd.ReadString('\n')
		for err == nil && !strings.HasPrefix(line, "grandchild ") { // the grandchild's own "ready"
			line, err = rd.ReadString('\n')
		}
		_ = cmd.Wait()
		fmt.Fprint(os.Stdout, line)
		in := bufio.NewReader(os.Stdin)
		_, _ = in.ReadString('\n')
		StopTracking()
		fmt.Fprintln(os.Stdout, "stopped")
		_, _ = in.ReadString('\n')
		return 0
	case "stdin":
		s := bufio.NewScanner(os.Stdin)
		n := 0
		for s.Scan() {
			n++
			fmt.Fprintln(os.Stdout, "got "+s.Text())
		}
		fmt.Fprintf(os.Stdout, "eof after %d\n", n)
		return 0
	case "alloc":
		mib, _ := strconv.Atoi(args[0])
		b := make([]byte, mib<<20)
		for i := 0; i < len(b); i += 4096 {
			b[i] = 1
		}
		fmt.Fprintln(os.Stdout, len(b))
		return 0
	case "argv":
		// Says how it was called: os.Args, the raw command line and the system's split of it.
		b, _ := json.Marshal(argvReport{Args: args, Line: commandLine(), System: systemSplit()})
		os.Stdout.Write(append(b, '\n'))
		return 0
	case "quiet":
		// Writes one line, then nothing.
		fmt.Fprintln(os.Stdout, "hello")
		time.Sleep(time.Hour)
		return 0
	}
	fmt.Fprintln(os.Stderr, "unknown helper", name)
	return 99
}
