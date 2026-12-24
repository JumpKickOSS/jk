// Package junit reads JUnit XML test reports, the format most test runners write whatever their
// language (Surefire, Gradle, Vitest, node --test), into the pack contract's test results: one
// container per suite, one case per testcase. The packs that collect such reports share it.
package junit

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"

	"jumpkick.build/jk/protocol"
)

// Suite is one <testsuite>: its cases and the suites nested in it (node --test nests describe
// blocks).
type Suite struct {
	Name   string  `xml:"name,attr"`
	Time   string  `xml:"time,attr"`
	Cases  []Case  `xml:"testcase"`
	Suites []Suite `xml:"testsuite"`
}

// Case is one <testcase>.
type Case struct {
	Name      string    `xml:"name,attr"`
	Classname string    `xml:"classname,attr"`
	File      string    `xml:"file,attr"`
	Time      string    `xml:"time,attr"`
	Failure   *Problem  `xml:"failure"`
	Error     *Problem  `xml:"error"`
	Skipped   *struct{} `xml:"skipped"`
	SystemOut string    `xml:"system-out"`
	// Flaky are the failed attempts of a test that passed when run again (Surefire's
	// rerunFailingTestsCount writes them).
	Flaky []Problem `xml:"flakyFailure"`
}

// Problem is a failure or an error: its message, the exception's type and the stack.
type Problem struct {
	Message string `xml:"message,attr"`
	Type    string `xml:"type,attr"`
	Body    string `xml:",chardata"`
}

// Parse reads one report: a <testsuites> document or a lone <testsuite>. Cases straight under
// <testsuites> are grouped into a suite per file attribute, named by it.
func Parse(b []byte) ([]Suite, error) {
	d := xml.NewDecoder(bytes.NewReader(b))
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return nil, fmt.Errorf("no <testsuite> or <testsuites> element")
		}
		if err != nil {
			return nil, err
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch start.Name.Local {
		case "testsuite":
			var s Suite
			if err := d.DecodeElement(&s, &start); err != nil {
				return nil, err
			}
			return []Suite{s}, nil
		case "testsuites":
			var doc struct {
				Cases  []Case  `xml:"testcase"`
				Suites []Suite `xml:"testsuite"`
			}
			if err := d.DecodeElement(&doc, &start); err != nil {
				return nil, err
			}
			// Cases straight under <testsuites> (node --test's tests outside any describe) make
			// one suite per file they name, in the order the files first appear.
			var top []Suite
			at := map[string]int{}
			for _, c := range doc.Cases {
				i, ok := at[c.File]
				if !ok {
					i = len(top)
					at[c.File] = i
					top = append(top, Suite{Name: c.File})
				}
				top[i].Cases = append(top[i].Cases, c)
			}
			return append(top, doc.Suites...), nil
		default:
			return nil, fmt.Errorf("root element <%s> is not <testsuite> or <testsuites>", start.Name.Local)
		}
	}
}

// ReadFile parses the report at path; its error names the file.
func ReadFile(path string) ([]Suite, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	s, err := Parse(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	return s, nil
}

// Options shape how suites become results.
type Options struct {
	// CaseName is a testcase's case id from its name (nil: the name as written).
	CaseName func(string) string
	// Locate is where a failed case failed, from the case, its container and its stack (nil: no
	// location).
	Locate func(c Case, container []string, stack string) *protocol.Location
	// Select is how a selection runs a failed case again, from the case and its container
	// (protocol.TestResult.Selector; nil: the container's first level does).
	Select func(c Case, container []string, id string) *protocol.TestSelector
}

// Add appends suite s to out as the container parent + its name ("tests" when it has none), with
// one result per case, then the suites nested in it below that container. A suite that only
// nests others makes no container of its own.
func Add(out *protocol.CollectResult, parent []string, s Suite, o Options) {
	name := strings.TrimSpace(s.Name)
	if name == "" {
		name = "tests"
	}
	container := append(append([]string{}, parent...), name)
	c := protocol.TestContainerResult{Container: container, DurationMs: Millis(s.Time)}
	for _, tc := range s.Cases {
		id := tc.Name
		if o.CaseName != nil {
			id = o.CaseName(id)
		}
		r := protocol.TestResult{Test: protocol.TestID{Container: container, Case: id}, Outcome: protocol.TestPassed, DurationMs: Millis(tc.Time), Output: tc.SystemOut}
		p := tc.Failure
		if p == nil {
			p = tc.Error
		}
		switch {
		case p != nil:
			r.Outcome = protocol.TestFailed
			r.Message = strings.TrimSpace(p.Message)
			r.Exception = p.Type
			r.Stack = strings.TrimSpace(p.Body)
			if r.Message == "" {
				r.Message, _, _ = strings.Cut(r.Stack, "\n")
			}
			if o.Locate != nil {
				r.Location = o.Locate(tc, container, r.Stack)
			}
			if o.Select != nil {
				r.Selector = o.Select(tc, container, id)
			}
			c.Failed++
		case tc.Skipped != nil:
			r.Outcome = protocol.TestSkipped
			c.Skipped++
		case len(tc.Flaky) > 0:
			r.Attempt = len(tc.Flaky) + 1
		}
		c.Tests++
		out.Cases = append(out.Cases, r)
	}
	for _, sub := range s.Suites {
		Add(out, container, sub, o)
	}
	if len(s.Cases) > 0 || len(s.Suites) == 0 {
		out.Containers = append(out.Containers, c)
	}
}

// Millis is a report's time in seconds as milliseconds; 0 when it is not a number. Some runners
// write the locale's number: a decimal comma ("1,005") in some, a grouping comma beside a decimal
// point ("1,234.5") in others.
func Millis(s string) int64 {
	s = strings.TrimSpace(s)
	if strings.Contains(s, ".") {
		s = strings.ReplaceAll(s, ",", "")
	} else {
		s = strings.ReplaceAll(s, ",", ".")
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f < 0 {
		return 0
	}
	return int64(math.Round(f * 1000))
}
