package nodepack

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"jumpkick.build/jk/protocol"
)

// keyVersion is the producer version of every action key: bump it when an action's command or
// layout changes in a way its key material does not show.
const keyVersion = "node-1"

// neverInput are directories of a Node project that are never a build's input: installed
// packages, tools' caches, other builds' outputs, jk's and git's own.
var neverInput = []string{
	"node_modules", "target", ".git", ".jk", ".angular", ".svelte-kit", ".next", ".nuxt", ".output",
	".turbo", ".cache", ".parcel-cache", ".nx", "coverage", ".claude",
}

// jkFiles are files jk itself writes or reads in a project that no Node build reads.
var jkFiles = []string{"jk.toml", "jk-lock.toml", "jk-guards.toml", "jk-results.md", "AGENTS.md", "CLAUDE.md", ".mcp.json"}

// want is what a verb plans for a member.
type want struct {
	build, tests bool
	// guard: the selection is jk test -g's (the guard's suites, then the guard lanes): a member's
	// tests run when its guard suites hold the default tier (member.guardTier); the node pack has
	// no guard lane of its own, and says so.
	guard   bool
	applied []string // the parts of the test selection the tests honour
}

func wantFor(verb string, req *protocol.BuildRequest) want {
	w := want{build: true}
	switch verb {
	case "test":
		w.tests = true
	case "build", "":
		w.tests = req == nil || !req.SkipTests
	}
	if !w.tests || req == nil || req.Tests == nil {
		return w
	}
	// A member's Node tests carry no tags and belong to no named suite: they are the default
	// tier's, run when every suite is asked for and when tags are only excluded.
	sel := req.Tests
	if len(sel.Suites) > 0 || len(sel.IncludeTags) > 0 || len(sel.Containers) > 0 || len(sel.Cases) > 0 {
		w.tests = false
		return w
	}
	if sel.AllSuites {
		w.applied = append(w.applied, protocol.TestSelectionAllSuites)
	}
	if len(sel.ExcludeTags) > 0 {
		w.applied = append(w.applied, protocol.TestSelectionExcludeTags)
	}
	if sel.Guard {
		w.guard = true
		w.applied = append(w.applied, protocol.TestSelectionGuard)
	}
	return w
}

// plan answers plan/actions: per member, the package manager's frozen install, the build script
// and the test script, each an exec action on the member's bound Node.
func (p *Pack) plan(in protocol.PlanParams) (protocol.PlanResult, error) {
	var out protocol.PlanResult
	tokens := map[string]string{}
	for _, b := range in.Toolchains {
		if strings.HasPrefix(b.Toolchain, "toolchain:"+Kind+":") {
			tokens[b.Member] = b.Toolchain
		}
	}
	plat := in.Platform
	if plat.OS == "" {
		plat = p.describedPlatform()
	}
	w := wantFor(in.Verb, in.Request)
	planned := false
	for _, pi := range in.Members {
		p.mu.Lock()
		m := p.members[pi.Member]
		p.mu.Unlock()
		if m == nil {
			out.Diagnostics = append(out.Diagnostics, errDiag(pi.Member, "member %s was not read", pi.Member))
			continue
		}
		tok := tokens[pi.Member]
		if tok == "" {
			out.Diagnostics = append(out.Diagnostics, errDiag(pi.Member, "%s: no Node.js is bound to the member", m.label))
			continue
		}
		wm := w
		if w.guard {
			wm.tests = w.tests && m.guardTier
			out.Diagnostics = append(out.Diagnostics, protocol.Diagnostic{Severity: protocol.SeverityInfo, Code: "node:guard",
				Message: fmt.Sprintf("%s: the node pack has no guard lane; jk test -g runs %s", m.label,
					map[bool]string{true: "its tests (the default tier's)", false: "none of it ([test] guard-suites leaves out the default tier)"}[wm.tests])})
		}
		acts, diags := memberActions(m, tok, plat, in.Verb, wm, in.Env)
		out.Actions = append(out.Actions, acts...)
		out.Diagnostics = append(out.Diagnostics, diags...)
		for _, a := range acts {
			planned = planned || a.Tests != nil
		}
	}
	if planned {
		out.AppliedTests = w.applied
	}
	return out, nil
}

