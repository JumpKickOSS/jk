//go:build unix

package e2e

// The background update under kills at random points of every activation (jk self update and
// rollback, the installer, the daemon's swap), concurrent activations, a stuck holder of the
// activation lock, records a broken jk left, the off switch with the site's access log, and what a
// person and an agent see after a swap. The kill campaigns run their default rounds, and
// longRounds times as many under the slow tag, each within a time budget (campaign).

import (
	"bytes"
	"context"
	"crypto/ed25519"
	crand "crypto/rand"
	"encoding/base64"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/transport"
)

// killableJK is the test home's jk, to be started as a process group of its own (startGroup), its
// environment the harness's, checked.
// Run to its end it gets commandLimit, then is killed.
func killableJK(t *testing.T, h *updateHome, dir string, extra []string, args ...string) *exec.Cmd {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), commandLimit)
	t.Cleanup(cancel)
	cmd := h.e.command(ctx, dir, append(slices.Clone(h.vars), extra...), h.jk, args...)
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

// commandLimit bounds a jk command or installer these tests run to its end, one that may fetch,
// verify or activate: far above an honest run on a loaded or starved machine (a gate's suites at a
// load of 40, a runner's two CPUs), there only to stop a hang, which then fails naming the command.
const commandLimit = 3 * time.Minute

// waitLimit bounds a wait for a killed or resumed process group to end.
const waitLimit = 2 * time.Minute

// combinedWithin is cmd.CombinedOutput for a command made without a context: killed after limit,
// the error then saying how long it ran, with what it said so far.
func combinedWithin(cmd *exec.Cmd, limit time.Duration) ([]byte, error) {
	var b bytes.Buffer
	cmd.Stdout, cmd.Stderr = &b, &b
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	timer := time.AfterFunc(limit, func() { _ = cmd.Process.Kill() })
	err := cmd.Wait()
	if !timer.Stop() {
		err = fmt.Errorf("%v still ran after %v, and was killed: %w", cmd.Args, limit, err)
	}
	return b.Bytes(), err
}

