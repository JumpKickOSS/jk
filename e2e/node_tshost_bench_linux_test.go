//go:build bench

package e2e

import (
	"bufio"
	"cmp"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
)

// TestNodeTSHostBench measures the TypeScript host on a real project against the compiler's own
// command line on the same project and the same Node, the arms alternated in each round:
//
//   - jk cold: a fresh daemon (so a fresh host) checks the project after an edit;
//   - jk warm: three edits, each checked by the warm host;
//   - tsc: `tsc --noEmit`, a process per check;
//   - tsc --incremental: a check that writes its build info, an edit, the check again;
//   - tsc --watch: three edits, each timed from the write to the "Found n errors" line.
//
// An edit is a private statement appended to one source file (JK_E2E_TSHOSTBENCH_EDIT, relative
// to the project; default source/core/Ky.ts, ky's). Opt-in: JK_E2E_TSHOSTBENCH names a project
// whose package.json's only script is `typecheck: tsc --noEmit` and whose package-lock.json npm
// installs offline from JK_E2E_TSHOSTBENCH_NPMCACHE (e2e/BENCH.md says how ky was prepared);
// JK_E2E_TSHOSTBENCH_ROUNDS (default 5). Linux only: resident sizes are /proc's.
func TestNodeTSHostBench(t *testing.T) {
	src := os.Getenv("JK_E2E_TSHOSTBENCH")
	if src == "" {
		t.Skip("opt-in: JK_E2E_TSHOSTBENCH names a prepared project (e2e/BENCH.md)")
	}
	needNode(t)
	rounds, _ := strconv.Atoi(cmp.Or(os.Getenv("JK_E2E_TSHOSTBENCH_ROUNDS"), "5"))
	editRel := cmp.Or(os.Getenv("JK_E2E_TSHOSTBENCH_EDIT"), "source/core/Ky.ts")

	e := newEnv(t)
	cache := filepath.Join(t.TempDir(), "npm-cache")
	copyTree(t, os.Getenv("JK_E2E_TSHOSTBENCH_NPMCACHE"), cache)
	e.vars = append(e.vars, "npm_config_cache="+cache, "npm_config_offline=true")
	dir := filepath.Join(t.TempDir(), filepath.Base(src))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range topNames(t, src) {
		if name != "node_modules" && name != ".git" {
			copyTree(t, filepath.Join(src, name), filepath.Join(dir, name))
		}
	}
	if r := e.jk(dir, "build"); r.code != 0 { // installs node_modules; the check's first run is not a sample
		t.Fatalf("the first build: %s", r)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	tsc := filepath.Join(dir, "node_modules", "typescript", "bin", "tsc")
	edit := filepath.Join(dir, filepath.FromSlash(editRel))
	n := 0
	bump := func() {
		n++
		appendTo(t, edit, fmt.Sprintf("\nconst jkBench%d = %d;\nvoid jkBench%d;\n", n, n, n))
	}

	var s benchSamples
	seen := 0                        // the checks jkd has logged
	_ = e.tsBenchLastCheck(t, &seen) // the first build's
	for round := range rounds {
		// jk, cold: a new daemon, so a new host.
		e.stopDaemon()
		bump()
		s.add("jk cold: build wall", e.tsBenchBuild(t, dir).wall.Seconds())
		s.add("jk cold: host check", e.tsBenchLastCheck(t, &seen))
		pid := e.tsBenchHostPID(t)
		s.add("jk: host peak RSS (MiB)", procMiB(t, pid, "VmHWM"))
		for range 3 {
			bump()
			s.add("jk warm: build wall", e.tsBenchBuild(t, dir).wall.Seconds())
			s.add("jk warm: host check", e.tsBenchLastCheck(t, &seen))
		}
		s.add("jk: host RSS warm, trimmed (MiB)", e.tsBenchTrimmedRSS(t, pid))
		s.add("jk: host peak RSS after warm checks (MiB)", procMiB(t, pid, "VmHWM"))

		// tsc, a process per check.
		bump()
		wall, rss := timeNode(t, dir, node, tsc, "--noEmit")
		s.add("tsc --noEmit: wall", wall)
		s.add("tsc --noEmit: peak RSS (MiB)", rss)

		// tsc --incremental: the build info written, an edit, the check again.
		info := filepath.Join(t.TempDir(), "bench.tsbuildinfo")
		bump()
		wall, _ = timeNode(t, dir, node, tsc, "--noEmit", "--incremental", "--tsBuildInfoFile", info)
		s.add("tsc --incremental: first", wall)
		bump()
		wall, rss = timeNode(t, dir, node, tsc, "--noEmit", "--incremental", "--tsBuildInfoFile", info)
		s.add("tsc --incremental: after an edit", wall)
		s.add("tsc --incremental: peak RSS (MiB)", rss)

		// tsc --watch: each edit timed to its "Found" line.
		w := startWatch(t, dir, node, tsc)
		for range 3 {
			t0 := time.Now()
			bump()
			w.found(t)
			s.add("tsc --watch: after an edit", time.Since(t0).Seconds())
		}
		s.add("tsc --watch: RSS warm (MiB)", procMiB(t, w.cmd.Process.Pid, "VmRSS"))
		s.add("tsc --watch: peak RSS (MiB)", procMiB(t, w.cmd.Process.Pid, "VmHWM"))
		w.stop()
		t.Logf("round %d done", round+1)
	}
	s.log(t)
}

// tsBenchBuild runs a build that must pass with a check run (not a cache hit).
func (e *env) tsBenchBuild(t *testing.T, dir string) result {
	t.Helper()
	r := e.jk(dir, "build", "-O", "jsonl")
	if st := stepStatuses(t, r.stdout); r.code != 0 || st[". node:check"] != "succeeded" {
		t.Fatalf("build: exit %d, steps %v\n%s", r.code, st, r)
	}
	return r
}

var tsBenchMsRe = regexp.MustCompile(`tshost: check \S+: \d+ of \d+ files checked \((?:warm|cold)\), \d+ errors, (\d+) ms`)

// tsBenchLastCheck is the host's own time for the next check jkd logs after the seen ones, in
// seconds (jkd logs a host's line as it reads it, which may be after the build ended).
func (e *env) tsBenchLastCheck(t *testing.T, seen *int) float64 {
	t.Helper()
	var all [][][]byte
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		b, _ := os.ReadFile(transport.Paths(e.home).Log)
		if all = tsBenchMsRe.FindAllSubmatch(b, -1); len(all) > *seen {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("jkd logged no check for the last build")
		}
	}
	*seen = len(all)
	ms, _ := strconv.Atoi(string(all[len(all)-1][1]))
	return float64(ms) / 1000
}

