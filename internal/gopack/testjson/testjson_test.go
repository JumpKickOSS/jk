package testjson

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
	"jumpkick.build/jk/protocol/validate"
)

func load(t *testing.T, name string) *Result {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r, err := Parse(f, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func findCase(r *Result, container []string, name string) *protocol.TestResult {
	for i := range r.Cases {
		c := &r.Cases[i]
		if c.Test.Case == name && strings.Join(c.Test.Container, "|") == strings.Join(container, "|") {
			return c
		}
	}
	return nil
}

func findContainer(r *Result, container ...string) *protocol.TestContainerResult {
	for i := range r.Containers {
		if strings.Join(r.Containers[i].Container, "|") == strings.Join(container, "|") {
			return &r.Containers[i]
		}
	}
	return nil
}

const (
	pass   = "example.com/fx/pass"
	panics = "example.com/fx/panics"
	bench  = "example.com/fx/benchok"
)

func TestCases(t *testing.T) {
	all := load(t, "test-all.jsonl")
	benchRun := load(t, "test-bench.jsonl")
	cached := load(t, "test-pass-cached.jsonl")
	tests := []struct {
		name      string
		r         *Result
		container []string
		cas       string
		outcome   protocol.TestOutcome
		message   string // substring; "" checks nothing
		file      string
		line      int
		exception string
	}{
		{"plain pass", all, []string{pass}, "TestAdd", protocol.TestPassed, "", "", 0, ""},
		{"subtest pass", all, []string{pass, "TestSub"}, "ok", protocol.TestPassed, "", "", 0, ""},
		{"subtest failure with file:line", all, []string{pass, "TestSub"}, "bad", protocol.TestFailed, "want 4, got 5", "pass_test.go", 17, ""},
		{"nested subtest", all, []string{pass, "TestSub", "nested"}, "deep", protocol.TestPassed, "", "", 0, ""},
		{"parallel pass", all, []string{pass}, "TestParallelA", protocol.TestPassed, "", "", 0, ""},
		{"parallel failure", all, []string{pass}, "TestParallelB", protocol.TestFailed, "parallel failure", "pass_test.go", 33, ""},
		{"skipped with reason", all, []string{pass}, "TestSkipped", protocol.TestSkipped, "not today", "pass_test.go", 37, ""},
		{"fuzz seed", all, []string{pass, "FuzzAdd"}, "seed#1", protocol.TestPassed, "", "", 0, ""},
		{"example", all, []string{pass}, "ExampleAdd", protocol.TestPassed, "", "", 0, ""},
		{"panic", all, []string{panics}, "TestBoom", protocol.TestFailed, "assignment to entry in nil map", "$MOD/panics/panics_test.go", 9, "panic"},
		{"test beside a panic", all, []string{panics}, "TestFine", protocol.TestPassed, "", "", 0, ""},
		{"benchmark", benchRun, []string{bench}, "BenchmarkMul", protocol.TestPassed, "", "", 0, ""},
		{"failing benchmark", benchRun, []string{bench}, "BenchmarkMulFail", protocol.TestFailed, "benchmark broke", "benchok_test.go", 19, ""},
		{"cached replay", cached, []string{bench}, "TestMul", protocol.TestPassed, "", "", 0, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := findCase(tt.r, tt.container, tt.cas)
			if c == nil {
				t.Fatalf("no case %v %q among %d", tt.container, tt.cas, len(tt.r.Cases))
			}
			if c.Outcome != tt.outcome {
				t.Errorf("outcome %s, want %s", c.Outcome, tt.outcome)
			}
			if !strings.Contains(c.Message, tt.message) {
				t.Errorf("message %q, want it to contain %q", c.Message, tt.message)
			}
			if tt.file != "" {
				if c.Location == nil || c.Location.File != tt.file || c.Location.Line != tt.line {
					t.Errorf("location %+v, want %s:%d", c.Location, tt.file, tt.line)
				}
			}
			if c.Exception != tt.exception {
				t.Errorf("exception %q, want %q", c.Exception, tt.exception)
			}
		})
	}
	// Containers with subtests are not cases themselves when they failed only through a child.
	if c := findCase(all, []string{pass}, "TestSub"); c != nil {
		t.Errorf("TestSub reported as a case: %+v", c)
	}
	if c := findCase(benchRun, []string{bench}, "BenchmarkMul"); !strings.Contains(c.Output, "ns/op") {
		t.Errorf("benchmark output lacks its result line: %q", c.Output)
	}
	if c := findCase(all, []string{panics}, "TestBoom"); !strings.Contains(c.Stack, "goroutine") {
		t.Errorf("panic stack %q", c.Stack)
	}
}

func TestContainers(t *testing.T) {
	all := load(t, "test-all.jsonl")
	cached := load(t, "test-pass-cached.jsonl")
	tests := []struct {
		name                   string
		r                      *Result
		container              []string
		tests, failed, skipped int
		fromCache              bool
	}{
		// TestAdd, TestSub{ok,bad,nested{deep}}, ParallelA, ParallelB, Skipped, FuzzAdd{2 seeds}, ExampleAdd
		{"package counts", all, []string{pass}, 10, 2, 1, false},
		{"subtest container", all, []string{pass, "TestSub"}, 3, 1, 0, false},
		{"nested container", all, []string{pass, "TestSub", "nested"}, 1, 0, 0, false},
		{"fuzz container", all, []string{pass, "FuzzAdd"}, 2, 0, 0, false},
		{"panicking package", all, []string{panics}, 2, 1, 0, false},
		{"package with no tests", all, []string{"example.com/fx/notests"}, 0, 0, 0, false},
		{"package that fails to compile", all, []string{"example.com/fx/broken"}, 0, 1, 0, false},
		{"test file that fails to compile", all, []string{"example.com/fx/brokentest"}, 0, 1, 0, false},
		{"vet failure in go test", all, []string{"example.com/fx/vetbad"}, 0, 1, 0, false},
		{"cached package", cached, []string{bench}, 2, 0, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := findContainer(tt.r, tt.container...)
			if c == nil {
				t.Fatalf("no container %v", tt.container)
			}
			if c.Tests != tt.tests || c.Failed != tt.failed || c.Skipped != tt.skipped || c.FromCache != tt.fromCache {
				t.Errorf("got tests=%d failed=%d skipped=%d fromCache=%v, want %d %d %d %v", c.Tests, c.Failed, c.Skipped, c.FromCache, tt.tests, tt.failed, tt.skipped, tt.fromCache)
			}
		})
	}
	if c := findContainer(all, pass); c.DurationMs <= 0 {
		t.Errorf("package duration %d", c.DurationMs)
	}
}

