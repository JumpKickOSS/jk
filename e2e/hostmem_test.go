package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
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
	fmt.Fprintf(&sb, "== %s pid %d at %s, load %s\n", label, pid, time.Now().Format("15:04:05"), loadAvg())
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
			r := rssOf(h)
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
// ten lint builds that each change the linted source. JK_E2E_HOSTMEM_REST (seconds, default 45)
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
	e.vars = append(e.vars, "JK_PACK_HOST_IDLE_MS=3600000",
		"JK_PACK_HOST_JVM_ARGS="+strings.TrimSpace("-XX:NativeMemoryTracking=summary "+os.Getenv("JK_E2E_HOSTMEM_JVM_ARGS")))
	snap := func(label string) {
		time.Sleep(rest)
		h := javaHostQuiet(e)
		if h == 0 {
			t.Fatalf("%s: no Java host runs", label)
		}
		s := hostSnapshot(t, out, label, h)
		t.Logf("%s: host %d MiB resident\n%s", label, rssOf(h)>>20, s)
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
		r := firstJavaBuild(t, e, dir, "-O", "jsonl", "build", "-S")
		if r.code != 0 {
			t.Fatalf("lint build %d: %s", i, r)
		}
		if st := stepStatuses(t, r.stdout); st[". linted:java:plugin:lint-checkstyle"] != "succeeded" {
			t.Fatalf("lint build %d: the lint step did not run: %v", i, st)
		}
		t.Logf("lint build %d: %v", i, r.wall)
	}
	t.Logf("ten lint builds: host peak %d MiB", stop()>>20)
	snap("lint-rest")
}

