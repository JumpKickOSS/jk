//go:build bench && linux

package e2e

// PROTOTYPE, measurement only (docs/design/runtime-hosts.md). Not part of any check list: both
// tests skip unless JK_E2E_RTBENCH names them. They run the same sequence on jk's Java tree
// through jkd and through the installed Java jk (its own private engine), and sample both process
// trees the same way: cold build, warm no-op, a body edit and an ABI edit in shared/host, the
// whole test suite, a format check (the Java jk only: jkd has no format lane), then the resident
// memory one and fifteen minutes after the last command, and a no-op and a body edit after that
// idle (what an idle-out costs the next command).
//
//	JK_E2E_RTBENCH=jkd JK_E2E_SELFHOST=1 JK_E2E_NETWORK=1 go test -tags bench ./e2e -run TestRuntimeHostsJkd -v -timeout 2h
//	JK_E2E_RTBENCH=old JK_E2E_SELFHOST=1 go test -tags bench ./e2e -run TestRuntimeHostsOldJk -v -timeout 2h
//
// JK_E2E_RTBENCH_OUT=<dir> keeps each command's output and a summary there. Each test takes
// /var/tmp/jkd-selfhost.lock itself (close-on-exec, so no daemon inherits it) for its commands
// and lets it go for the idle wait.

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/packs/java/javatest"
)

// rtProc is one process seen in a sample.
type rtProc struct {
	pid   int
	class string
	rss   int64
	self  int64 // own CPU ticks (utime+stime)
}

// rtSampler samples a process tree four times a second: resident memory by class (the summed
// peak, the most processes at once, the largest single one), the tree's peak, and the CPU time of
// the tree (its live processes' own and their reaped children's).
type rtSampler struct {
	root     func() int
	classify func(pid, root int, argv []string) string
	stop     chan struct{}
	stopped  chan struct{}

	sum, largest map[string]int64
	count        map[string]int
	tree         int64
	atPeak       []rtProc
	cpuFirst     int64 // clock ticks at the first sample with a root
	cpuLast      int64
	seenRoot     bool
	// first and last own CPU ticks of each process seen, and its class: CPU by class is the sum
	// of last-first (a process born after the first sample starts from 0; what a process spent
	// after its last sample is missed, so short-lived ones go mostly unattributed).
	selfFirst, selfLast map[int]int64
	classOf             map[int]string
	// CPU ticks of the JVMs' own threads by kind (rtThreadKind), first and last per thread, so
	// what the JIT compiler and the collector cost shows beside the work they serve. A thread
	// that exits between samples loses what it spent after its last one.
	threadFirst, threadLast map[[2]int]int64
	threadKind              map[[2]int]string
}

// rtThreadKind names a JVM thread's kind by its name (HotSpot's, truncated to 15 bytes):
// "JIT" for the C1/C2 compiler threads, "GC" for the collector's and the VM thread (which runs
// its pauses), "" for any other.
func rtThreadKind(comm string) string {
	switch {
	case strings.HasPrefix(comm, "C1 CompilerThre"), strings.HasPrefix(comm, "C2 CompilerThre"):
		return "JIT"
	case strings.HasPrefix(comm, "GC Thread"), strings.HasPrefix(comm, "G1 "), strings.HasPrefix(comm, "VM Thread"):
		return "GC"
	}
	return ""
}

// rtJVMThreads adds the CPU ticks of pid's JIT and GC threads (rtThreadKind) to into, when pid
// is a JVM.
func rtJVMThreads(pid int, into map[[2]int]int64, kind map[[2]int]string) {
	if b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid)); strings.TrimSpace(string(b)) != "java" {
		return
	}
	ents, err := os.ReadDir(fmt.Sprintf("/proc/%d/task", pid))
	if err != nil {
		return
	}
	for _, d := range ents {
		tid, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile(fmt.Sprintf("/proc/%d/task/%d/stat", pid, tid))
		if err != nil {
			continue
		}
		open, close := strings.IndexByte(string(b), '('), strings.LastIndexByte(string(b), ')')
		if open < 0 || close < open {
			continue
		}
		k := rtThreadKind(string(b[open+1 : close]))
		if k == "" {
			continue
		}
		f := strings.Fields(string(b[close+1:]))
		if len(f) < 13 {
			continue
		}
		u, _ := strconv.ParseInt(f[11], 10, 64)
		st, _ := strconv.ParseInt(f[12], 10, 64)
		into[[2]int{pid, tid}] = u + st
		kind[[2]int{pid, tid}] = k
	}
}

func newRTSampler(root func() int, classify func(pid, root int, argv []string) string) *rtSampler {
	s := &rtSampler{root: root, classify: classify, stop: make(chan struct{}), stopped: make(chan struct{}),
		sum: map[string]int64{}, largest: map[string]int64{}, count: map[string]int{},
		selfFirst: map[int]int64{}, selfLast: map[int]int64{}, classOf: map[int]string{},
		threadFirst: map[[2]int]int64{}, threadLast: map[[2]int]int64{}, threadKind: map[[2]int]string{}}
	go func() {
		defer close(s.stopped)
		tick := time.NewTicker(250 * time.Millisecond)
		defer tick.Stop()
		for {
			s.sample()
			select {
			case <-s.stop:
				s.sample()
				return
			case <-tick.C:
			}
		}
	}()
	return s
}

// rtTree lists the processes of root's tree with their class, resident size and CPU ticks.
func rtTree(root int, classify func(pid, root int, argv []string) string) (procs []rtProc, ticks int64) {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return nil, 0
	}
	parent := map[int]int{}
	cpu := map[int]int64{}
	own := map[int]int64{}
	for _, d := range ents {
		pid, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile("/proc/" + d.Name() + "/stat")
		if err != nil {
			continue
		}
		f := strings.Fields(string(b[strings.LastIndexByte(string(b), ')')+1:]))
		if len(f) < 15 {
			continue
		}
		parent[pid], _ = strconv.Atoi(f[1])
		var c int64
		for _, i := range []int{11, 12, 13, 14} { // utime stime cutime cstime
			n, _ := strconv.ParseInt(f[i], 10, 64)
			c += n
			if i == 12 {
				own[pid] = c
			}
		}
		cpu[pid] = c
	}
	inTree := func(pid int) bool {
		for i := 0; i < 64 && pid > 1; i++ {
			if pid == root {
				return true
			}
			pid = parent[pid]
		}
		return false
	}
	for pid := range parent {
		if !inTree(pid) {
			continue
		}
		b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/statm")
		if err != nil {
			continue
		}
		f := strings.Fields(string(b))
		if len(f) < 2 {
			continue
		}
		pages, _ := strconv.ParseInt(f[1], 10, 64)
		cmd, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
		argv := strings.Split(strings.TrimRight(string(cmd), "\x00"), "\x00")
		procs = append(procs, rtProc{pid: pid, class: classify(pid, root, argv), rss: pages * int64(os.Getpagesize()), self: own[pid]})
		ticks += cpu[pid]
	}
	return procs, ticks
}