// installer is install.sh of version v over the test home, from the fixture site. Run to the end
// (not killed) it gets commandLimit, then is killed with what it said. Its downloads go under the
// test's directory: a killed one leaves them there.
func installer(t *testing.T, h *updateHome, dir, v string) *exec.Cmd {
	t.Helper()
	root, _ := repoRoot()
	ctx, cancel := context.WithTimeout(context.Background(), commandLimit)
	t.Cleanup(cancel)
	cmd := h.e.command(ctx, dir, append(slices.Clone(h.installVars), "JK_VERSION="+v, "TMPDIR="+t.TempDir()), "sh", filepath.Join(root, "install.sh"))
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

// group is a command started as a process group of its own, which it leads, and waited for in the
// background: done is closed once it has exited (and been reaped).
type group struct {
	cmd  *exec.Cmd
	pgid int
	done chan struct{}
}

// startGroup starts cmd as the leader of a new process group, and fails the test unless the group
// is its own: never the test binary's, and never 0 or 1, which kill(2) reads as the caller's group
// or every process.
func startGroup(t *testing.T, cmd *exec.Cmd) *group {
	t.Helper()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	g := &group{cmd: cmd, pgid: cmd.Process.Pid, done: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(g.done) }()
	if pg, err := syscall.Getpgid(g.pgid); err == nil && pg != g.pgid {
		killGroupNow(g.pgid, syscall.SIGKILL) // refused unless it is a group of its own
		t.Fatalf("%v: process %d is in group %d, not one of its own", cmd.Args, g.pgid, pg)
	}
	return g
}

// signalGroup sends sig to process group pgid, unless pgid could name a group this test did not
// start: 0 or 1 (to kill(2), -0 is the caller's own group and -1 every process it may signal), or
// the test binary's own group (which on a runner holds go test, and on macOS its shell's job).
func signalGroup(pgid int, sig syscall.Signal) error {
	if pgid <= 1 || pgid == syscall.Getpgrp() || pgid == os.Getpid() || pgid == os.Getppid() {
		return fmt.Errorf("refusing to signal process group %d (this process %d, its group %d, its parent %d)", pgid, os.Getpid(), syscall.Getpgrp(), os.Getppid())
	}
	return syscall.Kill(-pgid, sig)
}

// killGroupNow is signalGroup without an answer: for a cleanup.
func killGroupNow(pgid int, sig syscall.Signal) { _ = signalGroup(pgid, sig) }

// signal sends sig to the whole group, while its leader has not been reaped: once it has, its pid
// (and so the group's id) may be another process's.
func (g *group) signal(sig syscall.Signal) {
	select {
	case <-g.done:
	default:
		killGroupNow(g.pgid, sig)
	}
}

// exited reports whether the group's leader has exited.
func (g *group) exited() bool {
	select {
	case <-g.done:
		return true
	default:
		return false
	}
}

// wait waits up to limit for the leader to exit: false when it has not.
func (g *group) wait(limit time.Duration) bool {
	select {
	case <-g.done:
		return true
	case <-time.After(limit):
		return false
	}
}

// TestSignalGroupOnlyItsOwn: the kill campaigns' group signal refuses every id that could name a
// group the test did not start (0, 1, a negative, this binary's group, pid and parent), and
// reaches a group startGroup made. Each refusal is tried with signal 0, so a guard that let one
// through would be seen here rather than kill the run.
func TestSignalGroupOnlyItsOwn(t *testing.T) {
	t.Parallel()
	for _, pgid := range []int{0, 1, -1, -7, syscall.Getpgrp(), os.Getpid(), os.Getppid()} {
		if err := signalGroup(pgid, 0); err == nil || !strings.Contains(err.Error(), "refusing") {
			t.Errorf("group %d: %v, want a refusal", pgid, err)
		}
	}
	g := startGroup(t, exec.Command("sleep", "60"))
	if g.pgid == syscall.Getpgrp() {
		t.Fatalf("startGroup made no group of its own: %d", g.pgid)
	}
	if err := signalGroup(g.pgid, 0); err != nil {
		t.Errorf("its own group %d: %v", g.pgid, err)
	}
	g.kill(t)
	if !g.exited() {
		t.Error("the group's leader outlived its kill")
	}
	// Once the leader is reaped its pid may be anyone's: signal stays quiet.
	g.signal(syscall.SIGKILL)
}

// coherentAfterKill runs jk --version (which recovers) and checks that bin, the pointers and the record
// agree: "" when they do.
func coherentAfterKill(t *testing.T, h *updateHome, dir string) string {
	t.Helper()
	// jk --version finishes or undoes what a kill left: an activation.
	ctx, cancel := context.WithTimeout(context.Background(), commandLimit)
	defer cancel()
	cmd := h.e.command(ctx, dir, append(slices.Clone(h.vars), "JK_AUTO_UPDATE=0"), h.jk, "--version")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	// A child that keeps the output open does not hold Output past the timeout.
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Sprintf("jk --version (recovering what the kill left) still ran after %v, and was killed (%q; %q)", commandLimit, out, stderr.String())
		}
		return fmt.Sprintf("jk --version: %v (%q; %q)", err, out, stderr.String())
	}
	got := strings.TrimPrefix(strings.TrimSpace(string(out)), "jk ")
	st := release.State(h.e.home)
	// What a failure names: the last holder of the activation lock, and whether it is held now.
	holder, _ := os.ReadFile(filepath.Join(h.e.home, "versions", "activation.holder"))
	held := "held"
	if un, ok, err := cas.TryLockFile(filepath.Join(h.e.home, "versions", "activation.lock")); err == nil && ok {
		un()
		held = "free"
	}
	if st.Current != got {
		return fmt.Sprintf("bin says %s, current says %s (last holder %q, the lock %s; %q)", got, st.Current, strings.TrimSpace(string(holder)), held, stderr.String())
	}
	a, _ := os.ReadFile(filepath.Join(h.e.home, "bin", "jk"))
	b, _ := os.ReadFile(filepath.Join(h.e.home, "versions", got, "bin", "jk"))
	if !bytes.Equal(a, b) {
		return "bin/jk differs from versions/" + got + "/bin/jk"
	}
	if fileExists(filepath.Join(h.e.home, "versions", "activating")) {
		return fmt.Sprintf("record left after a jk ran (last holder %q, the lock %s; %q)", strings.TrimSpace(string(holder)), held, stderr.String())
	}
	if l, err := os.Readlink(filepath.Join(h.e.home, "bin", "jkx")); err != nil || l != "jk" {
		return fmt.Sprintf("jkx: %v %q", err, l)
	}
	return ""
}

