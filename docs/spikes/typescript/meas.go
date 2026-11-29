//go:build ignore

// meas: run a command; report wall, CPU, the largest process's peak RSS, and the
// process tree's peak RSS sampled every 50 ms from /proc (sum over descendants).
package main

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func children() map[int][]int {
	m := map[int][]int{}
	ds, _ := os.ReadDir("/proc")
	for _, d := range ds {
		pid, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile("/proc/" + d.Name() + "/stat")
		if err != nil {
			continue
		}
		s := string(b)
		f := strings.Fields(s[strings.LastIndexByte(s, ')')+2:])
		pp, _ := strconv.Atoi(f[1])
		m[pp] = append(m[pp], pid)
	}
	return m
}

func rss(pid int) int64 {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return 0
	}
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "VmRSS:") {
			v, _ := strconv.ParseInt(strings.Fields(l)[1], 10, 64)
			return v
		}
	}
	return 0
}

func tree(root int) int64 {
	c := children()
	var sum int64
	st := []int{root}
	for len(st) > 0 {
		p := st[len(st)-1]
		st = st[:len(st)-1]
		sum += rss(p)
		st = append(st, c[p]...)
	}
	return sum
}

func main() {
	out := os.Getenv("MEAS_OUT")
	cmd := exec.Command(os.Args[1], os.Args[2:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	t0 := time.Now()
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(127)
	}
	var peak int64
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				return
			case <-time.After(50 * time.Millisecond):
				if v := tree(cmd.Process.Pid); v > peak {
					peak = v
				}
			}
		}
	}()
	err := cmd.Wait()
	close(done)
	wall := time.Since(t0)
	ru := cmd.ProcessState.SysUsage().(*syscall.Rusage)
	code := cmd.ProcessState.ExitCode()
	line := fmt.Sprintf("wall=%.2fs cpu=%.1fs maxproc=%dMiB tree=%dMiB exit=%d", wall.Seconds(),
		float64(ru.Utime.Sec+ru.Stime.Sec)+float64(ru.Utime.Usec+ru.Stime.Usec)/1e6, ru.Maxrss/1024, peak/1024, code)
	if out != "" {
		os.WriteFile(out, []byte(line+"\n"), 0o644)
	} else {
		fmt.Fprintln(os.Stderr, line)
	}
	_ = err
	os.Exit(code)
}
