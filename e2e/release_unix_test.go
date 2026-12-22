//go:build !windows

package e2e

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"jumpkick.build/jk/internal/agents"
)

// jk release stopped between its tag and its version commit, by Ctrl-C at the terminal (jk, git
// and the hook at once, twice), by an interrupt to jk alone, or by a kill: taken back at once, or
// by jk release --undo, the relocked wiring with it. A commit git still made once jk was gone is
// the release's, and is undone as one.
func TestJavaReleaseCutOff(t *testing.T) {
	e := javaEnv(t)
	dir, commit, _ := releaseApp(t, e, nil)
	if r := e.jk(dir, "agents"); r.code != 0 {
		t.Fatalf("jk agents: %s", r)
	}
	refreshesSettled(t, e)
	olderForm(t, dir)
	commit("Older")
	releaseGit(t, e, dir, "tag", "-d", "v1.2.0")
	head := releaseGit(t, e, dir, "rev-parse", "HEAD")
	at, goOn := filepath.Join(t.TempDir(), "at"), filepath.Join(t.TempDir(), "go")
	hook := filepath.Join(dir, ".git", "hooks", "pre-commit")
	mkdir(t, filepath.Dir(hook))
	asBefore := func(name string) {
		t.Helper()
		if st, tags, now := releaseGit(t, e, dir, "status", "--porcelain"), releaseGit(t, e, dir, "tag", "--list"), releaseGit(t, e, dir, "rev-parse", "HEAD"); st != "" || tags != "" || now != head {
			t.Fatalf("%s: changes %q, tags %q, HEAD moved %v", name, st, tags, now != head)
		}
	}
	// stopped runs jk release until its commit's hook waits, and is what it said once stop did.
	stopped := func(ends int, stop func(p *os.Process)) (int, string) {
		t.Helper()
		_, _ = os.Remove(at), os.Remove(goOn)
		script := fmt.Sprintf("#!/bin/sh\ntouch '%s'\ni=0\nwhile [ ! -e '%s' ] && [ $i -lt 300 ]; do sleep 0.1; i=$((i+1)); done\nexit %d\n", at, goOn, ends)
		if err := os.WriteFile(hook, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := e.command(context.Background(), dir, nil, filepath.Join(bin, exe("jk")), "--no-ansi", "release", "-S", "--no-push")
		var out strings.Builder
		cmd.Stdout, cmd.Stderr = &out, &out
		cmd.WaitDelay = time.Second                           // git outlives a jk that is killed
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // as a shell starts it
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		for end := time.Now().Add(2 * time.Minute); ; time.Sleep(20 * time.Millisecond) {
			if _, err := os.Stat(at); err == nil {
				break
			}
			if time.Now().After(end) {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				t.Fatalf("the hook never ran:\n%s", out.String())
			}
		}
		if st := releaseGit(t, e, dir, "status", "--porcelain"); !strings.Contains(st, agents.GuideFile) {
			t.Errorf("the relock moved no wiring, the test shows less: %q", st)
		}
		for _, args := range [][]string{{"release", "--undo"}, {"release", "-S", "--no-push"}} {
			if r := e.jk(dir, append([]string{"--no-ansi"}, args...)...); r.code == 0 || !strings.Contains(r.stdout+r.stderr, fmt.Sprintf("a release is running here (pid %d)", cmd.Process.Pid)) {
				t.Errorf("jk %v beside a running release: %s", args, r)
			}
		}
		stop(cmd.Process)
		_ = cmd.Wait()
		return cmd.ProcessState.ExitCode(), out.String()
	}
	carryOn := func() { write(t, goOn, "") }

	code, said := stopped(0, func(p *os.Process) {
		for range 2 {
			_ = syscall.Kill(-p.Pid, syscall.SIGINT)
			time.Sleep(30 * time.Millisecond)
		}
	})
	carryOn()
	if code != 130 || !strings.Contains(said, "interrupted") || !strings.Contains(said, "the checkout is as it was") {
		t.Errorf("Ctrl-C: exit %d:\n%s", code, said)
	}
	asBefore("Ctrl-C")

	code, said = stopped(0, func(p *os.Process) {
		_ = p.Signal(syscall.SIGINT)
		time.Sleep(100 * time.Millisecond)
		carryOn() // the commit is made, and taken back with the rest
	})
	if code != 130 || !strings.Contains(said, "took back the version commit") {
		t.Errorf("an interrupt to jk alone: exit %d:\n%s", code, said)
	}
	asBefore("an interrupt to jk alone")

	gitEnds := func(name string, moved bool) {
		t.Helper()
		carryOn()
		for end := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			_, busy := os.Stat(filepath.Join(dir, ".git", "index.lock"))
			if os.IsNotExist(busy) && (releaseGit(t, e, dir, "rev-parse", "HEAD") != head) == moved {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("%s: git did not end as expected", name)
			}
		}
	}
	for _, c := range []struct {
		name string
		ends int
	}{{"killed, and git's commit failed", 1}, {"killed, and git's commit was made", 0}} {
		stopped(c.ends, func(p *os.Process) { _ = p.Kill() })
		gitEnds(c.name, c.ends == 0)
		if st := releaseGit(t, e, dir, "status", "--porcelain"); (st != "") != (c.ends == 1) {
			t.Errorf("%s: changes %q", c.name, st)
		}
		if c.ends == 1 {
			if r := e.jk(dir, "--no-ansi", "release", "-S", "--no-push"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "run `jk release --undo`") {
				t.Errorf("%s: jk release again: %s", c.name, r)
			}
		} else if r := e.jk(dir, "--no-ansi", "release", "-S", "--no-push"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "1.2.0 was cut off after its version commit") {
			t.Errorf("%s: jk release again: %s", c.name, r)
		}
		if r := e.jk(dir, "--no-ansi", "release", "--undo"); r.code != 0 {
			t.Errorf("%s: jk release --undo: %s", c.name, r)
		}
		asBefore(c.name)
	}
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	if r := e.jk(dir, "--no-ansi", "release", "-S", "--no-push"); r.code != 0 {
		t.Errorf("jk release after all of it: %s", r)
	}
}
