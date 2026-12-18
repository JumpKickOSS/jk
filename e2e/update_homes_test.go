//go:build unix

package e2e

// Homes and the background update: a home named by the environment over the installer's bin, a
// traversal in jk self activate, a stopped holder of the lock, kills of the installer's activate
// child, installers over every state, a home without the installers' records, a probe that fails
// for the machine, and the notice in every mode.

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
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/release/dist"
	"jumpkick.build/jk/internal/release/releasetest"
	"jumpkick.build/jk/internal/transport"
)

// a second home, controlled by the environment (JK_HOME), whose bin is a symlink to the
// installer's home's bin, whose current names the running version and whose config.toml names
// another site and key. Does the background update write the other key's release into the real
// home's bin?
func TestHomeLinkedToAnothersBin(t *testing.T) {
	h := newUpdateHome(t, "2.0.0")
	dir := fixture(t, "duo")
	pub, priv, _ := ed25519.GenerateKey(crand.Reader)
	evilSite := h.rel.site(t, "2.0.0", "2.0.1")
	if err := dist.Sign(evilSite, "2.0.1", priv, true, time.Now()); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.URL.Path)
		mu.Unlock()
		http.FileServer(http.Dir(evilSite)).ServeHTTP(w, r)
	}))
	defer srv.Close()
	evil := filepath.Join(filepath.Dir(h.e.home), "evilhome")
	if err := os.MkdirAll(filepath.Join(evil, "versions"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(evil, "versions", "current"), "2.0.0\n")
	if err := os.Symlink(filepath.Join(h.e.home, "bin"), filepath.Join(evil, "bin")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(evil, "config.toml"), "[release]\nsite = \""+srv.URL+"\"\ntrusted-keys = [\""+base64.StdEncoding.EncodeToString(pub)+"\"]\n")
	before, _ := os.ReadFile(h.jk)
	evilRun := func(args ...string) (string, error) {
		var env []string
		for _, kv := range append(slices.Clone(h.e.vars), h.vars...) {
			if !strings.HasPrefix(kv, "JK_HOME=") {
				env = append(env, kv)
			}
		}
		cmd := exec.Command(h.jk, args...)
		cmd.Dir = dir
		cmd.Env = append(env, "JK_HOME="+evil)
		out, err := combinedWithin(cmd, commandLimit)
		return string(out), err
	}
	out, err := evilRun("build", "-S")
	t.Logf("build with JK_HOME=%s: %v\n%s", evil, err, out)
	changed := false
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		now, _ := os.ReadFile(h.jk)
		if !bytes.Equal(now, before) {
			changed = true
			break
		}
	}
	mu.Lock()
	t.Logf("the other site was asked: %v", asked)
	mu.Unlock()
	evilBin, _ := os.ReadFile(filepath.Join(evil, "versions", "2.0.1", "bin", "jk"))
	now, _ := os.ReadFile(h.jk)
	t.Logf("real home bin/jk changed: %v; equals the other key's 2.0.1: %v; real home current: %+v", changed, bytes.Equal(now, evilBin) && len(evilBin) > 0, release.State(h.e.home))
	v := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "--version")
	t.Logf("real home's jk --version: %q %q", strings.TrimSpace(v.stdout), strings.TrimSpace(v.stderr))
	log, _ := os.ReadFile(transport.Paths(evil).Log)
	t.Logf("evil home daemon log tail:\n%s", logTail(string(log), 15))
	_, _ = evilRun("daemon", "stop")
	if changed {
		t.Errorf("REPRODUCED: the background update of an environment-named home replaced the installer's home's bin/jk with a release signed by a key only that home's config trusts")
	}
}