func (s *rtSampler) sample() {
	root := s.root()
	if root <= 0 {
		return
	}
	procs, ticks := rtTree(root, s.classify)
	if len(procs) == 0 {
		return
	}
	first := !s.seenRoot
	if first {
		s.seenRoot, s.cpuFirst = true, ticks
	}
	for _, p := range procs {
		if _, ok := s.classOf[p.pid]; !ok {
			s.classOf[p.pid] = p.class
			if first {
				s.selfFirst[p.pid] = p.self
			}
		}
		s.selfLast[p.pid] = p.self
		now := map[[2]int]int64{}
		rtJVMThreads(p.pid, now, s.threadKind)
		for k, v := range now {
			if _, ok := s.threadFirst[k]; !ok {
				if first {
					s.threadFirst[k] = v
				} else {
					s.threadFirst[k] = 0 // born since the first sample
				}
			}
			s.threadLast[k] = v
		}
	}
	s.cpuLast = max(s.cpuLast, ticks)
	sum := map[string]int64{}
	count := map[string]int{}
	var tree int64
	for _, p := range procs {
		sum[p.class] += p.rss
		count[p.class]++
		tree += p.rss
		s.largest[p.class] = max(s.largest[p.class], p.rss)
	}
	for k, v := range sum {
		s.sum[k] = max(s.sum[k], v)
		s.count[k] = max(s.count[k], count[k])
	}
	if tree > s.tree {
		s.tree, s.atPeak = tree, procs
	}
}

// rtFigures is one command's measurement.
type rtFigures struct {
	name               string
	wall               time.Duration
	clientCPU, treeCPU time.Duration
	peak               int64
	procs              int // processes at the tree's peak
	classes            string
}

// done stops the sampler; baseCPU is the tree's CPU before the command (ticks), from a sample
// taken before it started (0 when no tree existed).
func (s *rtSampler) done() (peak int64, cpu time.Duration, procs int, classes string) {
	close(s.stop)
	<-s.stopped
	keys := make([]string, 0, len(s.sum))
	for k := range s.sum {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return s.sum[keys[i]] > s.sum[keys[j]] })
	var parts []string
	for _, k := range keys {
		p := fmt.Sprintf("%s %d MiB", k, s.sum[k]>>20)
		if s.count[k] > 1 {
			p = fmt.Sprintf("%s %d MiB in up to %d (largest %d)", k, s.sum[k]>>20, s.count[k], s.largest[k]>>20)
		}
		parts = append(parts, p)
	}
	byClass := map[string]int64{}
	for pid, c := range s.classOf {
		byClass[c] += s.selfLast[pid] - s.selfFirst[pid]
	}
	ck := make([]string, 0, len(byClass))
	for k := range byClass {
		ck = append(ck, k)
	}
	sort.Slice(ck, func(i, j int) bool { return byClass[ck[i]] > byClass[ck[j]] })
	var cpuParts []string
	for i, k := range ck {
		if i == 6 || byClass[k] < 100 {
			break
		}
		cpuParts = append(cpuParts, fmt.Sprintf("%s %.0f s", k, float64(byClass[k])/100))
	}
	byKind := map[string]int64{}
	for k, last := range s.threadLast {
		byKind[s.threadKind[k]] += last - s.threadFirst[k]
	}
	return s.tree, time.Duration(s.cpuLast-s.cpuFirst) * 10 * time.Millisecond, len(s.atPeak),
		strings.Join(parts, "; ") + " || CPU by class: " + strings.Join(cpuParts, "; ") +
			fmt.Sprintf(" || JVM threads: JIT %.1f s, GC+VM %.1f s", float64(byKind["JIT"])/100, float64(byKind["GC"])/100)
}

// peakShares is each class's resident size at the instant the tree peaked, largest first (call
// after done).
func (s *rtSampler) peakShares() string {
	sum := map[string]int64{}
	for _, p := range s.atPeak {
		sum[p.class] += p.rss
	}
	keys := make([]string, 0, len(sum))
	for k := range sum {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return sum[keys[i]] > sum[keys[j]] })
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s %d MiB", k, sum[k]>>20))
	}
	return strings.Join(parts, ", ")
}

// childCPU is the CPU time of this process's reaped children so far (the jk clients).
func childCPU() time.Duration {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_CHILDREN, &ru); err != nil {
		return 0
	}
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}

// javaMain names a JVM by its main class (or jar, or the worker kind for a pack worker), any
// other process by its executable.
func javaMain(argv []string) string {
	if len(argv) == 0 {
		return "?"
	}
	exe := filepath.Base(argv[0])
	if exe != "java" {
		return exe
	}
	args := argv[1:]
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case strings.HasPrefix(a, "@"):
			b, err := os.ReadFile(a[1:])
			if err != nil {
				return "java @argfile"
			}
			more := strings.Fields(strings.ReplaceAll(string(b), "\"", ""))
			args = append(append(append([]string{}, args[:i+1]...), more...), args[i+1:]...)
		case a == "-cp" || a == "-classpath" || a == "--class-path" || a == "-p" || a == "--module-path" ||
			a == "--add-opens" || a == "--add-exports" || a == "--add-modules" || a == "--add-reads" ||
			a == "--patch-module" || a == "--limit-modules":
			i++
		case a == "-jar":
			if i+1 < len(args) {
				return "java -jar " + filepath.Base(args[i+1])
			}
		case a == "-m" || a == "--module":
			if i+1 < len(args) {
				return "java -m " + args[i+1]
			}
		case strings.HasPrefix(a, "-"):
		default:
			n := a[strings.LastIndexByte(a, '.')+1:]
			rest := args[i+1:]
			switch {
			case n == "PackWorkerMain" && len(rest) > 0:
				return "worker " + rest[0]
			case n == "PluginMain": // jk's plugin JVMs: what they serve is in their arguments
				for _, r := range rest {
					if strings.HasPrefix(r, "--worker=") {
						return "test JVM (pull)"
					}
				}
				if len(rest) > 0 && rest[0] == "--pull" {
					return "compiler (pull)"
				}
				if len(rest) > 0 && rest[0] == "--serve" {
					return "warm plugin (serve)"
				}
				return "plugin or test JVM (one-shot)"
			}
			return n
		}
	}
	return "java"
}

