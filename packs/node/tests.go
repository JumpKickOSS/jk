package nodepack

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/treekey"
	"jumpkick.build/jk/packsdk"
	"jumpkick.build/jk/protocol"
)

// Test runners the pack knows by the test script's text.
const (
	runnerVitest  = "vitest"
	runnerJest    = "jest"
	runnerNode    = "node --test"
	runnerMocha   = "mocha"
	runnerAngular = "ng test" // Angular's Vitest builder (@angular/build:unit-test)
)

// nodeTests finds Node's own runner in a script: node, its options, --test among them.
var nodeTests = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`(^|[\s;&|(/])node(\.exe)?(\s+-\S+)*\s+--test(\s|$|[;&|)])`)
})

// detectRunners are the test runners the script runs, none for one the pack does not know (whose
// exit status alone decides).
func detectRunners(m *member, text string) []string {
	var out []string
	for _, r := range []struct {
		name string
		runs bool
	}{
		{runnerVitest, scriptRuns(text, "vitest")},
		{runnerJest, scriptRuns(text, "jest")},
		{runnerAngular, strings.Contains(text, "ng test") && angularUnitTest(m.dir)},
		{runnerNode, nodeTests().MatchString(text)},
		{runnerMocha, scriptRuns(text, "mocha")},
	} {
		if r.runs {
			out = append(out, r.name)
		}
	}
	return out
}

// selectingRunner is the runner jk test -S asks within the script: the only one it runs, "" for a
// runner that takes no selection from the pack and for a script of several, one of which would
// take another's test files for its own.
func selectingRunner(runners []string) string {
	if len(runners) == 1 && slices.Contains([]string{runnerVitest, runnerJest, runnerNode}, runners[0]) {
		return runners[0]
	}
	return ""
}

// scriptRuns reports whether a script's text runs the command word (a word of its own, not
// part of another: "jest" is not "jest-puppeteer-setup").
func scriptRuns(text, word string) bool {
	for _, f := range strings.FieldsFunc(text, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '&' || r == ';' || r == '|' || r == '(' || r == ')'
	}) {
		if f == word || strings.HasSuffix(f, "/"+word) {
			return true
		}
	}
	return false
}

// packageScripts finds a script's command that runs the scripts of a workspace's packages.
var packageScripts = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`(^|[\s;&|(/])((turbo|nx|lerna|moon|rush|wsrun|wireit)(\s|$)|(npm|pnpm|yarn|bun)(\s[^;&|]*)?\s(-r|--recursive|--filter\S*|-F|-ws?|--workspaces?\S*|workspaces?|-C|--cwd|--prefix)(=|\s|$))`)
})

// runsTests reports whether jk test runs the member's test script. A workspace root's is run too (its
// Vitest projects, its Mocha over every package), but one that only has the packages run their own,
// which jk does: one that starts such a command, and itself no runner jk knows.
func (p *Pack) runsTests(root string, m *member) bool {
	script := m.testScript()
	text := m.pj.Scripts[script]
	if m.cfg.Test != "" || !m.root {
		return m.cfg.Test != "" || text != ""
	}
	text = m.scriptText(script)
	if text == "" || len(detectRunners(m, text)) > 0 || !packageScripts().MatchString(text) {
		return text != ""
	}
	return !slices.ContainsFunc(p.members.In(root), func(u *member) bool {
		return !u.root && osfile.Holds(m.dir, u.dir) && p.runsTests(root, u)
	})
}

// unitScript is the script a package without a "test" keeps its unit tests in (create-vue's).
const unitScript = "test:unit"

// testScript is the script the member's tests run: [node] test, else "test", else unitScript where a
// runner jk knows is in it, and nothing that has it go on for ever: what it runs is then as sure as
// under the name "test".
func (m *member) testScript() string {
	if m.cfg.Test != "" {
		return m.cfg.Test
	}
	if text := m.pj.Scripts["test"]; text == "" || placeholder(text) {
		if unit := m.pj.Scripts[unitScript]; len(detectRunners(m, unit)) > 0 && !goesOn().MatchString(unit) {
			return unitScript
		}
	}
	return "test"
}

// placeholder reports whether a test script is the one npm init writes, which only says there is none.
func placeholder(text string) bool { return strings.Contains(text, "no test specified") }