// leftTemporaries are the temporaries an activation makes, left by a kill.
func leftTemporaries(h *updateHome) []string {
	var out []string
	for _, g := range []string{"bin/.*", "bin/*.old*", "packs.new-*", "packs.old-*", "versions/.*"} {
		m, _ := filepath.Glob(filepath.Join(h.e.home, g))
		for _, x := range m {
			// The locks stay: a file removed under a waiter is a lock two processes hold.
			if b := filepath.Base(x); b == ".lock" || b == ".download.lock" {
				continue
			}
			out = append(out, strings.TrimPrefix(x, h.e.home+"/"))
		}
	}
	return out
}

// gone waits until pid is no process at all, up to limit. A zombie is not enough: a killed
// process's leader turns zombie while its other threads still exit, and its open files (the
// activation lock among them) are released only when the last one has.
func gone(pid int, limit time.Duration) bool {
	for deadline := time.Now().Add(limit); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if syscall.Kill(pid, 0) == syscall.ESRCH {
			return true
		}
	}
	return false
}

// kill kills the whole group and waits until none of it is left: a jk the shell started may still
// be dying (and holding the activation lock) when the shell has been reaped, and the next jk would
// then rightly run as the binary it is without recovering. The test fails, naming the group, when
// the leader is not reaped within a minute; members left after ten seconds are logged.
func (g *group) kill(t *testing.T) {
	t.Helper()
	g.signal(syscall.SIGKILL)
	if !g.wait(waitLimit) {
		t.Fatalf("%v (group %d) outlived SIGKILL by %v", g.cmd.Args, g.pgid, waitLimit)
	}
	// The leader is reaped; the id stays the group's while any member lives, so the probe below
	// (signal 0) can reach no one else.
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if err := syscall.Kill(-g.pgid, 0); err == syscall.ESRCH {
			return
		}
	}
	t.Logf("%v (group %d): members still running ten seconds after SIGKILL", g.cmd.Args, g.pgid)
}

// campaign runs round(i) for a kill campaign's rounds, def (longRounds times as many under the
// slow tag), or until budget has passed, whichever comes first; it returns the rounds run. The
// budget is the same under the slow tag: a runner's four CPUs, shared with the parallel suite, ran
// the slow tag's 180 rounds of TestKillInstallersActivate in 26 minutes and its 600 of
// TestKillInstaller in more than the package's 40-minute timeout left, holding a slot the rest of
// the suite waited 37 minutes for. A fast machine runs every round; a loaded one fewer, and says so.
func campaign(t *testing.T, def int, budget time.Duration, round func(i int)) int {
	t.Helper()
	n := def * longRounds
	t0 := time.Now()
	i := 0
	for ; i < n && (i == 0 || time.Since(t0) < budget); i++ {
		round(i)
	}
	if i < n {
		t.Logf("%d of %d rounds within the budget of %v", i, n, budget)
	}
	return i
}

