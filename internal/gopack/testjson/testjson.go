// Package testjson turns the go command's JSON streams into jk's neutral models: go test -json
// (test2json TestEvents interleaved with BuildEvents) into test cases, containers and
// diagnostics; go build -json BuildEvents and go vet -json reports into diagnostics.
//
// # The neutral test id for Go
//
// A test's container path is its package import path followed by its parent tests, and its case
// is its own name: TestSub/nested/deep is {"container": ["example.com/p", "TestSub", "nested"],
// "case": "deep"}; a subtest whose own name holds a slash (t.Run("a/b")) keeps it whole, as the
// test that ran: {"container": ["example.com/p", "TestSub"], "case": "a/b"}. Joining container[1:]
// and the case with "/" gives back the go test -run name.
// A test with subtests is reported as a container (with counts) and not as a case, unless it
// failed on its own (all of its subtests passed): then it is also a failed case, so the failure is
// never lost. Every package is a container ([path]) with its counts and elapsed time.
//
// Benchmarks are cases (their result line is the output); fuzz seed inputs are the subtests the
// go command makes of them (FuzzX/seed#0). A package that fails to build is a failed container
// with the compiler's diagnostics; a panic is a failed case whose Exception is "panic" and whose
// Stack holds the goroutine dump.
package testjson

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/protocol"
)

// Event is one line of go test -json: a test2json TestEvent or a BuildEvent (told apart by
// Action), whose fields it unions.
type Event struct {
	Time        *time.Time `json:",omitempty"`
	Action      string
	Package     string  `json:",omitempty"`
	Test        string  `json:",omitempty"`
	Elapsed     float64 `json:",omitempty"`
	Output      string  `json:",omitempty"`
	OutputType  string  `json:",omitempty"`
	FailedBuild string  `json:",omitempty"`
	ImportPath  string  `json:",omitempty"` // BuildEvent
	// BoundMs and Running are a CutAction's: the bound the package ran past, and each test still
	// running then with how long it had run (ms).
	BoundMs int64            `json:",omitempty"`
	Running map[string]int64 `json:",omitempty"`
	// FromMember: the file Output starts with is relative to the member's directory (Portable).
	FromMember bool `json:",omitempty"`
}

// CutAction is the event jk's watch of a go test run (jk gotest) writes into the stream when a
// package runs past its bound, before it stops the package's test binary.
const CutAction = "jk-cut"

// CodeNoTestRan is the warning of a package that go test calls ok with no test of it run.
const CodeNoTestRan = "go" + protocol.NoTestRanSuffix

// Result is a stream translated into the neutral model.
type Result struct {
	Cases       []protocol.TestResult
	Containers  []protocol.TestContainerResult
	Diagnostics []protocol.Diagnostic
	// Unparsed holds lines that were not JSON (the go command prints early, serious errors as
	// plain text on the same stream when stderr is merged).
	Unparsed []string
}

type testState struct {
	name     string
	parent   *testState
	children []*testState
	action   string // pass, fail, skip, bench, or "" while running
	elapsed  float64
	output   strings.Builder
	errLines []string // OutputType error / error-continue lines
	logLines []string // other non-frame lines
	order    int
	// cut: still running when its package was stopped as hung (timeout.go); stopped: not
	// finished, and not running then.
	cut     *cutTest
	stopped bool
	paused  bool // a parallel test waiting its turn
	// program: its last line of output is go test's "ok" of its package, so the action after it is
	// the package's.
	program bool
	// early: its program ended with status 0 before it did.
	early bool
}

type pkgState struct {
	path        string
	tests       map[string]*testState   // by name, each its own
	named       map[string][]*testState // by the name the stream has for them, the last to have an event last (masked.go)
	roots       []*testState
	action      string
	elapsed     float64
	output      strings.Builder
	failedBuild string
	cached      bool
	order       int
	cut         bool // stopped as hung
	cutBy       *Event
}

// ranProgram reports whether go test ran a test program of a package that passed: "ok" is its line for
// one. It has a line of another form for a package without tests ("?   \tp\t[no test files]", and with a
// cover profile "\tp\t\tcoverage: 0.0% of statements").
func (p *pkgState) ranProgram() bool {
	return strings.Contains(p.output.String(), "ok  \t"+p.path+"\t")
}

// Locate is the file a test named at line, as it printed it (a path under go test -fullpath, a base
// name without; in a stack a path), spelled as a reader opens it; "" for one that is not the
// project's.
type Locate func(file string, line int) string