var (
	// goesOn finds what keeps a runner waiting for the next edit, or serving a page.
	goesOn = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(^|\s)(--?w(atch)?(All)?(=true)?|watch|dev|--ui|--inspect\S*)(\s|$)`)
	})
	// testNamed finds the name of a script that says it tests.
	testNamed = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`(?i)(^|[:_.-])(tests?|specs?|e2e|unit)([:_.-]|$)`) })
)

// notTested says that the member, of which no script is run as its tests, has some that look like
// tests, and the setting that runs one; nil when none does. Tests of a runner jk knows are the person's
// to see on every build, which is green without them; others (a browser's, say, which want a server)
// when they ask for the tests.
func (p *Pack) notTested(m *member, pc *planCtx) *protocol.Diagnostic {
	if text := m.pj.Scripts[m.testScript()]; text != "" && !placeholder(text) {
		return nil
	}
	d := &protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: codeNoTestRan}
	if m.ownTest {
		d.Message = fmt.Sprintf("%s: no test runs: [node] test in jk.toml names %q, and package.json has no such script", m.label, m.cfg.Test)
		return d
	}
	var known, others []string
	for _, s := range slices.Sorted(maps.Keys(m.pj.Scripts)) {
		text := m.pj.Scripts[s]
		switch {
		case s == "test" || goesOn().MatchString(text) || m.root && packageScripts().MatchString(text):
		case len(detectRunners(m, text)) > 0:
			known = append(known, s)
		case testNamed().MatchString(s):
			others = append(others, s)
		}
	}
	found := append(known, others...)
	if len(found) == 0 {
		return nil
	}
	if len(known) == 0 && pc.verb != "test" {
		d.Severity, d.Code = protocol.SeverityInfo, "node:test"
	}
	var named []string
	for _, s := range found[:min(len(found), 3)] {
		named = append(named, fmt.Sprintf("%q (%s)", s, clip(m.pj.Scripts[s], 60)))
	}
	list := strings.Join(named, ", ")
	if n := len(found) - len(named); n > 0 {
		list += fmt.Sprintf(" and %d more", n)
	}
	file := "jk.toml"
	if m.id != protocol.RootMember {
		file = m.id + "/jk.toml"
	}
	d.Message = fmt.Sprintf("%s: no test runs: package.json has no \"test\" script, and jk does not run %s. To have one run as its tests: [node] test = %q in %s",
		m.label, list, found[0], file)
	return d
}

// noBuild are commands of a script that build nothing: they set a build up or clear its output.
var noBuild = []string{"rm", "rimraf", "del", "del-cli", "shx", "mkdir", "mkdirp", "echo", "cd", "exit", "true"}

// buildName finds the script "build" named to a command that runs the packages' scripts: turbo run
// build, npm run build -ws, nx run-many -t build, moon run :build.
var buildName = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`(^|[\s=:,"'^])build($|[\s,"'])`) })

// buildsPackages reads a workspace root's script by its commands, those of the root's other scripts it
// runs among them: calls says that one has the packages run their own build scripts, which jk runs
// itself, and own that one does work of its own (tsc -b, a bundler, a program), which no package's
// script does.
func (m *member) buildsPackages(script string) (own, calls bool) {
	seen := map[string]bool{script: true}
	var read func(text string)
	read = func(text string) {
		inside := false // after cd: a package's script is run by its name alone
		for _, c := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune("&|;()\n", r) }) {
			words := strings.Fields(strings.NewReplacer(`"`, " ", "'", " ").Replace(c))
			for len(words) > 0 && (assignment().MatchString(words[0]) || slices.Contains([]string{"cross-env", "npx", "corepack"}, words[0])) {
				words = words[1:]
			}
			if len(words) == 0 {
				continue
			}
			manager := slices.Contains(managers, words[0])
			switch {
			case slices.Contains(noBuild, words[0]) || slices.Contains(words, "--noEmit"):
				inside = inside || words[0] == "cd"
				continue
			case !slices.Contains(words, "exec") && (packageScripts().MatchString(c) || manager && inside) && (buildName().MatchString(c) || words[0] == "wireit"):
				calls = true
				continue
			}
			// The root's own scripts it runs: npm run x, run-s x "y:*", concurrently "npm:x".
			var runs []string
			if manager || slices.Contains([]string{"run-s", "run-p", "npm-run-all", "npm-run-all2", "concurrently"}, words[0]) {
				for _, w := range words[1:] {
					w = strings.TrimPrefix(w, "npm:")
					for _, s := range slices.Sorted(maps.Keys(m.pj.Scripts)) {
						if ok, _ := path.Match(w, s); ok || w == s {
							runs = append(runs, s)
						}
					}
				}
			}
			if len(runs) == 0 {
				own = true
			}
			for _, s := range runs {
				if !seen[s] {
					seen[s] = true
					read(m.pj.Scripts[s])
				}
			}
		}
	}
	read(m.pj.Scripts[script])
	return own, calls
}

// rootBuild says that the build script of a workspace's root m, which no [node] build names, is not
// run: context where the packages' own scripts do what it does, a warning with the remedy where it
// builds packages that have none. ok is false when jk test has nothing to say: no package's entry
// waits for the build.
func (p *Pack) rootBuild(m *member, pc *planCtx) (_ protocol.Diagnostic, ok bool) {
	script := m.buildScript()
	var idle, waits []string // the packages no script builds, and those of them whose entries are built
	for _, u := range p.members.In(pc.root) {
		if u.installer != m.id || u.id == m.id {
			continue
		}
		if _, ok := u.pj.Scripts[u.buildScript()]; ok {
			continue
		}
		idle = append(idle, u.label)
		if u.entersBuilt() {
			waits = append(waits, u.label)
		}
	}
	own, calls := m.buildsPackages(script)
	if calls || pc.verb == "test" {
		idle = waits
	}
	if !own || len(idle) == 0 {
		return protocol.Diagnostic{Severity: protocol.SeverityInfo, Code: "node:build",
			Message: fmt.Sprintf("%s: the workspace root's %q script is not run: jk builds each of its packages with its own scripts ([node] build in the root jk.toml runs it)", m.label, script)}, pc.verb != "test"
	}
	slices.Sort(idle)
	names := strings.Join(idle, ", ")
	if len(idle) > 4 {
		names = strings.Join(idle[:3], ", ") + fmt.Sprintf(" and %d more", len(idle)-3)
	}
	file := "the root jk.toml"
	if m.id != protocol.RootMember {
		file = m.id + "/jk.toml"
	}
	return protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: codeNotBuilt, Data: packsdk.MustJSON(map[string][]string{"members": idle}),
		Message: fmt.Sprintf("%s: nothing builds %s: no %q script there, and jk does not run the workspace root's (%s). To have it run: [node] build = %q in %s",
			m.label, names, script, clip(m.pj.Scripts[script], 80), script, file)}, true
}

// clip is text cut to n characters.
func clip(text string, n int) string {
	if r := []rune(text); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return text
}

// wholeTree is a workspace's root as its test script sees it: every package's sources are its own, and
// a test file is but one of a package that runs its own tests.
func (p *Pack) wholeTree(root string, m *member) *member {
	whole := *m
	whole.whole, whole.nested = p.excludesBelow(root, m.dir), nil
	for _, n := range m.nested {
		if u := p.memberAt(root, filepath.Join(m.dir, filepath.FromSlash(n))); u != nil && u.id != m.id && p.runsTests(root, u) {
			whole.nested = append(whole.nested, n)
		}
	}
	return &whole
}

// singleCommand is the script's words when it is one command line jk may run in its stead
// (no &&, ;, |, redirection or variable), else nil.
func singleCommand(text string) []string {
	if strings.ContainsAny(text, "&;|<>$`\"'\\(){}") {
		return nil
	}
	return strings.Fields(text)
}

// relatedMax is the most changed files a run asks its runner's related mode about; more, and the
// whole suite runs.
const relatedMax = 64

// testAction runs the test script as it is written, when the package has one that is not npm's
// placeholder. The runners in it, wherever they stand (in a script it runs, too), write reports the pack
// collects (testrun.go); a runner the pack does not know leaves the exit status alone to decide. jk test -S selects test
// files and names where the runner takes them; otherwise, after a passing run, an edit runs only
// the tests the runner's own related mode finds for the files changed since (Vitest's related,
// Jest's --findRelatedTests).
func (p *Pack) testAction(m *member, pc *planCtx, pm pmTool, prefix string, inputs []protocol.Input, env map[string]string) (*protocol.Action, []protocol.Diagnostic, []string) {
	a, diags, applied, pend := p.testRun(m, pc, pm, prefix, inputs, env)
	p.setPending(pc.root, m.id+":node:test", pend)
	return a, diags, applied
}

