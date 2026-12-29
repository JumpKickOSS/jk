package nodepack

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// Where jk's reporter goes: inside the script whatever it chains, so the script runs as it is
// written; after it only where it sets Node's options itself and is one plain command; else nowhere,
// and it is said that the cases are unknown.
func TestTestScriptPlacement(t *testing.T) {
	for _, c := range []struct {
		script string
		place  placement
		after  string // what follows the script in its argv
		said   bool
	}{
		{"vitest run", placeInside, "", false},
		{"vitest --run && pnpm type-check", placeInside, "", false},
		{"pnpm lint && vitest run --typecheck", placeInside, "", false},
		{"vitest run && yarn test:build && yarn test:flow", placeInside, "", false},
		{"npm run build && jest | tee out.txt", placeInside, "", false},
		{"node --test && tsc -p tsconfig.test.json", placeInside, "", false},
		{"node --test && vitest run", placeInside, "", false},
		{"NODE_OPTIONS=--no-warnings vitest", placeAfter, "-- --reporter=default --reporter=junit --outputFile.junit=${output:report}/run.xml --run", false},
		{"NODE_OPTIONS=--no-warnings vitest run", placeAfter, "-- --reporter=default --reporter=junit --outputFile.junit=${output:report}/run.xml", false},
		{"cross-env NODE_OPTIONS='--a --b' jest --ci", placeAfter, "-- --json --outputFile=${output:report}/run.json --watch=false --watchAll=false", false},
		{"NODE_OPTIONS=--no-warnings vitest run && tsc", placeNone, "", true},
		{"NODE_OPTIONS=--no-warnings node --test", placeNone, "", true},
		{"node --test --test-reporter=dot", placeNone, "", true},
		{"node --import=tsx/esm --test --test-timeout=60000 test/*.ts && tsc", placeInside, "", false},
		// Whatever starts the runner: another script, or a tool jk does not know.
		{"npm run unit", placeInside, "", false},
		{"mocha && ava", placeInside, "", false},
		{"NODE_OPTIONS=--no-warnings mocha", placeNone, "", true},
	} {
		t.Run(c.script, func(t *testing.T) {
			dir := t.TempDir()
			b, _ := json.Marshal(map[string]any{"scripts": map[string]string{"test": c.script, "unit": "node --test"}})
			write(t, dir, map[string]string{"package.json": string(b), "package-lock.json": "{}", "test/a.test.ts": ""})
			res := planTests(t, cached(t), dir, nil)
			ta := testOf(res)
			if got := strings.Join(ta.Run.Exec.Argv[3:], " "); got != c.after {
				t.Errorf("after the script %q, want %q", got, c.after)
			}
			if inside := ta.Run.Exec.Env["JK_NODE_TESTS"] != ""; inside != (c.place == placeInside) {
				t.Errorf("placed inside: %v (%v)", inside, ta.Run.Exec.Env)
			}
			if reports := strings.Contains(ta.Run.Exec.Env["NODE_OPTIONS"], "reporter.mjs"); c.script == "npm run unit" && !reports {
				t.Errorf("a script it runs starts node --test, which gets no reporter: %v", ta.Run.Exec.Env)
			}
			if (len(ta.Reports) > 0) != (c.place != placeNone) {
				t.Errorf("reports %+v", ta.Reports)
			}
			if said := slices.ContainsFunc(res.Diagnostics, func(d protocol.Diagnostic) bool {
				return d.Code == codeNoReport && strings.Contains(d.Message, "its test cases are unknown")
			}); said != c.said {
				t.Errorf("said that its cases are unknown: %v (%+v)", said, res.Diagnostics)
			}
		})
	}
}

