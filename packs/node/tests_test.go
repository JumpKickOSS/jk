package nodepack

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

func TestDetectRunner(t *testing.T) {
	cases := map[string]string{
		"vitest run":                    runnerVitest,
		"vitest":                        runnerVitest,
		"tsc && vitest run --coverage":  runnerVitest,
		"jest --ci":                     runnerJest,
		"cross-env NODE_ENV=test jest":  runnerJest,
		"node_modules/.bin/jest":        runnerJest,
		"jest-puppeteer-setup && karma": "",
		"node --test":                   runnerNode,
		"mocha test/**/*.js":            runnerMocha,
		"ava":                           "",
	}
	for text, want := range cases {
		if got := detectRunner(&member{dir: t.TempDir()}, text); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
}

// planTests reads and plans the member at dir for verb test under req, through p.
func planTests(t *testing.T, p *Pack, dir string, req *protocol.BuildRequest) protocol.PlanResult {
	t.Helper()
	if _, err := p.memberRead(context.Background(), protocol.MemberReadParams{Root: dir, Member: ".", Dir: dir, Name: "web"}); err != nil {
		t.Fatal(err)
	}
	res, err := p.plan(protocol.PlanParams{Root: dir, Verb: "test", Request: req, Platform: protocol.Platform{OS: "linux", Arch: "amd64"},
		Members:    []protocol.PlanInput{{Member: ".", Dir: dir}},
		Toolchains: []protocol.BoundToolchain{{Member: ".", Toolchain: "toolchain:node:24.21.0", Home: "/n"}}})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func testOf(res protocol.PlanResult) *protocol.Action { return action(res, ".:node:test") }

// jk test -S selects test files and names as each runner takes them; a selection naming no file
// of the member runs none of its tests; a runner jk cannot ask runs nothing under a selection,
// and says so.
func TestTestSelection(t *testing.T) {
	cases := []struct {
		name, script string
		sel          protocol.TestSelection
		extra        string // what follows the script's name in the test's argv; "-" for no test action
		applied      []string
		diag         string
	}{
		{"vitest files and names", "vitest run", protocol.TestSelection{Containers: []string{"test/a.test.ts"}, Cases: []string{"adds (1+2)"}},
			"-- --reporter=default --reporter=junit --outputFile.junit=${output:report} test/a.test.ts -t adds \\(1\\+2\\)", []string{"containers", "cases"}, ""},
		{"jest paths are patterns", "jest", protocol.TestSelection{Containers: []string{"test/a.test.ts"}},
			`-- --json --outputFile=${output:report} test/a\.test\.ts`, []string{"containers"}, ""},
		{"node --test names and files", "node --test", protocol.TestSelection{Containers: []string{"test"}, Cases: []string{"greets"}},
			"-- --test-name-pattern=greets test", []string{"containers", "cases"}, ""},
		{"names alone", "vitest run", protocol.TestSelection{Cases: []string{"a", "b"}},
			"-- --reporter=default --reporter=junit --outputFile.junit=${output:report} -t a|b", []string{"cases"}, ""},
		{"no file of the member", "vitest run", protocol.TestSelection{Containers: []string{"com.example.FooTest"}}, "-", nil, ""},
		{"mocha cannot be asked", "mocha", protocol.TestSelection{Containers: []string{"test/a.test.ts"}}, "-", nil, "cannot select within its test script (mocha)"},
		{"a named suite is not the Node tests'", "vitest run", protocol.TestSelection{Suites: []string{"e2e"}}, "-", nil, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, map[string]string{"package.json": `{"scripts":{"test":"` + c.script + `"}}`, "package-lock.json": "{}", "test/a.test.ts": ""})
			sel := c.sel
			res := planTests(t, New(Options{}), dir, &protocol.BuildRequest{Tests: &sel})
			ta := testOf(res)
			if c.extra == "-" {
				if ta != nil {
					t.Fatalf("a test action: %v", ta.Run.Exec.Argv)
				}
			} else {
				if ta == nil {
					t.Fatalf("no test action (diags %+v)", res.Diagnostics)
				}
				got := strings.Join(ta.Run.Exec.Argv[3:], " ")
				if got != c.extra {
					t.Fatalf("argv after the script %q, want %q", got, c.extra)
				}
				if !slices.ContainsFunc(ta.Key.Material, func(k protocol.KeyItem) bool { return k.Name == "selection" }) {
					t.Fatalf("the selection is not keyed: %+v", ta.Key.Material)
				}
			}
			if !slices.Equal(res.AppliedTests, c.applied) {
				t.Fatalf("applied %v, want %v", res.AppliedTests, c.applied)
			}
			if c.diag != "" && !slices.ContainsFunc(res.Diagnostics, func(d protocol.Diagnostic) bool { return strings.Contains(d.Message, c.diag) }) {
				t.Fatalf("diagnostics %+v, want %q", res.Diagnostics, c.diag)
			}
		})
	}
}