// testRun is testAction's decision, which records nothing: the action, and what its pass would
// record as the member's last (nil for a selection, whose pass is not the suite's).
func (p *Pack) testRun(m *member, pc *planCtx, pm pmTool, prefix string, inputs []protocol.Input, env map[string]string) (*protocol.Action, []protocol.Diagnostic, []string, *pendingPass) {
	var pend *pendingPass
	script := m.testScript()
	w := pc.want
	pc.tested = true
	text, ok := m.pj.Scripts[script]
	if !ok || placeholder(text) {
		return nil, nil, nil, nil
	}
	if c := m.waitsForEdits(script); c != "" {
		return nil, []protocol.Diagnostic{{Severity: protocol.SeverityError, Code: "node:plan", Location: &protocol.Location{File: filepath.Join(m.dir, filePackageJSON)},
			Message: fmt.Sprintf("%s: its test script (%s) would never end: %q runs the tests again on every edit. Take the option out, or name a script that ends: [node] test in jk.toml", m.label, text, c)}}, nil, nil
	}
	for _, c := range w.containers {
		if len(m.selectedFiles(pc.root, []string{c})) > 0 {
			pc.matched[c] = true
		}
	}
	runners := detectRunners(m, text)
	runner := selectingRunner(runners)
	place, why := p.placement(text, runners)
	env = m.testEnv(env, pc.env, place)
	var diags []protocol.Diagnostic
	applied := slices.Clone(w.applied)
	a := &protocol.Action{
		ID: prefix + "test", Member: m.id, Kind: KindTest, Label: pmLabel(m.manager, script), Stage: "test",
		Toolchain: pc.tokens[m.id],
		Inputs:    inputs,
		Key: protocol.KeyMaterial{Version: keyVersion, Material: append([]protocol.KeyItem{
			packsdk.Value("script", script), packsdk.Value("command", text), packsdk.Value("manager", pm.identity)}, pc.scriptKeys...)},
	}
	if why != "" {
		diags = append(diags, protocol.Diagnostic{Severity: protocol.SeverityNotice, Code: codeNoReport, Message: m.label + ": " + why})
	}
	var extra []string    // what the runner is given beside its reporter
	var exec []string     // the runner run directly in the script's stead (related mode)
	var selected []string // test files or names, keyed
	if len(w.containers) > 0 || len(w.cases) > 0 {
		files := m.selectedFiles(pc.root, w.containers)
		if len(w.containers) > 0 && len(files) == 0 {
			return nil, nil, nil, nil // the selection names none of this member's tests
		}
		if runner == "" || place == placeNone {
			diags = append(diags, protocol.Diagnostic{Severity: protocol.SeverityInfo, Code: "node:select",
				Message: fmt.Sprintf("%s: jk test cannot select within its test script (%s), so its tests are not run; run jk test without -S to run them all", m.label, text)})
			return nil, diags, nil, nil
		}
		names := caseNames(runner, w.cases)
		switch runner {
		case runnerVitest:
			extra = append(extra, files...)
			if names != "" {
				extra = append(extra, "-t", names)
			}
		case runnerJest:
			for _, f := range files {
				extra = append(extra, regexp.QuoteMeta(f))
			}
			if names != "" {
				extra = append(extra, "-t", names)
			}
		case runnerNode:
			if names != "" {
				extra = append(extra, "--test-name-pattern="+names)
			}
			extra = append(extra, nodeTestFiles(m.dir, files)...)
		}
		if runner != runnerNode && len(shellWords(text)) == 0 {
			// Of a script that starts its runner more than once, each run takes the selection, and one
			// that holds none of it has nothing to fail.
			extra = append(extra, "--passWithNoTests")
		}
		selected = append(append(selected, files...), w.cases...)
		if len(w.containers) > 0 {
			applied = append(applied, protocol.TestSelectionContainers)
		}
		if len(w.cases) > 0 {
			applied = append(applied, protocol.TestSelectionCases)
		}
	} else if changed, why := p.relatedFiles(m, pc, pm, runner, place, text, inputs, &pend); len(changed) > 0 {
		switch runner {
		case runnerVitest:
			// vitest related <files> --run, then the script's own flags; "--" before the files
			// would make Vitest find no changed file.
			words := singleCommand(text)
			exec = append(append([]string{"related"}, changed...), "--run")
			exec = append(exec, slices.DeleteFunc(words[1:], func(w string) bool { return w == "run" || w == "watch" || w == "dev" })...)
		case runnerJest:
			// Files no test imports are no failure: the last pass stands for every test (collect).
			extra = append(extra, "--passWithNoTests", "--findRelatedTests")
			extra = append(extra, changed...)
		}
		// Keyed as the whole suite: the run's results carry the other tests from the last pass
		// (collect), so its pass stands for the suite on these sources and the next build with
		// nothing changed replays it rather than run the whole suite again.
		shown := strings.Join(changed, ", ")
		if len(changed) > 3 {
			shown = strings.Join(changed[:3], ", ") + fmt.Sprintf(" and %d more", len(changed)-3)
		}
		diags = append(diags, protocol.Diagnostic{Severity: protocol.SeverityInfo, Code: "node:related",
			Message: fmt.Sprintf("%s: %s ran the tests related to %d file(s) changed since the last passing run (%s); the rest passed then (jk test --rerun runs them all)", m.label, runner, len(changed), shown)})
	} else if why != "" {
		diags = append(diags, protocol.Diagnostic{Severity: protocol.SeverityInfo, Code: "node:related", Message: m.label + ": the whole suite runs: " + why})
	}
	if len(selected) > 0 {
		a.Key.Material = append(a.Key.Material, packsdk.Value("selection", strings.Join(selected, "\n")))
	}
	argv := append(slices.Clone(pm.argv), m.manager.runArgs(script, place.args(runner, text, extra))...)
	if exec != nil {
		bin := singleCommand(text)[0]
		argv = append(slices.Clone(pm.argv), m.manager.execArgs(bin, append(exec, place.args(runner, text+" --run", nil)...))...)
	}
	a.Run = protocol.Run{Exec: &protocol.Exec{Argv: argv, Env: env, Chatter: scriptChatter}}
	if place == placeNone {
		// No report: the exit status alone decides, and a pass is kept like any action's.
		return a, diags, nil, nil
	}
	own := pc.env[nodeOptions]
	if place == placeInside {
		dir, digest := p.testRunFiles()
		maps.Copy(env, placeEnv(dir, own, runners, extra, m.reportsNodeTests(), m.watchers(pc.env)))
		a.Key.Material = append(a.Key.Material, packsdk.Value("placed", digest))
	}
	format := ReportTests + pend.mark()
	if len(selected) > 0 {
		format += "+" + markSelection
	}
	a.Outputs = []protocol.OutputDecl{{Name: "report", Path: "node-test-reports", Kind: "dir", Optional: true}}
	a.Reports = []protocol.Report{{Output: "report", Format: format}}
	a.Tests = &protocol.TestReporting{Results: "native"}
	if len(selected) > 0 {
		// The whole suite under the same request: what a red selection holds red.
		whole := *pc
		whole.want.containers, whole.want.cases = nil, nil
		a.Tests.Whole, _, _, _ = p.testRun(m, &whole, pm, prefix, inputs, env)
	}
	return a, diags, applied, pend
}

// A test script ends after one run (testrun/place.cjs tells each runner so). watchingTest are the tools
// whose test command cannot be told but by CI, without which they add a --watch of their own
// (react-scripts test and what wraps it).
var watchingTest = []string{"react-scripts", "react-app-rewired", "craco", "razzle"}

// watches reports whether the member's tests are a watchingTest tool's, in a job that is no CI's.
func (m *member) watches(jobEnv map[string]string) bool {
	return jobEnv[ciEnv] == "" && slices.ContainsFunc(watchingTest, m.names)
}

// watchers says of the tools that start a runner themselves what place.cjs has them do: jk runs a
// watchingTest tool in CI's way only to have it end, so it writes a new test's snapshots all the same;
// and Angular's builder for Karma (ng: false) takes no reporter of jk's, and watches unless told.
func (m *member) watchers(jobEnv map[string]string) map[string]any {
	out := map[string]any{}
	if m.watches(jobEnv) {
		out["react-scripts"] = []string{"--ci=false"}
	}
	if b, err := os.ReadFile(filepath.Join(m.dir, "angular.json")); err == nil && bytes.Contains(b, []byte(`:karma"`)) {
		out["ng"] = false
	}
	return out
}

