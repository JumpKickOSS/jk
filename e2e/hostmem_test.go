package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
)

// The pack host's memory, read from outside the JVM (docs/design/leases.md section 15): Native
// Memory Tracking needs the host started with -XX:NativeMemoryTracking=summary, which the Java
// pack's diagnostic switch JK_PACK_HOST_JVM_ARGS adds to its launch.

// hostSnapshot writes what jcmd and /proc say of the JVM pid into dir/<label>.txt: resident and
// proportional sets (anonymous against file-backed), Native Memory Tracking's summary when the JVM
// tracks, the heap, metaspace, code cache and thread count. A failing jcmd is written as such.
func hostSnapshot(t *testing.T, dir, label string, pid int) string {
	t.Helper()
	var sb strings.Builder
	fmt.Fprintf(&sb, "== %s pid %d at %s, load %s\n", label, pid, time.Now().Format("15:04:05"), hostLoad())
	if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/smaps_rollup", pid)); err == nil {
		sb.WriteString("-- smaps_rollup\n")
		sb.Write(b)
	}
	if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid)); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(l, "Vm") || strings.HasPrefix(l, "Rss") || strings.HasPrefix(l, "Threads") {
				sb.WriteString(l + "\n")
			}
		}
	}
	jcmd := jcmdFor(pid)
	for _, c := range [][]string{{"VM.native_memory", "summary"}, {"GC.heap_info"}, {"VM.metaspace", "basic"}, {"Compiler.codecache"}, {"VM.flags"}} {
		out, err := exec.Command(jcmd, append([]string{strconv.Itoa(pid)}, c...)...).CombinedOutput()
		fmt.Fprintf(&sb, "-- jcmd %s (%v)\n%s\n", strings.Join(c, " "), err, out)
	}
	if strings.Contains(label, "rest") {
		// What the heap holds at rest (a histogram collects first: live objects only).
		out, err := exec.Command(jcmd, strconv.Itoa(pid), "GC.class_histogram").CombinedOutput()
		fmt.Fprintf(&sb, "-- jcmd GC.class_histogram (%v)\n%s\n", err, strings.Join(strings.SplitN(string(out), "\n", 45)[:min(44, strings.Count(string(out), "\n"))], "\n"))
	}
	if strings.Contains(label, "rest") && os.Getenv("JK_E2E_HOSTMEM_HEAPDUMP") == "1" && dir != "" {
		// The live heap, for a walk from its roots (what keeps it alive).
		out, err := exec.Command(jcmd, strconv.Itoa(pid), "GC.heap_dump", filepath.Join(dir, label+".hprof")).CombinedOutput()
		fmt.Fprintf(&sb, "-- jcmd GC.heap_dump (%v)\n%s\n", err, out)
	}
	if strings.Contains(label, "rest") && os.Getenv("JK_E2E_HOSTMEM_JFR") == "1" && dir != "" {
		// With a recording started by the launch (-XX:StartFlightRecording), its old-object samples
		// with their paths to the GC roots: what keeps the heap's live part alive.
		out, err := exec.Command(jcmd, strconv.Itoa(pid), "JFR.dump", "path-to-gc-roots=true", "filename="+filepath.Join(dir, label+".jfr")).CombinedOutput()
		fmt.Fprintf(&sb, "-- jcmd JFR.dump (%v)\n%s\n", err, out)
	}
	if out, err := exec.Command(jcmd, strconv.Itoa(pid), "Thread.print").CombinedOutput(); err == nil {
		n := strings.Count(string(out), "\n\"")
		fmt.Fprintf(&sb, "-- threads (Thread.print entries): %d\n", n)
	}
	if dir != "" {
		f := filepath.Join(dir, label+".txt")
		if err := os.WriteFile(f, []byte(sb.String()), 0o644); err != nil {
			t.Error(err)
		}
	}
	return sb.String()
}

// jcmdFor is the jcmd of the JDK the process runs on, else the test JDK's.
func jcmdFor(pid int) string {
	if exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid)); err == nil {
		if j := filepath.Join(filepath.Dir(exe), "jcmd"); isFile(j) {
			return j
		}
	}
	return filepath.Join(jdkHome(), "bin", exe("jcmd"))
}

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