func (e *env) tsBenchHostPID(t *testing.T) int {
	t.Helper()
	starts, _ := e.tsHostLog()
	if len(starts) == 0 {
		t.Fatal("no host started")
	}
	return starts[len(starts)-1].pid
}

// tsBenchTrimmedRSS waits for jkd's trim after the last check and reads the host's resident size.
func (e *env) tsBenchTrimmedRSS(t *testing.T, pid int) float64 {
	t.Helper()
	waitFor(t, 30*time.Second, "the host's trim", func() bool { return trimmedAfterLastCheck(e) })
	return procMiB(t, pid, "VmRSS")
}

// trimmedAfterLastCheck says whether jkd's log has a trim of the host after its last check.
func trimmedAfterLastCheck(e *env) bool {
	b, _ := os.ReadFile(transport.Paths(e.home).Log)
	s := string(b)
	return strings.LastIndex(s, ") trimmed: ") > strings.LastIndex(s, "tshost: check ")
}

func procMiB(t *testing.T, pid int, field string) float64 {
	t.Helper()
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		t.Fatalf("pid %d: %v", pid, err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, field+":"); ok {
			kib, _ := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(v), " kB"), 64)
			return kib / 1024
		}
	}
	t.Fatalf("pid %d: no %s", pid, field)
	return 0
}

// timeNode runs node with args in dir; its wall in seconds and its peak resident size.
func timeNode(t *testing.T, dir, node string, args ...string) (float64, float64) {
	t.Helper()
	cmd := exec.Command(node, args...)
	cmd.Dir = dir
	t0 := time.Now()
	out, err := cmd.CombinedOutput()
	wall := time.Since(t0).Seconds()
	if err != nil {
		t.Fatalf("node %v: %v\n%s", args, err, out)
	}
	return wall, float64(cmd.ProcessState.SysUsage().(*syscall.Rusage).Maxrss) / 1024
}

type watcher struct {
	cmd   *exec.Cmd
	lines chan string
}

func startWatch(t *testing.T, dir, node, tsc string) *watcher {
	t.Helper()
	cmd := exec.Command(node, tsc, "--noEmit", "--watch", "--preserveWatchOutput")
	cmd.Dir = dir
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	w := &watcher{cmd: cmd, lines: make(chan string, 64)}
	go func() {
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			w.lines <- sc.Text()
		}
		_, _ = io.Copy(io.Discard, out)
		close(w.lines)
	}()
	w.found(t) // the first check
	return w
}

// found waits for the watcher's next "Found n errors" line.
func (w *watcher) found(t *testing.T) {
	t.Helper()
	deadline := time.After(2 * time.Minute)
	for {
		select {
		case l, ok := <-w.lines:
			if !ok {
				t.Fatal("tsc --watch ended")
			}
			if strings.Contains(l, "Found ") && strings.Contains(l, " error") {
				if !strings.Contains(l, "Found 0 errors") {
					t.Fatalf("tsc --watch: %s", l)
				}
				return
			}
		case <-deadline:
			t.Fatal("tsc --watch: no check within 2 minutes")
		}
	}
}

func (w *watcher) stop() {
	_ = w.cmd.Process.Kill()
	_ = w.cmd.Wait()
}

type benchSamples struct {
	order []string
	vals  map[string][]float64
}

func (s *benchSamples) add(k string, v float64) {
	if s.vals == nil {
		s.vals = map[string][]float64{}
	}
	if _, ok := s.vals[k]; !ok {
		s.order = append(s.order, k)
	}
	s.vals[k] = append(s.vals[k], v)
}

func (s *benchSamples) log(t *testing.T) {
	for _, k := range s.order {
		v := slices.Clone(s.vals[k])
		slices.Sort(v)
		f := func(x float64) string {
			if strings.Contains(k, "MiB") {
				return strconv.FormatFloat(x, 'f', 0, 64)
			}
			return strconv.FormatFloat(x, 'f', 3, 64) + " s"
		}
		t.Logf("%-45s n=%-3d min %s  median %s  max %s", k, len(v), f(v[0]), f(v[len(v)/2]), f(v[len(v)-1]))
	}
}

func topNames(t *testing.T, dir string) []string {
	t.Helper()
	des, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, de := range des {
		out = append(out, de.Name())
	}
	return out
}