// scriptText is a script's text and that of each other script of the member it runs, in whatever way it
// names them.
func (m *member) scriptText(script string) string {
	all := m.pj.Scripts[script]
	for seen, text := map[string]bool{script: true}, all; text != ""; all += text {
		more := ""
		for _, w := range strings.Fields(quotedText().ReplaceAllString(text, " ")) {
			if s, ok := m.pj.Scripts[w]; ok && !seen[w] {
				seen[w] = true
				more += " && " + s
			}
		}
		text = more
	}
	return all
}

// beyondReach reports whether the script starts Vitest where place.cjs does not go with it: it sets
// Node's options itself, or runs it on Bun.
func beyondReach(text string) bool {
	return scriptRuns(text, "vitest") && !endsItself().MatchString(text) && (setsNodeOptions().MatchString(text) || strings.Contains(text, "--bun"))
}

var (
	// forEver finds a run that nothing outside it can end: Bun's own test runner and a plain node take no
	// word against the --watch before it.
	forEver = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^(bun\s(.*\s)?(--watch|--hot)|node\s+(-\S+\s+)*--watch(-path\S*)?)(\s|$)`)
	})
	runsScript = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^(?:npm|pnpm|yarn|bun)\s+(?:run\s+|run-script\s+)?([^\s-]\S*)`)
	})
)

// waitsForEdits is the command of the member's test script that waits for the next edit for ever, "" for
// none: one that the script itself waits for, or a script it runs. What runs beside another (&, a pipe, a
// tool that starts a server for the tests) is that one's to end.
func (m *member) waitsForEdits(script string) string {
	seen := map[string]bool{}
	var in func(script string) string
	in = func(script string) string {
		seen[script] = true
		text := strings.NewReplacer("&&", ";", "||", ";", "\n", ";").Replace(quotedText().ReplaceAllString(m.pj.Scripts[script], "Q"))
		for _, c := range strings.Split(text, ";") {
			words := strings.Fields(c)
			for len(words) > 0 && (assignment().MatchString(words[0]) || slices.Contains([]string{"cross-env", "npx"}, words[0])) {
				words = words[1:]
			}
			c = strings.Join(words, " ")
			if strings.ContainsAny(c, "&|") {
				continue
			}
			if forEver().MatchString(c) && !nodeTests().MatchString(c) { // node --test ends: place.cjs
				return c
			}
			if r := runsScript().FindStringSubmatch(c); r != nil && !seen[r[1]] && m.pj.Scripts[r[1]] != "" {
				if c := in(r[1]); c != "" {
					return c
				}
			}
		}
		return ""
	}
	return in(script)
}

// names reports whether a script of the member's names the tool.
func (m *member) names(tool string) bool {
	return slices.ContainsFunc(slices.Collect(maps.Values(m.pj.Scripts)), func(text string) bool { return strings.Contains(text, tool) })
}

// testEnv is the environment of the member's test script, env being its other scripts' and jobEnv the
// job's: CI is there only when it is in the job's, as when the person runs the script, so a runner
// writes the snapshots a new test has. jk sets it for what would watch without it and cannot be told
// otherwise: a watchingTest tool, which place.cjs has write them, and a Vitest beyondReach. Playwright's
// report of a failure is not served, which would never end.
func (m *member) testEnv(env, jobEnv map[string]string, place placement) map[string]string {
	out := make(map[string]string, len(env))
	maps.Copy(out, env)
	delete(out, ciEnv)
	if m.watches(jobEnv) || place != placeAfter && jobEnv[ciEnv] == "" && beyondReach(m.scriptText(m.testScript())) {
		out[ciEnv] = "true"
	}
	if m.names("playwright") {
		out["PLAYWRIGHT_HTML_OPEN"], out["PW_TEST_HTML_REPORT_OPEN"] = "never", "never"
	}
	return out
}

// selectedFiles are jk test -S's containers that are files or directories of the member, relative
// to it: a path from the member's directory, else from the workspace root.
func (m *member) selectedFiles(root string, containers []string) []string {
	var out []string
	for _, c := range containers {
		c = filepath.FromSlash(strings.TrimSuffix(c, "/"))
		for _, base := range []string{m.dir, root} {
			if base == "" {
				continue
			}
			abs := c
			if !filepath.IsAbs(c) {
				abs = filepath.Join(base, c)
			}
			if _, err := os.Stat(abs); err != nil || !osfile.Holds(m.dir, abs) || m.inNested(abs) {
				continue
			}
			rel, _ := filepath.Rel(m.dir, abs)
			if rel = filepath.ToSlash(rel); rel != "." && !slices.Contains(out, rel) {
				out = append(out, rel)
			}
			break
		}
	}
	return out
}

// nodeTestFiles are the arguments node --test takes for selected files and directories: a file as
// it is, a directory as the globs of node --test's own default patterns below it (node --test
// runs a directory argument as a test file, and fails it). Inside a directory named test every
// script file is a test, as the default pattern **/test/**/* has it.
func nodeTestFiles(dir string, files []string) []string {
	const exts = "{cjs,mjs,js,cts,mts,ts}"
	var out []string
	for _, f := range files {
		if fi, err := os.Stat(filepath.Join(dir, filepath.FromSlash(f))); err != nil || !fi.IsDir() {
			out = append(out, f)
			continue
		}
		if slices.Contains(strings.Split(f, "/"), "test") {
			out = append(out, f+"/**/*."+exts)
			continue
		}
		for _, p := range []string{"*.test.", "*-test.", "*_test.", "test-*.", "test.", "test/**/*."} {
			out = append(out, f+"/**/"+p+exts)
		}
	}
	return out
}

// inNested reports whether abs is inside another member nested in this one: that member's file,
// not this one's.
func (m *member) inNested(abs string) bool {
	for _, n := range m.nested {
		if osfile.Holds(filepath.Join(m.dir, filepath.FromSlash(n)), abs) {
			return true
		}
	}
	return false
}

// caseNames is the pattern the runner takes for jk test -S's cases ("" for none): any of them,
// each matched as written. A case is named as the pack collects it: Vitest's and Jest's joined
// with " > " from their describe blocks, node --test's by its own name. Vitest and Jest match a
// case's blocks and title joined with spaces, so each " > " stands for one, or for itself in a
// title that holds it; node --test matches a test's
// own name (and, from Node 22, its blocks' and its own joined with spaces).
func caseNames(runner string, cases []string) string {
	var qs []string
	for _, c := range cases {
		q := regexp.QuoteMeta(c)
		if runner == runnerJest || runner == runnerVitest {
			q = strings.ReplaceAll(q, " > ", "(?: > | )")
		}
		qs = append(qs, q)
	}
	return strings.Join(qs, "|")
}

// selectFunc is how a failed case of a member is selected again, from its test file (absolute,
// or relative to the member's directory) and its case name ("" for the file whole).
type selectFunc func(file, cs string) *protocol.TestSelector

