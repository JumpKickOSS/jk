package e2e

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// TestJavaClientJavaHome builds with a JDK that only the client's JAVA_HOME names: jkd runs in a
// minimal environment of its own (no JAVA_HOME), the JDK's directory matches none of the pack's
// discovery patterns and is on no PATH, yet the pack host and its workers run on it. The JDK is
// the test machine's own, its files linked, under a release file that makes it the newest 25 here,
// so the toolchain service ranks it first once it is found at all.
func TestJavaClientJavaHome(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads the pack's processes from /proc")
	}
	e := javaEnv(t)
	real := jdkHome()
	client := filepath.Join(t.TempDir(), "work", "client-jdk")
	if err := os.MkdirAll(client, 0o755); err != nil {
		t.Fatal(err)
	}
	ents, err := os.ReadDir(real)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range ents {
		if d.Name() == "release" {
			continue
		}
		if err := os.Symlink(filepath.Join(real, d.Name()), filepath.Join(client, d.Name())); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(client, "release"), "IMPLEMENTOR=\"Eclipse Adoptium\"\nJAVA_VERSION=\"25.99.99\"\nJAVA_RUNTIME_VERSION=\"25.99.99\"\n")
	e.vars = append(withoutVar(e.vars, "JAVA_HOME"), "JAVA_HOME="+client)

	dir := fixture(t, "javaapp")
	r := firstJavaBuild(t, e, dir, "build")
	if r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	want := filepath.Join(client, "bin", "java")
	h := javaHost(e.daemonStatus())
	if h == nil || h.PID == 0 {
		t.Fatal("no Java pack host is running after the build")
	}
	if got := argv0(t, h.PID); got != want {
		t.Fatalf("the pack host runs on %s, not the client's JAVA_HOME (%s)", got, want)
	}
	// The workers the build ran on (children of jkd, as the host is).
	workers := 0
	for _, line := range strings.Split(childCommands(parentOf(t, h.PID)), "\n") {
		if !strings.Contains(line, "PackWorkerMain") {
			continue
		}
		workers++
		if !strings.HasPrefix(line, want+" ") {
			t.Errorf("a worker runs on another JDK than the client's JAVA_HOME: %s", line)
		}
	}
	// The Java pack's host compiles itself (jk-java serves its javac pool): no worker of its own
	// then, and the host's JDK, checked above, is the compiler's.
	if workers == 0 && !strings.Contains(childCommands(parentOf(t, h.PID)), "cc.jumpkick.pack.PackHostMain") {
		t.Errorf("no pack worker or host is running after the build")
	}
}

// argv0 is the program a process was started as.
func argv0(t *testing.T, pid int) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cmdline"))
	if err != nil {
		t.Fatal(err)
	}
	s, _, _ := strings.Cut(string(b), "\x00")
	return s
}

// parentOf is a process's parent.
func parentOf(t *testing.T, pid int) int {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	f := strings.Fields(s[strings.LastIndexByte(s, ')')+1:])
	n, err := strconv.Atoi(f[1])
	if err != nil {
		t.Fatal(err)
	}
	return n
}
