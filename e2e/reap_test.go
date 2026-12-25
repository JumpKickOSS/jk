package e2e

// Reaping: every jkd a test causes is stopped, however the test binary ends.
//
// jk spawns jkd detached, in a session of its own (internal/transport), and a daemon idles for
// hours before it exits on its own, so nothing ties one to the test that caused it except its home.
// The harness therefore tracks homes, not processes. Each run of the test binary lists the homes
// its tests made (and the daemons seen serving them) in a registry file under
// <tmp>/jk-e2e-reap, holds a lock on a file beside it for as long as it runs, and stops each
// home's daemon:
//
//   - in the test's t.Cleanup (stopDaemon), as before, with a kill when the daemon does not stop;
//   - at the end of TestMain, for whatever a cleanup missed;
//   - on SIGINT or SIGTERM, before the binary exits;
//   - from a reaper: a copy of the test binary, in a session of its own and deaf to signals, that
//     waits for its parent to close a pipe. It sees end-of-file however the parent ends, including
//     SIGKILL and the -timeout panic, neither of which runs a cleanup;
//   - at the start of the next run, for the registry of any earlier run whose lock is free: the
//     run is gone, and its reaper was killed with it.
//
// The temporary directories the harness makes (a test's, with its homes, and the one of the built
// binaries) are listed there too, and removed wherever the daemons are stopped but no cleanup runs:
// on a signal, by the reaper and by the next run.
//
// A run is known alive by its lock, not by its pid. A pid names a process only in one PID
// namespace, and runs in different ones share a temporary directory: a gate's suites in a sandbox
// (scripts/ci/sandbox.sh, bwrap --unshare-pid) beside a run outside it. Judged by pid, each took
// the other's registry for a dead run's and stopped every daemon its tests had running. A lock is
// the kernel's, seen alike from every namespace, and is released however its holder ends.
//
// A process is signalled only when it is known to serve one of those homes: it answered daemon
// hello on the home's endpoint, or the harness recorded it from the home's PID file (with its
// start instant, so a reused pid is not mistaken for it), or its command line names the home. A
// home outside the temporary directory, or not named jkhome, is never acted on.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/protocol"
)

// reaperEnv, when set, makes the test binary the reaper of the registry file it names.
const reaperEnv = "JK_E2E_REAPER"

// stopGrace is how long a daemon gets to stop after daemon/shutdown (and again after SIGTERM)
// before it is killed.
const stopGrace = 15 * time.Second

// reg is this run's registry; nil in a reaper.
var reg *registry

// stopping is set once the run reaps its daemons on a signal: a test's jk run would spawn another.
var stopping atomic.Bool

// respawnWait is how long a reap waits before looking again for a daemon spawned meanwhile by a
// jk still running (one started just before the reap, or orphaned with its test binary).
const respawnWait = 2 * time.Second

// registry is one run's file of jk homes, the daemons seen serving them and the harness's temporary
// directories, run-<id>.homes: "home <path>", "daemon <pid> <start-ms> <path>" and "dir <path>"
// lines, appended as tests make homes and directories and run jk. The
// run holds lock-<id> beside it (lockOf) while it runs.
type registry struct {
	path    string
	release func() // drops the run's lock and removes its file
	mu      sync.Mutex
	f       *os.File
	seen    map[string][]proc.Owner // home -> daemons recorded for it
	pipe    *os.File                // the reaper's stdin; closing it (or dying) starts the reaper
}

func registryDir() string { return filepath.Join(os.TempDir(), "jk-e2e-reap") }

// startReaping sweeps the registries of dead runs, opens this run's, starts its reaper and stops
// the daemons on SIGINT and SIGTERM. stop reaps what is left and ends the reaper.
func startReaping() (stop func(), err error) {
	dir := registryDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	sweep(dir)
	f, path, release, err := createRegistry(dir)
	if err != nil {
		return nil, err
	}
	r := &registry{path: path, release: release, f: f, seen: map[string][]proc.Owner{}}
	if err := r.startReaper(); err != nil {
		f.Close()
		os.Remove(r.path)
		release()
		return nil, fmt.Errorf("e2e: starting the daemon reaper: %w", err)
	}
	reg = r

	nolog := func(string, ...any) {}
	var once sync.Once
	finish := func(again bool) {
		once.Do(func() {
			stopping.Store(true)
			reapFile(r.path, r.seenCopy(), nolog)
			if again { // tests are still running: one may have been spawning a daemon
				time.Sleep(respawnWait)
				reapFile(r.path, r.seenCopy(), nolog)
			}
			r.mu.Lock()
			r.f.Close()
			r.mu.Unlock()
			os.Remove(r.path)
			r.release()
			r.pipe.Close() // the reaper reads end-of-file, finds no registry and exits
		})
	}
	sigs := make(chan os.Signal, 2)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	go func() {
		s := <-sigs
		fmt.Fprintf(os.Stderr, "e2e: %v: stopping the tests' daemons (again to skip)\n", s)
		go func() { <-sigs; os.Exit(1) }() // the reaper finishes the job
		dirs := readDirs(r.path)           // finish removes the registry
		finish(true)
		removeDirs(dirs)
		os.Exit(1)
	}()
	stop = func() { finish(false) }
	return stop, nil
}