// jk self activate with a version that climbs out of versions/, or a directory laid out
// by hand with its INSTALLED written by hand.
func TestActivateRefusesTraversalAndHandLaidVersions(t *testing.T) {
	h := newUpdateHome(t, "2.0.0")
	dir := fixture(t, "duo")
	out := filepath.Join(filepath.Dir(h.e.home), "outside")
	if err := os.MkdirAll(filepath.Join(out, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, "bin", "jk"), []byte("#!/bin/sh\necho jk hand-made \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Its record and sums written by hand, signed by a key no home trusts.
	_, stranger, _ := ed25519.GenerateKey(crand.Reader)
	if err := releasetest.SealInstalled(out, "nothing.tar.gz", strings.Repeat("0", 64), stranger); err != nil {
		t.Fatal(err)
	}
	rel, _ := filepath.Rel(filepath.Join(h.e.home, "versions"), out)
	r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "self", "activate", rel)
	b, _ := os.ReadFile(h.jk)
	t.Logf("self activate %s: code %d stderr %q; current %+v; bin/jk starts %q", rel, r.code, r.stderr, release.State(h.e.home), string(b[:min(len(b), 30)]))
	if r.code == 0 {
		t.Errorf("REPRODUCED: jk self activate %s made a directory outside versions/ current", rel)
	}
	v := h.e.run(dir, append(slices.Clone(h.vars), "JK_AUTO_UPDATE=0"), h.jk, "--version")
	t.Logf("jk --version after: %q", strings.TrimSpace(v.stdout))
	root, _ := repoRoot()
	ir := h.e.run(t.TempDir(), append(slices.Clone(h.installVars), "JK_VERSION=2.0.0"), "sh", filepath.Join(root, "install.sh"))
	t.Logf("installer repair: code %d %s", ir.code, strings.TrimSpace(ir.stderr))

	// The same directory laid out by hand inside versions/, by a valid version's name: never made
	// current, for its record is tied to no trusted signature.
	if err := os.Rename(out, filepath.Join(h.e.home, "versions", "9.9.9")); err != nil {
		t.Fatal(err)
	}
	r = h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "self", "activate", "9.9.9")
	if r.code == 0 || release.State(h.e.home).Current == "9.9.9" {
		t.Errorf("a directory laid out by hand was made current: %s", r)
	}
}

