package testjson

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// go test says ok when a test ends its program with status 0: the test that did, and those that
// never got to run on, are no passes. A TestMain that runs no test at all is said.
func TestAProgramThatEndsEarlyPassedNoTest(t *testing.T) {
	for _, c := range []struct {
		name, body string
		want       map[string]protocol.TestOutcome
		warns      bool
	}{
		{"a test exits", `func TestOK(t *testing.T) {}
func TestExits(t *testing.T) { t.Log("hi"); syscall.Exit(0) }
func TestNever(t *testing.T) { t.Fatal("never seen") }`,
			map[string]protocol.TestOutcome{"TestOK": protocol.TestPassed, "TestExits": protocol.TestAborted}, false},
		{"within a line", `func TestExits(t *testing.T) { os.Stdout.WriteString("half"); syscall.Exit(0) }`,
			map[string]protocol.TestOutcome{"TestExits": protocol.TestAborted}, false},
		{"after its subtests", `func TestExits(t *testing.T) { t.Run("sub", func(*testing.T) {}); syscall.Exit(0) }`,
			map[string]protocol.TestOutcome{"sub": protocol.TestPassed, "TestExits": protocol.TestAborted}, false},
		{"beside others", `func TestA(t *testing.T) { t.Parallel(); syscall.Exit(0) }
func TestB(t *testing.T) { t.Parallel(); select {} }`,
			map[string]protocol.TestOutcome{"TestA": protocol.TestAborted, "TestB": protocol.TestAborted}, false},
		{"no m.Run", `func TestMain(*testing.M) { os.Exit(0) }
func TestA(t *testing.T) { t.Fatal("never seen") }`, nil, true},
		{"all of it", `func TestMain(m *testing.M) { os.Exit(m.Run()) }
func TestA(*testing.T) { os.Stdout.WriteString("half") }`, map[string]protocol.TestOutcome{"TestA": protocol.TestPassed}, false},
		{"benchmarks", `func TestA(*testing.T) {}
func BenchmarkGroup(b *testing.B) { b.Run("sub", func(b *testing.B) { for b.Loop() {} }) }
func BenchmarkRate(b *testing.B) { for b.Loop() {}; b.ReportMetric(0, "ns/op"); b.ReportMetric(3, "rows/s") }`,
			map[string]protocol.TestOutcome{"TestA": protocol.TestPassed, "sub": protocol.TestPassed, "BenchmarkRate": protocol.TestPassed}, false},
		{"a benchmark exits", `func BenchmarkA(b *testing.B) { for b.Loop() {} }
func BenchmarkGroup(b *testing.B) { b.Run("sub", func(b *testing.B) { syscall.Exit(0) }) }`,
			map[string]protocol.TestOutcome{"BenchmarkA": protocol.TestPassed, "sub": protocol.TestAborted}, false},
		{"no test at all", `func TestMain(m *testing.M) { os.Exit(m.Run()) }`, nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			for name, text := range map[string]string{"go.mod": "module example.com/x\n\ngo 1.24\n",
				"x_test.go": "package x\n\nimport (\n\t\"os\"\n\t\"syscall\"\n\t\"testing\"\n)\n\nvar _, _ = os.Exit, syscall.Exit\n\n" + c.body + "\n"} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command("go", "test", "-json", "-count=1", "-bench=.", "-benchtime=10x", "./...")
			cmd.Dir, cmd.Env = dir, append(os.Environ(), "GOFLAGS=", "GOWORK=off", "GOPROXY=off")
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("go test fails on its own: %v\n%s", err, out)
			}
			r, err := Parse(strings.NewReader(string(out)), "", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]protocol.TestOutcome{}
			for _, tc := range r.Cases {
				got[tc.Test.Case] = tc.Outcome
				if tc.Outcome == protocol.TestAborted && !strings.Contains(tc.Message, "status 0") {
					t.Errorf("%s says %q", tc.Test.Case, tc.Message)
				}
			}
			if len(got) != len(c.want) {
				t.Errorf("cases %v, want %v\n%s", got, c.want, out)
			}
			for name, o := range c.want {
				if got[name] != o {
					t.Errorf("%s is %q, want %q", name, got[name], o)
				}
			}
			if (len(r.Diagnostics) == 1) != c.warns {
				t.Errorf("diagnostics %+v", r.Diagnostics)
			}
			for _, d := range r.Diagnostics {
				if d.Code != CodeNoTestRan || d.Severity != protocol.SeverityWarning || !strings.HasPrefix(d.Message, "no test of example.com/x ran: its TestMain ended the program") {
					t.Errorf("diagnostic %+v", d)
				}
			}
		})
	}
}
