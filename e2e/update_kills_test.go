//go:build unix

package e2e

// The background update under kills at random points of every activation (jk self update and
// rollback, the installer, the daemon's swap), concurrent activations, a stuck holder of the
// activation lock, records a broken jk left, the off switch with the site's access log, and what a
// person and an agent see after a swap. The kill campaigns run their default rounds, and
// longRounds times as many under the slow tag (killRounds).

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
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/transport"
)

// killableJK is the test home's jk as a process group of its own (killed whole), its environment the
// harness's, checked.
func killableJK(t *testing.T, h *updateHome, dir string, extra []string, args ...string) *exec.Cmd {
	t.Helper()
	cmd := h.e.command(context.Background(), dir, append(slices.Clone(h.vars), extra...), h.jk, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd
}

// coherentAfterKill runs jk --version (which recovers) and checks that bin, the pointers and the record
// agree: "" when they do.
func coherentAfterKill(t *testing.T, h *updateHome, dir string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := h.e.command(ctx, dir, append(slices.Clone(h.vars), "JK_AUTO_UPDATE=0"), h.jk, "--version")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return fmt.Sprintf("jk --version: %v (%q)", err, out)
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
			if filepath.Base(x) == ".lock" {
				continue
			}
			out = append(out, strings.TrimPrefix(x, h.e.home+"/"))
		}
	}
	return out
}

// killGroup kills cmd's whole process group and waits until none of it is left: a jk the shell
// started may still be dying (and holding the activation lock) when the shell has been reaped, and
// the next jk would then rightly run as the binary it is without recovering.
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

func killGroup(cmd *exec.Cmd) {
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	_ = cmd.Wait()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if err := syscall.Kill(-cmd.Process.Pid, 0); err == syscall.ESRCH {
			return
		}
	}
}

// killRounds is a kill campaign's rounds: def, and longRounds times as many under the slow tag.
func killRounds(def int) int { return def * longRounds }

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
		for i := 0; i < killRounds(50); i++ {
			cur := release.State(h.e.home).Current
			args := []string{"self", "rollback"}
			if kind == "update" {
				args = []string{"self", "update", vs[(slices.Index(vs, cur)+1+i%2)%3]}
			}
			cmd := killableJK(t, h, dir, []string{"JK_AUTO_UPDATE=0"}, args...)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Duration(rand.Int64N(int64(full))))
			killGroup(cmd)
			if fileExists(filepath.Join(h.e.home, "versions", "activating")) {
				records++
				var wg sync.WaitGroup
				for range 8 {
					wg.Go(func() { _ = killableJK(t, h, dir, []string{"JK_AUTO_UPDATE=0"}, "--version").Run() })
				}
				wg.Wait()
			}
			if p := coherentAfterKill(t, h, dir); p != "" {
				problems[kind+": "+p]++
				t.Logf("%s round %d: %s", kind, i, p)
				continue
			}
			next := vs[(slices.Index(vs, release.State(h.e.home).Current)+1)%3]
			if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "self", "update", next); r.code != 0 {
				problems[kind+": cannot update after kill: "+r.stderr]++
			}
		}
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
	root, _ := repoRoot()
	inst := func(v string) *exec.Cmd {
		cmd := h.e.command(context.Background(), dir, append(slices.Clone(h.installVars), "JK_VERSION="+v), "sh", filepath.Join(root, "install.sh"))
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		return cmd
	}
	t0 := time.Now()
	if out, err := inst("2.0.1").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	full := time.Since(t0)
	problems := map[string]int{}
	vs := []string{"2.0.0", "2.0.1", "2.0.2"}
	for i := 0; i < killRounds(200); i++ {
		cur := release.State(h.e.home).Current
		tgt := vs[(slices.Index(vs, cur)+1)%3]
		cmd := inst(tgt)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Duration(rand.Int64N(int64(full))))
		killGroup(cmd)
		if p := coherentAfterKill(t, h, dir); p != "" {
			problems[p]++
			t.Logf("round %d (to %s from %s): %s", i, tgt, cur, p)
			if out, err := inst(cur).CombinedOutput(); err != nil {
				t.Fatalf("repair: %v %s", err, out)
			}
		}
	}
	if len(problems) > 0 {
		t.Errorf("installer kills: %v", problems)
	}
}

// TestRecordThenInstaller: a record a killed jk self update 2.0.1 left, then the person's
// install.sh of 2.0.2: the install wins, and no jk after it moves the home back.
func TestRecordThenInstaller(t *testing.T) {
	h := newUpdateHome(t, "2.0.0")
	dir := fixture(t, "duo")
	root, _ := repoRoot()
	for _, v := range []string{"2.0.1", "2.0.0"} {
		if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "self", "update", v); r.code != 0 {
			t.Fatal(r)
		}
	}
	j := "before staged \nbefore notice \nbefore previous 2.0.1\nbefore current 2.0.0\nbefore trial \n" +
		"after staged \nafter notice \nafter previous 2.0.0\nafter current 2.0.1\nafter trial \n"
	write(t, filepath.Join(h.e.home, "versions", "activating"), j)
	cmd := h.e.command(context.Background(), dir, append(slices.Clone(h.installVars), "JK_VERSION=2.0.2"), "sh", filepath.Join(root, "install.sh"))
	if out, err := cmd.CombinedOutput(); err != nil {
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
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		cmd := h.e.command(ctx, dir, append(slices.Clone(h.vars), extra...), h.jk, args...)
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
		return r
	}
	unlock, err := cas.LockFile(lock)
	if err != nil {
		t.Fatal(err)
	}
	if r := timed(nil, "--version"); r.code != 0 || r.wall > 2*time.Second || strings.TrimSpace(r.stdout) != "jk 2.0.1" {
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
	if r := timed(nil, "--version"); r.code != 0 || r.wall > 2*time.Second || strings.TrimSpace(r.stdout) != "jk 2.0.0" {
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
		if v.code != 0 || v.wall > 2*time.Second || left == c.cleared {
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
	for i := 0; i < killRounds(50); i++ {
		if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "self", "update", "2.0.0"); r.code != 0 {
			problems["reset: "+r.stderr]++
			continue
		}
		if r := h.run(t, dir, nil, "daemon", "start"); r.code != 0 {
			problems["start: "+r.stderr]++
			continue
		}
		pid := transport.ReadPID(transport.Paths(h.e.home))
		time.Sleep(time.Duration(rand.Int64N(int64(1500 * time.Millisecond))))
		if pid > 0 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			// Gone, not only signalled: a daemon still dying holds the activation lock, and the next
			// jk rightly leaves the record to a later one.
			if !gone(pid, time.Minute) {
				t.Fatalf("round %d: the daemon %d outlived SIGKILL by a minute", i, pid)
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
	}
	if len(problems) > 0 {
		t.Errorf("%v", problems)
	}
}