// TestKillActivations: kill -9 of jk self update and jk self rollback at random points; each
// record left is finished by the next jk (eight racing), which then runs as the version current,
// and leaves no temporary behind.
func TestKillActivations(t *testing.T) {
	h := newUpdateHome(t, "2.0.0")
	dir := fixture(t, "duo")
	for _, v := range []string{"2.0.1", "2.0.2", "2.0.0"} {
		if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "self", "update", v); r.code != 0 {
			t.Fatalf("self update %s: %s", v, r)
		}
	}
	t0 := time.Now()
	if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "self", "update", "2.0.1"); r.code != 0 {
		t.Fatal(r)
	}
	full := time.Since(t0)
	vs := []string{"2.0.0", "2.0.1", "2.0.2"}
	problems := map[string]int{}
	records := 0
	for _, kind := range []string{"update", "rollback"} {
		campaign(t, 50, time.Minute, func(i int) {
			cur := release.State(h.e.home).Current
			args := []string{"self", "rollback"}
			if kind == "update" {
				args = []string{"self", "update", vs[(slices.Index(vs, cur)+1+i%2)%3]}
			}
			g := startGroup(t, killableJK(t, h, dir, []string{"JK_AUTO_UPDATE=0"}, args...))
			time.Sleep(time.Duration(rand.Int64N(int64(full))))
			g.kill(t)
			if fileExists(filepath.Join(h.e.home, "versions", "activating")) {
				records++
				var wg sync.WaitGroup
				for range 8 {
					wg.Go(func() {
						ctx, cancel := context.WithTimeout(context.Background(), commandLimit)
						defer cancel()
						cmd := h.e.command(ctx, dir, append(slices.Clone(h.vars), "JK_AUTO_UPDATE=0"), h.jk, "--version")
						cmd.WaitDelay = 5 * time.Second
						_ = cmd.Run()
					})
				}
				wg.Wait()
			}
			if p := coherentAfterKill(t, h, dir); p != "" {
				problems[kind+": "+p]++
				t.Logf("%s round %d: %s", kind, i, p)
				return
			}
			next := vs[(slices.Index(vs, release.State(h.e.home).Current)+1)%3]
			if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "self", "update", next); r.code != 0 {
				problems[kind+": cannot update after kill: "+r.stderr]++
			}
		})
	}
	t.Logf("records left by kills: %d", records)
	if len(problems) > 0 {
		t.Errorf("problems: %v", problems)
	}
	if l := leftTemporaries(h); len(l) > 0 {
		t.Errorf("temporaries left: %v", l)
	}
}

// TestKillInstaller: kill -9 of install.sh at random points over a home a jk manages never
// leaves it incoherent (no bin/jk, or a binary another version than current).
func TestKillInstaller(t *testing.T) {
	h := newUpdateHome(t, "2.0.0")
	dir := fixture(t, "duo")
	inst := func(v string) *exec.Cmd {
		return installer(t, h, dir, v)
	}
	t0 := time.Now()
	if out, err := inst("2.0.1").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	full := time.Since(t0)
	problems := map[string]int{}
	vs := []string{"2.0.0", "2.0.1", "2.0.2"}
	campaign(t, 200, 2*time.Minute, func(i int) {
		cur := release.State(h.e.home).Current
		tgt := vs[(slices.Index(vs, cur)+1)%3]
		g := startGroup(t, inst(tgt))
		time.Sleep(time.Duration(rand.Int64N(int64(full))))
		g.kill(t)
		if p := coherentAfterKill(t, h, dir); p != "" {
			problems[p]++
			t.Logf("round %d (to %s from %s): %s", i, tgt, cur, p)
			if out, err := inst(cur).CombinedOutput(); err != nil {
				t.Fatalf("repair: %v %s", err, out)
			}
		}
	})
	if len(problems) > 0 {
		t.Errorf("installer kills: %v", problems)
	}
}

// TestRecordThenInstaller: a record a killed jk self update 2.0.1 left, then the person's
// install.sh of 2.0.2: the install wins, and no jk after it moves the home back.
func TestRecordThenInstaller(t *testing.T) {
	h := newUpdateHome(t, "2.0.0")
	dir := fixture(t, "duo")
	for _, v := range []string{"2.0.1", "2.0.0"} {
		if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "self", "update", v); r.code != 0 {
			t.Fatal(r)
		}
	}
	j := "before staged \nbefore notice \nbefore previous 2.0.1\nbefore current 2.0.0\nbefore trial \n" +
		"after staged \nafter notice \nafter previous 2.0.0\nafter current 2.0.1\nafter trial \n"
	write(t, filepath.Join(h.e.home, "versions", "activating"), j)
	if out, err := installer(t, h, dir, "2.0.2").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "--version")
	if !strings.Contains(r.stdout, "2.0.2") || release.State(h.e.home).Current != "2.0.2" {
		t.Errorf("the person's install of 2.0.2 was undone by a stale record: jk says %q, current %s", strings.TrimSpace(r.stdout), release.State(h.e.home).Current)
	}
	if p := coherentAfterKill(t, h, dir); p != "" {
		t.Error(p)
	}
}