func errDiag(member, format string, args ...any) protocol.Diagnostic {
	return protocol.Diagnostic{Severity: protocol.SeverityError, Message: fmt.Sprintf(format, args...), Code: "node:plan"}
}

// tool is an executable of the bound Node install, as ${toolchain} expands.
func tool(plat protocol.Platform, name string) string {
	if plat.OS == "windows" {
		if name == "node" {
			return "${toolchain}/node.exe"
		}
		return "${toolchain}/" + name + ".cmd"
	}
	return "${toolchain}/bin/" + name
}

// installMarkers are the files a package manager's install writes inside node_modules that say
// what it installed: jkd keeps only their digest (store digest), so a deleted or replaced
// node_modules is a miss and the install runs, while the builds' own writes below node_modules
// (a tsbuildinfo, a bundler's cache) leave the install current.
var installMarkers = map[string]string{"npm": "node_modules/.package-lock.json"}

func memberActions(m *member, tok string, plat protocol.Platform, verb string, w want, env map[string]string) ([]protocol.Action, []protocol.Diagnostic) {
	var diags []protocol.Diagnostic
	fail := func(format string, args ...any) ([]protocol.Action, []protocol.Diagnostic) {
		d := protocol.Diagnostic{Severity: protocol.SeverityError, Message: fmt.Sprintf(format, args...), Code: "node:plan", Location: &protocol.Location{File: path.Join(m.dir, "package.json")}}
		return nil, append(diags, d)
	}
	if m.manager.Name != "npm" {
		return fail("%s: the %s package manager is not supported by the node pack yet (npm is); nothing of %s is built", m.label, m.manager.Name, m.label)
	}
	if m.manager.Lock == "" {
		return fail("%s: no package-lock.json: run npm install once and commit the lock, so jk installs exactly what it names", m.label)
	}
	prefix := m.id + ":node:"
	npm := tool(plat, "npm")
	npmEnv := map[string]string{"CI": "true", "npm_config_update_notifier": "false", "npm_config_fund": "false", "npm_config_audit": "false"}
	install := protocol.Action{
		ID: prefix + "install", Member: m.id, Kind: KindInstall, Label: "npm ci", Stage: "resolve",
		Toolchain: tok,
		Inputs: []protocol.Input{
			{Role: "manifest", Path: "package.json"},
			{Role: "lock", Path: m.manager.Lock},
			{Role: "config", Glob: ".npmrc"},
		},
		Outputs: []protocol.OutputDecl{{Name: "modules", Path: installMarkers["npm"], Kind: "file", Base: protocol.BaseMember, Store: protocol.StoreDigest, Optional: true}},
		Key: protocol.KeyMaterial{Version: keyVersion, Material: []protocol.KeyItem{
			value("command", "npm ci --no-audit --no-fund --prefer-offline"), value("platform", plat.OS+"/"+plat.Arch)}},
		Run: protocol.Run{Exec: &protocol.Exec{Argv: []string{npm, "ci", "--no-audit", "--no-fund", "--prefer-offline"}, Env: npmEnv}},
	}
	acts := []protocol.Action{install}
	acts[0].Cost = dirLock(m)
	sources := sourceInputs(m)
	for _, k := range sortedKeys(env) {
		sources = append(sources, protocol.Input{Role: "env", Env: k})
	}
	modules := protocol.Input{Role: "modules", Action: install.ID, Output: "modules"}
	script := m.cfg.Build
	if script == "" {
		script = "build"
	}
	if _, ok := m.pj.Scripts[script]; ok && w.build {
		o := m.out
		build := protocol.Action{
			ID: prefix + "build", Member: m.id, Kind: KindBuild, Label: "npm run " + script, Stage: "compile",
			Toolchain: tok,
			Inputs:    append(append([]protocol.Input{}, sources...), modules),
			Outputs:   []protocol.OutputDecl{{Name: o.Name(), Path: o.Dir, Kind: "dir", Base: protocol.BaseMember}},
			Key: protocol.KeyMaterial{Version: keyVersion, Material: []protocol.KeyItem{
				value("script", script), value("command", m.pj.Scripts[script]), value("out", o.Dir)}},
			Run:  protocol.Run{Exec: &protocol.Exec{Argv: []string{npm, "run", script}, Env: npmEnv}},
			Cost: dirLock(m),
		}
		var stage *protocol.Action
		if verb == "run" {
			switch {
			case o.Framework == "next" && o.Entry != "":
				stage = nextStage(m, tok, plat, prefix, build.ID, o)
			case o.Entry != "":
				rel := strings.TrimPrefix(o.Entry, o.Dir+"/")
				build.Program = &protocol.Program{Name: ".", Output: o.Name(), Argv: []string{tool(plat, "node"), "${output:" + o.Name() + "}/" + rel}}
			default:
				diags = append(diags, protocol.Diagnostic{Severity: protocol.SeverityInfo, Code: "node:run",
					Message: fmt.Sprintf("%s builds static files (%s, %s): there is no server to start; a JVM member that depends on it serves them", m.label, o.Dir, o.Framework)})
			}
		}
		acts = append(acts, build)
		if stage != nil {
			acts = append(acts, *stage)
		}
	} else if w.build && verb != "test" {
		// A package with no build script is plain JavaScript: context (info). A script the
		// member's [node] build names that package.json lacks is a mistake to fix: a warning.
		sev := protocol.SeverityInfo
		if m.cfg.Build != "" {
			sev = protocol.SeverityWarning
		}
		diags = append(diags, protocol.Diagnostic{Severity: sev, Code: "node:build",
			Message: fmt.Sprintf("%s: package.json has no %q script: nothing is built", m.label, script)})
	}
	if w.tests {
		if t := testAction(m, tok, plat, prefix, sources, modules, npmEnv); t != nil {
			t.Cost = dirLock(m)
			acts = append(acts, *t)
		}
	}
	return acts, diags
}

