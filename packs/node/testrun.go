package nodepack

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"jumpkick.build/jk/packsdk/junit"
	"jumpkick.build/jk/protocol"
)

//go:embed testrun/place.cjs
var testPlaceSource string

//go:embed testrun/reporter.mjs
var testReporterSource string

// ReportTests is the report format of the pack's test actions: a directory with one report a run of
// a test runner, JUnit XML (.xml: Vitest, Angular's builder, node --test) or Jest's --json results
// (.json).
const ReportTests = "node-tests"

// codeNoReport is the diagnostic of a test script whose cases jk cannot know.
const codeNoReport = "node:cases-unknown"

// codeNotBuilt is the diagnostic of packages that no script jk runs builds, though the root's would.
const codeNotBuilt = "node:not-built"

// codeNoTestRan is the diagnostic of a file of node:test that node passed with no test run, and of a
// test script that passed though its runner found none.
const codeNoTestRan = "node" + protocol.NoTestRanSuffix

// placement is how the script's runner is given jk's reporter and jk test -S's selection.
type placement string

const (
	// placeInside: through NODE_OPTIONS, whose place.cjs finds the runner's own process and gives it
	// its arguments there. The script runs as it is written, whatever it chains.
	placeInside placement = "inside"
	// placeAfter: after the script, as the package manager passes arguments on, for a script that
	// sets NODE_OPTIONS itself and is one plain command: the runner's.
	placeAfter placement = "after"
	// placeNone: nowhere. The script runs as it is written and its exit status alone decides.
	placeNone placement = ""
)

var (
	setsNodeOptions = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`(^|[\s"'])NODE_OPTIONS=`) })
	quotedText      = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`'[^']*'|"[^"]*"`) })
	// endsItself finds the words that have Vitest end after one run.
	endsItself = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(^|\s)(--run(=true)?|vitest(\.mjs)?\s+(run|list|init))(\s|$)`)
	})
	assignment = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z_]\w*=`) })
)

// shellWords are the words of a script that is one command, a quoted text standing as "Q"; nil for
// one the shell makes more of (a chain, a pipe, a redirection, a substitution).
func shellWords(text string) []string {
	text = quotedText().ReplaceAllString(text, "Q")
	if strings.ContainsAny(text, "&;|<>()`\n\\'\"") {
		return nil
	}
	return strings.Fields(text)
}

// plainlyRuns reports whether the script is one command, and that command the runner: arguments
// after it are the runner's own. What may stand before it only sets variables or finds it.
func plainlyRuns(text, runner string) bool {
	words := shellWords(text)
	for len(words) > 0 && (assignment().MatchString(words[0]) || slices.Contains([]string{"cross-env", "npx"}, words[0])) {
		words = words[1:]
	}
	if len(words) == 0 {
		return false
	}
	return words[0] == runner || strings.HasSuffix(words[0], "/"+runner)
}

// placeable is where a script's runner can be reached.
func placeable(text, runner string) placement {
	switch {
	case !setsNodeOptions().MatchString(text) && !(runner == runnerNode && strings.Contains(text, "--test-reporter")):
		return placeInside
	case (runner == runnerVitest || runner == runnerJest) && !strings.Contains(text, "--outputFile") && plainlyRuns(text, runner):
		return placeAfter
	}
	return placeNone
}

// placement is how the runners of a member's test script are given what jk adds, and why not when they
// cannot be. A script that names no runner jk knows may start one through another script.
func (p *Pack) placement(text string, runners []string) (placement, string) {
	place := placeable(text, "")
	for _, r := range runners {
		if at := placeable(text, r); at != placeInside {
			place = at
		}
	}
	if place == placeInside {
		err := p.writeTestRun()
		if err == nil {
			return place, ""
		}
		if place = placeNone; selectingRunner(runners) != "" && runners[0] != runnerNode && plainlyRuns(text, runners[0]) {
			return placeAfter, ""
		}
		return place, fmt.Sprintf("its test cases are unknown: jk's reporter could not be written (%v); the script's exit status decides", err)
	}
	if place == placeNone || len(runners) > 1 {
		return placeNone, fmt.Sprintf("its test cases are unknown: the script sets its runner's options itself, so jk cannot add its reporter (%s); the script's exit status decides", text)
	}
	return place, ""
}

// args are the runner's arguments that follow the script, none unless they are placed there.
func (at placement) args(runner, text string, extra []string) []string {
	if at != placeAfter {
		return nil
	}
	// And what ends the runner, as place.cjs gives it: Vitest takes --run beside run, not twice.
	reporter := []string{"--reporter=default", "--reporter=junit", "--outputFile.junit=${output:report}/run.xml"}
	if runner == runnerJest {
		reporter = []string{"--json", "--outputFile=${output:report}/run.json", "--watch=false", "--watchAll=false"}
	} else if !endsItself().MatchString(text) {
		reporter = append(reporter, "--run")
	}
	return append(reporter, extra...)
}

// testRunFiles are the directory of the files that place jk's reporter ("" when the pack has no cache
// directory) and their digest, which names it and keys the runs that load them.
func (p *Pack) testRunFiles() (dir, digest string) {
	h := sha256.Sum256([]byte(testPlaceSource + "\x00" + testReporterSource))
	digest = hex.EncodeToString(h[:8])
	own := p.ownDir()
	if own == "" {
		return "", digest
	}
	return filepath.Join(own, "testrun", digest), digest
}