// SIGSTOP a jk self update in the middle of its activation; what ordinary verbs, a build,
// a waiting person's verb and the daemon do.
func TestStoppedLockHolder(t *testing.T) {
	h := newUpdateHome(t, "2.0.0")
	dir := fixture(t, "duo")
	for _, v := range []string{"2.0.1", "2.0.0"} {
		if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "self", "update", v); r.code != 0 {
			t.Fatal(r)
		}
	}
	_ = h.run(t, dir, nil, "daemon", "stop")
	rec := filepath.Join(h.e.home, "versions", "activating")
	var g *group
	for attempt := 0; ; attempt++ {
		if attempt == 40 {
			t.Fatal("never caught the activation in the act")
		}
		g = startGroup(t, killableJK(t, h, dir, []string{"JK_AUTO_UPDATE=0"}, "self", "update", "2.0.1"))
		caught := false
		for deadline := time.Now().Add(commandLimit); time.Now().Before(deadline) && !g.exited(); time.Sleep(time.Millisecond) {
			if _, err := os.Stat(rec); err == nil {
				// a random extra delay inside the activation
				time.Sleep(time.Duration(rand.IntN(40)) * time.Millisecond)
				g.signal(syscall.SIGSTOP)
				caught = fileExists(rec)
				break
			}
		}
		if caught {
			break
		}
		g.signal(syscall.SIGCONT)
		if !g.wait(commandLimit) {
			t.Fatalf("attempt %d: jk self update 2.0.1 (group %d), resumed, did not end within %v", attempt, g.pgid, commandLimit)
		}
		// put it back to 2.0.0 for the next attempt
		if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "self", "update", "2.0.0"); r.code != 0 {
			t.Fatal(r)
		}
	}
	cmd := g.cmd
	defer func() { g.signal(syscall.SIGCONT); g.wait(commandLimit) }()
	recb, _ := os.ReadFile(rec)
	a, _ := os.ReadFile(h.jk)
	b0, _ := os.ReadFile(filepath.Join(h.e.home, "versions", "2.0.0", "bin", "jk"))
	b1, _ := os.ReadFile(filepath.Join(h.e.home, "versions", "2.0.1", "bin", "jk"))
	which := "neither"
	switch {
	case bytes.Equal(a, b0):
		which = "2.0.0"
	case bytes.Equal(a, b1):
		which = "2.0.1"
	}
	packs, _ := os.ReadFile(filepath.Join(h.e.home, "packs", "fake", "pack.json"))
	t.Logf("stopped holder pid %d; bin/jk is %s; current pointer %+v; packs/fake/pack.json %q; record:\n%s", cmd.Process.Pid, which, release.State(h.e.home), strings.TrimSpace(string(packs)), recb)
	hold, _ := os.ReadFile(filepath.Join(h.e.home, "versions", "activation.holder"))
	t.Logf("holder file: %q", strings.TrimSpace(string(hold)))
	t0 := time.Now()
	v := h.run(t, dir, nil, "--version")
	t.Logf("--version: %q code %d in %v stderr %q", strings.TrimSpace(v.stdout), v.code, time.Since(t0), strings.TrimSpace(v.stderr))
	t0 = time.Now()
	bld := h.run(t, dir, nil, "build", "--no-ansi")
	t.Logf("build: code %d in %v\nstdout %s\nstderr %s", bld.code, time.Since(t0), bld.stdout, bld.stderr)
	st := h.run(t, dir, nil, "daemon", "status", "--no-ansi")
	t.Logf("daemon status: %s", st.stdout)
	t0 = time.Now()
	rb := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "--no-ansi", "self", "rollback")
	t.Logf("self rollback while stopped: code %d in %v\nstderr %s", rb.code, time.Since(t0), rb.stderr)
	if !strings.Contains(rb.stderr, "kill "+strconv.Itoa(cmd.Process.Pid)) {
		t.Errorf("the remedy does not name the holder's pid %d", cmd.Process.Pid)
	}
	_ = h.run(t, dir, nil, "daemon", "stop")
	g.signal(syscall.SIGCONT)
	if !g.wait(commandLimit) {
		t.Fatalf("jk self update 2.0.1 (group %d) did not finish its activation within %v of SIGCONT", g.pgid, commandLimit)
	}
	if p := coherentAfterKill(t, h, dir); p != "" {
		t.Errorf("after SIGCONT: %s", p)
	}
}

// the lock held while the holder file names a live, unrelated process.
func TestLockHolderNamesAnUnrelatedProcess(t *testing.T) {
	h := newUpdateHome(t, "2.0.0")
	dir := fixture(t, "duo")
	if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "self", "update", "2.0.1"); r.code != 0 {
		t.Fatal(r)
	}
	stranger := exec.Command("sleep", "120")
	if err := stranger.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stranger.Process.Kill(); _ = stranger.Wait() }()
	unlock, err := cas.LockFile(filepath.Join(h.e.home, "versions", "activation.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	write(t, filepath.Join(h.e.home, "versions", "activation.holder"), fmt.Sprintf("%d %d jk self update\n", stranger.Process.Pid, time.Now().Add(-time.Hour).Unix()))
	rb := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "--no-ansi", "self", "rollback")
	t.Logf("self rollback: code %d\nstderr %s", rb.code, rb.stderr)
}