// jk's part of NODE_OPTIONS goes after the job's own, which key the run.
func TestTestScriptKeepsTheJobsNodeOptions(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, map[string]string{"package.json": `{"scripts":{"test":"node --test"}}`, "package-lock.json": "{}"})
	for _, own := range []string{"", "--max-old-space-size=512"} {
		p := cached(t)
		if _, err := p.memberRead(context.Background(), protocol.MemberReadParams{Root: dir, Member: ".", Dir: dir, Name: "web"}); err != nil {
			t.Fatal(err)
		}
		res, err := p.plan(protocol.PlanParams{Root: dir, Verb: "test", Env: map[string]string{"NODE_OPTIONS": own}, Platform: protocol.Platform{OS: "linux", Arch: "amd64"},
			Members: []protocol.PlanInput{{Member: ".", Dir: dir}}, Toolchains: []protocol.BoundToolchain{{Member: ".", Toolchain: "toolchain:node:24.21.0", Home: "/n"}}})
		if err != nil {
			t.Fatal(err)
		}
		ta := testOf(res)
		env := ta.Run.Exec.Env
		if got, want := env["NODE_OPTIONS"], strings.TrimSpace(own+" "+env["JK_NODE_OPTIONS"]); got != want || !strings.Contains(got, "place.cjs") {
			t.Errorf("NODE_OPTIONS %q, want %q", got, want)
		}
		if !keyedOn(ta, "NODE_OPTIONS") {
			t.Errorf("own options %q are not in the key", own)
		}
	}
	if !slices.Contains(planEnv, "NODE_OPTIONS") {
		t.Error("the plan does not receive NODE_OPTIONS")
	}
}

// node runs program with args in dir under env, as npm runs a script's command: a real Node, on
// the PATH, else the test is skipped.
func node(t *testing.T, dir string, env map[string]string, args ...string) string {
	t.Helper()
	out, err := runNode(t, dir, env, args...)
	if err != nil {
		t.Fatalf("node %v: %v\n%s", args, err, out)
	}
	return out
}