// dirLock is the lock a member's script actions hold while they run (Cost.Locks), so no two
// of them run at once, in one job or in two. The rule: npm runs every script in the member's own
// directory, and a script may write anywhere in it, not only its declared output (a framework's
// generated types and caches: svelte-kit sync's .svelte-kit, Angular's .angular, Vite's
// node_modules/.vite, a tsbuildinfo). jk knows no script to be isolated from another, so the
// install, the build and the test of one member run one after another; members still run at
// once. jk's own staging (the stage action), which writes only its declared output, takes no lock.
func dirLock(m *member) *protocol.Cost {
	return &protocol.Cost{Locks: []string{PackName + ":member-dir:" + filepath.Clean(m.dir)}}
}

// sourceInputs are the member's files every build and test reads: all of them but neverInput,
// the build's output, jk's own files, what the framework's build writes beside its sources, and
// nested members.
func sourceInputs(m *member) []protocol.Input {
	ex := []string{}
	for _, d := range neverInput {
		ex = append(ex, d+"/**")
	}
	if m.out.Dir != "" {
		// The output's top directory: a build writes beside its output too (ng build's
		// dist/<app>/3rdpartylicenses.txt beside dist/<app>/browser).
		top, _, _ := strings.Cut(m.out.Dir, "/")
		ex = append(ex, top+"/**")
	}
	ex = append(ex, jkFiles...)
	if m.out.Framework == "next" {
		// next build writes next-env.d.ts into the project on every build: an input, it made the
		// build after a first one run again.
		ex = append(ex, "next-env.d.ts")
	}
	for _, n := range m.nested {
		ex = append(ex, n+"/**")
	}
	sort.Strings(ex)
	return []protocol.Input{{Role: "source", Glob: "**", Exclude: ex}}
}

