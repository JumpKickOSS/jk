package mavenpack

import (
	"encoding/xml"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"jumpkick.build/jk/protocol"
)

// ReportSurefire is the report format of the pack's test runs: a module's
// target/surefire-reports directory of TEST-*.xml files, as Surefire writes them.
const ReportSurefire = "surefire"

type suiteXML struct {
	Name  string    `xml:"name,attr"`
	Time  string    `xml:"time,attr"`
	Cases []caseXML `xml:"testcase"`
}

type caseXML struct {
	Name      string      `xml:"name,attr"`
	Classname string      `xml:"classname,attr"`
	Time      string      `xml:"time,attr"`
	Failure   *problemXML `xml:"failure"`
	Error     *problemXML `xml:"error"`
	Skipped   *struct{}   `xml:"skipped"`
	SystemOut string      `xml:"system-out"`
	// A test Surefire ran again (rerunFailingTestsCount) and that passed on a later attempt.
	Flaky []problemXML `xml:"flakyFailure"`
}

type problemXML struct {
	Message string `xml:"message,attr"`
	Type    string `xml:"type,attr"`
	Body    string `xml:",chardata"`
}

// collectSurefire reads the reports of the modules whose report directories are dirs (each
// <reactor>/<module>/target/surefire-reports): one container per test class, below the module's
// artifactId; one case per testcase. A failure's location is the test class's own frame in the
// stack, as a file under the module's test sources when it is there.
func collectSurefire(r *Reactor, dirs []string) (protocol.CollectResult, error) {
	var out protocol.CollectResult
	for _, dir := range dirs {
		mod := moduleOf(r, dir)
		files, _ := filepath.Glob(filepath.Join(dir, "TEST-*.xml"))
		sort.Strings(files)
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				return out, err
			}
			var s suiteXML
			if err := xml.Unmarshal(b, &s); err != nil {
				return out, fmt.Errorf("%s: %v", f, err)
			}
			addSuite(&out, r, mod, s)
		}
	}
	return out, nil
}

// moduleOf is the module whose target/surefire-reports dir is.
func moduleOf(r *Reactor, dir string) Module {
	modDir := filepath.Dir(filepath.Dir(filepath.Clean(dir)))
	for _, m := range r.Modules {
		if filepath.Join(r.Root, filepath.FromSlash(m.Dir)) == modDir {
			return m
		}
	}
	return Module{Dir: ".", POM: &POM{ArtifactID: filepath.Base(modDir)}}
}

func addSuite(out *protocol.CollectResult, r *Reactor, m Module, s suiteXML) {
	name := strings.TrimSpace(s.Name)
	if name == "" {
		name = "tests"
	}
	container := []string{m.POM.ArtifactID, name}
	c := protocol.TestContainerResult{Container: container, DurationMs: millis(s.Time)}
	for _, tc := range s.Cases {
		res := protocol.TestResult{Test: protocol.TestID{Container: container, Case: tc.Name}, Outcome: protocol.TestPassed, DurationMs: millis(tc.Time), Output: tc.SystemOut}
		p := tc.Failure
		if p == nil {
			p = tc.Error
		}
		switch {
		case p != nil:
			res.Outcome = protocol.TestFailed
			res.Message = strings.TrimSpace(p.Message)
			res.Exception = p.Type
			res.Stack = strings.TrimSpace(p.Body)
			if res.Message == "" {
				res.Message, _, _ = strings.Cut(res.Stack, "\n")
			}
			res.Location = frameLocation(r, m, firstNonEmpty(tc.Classname, name), res.Stack)
			c.Failed++
		case tc.Skipped != nil:
			res.Outcome = protocol.TestSkipped
			c.Skipped++
		case len(tc.Flaky) > 0:
			res.Attempt = len(tc.Flaky) + 1
		}
		c.Tests++
		out.Cases = append(out.Cases, res)
	}
	out.Containers = append(out.Containers, c)
}

var frame = regexp.MustCompile(`at ([\w.$]+)\.[\w$<>]+\(([\w$]+\.\w+):(\d+)\)`)

// frameLocation is where a failure happened in the test class: the first frame of the stack in
// that class (or a nested one of it), as a file under the module's test sources when one is
// there; nil when the stack names no such frame.
func frameLocation(r *Reactor, m Module, class, stack string) *protocol.Location {
	for _, f := range frame.FindAllStringSubmatch(stack, -1) {
		owner, file, line := f[1], f[2], f[3]
		outer, _, _ := strings.Cut(owner, "$")
		if outer != class {
			continue
		}
		n, _ := strconv.Atoi(line)
		pkg := ""
		if i := strings.LastIndex(outer, "."); i >= 0 {
			pkg = outer[:i]
		}
		rel := filepath.Join(filepath.FromSlash(m.Dir), "src", "test", "java", filepath.FromSlash(strings.ReplaceAll(pkg, ".", "/")), file)
		if isFile(filepath.Join(r.Root, rel)) {
			return &protocol.Location{File: filepath.Join(r.Root, rel), Line: n}
		}
		return nil
	}
	return nil
}

func millis(s string) int64 {
	// Surefire writes the locale's number: a decimal comma ("1,005") in some, a grouping comma
	// beside a decimal point ("1,234.5") in others.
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