// testRunner is the runner jk test -S asks within the member's test script (selectingRunner).
func (m *member) testRunner() string {
	text, ok := m.pj.Scripts[m.testScript()]
	if !ok {
		return ""
	}
	runner := selectingRunner(detectRunners(m, text))
	if runner != "" && placeable(text, runner) == placeNone {
		return ""
	}
	return runner
}

// selector is how jk test -S (and the build tool's tests) runs a failed case of the member again:
// its test file as a path from the workspace root, which selectedFiles takes, and its name where
// the runner selects a case by name. The zero selector says no selection reaches it: a runner the
// pack does not select within (Angular's builder, Mocha, one it does not know), a file it cannot
// find or that a selector cannot spell (a ',' separates selectors, a '#' a container from its case).
func (m *member) selector(root, runner, file, cs string) *protocol.TestSelector {
	switch runner {
	case runnerVitest, runnerJest, runnerNode:
	default:
		return &protocol.TestSelector{}
	}
	abs := filepath.FromSlash(file)
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(m.dir, abs)
	} else if !osfile.Holds(m.dir, abs) {
		// A runner may name the file by its real path (macOS's /private/var for /var).
		if real, err := osfile.EvalLinks(m.dir); err == nil && osfile.Holds(real, abs) {
			r, _ := filepath.Rel(real, abs)
			abs = filepath.Join(m.dir, r)
		}
	}
	if fi, err := os.Stat(abs); err != nil || !fi.Mode().IsRegular() || !osfile.Holds(m.dir, abs) || (m.whole == nil && m.inNested(abs)) {
		return &protocol.TestSelector{}
	}
	base := m.dir
	if root != "" {
		base = root
	}
	rel, ok := osfile.Below(base, abs)
	if !ok {
		return &protocol.TestSelector{}
	}
	rel = filepath.ToSlash(rel)
	if strings.ContainsAny(rel, ",#") || strings.TrimSpace(rel) != rel {
		return &protocol.TestSelector{}
	}
	if strings.Contains(cs, ",") || strings.TrimSpace(cs) != cs {
		cs = "" // not one selector: the file whole
	}
	return &protocol.TestSelector{Container: rel, Case: cs}
}

// pendingPass is a planned test action's source snapshot, recorded as the member's last pass
// when its run passes.
type pendingPass struct {
	file    string // the state file
	snap    snapshot
	related bool // the run asks the runner's related mode: the last pass's other tests carry over
}

// Marks of the report format of a run whose pass is recorded, before what it ran on (mark).
const (
	markSuite   = "+suite-"
	markRelated = "+related-"
	// markSelection ends the format of a jk test -S run, whose pass is not recorded.
	markSelection = "selection"
)

// mark follows the report format of the run pp is recorded for, "" for none: it says whether the
// run asks the runner's related mode, and names the sources it was planned on. collect records a
// pass only for the run that was planned with it: a selection's has none, and the run of an
// earlier plan (two jobs of one workspace) has another's.
func (pp *pendingPass) mark() string {
	if pp == nil {
		return ""
	}
	d := strings.TrimPrefix(pp.snap.digest(), "sha256:")[:16]
	if pp.related {
		return markRelated + d
	}
	return markSuite + d
}

// lastPass is a member's last passing run: the sources it ran on and its results, which a run of
// only the related tests carries over for the tests it did not run (their outcome replayed from
// the run that had them). Outputs and messages are not kept: every result passed.
type lastPass struct {
	Snap       snapshot                       `json:"snap"`
	At         int64                          `json:"at"`     // when it settled (Unix ms)
	Report     string                         `json:"report"` // its reports' digest (reportDigest)
	Cases      []protocol.TestResult          `json:"cases,omitempty"`
	Containers []protocol.TestContainerResult `json:"containers,omitempty"`
}

// snapshot is a member's source files by member-relative path, each its content digest, the
// files it reads outside its directory (outsideReads) by absolute path after outsideMark, and
// what else its tests run on (suiteContext) by its name after contextMark.
type snapshot map[string]string

// contextMark starts the name of what a suite runs on beside files.
const contextMark = ":"

// outsideMark starts the name of a snapshot's file outside the member.
const outsideMark = "//"

// relatedConfig are files whose change reaches tests no import graph shows: the whole suite runs.
var relatedConfig = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`(^|/)(package\.json|package-lock\.json|npm-shrinkwrap\.json|pnpm-lock\.yaml|yarn\.lock|bun\.lockb?|[^/]*\.config\.[cm]?[jt]s|tsconfig[^/]*\.json|jsconfig\.json|babel\.config\.[^/]*|\.babelrc[^/]*|\.env[^/]*|[^/]*setup[^/]*\.[cm]?[jt]sx?)$`)
})

// relatedCode are the files a runner's related mode traces through imports: programs. A JSON file
// or a stylesheet may be imported too, but a test may as well read it as a file, which no import shows.
var relatedCode = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`\.(?:[cm]?[jt]sx?|vue|svelte|astro)$`) })

// relatedFiles are the files changed since the member's last passing run, when its runner has a
// related mode jk may ask (and why not, when it may but the whole suite runs). pend is what the
// run's pass records, nothing for a runner with no such mode: no later run would read it.
func (p *Pack) relatedFiles(m *member, pc *planCtx, pm pmTool, runner string, place placement, text string, inputs []protocol.Input, pend **pendingPass) ([]string, string) {
	dir := p.ownDir()
	if dir == "" || place == placeNone || m.whole == nil && len(m.nested) > 0 {
		return nil, "" // its tests read what they like of the members in its directory
	}
	switch runner {
	case runnerVitest:
		if w := singleCommand(text); len(w) == 0 || w[0] != "vitest" || (len(w) > 1 && !strings.HasPrefix(w[1], "-") && w[1] != "run" && w[1] != "watch" && w[1] != "dev") {
			return nil, ""
		}
	case runnerJest:
	default:
		return nil, ""
	}
	state := stateFile(dir, m.dir)
	now := p.takeSnapshot(pc, m, pc.outside[m.id])
	if r := p.builtRoot(pc.root, m); r != nil {
		// The root's build comes first, and may make anything of anything there.
		own, _ := relIn(r.dir, m.dir)
		for rel, sum := range pc.treeSnapshot(sourceTree{dir: r.dir, exclude: p.excludesBelow(pc.root, r.dir)}) {
			if !strings.HasPrefix(rel, own+"/") {
				now[outsideMark+filepath.ToSlash(r.dir)+"/"+rel] = sum
			}
		}
	}
	p.suiteContext(now, m, pc, pm, text, inputs)
	*pend = &pendingPass{file: state, snap: now}
	lp := readLastPass(state)
	if lp == nil || (pc.req != nil && (pc.req.RerunTests || pc.req.Force)) {
		return nil, ""
	}
	last := lp.Snap
	var changed []string
	for f, d := range now {
		if last[f] != d {
			changed = append(changed, f)
		}
	}
	for f := range last {
		if _, ok := now[f]; !ok {
			return nil, strings.TrimPrefix(strings.TrimPrefix(f, outsideMark), contextMark) + " was removed since the last passing run"
		}
	}
	sort.Strings(changed)
	if len(changed) == 0 {
		return nil, ""
	}
	if len(changed) > relatedMax {
		return nil, fmt.Sprintf("%d files changed since the last passing run", len(changed))
	}
	for _, f := range changed {
		if name, ok := strings.CutPrefix(f, contextMark); ok {
			return nil, name + " changed since the last passing run"
		}
		if name, ok := strings.CutPrefix(f, outsideMark); ok {
			return nil, name + " changed, outside the package"
		}
		if relatedConfig().MatchString(f) || !relatedCode().MatchString(f) {
			return nil, f + " changed, which no import reaches"
		}
		if u := p.memberAt(pc.root, filepath.Join(m.dir, filepath.FromSlash(f))); m.whole != nil && u != nil && u.id != m.id && (u.hasBuild() || p.builtRoot(pc.root, u) != nil) {
			return nil, f + " changed, in a package whose tests may read what it builds"
		}
	}
	if f := p.namesBuilt(pc.root, m, now); f != "" {
		return nil, f + " names what the package's build writes, which no import leads through to its sources"
	}
	(*pend).related = true
	return changed, ""
}