// asPrinted is every file as the test printed it.
func asPrinted(file string, _ int) string { return file }

// Parse reads a go test -json stream of the member at directory member ("" for a stream not written
// portable, Dirs). locate finds the files its tests name (nil: as printed); a file it does not find
// is no case's location. tested says, by import path, which packages have tests, as the plan read them:
// one it says has none ran no program to end early (nil, or a package it does not name: not known).
func Parse(r io.Reader, member string, locate Locate, tested map[string]bool) (*Result, error) {
	if locate == nil {
		locate = asPrinted
	}
	pkgs := map[string]*pkgState{}
	var pkgOrder []*pkgState
	build := map[string]*buildState{}
	var buildOrder []string
	res := &Result{}
	n := 0
	pkg := func(path string) *pkgState {
		p := pkgs[path]
		if p == nil {
			p = &pkgState{path: path, tests: map[string]*testState{}, named: map[string][]*testState{}, order: len(pkgOrder)}
			pkgs[path] = p
			pkgOrder = append(pkgOrder, p)
		}
		return p
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 64<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var ev Event
		if line[0] != '{' || json.Unmarshal(line, &ev) != nil {
			res.Unparsed = append(res.Unparsed, string(line))
			continue
		}
		switch ev.Action {
		case "build-output", "build-fail":
			b := build[ev.ImportPath]
			if b == nil {
				b = &buildState{}
				build[ev.ImportPath] = b
				buildOrder = append(buildOrder, ev.ImportPath)
			}
			if ev.Action == "build-fail" {
				b.failed = true
			} else {
				b.output.WriteString(ev.Output)
			}
			continue
		}
		if ev.Package == "" {
			continue
		}
		p := pkg(ev.Package)
		if ev.Action == CutAction {
			// A cut after the package's final event lost the race to it: the package ended
			// on its own.
			if p.action == "" {
				p.cutBy = &ev
			}
			continue
		}
		if ev.Test == "" {
			switch ev.Action {
			case "output":
				p.output.WriteString(ev.Output)
				if strings.Contains(ev.Output, "(cached)") {
					p.cached = true
				}
				// A benchmark's result line may arrive with no Test.
				if m := benchLine().FindStringSubmatch(ev.Output); m != nil {
					if t := p.last(m[1]); t != nil {
						t.output.WriteString(ev.Output)
					}
				}
			case "pass", "fail", "skip":
				p.action = ev.Action
				p.elapsed = ev.Elapsed
				p.failedBuild = ev.FailedBuild
			}
			continue
		}
		t := p.of(&ev)
		if t == nil {
			var parent *testState
			name := ev.Test
			if i := strings.LastIndexByte(ev.Test, '/'); i >= 0 {
				// The nearest test the name extends: a subtest's own name may hold a slash
				// (t.Run("pingcap/errors") under TestExtractStacktrace is
				// TestExtractStacktrace/pingcap/errors), so its parent is the longest prefix
				// that ran, not the name cut at its last slash.
				for ; i >= 0 && parent == nil; i = strings.LastIndexByte(ev.Test[:i], '/') {
					if parent = p.last(ev.Test[:i]); parent != nil {
						name = parent.name + ev.Test[i:]
					}
				}
				if parent == nil {
					// A parent seen only through its child (never happens with go test, but a
					// stream may be cut): make it.
					n++
					cut := ev.Test[:strings.LastIndexByte(ev.Test, '/')]
					parent = p.add(cut, cut, nil, n)
				}
			}
			n++
			t = p.add(ev.Test, name, parent, n)
		}
		switch ev.Action {
		case "output":
			ev.Output = ev.local(member)
			t.output.WriteString(ev.Output)
			// go test's line for the package, read as this test's: the program ended while it ran.
			t.program = strings.Contains(ev.Output, "ok  \t"+ev.Package+"\t")
			switch ev.OutputType {
			case "frame":
			case "error", "error-continue":
				t.errLines = append(t.errLines, ev.Output)
			default:
				t.logLines = append(t.logLines, ev.Output)
			}
		case "pause", "cont":
			t.paused = ev.Action == "pause"
		case "pass", "fail", "skip", "bench":
			t.action = ev.Action
			t.elapsed = ev.Elapsed
		}
	}
	for _, p := range pkgOrder {
		endedEarly(p)
	}
	if err := sc.Err(); err != nil {
		return res, err
	}

	// Build failures: diagnostics, attributed to the package under test.
	failedBuilds := map[string]bool{}
	for _, ip := range buildOrder {
		b := build[ip]
		diags := ParseCompilerOutput(b.output.String())
		if len(diags) == 0 && b.failed {
			msg := strings.TrimSpace(stripHeaders(b.output.String()))
			if msg == "" {
				msg = "build failed"
			}
			diags = []protocol.Diagnostic{{Severity: protocol.SeverityError, Message: msg}}
		}
		base := basePath(ip)
		for i := range diags {
			diags[i].Key = "go:build:" + base
		}
		res.Diagnostics = append(res.Diagnostics, diags...)
		if b.failed {
			failedBuilds[base] = true
		}
	}

	for _, p := range pkgOrder {
		markCut(p)
		c := protocol.TestContainerResult{Container: []string{p.path}, DurationMs: ms(p.elapsed), Cut: p.cut}
		for _, root := range p.roots {
			emit(res, p, root, []string{p.path}, &c, locate)
		}
		if p.action == "fail" && (p.failedBuild != "" || failedBuilds[p.path]) && c.Tests == 0 {
			c.Failed = 1 // the package itself failed: it could not be built
		} else if p.action == "fail" && c.Failed == 0 {
			// Failed without a failing test: a crash in TestMain or init, or a timeout.
			c.Failed = 1
			why := ""
			if said, _ := besideTests(p.output.String()); strings.HasPrefix(said, "fork/exec ") {
				why, _, _ = strings.Cut(": its test program could not be started: "+said, "\n")
			}
			res.Diagnostics = append(res.Diagnostics, protocol.Diagnostic{
				Severity: protocol.SeverityError,
				Message:  "package " + p.path + " failed outside any test" + why,
				Key:      "go:test:" + p.path,
				Test:     &protocol.TestID{Container: []string{p.path}},
				Stack:    trimOutput(p.output.String()),
			})
		} else if said, crashed := besideTests(p.output.String()); p.action == "fail" && said != "" {
			// Beside its failed tests: what TestMain or a goroutine printed, in no case's output.
			d := protocol.Diagnostic{Severity: protocol.SeverityInfo, Message: "package " + p.path + " printed outside its tests",
				Key: "go:test:" + p.path, Test: &protocol.TestID{Container: []string{p.path}}, Stack: trimOutput(said)}
			if crashed {
				d.Severity, d.Message = protocol.SeverityError, "package "+p.path+" failed outside its tests too"
			}
			res.Diagnostics = append(res.Diagnostics, d)
		}
		if has, known := tested[p.path]; p.action == "pass" && len(p.roots) == 0 && (has || !known) && p.ranProgram() && !strings.Contains(p.output.String(), "PASS\n") {
			// testing prints PASS when it has run what there is: this TestMain never called m.Run.
			res.Diagnostics = append(res.Diagnostics, protocol.Diagnostic{Severity: protocol.SeverityWarning, Key: "go:test:" + p.path, Code: CodeNoTestRan,
				Message: "no test of " + p.path + " ran: its TestMain ended the program without a call of m.Run", Test: &protocol.TestID{Container: []string{p.path}}})
		}
		c.FromCache = p.cached
		res.Containers = append(res.Containers, c)
	}
	return res, nil
}

