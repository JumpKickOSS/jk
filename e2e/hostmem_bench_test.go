//go:build bench

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
)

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