func TestBuildDiagnosticsInTestStream(t *testing.T) {
	all := load(t, "test-all.jsonl")
	tests := []struct {
		key, file, msg string
		line, col      int
	}{
		{"go:build:example.com/fx/broken", "broken/broken.go", "undefined: undefinedThing", 4, 9},
		{"go:build:example.com/fx/brokentest", "brokentest/ok_test.go", "cannot use OK()", 6, 17},
		{"go:build:example.com/fx/vetbad", "vetbad/vetbad.go", "fmt.Printf format %d", 6, 14},
	}
	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			for _, d := range all.Diagnostics {
				if d.Key == tt.key && d.Location != nil && d.Location.File == tt.file {
					if d.Location.Line != tt.line || d.Location.Col != tt.col || !strings.Contains(d.Message, tt.msg) || d.Severity != protocol.SeverityError {
						t.Errorf("got %+v at %+v", d, d.Location)
					}
					return
				}
			}
			t.Errorf("no diagnostic %s in %+v", tt.key, all.Diagnostics)
		})
	}
}

func TestParseBuildJSON(t *testing.T) {
	f, err := os.Open("testdata/build.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	diags, err := ParseBuildJSON(f)
	if err != nil {
		t.Fatal(err)
	}
	if len(diags) != 1 {
		t.Fatalf("diagnostics %+v", diags)
	}
	d := diags[0]
	if d.Key != "go:build:example.com/fx/broken" || d.Location.File != "broken/broken.go" || d.Location.Line != 4 || d.Location.Col != 9 {
		t.Errorf("got %+v %+v", d, d.Location)
	}
}

// What a package prints outside its tests is told beside a failed test too: to whoever reads
// everything when the program ended as failed tests end it, as an error when it ended otherwise.
func TestOutputBesideAFailedTest(t *testing.T) {
	const failed = `{"Action":"fail","Package":"p","Test":"TestA","Elapsed":0}` + "\n"
	line := func(s string) string {
		b, _ := json.Marshal(map[string]string{"Action": "output", "Package": "p", "Output": s + "\n"})
		return string(b) + "\n"
	}
	for _, tt := range []struct {
		name     string
		lines    []string
		severity protocol.Severity
		stack    string
	}{
		{"go test's own lines", []string{"FAIL", "coverage: 3.0% of statements", "exit status 1", "FAIL\tp\t0.01s"}, "", ""},
		{"TestMain printed", []string{"FAIL", "the database did not stop", "exit status 1", "FAIL\tp\t0.01s"}, protocol.SeverityInfo, "the database did not stop"},
		{"TestMain ended it", []string{"FAIL", "the database did not stop", "exit status 3", "FAIL\tp\t0.01s"}, protocol.SeverityError, "the database did not stop\nexit status 3"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stream := failed
			for _, l := range tt.lines {
				stream += line(l)
			}
			res, err := Parse(strings.NewReader(stream+`{"Action":"fail","Package":"p","Elapsed":0.01}`), "", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tt.severity == "" {
				if len(res.Diagnostics) != 0 {
					t.Fatalf("diagnostics %+v", res.Diagnostics)
				}
				return
			}
			if len(res.Diagnostics) != 1 || res.Diagnostics[0].Severity != tt.severity || res.Diagnostics[0].Stack != tt.stack {
				t.Fatalf("diagnostics %+v, want one %s with %q", res.Diagnostics, tt.severity, tt.stack)
			}
			if res.Containers[0].Failed != 1 {
				t.Errorf("failed %d, want the one test", res.Containers[0].Failed)
			}
		})
	}
}

func TestParseVetJSON(t *testing.T) {
	data, err := os.ReadFile("testdata/vet.txt")
	if err != nil {
		t.Fatal(err)
	}
	diags := ParseVetJSON(data)
	var finding, typeErrs int
	for _, d := range diags {
		switch {
		case d.Code == "printf":
			finding++
			if d.Severity != protocol.SeverityWarning || d.Location == nil || d.Location.File != "$MOD/vetbad/vetbad.go" ||
				d.Location.Line != 6 || d.Location.Col != 14 || d.Location.EndCol != 16 || d.Key != "go:vet:example.com/fx/vetbad" {
				t.Errorf("printf finding %+v %+v", d, d.Location)
			}
		case d.Severity == protocol.SeverityError:
			typeErrs++
		}
	}
	if finding != 1 || typeErrs != 2 {
		t.Errorf("findings=%d type errors=%d in %+v", finding, typeErrs, diags)
	}
}

func TestParseCompilerOutput(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want []protocol.Diagnostic
	}{
		{"line and column", "# p\na/b.go:3:7: boom\n", []protocol.Diagnostic{{Severity: protocol.SeverityError, Message: "boom", Location: &protocol.Location{File: "a/b.go", Line: 3, Col: 7}}}},
		{"line only", "x.go:12: nope", []protocol.Diagnostic{{Severity: protocol.SeverityError, Message: "nope", Location: &protocol.Location{File: "x.go", Line: 12}}}},
		{"continuation", "x.go:1:2: cannot use\n\thave int\n\twant string\n", []protocol.Diagnostic{{Severity: protocol.SeverityError, Message: "cannot use\nhave int\nwant string", Location: &protocol.Location{File: "x.go", Line: 1, Col: 2}}}},
		{"windows drive", `C:\w\x.go:4:1: bad`, []protocol.Diagnostic{{Severity: protocol.SeverityError, Message: "bad", Location: &protocol.Location{File: `C:\w\x.go`, Line: 4, Col: 1}}}},
		{"vet prefix", "vet: a.go:1:1: undefined: x", []protocol.Diagnostic{{Severity: protocol.SeverityError, Message: "undefined: x", Location: &protocol.Location{File: "a.go", Line: 1, Col: 1}}}},
		{"a C compiler", "# p\n./a.go: In function 'f':\n./a.go:4:40: warning: discards 'const'\n    4 | return s;\n      |        ^\nb.c:5:8: error: 'n' undeclared\nb.c:5:8: note: reported once\nb.c:1:1: fatal error: x.h: No such file\n", []protocol.Diagnostic{
			{Severity: protocol.SeverityWarning, Message: "discards 'const'\n4 | return s;\n|        ^", Location: &protocol.Location{File: "./a.go", Line: 4, Col: 40}},
			{Severity: protocol.SeverityError, Message: "'n' undeclared\nreported once", Location: &protocol.Location{File: "b.c", Line: 5, Col: 8}},
			{Severity: protocol.SeverityError, Message: "x.h: No such file", Location: &protocol.Location{File: "b.c", Line: 1, Col: 1}}}},
		{"noise", "go: downloading x\n", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ParseCompilerOutput(tt.in)
			if len(got) != len(tt.want) {
				t.Fatalf("got %+v", got)
			}
			for i := range got {
				if got[i].Severity != tt.want[i].Severity || got[i].Message != tt.want[i].Message || *got[i].Location != *tt.want[i].Location {
					t.Errorf("got %+v %+v, want %+v %+v", got[i], got[i].Location, tt.want[i], tt.want[i].Location)
				}
			}
		})
	}
}

