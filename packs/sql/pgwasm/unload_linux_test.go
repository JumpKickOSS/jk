package pgwasm

import (
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// execAnon is the size in bytes of the process's anonymous executable mappings: wazero's compiled
// code.
func execAnon(t *testing.T) int {
	t.Helper()
	runtime.GC() // wazero unmaps code by a finalizer, once nothing holds it
	runtime.GC()
	time.Sleep(20 * time.Millisecond)
	b, err := os.ReadFile("/proc/self/maps")
	if err != nil {
		t.Skip(err)
	}
	n := 0
	for l := range strings.Lines(string(b)) {
		f := strings.Fields(l)
		if len(f) != 5 || !strings.Contains(f[1], "x") {
			continue
		}
		lo, hi, _ := strings.Cut(f[0], "-")
		from, err1 := strconv.ParseUint(lo, 16, 64)
		to, err2 := strconv.ParseUint(hi, 16, 64)
		if err1 != nil || err2 != nil {
			t.Fatalf("a mapping's range %q", f[0])
		}
		n += int(to - from)
	}
	return n
}

// An unloaded parser holds no compiled code, with a cache directory (as jkd always gives one) or
// without, and parses again. In a process of its own, away from the other tests' parsers.
func TestUnloadFreesTheCompiledCode(t *testing.T) {
	const alone = "JK_TEST_PGWASM_ALONE"
	if os.Getenv(alone) == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestUnloadFreesTheCompiledCode$")
		cmd.Env = append(os.Environ(), alone+"=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	for _, c := range []struct{ name, dir string }{{"no cache directory", ""}, {"a cache directory", t.TempDir()}} {
		before := execAnon(t)
		p := New(Config{CacheDir: c.dir, Idle: -1})
		for range 2 {
			if _, err := p.Parse(t.Context(), "select 1"); err != nil {
				t.Fatal(err)
			}
			if loaded := execAnon(t); loaded-before < 1<<20 {
				t.Fatalf("%s: a loaded parser holds %d bytes of code: the test sees nothing", c.name, loaded-before)
			}
			p.Close()
			if left := execAnon(t) - before; left != 0 {
				t.Errorf("%s: %d bytes of compiled code left after the unload", c.name, left)
			}
		}
	}
}