// rtIdle logs the tree's processes one and fifteen minutes after the last command, and the CPU it
// spent in between.
func rtIdle(t *testing.T, out *rtOut, root func() int, classify func(pid, root int, argv []string) string, last time.Time) {
	t.Helper()
	snap := func(label string) int64 {
		r := root()
		if r <= 0 {
			out.logf(t, "idle %s: no daemon", label)
			return 0
		}
		procs, ticks := rtTree(r, classify)
		var tree int64
		var parts []string
		slices.SortFunc(procs, func(a, b rtProc) int { return int(b.rss - a.rss) })
		for _, p := range procs {
			tree += p.rss
			parts = append(parts, fmt.Sprintf("%s %d", p.class, p.rss>>20))
		}
		out.logf(t, "idle %s: tree %d MiB in %d processes (%s MiB)", label, tree>>20, len(procs), strings.Join(parts, ", "))
		return ticks
	}
	time.Sleep(time.Until(last.Add(time.Minute)))
	t1 := snap("+1 min")
	time.Sleep(time.Until(last.Add(15 * time.Minute)))
	t15 := snap("+15 min")
	out.logf(t, "idle CPU from +1 to +15 min: %.1f s", float64(t15-t1)/100)
}

// rtOut collects the summary rows and keeps outputs in JK_E2E_RTBENCH_OUT.
type rtOut struct {
	dir  string
	rows []string
}

func newRTOut(t *testing.T, name string) *rtOut {
	o := &rtOut{}
	if d := os.Getenv("JK_E2E_RTBENCH_OUT"); d != "" {
		o.dir = filepath.Join(d, name+"-"+time.Now().Format("0102-1504"))
		if err := os.MkdirAll(o.dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return o
}

func (o *rtOut) keep(name, content string) {
	if o.dir != "" {
		_ = os.WriteFile(filepath.Join(o.dir, name), []byte(content), 0o644)
	}
}

func (o *rtOut) logf(t *testing.T, format string, args ...any) {
	t.Helper()
	line := fmt.Sprintf(format, args...)
	t.Log(line)
	o.rows = append(o.rows, line)
	o.keep("summary.txt", strings.Join(o.rows, "\n")+"\n")
}

func (o *rtOut) figures(t *testing.T, f rtFigures) {
	t.Helper()
	o.logf(t, "| %s | %.1f s | %.0f s | %.1f s | %d MiB | %d | %s |", f.name, f.wall.Seconds(), f.treeCPU.Seconds(),
		f.clientCPU.Seconds(), f.peak>>20, f.procs, f.classes)
}

// rtLock takes the self-host lock (close-on-exec: no child inherits it) until the returned func.
func rtLock(t *testing.T) func() {
	t.Helper()
	f, err := os.OpenFile("/var/tmp/jkd-selfhost.lock", os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	t.Logf("self-host lock taken after %v", time.Since(t0).Round(time.Second))
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); _ = f.Close() }
}

// rtSource is the tree both tests build, so the two compare like with like: JK_E2E_SELFHOST, or
// this repository's packs/java/jvm. The old jk is the frozen Java-only product
// (~/src/oss/jk-java), as installed in ~/.jk; its home is copied, never written.
func rtSource(t *testing.T) string {
	src := selfHostTree(t, os.Getenv("JK_E2E_SELFHOST"))
	if _, err := os.Stat(filepath.Join(src, "jk-lock.toml")); err != nil {
		t.Skipf("%s holds no jk-lock.toml: %v", src, err)
	}
	return src
}

const rtHashing = "shared/host/src/main/java/cc/jumpkick/host/Hashing.java"

// rtSequence runs the measured commands. run executes one jk command line in the tree and says
// whether it did its work (a failed build stops the sequence).
func rtSequence(t *testing.T, out *rtOut, tree string, root func() int, classify func(pid, root int, argv []string) string,
	run func(name string, args ...string) (ok bool, wall time.Duration, output string), build, test, format, guard []string) time.Time {
	t.Helper()
	unlock := rtLock(t)
	out.logf(t, "load before: %s", loadAvg())
	measure := func(name string, args []string) bool {
		s := newRTSampler(root, classify)
		c0 := childCPU()
		ok, wall, output := run(name, args...)
		peak, cpu, procs, classes := s.done()
		out.keep(name+".out", output)
		out.figures(t, rtFigures{name: name, wall: wall, clientCPU: childCPU() - c0, treeCPU: cpu, peak: peak, procs: procs, classes: classes})
		return ok
	}
	out.logf(t, "| command | wall | daemon tree CPU | client CPU | peak RSS, tree | processes at peak | by class: peak sum (count, largest) |")
	if !measure("cold build", build) {
		t.Fatal("cold build failed")
	}
	if os.Getenv("JK_RTB_REST") == "1" {
		rtRest(t, out, root, classify)
	}
	if os.Getenv("JK_RTB_UNTIL") == "cold" {
		unlock()
		return time.Now()
	}
	// JK_RTB_UNTIL=guard: jk guard after the cold build, twice (the second over unchanged classes).
	if os.Getenv("JK_RTB_UNTIL") == "guard" {
		measure("guard", guard)
		stop := rtJFR(t, root, classify, "guard-again")
		measure("guard again", guard)
		stop()
		unlock()
		return time.Now()
	}
	if !measure("warm no-op", build) {
		t.Fatal("no-op failed")
	}
	hashing := filepath.Join(tree, rtHashing)
	b, err := os.ReadFile(hashing)
	if err != nil {
		t.Fatal(err)
	}
	write(t, hashing, strings.Replace(string(b), "return ", "return  ", 1))
	if !measure("body edit", build) {
		t.Fatal("body edit build failed")
	}
	i := strings.LastIndex(string(b), "}")
	write(t, hashing, string(b[:i])+"    public static int jkdSelfHostProbe() {\n        return 1;\n    }\n}\n")
	stopJFR := rtJFR(t, root, classify, "abi")
	if !measure("ABI edit", build) {
		t.Fatal("ABI edit build failed")
	}
	stopJFR()
	if os.Getenv("JK_RTB_VERIFY") == "1" {
		rtVerifyFull(t, out, tree, run, build)
	}
	if os.Getenv("JK_RTB_UNTIL") == "abi" {
		unlock()
		return time.Now()
	}
	if os.Getenv("JK_RTB_SKIP_TESTS") != "1" {
		measure("whole test suite", test)
	}
	if os.Getenv("JK_RTB_UNTIL") == "tests" {
		unlock()
		return time.Now()
	}
	if format != nil {
		stop := rtJFR(t, root, classify, "format")
		measure("format check", format)
		stop()
		if os.Getenv("JK_RTB_UNTIL") == "format" {
			measure("format check again", format)
			unlock()
			return time.Now()
		}
	}
	last := time.Now()
	out.logf(t, "load after: %s", loadAvg())
	unlock()
	// What idling costs: jkd's host and workers leave after ten idle minutes, the Java engine
	// stays and its compiler worker leaves; the next commands pay for whatever left.
	rtIdle(t, out, root, classify, last)
	unlock = rtLock(t)
	defer unlock()
	out.logf(t, "load before the commands after idle: %s", loadAvg())
	if !measure("no-op after 15 min idle", build) {
		t.Fatal("no-op after idle failed")
	}
	now, err := os.ReadFile(hashing)
	if err != nil {
		t.Fatal(err)
	}
	write(t, hashing, strings.Replace(string(now), "return ", "return  ", 1))
	if !measure("body edit after idle", build) {
		t.Fatal("body edit after idle failed")
	}
	return last
}

// rtRest (JK_RTB_REST=1) logs, 2, 35 and 65 s after the cold build, the tree's resident memory by
// class and each JVM's metaspace (jcmd VM.metaspace): what a host holds at rest after a build,
// before and after its compiler settles (25 s after its trim).
func rtRest(t *testing.T, out *rtOut, root func() int, classify func(pid, root int, argv []string) string) {
	t.Helper()
	start := time.Now()
	for _, at := range []time.Duration{2 * time.Second, 35 * time.Second, 65 * time.Second} {
		time.Sleep(time.Until(start.Add(at)))
		procs, _ := rtTree(root(), classify)
		var tree int64
		var parts []string
		for _, p := range procs {
			tree += p.rss
			part := fmt.Sprintf("%s %d MiB", p.class, p.rss>>20)
			if b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/comm", p.pid)); strings.TrimSpace(string(b)) == "java" {
				m, _ := exec.Command(filepath.Join(jdkHome(), "bin", "jcmd"), strconv.Itoa(p.pid), "VM.metaspace", "basic").CombinedOutput()
				for _, l := range strings.Split(string(m), "\n") {
					if rest, ok := strings.CutPrefix(strings.TrimSpace(l), "Metaspace "); ok {
						part += " (metaspace " + rest + ")"
						break
					}
				}
			}
			parts = append(parts, part)
		}
		out.logf(t, "at rest +%v after the cold build: tree %d MiB: %s", at, tree>>20, strings.Join(parts, "; "))
	}
}

