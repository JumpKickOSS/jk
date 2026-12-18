//go:build unix

package e2e

// The third independent review of the background update (JK-EFKH0): a home named by the
// environment over the installer's bin, a traversal in jk self activate, a stopped holder of the
// lock, kills of the installer's activate child, installers over every state, a probe that fails
// for the machine, and the notice in every mode. R2_ROUNDS sets the kill rounds.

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
)

// R3-1: a second home, controlled by the environment (JK_HOME), whose bin is a symlink to the
// installer's home's bin, whose current names the running version and whose config.toml names
// another site and key. Does the background update write the other key's release into the real
// home's bin?
func TestR3SymlinkedBinHome(t *testing.T) {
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
		out, err := cmd.CombinedOutput()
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
	log, _ := os.ReadFile(filepath.Join(evil, "daemon", "jkd.log"))
	t.Logf("evil home daemon log tail:\n%s", logTail(string(log), 15))
	_, _ = evilRun("daemon", "stop")
	if changed {
		t.Errorf("REPRODUCED: the background update of an environment-named home replaced the installer's home's bin/jk with a release signed by a key only that home's config trusts")
	}
}

// R3-1b: jk self activate with a version that climbs out of versions/, or a directory laid out
// by hand with its INSTALLED written by hand.
func TestR3ActivateTraversal(t *testing.T) {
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
	if err := release.SealInstalled(out, "nothing.tar.gz", strings.Repeat("0", 64), stranger); err != nil {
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

// R3-2: SIGSTOP a jk self update in the middle of its activation; what ordinary verbs, a build,
// a waiting person's verb and the daemon do.
func TestR3StoppedHolder(t *testing.T) {
	h := newUpdateHome(t, "2.0.0")
	dir := fixture(t, "duo")
	for _, v := range []string{"2.0.1", "2.0.0"} {
		if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "self", "update", v); r.code != 0 {
			t.Fatal(r)
		}
	}
	_ = h.run(t, dir, nil, "daemon", "stop")
	rec := filepath.Join(h.e.home, "versions", "activating")
	var cmd *exec.Cmd
	for attempt := 0; ; attempt++ {
		if attempt == 40 {
			t.Fatal("never caught the activation in the act")
		}
		cmd = r2cmd(t, h, dir, []string{"JK_AUTO_UPDATE=0"}, "self", "update", "2.0.1")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		caught := false
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); {
			if _, err := os.Stat(rec); err == nil {
				// a random extra delay inside the activation
				time.Sleep(time.Duration(rand.IntN(40)) * time.Millisecond)
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGSTOP)
				caught = fileExists(rec)
				break
			}
			if cmd.ProcessState != nil {
				break
			}
		}
		if caught {
			break
		}
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGCONT)
		_ = cmd.Wait()
		// put it back to 2.0.0 for the next attempt
		if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "self", "update", "2.0.0"); r.code != 0 {
			t.Fatal(r)
		}
	}
	defer func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGCONT); _ = cmd.Wait() }()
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
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGCONT)
	_ = cmd.Wait()
	if p := r2coherent(t, h, dir); p != "" {
		t.Errorf("after SIGCONT: %s", p)
	}
}