// createRegistry makes this run's registry in dir and takes its lock, which release drops. The
// lock file is made and locked first, under the name a sweep leaves alone for an hour, and only
// then the registry: a run that starts beside this one (another test binary, or this package's
// own child test binaries, which start several at once) sweeps the directory, and never finds this
// run's registry with its lock free.
func createRegistry(dir string) (f *os.File, path string, release func(), err error) {
	lf, err := os.CreateTemp(dir, "lock-*")
	if err != nil {
		return nil, "", nil, err
	}
	unlock, err := lockRun(lf)
	if err != nil {
		lf.Close()
		os.Remove(lf.Name())
		return nil, "", nil, err
	}
	lock := lf.Name()
	release = func() { unlock(); os.Remove(lock) }
	// The lock file's name is unique, so the registry's made from it is too.
	path = filepath.Join(dir, "run-"+strings.TrimPrefix(filepath.Base(lock), "lock-")+".homes")
	if f, err = os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND, 0o600); err != nil {
		release()
		return nil, "", nil, err
	}
	return f, path, release, nil
}

// lockOf is the lock file of the registry at path: run-<id>.homes is locked by lock-<id>.
func lockOf(path string) string {
	id := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), "run-"), ".homes")
	return filepath.Join(filepath.Dir(path), "lock-"+id)
}

// startReaper starts this binary as the registry's reaper, holding the write end of its stdin.
func (r *registry) startReaper() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	pr, pw, err := os.Pipe()
	if err != nil {
		return err
	}
	defer pr.Close()
	cmd := exec.Command(self, "-test.run", "^$")
	cmd.Env = append(os.Environ(), reaperEnv+"="+r.path)
	cmd.Stdin = pr // stdout and stderr stay closed: go test waits for its binary's to close
	detachReaper(cmd)
	if err := cmd.Start(); err != nil {
		pw.Close()
		return err
	}
	_ = cmd.Process.Release()
	r.pipe = pw
	return nil
}

// reaperMain is the reaper: it waits for its parent to go, then stops the daemons of every home
// the parent's registry lists.
func reaperMain(path string) int {
	ignoreStopSignals()
	_, _ = io.Copy(io.Discard, os.Stdin)
	if _, err := os.Stat(path); err != nil {
		return 0 // the parent ended normally and reaped its own
	}
	reapFile(path, nil, func(string, ...any) {})
	time.Sleep(respawnWait)
	reapFile(path, nil, func(string, ...any) {})
	removeDirs(readDirs(path))
	os.Remove(path)
	os.Remove(lockOf(path)) // the parent's lock went with it
	return 0
}

// sweep reaps the registries in dir whose run is gone (its lock is free): a run killed along with
// its reaper.
func sweep(dir string) {
	files, _ := filepath.Glob(filepath.Join(dir, "run-*.homes"))
	for _, f := range files {
		if lockHeld(lockOf(f)) {
			continue // a live run (maybe another checkout's, or another namespace's) reaps its own
		}
		reapFile(f, nil, func(string, ...any) {})
		removeDirs(readDirs(f))
		os.Remove(f)
		os.Remove(lockOf(f))
	}
	// A lock file with no registry is a run starting this instant, or one that died before it
	// made its registry: an hour old and free, it is taken for debris.
	locks, _ := filepath.Glob(filepath.Join(dir, "lock-*"))
	for _, l := range locks {
		reg := filepath.Join(dir, "run-"+strings.TrimPrefix(filepath.Base(l), "lock-")+".homes")
		if _, err := os.Stat(reg); !errors.Is(err, os.ErrNotExist) {
			continue
		}
		if fi, err := os.Stat(l); err == nil && time.Since(fi.ModTime()) > time.Hour && !lockHeld(l) {
			os.Remove(l)
		}
	}
}