// testAction runs the test script, when the package has one that is not npm's placeholder. A
// Vitest or node --test run writes a JUnit report the pack collects; any other runner's exit
// status alone decides.
func testAction(m *member, tok string, plat protocol.Platform, prefix string, sources []protocol.Input, modules protocol.Input, npmEnv map[string]string) *protocol.Action {
	script := m.cfg.Test
	if script == "" {
		script = "test"
	}
	text, ok := m.pj.Scripts[script]
	if !ok || strings.Contains(text, "no test specified") {
		return nil
	}
	env := map[string]string{}
	for k, v := range npmEnv {
		env[k] = v
	}
	argv := []string{tool(plat, "npm"), "run", script}
	a := &protocol.Action{
		ID: prefix + "test", Member: m.id, Kind: KindTest, Label: "npm run " + script, Stage: "test",
		Toolchain: tok,
		Inputs:    append(append([]protocol.Input{}, sources...), modules),
		Key: protocol.KeyMaterial{Version: keyVersion, Material: []protocol.KeyItem{
			value("script", script), value("command", text)}},
	}
	switch {
	case strings.Contains(text, "vitest"):
		argv = append(argv, "--", "--reporter=default", "--reporter=junit", "--outputFile.junit=${output:report}")
	case strings.Contains(text, "ng test") && angularUnitTest(m.dir):
		// Angular's Vitest builder (@angular/build:unit-test) takes Vitest's reporters.
		argv = append(argv, "--", "--reporters=default", "--reporters=junit", "--output-file=${output:report}")
	case strings.Contains(text, "node --test"):
		env["NODE_OPTIONS"] = "--test-reporter=spec --test-reporter-destination=stdout --test-reporter=junit --test-reporter-destination=${output:report}"
	default:
		// No report: the exit status alone decides, and a pass is kept like any action's.
		a.Run = protocol.Run{Exec: &protocol.Exec{Argv: argv, Env: env}}
		return a
	}
	a.Outputs = []protocol.OutputDecl{{Name: "report", Path: "node-test-junit.xml", Kind: "file", Optional: true}}
	a.Reports = []protocol.Report{{Output: "report", Format: ReportJUnit}}
	a.Tests = &protocol.TestReporting{Results: "native"}
	a.Run = protocol.Run{Exec: &protocol.Exec{Argv: argv, Env: env}}
	return a
}

func value(name, v string) protocol.KeyItem { return protocol.KeyItem{Name: name, Value: &v} }

// nextStageScript lays a Next.js standalone server out as Next's documentation says it must be
// deployed: the standalone tree, with .next/static and public beside its server.js (the build
// leaves them out, and without them every script and stylesheet the pages name is a 404).
const nextStageScript = `const fs = require("fs"), p = require("path");
const [built, out] = process.argv.slice(1);
fs.rmSync(out, { recursive: true, force: true });
fs.cpSync(p.join(built, "standalone"), out, { recursive: true, verbatimSymlinks: true });
fs.cpSync(p.join(built, "static"), p.join(out, ".next", "static"), { recursive: true });
if (fs.existsSync("public")) fs.cpSync("public", p.join(out, "public"), { recursive: true });`

// nextStage is jk run's Next.js server: the build's standalone output staged under jk's output
// directory (nextStageScript), started with the member's Node.
func nextStage(m *member, tok string, plat protocol.Platform, prefix, build string, o Output) *protocol.Action {
	return &protocol.Action{
		ID: prefix + "stage", Member: m.id, Kind: KindStage, Label: "stage server", Stage: "package",
		Toolchain: tok,
		Inputs: []protocol.Input{
			{Role: "built", Name: "built", Action: build, Output: o.Name()},
			{Role: "public", Glob: "public/**"},
		},
		Outputs: []protocol.OutputDecl{{Name: "server", Path: "next-server", Kind: "dir"}},
		Key:     protocol.KeyMaterial{Version: keyVersion, Material: []protocol.KeyItem{value("script", nextStageScript)}},
		Run:     protocol.Run{Exec: &protocol.Exec{Argv: []string{tool(plat, "node"), "-e", nextStageScript, "${input:built}", "${output:server}"}}},
		Program: &protocol.Program{Name: ".", Output: "server", Argv: []string{tool(plat, "node"), "${output:server}/server.js"}},
	}
}

// angularUnitTest reports whether the workspace's test target runs Angular's Vitest builder
// (@angular/build:unit-test), which writes JUnit through Vitest's reporter; Karma's does not.
func angularUnitTest(dir string) bool {
	b, err := os.ReadFile(filepath.Join(dir, "angular.json"))
	return err == nil && strings.Contains(string(b), `"@angular/build:unit-test"`)
}
