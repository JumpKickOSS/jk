package nodepack

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/packsdk"
	"jumpkick.build/jk/protocol"
)

// keyVersion is the producer version of every action key: bump it when an action's command or
// layout changes in a way its key material does not show.
const keyVersion = "node-4"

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
	// suites are the suites asked for: a member's Node tests belong to none, so each is unknown
	// here (PlanResult.unknownSuites) and jkd refuses the job rather than run no test, green.
	suites []string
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
		w.tests, w.suites = false, sel.Suites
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
	offline  bool
	// tested says the call planned tests for a member; matched are the selection's containers
	// that name a test file or directory of one (PlanResult.UnmatchedTests).
	tested  bool
	matched map[string]bool
	configs map[string][]string     // the shared configuration files of each directory looked in
	outside map[string]outsideReads // what each member planned reads outside its directory
	// installSums are the installs' digests worked out so far, "" for one that has none (installedFrom).
	installSums map[string]string
	trees       map[string]snapshot                // the outside source trees read so far (treeSnapshot)
	tsconfigs   map[string]tsReach                 // what each directory's tsconfig files lead to
	images      map[string]*protocol.ImageSettings // jk image's, by member; nil for another verb
	planned     []protocol.ImagePlan
}

// unmatched are the selection's containers that name no test file or directory of a member the
// call planned tests for; none when it planned no tests, since then it cannot tell.
func (pc *planCtx) unmatched() []string {
	if !pc.tested {
		return nil
	}
	var out []string
	for _, c := range pc.want.containers {
		if !pc.matched[c] {
			out = append(out, c)
		}
	}
	return out
}