// After a passing run, an edit runs only the tests the runner relates to the files changed since
// (Vitest's related, run in the script's stead with its flags; Jest's --findRelatedTests); a
// change no import reaches, a removed file, --rerun and a failed run keep the whole suite.
func TestRelatedTests(t *testing.T) {
	type step struct {
		edit    map[string]string // files written before the plan
		remove  string
		rerun   bool
		related string // the files asked about; "" for the whole suite
		why     string // the reason the whole suite runs, when said
		pass    bool   // the run's results pass (collect records the snapshot)
	}
	cases := []struct {
		name, script string
		steps        []step
	}{
		{"vitest", "vitest run --pool=forks", []step{
			{pass: true}, // the first run is the whole suite
			{edit: map[string]string{"src/math.ts": "export const add = 2"}, related: "src/math.ts", pass: true},
			{related: "", pass: true}, // nothing changed since that pass
			{edit: map[string]string{"src/math.ts": "3", "src/b.ts": "x"}, related: "src/b.ts src/math.ts", pass: false},
			{related: "src/b.ts src/math.ts", pass: true}, // a failed run recorded nothing
			{edit: map[string]string{"vite.config.ts": "x"}, why: "vite.config.ts changed, which no import reaches", pass: true},
			{remove: "src/b.ts", why: "src/b.ts was removed", pass: true},
			{edit: map[string]string{"src/math.ts": "4"}, rerun: true, pass: true},
		}},
		{"jest", "jest --ci", []step{
			{pass: true},
			{edit: map[string]string{"src/math.ts": "2"}, related: "src/math.ts", pass: true},
		}},
		{"a compound vitest script is not run in its stead", "tsc && vitest run", []step{
			{pass: true},
			{edit: map[string]string{"src/math.ts": "2"}, pass: true},
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, map[string]string{"package.json": `{"scripts":{"test":"` + c.script + `"}}`, "package-lock.json": "{}",
				"src/math.ts": "export const add = 1", "test/math.test.ts": "", "node_modules/x/index.js": "", "dist/out.js": ""})
			p := New(Options{})
			p.cacheDir = t.TempDir()
			report := filepath.Join(t.TempDir(), "r.xml")
			for i, s := range c.steps {
				write(t, dir, s.edit)
				if s.remove != "" {
					os.Remove(filepath.Join(dir, s.remove))
				}
				res := planTests(t, p, dir, &protocol.BuildRequest{RerunTests: s.rerun})
				ta := testOf(res)
				argv := strings.Join(ta.Run.Exec.Argv, " ")
				related := ""
				for _, k := range ta.Key.Material {
					if k.Name == "related" {
						related = strings.ReplaceAll(*k.Value, "\n", " ")
					}
				}
				if related != s.related {
					t.Fatalf("step %d: related %q, want %q (argv %s)", i, related, s.related, argv)
				}
				if s.related != "" {
					switch c.name {
					case "vitest":
						want := "${toolchain}/bin/npm exec --no -- vitest related " + s.related + " --run --pool=forks --reporter=default --reporter=junit --outputFile.junit=${output:report}"
						if argv != want {
							t.Fatalf("step %d: argv %s, want %s", i, argv, want)
						}
					case "jest":
						if !strings.HasSuffix(argv, "run test -- --json --outputFile=${output:report} --findRelatedTests "+s.related) {
							t.Fatalf("step %d: argv %s", i, argv)
						}
					}
					if !slices.ContainsFunc(res.Diagnostics, func(d protocol.Diagnostic) bool {
						return d.Code == "node:related" && strings.Contains(d.Message, "the rest passed then")
					}) {
						t.Fatalf("step %d: the selection is not said: %+v", i, res.Diagnostics)
					}
				} else if strings.Contains(argv, "related") || strings.Contains(argv, "findRelatedTests") {
					t.Fatalf("step %d: the whole suite should run: %s", i, argv)
				}
				if s.why != "" && !slices.ContainsFunc(res.Diagnostics, func(d protocol.Diagnostic) bool { return strings.Contains(d.Message, s.why) }) {
					t.Fatalf("step %d: diagnostics %+v, want %q", i, res.Diagnostics, s.why)
				}
				outcome := `<testcase name="adds"/>`
				if !s.pass {
					outcome = `<testcase name="adds"><failure message="no"/></testcase>`
				}
				format := ReportJUnit
				if c.name == "jest" {
					format = ReportJest
					outcome = `{"testResults":[{"name":"` + filepath.ToSlash(filepath.Join(dir, "test/math.test.ts")) + `","status":"passed","assertionResults":[{"title":"adds","status":"passed"}]}]}`
				} else {
					outcome = `<testsuite name="test/math.test.ts">` + outcome + `</testsuite>`
				}
				if err := os.WriteFile(report, []byte(outcome), 0o644); err != nil {
					t.Fatal(err)
				}
				if _, err := p.collect(context.Background(), protocol.CollectParams{Root: dir, Action: ta.ID, Member: ".", Format: format, Reports: []string{report}}); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestCollectJest(t *testing.T) {
	res, err := collectJest("web", "/project", []string{"testdata/jest-results.json", "testdata/absent.json"})
	if err != nil {
		t.Fatal(err)
	}
	byCase := map[string]protocol.TestResult{}
	for _, c := range res.Cases {
		byCase[strings.Join(c.Test.Container, "/")+"#"+c.Test.Case] = c
	}
	want := map[string]protocol.TestOutcome{
		"web/test/other.test.js#other":            protocol.TestPassed,
		"web/test/math.test.js#math > adds":       protocol.TestPassed,
		"web/test/math.test.js#math > multiplies": protocol.TestFailed,
		"web/test/math.test.js#math > later":      protocol.TestSkipped,
		"web/test/math.test.js#top level":         protocol.TestPassed,
		"web/test/broken.test.js#(test file)":     protocol.TestFailed,
	}
	for k, o := range want {
		if byCase[k].Outcome != o {
			t.Errorf("%s: %q, want %q (cases %v)", k, byCase[k].Outcome, o, keys(byCase))
		}
	}
	if len(res.Cases) != len(want) {
		t.Errorf("%d cases, want %d: %v", len(res.Cases), len(want), keys(byCase))
	}
	mul := byCase["web/test/math.test.js#math > multiplies"]
	if !strings.Contains(mul.Stack, "Expected: 7") || mul.Location == nil || mul.Location.File != "/project/test/math.test.js" {
		t.Errorf("the failure %+v", mul)
	}
	if b := byCase["web/test/broken.test.js#(test file)"]; !strings.Contains(b.Message, "Test suite failed to run") {
		t.Errorf("the broken file's message %q", b.Message)
	}
	for _, c := range res.Containers {
		if strings.Join(c.Container, "/") == "web/test/math.test.js" && (c.Tests != 4 || c.Failed != 1 || c.Skipped != 1) {
			t.Errorf("math's counts %+v", c)
		}
	}
	if _, err := collectJest("web", "", []string{"manager.go"}); err == nil {
		t.Error("a file that is not Jest's results is read")
	}
}

func keys[V any](m map[string]V) []string {
	out := sortedKeys(m)
	return out
}

// tsc's errors are located diagnostics: the pattern reads what tsc prints without a terminal.
func TestTscProblems(t *testing.T) {
	re := tscProblems[0].Regexp
	cases := map[string]bool{
		"src/a.ts(3,7): error TS2322: Type 'string' is not assignable to type 'number'.": true,
		"packages/x/src/b file.tsx(10,1): error TS1005: ';' expected.":                   true,
		"Found 2 errors.":                   false,
		"src/a.ts:3:7 - error TS2322: Type": false, // the pretty form, on a terminal only
	}
	for line, want := range cases {
		if got := regexpMatch(re, line); got != want {
			t.Errorf("%q: %v, want %v", line, got, want)
		}
	}
}

// A type-check script runs as its own action unless the build already runs it.
func TestTypeCheckAction(t *testing.T) {
	cases := []struct {
		scripts string
		want    string // the check's script, "" for none
	}{
		{`{"build":"vite build","typecheck":"tsc --noEmit"}`, "typecheck"},
		{`{"build":"vite build","check-types":"tsc -b"}`, "check-types"},
		{`{"build":"npm run typecheck && vite build","typecheck":"tsc --noEmit"}`, ""},
		{`{"build":"tsc","tsc":"tsc"}`, ""},
		{`{"build":"vite build"}`, ""},
	}
	for _, c := range cases {
		dir := t.TempDir()
		write(t, dir, map[string]string{"package.json": `{"scripts":` + c.scripts + `}`, "package-lock.json": "{}"})
		res := readAndPlan(t, dir, "", "build", nil, nil)
		check := action(res, "web:node:check")
		switch {
		case c.want == "" && check != nil:
			t.Errorf("%s: a check runs %v", c.scripts, check.Run.Exec.Argv)
		case c.want != "" && (check == nil || check.Run.Exec.Argv[2] != c.want || check.Kind != KindCheck || len(check.Run.Exec.Problems) == 0):
			t.Errorf("%s: check %+v, want %s", c.scripts, check, c.want)
		}
	}
}

func regexpMatch(re, s string) bool { return regexp.MustCompile(re).MatchString(s) }

// A member's tests follow its build as a declared edge (not the scheduler's luck), so a build
// error stops them; an order, never a key. The type-check writes nothing the tests read: the tests
// do not wait on it, and one build reports a type error and a failing test together.
func TestTestsFollowCompile(t *testing.T) {
	cases := []struct {
		scripts string
		deps    []string
	}{
		{`{"build":"tsc","test":"vitest run"}`, []string{"web:node:build"}},
		{`{"build":"vite build","typecheck":"tsc --noEmit","test":"vitest run"}`, []string{"web:node:build"}},
		{`{"typecheck":"tsc --noEmit","test":"node --test"}`, nil},
		{`{"test":"node --test"}`, nil},
	}
	for _, c := range cases {
		dir := t.TempDir()
		write(t, dir, map[string]string{"package.json": `{"scripts":` + c.scripts + `}`, "package-lock.json": "{}"})
		for _, verb := range []string{"build", "test"} {
			res := readAndPlan(t, dir, "", verb, nil, nil)
			test := action(res, "web:node:test")
			if test == nil {
				t.Fatalf("%s: no test action", c.scripts)
			}
			if !slices.Equal(test.Deps, c.deps) {
				t.Errorf("%s (%s): the tests follow %v, want %v", c.scripts, verb, test.Deps, c.deps)
			}
			for _, in := range test.Inputs {
				if slices.Contains(c.deps, in.Action) {
					t.Errorf("%s: the tests are keyed on %s", c.scripts, in.Action)
				}
			}
		}
	}
}