// addHome records a home before anything can start a daemon for it.
func (r *registry) addHome(home string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.seen[home]; ok {
		return
	}
	r.seen[home] = nil
	fmt.Fprintf(r.f, "home %s\n", home)
}

// addDir records a temporary directory the harness made, removed with the run if no cleanup does.
func (r *registry) addDir(dir string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	fmt.Fprintf(r.f, "dir %s\n", dir)
}

// readDirs is the temporary directories a registry file lists.
func readDirs(path string) (dirs []string) {
	b, _ := os.ReadFile(path)
	for line := range strings.Lines(string(b)) {
		if d, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "dir "); ok {
			dirs = append(dirs, d)
		}
	}
	return dirs
}

// harnessDir is the name of a directory the harness makes (shortTempDir, TestMain).
var harnessDir = regexp.MustCompile(`^(e|jk-e2e-bin-)[0-9]+$`)

// removeDirs removes the harness's directories among dirs, and nothing else: one is directly under
// the temporary directory and has a name the harness gives.
func removeDirs(dirs []string) {
	for _, d := range dirs {
		if filepath.Dir(d) == filepath.Clean(os.TempDir()) && harnessDir.MatchString(filepath.Base(d)) {
			_ = os.RemoveAll(d)
		}
	}
}

// noteDaemon records the processes the home's PID files name, once per process.
func (r *registry) noteDaemon(home string) {
	if r == nil {
		return
	}
	paths := []transport.DaemonPaths{transport.Paths(home)}
	if p, ok := transport.OtherPaths(home); ok {
		paths = append(paths, p) // Windows: the daemon of the other elevation
	}
	for _, p := range paths {
		r.note(home, transport.ReadPID(p))
	}
}

func (r *registry) note(home string, pid int) {
	if pid <= 0 {
		return
	}
	o := proc.OwnerOf(pid)
	if o.StartMillis <= 0 || !o.Alive() {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.seen[home] {
		if s == o {
			return
		}
	}
	r.seen[home] = append(r.seen[home], o)
	fmt.Fprintf(r.f, "daemon %d %d %s\n", o.PID, o.StartMillis, home)
}

func (r *registry) seenCopy() map[string][]proc.Owner {
	r.mu.Lock()
	defer r.mu.Unlock()
	m := make(map[string][]proc.Owner, len(r.seen))
	for h, ds := range r.seen {
		m[h] = append([]proc.Owner(nil), ds...)
	}
	return m
}

func (r *registry) daemonsOf(home string) []proc.Owner {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]proc.Owner(nil), r.seen[home]...)
}

// readRegistry parses a registry file: each home with the daemons recorded for it.
func readRegistry(path string) (homes map[string][]proc.Owner, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	homes = map[string][]proc.Owner{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		kind, rest, _ := strings.Cut(sc.Text(), " ")
		switch kind {
		case "home":
			if _, ok := homes[rest]; !ok {
				homes[rest] = nil
			}
		case "daemon":
			f := strings.SplitN(rest, " ", 3)
			if len(f) != 3 {
				continue
			}
			pid, _ := strconv.Atoi(f[0])
			start, _ := strconv.ParseInt(f[1], 10, 64)
			if pid > 0 && start > 0 {
				homes[f[2]] = append(homes[f[2]], proc.Owner{PID: pid, StartMillis: start})
			}
		}
	}
	return homes, sc.Err()
}

// reapFile stops the daemon of every home a registry lists, all at once, merging extra (this
// process's own records) in.
func reapFile(path string, extra map[string][]proc.Owner, logf func(string, ...any)) {
	homes, _ := readRegistry(path)
	if homes == nil {
		homes = map[string][]proc.Owner{}
	}
	for h, ds := range extra {
		homes[h] = append(homes[h], ds...)
	}
	var wg sync.WaitGroup
	for h, recorded := range homes {
		wg.Add(1)
		go func() { defer wg.Done(); reapHome(h, recorded, logf) }()
	}
	wg.Wait()
}

// scratchHome reports whether home is one the harness made: a jkhome directory under the
// temporary directory (TMPDIR, or GOTMPDIR where t.TempDir puts it), never the default home.
func scratchHome(home string) bool {
	if !filepath.IsAbs(home) || filepath.Base(home) != "jkhome" {
		return false
	}
	home = filepath.Clean(home)
	if real, err := os.UserHomeDir(); err == nil && home == filepath.Join(real, ".jk") {
		return false
	}
	for _, root := range []string{os.TempDir(), os.Getenv("GOTMPDIR")} {
		if root == "" {
			continue
		}
		if rel, err := filepath.Rel(filepath.Clean(root), home); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			return true
		}
	}
	return false
}