// rtJFR starts a JFR recording (profile settings) in every JVM of the tree when JK_RTB_JFR names
// a directory, and returns what dumps them there (<class>-<pid>-<name>.jfr) and stops them.
// JK_RTB_UNTIL=abi ends the sequence after the ABI edit (a profile run needs no more).
func rtJFR(t *testing.T, root func() int, classify func(pid, root int, argv []string) string, name string) func() {
	dir := os.Getenv("JK_RTB_JFR")
	if dir == "" {
		return func() {}
	}
	jcmd := filepath.Join(jdkHome(), "bin", "jcmd")
	procs, _ := rtTree(root(), classify)
	var pids []rtProc
	for _, p := range procs {
		if b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/comm", p.pid)); strings.TrimSpace(string(b)) != "java" {
			continue
		}
		if o, err := exec.Command(jcmd, strconv.Itoa(p.pid), "JFR.start", "name="+name, "settings=profile").CombinedOutput(); err != nil {
			t.Logf("JFR.start %d: %v %s", p.pid, err, o)
			continue
		}
		pids = append(pids, p)
	}
	return func() {
		for _, p := range pids {
			f := filepath.Join(dir, fmt.Sprintf("%s-%d-%s.jfr", strings.ReplaceAll(p.class, " ", "_"), p.pid, name))
			if o, err := exec.Command(jcmd, strconv.Itoa(p.pid), "JFR.stop", "name="+name, "filename="+f).CombinedOutput(); err != nil {
				t.Logf("JFR.stop %d: %v %s", p.pid, err, o)
			}
		}
	}
}

// rtVerifyFull checks that the incremental compiles left the classes a full compile writes: it
// hashes every class file under the tree's target/, drops every action's state (Zinc's analyses)
// and the action cache (rtReset), builds again (every compile full) and compares (JK_RTB_VERIFY=1).
// jkd's --redo is parsed by the client and not implemented, hence the reset.
func rtVerifyFull(t *testing.T, out *rtOut, tree string, run func(name string, args ...string) (bool, time.Duration, string), build []string) {
	t.Helper()
	snap := func() map[string]string {
		m := map[string]string{}
		root := filepath.Join(tree, "target")
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() && d.Name() == ".state" {
				return filepath.SkipDir
			}
			if !d.IsDir() && strings.HasSuffix(p, ".class") {
				b, err := os.ReadFile(p)
				if err == nil {
					rel, _ := filepath.Rel(root, p)
					m[rel] = fmt.Sprintf("%x", sha256.Sum256(b))
				}
			}
			return nil
		})
		return m
	}
	inc := snap()
	if rtReset == nil {
		t.Fatal("JK_RTB_VERIFY: this system has no reset")
	}
	rtReset()
	if err := os.RemoveAll(filepath.Join(tree, "target", ".state")); err != nil {
		t.Fatal(err)
	}
	if ok, wall, _ := run("full rebuild", build...); !ok {
		t.Fatal("full rebuild failed")
	} else {
		out.logf(t, "full rebuild (no state, no action cache): %.1f s", wall.Seconds())
	}
	full := snap()
	var diff []string
	for k, v := range full {
		if inc[k] != v {
			diff = append(diff, k)
		}
	}
	for k := range inc {
		if _, ok := full[k]; !ok {
			diff = append(diff, k+" (only incremental)")
		}
	}
	sort.Strings(diff)
	out.logf(t, "verify: %d class files after the incremental build, %d after the full one, %d differ", len(inc), len(full), len(diff))
	for i, d := range diff {
		if i == 20 {
			break
		}
		out.logf(t, "  differs: %s", d)
	}
	if len(diff) > 0 {
		t.Errorf("the incremental compiles left %d class files a full compile writes otherwise", len(diff))
	}
}