func runNode(t *testing.T, dir string, env map[string]string, args ...string) (string, error) {
	t.Helper()
	bin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node on the PATH")
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "NODE_") && !strings.HasPrefix(kv, "JK_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// What place.cjs gives each process of a script: a runner, known by the package its program belongs
// to, its reporter and the selection, before any "--" of its own; every other process nothing; and
// what a runner starts, the environment the script gave it.
func TestPlacedInTheRunnersProcess(t *testing.T) {
	p := cached(t)
	if err := p.writeTestRun(); err != nil {
		t.Fatal(err)
	}
	files, _ := p.testRunFiles()
	const show = `console.log(JSON.stringify({argv: process.argv.slice(2), env: Object.keys(process.env).filter((k) => k.startsWith("JK_NODE")), options: process.env.NODE_OPTIONS ?? ""}));`
	dir := t.TempDir()
	write(t, dir, map[string]string{
		"node_modules/vitest/package.json": `{"name":"vitest"}`, "node_modules/vitest/vitest.mjs": show,
		"node_modules/jest/package.json": `{"name":"jest"}`, "node_modules/jest/bin/jest.js": show,
		"node_modules/@angular/cli/package.json": `{"name":"@angular/cli"}`, "node_modules/@angular/cli/bin/ng.js": show,
		"node_modules/old/node_modules/mocha/package.json": `{"name":"mocha","version":"5.2.0"}`, "node_modules/old/node_modules/mocha/bin/mocha.js": show,
		"node_modules/mocha/package.json": `{"name":"mocha","version":"11.0.0"}`, "node_modules/mocha/bin/mocha.js": show,
		"node_modules/eslint/package.json": `{"name":"eslint"}`, "node_modules/eslint/bin/eslint.js": show,
		"node_modules/react-scripts/package.json": `{"name":"react-scripts"}`, "node_modules/react-scripts/bin/react-scripts.js": show,
		"package.json": `{"name":"app"}`,
	})
	// A tool that starts Jest itself is no runner, and writes a new test's snapshots unless CI is the job's.
	for _, c := range []struct {
		snapshots  bool
		args, want []string
	}{
		{true, []string{"test", "--runInBand"}, []string{"test", "--runInBand", "--ci=false"}},
		{true, []string{"test", "--ci"}, []string{"test", "--ci"}},
		{true, []string{"build"}, []string{"build"}},
		{false, []string{"test"}, []string{"test"}},
	} {
		given := []string{}
		if c.snapshots {
			given = []string{"--ci=false"}
		}
		env := placeEnv(files, "", nil, nil, false, map[string]any{"react-scripts": given})
		env["JK_NODE_TESTS"] = filepath.Join(t.TempDir(), "reports")
		var got struct{ Argv, Env []string }
		if err := json.Unmarshal([]byte(node(t, dir, env, append([]string{"node_modules/react-scripts/bin/react-scripts.js"}, c.args...)...)), &got); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got.Argv, c.want) || len(got.Env) != 3 {
			t.Errorf("react-scripts %q, snapshots %v: %+v, want %q", c.args, c.snapshots, got, c.want)
		}
	}
	for _, c := range []struct {
		name    string
		runners []string
		args    []string
		want    []string // "REPORT" for a file of the report directory
		tools   map[string]any
	}{
		{"vitest", []string{runnerVitest}, []string{"node_modules/vitest/vitest.mjs", "run"}, []string{"run", "--reporter=default", "--reporter=junit", "--outputFile.junit=REPORT.xml", "-t", "adds"}, nil},
		{"vitest with a reporter of its own", []string{runnerVitest}, []string{"node_modules/vitest/vitest.mjs", "--reporter=dot"}, []string{"--reporter=dot", "--run", "--reporter=junit", "--outputFile.junit=REPORT.xml", "-t", "adds"}, nil},
		{"vitest that writes a file already", []string{runnerVitest}, []string{"node_modules/vitest/vitest.mjs", "--outputFile=x.xml"}, []string{"--outputFile=x.xml", "--run", "-t", "adds"}, nil},
		{"vitest's list of tests", []string{runnerVitest}, []string{"node_modules/vitest/vitest.mjs", "list"}, nil, nil},
		{"vitest that watches", []string{runnerVitest}, []string{"node_modules/vitest/vitest.mjs", "watch", "-w", "--outputFile=x", "--watch=true"}, []string{"watch", "--outputFile=x", "--run", "-t", "adds"}, nil},
		{"vitest told to run and to watch", []string{runnerVitest}, []string{"node_modules/vitest/vitest.mjs", "run", "--watch", "--outputFile=x"}, []string{"run", "--outputFile=x", "-t", "adds"}, nil},
		{"jest, before its --", []string{runnerJest}, []string{"node_modules/jest/bin/jest.js", "--ci", "--", "src"}, []string{"--ci", "--watch=false", "--watchAll=false", "--json", "--outputFile=REPORT.json", "-t", "adds", "--", "src"}, nil},
		{"what jest is asked for in place of a run", []string{runnerJest}, []string{"node_modules/jest/bin/jest.js", "--clearCache"}, nil, nil},
		{"ng test", []string{runnerAngular}, []string{"node_modules/@angular/cli/bin/ng.js", "test"}, []string{"test", "--reporters=default", "--reporters=junit", "--output-file=REPORT.xml"}, nil},
		{"ng test, not Vitest's builder", nil, []string{"node_modules/@angular/cli/bin/ng.js", "test"}, nil, nil},
		{"ng test, Karma's builder", nil, []string{"node_modules/@angular/cli/bin/ng.js", "test", "a"}, []string{"test", "a", "--watch=false"}, map[string]any{"ng": false}},
		{"ng build", []string{runnerAngular}, []string{"node_modules/@angular/cli/bin/ng.js", "build"}, nil, nil},
		{"mocha, which takes no reporter from jk", []string{runnerMocha}, []string{"node_modules/mocha/bin/mocha.js", "test"}, []string{"test", "--no-watch"}, nil},
		{"an old mocha", []string{runnerMocha}, []string{"node_modules/old/node_modules/mocha/bin/mocha.js", "test"}, []string{"test"}, nil},
		{"another tool of the script", []string{runnerVitest}, []string{"node_modules/eslint/bin/eslint.js", "src"}, nil, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			env := placeEnv(files, "--no-warnings", c.runners, []string{"-t", "adds"}, false, c.tools)
			env["JK_NODE_TESTS"] = filepath.Join(t.TempDir(), "reports")
			var got struct {
				Argv, Env []string
				Options   string
			}
			if err := json.Unmarshal([]byte(node(t, dir, env, c.args...)), &got); err != nil {
				t.Fatal(err)
			}
			for i, a := range got.Argv {
				if flag, at, ok := strings.Cut(a, "="); ok && strings.HasPrefix(at, env["JK_NODE_TESTS"]) {
					got.Argv[i] = flag + "=REPORT" + filepath.Ext(at)
				}
			}
			if c.want == nil || c.tools != nil {
				want := c.args[1:]
				if c.want != nil {
					want = c.want
				}
				if !slices.Equal(got.Argv, want) || len(got.Env) != 3 || got.Options != env["NODE_OPTIONS"] {
					t.Errorf("a process that is no runner was changed: %+v", got)
				}
				return
			}
			if _, silent, cut, err := reportFiles([]string{env["JK_NODE_TESTS"]}); err != nil || len(silent)+len(cut) != 1 || (len(cut) == 1) != (c.runners[0] == runnerJest) {
				t.Errorf("what says that the runner started: %v, owed %v, %v", silent, cut, err)
			}
			if !slices.Equal(got.Argv, c.want) {
				t.Errorf("argv %q\nwant %q", got.Argv, c.want)
			}
			if len(got.Env) > 0 || got.Options != "--no-warnings" {
				t.Errorf("what the runner starts gets %v and NODE_OPTIONS %q", got.Env, got.Options)
			}
		})
	}
}

