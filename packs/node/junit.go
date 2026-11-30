package nodepack

import (
	"encoding/xml"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"

	"jumpkick.build/jk/protocol"
)

// ReportJUnit is the test report format of the pack's test actions: JUnit XML, as Vitest's junit
// reporter and node --test's write it.
const ReportJUnit = "junit"

type junitSuites struct {
	Suites []junitSuite `xml:"testsuite"`
}

type junitSuite struct {
	Name   string       `xml:"name,attr"`
	Time   string       `xml:"time,attr"`
	Cases  []junitCase  `xml:"testcase"`
	Suites []junitSuite `xml:"testsuite"` // node --test nests describe blocks
}

type junitCase struct {
	Name      string        `xml:"name,attr"`
	Classname string        `xml:"classname,attr"`
	File      string        `xml:"file,attr"`
	Time      string        `xml:"time,attr"`
	Failure   *junitProblem `xml:"failure"`
	Error     *junitProblem `xml:"error"`
	Skipped   *struct{}     `xml:"skipped"`
	SystemOut string        `xml:"system-out"`
}

type junitProblem struct {
	Message string `xml:"message,attr"`
	Type    string `xml:"type,attr"`
	Body    string `xml:",chardata"`
}

// collectJUnit reads JUnit reports into the neutral model: one container per suite (the test
// file, as Vitest names it), below the member's label; one case per testcase.
func collectJUnit(label string, files []string) (protocol.CollectResult, error) {
	var out protocol.CollectResult
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			if os.IsNotExist(err) {
				continue // the runner failed before it wrote one; the action's output says why
			}
			return out, err
		}
		var doc junitSuites
		if err := xml.Unmarshal(b, &doc); err != nil {
			// A lone <testsuite> root.
			var one junitSuite
			if err2 := xml.Unmarshal(b, &one); err2 != nil {
				return out, fmt.Errorf("%s: %v", f, err)
			}
			doc.Suites = []junitSuite{one}
		}
		for _, s := range doc.Suites {
			addSuite(&out, []string{label}, s)
		}
	}
	return out, nil
}

func addSuite(out *protocol.CollectResult, parent []string, s junitSuite) {
	name := strings.TrimSpace(s.Name)
	if name == "" {
		name = "tests"
	}
	container := append(append([]string{}, parent...), name)
	c := protocol.TestContainerResult{Container: container, DurationMs: millis(s.Time)}
	for _, tc := range s.Cases {
		r := protocol.TestResult{Test: protocol.TestID{Container: container, Case: tc.Name}, Outcome: protocol.TestPassed, DurationMs: millis(tc.Time), Output: tc.SystemOut}
		switch p := firstProblem(tc); {
		case p != nil:
			r.Outcome = protocol.TestFailed
			r.Message = strings.TrimSpace(p.Message)
			r.Exception = p.Type
			r.Stack = strings.TrimSpace(p.Body)
			if r.Message == "" {
				r.Message, _, _ = strings.Cut(r.Stack, "\n")
			}
			c.Failed++
		case tc.Skipped != nil:
			r.Outcome = protocol.TestSkipped
			c.Skipped++
		}
		c.Tests++
		out.Cases = append(out.Cases, r)
	}
	for _, sub := range s.Suites {
		addSuite(out, container, sub)
	}
	if len(s.Cases) > 0 || len(s.Suites) == 0 {
		out.Containers = append(out.Containers, c)
	}
}

func firstProblem(tc junitCase) *junitProblem {
	if tc.Failure != nil {
		return tc.Failure
	}
	return tc.Error
}

func millis(s string) int64 {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || f < 0 {
		return 0
	}
	return int64(math.Round(f * 1000))
}
