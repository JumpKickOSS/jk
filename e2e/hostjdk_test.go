package e2e

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestJavaFirstRunNoJDK is a first run on a machine with no JDK at all: no JAVA_HOME, no JDK on
// PATH and discovery off (JK_TOOLCHAIN_DISCOVER=off: the machine's own JDKs under /usr/lib/jvm
// or ~/.jdks are not seen). `jk build` of a Java fixture downloads the Java pack host's JDK once,
// from the pack's pinned list (packs/java/host-jdk.json, Eclipse Temurin), verified by digest,
// into the private home's toolchain store; the pack host starts on it and the build passes. A
// second build downloads nothing. The download is about 140 MB, so the test runs only with
// JK_E2E_NETWORK=1; JK_E2E_HOST_JDK_MIRROR names a directory URL holding the same archives (a
// local copy) instead.
func TestJavaFirstRunNoJDK(t *testing.T) {
	if os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skip("downloads the pack host's JDK (about 140 MB): set JK_E2E_NETWORK=1")
	}
	e := javaEnv(t)
	e.timeout = 20 * time.Minute
	e.vars = append(withoutVar(withoutVar(e.vars, "JAVA_HOME"), "PATH"), "PATH="+pathWithoutJDK(), "JK_TOOLCHAIN_DISCOVER=off")
	if m := os.Getenv("JK_E2E_HOST_JDK_MIRROR"); m != "" {
		e.vars = append(e.vars, "JK_PACK_HOST_JDK_URL="+m)
	}
	dir := fixture(t, "javaapp")
	// The download's account is a note: the agent channel carries it (a person sees the
	// download's progress, and the note under -v).
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	out := r.stdout + r.stderr
	if !strings.Contains(out, "downloading JDK temurin-25.") || !strings.Contains(out, "Eclipse Adoptium") {
		t.Errorf("the first build does not say what it downloads:\n%s", out)
	}
	jdks, _ := filepath.Glob(filepath.Join(e.home, "toolchains", "jdk", "temurin-25.*"))
	var homes []string
	for _, j := range jdks {
		if fi, err := os.Stat(j); err == nil && fi.IsDir() {
			homes = append(homes, j)
		}
	}
	if len(homes) != 1 {
		t.Fatalf("JDKs in the store: %v, want one", jdks)
	}
	t.Logf("first run: %s, the JDK in %s", r.wall.Round(100*time.Millisecond), homes[0])
	if runtime.GOOS == "linux" {
		h := javaHost(e.daemonStatus())
		if h == nil || h.PID == 0 {
			t.Fatal("no Java pack host is running after the build")
		}
		if got := argv0(t, h.PID); !strings.HasPrefix(got, homes[0]+string(filepath.Separator)) {
			t.Errorf("the pack host runs on %s, not the downloaded JDK in %s", got, homes[0])
		}
	}
	e.stopDaemon()
	r = e.jk(dir, "-O", "jsonl", "build")
	if r.code != 0 || strings.Contains(r.stdout+r.stderr, "downloading JDK") {
		t.Errorf("second build (a fresh jkd): %s", r)
	}
}

// pathWithoutJDK is this process's PATH less every directory holding a java or javac.
func pathWithoutJDK() string {
	var keep []string
	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		if d == "" {
			continue
		}
		_, err1 := os.Stat(filepath.Join(d, exe("java")))
		_, err2 := os.Stat(filepath.Join(d, exe("javac")))
		if err1 != nil && err2 != nil {
			keep = append(keep, d)
		}
	}
	return strings.Join(keep, string(os.PathListSeparator))
}
