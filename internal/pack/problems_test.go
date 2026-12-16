package pack

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// TestExecProblems: an exec's problem patterns turn its output lines into located diagnostics, as
// the tool locates them; a line still reaches the output, a repeated problem (a tool's summary)
// makes one diagnostic, and the first error is the step's failure reason.
func TestExecProblems(t *testing.T) {
	dir := t.TempDir()
	patterns := []protocol.ProblemPattern{
		{Regexp: `^\[ERROR\] (?P<file>\S.*?\.java):\[(?P<line>\d+),(?P<col>\d+)\] (?P<message>.+)$`, Code: "x:compile"},
		{Regexp: `^warning: (?P<message>.+)$`, Severity: protocol.SeverityWarning},
	}
	abs := filepath.Join(dir, "src", "A.java")
	// As a tool may print it: forward slashes, and a file URI's path (/C:/… on Windows).
	slashed, uriPath := filepath.ToSlash(abs), filepath.ToSlash(abs)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	cases := []struct {
		name  string
		lines []string
		want  []protocol.Diagnostic
		why   string
	}{
		{"an absolute file", []string{"[ERROR] " + abs + ":[3,9] cannot find symbol"},
			[]protocol.Diagnostic{{Severity: protocol.SeverityError, Code: "x:compile", Message: "cannot find symbol", Location: &protocol.Location{File: abs, Line: 3, Col: 9}}},
			"cannot find symbol"},
		{"a forward-slashed file is the platform's", []string{"[ERROR] " + slashed + ":[3,9] cannot find symbol"},
			[]protocol.Diagnostic{{Severity: protocol.SeverityError, Code: "x:compile", Message: "cannot find symbol", Location: &protocol.Location{File: abs, Line: 3, Col: 9}}},
			"cannot find symbol"},
		{"a file URI's path is the platform's", []string{"[ERROR] " + uriPath + ":[3,9] cannot find symbol"},
			[]protocol.Diagnostic{{Severity: protocol.SeverityError, Code: "x:compile", Message: "cannot find symbol", Location: &protocol.Location{File: abs, Line: 3, Col: 9}}},
			"cannot find symbol"},
		{"a relative file is the exec's directory's", []string{"[ERROR] src/A.java:[1,2] oops"},
			[]protocol.Diagnostic{{Severity: protocol.SeverityError, Code: "x:compile", Message: "oops", Location: &protocol.Location{File: abs, Line: 1, Col: 2}}},
			"oops"},
		{"a repeated problem is one diagnostic", []string{"[ERROR] src/A.java:[1,2] oops", "[INFO] BUILD FAILURE", "[ERROR] src/A.java:[1,2] oops"},
			[]protocol.Diagnostic{{Severity: protocol.SeverityError, Code: "x:compile", Message: "oops", Location: &protocol.Location{File: abs, Line: 1, Col: 2}}},
			"oops"},
		{"no file, a severity of its own", []string{"warning: deprecated flag"},
			[]protocol.Diagnostic{{Severity: protocol.SeverityWarning, Message: "deprecated flag"}},
			"last output: warning: deprecated flag"},
		{"no match is output alone", []string{"[INFO] Building core"}, nil, "last output: [INFO] Building core"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got []protocol.Diagnostic
			outputs := 0
			ev := &stepEvents{ref: protocol.StepRef{Member: ".", Step: "x"}, problems: compileProblems(patterns), problemDir: dir,
				sink: EventSinkFunc(func(e protocol.JobEvent) {
					switch e := e.(type) {
					case *protocol.DiagnosticEvent:
						got = append(got, e.Diagnostic)
					case *protocol.Output:
						outputs++
					}
				})}
			for _, l := range c.lines {
				ev.output("stdout", l)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("diagnostics %+v, want %+v", got, c.want)
			}
			if outputs != len(c.lines) {
				t.Errorf("%d output lines, want %d", outputs, len(c.lines))
			}
			if w := ev.why(); w != c.why {
				t.Errorf("why %q, want %q", w, c.why)
			}
		})
	}
}