// TestConcurrentActivations: two, three and eight activations of mixed kinds at once leave the
// home coherent.
func TestConcurrentActivations(t *testing.T) {
	h := newUpdateHome(t, "2.0.0")
	dir := fixture(t, "duo")
	for _, v := range []string{"2.0.1", "2.0.2", "2.0.0"} {
		if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "self", "update", v); r.code != 0 {
			t.Fatal(r)
		}
	}
	kinds := [][]string{{"self", "update", "2.0.0"}, {"self", "update", "2.0.1"}, {"self", "update", "2.0.2"}, {"self", "rollback"}}
	problems := map[string]int{}
	for _, n := range []int{2, 3, 8} {
		for round := 0; round < 10; round++ {
			var wg sync.WaitGroup
			var fails atomic.Int32
			for i := 0; i < n; i++ {
				wg.Go(func() {
					cmd := killableJK(t, h, dir, []string{"JK_AUTO_UPDATE=0"}, kinds[(i+round)%len(kinds)]...)
					if out, err := cmd.CombinedOutput(); err != nil {
						fails.Add(1)
						t.Logf("n=%d round %d: %s", n, round, strings.TrimSpace(string(out)))
					}
				})
			}
			wg.Wait()
			if p := coherentAfterKill(t, h, dir); p != "" {
				problems[fmt.Sprintf("n=%d: %s", n, p)]++
			}
		}
	}
	if len(problems) > 0 {
		t.Errorf("concurrent: %v", problems)
	}
}