// besideTests is what a failed package printed outside its tests, without go test's own lines about
// it, and whether its program ended otherwise than failed tests end it (exit status 1).
func besideTests(output string) (said string, crashed bool) {
	var b strings.Builder
	for l := range strings.Lines(output) {
		text := strings.TrimRight(l, "\r\n")
		switch {
		case text == "exit status 1", text == "FAIL", strings.HasPrefix(text, "FAIL\t"), strings.HasPrefix(text, "coverage: "),
			strings.HasPrefix(text, "-test.shuffle "), text == "" && b.Len() == 0:
			continue
		case strings.HasPrefix(text, "exit status "), strings.HasPrefix(text, "signal: "):
			crashed = true
		}
		b.WriteString(l)
	}
	return b.String(), crashed
}

type buildState struct {
	output strings.Builder
	failed bool
}

var benchLine = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^(Benchmark\S*?)(?:-\d+)?\s+\d+\s+[\d.]+ \S+/op`) })

func emit(res *Result, p *pkgState, t *testState, container []string, pc *protocol.TestContainerResult, locate Locate) {
	// Its own name: what follows its parent's (which may hold a slash), else its last element.
	leaf := t.name
	if t.parent != nil {
		leaf = strings.TrimPrefix(t.name, t.parent.name+"/")
	} else if i := strings.LastIndexByte(leaf, '/'); i >= 0 {
		leaf = leaf[i+1:]
	}
	outcome := outcomeOf(p, t)
	if len(t.children) > 0 {
		sub := protocol.TestContainerResult{Container: append(append([]string{}, container...), leaf), DurationMs: ms(t.elapsed)}
		for _, ch := range t.children {
			emit(res, p, ch, sub.Container, &sub, locate)
		}
		if (outcome == protocol.TestFailed || outcome == protocol.TestAborted) && sub.Failed == 0 {
			res.Cases = append(res.Cases, caseOf(t, container, leaf, outcome, locate))
			sub.Tests++
			sub.Failed++
		}
		res.Containers = append(res.Containers, sub)
		pc.Tests += sub.Tests
		pc.Failed += sub.Failed
		pc.Skipped += sub.Skipped
		return
	}
	res.Cases = append(res.Cases, caseOf(t, container, leaf, outcome, locate))
	pc.Tests++
	switch outcome {
	case protocol.TestFailed, protocol.TestAborted:
		pc.Failed++
	case protocol.TestSkipped:
		pc.Skipped++
	}
}

// endedEarly gives a package whose program ended with status 0 while a test ran (os.Exit in C code,
// syscall.Exit, a call to exit) its own final event, which go test -json writes as that test's: the
// test, and every other one of the package without a final event, did not end. A benchmark never has
// one: only the one the program ended in, and those around it, did not end.
func endedEarly(p *pkgState) {
	var in *testState
	for _, t := range p.tests {
		if p.action == "" && t.program && t.action == "pass" {
			p.action, p.elapsed = t.action, t.elapsed
			t.action, t.elapsed = "", 0
			in = t
			break
		}
	}
	if p.action != "pass" {
		return
	}
	for ; in != nil; in = in.parent {
		in.early = true
	}
	for _, t := range p.tests {
		switch {
		case t.action != "" || t.early:
		case strings.HasPrefix(t.name, "Benchmark"):
			t.action = "bench"
		default:
			t.early = true
		}
	}
}

func outcomeOf(p *pkgState, t *testState) protocol.TestOutcome {
	switch t.action {
	case "pass", "bench":
		return protocol.TestPassed
	case "fail":
		return protocol.TestFailed
	case "skip":
		return protocol.TestSkipped
	}
	// No final event. A benchmark that printed its result line passed (go test emits no "pass"
	// for one that did not log); anything else was cut short by the binary dying.
	if strings.HasPrefix(t.name, "Benchmark") && benchLine().MatchString(lastLines(t.output.String())) {
		return protocol.TestPassed
	}
	if t.stopped {
		return protocol.TestAborted
	}
	if p.action == "fail" {
		return protocol.TestFailed
	}
	return protocol.TestAborted
}

func lastLines(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if benchLine().MatchString(lines[i]) {
			return lines[i]
		}
	}
	return ""
}

// fileLine matches the "    file_test.go:12: message" lines testing.T prints, the file a path under
// -fullpath: an absolute one may hold anything, a drive, a space.
var fileLine = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^\s+((?:[A-Za-z]:)?[\\/].*?\.go|[^\s:]+\.go):(\d+): ?(.*)$`)
})

