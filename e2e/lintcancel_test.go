package e2e

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// Ctrl-C on a jk guard whose lint step runs a real Checkstyle in the pack host: jk cancels the job,
// the Checkstyle JVM is gone within a bound, the step's lease is released (the next build starts
// at once and runs its own Checkstyle), and the pack host lives on and serves that next build. The
// rule set holds one line check whose pattern backtracks for hours on one source line, so the tool
// never ends of itself while the test watches it.
func TestJavaLintCancel(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	e := pluginEnv(t, "lint", nil)
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"linted\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.lint]\ncheckstyle = \"checkstyle.xml\"\n")
	rules := func(check string) string {
		return `<?xml version="1.0"?>
<!DOCTYPE module PUBLIC "-//Checkstyle//DTD Checkstyle Configuration 1.3//EN" "https://checkstyle.org/dtds/configuration_1_3.dtd">
<module name="Checker">
  <property name="severity" value="warning"/>
` + check + `
</module>
`
	}
	// (.*a){12}b on 40 a's: 13.6 s at 30 a's, growing about 2.2 times per a.
	writeAll(t, filepath.Join(dir, "checkstyle.xml"), rules(`  <module name="RegexpSingleline">
    <property name="format" value="(.*a){12}b"/>
  </module>`))
	writeAll(t, filepath.Join(dir, "src/main/java/demo/Lib.java"),
		"package demo;\n\n// "+strings.Repeat("a", 40)+"!\npublic final class Lib {\n    public static final int ONE = 1;\n}\n")

	marker := filepath.Dir(e.home)
	pids := func(what string) []int {
		var out []int
		for _, p := range markedPIDs([]string{marker}) {
			if strings.Contains(procCmdline(p), what) {
				out = append(out, p)
			}
		}
		return out
	}
	const checkstyle = "com.puppycrawl.tools.checkstyle.Main"
	cmd := exec.Command(filepath.Join(bin, exe("jk")), "-O", "jsonl", "guard")
	cmd.Dir = dir
	cmd.Env = append([]string{}, e.vars...)
	if err := e.checkEnv(cmd.Env); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var out strings.Builder
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		buf := make([]byte, 64<<10)
		for {
			n, err := stdout.Read(buf)
			mu.Lock()
			out.Write(buf[:n])
			mu.Unlock()
			if err != nil {
				if err != io.EOF {
					t.Logf("reading jk: %v", err)
				}
				return
			}
		}
	}()
	text := func() string {
		mu.Lock()
		defer mu.Unlock()
		return out.String()
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()

	// The tool runs; the host runs it (no plugin worker JVM between them).
	var tool []int
	deadline := time.Now().Add(4 * time.Minute)
	for len(tool) == 0 {
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			<-readDone
			if os.Getenv("JK_E2E_NETWORK") != "1" {
				t.Skipf("Checkstyle never started (offline stores?):\n%s", tail(text(), 30))
			}
			t.Fatalf("Checkstyle never started:\n%s", tail(text(), 40))
		}
		select {
		case <-readDone:
			_ = cmd.Wait()
			if os.Getenv("JK_E2E_NETWORK") != "1" {
				t.Skipf("the build ended before Checkstyle ran (offline stores?):\n%s", tail(text(), 30))
			}
			t.Fatalf("the build ended before Checkstyle ran:\n%s", tail(text(), 40))
		default:
		}
		tool = pids(checkstyle)
		time.Sleep(100 * time.Millisecond)
	}
	hosts := pids("PackHostMain")
	if len(hosts) != 1 {
		t.Fatalf("want one pack host, got %v", hosts)
	}
	if w := pids("cc.jumpkick.plugin.process.PluginMain"); len(w) != 0 {
		t.Errorf("a plugin worker JVM ran beside Checkstyle: %v", w)
	}
	time.Sleep(time.Second)
	if len(pids(checkstyle)) == 0 {
		t.Fatalf("Checkstyle ended of itself before the cancel:\n%s", tail(text(), 30))
	}

	t0 := time.Now()
	_ = cmd.Process.Signal(syscall.SIGINT)
	<-readDone
	err = cmd.Wait()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	}
	if code != 130 {
		t.Errorf("jk guard exit %d after Ctrl-C, want 130\n%s", code, tail(text(), 30))
	}
	// The tool is gone within the bound: the host's cancel watch polls and kills the tree.
	const bound = 10 * time.Second
	for len(pids(checkstyle)) != 0 {
		if time.Since(t0) > bound {
			t.Fatalf("Checkstyle %v still runs %v after the cancel", pids(checkstyle), time.Since(t0))
		}
		time.Sleep(50 * time.Millisecond)
	}
	gone := time.Since(t0)
	t.Logf("Checkstyle gone %v after Ctrl-C", gone)

	// The next build starts at once: the cancelled step holds no lease and no thread of the host,
	// and the same host runs its Checkstyle.
	writeAll(t, filepath.Join(dir, "checkstyle.xml"), rules(`  <module name="TreeWalker">
    <module name="ConstantName"/>
  </module>`))
	t1 := time.Now()
	r := e.jk(dir, "-O", "jsonl", "guard")
	took := time.Since(t1)
	if r.code != 0 {
		t.Fatalf("the build after the cancel: %s", r)
	}
	if st := stepStatuses(t, r.stdout); st[". linted:java:plugin:lint-checkstyle"] != "succeeded" {
		t.Fatalf("the lint step after the cancel did not run: %v\n%s", st, r)
	}
	if took > 60*time.Second {
		t.Errorf("the build after the cancel took %v: it waited on something the cancelled step held", took)
	}
	if now := pids("PackHostMain"); len(now) != 1 || now[0] != hosts[0] {
		t.Errorf("the pack host was %v before the cancel and is %v after the next build", hosts, now)
	}
	t.Logf("the next build took %v in the same pack host %d", took, hosts[0])
}