// node --test itself: a run's report holds its cases, and a selection runs the one asked for.
func TestPlacedInNodeTest(t *testing.T) {
	p := cached(t)
	if err := p.writeTestRun(); err != nil {
		t.Fatal(err)
	}
	files, _ := p.testRunFiles()
	dir := t.TempDir()
	write(t, dir, map[string]string{"package.json": `{"name":"app"}`,
		"test/a.test.js": "const {test} = require('node:test');\ntest('adds', () => {});\ntest('takes', () => {});\n",
		"test/b.test.js": "const {test} = require('node:test');\ntest('adds', () => {});\n"})
	for _, c := range []struct {
		name  string
		extra []string
		want  []string
	}{
		{"every test", nil, []string{"a.test.js adds", "a.test.js takes", "b.test.js adds"}},
		{"one case of one file", []string{"--test-name-pattern=takes", "test/a.test.js"}, []string{"a.test.js takes"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			reports := t.TempDir()
			env := placeEnv(files, "", []string{runnerNode}, c.extra, true, nil)
			env["JK_NODE_TESTS"] = reports
			node(t, dir, env, "--test")
			found, _, _, err := reportFiles([]string{reports})
			if err != nil || len(found) != 1 {
				t.Fatalf("reports %v (%v), want one", found, err)
			}
			res, err := collectReports("app", dir, dir, found, nil)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, r := range res.Cases {
				if r.Outcome == protocol.TestPassed {
					got = append(got, filepath.Base(r.Test.Container[len(r.Test.Container)-1])+" "+r.Test.Case)
				}
			}
			slices.Sort(got)
			if !slices.Equal(got, c.want) {
				t.Errorf("cases %q, want %q", got, c.want)
			}
		})
	}
}