// TestLockAndRecord: a holder of the activation lock never hangs an ordinary invocation or a
// build (the daemon only tries it); a person's verb waits for it, saying so; records a broken jk
// left are cleared with a warning, one a newer jk left is left alone, and an explicit update
// supersedes it.
func TestLockAndRecord(t *testing.T) {
	h := newUpdateHome(t, "2.0.0")
	dir := fixture(t, "duo")
	if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "self", "update", "2.0.1"); r.code != 0 {
		t.Fatal(r)
	}
	lock := filepath.Join(h.e.home, "versions", "activation.lock")
	timed := func(extra []string, args ...string) result {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), commandLimit)
		defer cancel()
		cmd := h.e.command(ctx, dir, append(slices.Clone(h.vars), extra...), h.jk, args...)
		cmd.WaitDelay = 5 * time.Second
		var so, se bytes.Buffer
		cmd.Stdout, cmd.Stderr = &so, &se
		t0 := time.Now()
		err := cmd.Run()
		r := result{stdout: so.String(), stderr: se.String(), wall: time.Since(t0)}
		if err != nil {
			r.code = -1
			if x, ok := err.(*exec.ExitError); ok {
				r.code = x.ExitCode()
			}
		}
		if ctx.Err() != nil {
			r.stderr += fmt.Sprintf("\n(jk %s still ran after %v, and was killed)", strings.Join(args, " "), commandLimit)
		}
		return r
	}
	// waited: an invocation that must only try the lock waited for it instead. A waiting jk says
	// so after lockNoticeAfter (2 s) and gives up at lockWaitLimit (30 s); one that only tried
	// returns with neither, however loaded the machine. Its wall is not the measure.
	waited := func(r result) bool {
		return strings.Contains(r.stderr, "waiting for") || r.wall >= 30*time.Second
	}
	unlock, err := cas.LockFile(lock)
	if err != nil {
		t.Fatal(err)
	}
	if r := timed(nil, "--version"); r.code != 0 || waited(r) || strings.TrimSpace(r.stdout) != "jk 2.0.1" {
		t.Errorf("lock held, no record: --version: %s", r)
	}
	// A person's verb waits, says who it waits for after 2 s, and goes on when the lock is free.
	go func() { time.Sleep(3500 * time.Millisecond); unlock() }()
	if r := timed([]string{"JK_AUTO_UPDATE=0"}, "self", "update", "2.0.0"); r.code != 0 || !strings.Contains(r.stderr, "waiting for") || release.State(h.e.home).Current != "2.0.0" {
		t.Errorf("lock held 3.5 s: self update 2.0.0 should wait, say so, then update: %s", r)
	}
	unlock, _ = cas.LockFile(lock)
	j := "before staged \nbefore notice \nbefore previous 2.0.1\nbefore current 2.0.0\nbefore trial \n" +
		"after staged \nafter notice \nafter previous 2.0.0\nafter current 2.0.1\nafter trial \n"
	write(t, filepath.Join(h.e.home, "versions", "activating"), j)
	if r := timed(nil, "--version"); r.code != 0 || waited(r) || strings.TrimSpace(r.stdout) != "jk 2.0.0" {
		t.Errorf("lock held, record: --version (the binary it is, without recovering): %s", r)
	}
	if r := timed(nil, "build", "-S"); r.code != 0 {
		t.Errorf("lock held, record: build: %s", r)
	}
	unlock()
	if p := coherentAfterKill(t, h, dir); p != "" {
		t.Errorf("after the lock was freed: %s", p)
	}

	// A daemon with a version staged and the lock held swaps nothing and holds no build up; once
	// the lock is free it swaps at the next idle boundary.
	_ = h.run(t, dir, nil, "daemon", "stop")
	for _, v := range []string{"2.0.2", "2.0.1"} {
		if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "self", "update", v); r.code != 0 {
			t.Fatal(r)
		}
	}
	h.rel.latest(t, h.site, "2.0.2", 0)
	unlock, _ = cas.LockFile(lock)
	write(t, filepath.Join(h.e.home, "versions", "staged"), "2.0.2\n")
	for range 2 {
		if r := timed(nil, "build", "-S"); r.code != 0 {
			t.Errorf("lock held, staged, daemon up: build: %s", r)
		}
		time.Sleep(1500 * time.Millisecond)
	}
	if st := release.State(h.e.home); st.Current != "2.0.1" {
		t.Errorf("swapped while the lock was held: %+v", st)
	}
	unlock()
	h.waitCurrent(t, "2.0.2")
	_ = h.run(t, dir, nil, "daemon", "stop")
	if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "self", "update", "2.0.1"); r.code != 0 {
		t.Fatal(r)
	}

	cur := release.State(h.e.home).Current
	records := map[string]struct {
		body    string
		cleared bool
	}{
		"garbage":   {"garbage\n", true},
		"truncated": {j[:len(j)/2], true},
		"after not installed": {"before staged \nbefore notice \nbefore previous 2.0.0\nbefore current " + cur + "\nbefore trial \n" +
			"after staged \nafter notice \nafter previous 2.0.0\nafter current 9.9.9\nafter trial \n", true},
		"neither installed": {"before staged \nbefore notice \nbefore previous \nbefore current 8.8.8\nbefore trial \n" +
			"after staged \nafter notice \nafter previous \nafter current 9.9.9\nafter trial \n", true},
		"newer jk (a pointer this jk does not know)": {"before staged \nbefore notice \nbefore previous 2.0.0\nbefore current 2.0.1\nbefore trial \nbefore channel stable\n" +
			"after staged \nafter notice \nafter previous 2.0.1\nafter current 2.0.2\nafter trial \nafter channel beta\n", false},
	}
	for name, c := range records {
		write(t, filepath.Join(h.e.home, "versions", "activating"), c.body)
		v := timed(nil, "--version")
		left := fileExists(filepath.Join(h.e.home, "versions", "activating"))
		if v.code != 0 || waited(v) || left == c.cleared {
			t.Errorf("record %s: --version %s; record left %v (want %v)", name, v, left, !c.cleared)
		}
		if c.cleared && !strings.Contains(v.stderr, "versions/activating") && !strings.Contains(v.stderr, `versions\activating`) {
			t.Errorf("record %s: cleared without a warning naming it: %s", name, v)
		}
		if up := timed([]string{"JK_AUTO_UPDATE=0"}, "self", "update", "2.0.1"); up.code != 0 {
			t.Errorf("record %s: self update 2.0.1: %s", name, up)
		}
		if p := coherentAfterKill(t, h, dir); p != "" {
			t.Errorf("record %s: %s", name, p)
		}
		_ = os.Remove(filepath.Join(h.e.home, "versions", "activating"))
	}
}