// namesBuilt is a file of the member's that names the output of its build, or its package by its own
// name, whose entries lead there; "" for none. The tests a runner relates to a source are those that import it,
// not those that read what is built from it.
func (p *Pack) namesBuilt(root string, m *member, files snapshot) string {
	out := p.written(root, m)
	if out == "" {
		return ""
	}
	first, _, _ := strings.Cut(out, "/")
	named := `["'\x60/]` + regexp.QuoteMeta(first) + `(?:["'\x60/]|$)`
	if m.pj.Name != "" {
		named += `|["'\x60]` + regexp.QuoteMeta(m.pj.Name) + `["'\x60/]`
	}
	re := regexp.MustCompile(named)
	for _, f := range slices.Sorted(maps.Keys(files)) {
		if strings.HasPrefix(f, outsideMark) || strings.HasPrefix(f, contextMark) || !relatedCode().MatchString(f) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(m.dir, filepath.FromSlash(f)))
		if err != nil {
			return f // gone, or not to be read: nothing says that it does not
		}
		// A configuration names the output to leave it out; one that gives it another name leads there.
		if relatedConfig().MatchString(f) && !bytes.Contains(b, []byte("alias")) {
			continue
		}
		if re.Match(b) {
			return f
		}
	}
	// "imports" of its package.json lead its own files there under a name of their own (#lib).
	if slices.ContainsFunc(jsonStrings(m.pj.Imports), func(e string) bool { return strings.HasPrefix(path.Clean(e)+"/", first+"/") }) {
		return filePackageJSON
	}
	return ""
}

// suiteContext adds to the snapshot what the member's suite is keyed on beside files: the Node it
// and the packages it uses run on, the packages installed (what decides them: installAction), the
// script and the package manager, and the job's environment (scriptKeys). The
// tests a runner relates to an edit say nothing of a change of one, so it runs the whole suite.
func (p *Pack) suiteContext(s snapshot, m *member, pc *planCtx, pm pmTool, text string, inputs []protocol.Input) {
	add := func(name string, v any) {
		b, _ := json.Marshal(v)
		sum := sha256.Sum256(b)
		s[contextMark+name] = hex.EncodeToString(sum[:])
	}
	add("the test script or its package manager", []string{text, pm.identity})
	nodes := []string{pc.tokens[m.id]}
	for _, k := range pc.scriptKeys {
		add(k.Env[0], k.Digest)
	}
	for _, in := range inputs {
		if id, ok := strings.CutSuffix(in.Action, ":node:build"); ok {
			nodes = append(nodes, id+" "+pc.tokens[id])
		}
	}
	add("Node.js", nodes)
	if im := p.members.Get(pc.root, m.installer); im != nil {
		if sum, ok := pc.installedFrom(im, pm); ok {
			s[contextMark+"what its packages are installed from ("+im.manager.Lock+", the manifests, the manager's settings)"] = sum
		}
	}
}

// installedFrom is the digest of what decides the packages im's install lays down (installAction),
// worked out once a plan: every member of a workspace is installed by one, which reads every
// member's manifest. False when the install cannot be planned, which its own error says.
func (pc *planCtx) installedFrom(im *member, pm pmTool) (string, bool) {
	key := im.id + "\x00" + pm.identity
	if sum, ok := pc.installSums[key]; ok {
		return sum, sum != ""
	}
	sum := ""
	if install, _, err := installAction(im, pm, "", pc.plat, nil, pc.env, false); err == nil {
		files := snapshot{}
		for _, in := range install.Inputs {
			switch g := in.Path + in.Glob; {
			case in.Env != "":
				files["$"+in.Env] = pc.env[in.Env]
			case strings.HasSuffix(g, "/**"):
				files.add(sourceTree{dir: filepath.Join(im.dir, filepath.FromSlash(strings.TrimSuffix(g, "/**")))}, g+" ")
			default:
				files[g] = treekey.FileSum(filepath.Join(im.dir, filepath.FromSlash(g)))
			}
		}
		b, _ := json.Marshal([]any{files, install.Key.Material})
		h := sha256.Sum256(b)
		sum = hex.EncodeToString(h[:])
	}
	pc.installSums[key] = sum
	return sum, sum != ""
}

// setPending records what the planned test action's pass would record, nil for nothing.
func (p *Pack) setPending(root, action string, pp *pendingPass) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if pp == nil {
		delete(p.pending, root+"\x00"+action)
		return
	}
	p.pending[root+"\x00"+action] = pp
}

// stateFile is where the member's last passing snapshot is kept.
func stateFile(cacheDir, memberDir string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(memberDir)))
	return filepath.Join(cacheDir, "tests", hex.EncodeToString(sum[:12])+".json")
}

// readLastPass is the member's last pass, nil when there is none or it cannot be read.
func readLastPass(file string) *lastPass {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	var lp lastPass
	if json.Unmarshal(b, &lp) != nil || lp.Snap == nil {
		return nil
	}
	return &lp
}

func writeLastPass(file string, lp *lastPass) error {
	b, err := json.Marshal(lp)
	if err != nil {
		return err
	}
	return cas.WriteFileAtomic(file, b, 0o644)
}

// takeSnapshot digests the member's source files, every file ownInputs takes of it, and those it reads
// outside its directory.
func (p *Pack) takeSnapshot(pc *planCtx, m *member, outside outsideReads) snapshot {
	s := snapshot{}
	s.add(sourceTree{dir: m.dir, exclude: p.sourceExcludes(pc.root, m)}, "")
	for _, t := range outside.trees {
		for rel, sum := range pc.treeSnapshot(t) {
			s[outsideMark+filepath.ToSlash(t.dir)+"/"+rel] = sum
		}
	}
	for _, f := range outside.files {
		s[outsideMark+filepath.ToSlash(f)] = treekey.FileSum(f)
	}
	return s
}