// The report of node --test says what each test did whatever Node wrote it: the file of a case and the
// title it was given, a test that failed though its subtests passed, a hook that failed, and neither
// a suite that holds no test nor an unfinished one (todo) as a failure.
func TestNodeTestReport(t *testing.T) {
	p := cached(t)
	if err := p.writeTestRun(); err != nil {
		t.Fatal(err)
	}
	files, _ := p.testRunFiles()
	dir := t.TempDir()
	write(t, dir, map[string]string{"package.json": `{"name":"app"}`, "a.test.js": `
const {test, describe, it, after} = require("node:test");
test('says "hi" & <b>', () => {});
test("colour \u001b[31mred\u001b[0m, bell \u0007", () => {});
test("two\nlines", () => {});
test("parent", async (t) => { await t.test("kid", () => {}); throw new Error("by itself"); });
test("grandparent", async (t) => { await t.test("bad", () => { throw new Error("no"); }); });
describe("hooked", () => { after(() => { throw new Error("hook"); }); it("runs", () => {}); });
describe("empty", () => {});
test("later", {todo: true}, () => { throw new Error("not yet"); });
test("never", {skip: "off"}, () => {});
`})
	reports := t.TempDir()
	env := placeEnv(files, "", []string{runnerNode}, nil, true, nil)
	env["JK_NODE_TESTS"] = reports
	if out, err := runNode(t, dir, env, "--test"); err == nil {
		t.Fatalf("a run with failed tests passed:\n%s", out)
	}
	found, _, _, err := reportFiles([]string{reports})
	if err != nil || len(found) != 1 {
		t.Fatalf("reports %v (%v), want one", found, err)
	}
	selected := func(file, id string) *protocol.TestSelector {
		return &protocol.TestSelector{Container: filepath.Base(file), Case: id}
	}
	res, err := collectReports("app", dir, dir, found, selected)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range res.Cases {
		in := c.Test.Container[len(c.Test.Container)-1]
		if filepath.IsAbs(in) {
			in = filepath.Base(in)
		}
		line := fmt.Sprintf("%s: %s %s", in, c.Test.Case, c.Outcome)
		if c.Outcome == protocol.TestFailed {
			line += " " + c.Message + " " + c.Selector.Container
		}
		got = append(got, line)
	}
	slices.Sort(got)
	want := []string{
		"a.test.js: colour red, bell \uFFFD passed",
		"a.test.js: hooked failed failed running after hook a.test.js",
		"a.test.js: later skipped",
		"a.test.js: never skipped",
		"a.test.js: parent failed by itself a.test.js",
		`a.test.js: says "hi" & <b> passed`,
		"a.test.js: two\nlines passed",
		"grandparent: bad failed no a.test.js",
		"hooked: runs passed",
		"parent: kid passed",
	}
	if !slices.Equal(got, want) {
		t.Errorf("cases:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Every test is a case of its own: a title two tests of a file share, and a file that ran in two
// runs, are numbered, and the counts are those of the runner.
func TestCollectReportsKeepsEveryCase(t *testing.T) {
	dir := t.TempDir()
	suite := func(cases ...string) string {
		return `<testsuites><testsuite name="test/a.test.ts">` + strings.Join(cases, "") + `</testsuite></testsuites>`
	}
	bad := `<testcase name="adds"><failure message="no"/></testcase>`
	reports := t.TempDir()
	write(t, reports, map[string]string{"1-1.xml": suite(`<testcase name="adds"/>`, bad, `<testcase name="adds (2)"/>`), "2-2.xml": suite(bad), "notes.txt": "x"})
	files, _, _, err := reportFiles([]string{reports, filepath.Join(dir, "gone")})
	if err != nil {
		t.Fatal(err)
	}
	res, err := collectReports("web", dir, dir, files, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range res.Cases {
		got = append(got, fmt.Sprintf("%s %s %d", c.Test.Case, c.Outcome, c.Attempt))
	}
	if want := []string{"adds passed 0", "adds (3) failed 0", "adds (2) passed 0", "adds (4) failed 0"}; !slices.Equal(got, want) {
		t.Errorf("cases %q, want %q", got, want)
	}
	if len(res.Containers) != 1 || res.Containers[0].Tests != 4 || res.Containers[0].Failed != 2 {
		t.Errorf("containers %+v", res.Containers)
	}
}

// The member's own container counts its files', which is what a replay to a client that shows only
// failures is counted by; a run that wrote no report says its cases are unknown.
func TestCollectSaysWhatIsKnown(t *testing.T) {
	dir, p := relatedMember(t, "tsc && vitest run")
	ta := testOf(planTests(t, p, dir, nil))
	res := collectRan(t, p, dir, ta, "test/a.test.ts", "test/b.test.ts")
	own := res.Containers[len(res.Containers)-1]
	if len(own.Container) != 1 || own.Tests != 2 || own.Failed != 0 {
		t.Errorf("the member's container %+v", own)
	}
	sel := testOf(planTests(t, p, dir, &protocol.BuildRequest{Tests: &protocol.TestSelection{Containers: []string{"test/b.test.ts"}}}))
	for _, c := range []struct {
		name     string
		ta       *protocol.Action
		failed   bool
		severity protocol.Severity // "" for nothing said
	}{
		{"the suite", ta, false, protocol.SeverityNotice},
		{"a selection, which may have run anything", sel, false, protocol.SeverityWarning},
		{"a failed run, whose failure says why", ta, true, ""},
	} {
		res, err := p.collect(context.Background(), protocol.CollectParams{Root: dir, Action: c.ta.ID, Member: ".", Format: c.ta.Reports[0].Format, Reports: []string{filepath.Join(dir, "none")}, Failed: c.failed})
		if err != nil {
			t.Fatal(err)
		}
		if said := len(res.Diagnostics) == 1 && res.Diagnostics[0].Code == codeNoReport && res.Diagnostics[0].Severity == c.severity; said != (c.severity != "") || (res.Uncacheable != "") != (c.severity == protocol.SeverityWarning) {
			t.Errorf("%s: %+v", c.name, res)
		}
	}
}

// A run that passed though its runner found no test is not one whose tests passed, whichever runner; a
// selection or a run of related tests that matched none says so in its own way.
func TestARunOfNoTestSaysSo(t *testing.T) {
	dir, p := relatedMember(t, "vitest run")
	ta := testOf(planTests(t, p, dir, nil))
	sel := testOf(planTests(t, p, dir, &protocol.BuildRequest{Tests: &protocol.TestSelection{Containers: []string{"test/b.test.ts"}}}))
	empty := `<?xml version="1.0"?><testsuites name="vitest tests" tests="0"></testsuites>`
	for _, c := range []struct {
		name   string
		ta     *protocol.Action
		files  map[string]string
		failed bool
		said   bool
	}{
		{"vitest", ta, map[string]string{"1-1.run": "vitest", "1-1.xml": empty}, false, true},
		{"node", ta, map[string]string{"1-1.owed": "node", "1-1.xml": "<testsuites>\n</testsuites>"}, false, true},
		{"jest", ta, map[string]string{"1-1.owed": "jest", "1-1.json": `{"testResults":[]}`}, false, true},
		{"one of two had a test", ta, map[string]string{"1-1.xml": empty, "2-2.xml": `<testsuites><testsuite name="test/a.test.ts"><testcase name="adds"/></testsuite></testsuites>`}, false, false},
		{"one of two wrote no report", ta, map[string]string{"1-1.xml": empty, "2-2.run": "mocha"}, false, false},
		{"a failed run", ta, map[string]string{"1-1.xml": empty}, true, false},
		{"a selection", sel, map[string]string{"1-1.xml": empty}, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			reports := t.TempDir()
			write(t, reports, c.files)
			res, err := p.collect(context.Background(), protocol.CollectParams{Root: dir, Action: c.ta.ID, Member: ".", Format: c.ta.Reports[0].Format, Reports: []string{reports}, Failed: c.failed})
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			for _, d := range res.Diagnostics {
				if d.Code == codeNoTestRan && d.Severity == protocol.SeverityWarning {
					n++
				}
			}
			if n > 1 || (n == 1) != c.said {
				t.Errorf("said %d times that no test ran, want %v: %+v", n, c.said, res.Diagnostics)
			}
		})
	}
}

// A runner that writes a report whatever its tests do, and ended with none, did not run them all: a
// test that calls process.exit(0) leaves it green. So does a file of node:test in which none ran.
func TestARunnerThatEndsBeforeItsTestsIsNoPass(t *testing.T) {
	dir, p := relatedMember(t, "jest && vitest run")
	ta := testOf(planTests(t, p, dir, nil))
	report := `<testsuites><testsuite name="test/a.test.ts"><testcase name="adds"/></testsuite></testsuites>`
	for _, c := range []struct {
		name  string
		files map[string]string
		cut   string
		by    string // in the message
	}{
		{"jest ended with one", map[string]string{"1-1.owed": "jest", "1-1.json": `{"testResults":[]}`, "2-2.run": "vitest", "2-2.xml": report}, "", ""},
		{"jest ended with none, vitest passed", map[string]string{"1-1.owed": "jest", "2-2.run": "vitest", "2-2.xml": report}, "jest", "(process.exit)"},
		{"node ended with none", map[string]string{"1-1.owed": "node"}, "node", "(process.exit)"},
		{"jest ended by a test", map[string]string{"1-1.owed": "jest\ntest/a.test.ts"}, "jest", "(process.exit in test/a.test.ts)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			reports := t.TempDir()
			write(t, reports, c.files)
			res, err := p.collect(context.Background(), protocol.CollectParams{Root: dir, Action: ta.ID, Member: ".", Format: ta.Reports[0].Format, Reports: []string{reports}})
			if err != nil {
				t.Fatal(err)
			}
			cut := ""
			for _, tc := range res.Cases {
				if tc.Outcome == protocol.TestAborted {
					cut += tc.Test.Container[len(tc.Test.Container)-1]
					if !strings.HasSuffix(tc.Message, c.by) {
						t.Errorf("message %q, want %q", tc.Message, c.by)
					}
				}
			}
			if cut != c.cut || len(res.Diagnostics) != 0 {
				t.Errorf("cut %q, want %q; %+v", cut, c.cut, res.Diagnostics)
			}
		})
	}

	// A runner that failed and ended itself could not start: what it wrote says why, not jk.
	for body, want := range map[string]int{"jest": 0, "jest\ntest/a.test.ts": 1} {
		reports := t.TempDir()
		write(t, reports, map[string]string{"1-1.owed": body})
		res, err := p.collect(context.Background(), protocol.CollectParams{Root: dir, Action: ta.ID, Member: ".", Format: ta.Reports[0].Format, Reports: []string{reports}, Failed: true})
		if err != nil || len(res.Cases) != want || len(res.Diagnostics) != 0 {
			t.Errorf("a failed run with %q: %+v (%v), want %d cases", body, res, err, want)
		}
	}

	files, _ := p.testRunFiles()
	if err := p.writeTestRun(); err != nil {
		t.Fatal(err)
	}
	// By its real path, as jkd names a workspace and node its files (macOS's /var is a link).
	proj, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write(t, proj, map[string]string{"package.json": `{"name":"app"}`, "test/helper.js": "module.exports = 1;\n",
		"test/a.test.js": "const {test} = require('node:test');\ntest('adds', () => process.exit(0));\ntest('red', () => { throw 1 });\n"})
	reports := t.TempDir()
	env := placeEnv(files, "", []string{runnerNode}, nil, true, nil)
	env["JK_NODE_TESTS"] = reports
	node(t, proj, env, "--test")
	found, _, _, err := reportFiles([]string{reports})
	if err != nil {
		t.Fatal(err)
	}
	res, err := collectReports("app", proj, proj, found, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Cases) != 0 || len(res.Diagnostics) != 1 || !strings.Contains(res.Diagnostics[0].Message, "node passed test/a.test.js, which uses node:test") {
		t.Errorf("%+v", res)
	}
}

// A runner that started and left no report is named, whether or not another one of the script wrote
// its own: the count is not of every test.
func TestCollectNamesTheSilentRunner(t *testing.T) {
	dir, p := relatedMember(t, "mocha && vitest run")
	ta := testOf(planTests(t, p, dir, nil))
	report := `<testsuites><testsuite name="test/a.test.ts"><testcase name="adds"/></testsuite></testsuites>`
	for _, c := range []struct {
		name  string
		files map[string]string
		said  string
	}{
		{"both reported", map[string]string{"1-1.run": "jest", "1-1.json": `{"testResults":[]}`, "2-2.run": "vitest", "2-2.xml": report}, ""},
		{"one of two", map[string]string{"1-1.run": "mocha", "2-2.run": "vitest", "2-2.xml": report}, "mocha ran too and wrote no report, so its cases are unknown"},
		{"the only one", map[string]string{"1-1.run": "vitest"}, "but vitest wrote no report, so its cases are unknown"},
		{"none jk knows", map[string]string{}, "but its runner wrote no report, so its cases are unknown"},
	} {
		t.Run(c.name, func(t *testing.T) {
			reports := t.TempDir()
			write(t, reports, c.files)
			res, err := p.collect(context.Background(), protocol.CollectParams{Root: dir, Action: ta.ID, Member: ".", Format: ta.Reports[0].Format, Reports: []string{reports}})
			if err != nil {
				t.Fatal(err)
			}
			said := ""
			for _, d := range res.Diagnostics {
				said += d.Message
			}
			if !strings.Contains(said, c.said) || (said == "") != (c.said == "") {
				t.Errorf("said %q, want %q", said, c.said)
			}
		})
	}
}

// What ends a runner's process is named only when the project's code did, not when the runner ends itself.
func TestWhoEndedTheRunner(t *testing.T) {
	p := cached(t)
	if err := p.writeTestRun(); err != nil {
		t.Fatal(err)
	}
	files, _ := p.testRunFiles()
	dir := t.TempDir()
	write(t, dir, map[string]string{
		"package.json": `{"name":"app"}`, "node_modules/jest/package.json": `{"name":"jest"}`,
		"node_modules/jest/bin/jest.js": `const own = process.exit; process.exit = (c) => own(c); if (process.argv[2] === "self") process.exit(1); require(process.cwd() + "/test/a b.js");`,
		"test/a b.js":                   "const stop = () => process.exit(3);\nstop();\n",
	})
	for arg, want := range map[string]cutRun{"self": {"jest", ""}, "code": {"jest", filepath.Join("test", "a b.js")}} {
		env := placeEnv(files, "", []string{runnerJest}, nil, false, nil)
		env["JK_NODE_TESTS"] = filepath.Join(t.TempDir(), "reports")
		if _, err := runNode(t, dir, env, "node_modules/jest/bin/jest.js", arg); err == nil {
			t.Error("the exit status is lost")
		}
		if _, _, cut, err := reportFiles([]string{env["JK_NODE_TESTS"]}); err != nil || !slices.Equal(cut, []cutRun{want}) {
			t.Errorf("%s: cut %+v (%v), want %+v", arg, cut, err, want)
		}
	}
}

// node --test --watch ends, with its report.
func TestNodeTestEndsThoughToldToWatch(t *testing.T) {
	p := cached(t)
	if err := p.writeTestRun(); err != nil {
		t.Fatal(err)
	}
	files, _ := p.testRunFiles()
	dir, reports := t.TempDir(), t.TempDir()
	write(t, dir, map[string]string{"package.json": `{"name":"app"}`, "a.test.js": "require('node:test').test('adds', () => {});\n"})
	env := placeEnv(files, "", []string{runnerNode}, nil, true, nil)
	env["JK_NODE_TESTS"] = reports
	node(t, dir, env, "--watch", "--test", "a.test.js")
	if found, _, cut, err := reportFiles([]string{reports}); err != nil || len(found) != 1 || len(cut) != 0 {
		t.Errorf("reports %v, cut %v (%v)", found, cut, err)
	}
}

// A script that nothing outside it can end is refused with the remedy, not run; what another command of
// the script ends is not. Vitest where jk cannot tell it to end has CI, as nothing else ends it.
func TestAScriptThatWatchesForEver(t *testing.T) {
	for _, c := range []struct {
		test, other string
		refused     string
		ci          bool
	}{
		{"bun test --watch", "", "bun test --watch", false},
		{"tsc && bun --watch test", "", "bun --watch test", false},
		{"npm run other", "bun test --watch", "bun test --watch", false},
		{"node --watch test.js", "", "node --watch test.js", false},
		{"node --test --watch", "", "", false},
		{"bun test", "", "", false},
		{"start-server-and-test other http://localhost:1 cypress", "node --watch server.js", "", false},
		{"node --watch server.js & jest", "", "", false},
		{"NODE_OPTIONS=--a vitest && tsc", "", "", true},
		{"npm run other", "NODE_OPTIONS=--a vitest", "", true},
		{"NODE_OPTIONS=--a vitest run && tsc", "", "", false},
		{"NODE_OPTIONS=--a vitest", "", "", false}, // --run follows it
		{"vitest", "", "", false},
	} {
		t.Run(c.test, func(t *testing.T) {
			dir := t.TempDir()
			b, _ := json.Marshal(map[string]any{"scripts": map[string]string{"test": c.test, "other": c.other}})
			write(t, dir, map[string]string{"package.json": string(b), "package-lock.json": "{}"})
			res := planTests(t, cached(t), dir, nil)
			said := ""
			for _, d := range res.Diagnostics {
				if d.Severity == protocol.SeverityError {
					said += d.Message
				}
			}
			ta := action(res, ".:node:test")
			if (said != "") != (c.refused != "") || !strings.Contains(said, c.refused) || (ta == nil) != (c.refused != "") {
				t.Fatalf("said %q, want %q; action %v", said, c.refused, ta)
			}
			if ta != nil && (ta.Run.Exec.Env["CI"] == "true") != c.ci {
				t.Errorf("CI %q", ta.Run.Exec.Env["CI"])
			}
		})
	}
}