func (p *Pack) writeTestRun() error {
	dir, _ := p.testRunFiles()
	if dir == "" {
		return errors.New("the pack has no cache directory")
	}
	if err := writeIfChanged(dir, "place.cjs", []byte(testPlaceSource)); err != nil {
		return err
	}
	return writeIfChanged(dir, "reporter.mjs", []byte(testReporterSource))
}

// reportsNodeTests is whether a script of the member runs Node's own runner, and none gives it a
// reporter: Node takes one only as an option, which an older Node refuses in NODE_OPTIONS.
func (m *member) reportsNodeTests() bool {
	runs := false
	for _, text := range m.pj.Scripts {
		if strings.Contains(text, "--test-reporter") {
			return false
		}
		runs = runs || nodeTests().MatchString(text)
	}
	return runs
}

// placeEnv is what a script whose runners are reached inside it has in its environment: own are the
// job's NODE_OPTIONS, which jk's go after, extra what its only selecting runner is given, and
// nodeTests whether node --test needs its reporter, tools what is said of others (member.watchers).
func placeEnv(dir, own string, runners, extra []string, nodeTests bool, tools map[string]any) map[string]string {
	options := "--require " + optionWord(filepath.Join(dir, "place.cjs"))
	if nodeTests {
		// The reporter writes its own file: node --test opens a destination before it is known whose it is.
		at := filepath.ToSlash(filepath.Join(dir, "reporter.mjs"))
		if !strings.HasPrefix(at, "/") {
			at = "/" + at // a drive
		}
		options += " --test-reporter=spec --test-reporter-destination=stdout --test-reporter=" +
			optionWord((&url.URL{Scheme: "file", Path: at}).String()) + " --test-reporter-destination=stdout"
	}
	given := map[string]any{}
	maps.Copy(given, tools)
	if slices.Contains(runners, runnerAngular) {
		given["ng"] = []string{}
	}
	if r := selectingRunner(runners); r != "" && len(extra) > 0 {
		given[strings.TrimSuffix(r, " --test")] = extra
	}
	b, _ := json.Marshal(given)
	return map[string]string{
		nodeOptions:       strings.TrimSpace(own + " " + options),
		"JK_NODE_OPTIONS": options,
		"JK_NODE_RUNNERS": string(b),
		"JK_NODE_TESTS":   "${output:report}",
	}
}

// optionWord is s as one word of NODE_OPTIONS, which Node splits at spaces, but not in quotes.
func optionWord(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// cutRun is a runner that owed a report and wrote none, and the project's file that ended its process, ""
// when none is known to have.
type cutRun struct{ runner, by string }

// reportFiles are the report files in the directories given, in the order their runs ended, and the
// runners that started and left none, each once: what they ran is unknown (silent, place.cjs's .run
// files), or they ended before their tests did (cut, its .owed files).
func reportFiles(dirs []string) (reports, silent []string, cut []cutRun, _ error) {
	for _, d := range dirs {
		es, err := os.ReadDir(d)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, nil, nil, err
		}
		written := map[string]bool{}
		var started []string
		for _, e := range es {
			if !e.Type().IsRegular() {
				continue
			}
			switch run, x := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name())), filepath.Ext(e.Name()); x {
			case ".xml", ".json":
				reports, written[run] = append(reports, filepath.Join(d, e.Name())), true
			case ".run", ".owed":
				started = append(started, e.Name())
			}
		}
		for _, f := range started {
			x := filepath.Ext(f)
			if written[strings.TrimSuffix(f, x)] {
				continue
			}
			b, err := os.ReadFile(filepath.Join(d, f))
			if err != nil {
				return nil, nil, nil, err
			}
			name, by, _ := strings.Cut(string(b), "\n")
			switch c := (cutRun{name, by}); {
			case x == ".run" && !slices.Contains(silent, name):
				silent = append(silent, name)
			case x == ".owed" && !slices.Contains(cut, c):
				cut = append(cut, c)
			}
		}
	}
	return reports, silent, cut, nil
}

// collectReports reads a run's report files into the neutral model (collectJUnit, collectJest). A
// title given to several tests of one file, or a file that ran more than once (a script that starts
// its runner for each of its projects), names several cases: every one after the first is numbered,
// so none stands for another, and none is taken for another's second attempt.
func collectReports(label, root, dir string, files []string, sel selectFunc) (protocol.CollectResult, error) {
	var out protocol.CollectResult
	for _, f := range files {
		read := collectJUnit
		if filepath.Ext(f) == ".json" {
			read = collectJest
		}
		r, err := read(label, root, dir, []string{f}, sel)
		if err != nil {
			return out, err
		}
		out.Cases = append(out.Cases, r.Cases...)
		out.Diagnostics = append(out.Diagnostics, r.Diagnostics...)
		for _, c := range r.Containers {
			i := slices.IndexFunc(out.Containers, func(o protocol.TestContainerResult) bool { return slices.Equal(o.Container, c.Container) })
			if i < 0 {
				out.Containers = append(out.Containers, c)
				continue
			}
			o := &out.Containers[i]
			o.Tests, o.Failed, o.Skipped, o.DurationMs = o.Tests+c.Tests, o.Failed+c.Failed, o.Skipped+c.Skipped, o.DurationMs+c.DurationMs
		}
	}
	junit.Number(&out)
	return out, nil
}