// raceLine is what the testing package reports, at a line of its own, of a test the race detector
// failed.
const raceLine = "race detected during execution of test"

// caseOf is t's result; in finds a file a test of its package named.
func caseOf(t *testState, container []string, leaf string, outcome protocol.TestOutcome, in Locate) protocol.TestResult {
	r := protocol.TestResult{
		Test:       protocol.TestID{Container: append([]string{}, container...), Case: leaf},
		Outcome:    outcome,
		DurationMs: ms(t.elapsed),
		Output:     trimOutput(t.output.String()),
	}
	switch outcome {
	case protocol.TestFailed, protocol.TestAborted:
		out := t.output.String()
		if i := strings.Index(out, "\npanic: "); i >= 0 || strings.HasPrefix(out, "panic: ") {
			if i < 0 {
				i = 0
			} else {
				i++
			}
			stack := out[i:]
			first, _, _ := strings.Cut(stack, "\n")
			r.Exception = "panic"
			r.Message = strings.TrimPrefix(first, "panic: ")
			r.Stack = strings.TrimRight(stack, "\n")
			r.Location = panicLocation(stack, in)
		}
		if r.Message == "" {
			lines := t.errLines
			if len(lines) == 0 {
				lines = t.logLines
			}
			r.Message, r.Location = messageOf(lines, in)
		}
		if r.Message == "" && len(t.children) > 0 {
			r.Message = "a subtest failed"
		}
		if t.cut != nil {
			t.cut.apply(&r, in)
		} else if t.stopped && r.Message == "" {
			r.Message = "not finished: stopped when a test of its package hung"
		} else if outcome == protocol.TestAborted && t.early {
			r.Message, r.Location = "the test program ended with status 0 before this test did: something it ran exits the process", nil
		}
	case protocol.TestSkipped:
		r.Message, r.Location = messageOf(t.logLines, in)
	}
	return r
}