// R3-2b: the lock held while the holder file names a live, unrelated process.
func TestR3HolderNamesStranger(t *testing.T) {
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

// R3-3: kills of install.sh's jk self activate child specifically.
func TestR3KillInstallerActivate(t *testing.T) {
	h := newUpdateHome(t, "2.0.0")
	dir := fixture(t, "duo")
	root, _ := repoRoot()
	inst := func(v string) *exec.Cmd {
		cmd := h.e.command(context.Background(), dir, append(slices.Clone(h.installVars), "JK_VERSION="+v), "sh", filepath.Join(root, "install.sh"))
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		return cmd
	}
	vs := []string{"2.0.0", "2.0.1", "2.0.2"}
	for _, v := range vs[1:] {
		if out, err := inst(v).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	findActivate := func(pgid int) int {
		ents, _ := os.ReadDir("/proc")
		for _, e := range ents {
			pid, err := strconv.Atoi(e.Name())
			if err != nil {
				continue
			}
			if g, _ := syscall.Getpgid(pid); g != pgid {
				continue
			}
			b, _ := os.ReadFile("/proc/" + e.Name() + "/cmdline")
			if strings.Contains(string(b), "self\x00activate") {
				return pid
			}
		}
		return 0
	}
	problems := map[string]int{}
	caught := 0
	rounds := r2rounds(60)
	for i := 0; i < rounds; i++ {
		cur := release.State(h.e.home).Current
		tgt := vs[(slices.Index(vs, cur)+1)%3]
		cmd := inst(tgt)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		pid := 0
		for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline) && pid == 0; {
			pid = findActivate(cmd.Process.Pid)
		}
		if pid != 0 {
			caught++
			time.Sleep(time.Duration(rand.IntN(60000)) * time.Microsecond)
			if i%2 == 0 {
				_ = syscall.Kill(pid, syscall.SIGKILL) // the child alone; the script goes on (and dies)
				_ = cmd.Wait()
			} else {
				r2kill(cmd)
			}
		} else {
			r2kill(cmd)
		}
		if p := r2coherent(t, h, dir); p != "" {
			problems[p]++
			t.Logf("round %d (to %s from %s): %s", i, tgt, cur, p)
			if out, err := inst(cur).CombinedOutput(); err != nil {
				t.Fatalf("repair: %v %s", err, out)
			}
		}
		if l := r2leftovers(h); len(l) > 0 {
			problems["leftovers"]++
			t.Logf("round %d leftovers after a jk ran: %v", i, l)
		}
	}
	t.Logf("caught the activate child in %d of %d rounds", caught, rounds)
	if len(problems) > 0 {
		t.Errorf("activate-child kills: %v", problems)
	}
}

// R3-3b: two installers at once, and installs over states.
func TestR3InstallerStates(t *testing.T) {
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
		if p := r2coherent(t, h, dir); p != "" {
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
	if p := r2coherent(t, h, dir); p != "" {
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
	if p := r2coherent(t, h, dir); p != "" {
		t.Error(p)
	}
	// a cross-platform unpack must not touch current
	cur := release.State(h.e.home)
	other := "darwin/arm64"
	r = inst("2.0.2", "JK_INSTALL_PLATFORM="+other)
	t.Logf("cross install: code %d %s; current before %+v after %+v", r.code, strings.TrimSpace(r.stderr), cur, release.State(h.e.home))
}

// R3-6: the off switch over a long daemon life with jobs (R3_LONG=1: ten minutes).
func TestR3OffSwitchLong(t *testing.T) {
	if os.Getenv("R3_LONG") == "" {
		t.Skip("R3_LONG")
	}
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
	h.rel.latest(t, h.site, "2.0.1", 0)
	for _, off := range [][]string{{"CI=true"}, {"JK_AUTO_UPDATE=0"}} {
		mu.Lock()
		reqs = nil
		mu.Unlock()
		end := time.Now().Add(5 * time.Minute)
		n := 0
		for time.Now().Before(end) {
			if r := h.run(t, dir, off, "build", "--no-ansi"); r.code != 0 {
				t.Fatalf("%v: %s", off, r)
			}
			n++
			time.Sleep(10 * time.Second)
		}
		_ = h.run(t, dir, nil, "daemon", "stop")
		mu.Lock()
		t.Logf("%v: %d builds over 5 min; requests %v; current %+v", off, n, reqs, release.State(h.e.home))
		if len(reqs) > 0 {
			t.Errorf("%v: requests %v", off, reqs)
		}
		mu.Unlock()
	}
}

// R3-8: a home as 0.73.1 left it: R3_OLD_JK is v0.73.1's jk built with -X main.version=1.9.0.
func TestR3FromOldHome(t *testing.T) {
	old := os.Getenv("R3_OLD_JK")
	if old == "" {
		t.Skip("R3_OLD_JK")
	}
	h := newUpdateHome(t, "2.0.0") // only for the site and an env; the home is rebuilt below
	dir := fixture(t, "duo")
	_ = h.run(t, dir, nil, "daemon", "stop")
	if err := os.RemoveAll(h.e.home); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"bin", "versions/1.9.0/bin"} {
		if err := os.MkdirAll(filepath.Join(h.e.home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(old)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"bin/jk", "versions/1.9.0/bin/jk"} {
		if err := os.WriteFile(filepath.Join(h.e.home, p), b, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.Symlink("jk", filepath.Join(h.e.home, "bin", "jkx"))
	write(t, filepath.Join(h.e.home, "versions", "current"), "1.9.0\n")
	h.rel.latest(t, h.site, "2.0.0", 0)
	// its own jk self update, as a person runs it (the old jk reads the environment)
	r := h.run(t, dir, []string{"JK_RELEASES_URL=" + h.url, "JK_RELEASE_KEYS=" + h.rel.key}, "--no-ansi", "self", "update")
	t.Logf("old jk self update: code %d\nstdout %s\nstderr %s", r.code, r.stdout, r.stderr)
	ents, _ := os.ReadDir(filepath.Join(h.e.home, "versions"))
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	t.Logf("versions/: %v; current %+v; 2.0.0 INSTALLED present %v", names, release.State(h.e.home), fileExists(filepath.Join(h.e.home, "versions", "2.0.0", "INSTALLED")))
	v := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "--version")
	t.Logf("jk --version: %q %q", strings.TrimSpace(v.stdout), strings.TrimSpace(v.stderr))
	// the first background update: the home's config names the site as the built-in one would
	h.config(t, "")
	h.rel.latest(t, h.site, "2.0.1", 0)
	bld := h.run(t, dir, nil, "build", "-S")
	t.Logf("build: code %d %s", bld.code, bld.stderr)
	ok := true
	for deadline := time.Now().Add(60 * time.Second); release.State(h.e.home).Current != "2.0.1"; time.Sleep(200 * time.Millisecond) {
		if time.Now().After(deadline) {
			ok = false
			break
		}
	}
	log, _ := os.ReadFile(filepath.Join(h.e.home, "daemon", "jkd.log"))
	t.Logf("background update reached 2.0.1: %v; current %+v; log:\n%s", ok, release.State(h.e.home), logTail(string(log), 20))
	n := h.run(t, dir, nil, "--no-ansi", "build", "-S")
	t.Logf("first invocation after: code %d stderr %q", n.code, n.stderr)
	rb := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "--no-ansi", "self", "rollback")
	t.Logf("self rollback: code %d stderr %q; current %+v", rb.code, rb.stderr, release.State(h.e.home))
	st := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "--no-ansi", "self", "status")
	t.Logf("self status: %s %s", st.stdout, st.stderr)
	_ = h.run(t, dir, nil, "daemon", "stop")
}

// R3-4: a bad release (its daemon never starts) swapped in; the one invocation that runs its
// trial meets a machine-side failure for the old version's probe too (here a transport setting
// for that one command). What is current afterwards, and what does every later command do?
func TestR3ProbeFailKeepsBad(t *testing.T) {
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

// R3-7: the notice on a terminal (a pty), and -O jsonl's streams.
func TestR3NoticeModes(t *testing.T) {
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
	cmd := h.e.command(context.Background(), dir, append(slices.Clone(h.vars), "JK_AUTO_UPDATE=0", "JK_AGENT=0", "TERM=xterm-256color", "NO_COLOR="),
		"python3", "-I", "-c", "import pty,sys; pty.spawn(sys.argv[1:])", h.jk, "build", "-S")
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