func TestEveryResultValidates(t *testing.T) {
	v, err := validate.New()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"test-all.jsonl", "test-bench.jsonl", "test-pass-cached.jsonl"} {
		r := load(t, name)
		res := protocol.CollectResult{Cases: r.Cases, Containers: r.Containers, Diagnostics: r.Diagnostics}
		if err := v.Validate("pack-test.schema.json#/$defs/CollectResult", res); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestTruncatedStream(t *testing.T) {
	// The binary died mid-test: the running test has no final event and the package failed.
	in := `{"Action":"start","Package":"p"}
{"Action":"run","Package":"p","Test":"TestHang"}
{"Action":"output","Package":"p","Test":"TestHang","Output":"=== RUN   TestHang\n","OutputType":"frame"}
{"Action":"output","Package":"p","Output":"panic: test timed out after 1s\n"}
{"Action":"fail","Package":"p","Elapsed":1.0}
not json at all
`
	r, err := Parse(strings.NewReader(in), "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	c := findCase(r, []string{"p"}, "TestHang")
	if c == nil || c.Outcome != protocol.TestFailed {
		t.Fatalf("case %+v", c)
	}
	if len(r.Unparsed) != 1 {
		t.Errorf("unparsed %q", r.Unparsed)
	}
	if pc := findContainer(r, "p"); pc.Failed != 1 || pc.DurationMs != 1000 {
		t.Errorf("container %+v", pc)
	}
}

// TestSlashInASubtestName is sentry-go's stream: t.Run("pingcap/errors") under
// TestExtractStacktrace, in a package another test fails. The subtest is a case of the test that
// ran it, named whole; no "pingcap" test is made up, and none is a failed case.
func TestSlashInASubtestName(t *testing.T) {
	in := `{"Action":"start","Package":"p"}
{"Action":"run","Package":"p","Test":"TestExtractStacktrace"}
{"Action":"run","Package":"p","Test":"TestExtractStacktrace/pingcap/errors"}
{"Action":"run","Package":"p","Test":"TestExtractStacktrace/go-errors/errors"}
{"Action":"pass","Package":"p","Test":"TestExtractStacktrace/pingcap/errors","Elapsed":0}
{"Action":"pass","Package":"p","Test":"TestExtractStacktrace/go-errors/errors","Elapsed":0}
{"Action":"pass","Package":"p","Test":"TestExtractStacktrace","Elapsed":0.01}
{"Action":"run","Package":"p","Test":"TestKeepAlive"}
{"Action":"output","Package":"p","Test":"TestKeepAlive","Output":"    transport_test.go:9: unexpected TCP connection reuse\n","OutputType":"error"}
{"Action":"fail","Package":"p","Test":"TestKeepAlive","Elapsed":0.2}
{"Action":"fail","Package":"p","Elapsed":1.0}
`
	r, err := Parse(strings.NewReader(in), "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"pingcap/errors", "go-errors/errors"} {
		if c := findCase(r, []string{"p", "TestExtractStacktrace"}, name); c == nil || c.Outcome != protocol.TestPassed {
			t.Errorf("case %s: %+v", name, c)
		}
	}
	var failed []string
	for _, c := range r.Cases {
		if c.Outcome == protocol.TestFailed {
			failed = append(failed, strings.Join(append(c.Test.Container, c.Test.Case), "/"))
		}
	}
	if strings.Join(failed, ",") != "p/TestKeepAlive" {
		t.Errorf("failed cases %v, want only p/TestKeepAlive", failed)
	}
	if c := findContainer(r, "p", "pingcap"); c != nil {
		t.Errorf("a made-up container %+v", c)
	}
	if pc := findContainer(r, "p"); pc.Tests != 3 || pc.Failed != 1 {
		t.Errorf("package container %+v", pc)
	}
}

// A test program this machine cannot start (GOARCH of another) fails its package with the reason.
func TestATestProgramThatCannotStart(t *testing.T) {
	stream := `{"Action":"start","Package":"p"}
{"Action":"output","Package":"p","Output":"fork/exec /t/p.test: exec format error\n"}
{"Action":"output","Package":"p","Output":"FAIL\tp\t0.000s\n","OutputType":"frame"}
{"Action":"fail","Package":"p","Elapsed":0}
`
	res, err := Parse(strings.NewReader(stream), "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := "package p failed outside any test: its test program could not be started: fork/exec /t/p.test: exec format error"; len(res.Diagnostics) != 1 || res.Diagnostics[0].Message != want {
		t.Errorf("diagnostics %+v, want %q", res.Diagnostics, want)
	}
}