// messageOf joins the lines of the first reported error ("    f_test.go:12: msg" and its
// indented continuation lines) and returns its location. A file in does not find stays in the
// message by its base name.
func messageOf(lines []string, in Locate) (string, *protocol.Location) {
	var msg []string
	var loc *protocol.Location
	begun := false
	for _, l := range lines {
		l = strings.TrimRight(l, "\n")
		if m := fileLine().FindStringSubmatch(l); m != nil {
			if begun {
				break // the next message
			}
			begun = true
			line, _ := strconv.Atoi(m[2])
			if m[3] == raceLine {
				msg = append(msg, m[3])
			} else if file := in(m[1], line); file != "" {
				loc = &protocol.Location{File: file, Line: line}
				msg = append(msg, m[3])
			} else {
				// Its base name reads well; the output has the path.
				msg = append(msg, path.Base(strings.ReplaceAll(m[1], `\`, "/"))+":"+m[2]+": "+m[3])
			}
			continue
		}
		if begun {
			msg = append(msg, strings.TrimSpace(l))
		}
	}
	return strings.TrimSpace(strings.Join(msg, "\n")), loc
}

// panicLocation is the first frame of a panic's stack whose file in finds, outside testing and
// runtime: the "\t/abs/path/file.go:9 +0x28" line under its function.
var stackFile = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^\t(.+\.go):(\d+)(?: \+0x[0-9a-f]+)?$`) })

func panicLocation(stack string, in Locate) *protocol.Location {
	lines := strings.Split(stack, "\n")
	for i := 1; i < len(lines); i++ {
		m := stackFile().FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		fn := lines[i-1]
		if strings.HasPrefix(fn, "testing.") || strings.HasPrefix(fn, "runtime.") || strings.HasPrefix(fn, "panic(") || strings.HasPrefix(fn, "created by ") {
			continue
		}
		line, _ := strconv.Atoi(m[2])
		if file := in(m[1], line); file != "" {
			return &protocol.Location{File: file, Line: line}
		}
	}
	return nil
}

func trimOutput(s string) string {
	const max = 64 << 10
	if len(s) > max {
		s = s[:max/2] + "\n…\n" + s[len(s)-max/2:]
	}
	return strings.TrimRight(s, "\n")
}

func ms(sec float64) int64 { return int64(sec*1000 + 0.5) }

func basePath(importPath string) string {
	p, _, _ := strings.Cut(importPath, " ")
	return strings.TrimSuffix(p, ".test")
}

func stripHeaders(s string) string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if strings.HasPrefix(l, "# ") {
			continue
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

// ---- compiler and vet diagnostics ----

// diagLine matches "file.go:12:5: message" and "file.go:12: message", optionally with a "vet: "
// prefix.
var diagLine = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^(?:vet: )?((?:[A-Za-z]:)?[^:\s][^:]*\.(?:go|s|c|h|cc|cpp|cxx|m|f|syso|mod|work)):(\d+)(?::(\d+))?: (.*)$`)
})

// ParseCompilerOutput reads the go command's build output ("# pkg" headers, then
// "file:line:col: message" lines, indented continuation lines) into diagnostics: errors, but for what
// a C compiler, whose lines name their kind, calls a warning. Its notes belong to what they follow.
func ParseCompilerOutput(text string) []protocol.Diagnostic {
	var out []protocol.Diagnostic
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimRight(l, "\r")
		if l == "" || strings.HasPrefix(l, "# ") {
			continue
		}
		if m := diagLine().FindStringSubmatch(l); m != nil {
			line, _ := strconv.Atoi(m[2])
			col, _ := strconv.Atoi(m[3])
			severity, message := protocol.SeverityError, m[4]
			if note, ok := strings.CutPrefix(message, "note: "); ok && len(out) > 0 {
				out[len(out)-1].Message += "\n" + note
				continue
			}
			for _, kind := range []string{"fatal error: ", "error: "} {
				message = strings.TrimPrefix(message, kind)
			}
			if w, ok := strings.CutPrefix(message, "warning: "); ok {
				severity, message = protocol.SeverityWarning, w
			}
			out = append(out, protocol.Diagnostic{
				Severity: severity,
				Message:  message,
				Location: &protocol.Location{File: m[1], Line: line, Col: col},
			})
			continue
		}
		if (strings.HasPrefix(l, "\t") || strings.HasPrefix(l, "  ")) && len(out) > 0 {
			out[len(out)-1].Message += "\n" + strings.TrimSpace(l)
		}
	}
	return out
}

// ParseBuildJSON reads go build -json (BuildEvents; non-JSON lines are build output too) into
// diagnostics keyed "go:build:<import path>".
func ParseBuildJSON(r io.Reader) ([]protocol.Diagnostic, error) {
	res, err := Parse(r, "", nil, nil)
	if err != nil {
		return nil, err
	}
	diags := res.Diagnostics
	if len(res.Unparsed) > 0 {
		diags = append(diags, ParseCompilerOutput(strings.Join(res.Unparsed, "\n"))...)
	}
	return diags, nil
}

// vetFinding is one analyzer finding in go vet -json output.
type vetFinding struct {
	Posn    string `json:"posn"`
	End     string `json:"end"`
	Message string `json:"message"`
	Error   string `json:"error"`
}

// ParseVetJSON reads go vet -json: a sequence of JSON objects {"<package>": {"<analyzer>":
// [findings]}} (and {} for a clean package), with "# pkg" headers and plain-text type errors
// interleaved when stderr is merged. Findings are warnings with Code = the analyzer; type errors
// are errors.
func ParseVetJSON(data []byte) []protocol.Diagnostic {
	var out []protocol.Diagnostic
	var text strings.Builder
	rest := data
	for len(rest) > 0 {
		i := bytes.IndexByte(rest, '{')
		if i < 0 {
			text.Write(rest)
			break
		}
		text.Write(rest[:i])
		dec := json.NewDecoder(bytes.NewReader(rest[i:]))
		var obj map[string]map[string]json.RawMessage
		if err := dec.Decode(&obj); err != nil {
			// Not an object after all: keep the byte as text and move on.
			text.WriteByte(rest[i])
			rest = rest[i+1:]
			continue
		}
		rest = rest[i+int(dec.InputOffset()):]
		pkgs := make([]string, 0, len(obj))
		for p := range obj {
			pkgs = append(pkgs, p)
		}
		sort.Strings(pkgs)
		for _, p := range pkgs {
			analyzers := make([]string, 0, len(obj[p]))
			for a := range obj[p] {
				analyzers = append(analyzers, a)
			}
			sort.Strings(analyzers)
			for _, a := range analyzers {
				var findings []vetFinding
				if err := json.Unmarshal(obj[p][a], &findings); err != nil {
					var one vetFinding
					if json.Unmarshal(obj[p][a], &one) == nil && one.Error != "" {
						out = append(out, protocol.Diagnostic{Severity: protocol.SeverityError, Message: one.Error, Code: a, Key: "go:vet:" + p})
					}
					continue
				}
				for _, f := range findings {
					d := protocol.Diagnostic{Severity: protocol.SeverityWarning, Message: f.Message, Code: a, Key: "go:vet:" + p}
					d.Location = parsePosn(f.Posn, f.End)
					out = append(out, d)
				}
			}
		}
	}
	for _, d := range ParseCompilerOutput(text.String()) {
		out = append(out, d)
	}
	return out
}

// parsePosn reads "file:line:col" (the file may hold a drive letter's colon).
func parsePosn(posn, end string) *protocol.Location {
	file, line, col, ok := splitPosn(posn)
	if !ok {
		return nil
	}
	loc := &protocol.Location{File: file, Line: line, Col: col}
	if ef, el, ec, ok := splitPosn(end); ok && ef == file && (el > line || el == line && ec >= col) {
		loc.EndLine, loc.EndCol = el, ec
	}
	return loc
}

func splitPosn(s string) (string, int, int, bool) {
	i := strings.LastIndexByte(s, ':')
	if i < 0 {
		return "", 0, 0, false
	}
	a, err := strconv.Atoi(s[i+1:])
	if err != nil {
		return "", 0, 0, false
	}
	j := strings.LastIndexByte(s[:i], ':')
	if j < 0 {
		return s[:i], a, 0, true
	}
	b, err := strconv.Atoi(s[j+1 : i])
	if err != nil {
		return s[:i], a, 0, true
	}
	return s[:j], b, a, true
}
