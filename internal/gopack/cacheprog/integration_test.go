package cacheprog

import (
	"bufio"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The test binary doubles as the cache program: GOCACHEPROG names it with JK_TEST_CACHEPROG_DIR
// set, and TestMain serves instead of running tests.
func TestMain(m *testing.M) {
	if dir := os.Getenv("JK_TEST_CACHEPROG_DIR"); dir != "" {
		srv, err := Open(dir)
		if err != nil {
			os.Stderr.WriteString(err.Error() + "\n")
			os.Exit(1)
		}
		serr := srv.Serve(context.Background(), os.Stdin, os.Stdout)
		if p := os.Getenv("JK_TEST_CACHEPROG_STATS"); p != "" {
			f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
			if err == nil {
				_ = json.NewEncoder(f).Encode(srv.Stats())
				f.Close()
			}
		}
		if serr != nil {
			os.Stderr.WriteString(serr.Error() + "\n")
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

const fixtureMod = `module example.com/cp

go 1.21
`

var fixtureFiles = map[string]string{
	"go.mod": fixtureMod,
	"lib/lib.go": `package lib

import "strings"

// Shout upper-cases.
func Shout(s string) string { return strings.ToUpper(s) + "!" }
`,
	"lib/lib_test.go": `package lib

import "testing"

func TestShout(t *testing.T) {
	if Shout("a") != "A!" {
		t.Fatal("bad")
	}
}
`,
	"cmd/hello/main.go": `package main

import (
	"fmt"

	"example.com/cp/lib"
)

func main() { fmt.Println(lib.Shout("hello")) }
`,
}

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func readStats(t *testing.T, path string) []Stats {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []Stats
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var s Stats
		if err := json.Unmarshal(sc.Bytes(), &s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

// TestRealGoBuildServedFromCAS builds a module twice with GOCACHEPROG pointing at this package,
// each time with a fresh, empty GOCACHE: the second build (and a test run) must be served from
// jk's CAS.
func TestRealGoBuildServedFromCAS(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go binary on PATH")
	}
	if testing.Short() {
		t.Skip("builds with the real go command")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	mod := filepath.Join(tmp, "mod")
	writeTree(t, mod, fixtureFiles)
	// The go command does not cache a test result whose inputs include a file modified in the
	// last two seconds (cmd/go's modTimeCutoff): on an idle machine the first test run comes that
	// soon after the fixture is written, and the second run misses. The fixture is made old.
	old := time.Now().Add(-time.Hour)
	_ = filepath.WalkDir(mod, func(p string, _ fs.DirEntry, err error) error {
		if err == nil {
			_ = os.Chtimes(p, old, old)
		}
		return nil
	})
	jkDir := filepath.Join(tmp, "jk")
	statsFile := filepath.Join(tmp, "stats.jsonl")

	run := func(gocache string, args ...string) string {
		t.Helper()
		cmd := exec.Command(goBin, args...)
		cmd.Dir = mod
		cmd.Env = append(os.Environ(),
			"GOCACHE="+gocache,
			"GOCACHEPROG="+self,
			"JK_TEST_CACHEPROG_DIR="+jkDir,
			"JK_TEST_CACHEPROG_STATS="+statsFile,
			"GOTOOLCHAIN=local", "GOPROXY=off", "GOFLAGS=-mod=mod", "GOWORK=off",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return string(out)
	}

	run(filepath.Join(tmp, "gocache1"), "build", "-o", filepath.Join(tmp, "hello1"), "./cmd/hello")
	run(filepath.Join(tmp, "gocache2"), "build", "-o", filepath.Join(tmp, "hello2"), "./cmd/hello")
	run(filepath.Join(tmp, "gocache3"), "test", "./lib")
	out := run(filepath.Join(tmp, "gocache4"), "test", "./lib")

	st := readStats(t, statsFile)
	if len(st) != 4 {
		t.Fatalf("stats lines %d, want 4: %+v", len(st), st)
	}
	cold, warm, test1, test2 := st[0], st[1], st[2], st[3]
	t.Logf("cold %+v", cold)
	t.Logf("warm %+v", warm)
	t.Logf("test %+v / %+v", test1, test2)
	if cold.Puts == 0 || cold.NewBlobs == 0 || cold.Errors != 0 {
		t.Errorf("cold build stored nothing: %+v", cold)
	}
	// Every compile of the second build is a hit. A few small link-side entries miss and are
	// put again (measured on Go 1.27.3: 3 misses, 627 bytes, against 32 MB served).
	if warm.Hits < cold.Misses || warm.Misses > 4 || warm.PutBytes*100 > cold.PutBytes || warm.HitBytes*10 < cold.PutBytes*9 || warm.Errors != 0 {
		t.Errorf("warm build not served from the CAS: cold %+v warm %+v", cold, warm)
	}
	if test2.Misses != 0 || !strings.Contains(out, "(cached)") {
		t.Errorf("second test run not a cached replay from the CAS: %+v\n%s", test2, out)
	}
	// The binaries are the same bytes.
	a, _ := os.ReadFile(filepath.Join(tmp, "hello1"))
	b, _ := os.ReadFile(filepath.Join(tmp, "hello2"))
	if len(a) == 0 || string(a) != string(b) {
		t.Errorf("binaries differ (%d vs %d bytes)", len(a), len(b))
	}
	// Nothing landed in the fresh GOCACHE but its bookkeeping (the CAS holds the outputs).
	var size int64
	_ = filepath.Walk(filepath.Join(tmp, "gocache2"), func(_ string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			size += fi.Size()
		}
		return nil
	})
	if size > 64<<10 {
		t.Errorf("GOCACHE holds %d bytes: outputs went to the native cache", size)
	}
}
