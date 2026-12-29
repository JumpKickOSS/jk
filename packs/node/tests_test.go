package nodepack

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/osfile/osfiletest"
	"jumpkick.build/jk/packsdk/junit"
	"jumpkick.build/jk/protocol"
)

func TestDetectRunners(t *testing.T) {
	for text, want := range map[string][]string{
		"vitest run":                      {runnerVitest},
		"vitest":                          {runnerVitest},
		"tsc && vitest run --coverage":    {runnerVitest},
		"vitest --run && pnpm type-check": {runnerVitest},
		"jest --ci":                       {runnerJest},
		"cross-env NODE_ENV=test jest":    {runnerJest},
		"node_modules/.bin/jest":          {runnerJest},
		"jest-puppeteer-setup && karma":   nil,
		"node --test":                     {runnerNode},
		"node --import=tsx --test a.ts":   {runnerNode},
		"node build.js --test":            nil,
		"mocha test/**/*.js":              {runnerMocha},
		"node --test && vitest run":       {runnerVitest, runnerNode},
		"ava":                             nil,
	} {
		if got := detectRunners(&member{dir: t.TempDir()}, text); !slices.Equal(got, want) {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
}

// The script run as the tests: [node] test, "test", or test:unit where a runner jk knows is in it and
// ends; and, where none is, what is said of the scripts that look like tests.
func TestTestScript(t *testing.T) {
	const none = `echo "Error: no test specified" && exit 1`
	for _, c := range []struct {
		name     string
		scripts  map[string]string
		cfg      string
		verb     string
		script   string
		severity protocol.Severity
		said     string // "" when nothing is said
	}{
		{"create-vue's", map[string]string{"test:unit": "vitest"}, "", "test", "test:unit", "", ""},
		{"beside a test script", map[string]string{"test": "jest", "test:unit": "vitest"}, "", "test", "test", "", ""},
		{"beside npm's placeholder", map[string]string{"test": none, "test:unit": "vitest run"}, "", "test", "test:unit", "", ""},
		{"named", map[string]string{"test": "jest", "check": "vitest"}, "check", "test", "check", "", ""},
		{"a unit script that watches", map[string]string{"test:unit": "vitest --watch"}, "", "test", "test", "", ""},
		{"of a runner jk does not know", map[string]string{"test:unit": "ava"}, "", "test", "test", protocol.SeverityWarning, `does not run "test:unit" (ava). To have one run as its tests: [node] test = "test:unit" in jk.toml`},
		{"under another name", map[string]string{"check:all": "vitest run", "test:e2e": "playwright test"}, "", "build", "test", protocol.SeverityWarning, `"check:all" (vitest run), "test:e2e" (playwright test). To have one run as its tests: [node] test = "check:all"`},
		{"a browser's, asked for", map[string]string{"test:e2e": "playwright test"}, "", "test", "test", protocol.SeverityWarning, `[node] test = "test:e2e"`},
		{"a browser's, beside a build", map[string]string{"test:e2e": "playwright test"}, "", "build", "test", protocol.SeverityInfo, `[node] test = "test:e2e"`},
		{"a name that is no script's", map[string]string{"test": "jest"}, "tset", "test", "tset", protocol.SeverityWarning, `[node] test in jk.toml names "tset", and package.json has no such script`},
		{"nothing like tests", map[string]string{"build": "vite build", "latest": "node x.js"}, "", "test", "test", "", ""},
		{"npm's placeholder alone", map[string]string{"test": none}, "", "test", "test", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := &member{id: protocol.RootMember, dir: t.TempDir(), label: "app", pj: &PackageJSON{Scripts: c.scripts}, cfg: Config{Test: c.cfg}, ownTest: c.cfg != ""}
			if got := m.testScript(); got != c.script {
				t.Errorf("runs %q, want %q", got, c.script)
			}
			d := New(Options{}).notTested(m, &planCtx{verb: c.verb})
			if d == nil {
				d = &protocol.Diagnostic{}
			}
			if d.Severity != c.severity || (d.Message == "") != (c.said == "") || !strings.Contains(d.Message, c.said) {
				t.Errorf("said %s %q, want %s %q", d.Severity, d.Message, c.severity, c.said)
			}
		})
	}
}

// cached is a pack with a cache directory of its own, as jkd starts one.
func cached(t *testing.T) *Pack {
	p := New(Options{})
	p.cacheDir = t.TempDir()
	return p
}

// given are the arguments the script's runner is given inside it, joined.
func given(t *testing.T, ta *protocol.Action) string {
	t.Helper()
	var by map[string][]string
	if err := json.Unmarshal([]byte(ta.Run.Exec.Env["JK_NODE_RUNNERS"]), &by); err != nil {
		t.Fatalf("%v: %q", err, ta.Run.Exec.Env)
	}
	var out []string
	for _, args := range by {
		out = append(out, args...)
	}
	return strings.Join(out, " ")
}

// reported is a run's report directory holding one report of that body.
func reported(t *testing.T, name, body string) []string {
	t.Helper()
	dir := t.TempDir()
	write(t, dir, map[string]string{name: body})
	return []string{dir}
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
		extra        string // what the runner is given; "-" for no test action
		applied      []string
		diag         string
		unmatched    []string // PlanResult.UnmatchedTests
		unknown      []string // PlanResult.UnknownSuites
	}{
		{"vitest files and names", "vitest run", protocol.TestSelection{Containers: []string{"test/a.test.ts"}, Cases: []string{"adds (1+2)"}},
			"test/a.test.ts -t adds \\(1\\+2\\)", []string{"containers", "cases"}, "", nil, nil},
		{"jest paths are patterns", "jest", protocol.TestSelection{Containers: []string{"test/a.test.ts"}},
			`test/a\.test\.ts`, []string{"containers"}, "", nil, nil},
		{"node --test names and files", "node --test", protocol.TestSelection{Containers: []string{"test"}, Cases: []string{"greets"}},
			"--test-name-pattern=greets test/**/*.{cjs,mjs,js,cts,mts,ts}", []string{"containers", "cases"}, "", nil, nil},
		{"node --test, a file and a directory of no test file", "node --test", protocol.TestSelection{Containers: []string{"test/a.test.ts", "src"}},
			"test/a.test.ts src/**/*.test.{cjs,mjs,js,cts,mts,ts} src/**/*-test.{cjs,mjs,js,cts,mts,ts} src/**/*_test.{cjs,mjs,js,cts,mts,ts} " +
				"src/**/test-*.{cjs,mjs,js,cts,mts,ts} src/**/test.{cjs,mjs,js,cts,mts,ts} src/**/test/**/*.{cjs,mjs,js,cts,mts,ts}", []string{"containers"}, "", nil, nil},
		{"one file of two the member has", "node --test", protocol.TestSelection{Containers: []string{"test/a.test.ts", "test/nope.test.ts"}},
			"test/a.test.ts", []string{"containers"}, "", []string{"test/nope.test.ts"}, nil},
		// Jest matches a case's blocks and title joined with spaces; the pack names them with " > ".
		{"jest nested names", "jest", protocol.TestSelection{Containers: []string{"test/a.test.ts"}, Cases: []string{"retry > doubles (x2)"}},
			`test/a\.test\.ts -t retry(?: > | )doubles \(x2\)`, []string{"containers", "cases"}, "", nil, nil},
		{"vitest nested names as collected", "vitest run", protocol.TestSelection{Cases: []string{"retry > doubles"}},
			"-t retry(?: > | )doubles", []string{"cases"}, "", nil, nil},
		// A script of several commands is asked within itself; it may start its runner more than once.
		{"a compound script", "tsc && vitest run && pnpm lint", protocol.TestSelection{Cases: []string{"a"}}, "-t a --passWithNoTests", []string{"cases"}, "", nil, nil},
		{"a compound node --test", "npm run lint && node --test && tsc", protocol.TestSelection{Containers: []string{"test/a.test.ts"}}, "test/a.test.ts", []string{"containers"}, "", nil, nil},
		{"two runners", "node --test && vitest run", protocol.TestSelection{Containers: []string{"test/a.test.ts"}}, "-", nil, "cannot select within its test script", nil, nil},
		{"a script that sets the runner's options", "NODE_OPTIONS=--no-warnings vitest run && tsc", protocol.TestSelection{Containers: []string{"test/a.test.ts"}}, "-", nil, "cannot select within its test script", nil, nil},
		{"names alone", "vitest run", protocol.TestSelection{Cases: []string{"a", "b"}},
			"-t a|b", []string{"cases"}, "", nil, nil},
		{"no file of the member", "vitest run", protocol.TestSelection{Containers: []string{"com.example.FooTest"}}, "-", nil, "", []string{"com.example.FooTest"}, nil},
		{"mocha cannot be asked", "mocha", protocol.TestSelection{Containers: []string{"test/a.test.ts"}}, "-", nil, "cannot select within its test script (mocha)", nil, nil},
		// A named suite is not the Node tests': unknown here, so jkd refuses the job (no test run, green).
		{"a named suite is not the Node tests'", "vitest run", protocol.TestSelection{Suites: []string{"e2e"}}, "-", nil, "", nil, []string{"e2e"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, map[string]string{"package.json": `{"scripts":{"test":"` + c.script + `"}}`, "package-lock.json": "{}", "test/a.test.ts": "", "src/a.ts": ""})
			sel := c.sel
			res := planTests(t, cached(t), dir, &protocol.BuildRequest{Tests: &sel})
			ta := testOf(res)
			if c.extra == "-" {
				if ta != nil {
					t.Fatalf("a test action: %v", ta.Run.Exec.Argv)
				}
			} else {
				if ta == nil {
					t.Fatalf("no test action (diags %+v)", res.Diagnostics)
				}
				if after := ta.Run.Exec.Argv[3:]; len(after) > 0 {
					t.Fatalf("the script is not run as it is written: %q after it", after)
				}
				if got := given(t, ta); got != c.extra {
					t.Fatalf("the runner is given %q, want %q", got, c.extra)
				}
				if !slices.ContainsFunc(ta.Key.Material, func(k protocol.KeyItem) bool { return k.Name == "selection" }) {
					t.Fatalf("the selection is not keyed: %+v", ta.Key.Material)
				}
				// It carries its whole suite: the same script with nothing selected.
				w := ta.Tests.Whole
				if w == nil || w.ID != ta.ID || slices.ContainsFunc(w.Key.Material, func(k protocol.KeyItem) bool { return k.Name == "selection" }) {
					t.Fatalf("the selection's whole suite: %+v", w)
				}
			}
			if !slices.Equal(res.AppliedTests, c.applied) {
				t.Fatalf("applied %v, want %v", res.AppliedTests, c.applied)
			}
			if !slices.Equal(res.UnmatchedTests, c.unmatched) {
				t.Fatalf("unmatched %v, want %v", res.UnmatchedTests, c.unmatched)
			}
			if !slices.Equal(res.UnknownSuites, c.unknown) {
				t.Fatalf("unknown suites %v, want %v", res.UnknownSuites, c.unknown)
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
			{edit: map[string]string{"package-lock.json": `{"lockfileVersion":3}`}, why: "package-lock.json", pass: true},
			{edit: map[string]string{"test/data.json": "{}"}, why: "test/data.json changed, which no import reaches", pass: true},
			{remove: "src/b.ts", why: "src/b.ts was removed", pass: true},
			{edit: map[string]string{"src/math.ts": "4"}, rerun: true, pass: true},
		}},
		{"jest", "jest --ci", []step{
			{pass: true},
			{edit: map[string]string{"src/math.ts": "2"}, related: "src/math.ts", pass: true},
		}},
		{"jest within a script of several commands", "tsc && jest", []step{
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
			p := cached(t)
			for i, s := range c.steps {
				write(t, dir, s.edit)
				if s.remove != "" {
					os.Remove(filepath.Join(dir, s.remove))
				}
				res := planTests(t, p, dir, &protocol.BuildRequest{RerunTests: s.rerun})
				ta := testOf(res)
				argv := strings.Join(ta.Run.Exec.Argv, " ")
				related := ""
				if _, after, ok := strings.Cut(argv, "vitest related "); ok {
					related, _, _ = strings.Cut(after, " --run")
				} else if _, after, ok := strings.Cut(given(t, ta), "--findRelatedTests "); ok {
					related = after
				}
				// A related run is keyed as the whole suite: its pass stands for the suite.
				if slices.ContainsFunc(ta.Key.Material, func(k protocol.KeyItem) bool { return k.Name == "related" }) {
					t.Fatalf("step %d: a related run keyed apart from the whole suite: %+v", i, ta.Key.Material)
				}
				if related != s.related {
					t.Fatalf("step %d: related %q, want %q (argv %s)", i, related, s.related, argv)
				}
				if s.related != "" {
					switch c.name {
					case "vitest":
						want := "${toolchain}/bin/npm exec --no -- vitest related " + s.related + " --run --pool=forks"
						if argv != want {
							t.Fatalf("step %d: argv %s, want %s", i, argv, want)
						}
					default:
						if got := given(t, ta); !strings.HasSuffix(argv, "run test") || got != "--passWithNoTests --findRelatedTests "+s.related {
							t.Fatalf("step %d: argv %s, jest given %s", i, argv, got)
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
				name := "r.xml"
				if strings.Contains(c.script, "jest") {
					name, outcome = "r.json", `{"testResults":[{"name":"`+filepath.ToSlash(filepath.Join(dir, "test/math.test.ts"))+`","status":"passed","assertionResults":[{"title":"adds","status":"passed"}]}]}`
				} else {
					outcome = `<testsuite name="test/math.test.ts">` + outcome + `</testsuite>`
				}
				if _, err := p.collect(context.Background(), protocol.CollectParams{Root: dir, Action: ta.ID, Member: ".", Format: ta.Reports[0].Format, Reports: reported(t, name, outcome)}); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestCollectJest(t *testing.T) {
	// The report as Jest writes it for a project that is here.
	dir := t.TempDir()
	write(t, dir, map[string]string{"test/math.test.js": "", "test/broken.test.js": ""})
	data, err := os.ReadFile("testdata/jest-results.json")
	if err != nil {
		t.Fatal(err)
	}
	quoted, _ := json.Marshal(filepath.ToSlash(dir))
	report := filepath.Join(t.TempDir(), "r.json")
	if err := os.WriteFile(report, bytes.ReplaceAll(data, []byte("/project"), bytes.Trim(quoted, `"`)), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := collectJest("web", dir, dir, []string{report, "testdata/absent.json"}, nil)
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
	if !strings.Contains(mul.Stack, "Expected: 7") || mul.Location == nil || *mul.Location != (protocol.Location{File: "test/math.test.js", Line: 2, Col: 114}) {
		t.Errorf("the failure %+v", mul)
	}
	if b := byCase["web/test/broken.test.js#(test file)"]; !strings.Contains(b.Message, "Test suite failed to run") || b.Location == nil || b.Location.File != "test/broken.test.js" {
		t.Errorf("the broken file's message %q", b.Message)
	}
	for _, c := range res.Containers {
		if strings.Join(c.Container, "/") == "web/test/math.test.js" && (c.Tests != 4 || c.Failed != 1 || c.Skipped != 1) {
			t.Errorf("math's counts %+v", c)
		}
	}
	if _, err := collectJest("web", "", "", []string{"manager.go"}, nil); err == nil {
		t.Error("a file that is not Jest's results is read")
	}
}

func keys[V any](m map[string]V) []string {
	out := slices.Sorted(maps.Keys(m))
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
		case c.want != "" && (check == nil || check.Run.Exec.Argv[2] != c.want || check.Kind != KindCheck || check.Stage != "check" || len(check.Run.Exec.Problems) == 0):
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

// A failed case's selector names its test file from the workspace root, with the case where the
// runner selects one by name; the zero selector where no selection reaches it.
func TestSelector(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "packages", "web")
	write(t, dir, map[string]string{"test/a.test.ts": "", "test/x,y.test.ts": "", "inner/test/b.test.ts": ""})
	m := &member{dir: dir, nested: []string{"inner"}}
	zero := &protocol.TestSelector{}
	for _, c := range []struct {
		name, root, runner, file, cs string
		want                         *protocol.TestSelector
	}{
		{"node --test, an absolute file", root, runnerNode, filepath.Join(dir, "test", "a.test.ts"), "adds", &protocol.TestSelector{Container: "packages/web/test/a.test.ts", Case: "adds"}},
		{"vitest, a member's path", root, runnerVitest, "test/a.test.ts", "retry > adds", &protocol.TestSelector{Container: "packages/web/test/a.test.ts", Case: "retry > adds"}},
		{"jest", root, runnerJest, "test/a.test.ts", "adds", &protocol.TestSelector{Container: "packages/web/test/a.test.ts", Case: "adds"}},
		{"no workspace root: from the member", "", runnerNode, "test/a.test.ts", "adds", &protocol.TestSelector{Container: "test/a.test.ts", Case: "adds"}},
		{"a case a selector cannot spell runs its file", root, runnerNode, "test/a.test.ts", "a, b", &protocol.TestSelector{Container: "packages/web/test/a.test.ts"}},
		{"a file whole", root, runnerJest, "test/a.test.ts", "", &protocol.TestSelector{Container: "packages/web/test/a.test.ts"}},
		{"a file a selector cannot spell", root, runnerNode, "test/x,y.test.ts", "adds", zero},
		{"a file that is not there", root, runnerVitest, "src/a.test.ts", "adds", zero},
		{"a nested member's file", root, runnerNode, "inner/test/b.test.ts", "adds", zero},
		{"a runner the pack does not select within", root, runnerAngular, "test/a.test.ts", "adds", zero},
		{"mocha", root, runnerMocha, "test/a.test.ts", "adds", zero},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := m.selector(c.root, c.runner, c.file, c.cs); *got != *c.want {
				t.Errorf("selector %+v, want %+v", *got, *c.want)
			}
		})
	}
}

// A runner names a file, and node --test a file in which no test ran, by its real path, whatever
// path the member was reached by (a link; a junction on Windows).
func TestRunnersNameFilesByTheRealPath(t *testing.T) {
	real := osfile.RealPath(t.TempDir())
	write(t, real, map[string]string{"test/a.test.ts": ""})
	link := filepath.Join(t.TempDir(), "link")
	osfiletest.DirLink(t, real, link)
	file := filepath.Join(real, "test", "a.test.ts")
	m := &member{dir: link}
	if got, want := *m.selector("", runnerNode, file, "adds"), (protocol.TestSelector{Container: "test/a.test.ts", Case: "adds"}); got != want {
		t.Errorf("selector %+v, want %+v", got, want)
	}
	if !fileRun(junit.Case{Name: "test/a.test.ts", File: file}, link) {
		t.Error("a file's own entry was taken for a test case")
	}
}

// A failed case's selector comes from its file: node --test's file attribute (in a describe
// block too), Vitest's suite; a passing case has none.
func TestCollectJUnitSelectors(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, map[string]string{"test/n.test.ts": "", "src/v.test.ts": "",
		"n.xml": `<testsuites>
	<testsuite name="retry" tests="2" failures="1">
		<testcase name="doubles" classname="test" file="` + filepath.Join(dir, "test", "n.test.ts") + `"><failure message="1 == 2">x</failure></testcase>
		<testcase name="caps" classname="test" file="` + filepath.Join(dir, "test", "n.test.ts") + `"/>
	</testsuite>
</testsuites>`,
		"v.xml": `<testsuites><testsuite name="src/v.test.ts" tests="1" failures="1">
	<testcase classname="src/v.test.ts" name="api &gt; greets"><failure message="no">x</failure></testcase>
</testsuite></testsuites>`})
	m := &member{dir: dir}
	sel := func(runner string) selectFunc {
		return func(file, cs string) *protocol.TestSelector { return m.selector(dir, runner, file, cs) }
	}
	got := map[string]*protocol.TestSelector{}
	for _, f := range []struct{ report, runner string }{{"n.xml", runnerNode}, {"v.xml", runnerVitest}} {
		res, err := collectJUnit("web", dir, dir, []string{filepath.Join(dir, f.report)}, sel(f.runner))
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range res.Cases {
			got[c.Test.Case] = c.Selector
		}
	}
	if s := got["doubles"]; s == nil || *s != (protocol.TestSelector{Container: "test/n.test.ts", Case: "doubles"}) {
		t.Errorf("node --test's failed case: %+v", s)
	}
	if s := got["caps"]; s != nil {
		t.Errorf("a passing case has a selector: %+v", s)
	}
	if s := got["api > greets"]; s == nil || *s != (protocol.TestSelector{Container: "src/v.test.ts", Case: "api > greets"}) {
		t.Errorf("vitest's failed case: %+v", s)
	}
}

// node --test names a test file in which no test ran (its name pattern matched none, or it
// defines none) as a passing case of the file's own name: no case ran, so it is left out, and its
// file's container with it; a file that failed to load stays, failed.
func TestCollectJUnitLeavesOutFileRuns(t *testing.T) {
	dir := t.TempDir()
	file := func(rel string) string { return filepath.Join(dir, filepath.FromSlash(rel)) }
	for _, c := range []struct {
		name, cases string
		want        []string // case outcome
		containers  int
	}{
		{"a file no test ran in", `<testcase name="test/a.test.ts" classname="test" file="` + file("test/a.test.ts") + `"/>`, nil, 0},
		{"a file that failed to load", `<testcase name="test/a.test.ts" classname="test" file="` + file("test/a.test.ts") + `"><failure message="SyntaxError">x</failure></testcase>`,
			[]string{"test/a.test.ts failed"}, 1},
		{"a test that ran beside a file that ran none", `<testcase name="adds" classname="test" file="` + file("test/a.test.ts") + `"/>
			<testcase name="test/b.test.ts" classname="test" file="` + file("test/b.test.ts") + `"/>`, []string{"adds passed"}, 1},
		{"a test named as its file's base name", `<testcase name="a.test.ts" classname="test" file="` + file("test/a.test.ts") + `"/>`, []string{"a.test.ts passed"}, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			write(t, dir, map[string]string{"r.xml": "<testsuites>" + c.cases + "</testsuites>"})
			res, err := collectJUnit("web", dir, dir, []string{file("r.xml")}, nil)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, r := range res.Cases {
				got = append(got, r.Test.Case+" "+string(r.Outcome))
			}
			if !slices.Equal(got, c.want) || len(res.Containers) != c.containers {
				t.Errorf("cases %v in %d containers, want %v in %d", got, len(res.Containers), c.want, c.containers)
			}
		})
	}
}

// A related run's results carry the last pass's other test files, replayed from it, so the run
// reports the whole suite and its pass, keyed as the whole suite's, is what the next build with
// nothing changed replays (it ran the whole suite again: Woodpecker CI's 140 tests after a
// one-file edit). Each step plans, then collects a report of the files it names.
func TestRelatedRunCarriesTheOtherTests(t *testing.T) {
	type step struct {
		edit    map[string]string
		related string   // the files asked about; "" for the whole suite
		ran     []string // test files the report holds
		pass    bool
		want    []string // file#case, with "~" for a replayed one
	}
	steps := []step{
		{ran: []string{"test/a.test.ts", "test/b.test.ts"}, pass: true, want: []string{"test/a.test.ts#a", "test/b.test.ts#b"}},
		{edit: map[string]string{"src/a.ts": "2"}, related: "src/a.ts", ran: []string{"test/a.test.ts"}, pass: true,
			want: []string{"test/a.test.ts#a", "~test/b.test.ts#b"}},
		// Nothing changed: jk replays that run from its cache (the whole suite's key), and its
		// reports collected again still carry the other file.
		{ran: []string{"test/a.test.ts"}, pass: true, want: []string{"test/a.test.ts#a", "~test/b.test.ts#b"}},
		// A failed related run carries nothing and records nothing.
		{edit: map[string]string{"src/b.ts": "2"}, related: "src/b.ts", ran: []string{"test/b.test.ts"}, pass: false,
			want: []string{"test/b.test.ts#b"}},
		{related: "src/b.ts", ran: []string{"test/b.test.ts"}, pass: true, want: []string{"~test/a.test.ts#a", "test/b.test.ts#b"}},
	}
	dir := t.TempDir()
	write(t, dir, map[string]string{"package.json": `{"scripts":{"test":"vitest run"}}`, "package-lock.json": "{}",
		"src/a.ts": "1", "src/b.ts": "1", "test/a.test.ts": "", "test/b.test.ts": ""})
	p := cached(t)
	for i, s := range steps {
		write(t, dir, s.edit)
		ta := testOf(planTests(t, p, dir, nil))
		argv := strings.Join(ta.Run.Exec.Argv, " ")
		related := ""
		if _, after, ok := strings.Cut(argv, "vitest related "); ok {
			related, _, _ = strings.Cut(after, " --run")
		}
		if related != s.related {
			t.Fatalf("step %d: related %q, want %q", i, related, s.related)
		}
		xml := ""
		for _, f := range s.ran {
			c := `<testcase name="` + strings.TrimSuffix(filepath.Base(f), ".test.ts") + `"/>`
			if !s.pass {
				c = `<testcase name="` + strings.TrimSuffix(filepath.Base(f), ".test.ts") + `"><failure message="no"/></testcase>`
			}
			xml += `<testsuite name="` + f + `">` + c + `</testsuite>`
		}
		res, err := p.collect(context.Background(), protocol.CollectParams{Root: dir, Action: ta.ID, Member: ".", Format: ta.Reports[0].Format, Reports: reported(t, "r.xml", "<testsuites>"+xml+"</testsuites>")})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, c := range res.Cases {
			mark := ""
			if c.ReplayedFrom != 0 {
				mark = "~"
			}
			got = append(got, mark+c.Test.Container[len(c.Test.Container)-1]+"#"+c.Test.Case)
		}
		slices.SortFunc(got, func(a, b string) int { return strings.Compare(strings.TrimPrefix(a, "~"), strings.TrimPrefix(b, "~")) })
		if strings.Join(got, " ") != strings.Join(s.want, " ") {
			t.Fatalf("step %d: cases %v, want %v", i, got, s.want)
		}
		replayed := 0
		for _, c := range res.Containers {
			if c.ReplayedFrom != 0 {
				replayed++
			}
		}
		if wantR := strings.Count(strings.Join(s.want, " "), "~"); replayed != wantR {
			t.Fatalf("step %d: %d containers replayed, want %d: %+v", i, replayed, wantR, res.Containers)
		}
	}
}

// settle plans dir's tests under req, then collects a report of the files given (with the
// extension of the runner's), each one passing case, and returns the argv and the result.
func settle(t *testing.T, p *Pack, dir string, req *protocol.BuildRequest, ran ...string) (string, protocol.CollectResult) {
	t.Helper()
	ta := testOf(planTests(t, p, dir, req))
	return strings.Join(ta.Run.Exec.Argv, " "), collectRan(t, p, dir, ta, ran...)
}

func collectRan(t *testing.T, p *Pack, dir string, ta *protocol.Action, ran ...string) protocol.CollectResult {
	t.Helper()
	body, name := "", "r.xml"
	if slices.ContainsFunc(ta.Key.Material, func(k protocol.KeyItem) bool { return k.Name == "command" && *k.Value == "jest" }) {
		name = "r.json"
		var files []string
		for _, f := range ran {
			files = append(files, `{"name":"`+f+`","status":"passed","assertionResults":[{"title":"t","status":"passed"}]}`)
		}
		body = `{"testResults":[` + strings.Join(files, ",") + `]}`
	} else {
		for _, f := range ran {
			body += `<testsuite name="` + f + `"><testcase name="t"/></testsuite>`
		}
		body = "<testsuites>" + body + "</testsuites>"
	}
	res, err := p.collect(context.Background(), protocol.CollectParams{Root: dir, Action: ta.ID, Member: ".", Format: ta.Reports[0].Format, Reports: reported(t, name, body)})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// caseFiles are a result's test files, a replayed one marked "~".
func caseFiles(res protocol.CollectResult) string {
	var out []string
	for _, c := range res.Cases {
		f := c.Test.Container[len(c.Test.Container)-1]
		if c.ReplayedFrom != 0 {
			f = "~" + f
		}
		out = append(out, f)
	}
	return strings.Join(out, " ")
}

func relatedMember(t *testing.T, script string) (string, *Pack) {
	dir := t.TempDir()
	write(t, dir, map[string]string{"package.json": `{"scripts":{"test":"` + script + `"}}`, "package-lock.json": "{}",
		"src/a.ts": "1", "src/c.ts": "1", "test/a.test.ts": "", "test/b.test.ts": ""})
	return dir, cached(t)
}

// A test of what the package's build writes is related to no source of it: the runner would find none,
// and the last pass would stand for it.
func TestRelatedTestsNotWhereTestsReadTheBuild(t *testing.T) {
	for _, c := range []struct {
		name, manifest string
		files          map[string]string
		related        bool
	}{
		{"the output by its path", `"main":"dist/a.js","scripts":{"build":"tsc","test":"vitest run"}`, map[string]string{"test/a.test.ts": `import { a } from "../dist/a.js"`}, false},
		{"the output, joined", `"main":"dist/a.js","scripts":{"build":"tsc","test":"vitest run"}`, map[string]string{"test/a.test.ts": `join(__dirname, "..", 'dist')`}, false},
		{"the package by its name", `"main":"dist/a.js","scripts":{"build":"tsc","test":"vitest run"}`, map[string]string{"test/a.test.ts": `import { a } from "own/a"`}, false},
		{"an alias of the configuration", `"main":"dist/a.js","scripts":{"build":"tsc","test":"vitest run"}`, map[string]string{"vitest.config.ts": `alias: { "@": "./dist" }`}, false},
		{"a name of package.json's", `"imports":{"#a":"./dist/a.js"},"scripts":{"build":"tsc","test":"vitest run"}`, nil, false},
		{"sources alone, the output left out by the configuration", `"main":"dist/a.js","scripts":{"build":"tsc","test":"vitest run"}`,
			map[string]string{"test/a.test.ts": `import { a } from "../src/a"; distance`, "vitest.config.ts": `exclude: ["dist/**"]`}, true},
		{"no build", `"scripts":{"test":"vitest run"}`, map[string]string{"test/a.test.ts": `import { a } from "../dist/a.js"`}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir, p := relatedMember(t, "vitest run")
			write(t, dir, map[string]string{"package.json": `{"name":"own",` + c.manifest + `}`})
			write(t, dir, c.files)
			settle(t, p, dir, nil, "test/a.test.ts", "test/b.test.ts")
			write(t, dir, map[string]string{"src/a.ts": "2"})
			if got := slices.Contains(testOf(planTests(t, p, dir, nil)).Run.Exec.Argv, "related"); got != c.related {
				t.Errorf("runs the related tests alone: %v, want %v", got, c.related)
			}
		})
	}
}

// A passing selection is no pass of the suite: what was edited before it is still related after
// it, and its own result lists no test it did not run. Nor is it when the suite was planned
// before the selection's run ended (another job of the workspace).
func TestASelectionIsNoPassOfTheSuite(t *testing.T) {
	for _, planned := range []bool{false, true} {
		dir, p := relatedMember(t, "vitest run")
		settle(t, p, dir, nil, "test/a.test.ts", "test/b.test.ts")
		write(t, dir, map[string]string{"src/a.ts": "broken"})
		one := testOf(planTests(t, p, dir, &protocol.BuildRequest{Tests: &protocol.TestSelection{Containers: []string{"test/b.test.ts"}}}))
		if planned {
			planTests(t, p, dir, nil)
		}
		if got := caseFiles(collectRan(t, p, dir, one, "test/b.test.ts")); got != "test/b.test.ts" {
			t.Errorf("the selection's result lists %q", got)
		}
		write(t, dir, map[string]string{"src/c.ts": "2"})
		if argv := strings.Join(testOf(planTests(t, p, dir, nil)).Run.Exec.Argv, " "); !strings.Contains(argv, "related src/a.ts src/c.ts --run") {
			t.Errorf("after a selection (the suite planned beside it: %v) the edit before it is forgotten: %s", planned, argv)
		}
	}
}

// A run that failed with only passing cases in its report (a coverage threshold not met, an unhandled
// rejection, a crash after the report) is no last pass: the next run is of the whole suite, or of
// what changed since the pass before it, and carries none of its results.
func TestARedRunOfPassingCasesIsNoPass(t *testing.T) {
	for _, before := range []bool{false, true} {
		dir, p := relatedMember(t, "vitest run --coverage")
		if before {
			settle(t, p, dir, nil, "test/a.test.ts", "test/b.test.ts")
		}
		write(t, dir, map[string]string{"src/a.ts": "2"})
		ta := testOf(planTests(t, p, dir, nil))
		report := reported(t, "r.xml", `<testsuites><testsuite name="test/a.test.ts"><testcase name="t"/></testsuite></testsuites>`)
		res, err := p.collect(context.Background(), protocol.CollectParams{Root: dir, Action: ta.ID, Member: ".", Format: ta.Reports[0].Format, Reports: report, Failed: true})
		if err != nil {
			t.Fatal(err)
		}
		if got := caseFiles(res); got != "test/a.test.ts" {
			t.Errorf("the red run lists %q, not only what it ran", got)
		}
		write(t, dir, map[string]string{"src/c.ts": "2"})
		argv := strings.Join(testOf(planTests(t, p, dir, nil)).Run.Exec.Argv, " ")
		if related := strings.Contains(argv, "related src/a.ts src/c.ts --run"); related != before || !before && strings.Contains(argv, "related") {
			t.Errorf("after a red run (a pass before it: %v) the next runs %s", before, argv)
		}
	}
}

// A run records the sources it was planned on, not those of a later plan made while it ran.
func TestARunRecordsItsOwnSources(t *testing.T) {
	dir, p := relatedMember(t, "vitest run")
	settle(t, p, dir, nil, "test/a.test.ts", "test/b.test.ts")
	write(t, dir, map[string]string{"src/c.ts": "2"})
	first := testOf(planTests(t, p, dir, nil))
	write(t, dir, map[string]string{"src/a.ts": "broken"})
	planTests(t, p, dir, nil)
	if res := collectRan(t, p, dir, first, "test/b.test.ts"); res.Uncacheable == "" {
		t.Error("a related run whose plan was superseded is kept as the suite's")
	}
	if argv := strings.Join(testOf(planTests(t, p, dir, nil)).Run.Exec.Argv, " "); !strings.Contains(argv, "related src/a.ts src/c.ts --run") {
		t.Errorf("the edit made while the tests ran is forgotten: %s", argv)
	}
}

// A run asked for the tests related to a file none imports finds none: the last pass stands for
// every test, the edit is settled, and the replay of that run says the same.
func TestNoRelatedTestCarriesTheLastPass(t *testing.T) {
	for _, script := range []string{"jest", "vitest run"} {
		t.Run(script, func(t *testing.T) {
			dir, p := relatedMember(t, script)
			settle(t, p, dir, nil, "test/a.test.ts", "test/b.test.ts")
			write(t, dir, map[string]string{"src/c.ts": "2"})
			ask := func() string {
				ta := testOf(planTests(t, p, dir, nil))
				return strings.Join(ta.Run.Exec.Argv, " ") + " " + given(t, ta)
			}
			argv := ask()
			if !strings.Contains(argv, "src/c.ts") || (script == "jest" && !strings.Contains(argv, "--passWithNoTests")) {
				t.Fatalf("argv %s", argv)
			}
			_, res := settle(t, p, dir, nil)
			for i := range 2 {
				if got := caseFiles(res); got != "~test/a.test.ts ~test/b.test.ts" {
					t.Fatalf("run %d: cases %q, want the last pass's", i, got)
				}
				argv = ask()
				_, res = settle(t, p, dir, nil) // nothing changed: the replay of that run
				if strings.Contains(argv, "src/c.ts") {
					t.Fatalf("the edit is not settled: %s", argv)
				}
			}
			write(t, dir, map[string]string{"src/a.ts": "2"})
			ta := testOf(planTests(t, p, dir, nil))
			none, err := p.collect(context.Background(), protocol.CollectParams{Root: dir, Action: ta.ID, Member: ".", Format: ta.Reports[0].Format, Reports: []string{filepath.Join(dir, "none")}})
			if err != nil || none.Uncacheable == "" || len(none.Diagnostics) != 1 || none.Diagnostics[0].Severity != protocol.SeverityWarning {
				t.Errorf("a related run that wrote no report: %+v %v", none, err)
			}
		})
	}
}

// What the suite is keyed on beside its member's files moves the whole suite, even beside an edit
// tests could be related to: the Node it runs on, the packages installed, the environment.
func TestRelatedTestsNotForAChangeOfWhatTheyRunOn(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"package.json": `{"workspaces":["app"]}`, "package-lock.json": "{}",
		"app/package.json": `{"name":"app","scripts":{"test":"vitest run"}}`, "app/src/a.ts": "0", "app/test/a.test.ts": "",
	})
	app := filepath.Join(root, "app")
	p := cached(t)
	readWorkspace(t, p, root, []protocol.WorkspaceMember{{Member: ".", Dir: root}, {Member: "app", Dir: app}})
	node, env := "toolchain:node:24.21.0", map[string]string{}
	for i, c := range []struct {
		name   string
		change func()
		why    string // "" for a related run
	}{
		{"the first run", func() {}, ""},
		{"an edit alone", func() {}, ""},
		{"Node", func() { node = "toolchain:node:26.1.0" }, "Node.js changed"},
		{"the root's lock", func() { write(t, root, map[string]string{"package-lock.json": `{"a":1}`}) }, "package-lock.json, the manifests"},
		{"NODE_ENV set", func() { env["NODE_ENV"] = "production" }, "NODE_ENV changed"},
		{"NODE_ENV gone", func() { delete(env, "NODE_ENV") }, "NODE_ENV was removed"},
		{"an edit alone again", func() {}, ""},
	} {
		write(t, root, map[string]string{"app/src/a.ts": strings.Repeat("x", i)})
		c.change()
		res, err := p.plan(protocol.PlanParams{Root: root, Verb: "test", Env: env, Platform: protocol.Platform{OS: "linux", Arch: "amd64"},
			Members:    []protocol.PlanInput{{Member: ".", Dir: root}, {Member: "app", Dir: app}},
			Toolchains: []protocol.BoundToolchain{{Member: ".", Toolchain: node, Home: "/n"}, {Member: "app", Toolchain: node, Home: "/n"}}})
		if err != nil {
			t.Fatal(err)
		}
		ta := action(res, "app:node:test")
		if ta == nil {
			t.Fatalf("%s: no tests: %+v", c.name, res.Diagnostics)
		}
		if related := slices.Contains(ta.Run.Exec.Argv, "related"); related != (i > 0 && c.why == "") {
			t.Errorf("%s: related %v (%+v)", c.name, related, res.Diagnostics)
		}
		if c.why != "" && !slices.ContainsFunc(res.Diagnostics, func(d protocol.Diagnostic) bool { return strings.Contains(d.Message, c.why) }) {
			t.Errorf("%s: the reason is not said: %+v", c.name, res.Diagnostics)
		}
		report := reported(t, "r.xml", `<testsuites><testsuite name="test/a.test.ts"><testcase name="t"/></testsuite></testsuites>`)
		if _, err := p.collect(context.Background(), protocol.CollectParams{Root: root, Action: ta.ID, Member: "app", Format: ta.Reports[0].Format, Reports: report}); err != nil {
			t.Fatal(err)
		}
	}
}