// plan answers plan/actions: per member, the package manager's frozen install (at the member
// that holds the workspace's lock), the build script, a type-check script and the test script,
// each an exec action on the member's bound Node.
func (p *Pack) plan(in protocol.PlanParams) (protocol.PlanResult, error) {
	var out protocol.PlanResult
	pc := planCtx{root: in.Root, verb: in.Verb, env: in.Env, req: in.Request, want: wantFor(in.Verb, in.Request),
		tokens: map[string]string{}, homes: map[string]string{}, installs: map[string]bool{}, failed: map[string]bool{}, matched: map[string]bool{},
		configs: map[string][]string{}, outside: map[string]outsideReads{}, installSums: map[string]string{}, trees: map[string]snapshot{}, tsconfigs: map[string]tsReach{},
		images: map[string]*protocol.ImageSettings{}}
	pc.offline = in.Request != nil && in.Request.Offline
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
		if in.Verb == "image" && pi.Image != nil {
			pc.images[pi.Member] = pi.Image
		}
		m := p.members.Get(in.Root, pi.Member)
		if m == nil {
			out.Diagnostics = append(out.Diagnostics, packsdk.ErrDiag("node:plan", "", "member %s was not read", pi.Member))
			continue
		}
		ms = append(ms, m)
	}
	// Install roots first: the members installing through them take their install's output.
	sort.SliceStable(ms, func(i, j int) bool { return ms[i].installer == ms[i].id && ms[j].installer != ms[j].id })
	for _, m := range ms {
		if pc.tokens[m.id] == "" {
			out.Diagnostics = append(out.Diagnostics, packsdk.ErrDiag("node:plan", "", "%s: no Node.js is bound to the member", m.label))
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
	// A root's tests are of its packages, as built; a package's are too of a root whose build [node]
	// names, whether or not its package.json says that it uses it.
	for i := range out.Actions {
		t := &out.Actions[i]
		if t.Kind != KindTest {
			continue
		}
		m := p.members.Get(in.Root, t.Member)
		for _, a := range out.Actions {
			u := p.members.Get(in.Root, a.Member)
			if a.Kind != KindBuild || u == m {
				continue
			}
			if m.root && osfile.Holds(m.dir, u.dir) && (!a.OnDemand || testable(m, u)) || u.root && osfile.Holds(u.dir, m.dir) {
				t.Deps = append(slices.Clip(t.Deps), a.ID)
			}
		}
	}
	out.Images = pc.planned
	out.UnmatchedTests = pc.unmatched()
	if len(ms) > 0 {
		out.UnknownSuites = pc.want.suites
	}
	return out, nil
}

// testable reports whether the tests of a workspace's root m may be of its package u, one with no test
// script of its own: the root uses it, others can import or run it (package.json names an entry), or
// test files lie in it. An application that has neither is no test's.
func testable(m, u *member) bool {
	if slices.Contains(m.uses, u.id) {
		return true
	}
	for _, raw := range []json.RawMessage{u.pj.Main, u.pj.Module, u.pj.Types, u.pj.Typings, u.pj.Browser, u.pj.Exports, u.pj.Bin} {
		if len(jsonStrings(raw)) > 0 {
			return true
		}
	}
	exclude, found := sourceExcludes(u), false
	err := filepath.WalkDir(u.dir, func(f string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(u.dir, f)
		rel = filepath.ToSlash(rel)
		switch {
		case d.IsDir():
			if rel != "." && excluded(rel+"/x", exclude) {
				return fs.SkipDir
			}
		case !excluded(rel, exclude) && testFileName().MatchString(rel):
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found || err != nil // of a directory that cannot be read, nothing says that it has none
}

// testFileName is a test's file by the names runners look for: x.test.ts, x.spec.js, and what lies in
// __tests__ or test.
var testFileName = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`(^|/)(__tests__|tests?)/|\.(test|spec)(-d)?\.[cm]?[jt]sx?$`)
})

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
// no progress bars), and npm's notices off. A test script's is testEnv.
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

// scriptChatter are the lines a package manager writes around a script: what it starts, and that the
// script failed, in words that say nothing of why. A manager's own failure (no such script) is all
// it wrote, and is then given.
var scriptChatter = []string{
	`^> `, `^\$ `, `^npm (error|ERR!)`, `^(\[?ELIFECYCLE\]?|\[?ERR_PNPM_\w+\]?) `,
	`^error Command failed with exit code \d+\.$`, `^info Visit https://yarnpkg\.com/`, `^error: script "[^"]*" exited with code \d+$`,
}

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
	if m.installer != m.id && pc.failed[m.installer] {
		return fail("%s: not built: its packages are installed by member %s, which could not be planned (its error says why)", m.label, m.installer)
	}
	if u := m.manager.Unknown; u != "" && m.cfg.PackageManager == "" {
		return fail("%s: package.json's packageManager names %s, which jk does not support; it supports %s. To use one of those here, name it in the root jk.toml: [node] package-manager = %q", m.label, u, strings.Join(managers, ", "), m.manager.instead())
	}
	if !slices.Contains(managers, m.manager.Name) {
		return fail("%s: [node] package-manager names %s, which jk does not support; it supports %s", m.label, m.manager.Name, strings.Join(managers, ", "))
	}
	pm, err := findTool(m.manager, pc.env, plat, pc.homes[m.id], p.ownDir(), &p.versions)
	if err != nil {
		return fail("%s: %v", m.label, err)
	}
	env := scriptEnv(pm)
	if m.manager.Unknown != "" {
		// packageManager names another, and jk.toml this one: each manager's own refusal of that is off.
		maps.Copy(env, map[string]string{"COREPACK_ENABLE_PROJECT_SPEC": "0", "SKIP_YARN_COREPACK_CHECK": "1", "npm_config_package_manager_strict": "false", "npm_config_manage_package_manager_versions": "false"})
	}
	prefix := m.id + ":node:"
	var acts []protocol.Action
	var modules protocol.Input
	if m.installer == m.id {
		install, why, err := installAction(m, pm, tok, plat, env, pc.env, pc.offline)
		if err != nil {
			return fail("%s", err.Error())
		}
		if why != "" {
			diags = append(diags, protocol.Diagnostic{Severity: protocol.SeverityInfo, Code: "node:install",
				Message: fmt.Sprintf("%s: node_modules is not restored from jk's cache into another checkout: %s; npm ci runs there", m.label, why)})
		}
		acts = append(acts, install)
		pc.installs[m.id] = true
		modules = protocol.Input{Role: "modules", Action: install.ID, Output: "modules"}
	} else {
		modules = protocol.Input{Role: "modules", Action: m.installer + ":node:install", Output: "modules"}
	}
	sources := sourceInputs(m)
	for _, k := range slices.Sorted(maps.Keys(pc.env)) {
		if baked(k) {
			sources = append(sources, protocol.Input{Role: "env", Env: k})
		}
	}
	inputs := append(append([]protocol.Input{}, sources...), modules)
	outside := p.outsideReads(m, pc, w)
	pc.outside[m.id] = outside
	inputs = append(inputs, outside.inputs...)
	script := m.buildScript()
	var compiled []string // the member's build, which its tests follow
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
			Outputs:   []protocol.OutputDecl{{Name: o.Name(), Path: o.Dir, Kind: "dir", Base: protocol.BaseMember, Optional: o.Framework == "plain" && m.cfg.Out == "", Scratch: o.scratch()}},
			Key: protocol.KeyMaterial{Version: keyVersion, Material: []protocol.KeyItem{
				packsdk.Value("script", script), packsdk.Value("command", m.pj.Scripts[script]), packsdk.Value("out", o.Dir), packsdk.Value("manager", pm.identity)}},
			Run:  protocol.Run{Exec: &protocol.Exec{Argv: append(slices.Clone(pm.argv), m.manager.runArgs(script, nil)...), Env: env, Problems: tscProblems, Chatter: scriptChatter}},
			Cost: dirLock(m),
		}
		for i, f := range buildInfos(m) {
			build.Outputs = append(build.Outputs, protocol.OutputDecl{Name: fmt.Sprintf("build-info-%d", i+1), Path: f, Kind: "file", Base: protocol.BaseMember, Optional: true})
		}
		if set := pc.images[m.id]; set != nil {
			laid, img, err := imageOf(m, pc, pm, build, *set)
			if err != nil {
				return fail("%s: %v", m.label, err)
			}
			acts = append(acts, laid...)
			if img != nil {
				pc.planned = append(pc.planned, *img)
			}
		}
		var stage *protocol.Action
		if pc.verb == "run" {
			switch {
			case o.Framework == "next" && o.Entry != "":
				stage = nextStage(m, tok, plat, prefix, build.ID, o)
			case o.Entry != "":
				rel := strings.TrimPrefix(o.Entry, o.Dir+"/")
				build.Program = &protocol.Program{Name: ".", Output: o.Name(), Argv: []string{tool(plat, "node"), "${output:" + o.Name() + "}/" + rel}}
			case m.pj.Scripts["start"] == "":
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
	if pc.verb == "run" && w.build && m.pj.Scripts["start"] != "" &&
		!slices.ContainsFunc(acts, func(a protocol.Action) bool { return a.Program != nil }) {
		diags = append(diags, protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: "node:run",
			Message: fmt.Sprintf("%s: package.json's \"start\" script is not run: %s; run `%s`", m.label, unsupportedKeys["start"], pmLabel(m.manager, "start"))})
	}
	if tc := m.typeCheckScript(); tc != "" && w.build && !m.root {
		check := protocol.Action{
			ID: prefix + "check", Member: m.id, Kind: KindCheck, Label: pmLabel(m.manager, tc), Stage: "check",
			Toolchain: tok, Inputs: inputs,
			Key: protocol.KeyMaterial{Version: keyVersion, Material: []protocol.KeyItem{
				packsdk.Value("script", tc), packsdk.Value("command", m.pj.Scripts[tc]), packsdk.Value("manager", pm.identity)}},
			Run:  protocol.Run{Exec: &protocol.Exec{Argv: append(slices.Clone(pm.argv), m.manager.runArgs(tc, nil)...), Env: env, Problems: tscProblems, Chatter: scriptChatter}},
			Cost: dirLock(m),
		}
		if spec, ok := hostCheck(m.pj.Scripts[tc]); ok {
			// The script is `tsc --noEmit`: the workspace's TypeScript host answers it, warm.
			host, err := p.tsHostState()
			switch {
			case host != "":
				_, digest := tsHostScript()
				check.Run = protocol.Run{Worker: &protocol.WorkerRun{Pool: PoolTS, Spec: spec.raw()}}
				check.Key.Material = []protocol.KeyItem{packsdk.Value("script", tc), packsdk.Value("command", m.pj.Scripts[tc]), packsdk.Value("checker", digest)}
				check.Cost.ReserveBytes = tsCheckEstimate(m.dir, m.out.Dir)
			case err != nil:
				diags = append(diags, protocol.Diagnostic{Severity: protocol.SeverityInfo, Code: "node:tshost",
					Message: fmt.Sprintf("%s: %s runs as its script: jk's TypeScript host could not be written (%v)", m.label, tc, err)})
			}
		}
		acts = append(acts, check)
	}
	var applied []string
	if w.tests && m.root && m.pj.Scripts["test"] != "" && !p.runsTests(pc.root, m) {
		diags = append(diags, protocol.Diagnostic{Severity: protocol.SeverityInfo, Code: "node:test",
			Message: fmt.Sprintf("%s: the workspace root's \"test\" script is not run: it runs its packages' scripts, and jk runs each of those itself ([node] test in the root jk.toml runs it)", m.label)})
	} else if w.tests {
		tm, inputs := m, inputs
		if m.root {
			tm = p.wholeTree(pc.root, m)
			inputs = append(sourceInputs(tm), inputs[1:]...)
		}
		if _, ok := pc.env[ciEnv]; ok {
			inputs = append(slices.Clip(inputs), protocol.Input{Role: "env", Env: ciEnv})
		}
		t, tdiags, app := p.testAction(tm, pc, pm, prefix, inputs, env)
		diags = append(diags, tdiags...)
		if t != nil {
			// The tests start after the member's build passed and do not run when it failed: a
			// runner may run the built files. A runner that transforms the sources itself
			// (Vitest) does not need them, so this is an order, not an input: it keys nothing.
			// The type-check writes nothing the tests could read, so they do not wait on it: a
			// type error and a failing test are both reported by one build.
			t.Deps = compiled
			t.Cost = dirLock(m)
			if m.root {
				for _, n := range m.nested {
					t.Cost.Locks = append(t.Cost.Locks, dirLock(&member{dir: filepath.Join(m.dir, filepath.FromSlash(n))}).Locks...)
				}
			}
			acts = append(acts, *t)
			if t.Tests != nil {
				applied = app
			}
		}
	}
	if pc.verb == "test" && !slices.ContainsFunc(acts, func(a protocol.Action) bool { return a.Kind == KindTest }) {
		// No test of the member runs: its type-check is nobody's here, and its build only another's.
		acts = slices.DeleteFunc(acts, func(a protocol.Action) bool { return a.Kind == KindCheck })
		for i := range acts {
			acts[i].OnDemand = acts[i].Kind == KindBuild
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

// installAction is the install root's frozen install, keyed on what decides the tree it writes:
// the lock, the manifests of every package it installs, the manager's settings files (the
// project's and the person's), its identity, the bound Node (the action's toolchain), the platform,
// and the variables of the job's environment the manager reads (NODE_ENV, npm_config_* and its own:
// settingsEnv), but those that change nothing it writes (a cache's place, offline, output). npm's
// tree is a marked output, restored from the cache into another checkout (installOutputs); why is
// "" then, else it says why not, when npm is the manager.
func installAction(m *member, pm pmTool, tok string, plat protocol.Platform, env, jobEnv map[string]string, offline bool) (_ protocol.Action, why string, _ error) {
	mgr := m.manager
	if mgr.Lock == "" {
		lock := map[string]string{"npm": "package-lock.json", "pnpm": "pnpm-lock.yaml", "yarn": "yarn.lock", "bun": "bun.lock"}[mgr.Name]
		install := mgr.Name + " install"
		if mgr.Name == "npm" {
			install += " --package-lock" // a project's .npmrc may turn the lock off (package-lock=false)
		}
		return protocol.Action{}, "", fmt.Errorf("%s: no %s: run %s once and commit the lock, so jk installs exactly what it names", m.label, lock, install)
	}
	args := mgr.installArgs()
	run := args
	var problems []protocol.ProblemPattern
	if offline {
		// Not keyed: an offline install writes what an online one does, or fails.
		run, env = mgr.offline(args, env)
		problems = []protocol.ProblemPattern{packsdk.OfflineProblem(mgr.Name+" "+args[0], offlineMiss)}
	}
	argv := append(slices.Clone(pm.argv), run...)
	marker := mgr.installMarker()
	if mgr.Name == "bun" {
		words, err := spawnWords(argv)
		if err != nil {
			return protocol.Action{}, "", fmt.Errorf("%s: %w", m.label, err)
		}
		argv = append([]string{tool(plat, "node"), "-e", bunInstallScript, marker}, words...)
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
	for _, k := range slices.Sorted(maps.Keys(jobEnv)) {
		if installReads(mgr, k) {
			inputs = append(inputs, protocol.Input{Role: "env", Env: k})
		}
	}
	platform := plat.OS + "/" + plat.Arch
	if plat.Libc != "" {
		platform += "/" + plat.Libc
	}
	material := []protocol.KeyItem{
		packsdk.Value("command", mgr.Name+" "+strings.Join(args, " ")), packsdk.Value("manager", pm.identity), packsdk.Value("platform", platform)}
	for _, rc := range userConfigs(mgr, jobEnv, plat) {
		material = append(material, packsdk.Personal("user-config "+filepath.Base(rc), packsdk.FileDigest(rc)))
	}
	outputs, why := installOutputs(m, marker)
	return protocol.Action{
		ID: m.id + ":node:install", Member: m.id, Kind: KindInstall, Label: mgr.Name + " " + strings.Join(args, " "), Stage: "resolve",
		Toolchain: tok,
		Inputs:    inputs,
		Outputs:   outputs,
		Key:       protocol.KeyMaterial{Version: keyVersion, Material: material},
		Run:       protocol.Run{Exec: &protocol.Exec{Argv: argv, Env: env, Problems: problems}},
		Cost:      dirLock(m),
	}, why, nil
}

// installLifecycle are the scripts of the project's own packages an install runs (npm's, for the
// root and each workspace package): what they write, they may write anywhere.
var installLifecycle = []string{"preinstall", "install", "postinstall", "prepublish", "preprepare", "prepare", "postprepare"}

// installOutputs are the install's outputs. npm ci removes node_modules and writes it whole, its
// dependencies' install scripts writing inside their own packages: the tree, and each workspace
// package's own node_modules (where npm puts a version the root's cannot hold), are marked
// outputs judged by npm's marker, restored from the cache into another checkout. Not when the
// project's own packages have install scripts or executables: the scripts run, and the executables
// are made executable, outside node_modules, which no restore would do (why says so). The other
// managers keep the marker's digest alone: pnpm and Bun lay their trees down from their own stores
// (links and clones), and Yarn's trees carry state outside them. Their node_modules trees are still
// the install's outputs, judged by the marker (store digest with a marker): a tool's cache under
// them (Vitest's, Vite's) is no change of the install, nor of a tree input holding them (a Go
// module's tests whose web member sits inside it). Yarn's Plug'n'Play has no tree: its marker alone.
func installOutputs(m *member, marker string) ([]protocol.OutputDecl, string) {
	digest := []protocol.OutputDecl{{Name: "modules", Path: marker, Kind: "file", Base: protocol.BaseMember, Store: protocol.StoreDigest, Optional: true}}
	if strings.HasPrefix(marker, "node_modules/") {
		digest = []protocol.OutputDecl{{Name: "modules", Path: "node_modules", Kind: "dir", Base: protocol.BaseMember, Store: protocol.StoreDigest, Marker: marker, Optional: true}}
		for i, d := range m.installs {
			digest = append(digest, protocol.OutputDecl{Name: fmt.Sprintf("modules-%d", i+1), Path: d + "/node_modules", Kind: "dir", Base: protocol.BaseMember, Store: protocol.StoreDigest, Marker: marker, Optional: true})
		}
	}
	if m.manager.Name != "npm" {
		return digest, ""
	}
	pkgs := map[string]*PackageJSON{".": m.pj}
	for _, d := range m.installs {
		pj, err := readPackageJSON(filepath.Join(m.dir, filepath.FromSlash(d)))
		if err != nil {
			return digest, fmt.Sprintf("%s/package.json: %v", d, err)
		}
		pkgs[d] = pj
	}
	for _, d := range slices.Sorted(maps.Keys(pkgs)) {
		pj, where := pkgs[d], "package.json"
		if d != "." {
			where = d + "/package.json"
		}
		for _, s := range installLifecycle {
			if _, ok := pj.Scripts[s]; ok {
				return digest, fmt.Sprintf("%s has a %q script, which npm ci runs and which may write outside node_modules", where, s)
			}
		}
		if d != "." && (len(pj.Bin) > 0 && string(pj.Bin) != "null" || pj.Directories.Bin != "") {
			return digest, fmt.Sprintf("%s names executables, which npm ci makes executable in the package itself", where)
		}
	}
	outs := []protocol.OutputDecl{{Name: "modules", Path: "node_modules", Kind: "dir", Base: protocol.BaseMember, Store: protocol.StoreMarked, Marker: marker, Optional: true}}
	for i, d := range m.installs {
		outs = append(outs, protocol.OutputDecl{Name: fmt.Sprintf("modules-%d", i+1), Path: d + "/node_modules", Kind: "dir", Base: protocol.BaseMember, Store: protocol.StoreMarked, Marker: marker, Optional: true})
	}
	return outs, ""
}

// quietInstallEnv are the variables of the manager's settings that change nothing an install
// writes: where its cache is, whether it may use the network, what it prints. The person's own
// settings file (userconfig) is keyed by its content (userConfigs).
var quietInstallEnv = []string{"cache", "offline", "prefer_offline", "prefer_online", "loglevel", "progress", "color",
	"update_notifier", "fund", "audit", "timing", "logs_dir", "logs_max", "yes", "userconfig",
	"cache_folder", "enable_telemetry", "enable_progress_bars", "enable_global_cache", "enable_offline_mode",
	"store_dir", "cache_dir", "state_dir", "reporter", "network_concurrency",
	"verbose_fetch", "max_http_requests", "http_idle_timeout", "http_retry_backoff", "http_retry_count"}

// settingsEnv is what each manager's own variables start with, beside npm's npm_config_, which every
// manager has read at some version. Their letter case is not judged: npm and Yarn take any, pnpm all
// small or all capital, Bun capitals.
var settingsEnv = map[string]string{"pnpm": "pnpm_config_", "yarn": "yarn_", "bun": "bun_config_"}

// bunGlobalStore has Bun link an isolated tree out of a store all projects share.
const bunGlobalStore = "BUN_INSTALL_GLOBAL_STORE"

// installReads reports whether the manager's install reads the job's variable name in a way that
// changes what it writes.
func installReads(mgr Manager, name string) bool {
	if name == "NODE_ENV" || name == bunGlobalStore && mgr.Name == "bun" {
		return true
	}
	lower := strings.ToLower(name)
	setting, ok := strings.CutPrefix(lower, "npm_config_")
	if own := settingsEnv[mgr.Name]; !ok && own != "" {
		setting, ok = strings.CutPrefix(lower, own)
	}
	if !ok {
		return false
	}
	setting = strings.ReplaceAll(setting, "-", "_")
	return !slices.Contains(quietInstallEnv, setting)
}

// userConfigs are the person's own settings files the manager reads: npm's (npm_config_userconfig,
// else ~/.npmrc; every manager reads its registry and auth settings), and the manager's own.
func userConfigs(mgr Manager, env map[string]string, plat protocol.Platform) []string {
	home := env["HOME"]
	if plat.OS == "windows" && env["USERPROFILE"] != "" {
		home = env["USERPROFILE"]
	}
	var out []string
	rc := ""
	for k, v := range env {
		if strings.EqualFold(k, "npm_config_userconfig") && v != "" {
			rc = v
		}
	}
	if rc == "" && home != "" {
		rc = filepath.Join(home, ".npmrc")
	}
	if rc != "" {
		out = append(out, rc)
	}
	config := env["XDG_CONFIG_HOME"]
	switch {
	case mgr.Name == "yarn" && home != "":
		out = append(out, filepath.Join(home, map[bool]string{true: ".yarnrc.yml", false: ".yarnrc"}[mgr.Berry]))
	case mgr.Name == "bun" && cmp.Or(config, home) != "":
		out = append(out, filepath.Join(cmp.Or(config, home), ".bunfig.toml"))
	case mgr.Name == "pnpm":
		dir := ""
		switch local := env["LOCALAPPDATA"]; {
		case config != "":
			dir = filepath.Join(config, "pnpm")
		case plat.OS == "windows" && local != "":
			dir = filepath.Join(local, "pnpm", "config")
		case plat.OS == "darwin" && home != "":
			dir = filepath.Join(home, "Library", "Preferences", "pnpm")
		case home != "":
			dir = filepath.Join(home, ".config", "pnpm")
		}
		if dir != "" {
			out = append(out, filepath.Join(dir, "config.yaml"), filepath.Join(dir, "auth.ini"), filepath.Join(dir, "rc"))
		}
	}
	return out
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

// outputNames are directories that hold a build's output and nothing else, by their name.
var outputNames = []string{"dist", "build", "out"}

// outputTop is the directory a build whose output is dir writes in: dir, or a directory above it
// that is an output by its name, since a build writes beside its output too (ng build's
// dist/<app>/3rdpartylicenses.txt beside dist/<app>/browser). A directory above it of any other
// name holds sources (web/dist, src/generated).
func outputTop(dir string) string {
	segs := strings.Split(dir, "/")
	for i, s := range segs {
		if slices.Contains(outputNames, s) {
			return strings.Join(segs[:i+1], "/")
		}
	}
	return dir
}

// neverSources are the exclude patterns of what is no source in any project's directory.
func neverSources() []string {
	var ex []string
	for _, d := range neverInput {
		ex = append(ex, d+"/**")
	}
	ex = append(ex, jkFiles...)
	// tsc -b writes its build information beside the config (buildInfos), never a source (as one it
	// made every build after the first run again).
	return append(ex, "*.tsbuildinfo", "**/*.tsbuildinfo")
}

// sourceInputs are the member's files every build and test reads: all of them but sourceExcludes.
func sourceInputs(m *member) []protocol.Input {
	return []protocol.Input{{Role: "source", Glob: "**", Exclude: sourceExcludes(m)}}
}

// sourceExcludes are the member's files that are no source: neverSources, the build's output, what
// the framework's build writes beside its sources, and nested members.
func sourceExcludes(m *member) []string {
	if m.whole != nil {
		return m.whole
	}
	ex := neverSources()
	if m.out.Dir != "" {
		ex = append(ex, outputTop(m.out.Dir)+"/**")
	}
	if m.out.Framework == "next" {
		// next build writes next-env.d.ts into the project on every build: an input, it made the
		// build after a first one run again.
		ex = append(ex, "next-env.d.ts")
	}
	for _, n := range m.nested {
		ex = append(ex, n+"/**")
	}
	sort.Strings(ex)
	return ex
}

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
		Key:     protocol.KeyMaterial{Version: keyVersion, Material: []protocol.KeyItem{packsdk.Value("script", nextStageScript)}},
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
