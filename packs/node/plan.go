package nodepack

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"jumpkick.build/jk/protocol"
)

// keyVersion is the producer version of every action key: bump it when an action's command or
// layout changes in a way its key material does not show.
const keyVersion = "node-2"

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
	applied []string // the parts of the test selection every test action honours
	// containers and cases are jk test -S's: test files or directories, and test names.
	containers, cases []string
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
	if len(sel.Suites) > 0 || len(sel.IncludeTags) > 0 {
		w.tests = false
		return w
	}
	w.containers, w.cases = sel.Containers, sel.Cases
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

// planCtx is what one plan/actions call knows beside a member.
type planCtx struct {
	root, verb string
	plat       protocol.Platform
	want       want
	env        map[string]string // the job's environment, as far as PlanEnv asks
	req        *protocol.BuildRequest
	tokens     map[string]string // member -> bound Node toolchain
	homes      map[string]string // member -> its home
	// installs are the install roots planned here or in an earlier call of this plan, by member;
	// failed are those that could not be (their error said why).
	installs map[string]bool
	failed   map[string]bool
}

// plan answers plan/actions: per member, the package manager's frozen install (at the member
// that holds the workspace's lock), the build script, a type-check script and the test script,
// each an exec action on the member's bound Node.
func (p *Pack) plan(in protocol.PlanParams) (protocol.PlanResult, error) {
	var out protocol.PlanResult
	pc := planCtx{root: in.Root, verb: in.Verb, env: in.Env, req: in.Request, want: wantFor(in.Verb, in.Request),
		tokens: map[string]string{}, homes: map[string]string{}, installs: map[string]bool{}, failed: map[string]bool{}}
	for _, b := range in.Toolchains {
		if strings.HasPrefix(b.Toolchain, "toolchain:"+Kind+":") && b.Role == "" {
			pc.tokens[b.Member], pc.homes[b.Member] = b.Toolchain, b.Home
		}
	}
	pc.plat = in.Platform
	if pc.plat.OS == "" {
		pc.plat = p.describedPlatform()
	}
	var ms []*member
	for _, pi := range in.Members {
		p.mu.Lock()
		m := p.members[memberKey(in.Root, pi.Member)]
		p.mu.Unlock()
		if m == nil {
			out.Diagnostics = append(out.Diagnostics, errDiag(pi.Member, "member %s was not read", pi.Member))
			continue
		}
		ms = append(ms, m)
	}
	// Install roots first: the members installing through them take their install's output.
	sort.SliceStable(ms, func(i, j int) bool { return ms[i].installer == ms[i].id && ms[j].installer != ms[j].id })
	for _, m := range ms {
		if pc.tokens[m.id] == "" {
			out.Diagnostics = append(out.Diagnostics, errDiag(m.id, "%s: no Node.js is bound to the member", m.label))
			pc.failed[m.id] = true
			continue
		}
		wm := pc.want
		if pc.want.guard {
			wm.tests = pc.want.tests && m.guardTier
			out.Diagnostics = append(out.Diagnostics, protocol.Diagnostic{Severity: protocol.SeverityInfo, Code: "node:guard",
				Message: fmt.Sprintf("%s: the node pack has no guard lane; jk test -g runs %s", m.label,
					map[bool]string{true: "its tests (the default tier's)", false: "none of it ([test] guard-suites leaves out the default tier)"}[wm.tests])})
		}
		acts, diags, applied := p.memberActions(m, &pc, wm)
		out.Actions = append(out.Actions, acts...)
		out.Diagnostics = append(out.Diagnostics, diags...)
		for _, a := range applied {
			if !slices.Contains(out.AppliedTests, a) {
				out.AppliedTests = append(out.AppliedTests, a)
			}
		}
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

// scriptEnv is the environment of every package manager run: CI (no prompts, no watch modes,
// no progress bars), and npm's notices off.
func scriptEnv(t pmTool) map[string]string {
	env := map[string]string{"CI": "true", "npm_config_update_notifier": "false", "npm_config_fund": "false", "npm_config_audit": "false"}
	for k, v := range t.env {
		env[k] = v
	}
	return env
}

// tscProblems turn the TypeScript compiler's errors (file(line,col): error TS1234: message, as
// tsc prints them without a terminal) into located diagnostics of the build and type-check.
var tscProblems = []protocol.ProblemPattern{{Regexp: `^(?P<file>[^\s(][^(]*)\((?P<line>\d+),(?P<col>\d+)\): error (?:TS\d+): (?P<message>.*)$`, Code: "tsc"}}

// typeCheckScripts are the script names a type-check goes by, in the order looked for.
var typeCheckScripts = []string{"typecheck", "type-check", "check-types", "tsc"}

func (p *Pack) memberActions(m *member, pc *planCtx, w want) ([]protocol.Action, []protocol.Diagnostic, []string) {
	var diags []protocol.Diagnostic
	fail := func(format string, args ...any) ([]protocol.Action, []protocol.Diagnostic, []string) {
		pc.failed[m.id] = true
		d := protocol.Diagnostic{Severity: protocol.SeverityError, Message: fmt.Sprintf(format, args...), Code: "node:plan", Location: &protocol.Location{File: filepath.Join(m.dir, "package.json")}}
		return nil, append(diags, d), nil
	}
	tok, plat := pc.tokens[m.id], pc.plat
	if !slices.Contains(managers, m.manager.Name) {
		return fail("%s: %q is not a package manager the node pack drives (%s); name one of them in [node] package-manager or package.json's packageManager", m.label, m.manager.Name, strings.Join(managers, ", "))
	}
	if m.installer != m.id && pc.failed[m.installer] {
		return fail("%s: not built: its packages are installed by member %s, which could not be planned (its error says why)", m.label, m.installer)
	}
	pm, err := findTool(m.manager, pc.env, plat, pc.homes[m.id], &p.versions)
	if err != nil {
		return fail("%s: %v", m.label, err)
	}
	env := scriptEnv(pm)
	prefix := m.id + ":node:"
	var acts []protocol.Action
	var modules protocol.Input
	if m.installer == m.id {
		install, err := installAction(m, pm, tok, plat, env)
		if err != nil {
			return fail("%s", err.Error())
		}
		acts = append(acts, install)
		pc.installs[m.id] = true
		modules = protocol.Input{Role: "modules", Action: install.ID, Output: "modules"}
	} else {
		modules = protocol.Input{Role: "modules", Action: m.installer + ":node:install", Output: "modules"}
	}
	sources := sourceInputs(m)
	for _, k := range sortedKeys(pc.env) {
		if baked(k) {
			sources = append(sources, protocol.Input{Role: "env", Env: k})
		}
	}
	inputs := append(append([]protocol.Input{}, sources...), modules)
	// The workspace members the package uses: their build comes first and is the input of its
	// build and its tests (their dist/ is what node_modules links to).
	for _, u := range m.uses {
		p.mu.Lock()
		um := p.members[memberKey(pc.root, u)]
		p.mu.Unlock()
		if um == nil || !um.builds(w) {
			continue
		}
		inputs = append(inputs, protocol.Input{Role: "upstream", Name: "upstream-" + u, Action: u + ":node:build", Output: um.out.Name()})
	}
	script := m.buildScript()
	var compiled []string // the member's build and type-check, which its tests follow
	if m.root && m.cfg.Build == "" {
		if _, ok := m.pj.Scripts[script]; ok && w.build && pc.verb != "test" {
			diags = append(diags, protocol.Diagnostic{Severity: protocol.SeverityInfo, Code: "node:build",
				Message: fmt.Sprintf("%s: the workspace root's %q script is not run: jk builds each of its packages with its own scripts ([node] build in the root jk.toml runs it)", m.label, script)})
		}
	} else if m.builds(w) {
		o := m.out
		build := protocol.Action{
			ID: prefix + "build", Member: m.id, Kind: KindBuild, Label: pmLabel(m.manager, script), Stage: "compile",
			Toolchain: tok,
			Inputs:    inputs,
			Outputs:   []protocol.OutputDecl{{Name: o.Name(), Path: o.Dir, Kind: "dir", Base: protocol.BaseMember, Optional: o.Framework == "plain" && m.cfg.Out == ""}},
			Key: protocol.KeyMaterial{Version: keyVersion, Material: []protocol.KeyItem{
				value("script", script), value("command", m.pj.Scripts[script]), value("out", o.Dir), value("manager", pm.identity)}},
			Run:  protocol.Run{Exec: &protocol.Exec{Argv: append(slices.Clone(pm.argv), m.manager.runArgs(script, nil)...), Env: env, Problems: tscProblems}},
			Cost: dirLock(m),
		}
		var stage *protocol.Action
		if pc.verb == "run" {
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
		compiled = append(compiled, build.ID)
		if stage != nil {
			acts = append(acts, *stage)
		}
	} else if w.build && pc.verb != "test" && !m.root {
		// A package with no build script is plain JavaScript: context (info). A script the
		// member's [node] build names that package.json lacks is a mistake to fix: a warning.
		sev := protocol.SeverityInfo
		if m.cfg.Build != "" {
			sev = protocol.SeverityWarning
		}
		diags = append(diags, protocol.Diagnostic{Severity: sev, Code: "node:build",
			Message: fmt.Sprintf("%s: package.json has no %q script: nothing is built", m.label, script)})
	}
	if tc := m.typeCheckScript(); tc != "" && w.build && !m.root {
		compiled = append(compiled, prefix+"check")
		acts = append(acts, protocol.Action{
			ID: prefix + "check", Member: m.id, Kind: KindCheck, Label: pmLabel(m.manager, tc), Stage: "compile",
			Toolchain: tok, Inputs: inputs,
			Key: protocol.KeyMaterial{Version: keyVersion, Material: []protocol.KeyItem{
				value("script", tc), value("command", m.pj.Scripts[tc]), value("manager", pm.identity)}},
			Run:  protocol.Run{Exec: &protocol.Exec{Argv: append(slices.Clone(pm.argv), m.manager.runArgs(tc, nil)...), Env: env, Problems: tscProblems}},
			Cost: dirLock(m),
		})
	}
	var applied []string
	if w.tests && (!m.root || m.cfg.Test != "") {
		t, tdiags, app := p.testAction(m, pc, pm, prefix, inputs, env)
		diags = append(diags, tdiags...)
		if t != nil {
			// Compile errors first, as every pack: the tests start after the member's build and
			// type-check passed, and do not run when one failed. A runner that transforms the
			// sources itself (Vitest) does not need the build's files, so this is an order, not
			// an input: it keys nothing.
			t.Deps = compiled
			t.Cost = dirLock(m)
			acts = append(acts, *t)
			if t.Tests != nil {
				applied = app
			}
		}
	}
	return acts, diags, applied
}

// buildScript is the script the member's build runs: [node] build, else "build".
func (m *member) buildScript() string {
	if m.cfg.Build != "" {
		return m.cfg.Build
	}
	return "build"
}

// builds reports whether the member plans a build action under w.
func (m *member) builds(w want) bool {
	if m.root && m.cfg.Build == "" {
		return false
	}
	_, ok := m.pj.Scripts[m.buildScript()]
	return ok && w.build
}

// typeCheckScript is the member's type-check script when it has one its build does not already
// run (typecheck, type-check, check-types, tsc), else "".
func (m *member) typeCheckScript() string {
	for _, s := range typeCheckScripts {
		text, ok := m.pj.Scripts[s]
		if !ok {
			continue
		}
		if b := m.pj.Scripts[m.buildScript()]; strings.Contains(b, "run "+s) || strings.Contains(b, " "+s+" ") || strings.HasSuffix(b, " "+s) || b == text {
			return ""
		}
		return s
	}
	return ""
}

// pmLabel is an action's label: the command a person would type.
func pmLabel(m Manager, script string) string {
	return m.Name + " run " + script
}

// installAction is the install root's frozen install, keyed on the lock, the manifests of every
// package it installs, the manager's settings and its identity.
func installAction(m *member, pm pmTool, tok string, plat protocol.Platform, env map[string]string) (protocol.Action, error) {
	mgr := m.manager
	if mgr.Lock == "" {
		lock := map[string]string{"npm": "package-lock.json", "pnpm": "pnpm-lock.yaml", "yarn": "yarn.lock", "bun": "bun.lock"}[mgr.Name]
		return protocol.Action{}, fmt.Errorf("%s: no %s: run %s install once and commit the lock, so jk installs exactly what it names", m.label, lock, mgr.Name)
	}
	args := mgr.installArgs()
	argv := append(slices.Clone(pm.argv), args...)
	marker := mgr.installMarker()
	if mgr.Name == "bun" {
		argv = append([]string{tool(plat, "node"), "-e", bunInstallScript, marker}, argv...)
	}
	inputs := []protocol.Input{
		{Role: "manifest", Path: "package.json"},
		{Role: "lock", Path: mgr.Lock},
	}
	for _, c := range installConfig {
		inputs = append(inputs, protocol.Input{Role: "config", Glob: c})
	}
	for _, d := range m.installs {
		inputs = append(inputs, protocol.Input{Role: "manifest", Glob: d + "/package.json"})
	}
	return protocol.Action{
		ID: m.id + ":node:install", Member: m.id, Kind: KindInstall, Label: mgr.Name + " " + strings.Join(args, " "), Stage: "resolve",
		Toolchain: tok,
		Inputs:    inputs,
		Outputs:   []protocol.OutputDecl{{Name: "modules", Path: marker, Kind: "file", Base: protocol.BaseMember, Store: protocol.StoreDigest, Optional: true}},
		Key: protocol.KeyMaterial{Version: keyVersion, Material: []protocol.KeyItem{
			value("command", mgr.Name+" "+strings.Join(args, " ")), value("manager", pm.identity), value("platform", plat.OS+"/"+plat.Arch)}},
		Run:  protocol.Run{Exec: &protocol.Exec{Argv: argv, Env: env}},
		Cost: dirLock(m),
	}, nil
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
	// tsc -b writes its build information beside the config: read by the next build, never a
	// source (as one it made every build after the first run again).
	ex = append(ex, "*.tsbuildinfo", "**/*.tsbuildinfo")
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