// treeSnapshot is t's files, each named by its path in the tree, read once a plan: every member that
// builds on a package reads its sources.
func (pc *planCtx) treeSnapshot(t sourceTree) snapshot {
	key := t.dir + "\x00" + strings.Join(t.exclude, "\x00")
	s, ok := pc.trees[key]
	if !ok {
		s = snapshot{}
		s.add(t, "")
		pc.trees[key] = s
	}
	return s
}

// digest is the snapshot as one digest.
func (s snapshot) digest() string {
	h := sha256.New()
	for _, f := range slices.Sorted(maps.Keys(s)) {
		fmt.Fprintf(h, "%s\x00%s\n", f, s[f])
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// add digests a tree's files into the snapshot, each named by prefix and its path in the tree.
func (s snapshot) add(t sourceTree, prefix string) {
	_ = filepath.WalkDir(t.dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(t.dir, p)
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		if d.IsDir() {
			if excluded(rel+"/x", t.exclude) {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() && !excluded(rel, t.exclude) {
			s[prefix+rel] = treekey.FileSum(p)
		}
		return nil
	})
}

// excluded reports whether rel matches one of the exclude globs ("dir/**", "**/*.x", a name).
func excluded(rel string, globs []string) bool {
	for _, g := range globs {
		if matchSegments(strings.Split(g, "/"), strings.Split(rel, "/")) {
			return true
		}
		if strings.HasSuffix(g, "/**") && strings.HasPrefix(rel, strings.TrimSuffix(g, "**")) {
			return true
		}
	}
	return false
}

// collect answers test/collect: the reports in the neutral model; when the run passed
// (it exited 0 and its reports show no failure: a coverage threshold not met, or a crash after the
// report, leaves only passing cases), its snapshot becomes the member's last pass.
func (p *Pack) collect(_ context.Context, in protocol.CollectParams) (protocol.CollectResult, error) {
	p.mu.Lock()
	label, dir := in.Member, ""
	var sel selectFunc
	if m := p.members.Get(in.Root, in.Member); m != nil {
		if label, dir = m.label, m.dir; m.root {
			m = p.wholeTree(in.Root, m)
		}
		runner := m.testRunner()
		sel = func(file, cs string) *protocol.TestSelector { return m.selector(in.Root, runner, file, cs) }
	}
	// Only the run planned with it records the pending pass (pendingPass.mark).
	format, mark, _ := strings.Cut(in.Format, "+")
	pp := p.pending[in.Root+"\x00"+in.Action]
	pending := mark != "" && pp.mark() == "+"+mark
	if pending {
		delete(p.pending, in.Root+"\x00"+in.Action)
	}
	p.mu.Unlock()
	related := strings.HasPrefix("+"+mark, markRelated)
	if format != ReportTests {
		return protocol.CollectResult{}, rpc.Errorf(rpc.CodeInvalidParams, "test/collect: format %q is not the node pack's", in.Format)
	}
	reports, silent, cut, err := reportFiles(in.Reports)
	var res protocol.CollectResult
	if err == nil {
		res, err = collectReports(label, in.Root, dir, reports, sel)
	}
	if err != nil {
		return res, packsdk.Errorf(packsdk.CodeRequestFailed, "%v", err)
	}
	for _, c := range cut {
		// Of a run that failed, only where the project's code is known to have ended it: a runner that ends
		// itself (it cannot start) has said why, and what it wrote is shown.
		if in.Failed && c.by == "" {
			continue
		}
		name, by := c.runner, "process.exit"
		if c.by != "" {
			by += " in " + filepath.ToSlash(c.by)
		}
		at := []string{label, name}
		res.Cases = append(res.Cases, protocol.TestResult{Test: protocol.TestID{Container: at, Case: "(the run)"}, Outcome: protocol.TestAborted,
			Message: name + " ended before its tests did and wrote no report: something they ran exits the process (" + by + ")", Selector: &protocol.TestSelector{}})
		res.Containers = append(res.Containers, protocol.TestContainerResult{Container: at, Tests: 1, Failed: 1})
	}
	if mark == markSelection || related {
		// A file none of whose tests was selected ran none, as it should.
		res.Diagnostics = slices.DeleteFunc(res.Diagnostics, func(d protocol.Diagnostic) bool { return d.Code == codeNoTestRan })
	}
	written := len(reports)+len(cut) > 0
	who := "its runner"
	if len(silent) > 0 {
		who = strings.Join(silent, " and ")
	}
	switch {
	case mark == markSelection && !written && !in.Failed:
		// Nothing says the runner was given the selection: every test may have run, or none.
		res.Uncacheable = "the selected tests' run wrote no report"
		res.Diagnostics = append(res.Diagnostics, protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: codeNoReport,
			Message: label + ": the test script passed, but its runner wrote no report, so nothing says the selected tests ran: run jk test without -S"})
	case !written && !in.Failed && !related:
		res.Diagnostics = append(res.Diagnostics, protocol.Diagnostic{Severity: protocol.SeverityNotice, Code: codeNoReport,
			Message: label + ": the test script passed, but " + who + " wrote no report, so its cases are unknown"})
	case len(silent) > 0 && !in.Failed && !related:
		res.Diagnostics = append(res.Diagnostics, protocol.Diagnostic{Severity: protocol.SeverityNotice, Code: codeNoReport,
			Message: label + ": " + who + " ran too and wrote no report, so its cases are unknown and not in the count"})
	case related && !written:
		res.Uncacheable = "the run of the related tests wrote no report"
		res.Diagnostics = append(res.Diagnostics, protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: "node:related",
			Message: label + ": the run of the tests related to the change wrote no report, so nothing says which ran: jk test --rerun runs them all"})
	case related && !pending:
		res.Uncacheable = "its tests were planned again while the related ones ran"
	}
	if pending && written && !in.Failed && (passed(res) || p.ranNone(res, reports, pp)) {
		// A related run carries the last pass's other files over; so does its replay from jk's
		// cache (the same reports), which the next build with nothing changed answers with.
		report := reportDigest(reports)
		lp := readLastPass(pp.file)
		at := time.Now().UnixMilli()
		if lp != nil && (pp.related || lp.Report == report) {
			if lp.Report == report {
				at = lp.At
			}
			res = carryOver(res, lp)
		}
		// A lost record costs a whole suite next time.
		_ = writeLastPass(pp.file, &lastPass{Snap: pp.snap, At: at, Report: report, Cases: kept(res.Cases), Containers: res.Containers})
	}
	if none := func(d protocol.Diagnostic) bool { return d.Code == codeNoTestRan }; written && !in.Failed && len(silent)+len(res.Cases) == 0 &&
		mark != markSelection && (!related || pending) && !slices.ContainsFunc(res.Diagnostics, none) {
		// Vitest and Jest told to pass so, or node --test with a pattern that matches no file.
		res.Diagnostics = append(res.Diagnostics, protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: codeNoTestRan,
			Message: label + ": the test script passed, but no test ran: its runner found none"})
	}
	res.Containers = append(res.Containers, outermost(label, res.Containers)...)
	return res, nil
}

