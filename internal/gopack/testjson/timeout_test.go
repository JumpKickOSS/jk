package testjson

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
)

// test-timeout.jsonl is go test -json -timeout 2s over a package whose RPC round trip waits for an
// answer its server's handler died before giving (as a mock whose expectation no longer matches
// does), beside a test that passed and a parallel one that never started.
func TestTimeoutCutsTheRunningTests(t *testing.T) {
	const pkg = "example.com/wp/addon"
	r := load(t, "test-timeout.jsonl")
	cases := []struct {
		container []string
		name      string
		outcome   protocol.TestOutcome
		cut       bool
		message   string
		location  string
		ranMs     int64
	}{
		{[]string{pkg}, "TestQuick", protocol.TestPassed, false, "", "", 0},
		{[]string{pkg, "TestRPCRoundTrip"}, "log_find", protocol.TestFailed, true,
			"blocked (chan receive) in rpc.(*Client).Call at client.go:321", "/src/wp/addon/rpc_test.go:32", 2000},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := findCase(r, c.container, c.name)
			if got == nil {
				t.Fatalf("no case %v %s in %+v", c.container, c.name, r.Cases)
			}
			if got.Outcome != c.outcome || (got.Cut != nil) != c.cut {
				t.Fatalf("outcome %s cut %v, want %s cut %v", got.Outcome, got.Cut != nil, c.outcome, c.cut)
			}
			if c.message != "" && got.Message != c.message {
				t.Errorf("message %q, want %q", got.Message, c.message)
			}
			if c.location != "" {
				if got.Location == nil || got.Location.File+":"+strconv.Itoa(got.Location.Line) != c.location {
					t.Errorf("location %+v, want %s", got.Location, c.location)
				}
			}
			if c.cut {
				if got.DurationMs != c.ranMs {
					t.Errorf("ran %d ms, want %d", got.DurationMs, c.ranMs)
				}
				if !strings.HasPrefix(got.Stack, "goroutine ") || !strings.Contains(got.Stack, "net/rpc.(*Client).Call") || strings.Contains(got.Stack, "ReadRequestHeader") {
					t.Errorf("stack is not the test's goroutine alone:\n%s", got.Stack)
				}
				if got.Exception != "" {
					t.Errorf("exception %q, want none: a cut is not a panic of the test's", got.Exception)
				}
			}
		})
	}
	if c := findContainer(r, pkg); c == nil || !c.Cut || c.Failed != 1 || c.Tests != 2 {
		t.Errorf("package container %+v, want cut with 1 of 2 not passed", c)
	}
	if c := findContainer(r, pass); c != nil {
		t.Errorf("unexpected container %+v", c)
	}
}

// A stream without a timeout marks nothing cut.
func TestNoTimeoutNoCut(t *testing.T) {
	for _, name := range []string{"test-all.jsonl", "test-bench.jsonl", "test-pass-cached.jsonl"} {
		r := load(t, name)
		for _, c := range r.Cases {
			if c.Cut != nil {
				t.Errorf("%s: %v cut", name, c.Test)
			}
		}
		for _, c := range r.Containers {
			if c.Cut {
				t.Errorf("%s: container %v cut", name, c.Container)
			}
		}
	}
}

func TestParseDumpLeaves(t *testing.T) {
	dump := "panic: test timed out after 1m0s\n\trunning tests:\n\t\tTestA (1m0s)\n\t\tTestA/b (59s)\n\t\tTestC (1m0s)\n\ngoroutine 7 [sleep]:\ntime.Sleep(0x3b9aca00)\n\t/go/src/runtime/time.go:300 +0xf2\nexample.com/p.TestC(0xc0)\n\t/src/p/c_test.go:9 +0x1d\ntesting.tRunner(0xc0, 0x1)\n\t/go/src/testing/testing.go:1690 +0xf4\n"
	running, gs := parseDump(dump)
	if got := leaves(running); strings.Join(got, ",") != "TestA/b,TestC" {
		t.Errorf("leaves %v", got)
	}
	if running["TestA/b"] != 59*time.Second {
		t.Errorf("TestA/b ran %v", running["TestA/b"])
	}
	if len(gs) != 1 || gs[0].state != "sleep" || gs[0].blocked().fn != "time.Sleep" {
		t.Fatalf("goroutines %+v", gs)
	}
	if g := testGoroutine(gs, "TestC", map[*goroutine]bool{}); g != gs[0] {
		t.Errorf("TestC's goroutine not found")
	}
}

func TestShortFunc(t *testing.T) {
	for in, want := range map[string]string{
		"net/rpc.(*Client).Call":             "rpc.(*Client).Call",
		"example.com/wp/addon.TestRPC.func1": "addon.TestRPC.func1",
		"main.main":                          "main.main",
		"example.com/g.F[go.shape.int]":      "g.F[go.shape.int]",
		"github.com/x/y.(*T[a/b.C]).M":       "y.(*T[a/b.C]).M",
	} {
		if got := shortFunc(in); got != want {
			t.Errorf("shortFunc(%q) = %q, want %q", in, got, want)
		}
	}
}

// A parallel test paused for its turn when the binary was stopped did not fail: it was stopped
// with it, aborted, and says so.
func TestPausedTestIsStoppedNotFailed(t *testing.T) {
	in := `{"Action":"start","Package":"p"}
{"Action":"run","Package":"p","Test":"TestWait"}
{"Action":"output","Package":"p","Test":"TestWait","Output":"=== PAUSE TestWait\n"}
{"Action":"run","Package":"p","Test":"TestHang"}
{"Action":"output","Package":"p","Test":"TestHang","Output":"panic: test timed out after 1s\n\trunning tests:\n\t\tTestHang (1s)\n\ngoroutine 6 [select (no cases)]:\np.TestHang(0x1)\n\t/src/p/h_test.go:5 +0x1\ntesting.tRunner(0x1, 0x2)\n\t/go/src/testing/testing.go:1690 +0xf4\n"}
{"Action":"fail","Package":"p","Elapsed":1.0}
`
	r, err := Parse(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if c := findCase(r, []string{"p"}, "TestWait"); c == nil || c.Outcome != protocol.TestAborted || c.Cut != nil || !strings.Contains(c.Message, "stopped") {
		t.Errorf("paused test: %+v", c)
	}
	c := findCase(r, []string{"p"}, "TestHang")
	if c == nil || c.Cut == nil || c.Message != "blocked (select (no cases)) in p.TestHang at h_test.go:5" || c.DurationMs != 1000 {
		t.Errorf("hung test: %+v", c)
	}
}