// lastLabel is the last step label of a jsonl event stream (a format run's account).
func lastLabel(stdout string) string {
	last := ""
	for _, l := range strings.Split(stdout, "\n") {
		if i := strings.Index(l, `"label":"`); i >= 0 && strings.Contains(l, `"step-`) {
			last = strings.SplitN(l[i+9:], `"`, 2)[0]
		}
	}
	return last
}

// rtReset stops the system under test and drops its action cache (set by the test that knows how).
var rtReset func()

func loadAvg() string {
	b, _ := os.ReadFile("/proc/loadavg")
	return strings.TrimSpace(string(b))
}

// traceMark writes a phase line into JK_LEASE_TRACE's file, when set, for reading the trace by
// command.
func traceMark(what string) {
	p := os.Getenv("JK_LEASE_TRACE")
	if p == "" {
		return
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "# %d %s\n", time.Now().UnixMilli(), what)
}

// rtFormatTools puts the formatters' jars in jkd's own store, confirmed, as the Java-only jk's
// store holds its own from earlier runs: one format --check over a small Java and Kotlin fixture
// (the tree's styles, so the same jars), then the daemon and its hosts stopped, so the measured
// sequence still starts cold. Seeded only into the Maven repository, a jar is a copy jk never
// verified, and the first format of the tree read one checksum per file from Central (94 serial
// reads, 6.7 of its 14.2 s on 2026-12-05). JK_RTB_FORMAT_TOOLS=m2 keeps that state.
func rtFormatTools(t *testing.T, e *env, out *rtOut) {
	t.Helper()
	if os.Getenv("JK_RTB_FORMAT_TOOLS") == "m2" {
		out.logf(t, "formatter jars: seeded into the Maven repository only (JK_RTB_FORMAT_TOOLS=m2)")
		return
	}
	dir := fixture(t, "langmixed")
	t0 := time.Now()
	if r := e.jk(dir, "format", "--check"); r.code != 0 && r.code != 1 {
		t.Fatalf("format --check over the fixture, to store the formatters' jars: %s", r)
	}
	stopAndWait(t, e)
	out.logf(t, "formatter jars: stored and confirmed by a format --check over a fixture (%v), daemon stopped",
		time.Since(t0).Round(100*time.Millisecond))
}

func TestRuntimeHostsJkd(t *testing.T) {
	if os.Getenv("JK_E2E_RTBENCH") != "jkd" {
		t.Skip("prototype measurement: set JK_E2E_RTBENCH=jkd")
	}
	src := rtSource(t)
	e := javaEnvWith(t, func(dir string) javatest.Stores {
		s, missing := javatest.SeedLock(t, dir, filepath.Join(src, "jk-lock.toml"))
		if len(missing) > 0 && os.Getenv("JK_E2E_NETWORK") != "1" {
			t.Skipf("%d packages the tree's lock names are not on this machine; set JK_E2E_NETWORK=1", len(missing))
		}
		// The formatters' jars, as the Java-only jk's store holds its own: the first format
		// --check then measures formatting, not a download (what is on no store here is fetched).
		if m := javatest.SeedPackages(t, s, javatest.FormatterPackages); len(m) > 0 {
			t.Logf("formatter packages on no store here (the first format fetches them): %v", m)
		}
		return s
	})
	for _, kv := range os.Environ() { // the pack's own switches (JK_PACK_TIMINGS=1) reach its JVMs
		if strings.HasPrefix(kv, "JK_PACK_") {
			e.vars = append(e.vars, kv)
		}
	}
	tree := filepath.Join(t.TempDir(), "jk")
	copySource(t, src, tree)
	jkdForm(t, tree)
	lockTree(t, e, tree)
	rtGitInit(t, tree, e.vars)
	out := newRTOut(t, "jkd")
	rtFormatTools(t, e, out)
	root := func() int { return transport.ReadPID(transport.Paths(e.home)) }
	classify := func(pid, root int, argv []string) string {
		if pid == root {
			return "jkd"
		}
		return javaMain(argv)
	}
	run := func(name string, args ...string) (bool, time.Duration, string) {
		if name == "whole test suite" {
			e.timeout = 2 * time.Hour
		}
		traceMark("start " + name)
		r := e.jk(tree, args...)
		traceMark("end " + name)
		ok := r.code == 0
		if strings.HasPrefix(name, "format check") || strings.HasPrefix(name, "guard") {
			ok = true // drift or a red rule is a finding, not a failure of the run
			out.logf(t, "%s: exit %d; %s; %d error diagnostics", name, r.code, lastLabel(r.stdout), strings.Count(r.stdout, `"severity":"error"`))
		}
		if name == "whole test suite" {
			ok = r.code == 0 || r.code == 4 // failed cases are counted (the copy's known ones), not fatal
			var total, failed int
			for _, m := range workspaceMembers(t, tree) {
				c := countCases(t, r.stdout, m)
				total, failed = total+c.total, failed+c.failed
			}
			out.logf(t, "tests: %d cases, %d failed (exit %d)", total, failed, r.code)
			// A test JVM that ended before its suite did is a failure of the run, never a timing
			// (JK-AZ9ZS: 14 members' JVMs could not load the launcher, the suite ended in 40 s
			// and the bench timed that).
			if died := testStepErrors(r.stdout); len(died) > 0 {
				ok = false
				t.Errorf("whole test suite: %d test steps ended in an error: %s", len(died), strings.Join(died, "; "))
			}
		}
		return ok, r.wall, r.stdout + r.stderr
	}
	build := []string{"-O", "jsonl", "build", "-S"}
	rtReset = func() {
		stopAndWait(t, e)
		if err := os.RemoveAll(filepath.Join(e.home, "cache", "actions")); err != nil {
			t.Fatal(err)
		}
	}
	defer func() { rtReset = nil }()
	// JK_RTB_TEACH=1: a cold build and the whole test suite first, unmeasured, then the daemon
	// stopped and the action cache dropped: the measured run starts with what jkd remembered of
	// them (the journal's memory figures; none under JK_MEMORY_LEARN=0).
	if os.Getenv("JK_RTB_TEACH") == "1" {
		e.timeout = 2 * time.Hour
		traceMark("start teach")
		if r := e.jk(tree, build...); r.code != 0 {
			t.Fatalf("teaching build: %s", r)
		}
		// A red suite still teaches (exit 1 or 4: tests failed; the harness fails some of jk's own).
		if r := e.jk(tree, "-O", "jsonl", "test"); r.code != 0 && r.code != 1 && r.code != 4 {
			t.Fatalf("teaching test run: %s", r)
		}
		traceMark("end teach")
		rtReset()
		// The outputs and the compilers' incremental state too: the measured build is cold.
		if err := os.RemoveAll(e.out(tree)); err != nil {
			t.Fatal(err)
		}
		out.logf(t, "taught: a cold build and the test suite ran first (load %s)", loadAvg())
	}
	t.Cleanup(func() { // kept on a failure too
		if b, err := os.ReadFile(transport.Paths(e.home).Log); err == nil {
			out.keep("jkd.log", string(b))
		}
	})
	rtSequence(t, out, tree, root, classify, run, build, []string{"-O", "jsonl", "test"}, []string{"-O", "jsonl", "format", "--check"},
		[]string{"-O", "jsonl", "guard"})
	stopAndWait(t, e)
}