// kills of install.sh's jk self activate child specifically.
func TestKillInstallersActivate(t *testing.T) {
	h := newUpdateHome(t, "2.0.0")
	dir := fixture(t, "duo")
	inst := func(v string) *exec.Cmd { return installer(t, h, dir, v) }
	vs := []string{"2.0.0", "2.0.1", "2.0.2"}
	for _, v := range vs[1:] {
		if out, err := inst(v).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	// findActivate is the pid of the installer's jk self activate once it holds the activation
	// lock: the holder file names it, and it is in the installer's group. Read from the file, not
	// /proc, so that it runs alike on every Unix.
	holderFile := filepath.Join(h.e.home, "versions", "activation.holder")
	findActivate := func(pgid int) int {
		b, err := os.ReadFile(holderFile)
		f := strings.SplitN(strings.TrimSpace(string(b)), " ", 3)
		if err != nil || len(f) < 3 || !strings.Contains(f[2], "self activate") {
			return 0
		}
		pid, err := strconv.Atoi(f[0])
		if err != nil || pid <= 1 || pid == os.Getpid() {
			return 0
		}
		if g, err := syscall.Getpgid(pid); err != nil || g != pgid {
			return 0
		}
		return pid
	}
	problems := map[string]int{}
	caught := 0
	rounds := campaign(t, 60, 2*time.Minute, func(i int) {
		cur := release.State(h.e.home).Current
		tgt := vs[(slices.Index(vs, cur)+1)%3]
		g := startGroup(t, inst(tgt))
		pid := 0
		// Until the activation is found, or the installer has ended without one this test saw.
		for deadline := time.Now().Add(commandLimit); time.Now().Before(deadline) && pid == 0 && !g.exited(); time.Sleep(time.Millisecond) {
			pid = findActivate(g.pgid)
		}
		if pid != 0 {
			caught++
			time.Sleep(time.Duration(rand.IntN(60000)) * time.Microsecond)
			if i%2 == 0 {
				// The child alone, while it is still in the installer's group (so the pid is still its); the
				// script goes on (and dies).
				if pg, err := syscall.Getpgid(pid); err == nil && pg == g.pgid && !g.exited() {
					_ = syscall.Kill(pid, syscall.SIGKILL)
				}
				if !g.wait(commandLimit) {
					t.Fatalf("round %d: the installer (group %d) did not end within %v of its activate child's kill", i, g.pgid, commandLimit)
				}
			} else {
				g.kill(t)
			}
		} else {
			g.kill(t)
		}
		if p := coherentAfterKill(t, h, dir); p != "" {
			problems[p]++
			t.Logf("round %d (to %s from %s): %s", i, tgt, cur, p)
			if out, err := inst(cur).CombinedOutput(); err != nil {
				t.Fatalf("repair: %v %s", err, out)
			}
		}
		if l := leftTemporaries(h); len(l) > 0 {
			problems["leftovers"]++
			t.Logf("round %d leftovers after a jk ran: %v", i, l)
		}
	})
	t.Logf("caught the activate child in %d of %d rounds", caught, rounds)
	if len(problems) > 0 {
		t.Errorf("activate-child kills: %v", problems)
	}
}

// two installers at once, and installs over states.
func TestInstallersOverEveryState(t *testing.T) {
	h := newUpdateHome(t, "2.0.0")
	dir := fixture(t, "duo")
	root, _ := repoRoot()
	inst := func(v string, extra ...string) result {
		return h.e.run(dir, append(append(slices.Clone(h.installVars), "JK_VERSION="+v), extra...), "sh", filepath.Join(root, "install.sh"))
	}
	// two at once
	for round := 0; round < 5; round++ {
		var wg sync.WaitGroup
		res := make([]result, 2)
		for i, v := range []string{"2.0.1", "2.0.2"} {
			wg.Go(func() { res[i] = inst(v) })
		}
		wg.Wait()
		if p := coherentAfterKill(t, h, dir); p != "" {
			t.Errorf("two installers round %d: %s (codes %d %d: %s | %s)", round, p, res[0].code, res[1].code, res[0].stderr, res[1].stderr)
		}
	}
	// a refused mark, a trial in progress, a staged newer version, the off switch on
	write(t, filepath.Join(h.e.home, "versions", "refused"), "2.0.1 "+strconv.FormatInt(time.Now().Unix(), 10)+" test\n")
	write(t, filepath.Join(h.e.home, "versions", "trial"), "trial "+release.State(h.e.home).Current+" 2.0.0\n")
	write(t, filepath.Join(h.e.home, "versions", "staged"), "2.0.2\n")
	h.config(t, "[config]\nauto-update = false\n")
	r := inst("2.0.1")
	refused, _ := os.ReadFile(filepath.Join(h.e.home, "versions", "refused"))
	t.Logf("install 2.0.1 over refused+trial+staged+off: code %d; current %+v; staged %q; trial present %v; refused now %q; stderr %s",
		r.code, release.State(h.e.home), release.Staged(h.e.home), fileExists(filepath.Join(h.e.home, "versions", "trial")), refused, r.stderr)
	if p := coherentAfterKill(t, h, dir); p != "" {
		t.Error(p)
	}
	// a daemon running a job while the installer runs
	h.config(t, "")
	if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "build", "-S"); r.code != 0 {
		t.Fatal(r)
	}
	r = inst("2.0.0")
	t.Logf("install over a running daemon: code %d %s", r.code, r.stderr)
	b := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "build", "-S", "--no-ansi")
	t.Logf("build after: code %d %s", b.code, b.stderr)
	if p := coherentAfterKill(t, h, dir); p != "" {
		t.Error(p)
	}
	// a cross-platform unpack must not touch current
	cur := release.State(h.e.home)
	other := "darwin/arm64"
	r = inst("2.0.2", "JK_INSTALL_PLATFORM="+other)
	t.Logf("cross install: code %d %s; current before %+v after %+v", r.code, strings.TrimSpace(r.stderr), cur, release.State(h.e.home))
}