// reapHome stops the daemon serving home: daemon/shutdown when it answers, then SIGTERM (where
// there is one), then a kill of it and its process group, waiting stopGrace after each. recorded
// are processes seen serving the home earlier. It returns when none of them runs or it gave up.
func reapHome(home string, recorded []proc.Owner, logf func(string, ...any)) {
	if !scratchHome(home) {
		return
	}
	p := transport.Paths(home)
	cands := append([]proc.Owner(nil), recorded...)
	ctx, cancel := context.WithTimeout(context.Background(), stopGrace)
	defer cancel()
	asked := false
	if conn, hr, err := transport.Dial(ctx, transport.DialOptions{Home: home, Purpose: protocol.PurposeProbe, Version: "e2e"}); err == nil {
		if hr != nil && hr.PID > 0 {
			cands = append(cands, proc.OwnerOf(hr.PID)) // it answered on this home's endpoint
		}
		var res protocol.ShutdownResult
		asked = conn.Call(ctx, "daemon/shutdown", protocol.ShutdownParams{Mode: "now", Wait: true}, &res) == nil
		conn.Close()
	}
	if pid := transport.ReadPID(p); pid > 0 && servesHome(pid, p.Home) {
		cands = append(cands, proc.OwnerOf(pid))
	}
	running := func() []proc.Owner {
		var live []proc.Owner
		for _, o := range cands {
			if o.StartMillis > 0 && o.Alive() {
				live = append(live, o)
			}
		}
		return live
	}
	gone := func(d time.Duration) bool {
		for deadline := time.Now().Add(d); ; time.Sleep(50 * time.Millisecond) {
			if len(running()) == 0 {
				return true
			}
			if time.Now().After(deadline) {
				return false
			}
		}
	}
	if !asked && len(running()) == 0 || asked && gone(stopGrace) {
		return
	}
	for _, o := range running() {
		logf("jkd (pid %d) for %s still running after daemon/shutdown (asked: %v); SIGTERM", o.PID, home, asked)
		terminate(o)
	}
	if gone(stopGrace) {
		return
	}
	for _, o := range running() {
		logf("jkd (pid %d) for %s ignored SIGTERM; killing it", o.PID, home)
		proc.StopOwner(o)
	}
	if !gone(5 * time.Second) {
		logf("jkd for %s survived a kill", home)
	}
}

// removeHome deletes the env's home mid-test, as a user who replaces it would: its daemon is
// stopped first and must be gone (a daemon serving a deleted home is not what such a test means),
// then the tree is removed (removeHeld).
func (e *env) removeHome() {
	e.t.Helper()
	e.stopDaemon()
	live := reg.daemonsOf(e.home)
	if pid := transport.ReadPID(transport.Paths(e.home)); pid > 0 {
		live = append(live, proc.OwnerOf(pid))
	}
	for _, o := range live {
		if o.StartMillis > 0 && o.Alive() {
			e.t.Fatalf("jkd (pid %d) for %s still runs after the daemon was stopped: the home cannot be removed under it", o.PID, e.home)
		}
	}
	if err := removeHeld(e.t, e.home); err != nil {
		e.t.Fatalf("removing the home after its daemon stopped: %v", err)
	}
}

// removeHeld removes the tree at path. Windows refuses to delete a file or directory a handle
// holds open without FILE_SHARE_DELETE (as Go opens every one), and a process can read as exited
// (its exit code set) before the kernel has closed its handles; a scanner may also open a file
// just written; and a daemon that outlives a subtest may still be running a child that reads the
// subtest's project (a background graph pass's go list) when the subtest ends. So a sharing violation or a
// denied access is retried for up to stopGrace there, longer than t.TempDir's own two seconds;
// any other error, or one that outlasts that, is returned.
func removeHeld(t testing.TB, path string) error {
	start := time.Now()
	for {
		err := os.RemoveAll(path)
		if err == nil {
			if d := time.Since(start); d > time.Second {
				t.Logf("removed %s %v after the first try: a process held it", path, d.Round(time.Millisecond))
			}
			return nil
		}
		if !heldOpen(err) || time.Since(start) > stopGrace {
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// heldOpen reports whether err is Windows refusing to delete a file another process has open
// (ERROR_SHARING_VIOLATION) or an executable still running (ERROR_ACCESS_DENIED).
func heldOpen(err error) bool {
	var errno syscall.Errno
	return runtime.GOOS == "windows" && errors.As(err, &errno) && (errno == 32 || errno == 5)
}