func TestRuntimeHostsOldJk(t *testing.T) {
	if os.Getenv("JK_E2E_RTBENCH") != "old" {
		t.Skip("prototype measurement: set JK_E2E_RTBENCH=old")
	}
	src := rtSource(t)
	u, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	owner := filepath.Join(u, ".jk")
	if _, err := os.Stat(filepath.Join(owner, "bin", "jk")); err != nil {
		t.Skip("no installed Java jk")
	}
	// A private home: the client and engine jars copied, the store, Maven repository and JDKs as
	// reflinked copies (nothing the owner's processes read is written), no action cache, no state.
	base := shortTempDir(t)
	h := filepath.Join(base, "jkhome")
	if err := os.MkdirAll(h, 0o700); err != nil {
		t.Fatal(err)
	}
	cp := func(from, to string) {
		if b, err := exec.Command("cp", "-a", "--reflink=auto", from, to).CombinedOutput(); err != nil {
			t.Fatalf("cp %s: %v\n%s", from, err, b)
		}
	}
	cp(filepath.Join(owner, "bin"), filepath.Join(h, "bin"))
	cp(filepath.Join(owner, "lib"), filepath.Join(h, "lib"))
	cp(filepath.Join(owner, "store"), filepath.Join(h, "store"))
	cp(filepath.Join(u, ".m2"), filepath.Join(base, "m2"))
	if err := os.MkdirAll(filepath.Join(base, "jdks"), 0o755); err != nil {
		t.Fatal(err)
	}
	jdks, _ := filepath.Glob(filepath.Join(u, ".jdks", "temurin-*"))
	for _, j := range jdks {
		if fi, err := os.Lstat(j); err != nil || !fi.IsDir() || javatest.JDKMajor(j) == 0 {
			continue // the version links point into the owner's ~/.jdks
		}
		cp(j, filepath.Join(base, "jdks", filepath.Base(j)))
	}
	user := filepath.Join(base, "user")
	port := 18944 + os.Getpid()%1000
	vars := []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8", "TERM=dumb", "NO_COLOR=1", "TMPDIR=" + os.TempDir(),
		"JK_HOME=" + h, "JK_STORE_DIR=" + filepath.Join(h, "store"), "JK_M2_LOCAL=" + filepath.Join(base, "m2"),
		"JK_JDKS_DIR=" + filepath.Join(base, "jdks"), "JK_HTTP_PORT=" + strconv.Itoa(port),
		"JK_SELF_UPDATE=0", "JK_NONINTERACTIVE=1"}
	vars = append(vars, privateUserEnv(t, user)...)
	if err := javatest.Check(vars); err != nil {
		t.Fatal(err)
	}
	for _, kv := range vars {
		if strings.Contains(kv, owner) || strings.Contains(kv, filepath.Join(u, ".m2")) {
			t.Fatalf("would hand the owner's home to the Java jk: %s", kv)
		}
	}

	// The JDK copies come out read-only, as jk installs them: make them removable again.
	t.Cleanup(func() { _ = exec.Command("chmod", "-R", "u+w", base).Run() })
	tree := filepath.Join(base, "jk")
	copySource(t, src, tree)
	// The same work as jkd's: no GraalVM native image of the CLI (jkd builds none; it took
	// minutes and 4 GiB) and no IntelliJ plugin (jkd plans no actions for it). The tree since the
	// cutover (packs/java/jvm) asks for neither: an edit with nothing to change is logged, not fatal.
	for _, ed := range []struct{ file, from, to string }{
		{"clients/cli/jk.toml", "enabled = \"always\"", "enabled = true"},
		{"jk.toml", "  \"clients/intellij\",\n", ""},
	} {
		p := filepath.Join(tree, ed.file)
		b, err := os.ReadFile(p)
		if err != nil || !strings.Contains(string(b), ed.from) {
			t.Logf("%s holds no %q (%v): nothing to change", ed.file, ed.from, err)
			continue
		}
		write(t, p, strings.Replace(string(b), ed.from, ed.to, 1))
	}
	rtGitInit(t, tree, vars)

	engineDir := filepath.Join(h, "state", "engine")
	root := func() int {
		m, _ := filepath.Glob(filepath.Join(engineDir, "*.gen*.pid"))
		for _, f := range m {
			b, err := os.ReadFile(f)
			if err != nil {
				continue
			}
			pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
			// Only an engine of this home: its command line names it.
			if cmd, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline"); err == nil && strings.Contains(string(cmd), h) {
				return pid
			}
		}
		return 0
	}
	stopEngine := func() {
		pid := root()
		if pid <= 0 {
			return
		}
		c := exec.Command(filepath.Join(h, "bin", "jk"), "engine", "stop", "--now")
		c.Dir, c.Env = tree, vars
		_ = c.Run()
		for i := 0; i < 300 && root() == pid; i++ {
			time.Sleep(100 * time.Millisecond)
		}
		if root() == pid {
			t.Logf("private engine %d still up after stop; killing it", pid)
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
	t.Cleanup(stopEngine)
	out := newRTOut(t, "oldjk")
	classify := func(pid, root int, argv []string) string {
		if pid == root {
			return "engine"
		}
		return javaMain(argv)
	}
	run := func(name string, args ...string) (bool, time.Duration, string) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
		defer cancel()
		c := exec.CommandContext(ctx, filepath.Join(h, "bin", "jk"), args...)
		c.Dir, c.Env = tree, vars
		var buf strings.Builder
		c.Stdout, c.Stderr = &buf, &buf
		t0 := time.Now()
		err := c.Run()
		wall := time.Since(t0)
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatalf("jk %v: %v", args, err)
		}
		o := buf.String()
		if b, err := os.ReadFile(filepath.Join(tree, "target", "jk-profile.json")); err == nil {
			out.keep(name+".profile.json", string(b)) // the Java jk's build timeline
		}
		if cmd, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", root())); err == nil && name == "cold build" {
			out.logf(t, "engine: %s", strings.ReplaceAll(string(cmd), "\x00", " "))
		}
		last := ""
		sc := bufio.NewScanner(strings.NewReader(o))
		for sc.Scan() {
			if l := strings.TrimSpace(sc.Text()); l != "" {
				last = l
			}
		}
		out.logf(t, "%s: exit %d; %s", name, code, last)
		switch name {
		case "whole test suite":
			return code == 0 || code == 1, wall, o
		case "format check", "guard", "guard again":
			return true, wall, o
		}
		return code == 0, wall, o
	}
	build := []string{"-x", "-u", "build", "-S"}
	if os.Getenv("JK_RTB_OLD_JSONL") == "1" {
		build = []string{"-x", "-u", "-v", "-O", "jsonl", "build", "-S"}
	}
	rtSequence(t, out, tree, root, classify, run, build,
		[]string{"-x", "-u", "test", "--continue", "-b"}, []string{"-x", "-u", "format", "--check"}, []string{"-x", "-u", "guard", "--continue"})
	logs, _ := filepath.Glob(filepath.Join(engineDir, "*.log"))
	for _, l := range logs {
		if b, err := os.ReadFile(l); err == nil {
			out.keep("engine-"+filepath.Base(l), string(b))
		}
	}
	stopEngine()
}

