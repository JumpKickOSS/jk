package daemoncmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/protocol"
)

// buildJk builds jk, whose `daemon run` is this package, with the version stamped in, into dir.
func buildJk(t testing.TB, dir, version string) string {
	t.Helper()
	exe := filepath.Join(dir, "jk-"+version)
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", exe, "-ldflags", "-X main.version="+version, "jumpkick.build/jk/cmd/jk")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return exe
}

// stopDaemon asks the home's daemon to stop now and waits for its process to exit.
func stopDaemon(t testing.TB, home string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, hr, err := transport.Dial(ctx, transport.DialOptions{Home: home, Purpose: protocol.PurposeProbe})
	if err != nil {
		return
	}
	_ = conn.Call(ctx, "daemon/shutdown", protocol.ShutdownParams{Mode: daemon.ModeNow}, nil)
	conn.Close()
	waitExit(t, hr.PID, 5*time.Second)
}

func waitExit(t testing.TB, pid int, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for proc.ProcessAlive(pid) {
		if time.Now().After(deadline) {
			t.Errorf("jkd pid %d still alive after %s", pid, within)
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestRunFlags(t *testing.T) {
	tests := []struct {
		args []string
		code int
	}{
		{[]string{"--bogus"}, 2},
		{[]string{"--foreground"}, 2}, // the daemon is in the foreground of `jk daemon run` always
		{[]string{"--version"}, 2},    // jk --version
		{[]string{"extra"}, 2},
		{[]string{"-h"}, 0},
	}
	for _, tt := range tests {
		var errb bytes.Buffer
		if code := run(tt.args, "1.0.0-test", &errb); code != tt.code {
			t.Errorf("%v: exit %d, want %d (%s)", tt.args, code, tt.code, errb.String())
		}
	}
	for role, want := range map[string]bool{"run": true, "supervise": true, "graph-parse": true, "start": false, "status": false, "": false} {
		if IsRole(role) != want {
			t.Errorf("IsRole(%q) = %v", role, !want)
		}
	}
}

func TestSpawnEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("builds jk and spawns its daemon")
	}
	bin := t.TempDir()
	v1 := buildJk(t, bin, "1.0.0-test")
	v2 := buildJk(t, bin, "2.0.0-test")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	safety := []string{"--idle-timeout", "60s"} // a leaked daemon goes away on its own

	t.Run("spawn, reuse, selftest", func(t *testing.T) {
		home := t.TempDir()
		t.Cleanup(func() { stopDaemon(t, home) })
		conn, hr, err := transport.Dial(ctx, transport.DialOptions{Home: home, Version: "1.0.0-test", Spawn: true, Exe: v1, SpawnArgs: safety})
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if hr.Version != "1.0.0-test" || hr.PID == os.Getpid() {
			t.Fatalf("hello %+v", hr)
		}
		var out protocol.JobOutcome
		if err := conn.Call(ctx, "job/submit", protocol.SubmitParams{Origin: "e", Verb: daemon.VerbSelftest, Dir: home}, &out); err != nil || out.Status != protocol.JobSucceeded {
			t.Fatalf("selftest: %v %+v", err, out)
		}
		conn2, hr2, err := transport.Dial(ctx, transport.DialOptions{Home: home, Version: "1.0.0-test", Spawn: true, Exe: v1})
		if err != nil {
			t.Fatal(err)
		}
		conn2.Close()
		if hr2.PID != hr.PID {
			t.Fatalf("second dial spawned another daemon: %d vs %d", hr2.PID, hr.PID)
		}
	})

	t.Run("concurrent spawns elect one daemon", func(t *testing.T) {
		home := t.TempDir()
		t.Cleanup(func() { stopDaemon(t, home) })
		const n = 6
		pids := make([]int, n)
		errs := make([]error, n)
		var wg sync.WaitGroup
		for i := range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				conn, hr, err := transport.Dial(ctx, transport.DialOptions{Home: home, Version: "1.0.0-test", Spawn: true, Exe: v1, SpawnArgs: safety})
				errs[i] = err
				if err == nil {
					pids[i] = hr.PID
					conn.Close()
				}
			}()
		}
		wg.Wait()
		for i := range n {
			if errs[i] != nil {
				t.Fatalf("dial %d: %v", i, errs[i])
			}
			if pids[i] != pids[0] {
				t.Fatalf("daemons %v", pids)
			}
		}
	})

	// What jk self update relies on: the daemon a manager runs ends as a failed one, and the next is
	// the program now at its path, whose old file moved aside while it ran.
	t.Run("a supervised daemon asked to restart is the new version's", func(t *testing.T) {
		home, dir := t.TempDir(), t.TempDir()
		exe := filepath.Join(dir, filepath.Base(v1))
		if err := os.Link(v1, exe); err != nil {
			t.Fatal(err)
		}
		sctx, end := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() {
			_, err := proc.Run(sctx, proc.Spec{Argv: append([]string{exe, "daemon", "supervise", "--home", home}, safety...)})
			done <- err
		}()
		t.Cleanup(func() { stopDaemon(t, home); end(); <-done })
		dial := func(not int) (*rpc.Conn, *protocol.HelloResult) {
			for {
				conn, hr, err := transport.Dial(ctx, transport.DialOptions{Home: home, Purpose: protocol.PurposeProbe})
				if err == nil && hr.PID != not {
					return conn, hr
				} else if err == nil {
					conn.Close()
				}
				if ctx.Err() != nil {
					t.Fatalf("no daemon but %d: %v", not, err)
				}
				time.Sleep(20 * time.Millisecond)
			}
		}
		conn, before := dial(0)
		if err := errors.Join(os.Rename(exe, exe+".old"), os.Link(v2, exe)); err != nil {
			t.Fatal(err)
		}
		if err := conn.Call(ctx, "daemon/shutdown", protocol.ShutdownParams{Mode: "drain", Restart: true}, nil); err != nil {
			t.Fatal(err)
		}
		conn.Close()
		conn, after := dial(before.PID)
		conn.Close()
		if before.Version != "1.0.0-test" || after.Version != "2.0.0-test" {
			t.Errorf("the supervised daemon was %s and is %s", before.Version, after.Version)
		}
	})

	t.Run("version skew takes over", func(t *testing.T) {
		home := t.TempDir()
		t.Cleanup(func() { stopDaemon(t, home) })
		old, hrOld, err := transport.Dial(ctx, transport.DialOptions{Home: home, Version: "1.0.0-test", Spawn: true, Exe: v1, SpawnArgs: safety})
		if err != nil {
			t.Fatal(err)
		}
		// The old daemon is running a job for this client when the new client arrives: long enough
		// to outlast the successor's spawn and takeover on a loaded machine (half a second did not
		// on the Mac test host during a full go test ./...: the job ended, the predecessor exited,
		// and the attach below found the connection closed).
		var started protocol.JobOutcome
		args, _ := json.Marshal(daemon.SelftestArgs{Steps: 1, StepMs: 3000})
		if err := old.Call(ctx, "job/submit", protocol.SubmitParams{Origin: "old", Verb: daemon.VerbSelftest, Dir: home, Args: args, Detach: true}, &started); err != nil {
			t.Fatal(err)
		}
		if _, _, err := transport.Dial(ctx, transport.DialOptions{Home: home, Version: "2.0.0-test", Exe: v2}); !rpc.IsCode(err, rpc.CodeVersionSkew) {
			t.Fatalf("without spawn: %v", err)
		}
		conn, hr, err := transport.Dial(ctx, transport.DialOptions{Home: home, Version: "2.0.0-test", Spawn: true, Exe: v2, SpawnArgs: safety})
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if hr.Version != "2.0.0-test" || hr.PID == hrOld.PID {
			t.Fatalf("successor hello %+v (old pid %d)", hr, hrOld.PID)
		}
		// The predecessor finishes its job on the connection it has, then exits.
		var out protocol.JobOutcome
		if err := old.Call(ctx, "job/attach", protocol.AttachParams{Job: started.Job, FromSeq: 1 << 40}, &out); err != nil || out.Status != protocol.JobSucceeded {
			t.Fatalf("predecessor's job: %v %+v", err, out)
		}
		old.Close()
		waitExit(t, hrOld.PID, 5*time.Second)
		if err := conn.Call(ctx, "ping", nil, nil); err != nil {
			t.Fatalf("successor after predecessor exit: %v", err)
		}
	})

	t.Run("a second jk daemon run leaves the home to the first", func(t *testing.T) {
		home := t.TempDir()
		t.Cleanup(func() { stopDaemon(t, home) })
		conn, hr, err := transport.Dial(ctx, transport.DialOptions{Home: home, Version: "1.0.0-test", Spawn: true, Exe: v1, SpawnArgs: safety})
		if err != nil {
			t.Fatal(err)
		}
		conn.Close()
		out, err := exec.Command(v1, "daemon", "run", "--home", home).CombinedOutput()
		if err != nil || !strings.Contains(string(out), "already serves") || !strings.Contains(string(out), strconv.Itoa(hr.PID)) {
			t.Fatalf("second daemon run: %v: %s", err, out)
		}
	})

	t.Run("tcp transport", func(t *testing.T) {
		home := t.TempDir()
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if conn, hr, err := transport.Dial(ctx, transport.DialOptions{Home: home, Purpose: protocol.PurposeProbe, Transport: "tcp"}); err == nil {
				_ = conn.Call(ctx, "daemon/shutdown", protocol.ShutdownParams{Mode: daemon.ModeNow}, nil)
				conn.Close()
				waitExit(t, hr.PID, 5*time.Second)
			}
		})
		conn, _, err := transport.Dial(ctx, transport.DialOptions{Home: home, Version: "1.0.0-test", Spawn: true, Exe: v1, SpawnArgs: safety, Transport: "tcp"})
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if err := conn.Call(ctx, "ping", nil, nil); err != nil {
			t.Fatal(err)
		}
	})
}