// TestOffSwitchAsksTheSiteNothing: with the switch off (each of its forms) the daemon asks the site nothing, and
// one turned off in the config while the daemon runs is obeyed at the next check.
func TestOffSwitchAsksTheSiteNothing(t *testing.T) {
	h := newUpdateHome(t, "2.0.0")
	dir := fixture(t, "duo")
	var mu sync.Mutex
	var reqs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		reqs = append(reqs, r.URL.Path)
		mu.Unlock()
		http.FileServer(http.Dir(h.site)).ServeHTTP(w, r)
	}))
	defer srv.Close()
	h.setSite(t, srv.URL)
	take := func() []string { mu.Lock(); defer mu.Unlock(); r := reqs; reqs = nil; return r }
	h.rel.latest(t, h.site, "2.0.1", 0)
	cases := []struct {
		name  string
		setup func()
		start []string
	}{
		{"spawned with JK_AUTO_UPDATE=0", func() {}, []string{"JK_AUTO_UPDATE=0"}},
		{"spawned with CI=true", func() {}, []string{"CI=true"}},
		{"config auto-update=false", func() { h.config(t, "[config]\nauto-update = false\n") }, nil},
		{"spawned with JK_AUTO_UPDATE=off", func() {}, []string{"JK_AUTO_UPDATE=off"}},
		{"spawned with JK_AUTO_UPDATE=no", func() {}, []string{"JK_AUTO_UPDATE=no"}},
		{"spawned with CI=1", func() {}, []string{"CI=1"}},
	}
	for _, c := range cases {
		h.config(t, "")
		c.setup()
		take()
		if r := h.run(t, dir, c.start, "build", "-S"); r.code != 0 {
			t.Fatalf("%s: %s", c.name, r)
		}
		time.Sleep(2500 * time.Millisecond)
		if got := take(); len(got) > 0 {
			t.Errorf("%s: the daemon asked the site %v", c.name, got)
		}
		_ = h.run(t, dir, nil, "daemon", "stop")
		if dirExists(filepath.Join(h.e.home, "versions", "2.0.1")) {
			t.Errorf("%s: 2.0.1 fetched", c.name)
			_ = os.RemoveAll(filepath.Join(h.e.home, "versions", "2.0.1"))
		}
	}
	// Turned off in the config while the daemon runs: obeyed at the next check.
	h.config(t, "")
	h.rel.latest(t, h.site, "2.0.0", 0)
	if r := h.run(t, dir, nil, "build", "-S"); r.code != 0 {
		t.Fatal(r)
	}
	time.Sleep(1500 * time.Millisecond)
	h.config(t, "[config]\nauto-update = false\n")
	time.Sleep(1500 * time.Millisecond) // a check that read the switch before it was turned off ends
	h.rel.latest(t, h.site, "2.0.1", 0)
	take()
	time.Sleep(2500 * time.Millisecond)
	if got := take(); len(got) > 0 || release.State(h.e.home).Current != "2.0.0" {
		t.Errorf("config turned off while running: requests %v; current %s", got, release.State(h.e.home).Current)
	}
	_ = h.run(t, dir, nil, "daemon", "stop")
	_ = transport.ReadPID(transport.Paths(h.e.home))
}

// TestUpdateSiteFromHomeOnly: the background update fetches only from the site and keys the binary was
// built with and the home's config.toml; an environment that names another site and key (a shell,
// a project's .envrc, an agent) moves it nowhere. jk self update, which a person runs, reads them
// and says so in one line.
func TestUpdateSiteFromHomeOnly(t *testing.T) {
	h := newUpdateHome(t, "2.0.0")
	dir := fixture(t, "duo")
	var mu sync.Mutex
	var asked []string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.URL.Path)
		mu.Unlock()
		http.FileServer(http.Dir(h.site)).ServeHTTP(w, r)
	}))
	defer other.Close()
	_, otherKey, _ := ed25519.GenerateKey(crand.Reader)
	env := []string{"JK_RELEASES_URL=" + other.URL, "JK_RELEASE_KEYS=" + base64.StdEncoding.EncodeToString(otherKey.Public().(ed25519.PublicKey))}
	h.rel.latest(t, h.site, "2.0.1", 0)
	if r := h.run(t, dir, env, "build", "-S"); r.code != 0 {
		t.Fatal(r)
	}
	h.waitStaged(t, "2.0.1")
	_ = h.run(t, dir, nil, "daemon", "stop")
	mu.Lock()
	got := slices.Clone(asked)
	mu.Unlock()
	if len(got) > 0 {
		t.Errorf("the background update asked the environment's site: %v", got)
	}
	// The person's own update reads the environment, and says where from.
	r := h.run(t, dir, []string{"JK_RELEASES_URL=" + h.url}, "--no-ansi", "self", "update", "2.0.1")
	if r.code != 0 || !strings.Contains(r.stderr, "JK_RELEASES_URL") {
		t.Errorf("self update from the environment's site: %s", r)
	}
}