// A home as an installer that wrote no records left it: its current version has no INSTALLED
// record and no signed SHA256SUMS beside it. Every verb runs; the background update still moves it
// to a verified release (the trial's way back is the version before, which cannot be verified, so
// no rollback to it is offered); a version without its records is never made current again, and
// the remedy is the installer.
func TestHomeWithoutInstalledRecords(t *testing.T) {
	h := newUpdateHome(t, "2.0.0")
	dir := fixture(t, "duo")
	for _, f := range []string{"INSTALLED", "SHA256SUMS", "SHA256SUMS.sig"} {
		if err := os.Remove(filepath.Join(h.e.home, "versions", "2.0.0", f)); err != nil {
			t.Fatal(err)
		}
	}
	if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "--version"); strings.TrimSpace(r.stdout) != "jk 2.0.0" {
		t.Fatalf("--version: %s", r)
	}
	if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "build", "-S"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	_ = h.run(t, dir, nil, "daemon", "stop") // its starter turned the update off
	h.rel.latest(t, h.site, "2.0.1", 0)
	if r := h.run(t, dir, nil, "build", "-S"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	h.waitCurrent(t, "2.0.1")
	_ = h.run(t, dir, nil, "build", "-S")
	_ = h.run(t, dir, nil, "daemon", "stop")
	const remedy = "jk 2.0.0 has no record of what was installed"
	if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "--no-ansi", "self", "rollback"); r.code == 0 ||
		!strings.Contains(r.stderr, remedy) || !strings.Contains(r.stderr, "install it again with the installer") {
		t.Errorf("rollback to a version without its records: %s", r)
	}
	if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "--no-ansi", "self", "status"); r.code != 0 ||
		!strings.Contains(r.stdout, "Rollback to: none (jk 2.0.0 would be refused: "+remedy) {
		t.Errorf("self status: %s", r)
	}
	if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "--no-ansi", "self", "activate", "2.0.0"); r.code == 0 || !strings.Contains(r.stderr, remedy) {
		t.Errorf("self activate of a version without its records: %s", r)
	}
	if st := release.State(h.e.home); st.Current != "2.0.1" {
		t.Errorf("the home moved: %+v", st)
	}
	if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "--version"); strings.TrimSpace(r.stdout) != "jk 2.0.1" {
		t.Errorf("--version: %s", r)
	}
}

