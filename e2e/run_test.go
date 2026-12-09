package e2e

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/protocol"
)

// jk run and the keys of what it runs in one home, each subtest on a fresh copy of the tiny
// fixture. The client environment's subtest is first: it spawns the daemon, whose own environment
// it checks.
func TestRun(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct {
		name string
		run  func(*testing.T, *env)
	}{
		{"client environment is the job's", clientEnvironmentIsTheJobs},
		{"same-size edit with restored mtime", sameSizeEditWithRestoredMtime},
		{"programs and their exit status", runPrograms},
	} {
		t.Run(c.name, func(t *testing.T) { c.run(t, e.sub(t)) })
	}
}

// runPrograms: jk run builds a main package and runs it with the user's arguments, exiting with
// its status; with several main packages it names them and asks for one.
func runPrograms(t *testing.T, e *env) {
	dir := fixture(t, "tiny")
	if err := os.MkdirAll(filepath.Join(dir, "cmd", "exit"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "cmd", "exit", "main.go"), "package main\n\nimport (\n\t\"fmt\"\n\t\"os\"\n)\n\nfunc main() { fmt.Println(\"args\", os.Args[1:]); os.Exit(7) }\n")

	r := e.jk(dir, "run")
	if r.code != protocol.ExitConfig || !strings.Contains(r.stdout+r.stderr, "cmd/other, cmd/exit, cmd/tiny") && !strings.Contains(r.stdout+r.stderr, "cmd/exit, cmd/other, cmd/tiny") {
		t.Errorf("several programs: %s", r)
	}
	r = e.jk(dir, "run", "-m", "cmd/tiny")
	if r.code != 0 || !strings.HasSuffix(strings.TrimSpace(r.stdout), "3") {
		t.Errorf("run cmd/tiny: %s", r)
	}
	r = e.jk(dir, "run", "-m", "cmd/exit", "--", "a", "b c")
	if r.code != 7 || !strings.Contains(r.stdout, "args [a b c]") {
		t.Errorf("run cmd/exit: %s", r)
	}
}

// Suspending a job stops the processes its steps run (the go test of a sleeping test), not only
// the steps it has not started; resuming continues them.
func TestSuspendStopsProcesses(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads process states from /proc")
	}
	e := newEnv(t)
	dir := fixture(t, "tiny")
	cmd := exec.Command(filepath.Join(bin, exe("jk")), "-O", "jsonl", "test")
	cmd.Dir = dir
	cmd.Env = append(append([]string{}, e.vars...), "JK_E2E_SLOW=1")
	if err := e.checkEnv(cmd.Env); err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	var mu sync.Mutex
	var text strings.Builder
	started := make(chan struct{})
	go func() {
		buf := make([]byte, 64<<10)
		once := false
		for {
			n, err := out.Read(buf)
			mu.Lock()
			text.Write(buf[:n])
			all := text.String()
			mu.Unlock()
			if !once && strings.Contains(all, `"step":"go:test"`) && strings.Contains(all, `"type":"step-started"`) {
				once = true
				close(started)
			}
			if err != nil {
				return
			}
		}
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Minute):
		t.Fatal("the test step never started")
	}
	mu.Lock()
	m := regexp.MustCompile(`"type":"job-started","job":(\d+)`).FindStringSubmatch(text.String())
	mu.Unlock()
	if m == nil {
		t.Fatal("no job id")
	}
	job, _ := strconv.ParseInt(m[1], 10, 64)
	testPID := testProcess(e)
	if testPID == 0 {
		t.Fatal("no test process under jkd")
	}
	control := func(method string) protocol.ControlResult {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		conn, _, err := transport.Dial(ctx, transport.DialOptions{Home: e.home, Purpose: protocol.PurposeConnect, Version: "0.0.0-dev"})
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		var res protocol.ControlResult
		if err := conn.Call(ctx, method, protocol.ControlParams{Job: job}, &res); err != nil {
			t.Fatal(err)
		}
		return res
	}
	if res := control("job/suspend"); !res.Applied {
		t.Fatalf("suspend not applied: %+v", res)
	}
	waitState := func(want bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			st := procState(testPID)
			if (st == "T") == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("test process state %q, want stopped %v", st, want)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	waitState(true)
	if res := control("job/resume"); !res.Applied {
		t.Fatalf("resume not applied: %+v", res)
	}
	waitState(false)
	_ = cmd.Process.Signal(syscall.SIGINT)
}

// testProcess waits up to a minute for a Go test binary under the env's jkd (go test runs
// <package>.test once it is linked) and returns its pid, 0 when none came (Linux: /proc).
func testProcess(e *env) int {
	jkd := transport.ReadPID(transport.Paths(e.home))
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		for _, p := range descendants(jkd) {
			if strings.HasSuffix(p.comm, ".test") {
				return p.pid
			}
		}
	}
	return 0
}

type procEntry struct {
	pid, ppid int
	comm      string
}

// descendants are the processes below pid, from /proc.
func descendants(pid int) []procEntry {
	ents, _ := os.ReadDir("/proc")
	var all []procEntry
	for _, e := range ents {
		n, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", n))
		if err != nil {
			continue
		}
		s := string(b)
		open, close := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
		if open < 0 || close < open {
			continue
		}
		f := strings.Fields(s[close+1:])
		if len(f) < 2 {
			continue
		}
		ppid, _ := strconv.Atoi(f[1])
		all = append(all, procEntry{pid: n, ppid: ppid, comm: s[open+1 : close]})
	}
	in := map[int]bool{pid: true}
	var out []procEntry
	for changed := true; changed; {
		changed = false
		for _, p := range all {
			if in[p.ppid] && !in[p.pid] {
				in[p.pid] = true
				out = append(out, p)
				changed = true
			}
		}
	}
	return out
}

// procState is the state letter of /proc/<pid>/stat ("" when gone).
func procState(pid int) string {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return ""
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 || i+2 >= len(s) {
		return ""
	}
	return s[i+2 : i+3]
}