// outermost is the member's own container, the sum of its files' (none for no file): what a run's
// tests are counted by where its cases are not sent one by one (a replay to a client that shows only
// failures). It says no time of its own: the files, the ones to speed up, say theirs.
func outermost(label string, files []protocol.TestContainerResult) []protocol.TestContainerResult {
	if len(files) == 0 {
		return nil
	}
	c := protocol.TestContainerResult{Container: []string{label}}
	for _, f := range files {
		c.Tests, c.Failed, c.Skipped = c.Tests+f.Tests, c.Failed+f.Failed, c.Skipped+f.Skipped
	}
	return []protocol.TestContainerResult{c}
}

// ranNone reports whether a run of the related tests (or its replay) had none to run: no test
// reaches the files changed, so the last pass stands for every one.
func (p *Pack) ranNone(res protocol.CollectResult, reports []string, pp *pendingPass) bool {
	if len(res.Cases) > 0 || len(res.Diagnostics) > 0 {
		return false
	}
	lp := readLastPass(pp.file)
	return lp != nil && len(lp.Cases) > 0 && (pp.related || lp.Report == reportDigest(reports))
}

// reportDigest identifies a run by its reports' contents.
func reportDigest(reports []string) string {
	h := sha256.New()
	for _, r := range reports {
		b, err := os.ReadFile(r)
		if err != nil {
			continue
		}
		s := sha256.Sum256(b)
		h.Write(s[:])
	}
	return hex.EncodeToString(h.Sum(nil))
}

// carryOver adds to a related run's results the last pass's results of the test files it did not
// run, their outcome replayed from that pass: the run then reports the whole suite, as the pass it
// stands for. A file is a result's first two container levels (the member's label, the file).
func carryOver(res protocol.CollectResult, lp *lastPass) protocol.CollectResult {
	if lp == nil {
		return res
	}
	ran := map[string]bool{}
	for _, c := range res.Cases {
		ran[testFile(c.Test.Container)] = true
	}
	for _, c := range res.Containers {
		ran[testFile(c.Container)] = true
	}
	for _, c := range lp.Cases {
		if !ran[testFile(c.Test.Container)] {
			if c.ReplayedFrom == 0 {
				c.ReplayedFrom = lp.At
			}
			res.Cases = append(res.Cases, c)
		}
	}
	for _, c := range lp.Containers {
		if !ran[testFile(c.Container)] {
			if c.ReplayedFrom == 0 {
				c.ReplayedFrom = lp.At
			}
			res.Containers = append(res.Containers, c)
		}
	}
	return res
}

func testFile(container []string) string {
	return strings.Join(container[:min(2, len(container))], "\x00")
}

// kept is a passing run's cases as the last pass keeps them: without their output.
func kept(cases []protocol.TestResult) []protocol.TestResult {
	out := make([]protocol.TestResult, len(cases))
	for i, c := range cases {
		c.Output, c.Message, c.Stack, c.Exception = "", "", "", ""
		out[i] = c
	}
	return out
}

// passed reports whether results hold cases and no failed or aborted one.
func passed(r protocol.CollectResult) bool {
	if len(r.Cases) == 0 {
		return false
	}
	for _, c := range r.Cases {
		if c.Outcome == protocol.TestFailed || c.Outcome == protocol.TestAborted {
			return false
		}
	}
	for _, d := range r.Diagnostics {
		if d.Severity == protocol.SeverityError {
			return false
		}
	}
	return true
}

// jestResults is what the pack reads of Jest's --json results.
type jestResults struct {
	TestResults []struct {
		Name      string `json:"name"`
		Status    string `json:"status"`
		Message   string `json:"message"`
		StartTime int64  `json:"startTime"`
		EndTime   int64  `json:"endTime"`
		Assertion []struct {
			Ancestors []string `json:"ancestorTitles"`
			Title     string   `json:"title"`
			Status    string   `json:"status"`
			Duration  *int64   `json:"duration"`
			Failures  []string `json:"failureMessages"`
			Location  *struct {
				Line   int `json:"line"`
				Column int `json:"column"`
			} `json:"location"`
		} `json:"assertionResults"`
	} `json:"testResults"`
}

// collectJest reads Jest's results files: one container per test file (relative to the member's
// directory, as Vitest names its suites), one case per test, named by its describe
// blocks and title joined with " > ". A file that failed to run is one failed case of its own
// carrying Jest's message. A failed case carries the selector sel gives it (nil: none) and where
// it failed: as its stack says (locateFailure, root the workspace's).
func collectJest(label, root, dir string, files []string, sel selectFunc) (protocol.CollectResult, error) {
	var out protocol.CollectResult
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return out, err
		}
		var r jestResults
		if err := json.Unmarshal(b, &r); err != nil {
			return out, fmt.Errorf("%s: %v", f, err)
		}
		for _, t := range r.TestResults {
			rel := filepath.ToSlash(t.Name)
			if r, ok := osfile.Below(dir, t.Name); dir != "" && ok {
				rel = filepath.ToSlash(r)
			}
			container := []string{label, rel}
			c := protocol.TestContainerResult{Container: container, DurationMs: max(0, t.EndTime-t.StartTime)}
			if len(t.Assertion) == 0 && t.Status == "failed" {
				msg := strings.TrimSpace(t.Message)
				first, _, _ := strings.Cut(strings.TrimSpace(strings.TrimPrefix(msg, "●")), "\n")
				r := protocol.TestResult{Test: protocol.TestID{Container: container, Case: "(test file)"}, Outcome: protocol.TestFailed,
					Message: strings.TrimSpace(strings.TrimPrefix(first, "●")), Stack: msg, Location: locateFailure(root, dir, t.Name, "")}
				if sel != nil {
					r.Selector = sel(t.Name, "")
				}
				out.Cases = append(out.Cases, r)
				c.Tests, c.Failed = 1, 1
				out.Containers = append(out.Containers, c)
				continue
			}
			for _, a := range t.Assertion {
				name := strings.Join(append(slices.Clone(a.Ancestors), a.Title), " > ")
				r := protocol.TestResult{Test: protocol.TestID{Container: container, Case: name}, Outcome: protocol.TestPassed}
				if a.Duration != nil {
					r.DurationMs = *a.Duration
				}
				switch a.Status {
				case "failed":
					r.Outcome = protocol.TestFailed
					r.Stack = strings.TrimSpace(strings.Join(a.Failures, "\n"))
					r.Message, _, _ = strings.Cut(r.Stack, "\n")
					r.Location = locateFailure(root, dir, t.Name, r.Stack)
					if a.Location != nil && r.Location != nil && r.Location.Line == 0 {
						r.Location.Line, r.Location.Col = a.Location.Line, a.Location.Column
					}
					if sel != nil {
						r.Selector = sel(t.Name, name)
					}
					c.Failed++
				case "pending", "skipped", "todo", "disabled":
					r.Outcome = protocol.TestSkipped
					c.Skipped++
				}
				c.Tests++
				out.Cases = append(out.Cases, r)
			}
			out.Containers = append(out.Containers, c)
		}
	}
	return out, nil
}