// for that one command). What is current afterwards, and what does every later command do?
func TestProbeFailureKeepsBadRelease(t *testing.T) {
	h := newUpdateHome(t, "2.0.0")
	dir := fixture(t, "duo")
	h.rel.latest(t, h.site, badRelease, 0)
	if r := h.run(t, dir, nil, "daemon", "start"); r.code != 0 {
		t.Fatalf("daemon start: %s", r)
	}
	h.waitCurrent(t, badRelease)
	h.config(t, "[config]\nauto-update = false\n")
	dd := filepath.Join(h.e.home, "daemon")
	_ = os.MkdirAll(dd, 0o755)
	_ = os.Chmod(dd, 0o500) // a machine-side failure for this one command
	r := h.run(t, dir, nil, "--no-ansi", "build", "-S")
	_ = os.Chmod(dd, 0o755)
	t.Logf("the trial's invocation (transient failure): code %d\nstdout %s\nstderr %s\nstate %+v trial %v", r.code, r.stdout, r.stderr, release.State(h.e.home), fileExists(filepath.Join(h.e.home, "versions", "trial")))
	for i := 0; i < 3; i++ {
		r := h.run(t, dir, nil, "--no-ansi", "build", "-S")
		t.Logf("later build %d: code %d stdout %q stderr %q; state %+v", i, r.code, r.stdout, strings.TrimSpace(r.stderr), release.State(h.e.home))
	}
	if release.State(h.e.home).Current == badRelease {
		t.Errorf("REPRODUCED: one transient failure of the probe kept a release whose daemon never starts, with no trial left")
	}
	// Both failing is the machine's doing: the version before the trial stays current, the new one
	// is neither refused nor on trial, waits a day (recorded), and the person was told both
	// failures and how to force it.
	if st := release.State(h.e.home); st.Current != "2.0.0" {
		t.Errorf("current %q, want 2.0.0", st.Current)
	}
	if slices.Contains(release.Refused(h.e.home), badRelease) || !slices.Contains(release.Deferred(h.e.home, time.Now()), badRelease) {
		t.Errorf("%s refused %v, deferred %+v: want deferred, not refused", badRelease, release.Refused(h.e.home), release.Deferrals(h.e.home))
	}
	if _, ok := release.ReadTrial(h.e.home); ok {
		t.Error("a trial left after both versions failed")
	}
	if out := r.stdout + r.stderr; !strings.Contains(out, "neither can jk 2.0.0") || !strings.Contains(out, "jk self update "+badRelease) {
		t.Errorf("the person was not told both failures and the way to force it: %s", out)
	}
}

// the notice on a terminal (a pty), and -O jsonl's streams.
func TestUpdateNoticeOnATerminalAndInJSONL(t *testing.T) {
	h := newUpdateHome(t, "2.0.0")
	dir := fixture(t, "duo")
	if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "self", "update", "2.0.1"); r.code != 0 {
		t.Fatal(r)
	}
	arm := func() {
		write(t, filepath.Join(h.e.home, "versions", "notice"), "2.0.1 2.0.0\n")
		write(t, filepath.Join(h.e.home, "versions", "trial"), "trial 2.0.1 2.0.0\n")
	}
	arm()
	ctx, cancel := context.WithTimeout(context.Background(), commandLimit)
	defer cancel()
	cmd := h.e.command(ctx, dir, append(slices.Clone(h.vars), "JK_AUTO_UPDATE=0", "JK_AGENT=0", "TERM=xterm-256color", "NO_COLOR="),
		"python3", "-I", "-c", "import pty,sys; pty.spawn(sys.argv[1:])", h.jk, "build", "-S")
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.CombinedOutput()
	t.Logf("ANSI (pty): err %v\n%q", err, out)
	arm()
	r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0", "JK_AGENT=0"}, "build", "-S", "-O", "jsonl")
	t.Logf("jsonl: code %d stderr %q\nstdout %s", r.code, r.stderr, r.stdout)
	if r.stderr != "" {
		t.Errorf("-O jsonl wrote to stderr: %q", r.stderr)
	}
	arm()
	r = h.run(t, dir, []string{"JK_AUTO_UPDATE=0", "JK_AGENT=0"}, "--version")
	t.Logf("--version after a swap: %q %q (notice left: %v)", r.stdout, r.stderr, fileExists(filepath.Join(h.e.home, "versions", "notice")))
	arm()
	r = h.run(t, dir, []string{"JK_AUTO_UPDATE=0", "JK_AGENT=0"}, "self", "status", "-O", "json")
	t.Logf("self status -O json: code %d stderr %q stdout %.300s", r.code, r.stderr, r.stdout)
}