// TestUpdateNoticeOnceInEveryMode: the first invocation after a swap says jk was updated once, in every mode: an
// agent's (whose held lines a verdict replaces) included.
func TestUpdateNoticeOnceInEveryMode(t *testing.T) {
	h := newUpdateHome(t, "2.0.0")
	dir := fixture(t, "duo")
	if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "self", "update", "2.0.1"); r.code != 0 {
		t.Fatal(r)
	}
	if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "build", "-S"); r.code != 0 {
		t.Fatal(r)
	}
	arm := func() {
		write(t, filepath.Join(h.e.home, "versions", "notice"), "2.0.1 2.0.0\n")
		write(t, filepath.Join(h.e.home, "versions", "trial"), "trial 2.0.1 2.0.0\n")
	}
	modes := []struct {
		name  string
		extra []string
		args  []string
		want  string
	}{
		{"plain", []string{"JK_AGENT=0"}, []string{"build", "-S", "--no-ansi"}, "jk 2.0.1 (was 2.0.0)"},
		{"quiet", []string{"JK_AGENT=0"}, []string{"build", "-S", "-q"}, "jk 2.0.1 (was 2.0.0)"},
		{"jsonl", []string{"JK_AGENT=0"}, []string{"build", "-S", "-O", "jsonl"}, `"type":"self-updated","from":"2.0.0","to":"2.0.1"`},
		{"agent (CLAUDECODE=1)", []string{"CLAUDECODE=1"}, []string{"build", "-S"}, "jk 2.0.1 (was 2.0.0)"},
	}
	for _, m := range modes {
		arm()
		r := h.run(t, dir, append([]string{"JK_AUTO_UPDATE=0"}, m.extra...), m.args...)
		if r.code != 0 || strings.Count(r.stdout+r.stderr, m.want) != 1 {
			t.Errorf("%s: the notice %q is not said once: %s", m.name, m.want, r)
		}
	}
}

// TestKillDaemonSwap: kill -9 of the daemon at random points while it checks, stages and swaps: the
// next jk finds the home coherent (it finishes a record and runs as the version current), and a
// build works.
func TestKillDaemonSwap(t *testing.T) {
	h := newUpdateHome(t, "2.0.0")
	dir := fixture(t, "duo")
	for _, v := range []string{"2.0.1", "2.0.2", "2.0.0"} {
		if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "self", "update", v); r.code != 0 {
			t.Fatal(r)
		}
	}
	h.rel.latest(t, h.site, "2.0.2", 0)
	problems := map[string]int{}
	campaign(t, 50, 2*time.Minute, func(i int) {
		if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "self", "update", "2.0.0"); r.code != 0 {
			problems["reset: "+r.stderr]++
			return
		}
		if r := h.run(t, dir, nil, "daemon", "start"); r.code != 0 {
			problems["start: "+r.stderr]++
			return
		}
		p := transport.Paths(h.e.home)
		pid := transport.ReadPID(p)
		// The daemon as it is now (its start instant): the kill below reaches it only while that
		// process still runs and serves this home, never a process that took its pid since.
		o := proc.OwnerOf(pid)
		time.Sleep(time.Duration(rand.Int64N(int64(1500 * time.Millisecond))))
		if pid > 0 && pid != os.Getpid() && servesHome(pid, p.Home) && proc.StopOwner(o) {
			// Gone, not only signalled: a daemon still dying holds the activation lock, and the next
			// jk rightly leaves the record to a later one.
			if !gone(pid, waitLimit) {
				t.Fatalf("round %d: the daemon %d outlived SIGKILL by %v", i, pid, waitLimit)
			}
		}
		if p := coherentAfterKill(t, h, dir); p != "" {
			problems[p]++
			t.Logf("round %d: %s", i, p)
		}
		if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "build", "-S"); r.code != 0 {
			problems["build after kill: "+strings.TrimSpace(r.stderr)]++
		}
		_ = h.run(t, dir, nil, "daemon", "stop")
	})
	if len(problems) > 0 {
		t.Errorf("%v", problems)
	}
}