// hostPeakWatch follows the Java host's resident set while a build runs and takes a snapshot each
// time it passes its last snapshot's by 64 MiB: the last one written is the host at its peak.
// stop ends it and returns the peak resident set.
func hostPeakWatch(t *testing.T, e *env, dir, label string) (stop func() int64) {
	done := make(chan struct{})
	var wg sync.WaitGroup
	var peak int64
	wg.Add(1)
	go func() {
		defer wg.Done()
		var snapAt int64
		for {
			select {
			case <-done:
				return
			case <-time.After(500 * time.Millisecond):
			}
			h := javaHostQuiet(e)
			if h == 0 {
				continue
			}
			r := hostRSS(h)
			if r > peak {
				peak = r
			}
			if r > snapAt+64<<20 {
				snapAt = r
				hostSnapshot(t, dir, label+"-peak", h)
			}
		}
	}()
	return func() int64 {
		close(done)
		wg.Wait()
		return peak
	}
}

// javaHostQuiet is the Java host's pid, 0 when none runs or the daemon does not answer.
func javaHostQuiet(e *env) int {
	defer func() { _ = recover() }()
	if h := javaHost(e.daemonStatus()); h != nil {
		return h.PID
	}
	return 0
}

// TestJavaHostMemory measures the Java pack host at rest and at its peak (JK_E2E_HOSTMEM=1;
// snapshots in JK_E2E_HOSTMEM_OUT, default the test's temp directory): after a small build, after
// ten jk guard runs that each lint a changed source. JK_E2E_HOSTMEM_REST (seconds, default 45)
// is how long the host rests before each snapshot. The host runs with Native Memory Tracking
// (JK_PACK_HOST_JVM_ARGS, plus JK_E2E_HOSTMEM_JVM_ARGS). The self-host tree's states are
// TestSelfHostJavaTree's with JK_E2E_HOSTMEM_OUT set.
func TestJavaHostMemory(t *testing.T) {
	if os.Getenv("JK_E2E_HOSTMEM") != "1" || runtime.GOOS != "linux" {
		t.Skip("set JK_E2E_HOSTMEM=1 (Linux) to measure the Java pack host's memory")
	}
	out := os.Getenv("JK_E2E_HOSTMEM_OUT")
	if out == "" {
		out = t.TempDir()
	}
	rest := 45 * time.Second
	if s, err := strconv.Atoi(os.Getenv("JK_E2E_HOSTMEM_REST")); err == nil && s > 0 {
		rest = time.Duration(s) * time.Second
	}
	e := pluginEnv(t, "lint", nil)
	t.Cleanup(func() {
		if b, err := os.ReadFile(transport.Paths(e.home).Log); err == nil {
			_ = os.WriteFile(filepath.Join(out, "jkd.log"), b, 0o644)
		}
	})
	e.vars = append(e.vars, "JK_PACK_HOST_IDLE_MS=3600000",
		"JK_PACK_HOST_JVM_ARGS="+strings.TrimSpace("-XX:NativeMemoryTracking=summary "+os.Getenv("JK_E2E_HOSTMEM_JVM_ARGS")))
	snap := func(label string) {
		time.Sleep(rest)
		h := javaHostQuiet(e)
		if h == 0 {
			t.Fatalf("%s: no Java host runs", label)
		}
		s := hostSnapshot(t, out, label, h)
		t.Logf("%s: host %d MiB resident\n%s", label, hostRSS(h)>>20, s)
	}

	app := fixture(t, "javaapp")
	stop := hostPeakWatch(t, e, out, "small")
	r := firstJavaBuild(t, e, app, "build", "-S")
	t.Logf("small build: exit %d, %v, host peak %d MiB", r.code, r.wall, stop()>>20)
	if r.code != 0 {
		t.Fatal(r)
	}
	snap("small-rest")

	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"linted\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.lint]\ncheckstyle = \"checkstyle.xml\"\n")
	writeAll(t, filepath.Join(dir, "checkstyle.xml"), `<?xml version="1.0"?>
<!DOCTYPE module PUBLIC "-//Checkstyle//DTD Checkstyle Configuration 1.3//EN" "https://checkstyle.org/dtds/configuration_1_3.dtd">
<module name="Checker">
  <property name="severity" value="warning"/>
  <module name="TreeWalker">
    <module name="ConstantName"/>
  </module>
</module>
`)
	stop = hostPeakWatch(t, e, out, "lint")
	for i := range 10 {
		writeAll(t, filepath.Join(dir, "src/main/java/demo/Lib.java"),
			fmt.Sprintf("package demo;\n\npublic final class Lib {\n    public static final int notAConstantName = %d;\n}\n", i))
		r := firstJavaBuild(t, e, dir, "-O", "jsonl", "guard")
		if r.code != 0 {
			t.Fatalf("lint build %d: %s", i, r)
		}
		if st := stepStatuses(t, r.stdout); st[". linted:java:plugin:lint-checkstyle"] != "succeeded" {
			t.Errorf("lint build %d: the lint step did not run: %v", i, st)
		}
		t.Logf("lint build %d: %v", i, r.wall)
	}
	t.Logf("ten lint builds: host peak %d MiB", stop()>>20)
	snap("lint-rest")
}