// rtGitInit makes the copy a git repository of its own, as a checkout is: jk's tests run git in
// their checkout (after every class, some of them), and a copy without one makes them fail
// fast instead, or, with a worktree's .git file copied, run against the source repository.
func rtGitInit(t *testing.T, tree string, vars []string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(tree, ".git")); err == nil {
		t.Fatal("the copy holds a .git: git in it would reach the source repository")
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"-c", "user.name=bench", "-c", "user.email=bench@localhost",
		"-c", "commit.gpgsign=false", "commit", "-q", "--no-verify", "-m", "copy"}} {
		c := exec.Command("git", args...)
		c.Dir, c.Env = tree, vars
		if b, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, b)
		}
		if args[0] == "init" {
			c := exec.Command("git", "rev-parse", "--show-toplevel", "--absolute-git-dir")
			c.Dir, c.Env = tree, vars
			b, err := c.Output()
			if want := tree + "\n" + filepath.Join(tree, ".git") + "\n"; err != nil || string(b) != want {
				t.Fatalf("git in the copy resolves to %q (%v), want its own repository", b, err)
			}
		}
	}
}

// rtWrapperJDK makes a JDK whose bin/java rewrites the collector and heap flags of the Java
// pack's host (JK_RTB_HOST) and its javac worker (JK_RTB_JAVAC) and runs every other JVM (the
// test JVMs, the junit driver) exactly as asked: every other file links to the real JDK.
func rtWrapperJDK(t *testing.T, real, dir string) {
	t.Helper()
	ents, err := os.ReadDir(real)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		if e.Name() == "bin" {
			continue
		}
		if err := os.Symlink(filepath.Join(real, e.Name()), filepath.Join(dir, e.Name())); err != nil {
			t.Fatal(err)
		}
	}
	bins, err := os.ReadDir(filepath.Join(real, "bin"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, b := range bins {
		if b.Name() == "java" {
			continue
		}
		if b.Name() == "javac" { // a script, not a link: jkd finds JDKs by javac on PATH, through links
			sh := "#!/bin/bash\nexec " + filepath.Join(real, "bin", "javac") + " \"$@\"\n"
			if err := os.WriteFile(filepath.Join(dir, "bin", "javac"), []byte(sh), 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.Symlink(filepath.Join(real, "bin", b.Name()), filepath.Join(dir, "bin", b.Name())); err != nil {
			t.Fatal(err)
		}
	}
	script := `#!/bin/bash
# PROTOTYPE (runtime-hosts GC matrix): swap the collector and heap flags of the pack host and
# the javac worker; every other JVM runs as asked.
real=` + filepath.Join(real, "bin", "java") + `
role=
for a in "$@"; do
  case "$a" in
    cc.jumpkick.pack.PackHostMain) role=host ;;
    javac) [ "$prev" = cc.jumpkick.pack.PackWorkerMain ] && role=javac ;;
  esac
  prev=$a
done
case $role in
  host) extra=$JK_RTB_HOST ;;
  javac) extra=$JK_RTB_JAVAC ;;
  *) exec "$real" "$@" ;;
esac
[ -z "$extra" ] && exec "$real" "$@"
out=()
for a in "$@"; do
  case "$a" in
    -XX:+Use*GC|-XX:*G1Periodic*|-XX:MinHeapFreeRatio=*|-XX:MaxHeapFreeRatio=*|-Xmn*|-XX:-ShrinkHeapInSteps|-XX:TrimNativeHeapInterval=*) ;;
    -cp) out+=($extra -cp) ;;
    *) out+=("$a") ;;
  esac
done
exec "$real" "${out[@]}"
`
	if err := os.WriteFile(filepath.Join(dir, "bin", "java"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

// TestRuntimeHostsGC is one cell of the GC and flag matrix: JK_RTB_CELL names it, JK_RTB_HOST and
// JK_RTB_JAVAC are the flags the host and the javac worker get in place of their collector and
// heap-shape flags (an -Xmx or -XX:MaxRAM there wins over the descriptor's, being later). Cold
// build, no-op, body edit, ABI edit, then the resident tree a minute later (both trimmed).
func TestRuntimeHostsGC(t *testing.T) {
	if os.Getenv("JK_E2E_RTBENCH") != "gc" {
		t.Skip("prototype measurement: set JK_E2E_RTBENCH=gc")
	}
	cell := os.Getenv("JK_RTB_CELL")
	src := rtSource(t)
	realJDK := jdkHome()
	if realJDK == "" {
		t.Skip("no JDK 25")
	}
	wrap := filepath.Join(t.TempDir(), "jdk")
	if err := os.MkdirAll(wrap, 0o755); err != nil {
		t.Fatal(err)
	}
	rtWrapperJDK(t, realJDK, wrap)
	t.Setenv("JAVA_HOME", wrap)
	e := javaEnvWith(t, func(dir string) javatest.Stores {
		s, missing := javatest.SeedLock(t, dir, filepath.Join(src, "jk-lock.toml"))
		if len(missing) > 0 && os.Getenv("JK_E2E_NETWORK") != "1" {
			t.Skipf("%d packages missing; set JK_E2E_NETWORK=1", len(missing))
		}
		return s
	})
	e.vars = append(e.vars, "JK_RTB_HOST="+os.Getenv("JK_RTB_HOST"), "JK_RTB_JAVAC="+os.Getenv("JK_RTB_JAVAC"))
	// The wrapper must be the only JDK jkd finds: no JDK on the children's PATH.
	for i, kv := range e.vars {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			var keep []string
			for _, d := range filepath.SplitList(v) {
				if !strings.Contains(d, "/.jdks/") && !strings.Contains(d, "sdkman") && !strings.Contains(d, "/jvm/") {
					keep = append(keep, d)
				}
			}
			e.vars[i] = "PATH=" + strings.Join(append([]string{filepath.Join(wrap, "bin")}, keep...), string(os.PathListSeparator))
		}
	}
	tree := filepath.Join(t.TempDir(), "jk")
	copySource(t, src, tree)
	jkdForm(t, tree)
	lockTree(t, e, tree)
	rtGitInit(t, tree, e.vars)
	out := newRTOut(t, "gc-"+cell)
	root := func() int { return transport.ReadPID(transport.Paths(e.home)) }
	classify := func(pid, root int, argv []string) string {
		if pid == root {
			return "jkd"
		}
		return javaMain(argv)
	}
	unlock := rtLock(t)
	defer unlock()
	out.logf(t, "cell %s: host %q javac %q; load %s", cell, os.Getenv("JK_RTB_HOST"), os.Getenv("JK_RTB_JAVAC"), loadAvg())
	planMs := func(stdout string) string {
		for _, l := range strings.Split(stdout, "\n") {
			if strings.Contains(l, `"phase":"plan"`) && strings.Contains(l, `"finished"`) {
				if i := strings.Index(l, `"label":"`); i >= 0 {
					return strings.TrimSuffix(strings.SplitN(l[i+9:], `"`, 2)[0], "")
				}
			}
		}
		return "?"
	}
	measure := func(name string) {
		s := newRTSampler(root, classify)
		c0 := childCPU()
		r := e.jk(tree, "-O", "jsonl", "build", "-S")
		peak, cpu, procs, classes := s.done()
		if r.code != 0 {
			out.keep(name+".out", r.stdout+r.stderr)
			lb, _ := os.ReadFile(transport.Paths(e.home).Log)
			if m, _ := filepath.Glob(filepath.Join(e.home, "journal", "workspaces", "*", "runs", "*", "details.jsonl")); len(m) > 0 {
				d, _ := os.ReadFile(m[0])
				lb = append(lb, d...)
			}
			t.Fatalf("%s: %s\n--- jkd log\n%s", name, tail(r.String(), 30), tail(string(lb), 15))
		}
		out.logf(t, "| %s | %s | %.1f s | %.0f s | %.1f s | %d MiB | %d | plan: %s | %s |", cell, name, r.wall.Seconds(),
			cpu.Seconds(), (childCPU() - c0).Seconds(), peak>>20, procs, planMs(r.stdout), classes)
	}
	measure("cold build")
	for pid := range func() map[int]bool { // the flags each role really ran with
		m := map[int]bool{}
		procs, _ := rtTree(root(), classify)
		for _, p := range procs {
			if p.class == "PackHostMain" || p.class == "worker javac" {
				m[p.pid] = true
			}
		}
		return m
	}() {
		if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid)); err == nil {
			args := strings.Split(string(b), "\x00")
			flags := []string{args[0]}
			for _, a := range args {
				if strings.HasPrefix(a, "-X") {
					flags = append(flags, a)
				}
			}
			out.logf(t, "argv of %d: %s", pid, strings.Join(flags, " "))
		}
	}
	measure("warm no-op")
	hashing := filepath.Join(tree, rtHashing)
	b, err := os.ReadFile(hashing)
	if err != nil {
		t.Fatal(err)
	}
	write(t, hashing, strings.Replace(string(b), "return ", "return  ", 1))
	measure("body edit")
	i := strings.LastIndex(string(b), "}")
	write(t, hashing, string(b[:i])+"    public static int jkdSelfHostProbe() {\n        return 1;\n    }\n}\n")
	measure("ABI edit")
	time.Sleep(60 * time.Second)
	procs, _ := rtTree(root(), classify)
	var parts []string
	for _, p := range procs {
		parts = append(parts, fmt.Sprintf("%s %d", p.class, p.rss>>20))
	}
	out.logf(t, "| %s | settled +60 s | %s MiB |", cell, strings.Join(parts, ", "))
	stopAndWait(t, e)
}

// testStepErrors are the error diagnostics of the test steps in a jsonl run's output, one line
// each (member: message): a test JVM that exited before its suite finished, not a failed case.
func testStepErrors(stdout string) []string {
	var out []string
	for _, l := range strings.Split(stdout, "\n") {
		if !strings.Contains(l, `"severity":"error"`) {
			continue
		}
		var ev struct {
			Member     string `json:"member"`
			Step       string `json:"step"`
			Diagnostic struct {
				Severity, Message string
			} `json:"diagnostic"`
		}
		if json.Unmarshal([]byte(l), &ev) != nil || ev.Diagnostic.Severity != "error" || !strings.HasSuffix(ev.Step, ":test") {
			continue
		}
		msg, _, _ := strings.Cut(ev.Diagnostic.Message, "\n")
		if len(msg) > 200 {
			msg = msg[:200]
		}
		out = append(out, ev.Member+": "+msg)
	}
	return out
}