// TestMeasure records the numbers in internal/daemon/BENCH.md. Run with JKD_MEASURE=1.
func TestMeasure(t *testing.T) {
	if os.Getenv("JKD_MEASURE") == "" {
		t.Skip("set JKD_MEASURE=1")
	}
	exe := buildJk(t, t.TempDir(), "1.0.0-measure")
	const runs = 20
	var cold []time.Duration
	var rss []int64
	for range runs {
		home := t.TempDir()
		t0 := time.Now()
		conn, hr, err := transport.Dial(context.Background(), transport.DialOptions{Home: home, Version: "1.0.0-measure", Spawn: true, Exe: exe})
		if err != nil {
			t.Fatal(err)
		}
		if err := conn.Call(context.Background(), "ping", nil, nil); err != nil {
			t.Fatal(err)
		}
		cold = append(cold, time.Since(t0))
		time.Sleep(500 * time.Millisecond) // settle, then read the idle resident set
		rss = append(rss, vmRSS(t, hr.PID))
		conn.Close()
		stopDaemon(t, home)
	}

	home := t.TempDir()
	conn, _, err := transport.Dial(context.Background(), transport.DialOptions{Home: home, Version: "1.0.0-measure", Spawn: true, Exe: exe})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for range 1000 { // warm
		_ = conn.Call(ctx, "ping", nil, nil)
	}
	var pings []time.Duration
	for range 10000 {
		t0 := time.Now()
		if err := conn.Call(ctx, "ping", nil, nil); err != nil {
			t.Fatal(err)
		}
		pings = append(pings, time.Since(t0))
	}
	// A selftest job: submit to outcome, three steps of no work.
	var jobs []time.Duration
	for range 200 {
		t0 := time.Now()
		var out protocol.JobOutcome
		if err := conn.Call(ctx, "job/submit", protocol.SubmitParams{Origin: "m", Verb: daemon.VerbSelftest, Dir: home}, &out); err != nil {
			t.Fatal(err)
		}
		jobs = append(jobs, time.Since(t0))
	}
	conn.Close()
	stopDaemon(t, home)

	fmt.Printf("cold start to first ping (n=%d): %s\n", runs, stats(cold))
	slices.Sort(rss)
	fmt.Printf("idle RSS (n=%d): min %.1f MiB, median %.1f MiB, max %.1f MiB\n", runs, mib(rss[0]), mib(rss[len(rss)/2]), mib(rss[len(rss)-1]))
	fmt.Printf("ping round trip (n=%d): %s\n", len(pings), stats(pings))
	fmt.Printf("selftest submit→outcome (n=%d): %s\n", len(jobs), stats(jobs))
}

func stats(d []time.Duration) string {
	s := slices.Clone(d)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	p := func(q float64) time.Duration { return s[int(q*float64(len(s)-1))] }
	return fmt.Sprintf("min %s, p50 %s, p90 %s, p99 %s, max %s", s[0], p(0.5), p(0.9), p(0.99), s[len(s)-1])
}

func mib(b int64) float64 { return float64(b) / (1 << 20) }

func vmRSS(t *testing.T, pid int) int64 {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		t.Skipf("no /proc: %v", err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "VmRSS:") {
			f := strings.Fields(line)
			kb, _ := strconv.ParseInt(f[1], 10, 64)
			return kb * 1024
		}
	}
	return -1
}