// heapCommitted is what jcmd GC.heap_info says the JVM pid has committed of its heap, in bytes
// (0 when it cannot be read).
func heapCommitted(pid int) int64 {
	out, err := exec.Command(jcmdFor(pid), strconv.Itoa(pid), "GC.heap_info").CombinedOutput()
	if err != nil {
		return 0
	}
	m := heapCommittedRe.FindStringSubmatch(string(out))
	if m == nil {
		return 0
	}
	kb, _ := strconv.ParseInt(m[1], 10, 64)
	return kb << 10
}

var heapCommittedRe = regexp.MustCompile(`committed (\d+)K`)

// TestJavaHostGivesHeapBack: the Java pack host's heap floor is below its first heap (MinHeapSize
// under -Xms) and its concurrent mark stack starts small, and after a build the host's heap is
// given back below its first size within a generous bound (the build's end trims the host:
// worker/trim drops the compiler's resident state and collects, and the collection shrinks the
// heap to its live part). docs/design/leases.md section 15.
func TestJavaHostGivesHeapBack(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads the host through /proc and jcmd")
	}
	e := javaEnv(t)
	app := fixture(t, "javaapp")
	r := firstJavaBuild(t, e, app, "build", "-S")
	if r.code != 0 {
		t.Fatal(r)
	}
	h := javaHostQuiet(e)
	if h == 0 {
		t.Fatal("no Java host runs after the build")
	}
	flags, err := exec.Command(jcmdFor(h), strconv.Itoa(h), "VM.flags").CombinedOutput()
	if err != nil {
		t.Fatalf("jcmd VM.flags: %v\n%s", err, flags)
	}
	for _, want := range []string{"-XX:MinHeapSize=16777216", "-XX:InitialHeapSize=67108864", "-XX:MarkStackSize=524288", "-XX:SoftRefLRUPolicyMSPerMB=1", "-XX:CICompilerCount=4"} {
		if !strings.Contains(string(flags), want) {
			t.Errorf("the host runs without %s:\n%s", want, flags)
		}
	}
	const first = 64 << 20
	deadline := time.Now().Add(45 * time.Second)
	var c int64
	for {
		c = heapCommitted(h)
		if c > 0 && c < first {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the host still has %d MiB of heap committed 45 s after a small build (want under its first %d MiB)", c>>20, first>>20)
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Logf("the host's heap after the build: %d MiB committed, %d MiB resident", c>>20, hostRSS(h)>>20)
}

// pooledLoaders is how many pooled processor loaders (ProcessorLoaders$PooledLoader) with classes the
// JVM pid holds (jcmd VM.classloader_stats), -1 when it cannot be read.
func pooledLoaders(pid int) int {
	out, err := exec.Command(jcmdFor(pid), strconv.Itoa(pid), "VM.classloader_stats").CombinedOutput()
	if err != nil {
		return -1
	}
	n := 0
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Fields(l)
		// ClassLoader Parent CLD* Classes ChunkSz BlockSz Type
		if len(f) >= 7 && f[len(f)-1] == "cc.jumpkick.java.compiler.ProcessorLoaders$PooledLoader" && f[3] != "0" {
			n++
		}
	}
	return n
}

// TestJavaHostClosesIdleProcessorLoaders: a build whose member runs an annotation processor leaves
// the processor path's loader warm for the next compile; once the host has stayed idle past its
// settle time (CompilerSettle.AFTER_MS, 25 s after the build's trim; here JK_PACK_HOST_SETTLE_MS
// makes it 5 s, room for the read of the loaders right after the build) it closes the idle loader
// and collects, so the loader and its classes are gone (a processor's static state held its last
// compiles' trees: docs/design/leases.md section 15).
func TestJavaHostClosesIdleProcessorLoaders(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads the host through jcmd")
	}
	e := javaEnv(t)
	e.vars = append(e.vars, "JK_PACK_HOST_SETTLE_MS=5000")
	dir := fixture(t, "javaproc")
	r := firstJavaBuild(t, e, dir, "build", "-S")
	if r.code != 0 {
		t.Fatal(r)
	}
	h := javaHostQuiet(e)
	if h == 0 {
		t.Fatal("no Java host runs after the build")
	}
	before := pooledLoaders(h)
	if before < 1 {
		t.Fatalf("no processor loader is held after a build that ran a processor (%d)", before)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		n := pooledLoaders(h)
		if n >= 0 && n < before {
			t.Logf("processor loaders with classes: %d after the build, %d once the host settled", before, n)
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the idle host still holds %d processor loaders 30 s after the build (%d right after it), settling after 5 s", n, before)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// hostRSS is the resident set of pid in bytes (Linux; 0 elsewhere or when it is gone).
func hostRSS(pid int) int64 {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return 0
	}
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) >= 2 && f[0] == "VmRSS:" {
			kb, _ := strconv.ParseInt(f[1], 10, 64)
			return kb << 10
		}
	}
	return 0
}

// hostLoad is the machine's load averages (Linux; "?" elsewhere).
func hostLoad() string {
	b, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return "?"
	}
	return strings.TrimSpace(string(b))
}

// TestJavaHostClosesIdleLoadersWhenATestRunsJVMsAreShortOfMemory: under a budget too small for a
// test run's JVMs at their ceiling beside the host, jkd asks the host to give back what it keeps
// warm before they start (worker/trim with memoryWanted) and the host closes its idle processor
// loaders then, not 25 s later; under a roomy budget it asks nothing and the loaders stay warm for
// the next edit.
func TestJavaHostClosesIdleLoadersWhenATestRunsJVMsAreShortOfMemory(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads the host through jcmd")
	}
	parallel(t, jvmSlots) // the rows make the envs, one after another in this slot
	for _, tc := range []struct {
		name   string
		budget string // JK_MEMORY_BUDGET; "" is the machine's
		want   bool
	}{
		{"roomy", "", false},
		// The host's lease and the test JVMs' (672 MiB, 512 reserved) do not both fit in 1 GiB;
		// at 2 GiB they do, at their ceiling too, and nothing is asked.
		{"tight", "1g", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := javaEnv(t)
			if tc.budget != "" {
				e.vars = append(e.vars, "JK_MEMORY_BUDGET="+tc.budget)
			}
			dir := fixture(t, "javaprocdeps")
			if r := firstJavaBuild(t, e, dir, "-O", "jsonl", "test"); r.code != 0 {
				t.Fatalf("jk test: %s", r)
			}
			h := javaHostQuiet(e)
			if h == 0 {
				t.Fatal("no Java host runs after the test")
			}
			loaders := pooledLoaders(h)
			b, _ := os.ReadFile(filepath.Join(e.home, "daemon", "jkd.log"))
			gave := strings.Contains(string(b), "gave back what it keeps warm")
			t.Logf("budget %q: processor loaders with classes right after the test: %d; jkd asked the host to give back: %v", tc.budget, loaders, gave)
			switch {
			case tc.want && !gave:
				t.Fatalf("jkd did not ask the host to give back before the test JVMs under a budget of %s; jkd's log:\n%s", tc.budget, b)
			case tc.want && loaders != 0:
				t.Fatalf("the host still holds %d processor loaders right after a test run that was short of memory", loaders)
			case !tc.want && gave:
				t.Fatalf("jkd asked the host to give back under a roomy budget; jkd's log:\n%s", b)
			case !tc.want && loaders < 1:
				t.Fatalf("the host holds no processor loader right after the test under a roomy budget (%d): the next edit would load them again", loaders)
			}
		})
	}
}
