package nodepack

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/protocol"
)

func TestWorkspaceMembers(t *testing.T) {
	pkg := `{"name":"x"}`
	tree := map[string]string{
		"packages/a/package.json":              pkg,
		"packages/b/package.json":              pkg,
		"packages/notes/README.md":             "",
		"packages/legacy/package.json":         pkg,
		"apps/web/package.json":                pkg,
		"apps/deep/inner/one/package.json":     pkg,
		"apps/node_modules/x/package.json":     pkg,
		"apps/.hidden/package.json":            pkg,
		"tools/package.json":                   pkg,
		"packages/a/node_modules/package.json": pkg,
	}
	cases := []struct {
		name, file, text string
		want             []string
	}{
		{"npm array", "package.json", `{"workspaces":["packages/*","tools"]}`, []string{".", "packages/a", "packages/b", "packages/legacy", "tools"}},
		{"negation drops a match", "package.json", `{"workspaces":["packages/*","!packages/legacy"]}`, []string{".", "packages/a", "packages/b"}},
		{"yarn's object form", "package.json", `{"workspaces":{"packages":["apps/*"],"nohoist":["**"]}}`, []string{".", "apps/web"}},
		{"double star at any depth, never node_modules or hidden", "package.json", `{"workspaces":["apps/**"]}`, []string{".", "apps/deep/inner/one", "apps/web"}},
		{"no workspaces: the root alone", "package.json", `{"name":"solo"}`, []string{"."}},
		{"outside the root is left out", "package.json", `{"workspaces":["../x","/abs"]}`, []string{"."}},
		{"pnpm block list", "pnpm-workspace.yaml", "# the packages\npackages:\n  - 'packages/*'   # libraries\n  - \"!packages/legacy\"\n  - tools\ncatalog:\n  react: ^19\n", []string{".", "packages/a", "packages/b", "tools"}},
		{"pnpm flow list", "pnpm-workspace.yaml", "packages: [apps/*, tools]\n", []string{".", "apps/web", "tools"}},
		{"pnpm settings only", "pnpm-workspace.yaml", "onlyBuiltDependencies:\n  - esbuild\n", []string{"."}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, tree)
			write(t, dir, map[string]string{c.file: c.text})
			if c.file != "package.json" {
				write(t, dir, map[string]string{"package.json": `{"name":"root"}`})
			}
			res, err := workspaceMembers(context.Background(), protocol.WorkspaceMembersParams{Root: dir, File: c.file})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(res.Members, c.want) {
				t.Fatalf("members %v, want %v", res.Members, c.want)
			}
		})
	}
	dir := t.TempDir()
	write(t, dir, map[string]string{"package.json": `{"workspaces": [`})
	if res, err := workspaceMembers(context.Background(), protocol.WorkspaceMembersParams{Root: dir, File: "package.json"}); err != nil || len(res.Diagnostics) != 1 || res.Diagnostics[0].Severity != protocol.SeverityError || res.Diagnostics[0].Location.Line != 1 {
		t.Fatalf("a broken package.json: %+v %v", res, err)
	}
	if _, err := workspaceMembers(context.Background(), protocol.WorkspaceMembersParams{Root: dir, File: "go.work"}); err == nil {
		t.Fatal("another pack's file is answered")
	}
}

// monorepo is an npm workspace: the root holds the lock; web uses lib by package name; lib
// builds with tsc into lib/; a Go module sits beside them.
func monorepo(t *testing.T, manager string) (string, []protocol.WorkspaceMember) {
	t.Helper()
	dir := t.TempDir()
	lock := map[string]string{"npm": "package-lock.json", "pnpm": "pnpm-lock.yaml", "yarn": "yarn.lock", "bun": "bun.lock"}[manager]
	files := map[string]string{
		"package.json":               `{"name":"mono","private":true,"workspaces":["packages/*"],"scripts":{"build":"npm run build --workspaces","test":"npm test --workspaces"}}`,
		lock:                         "{}",
		"packages/lib/package.json":  `{"name":"@mono/lib","scripts":{"build":"tsc -p .","typecheck":"tsc --noEmit"}}`,
		"packages/lib/tsconfig.json": "{\n  // emitted here\n  \"compilerOptions\": { \"outDir\": \"./lib\", },\n}\n",
		"packages/web/package.json":  `{"name":"web","dependencies":{"@mono/lib":"*","react":"19"},"scripts":{"build":"vite build","test":"vitest run"}}`,
		"packages/web/src/main.ts":   "",
		"svc/go.mod":                 "module svc\n",
	}
	if manager == "pnpm" {
		files["pnpm-workspace.yaml"] = "packages:\n  - packages/*\n"
		files["package.json"] = `{"name":"mono","private":true}`
	}
	write(t, dir, files)
	ws := []protocol.WorkspaceMember{
		{Member: ".", Dir: dir}, {Member: "packages/lib", Dir: filepath.Join(dir, "packages/lib")},
		{Member: "packages/web", Dir: filepath.Join(dir, "packages/web")}, {Member: "svc", Dir: filepath.Join(dir, "svc")},
	}
	return dir, ws
}

// readWorkspace reads every Node member of ws through one pack.
func readWorkspace(t *testing.T, p *Pack, root string, ws []protocol.WorkspaceMember) map[string]protocol.MemberReadResult {
	t.Helper()
	out := map[string]protocol.MemberReadResult{}
	for _, w := range ws {
		if !osfile.IsFile(filepath.Join(w.Dir, "package.json")) {
			continue
		}
		r, err := p.memberRead(context.Background(), protocol.MemberReadParams{Root: root, Member: w.Member, Dir: w.Dir, Workspace: ws})
		if err != nil {
			t.Fatal(err)
		}
		out[w.Member] = r
	}
	return out
}

func planWorkspace(t *testing.T, p *Pack, root string, ws []protocol.WorkspaceMember, verb string, env map[string]string) protocol.PlanResult {
	t.Helper()
	return planRequest(t, p, root, ws, verb, env, nil)
}

func planRequest(t *testing.T, p *Pack, root string, ws []protocol.WorkspaceMember, verb string, env map[string]string, req *protocol.BuildRequest) protocol.PlanResult {
	t.Helper()
	var members []protocol.PlanInput
	var tcs []protocol.BoundToolchain
	for _, w := range ws {
		if osfile.IsFile(filepath.Join(w.Dir, "package.json")) {
			members = append(members, protocol.PlanInput{Member: w.Member, Dir: w.Dir})
			tcs = append(tcs, protocol.BoundToolchain{Member: w.Member, Toolchain: "toolchain:node:24.21.0", Home: "/n"})
		}
	}
	// The members arrive in the workspace's order; install roots must still plan first.
	slices.Reverse(members)
	res, err := p.plan(protocol.PlanParams{Root: root, Verb: verb, Platform: protocol.Platform{OS: "linux", Arch: "amd64"}, Members: members, Toolchains: tcs, Env: env, Request: req})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func action(res protocol.PlanResult, id string) *protocol.Action {
	for i := range res.Actions {
		if res.Actions[i].ID == id {
			return &res.Actions[i]
		}
	}
	return nil
}

// A workspace installs once, at its root: each package depends on the root and on the packages
// it uses, takes the root's install and its packages' builds as inputs, and the root runs no
// build or test script of its own (they fan out to the packages jk builds one by one).
func TestPlanWorkspace(t *testing.T) {
	root, ws := monorepo(t, "npm")
	p := New(Options{})
	reads := readWorkspace(t, p, root, ws)
	if got := reads["packages/web"].DependsOn; !slices.Equal(got, []string{".", "packages/lib"}) {
		t.Fatalf("web depends on %v, want the root and lib", got)
	}
	if got := reads["packages/lib"].DependsOn; !slices.Equal(got, []string{"."}) {
		t.Fatalf("lib depends on %v", got)
	}
	if got := reads["."].DependsOn; len(got) != 0 {
		t.Fatalf("the root depends on %v", got)
	}
	res := planWorkspace(t, p, root, ws, "build", nil)
	var got []string
	for _, a := range res.Actions {
		got = append(got, a.ID)
	}
	want := []string{".:node:install", "packages/lib:node:build", "packages/lib:node:check", "packages/web:node:build", "packages/web:node:test"}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("actions %v, want %v (diags %+v)", got, want, res.Diagnostics)
	}
	if res.Actions[0].ID != ".:node:install" {
		t.Fatalf("the install root is not planned first: %s", res.Actions[0].ID)
	}
	install := action(res, ".:node:install")
	for _, g := range []string{"packages/lib/package.json", "packages/web/package.json"} {
		if !slices.ContainsFunc(install.Inputs, func(in protocol.Input) bool { return in.Glob == g }) {
			t.Errorf("the install is not keyed on %s: %+v", g, install.Inputs)
		}
	}
	if slices.ContainsFunc(install.Inputs, func(in protocol.Input) bool { return strings.HasPrefix(in.Glob, "svc/") }) {
		t.Errorf("the Go module's files key the install: %+v", install.Inputs)
	}
	web := action(res, "packages/web:node:build")
	if !slices.ContainsFunc(web.Inputs, func(in protocol.Input) bool { return in.Action == ".:node:install" && in.Output == "modules" }) {
		t.Errorf("web's build does not take the root's install: %+v", web.Inputs)
	}
	if !slices.ContainsFunc(web.Inputs, func(in protocol.Input) bool {
		return in.Action == "packages/lib:node:build" && in.Output == OutputStatic
	}) {
		t.Errorf("web's build does not take lib's: %+v", web.Inputs)
	}
	lib := action(res, "packages/lib:node:build")
	if lib.Outputs[0].Path != "lib" || lib.Outputs[0].Optional {
		t.Errorf("lib's tsc output is %+v, want lib/ from its tsconfig", lib.Outputs[0])
	}
	if len(lib.Run.Exec.Problems) == 0 || action(res, "packages/lib:node:check").Run.Exec.Argv[2] != "typecheck" {
		t.Errorf("tsc's errors are not read, or the type-check runs %v", action(res, "packages/lib:node:check").Run.Exec.Argv)
	}
	if !slices.ContainsFunc(res.Diagnostics, func(d protocol.Diagnostic) bool {
		return d.Severity == protocol.SeverityInfo && strings.Contains(d.Message, `workspace root's "build" script is not run`)
	}) {
		t.Errorf("the root's skipped build script is not said: %+v", res.Diagnostics)
	}
	root2 := action(res, "packages/web:node:test")
	if root2 == nil || slices.ContainsFunc(res.Actions, func(a protocol.Action) bool { return a.ID == ".:node:test" || a.ID == ".:node:build" }) {
		t.Errorf("the root runs its own scripts: %v", got)
	}

	// The members alone, planned after their install root's call: they still name its action.
	res = p.mustPlan(t, root, "build", "packages/web")
	if a := action(res, "packages/web:node:build"); a == nil || !slices.ContainsFunc(a.Inputs, func(in protocol.Input) bool { return in.Action == ".:node:install" }) {
		t.Fatalf("web alone: %+v", res)
	}
}

// A workspace root's test script runs when it starts a runner itself, over the whole workspace and
// after its packages are built; one that has the packages run their tests does not, and jk says so.
func TestPlanWorkspaceRootTests(t *testing.T) {
	for _, c := range []struct {
		name, scripts, packages string
		runs                    bool
	}{
		{"Vitest's projects", `"test":"vitest"`, `"test":"vitest run"`, true},
		{"through a script of its own, beside what its packages run", `"test":"pnpm run -r prepare && pnpm run unit run","unit":"vitest --coverage"`, `"test":"vitest run"`, true},
		{"a runner jk does not know", `"test":"tap packages"`, `"test":"tap"`, true},
		{"npm's workspaces", `"test":"npm test --workspaces --if-present"`, `"test":"vitest run"`, false},
		{"pnpm -r", `"test":"pnpm lint && pnpm -r test","lint":"eslint ."`, `"test":"vitest run"`, false},
		{"yarn's foreach", `"test":"yarn workspaces foreach -A run test"`, `"test":"vitest run"`, false},
		{"turbo", `"test":"turbo run test"`, `"test":"vitest run"`, false},
		{"nx, through a script", `"test":"pnpm run test:ci","test:ci":"nx run-many --targets=test"`, `"test":"vitest run"`, false},
		{"turbo, over test:unit", `"test":"turbo run test:unit"`, `"test:unit":"vitest run"`, false},
		{"turbo, over scripts jk does not run", `"test":"turbo run test:ci"`, `"test:ci":"vitest run"`, true},
		{"none", `"lint":"eslint ."`, `"test":"vitest run"`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, ws := monorepo(t, "npm")
			write(t, root, map[string]string{"package.json": `{"name":"mono","workspaces":["packages/*"],"scripts":{` + c.scripts + `}}`,
				"packages/web/package.json": `{"name":"web","scripts":{"build":"vite build",` + c.packages + `}}`,
				"packages/web/a.test.ts":    "", "packages/lib/b.test.ts": ""})
			p := New(Options{})
			readWorkspace(t, p, root, ws)
			res := planWorkspace(t, p, root, ws, "test", nil)
			said := slices.ContainsFunc(res.Diagnostics, func(d protocol.Diagnostic) bool {
				return strings.Contains(d.Message, `workspace root's "test" script is not run`)
			})
			if want := !c.runs && c.name != "none"; said != want {
				t.Errorf("said that it is not run: %v (%+v)", said, res.Diagnostics)
			}
			a := action(res, ".:node:test")
			if (a != nil) != c.runs {
				t.Fatalf("planned %v, want %v", a != nil, c.runs)
			}
			if a == nil {
				return
			}
			if want := []string{"packages/lib:node:build", "packages/web:node:build"}; !slices.Equal(slices.Sorted(slices.Values(a.Deps)), want) {
				t.Errorf("runs after %v, want %v", a.Deps, want)
			}
			in := a.Inputs[0]
			for f, source := range map[string]bool{"packages/web/src/main.ts": true, "packages/lib/b.test.ts": true, "packages/lib/lib/out.js": false, "packages/web/node_modules/x/i.js": false} {
				if in.Glob != "**" || excluded(f, in.Exclude) == source {
					t.Errorf("%s keys the root's tests: %v (%+v)", f, !source, in)
				}
			}
			if len(a.Cost.Locks) != 4 {
				t.Errorf("locks %v, want the root's and its packages' directories", a.Cost.Locks)
			}
		})
	}
}

// A package with no build script beside a root script that does the building is built by nothing jk
// runs: a warning with the remedy, for jk test only where a package's entry waits for the build. A
// root script that has the packages run their own scripts is context.
func TestPlanWorkspaceRootBuild(t *testing.T) {
	const none, info, warn = protocol.Severity(""), protocol.SeverityInfo, protocol.SeverityWarning
	built, source := `"main":"dist/index.js"`, `"main":"src/index.ts"`
	for _, c := range []struct {
		name, scripts, lib string
		build, test        protocol.Severity // the severity of what each verb says
	}{
		{"tsc -b", `"build":"tsc -b"`, built, warn, warn},
		{"tsc -b, its packages used as sources", `"build":"tsc -b"`, source, warn, none},
		{"a program, after a clean", `"build":"rimraf 'packages/*/dist' && node scripts/build.mjs"`, built, warn, warn},
		{"through scripts of its own", `"build":"run-s clean build:*","clean":"rm -rf dist","build:js":"rollup -c","build:types":"tsc -b"`, built, warn, warn},
		{"npm run", `"build":"npm run compile","compile":"tsc -b"`, built, warn, warn},
		{"--workspaces", `"build":"npm run build --workspaces --if-present"`, built, info, none},
		{"pnpm -r", `"build":"pnpm -r build"`, built, info, none},
		{"pnpm -r run, filtered", `"build":"pnpm -r --filter='./packages/*' run build"`, built, info, none},
		{"turbo", `"build":"turbo run build"`, built, info, none},
		{"nx", `"build":"nx run-many -t build"`, built, info, none},
		{"lerna", `"build":"lerna run build"`, built, info, none},
		{"through a script", `"build":"npm run build:all","build:all":"turbo build"`, built, info, none},
		{"both, and an entry nothing builds", `"build":"pnpm -r build && node scripts/bundle.mjs"`, built, warn, warn},
		{"both, and entries that are sources", `"build":"pnpm -r build && node scripts/docs.mjs"`, source, info, none},
		{"[node] build", `"build":"tsc -b"`, built, none, none},
		{"no script", `"lint":"eslint ."`, built, none, none},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, ws := monorepo(t, "npm")
			write(t, root, map[string]string{"package.json": `{"name":"mono","workspaces":["packages/*"],"scripts":{` + c.scripts + `}}`,
				"packages/lib/package.json": `{"name":"@mono/lib",` + c.lib + `}`, "packages/lib/src/index.ts": ""})
			for verb, want := range map[string]protocol.Severity{"build": c.build, "test": c.test} {
				p := New(Options{})
				if c.name == "[node] build" {
					for _, w := range ws[:3] {
						in := protocol.MemberReadParams{Root: root, Member: w.Member, Dir: w.Dir, Workspace: ws}
						if w.Member == "." {
							in.Tables = json.RawMessage(`{"node":{"build":"build"}}`)
						}
						if _, err := p.memberRead(context.Background(), in); err != nil {
							t.Fatal(err)
						}
					}
				} else {
					readWorkspace(t, p, root, ws)
				}
				res := planWorkspace(t, p, root, ws, verb, nil)
				var got protocol.Diagnostic
				for _, d := range res.Diagnostics {
					if d.Code == codeNotBuilt || strings.Contains(d.Message, `workspace root's "build" script is not run`) {
						got = d
					}
				}
				if got.Severity != want {
					t.Errorf("jk %s says %q (%s), want %q", verb, got.Severity, got.Message, want)
				}
				if want == warn && (got.Code != codeNotBuilt || !strings.Contains(got.Message, "nothing builds @mono/lib") || !strings.Contains(got.Message, `[node] build = "build" in the root jk.toml`)) {
					t.Errorf("jk %s: %+v", verb, got)
				}
			}
		})
	}
}

// jk test builds a package whose tests run, and what those use; not one that has no tests, nor what is
// only used by such a one. A build's own verb builds them all.
func TestTestBuildsWhatTheTestsNeed(t *testing.T) {
	for _, c := range []struct {
		name     string
		req      *protocol.BuildRequest
		verb     string
		kept     []string // planned, and not on demand
		onDemand []string
	}{
		{"web's tests use lib; site and its theme have none", nil, "test",
			[]string{".:node:install", "packages/web:node:build", "packages/web:node:test"}, []string{"packages/lib:node:build", "packages/site:node:build", "packages/theme:node:build"}},
		{"a selection of no test of web's", &protocol.BuildRequest{Tests: &protocol.TestSelection{Containers: []string{"packages/none"}}}, "test",
			[]string{".:node:install"}, []string{"packages/lib:node:build", "packages/site:node:build", "packages/theme:node:build", "packages/web:node:build"}},
		{"jk build", nil, "build",
			[]string{".:node:install", "packages/lib:node:build", "packages/lib:node:check", "packages/site:node:build", "packages/theme:node:build", "packages/web:node:build", "packages/web:node:test"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, ws := monorepo(t, "npm")
			write(t, root, map[string]string{
				"packages/site/package.json":  `{"name":"site","dependencies":{"theme":"*"},"scripts":{"build":"vite build"}}`,
				"packages/theme/package.json": `{"name":"theme","main":"dist/i.js","scripts":{"build":"tsc"}}`})
			for _, m := range []string{"packages/site", "packages/theme"} {
				ws = append(ws, protocol.WorkspaceMember{Member: m, Dir: filepath.Join(root, m)})
			}
			p := New(Options{})
			readWorkspace(t, p, root, ws)
			res := planRequest(t, p, root, ws, c.verb, nil, c.req)
			var kept, onDemand []string
			for _, a := range res.Actions {
				if a.OnDemand {
					onDemand = append(onDemand, a.ID)
				} else {
					kept = append(kept, a.ID)
				}
			}
			slices.Sort(kept)
			slices.Sort(onDemand)
			if !slices.Equal(kept, c.kept) || !slices.Equal(onDemand, c.onDemand) {
				t.Errorf("planned %v and on demand %v\nwant %v and %v", kept, onDemand, c.kept, c.onDemand)
			}
		})
	}
}

// The tests of a workspace's root need the builds of the packages they may be of: with an entry others
// import, or with test files, though no test script; not an application's.
func TestRootTestsNeedNoApplication(t *testing.T) {
	root, ws := monorepo(t, "npm")
	write(t, root, map[string]string{"package.json": `{"name":"mono","workspaces":["packages/*"],"scripts":{"test":"vitest run"}}`,
		"packages/lib/package.json":  `{"name":"@mono/lib","exports":{".":{"default":"./lib/i.js"}},"scripts":{"build":"tsc -p ."}}`,
		"packages/web/package.json":  `{"name":"web","scripts":{"build":"vite build"}}`,
		"packages/docs/package.json": `{"name":"docs","scripts":{"build":"next build"}}`, "packages/docs/node_modules/x/x.test.js": "", "packages/docs/pages/latest.tsx": ""})
	ws = append(ws, protocol.WorkspaceMember{Member: "packages/docs", Dir: filepath.Join(root, "packages/docs")})
	p := New(Options{})
	readWorkspace(t, p, root, ws)
	deps := func() []string {
		return slices.Sorted(slices.Values(action(planWorkspace(t, p, root, ws, "test", nil), ".:node:test").Deps))
	}
	if got := deps(); !slices.Equal(got, []string{"packages/lib:node:build"}) {
		t.Errorf("the root's tests need %v, want lib alone", got)
	}
	write(t, root, map[string]string{"packages/web/src/__tests__/page.ts": ""})
	if got := deps(); !slices.Equal(got, []string{"packages/lib:node:build", "packages/web:node:build"}) {
		t.Errorf("the root's tests need %v, want lib and web, which has a test file", got)
	}
}

// The root's [node] build, test and out are of the root's own package. Its packages keep their scripts,
// and their tests follow the root's build; version and package-manager are every member's.
func TestRootSettingsAreTheRootPackages(t *testing.T) {
	root, ws := monorepo(t, "npm")
	write(t, root, map[string]string{
		"package.json": `{"name":"mono","workspaces":["packages/*"],"scripts":{"bundle":"node b.mjs","unit":"node --test"}}`})
	const table = `{"node":{"build":"bundle","test":"unit","out":"out","version":"24"}}`
	p := New(Options{})
	for _, w := range ws[:3] {
		in := protocol.MemberReadParams{Root: root, Member: w.Member, Dir: w.Dir, Workspace: ws, RootTables: json.RawMessage(table)}
		if w.Member == "." {
			in.Tables, in.RootTables = in.RootTables, nil
		}
		r, err := p.memberRead(context.Background(), in)
		if err != nil || r.Toolchains[0].Request != "24" {
			t.Fatalf("%s: %+v %v", w.Member, r, err)
		}
	}
	res := planWorkspace(t, p, root, ws, "test", nil)
	for id, script := range map[string]string{".:node:build": "bundle", ".:node:test": "unit", "packages/lib:node:build": "build", "packages/web:node:build": "build", "packages/web:node:test": "test"} {
		if a := action(res, id); a == nil || a.Label != "npm run "+script {
			t.Errorf("%s: %+v, want npm run %s", id, a, script)
		}
	}
	if a := action(res, "packages/web:node:test"); a != nil && !slices.ContainsFunc(a.Inputs, func(in protocol.Input) bool { return in.Action == ".:node:build" }) {
		t.Errorf("web's tests are not keyed on the root's build: %+v", a.Inputs)
	}
	if a := action(res, "packages/lib:node:test"); a != nil {
		t.Errorf("lib has no tests: %+v", a)
	}

	// A root that is no package of its own (a jk.toml workspace) has settings for all.
	r, err := p.memberRead(context.Background(), protocol.MemberReadParams{Root: root, Member: "packages/web", Dir: ws[2].Dir, Workspace: ws[2:],
		RootTables: json.RawMessage(`{"node":{"out":"bundle"}}`)})
	if err != nil || len(r.Builds) != 1 || r.Builds[0].Dir != "bundle" {
		t.Errorf("%+v %v", r.Builds, err)
	}
}

// CI is in a test script's environment only when it is in the job's, and keys the run then. A tool that
// would watch without it has it; so have the installs and builds.
func TestTestsRunInTheJobsCI(t *testing.T) {
	for _, c := range []struct {
		name, script string
		env          map[string]string
		ci           string
		keyed        bool
		snapshots    bool
	}{
		{"none", "vitest run", nil, "", false, false},
		{"the job's", "vitest run", map[string]string{"CI": "1"}, "", true, false}, // the process has it from the job
		{"react-scripts watches", "react-scripts test", nil, "true", false, true},
		{"react-scripts in CI", "react-scripts test", map[string]string{"CI": "1"}, "", true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, map[string]string{"package-lock.json": "{}", "package.json": `{"name":"a","scripts":{"build":"tsc","test":"` + c.script + `"}}`})
			p := cached(t)
			ws := []protocol.WorkspaceMember{{Member: ".", Dir: dir}}
			readWorkspace(t, p, dir, ws)
			res := planWorkspace(t, p, dir, ws, "test", c.env)
			for _, id := range []string{".:node:install", ".:node:build"} {
				if got := action(res, id).Run.Exec.Env["CI"]; got != "true" {
					t.Errorf("%s has CI=%q", id, got)
				}
			}
			a := action(res, ".:node:test")
			if got := a.Run.Exec.Env["CI"]; got != c.ci {
				t.Errorf("the tests have CI=%q, want %q", got, c.ci)
			}
			if got := keyedOn(a, "CI"); got != c.keyed {
				t.Errorf("keyed on CI: %v", got)
			}
			if got := strings.Contains(a.Run.Exec.Env["JK_NODE_RUNNERS"], "--ci=false"); got != c.snapshots {
				t.Errorf("react-scripts writes snapshots: %v", got)
			}
		})
	}
}

// packageManager naming a manager jk does not drive is one error, at the root, that names it and those
// jk does, whatever lock file lies beside it; [node] package-manager chooses one all the same.
func TestUnknownPackageManager(t *testing.T) {
	root, ws := monorepo(t, "npm")
	write(t, root, map[string]string{"package.json": `{"name":"mono","packageManager":"nub@0.11.6","workspaces":["packages/*"]}`})
	p := New(Options{})
	readWorkspace(t, p, root, ws)
	res := planWorkspace(t, p, root, ws, "test", nil)
	const want = `mono: package.json's packageManager names nub, which jk does not support; it supports npm, pnpm, yarn, bun. To use one of those here, name it in the root jk.toml: [node] package-manager = "npm"`
	said := 0
	for _, d := range res.Diagnostics {
		if d.Severity == protocol.SeverityError && strings.Contains(d.Message, "nub") {
			said++
			if d.Message != want {
				t.Errorf("says %q", d.Message)
			}
		}
	}
	if said != 1 || len(res.Actions) > 0 {
		t.Errorf("said %d times, with %d actions", said, len(res.Actions))
	}
	for _, w := range ws[:3] {
		if _, err := p.memberRead(context.Background(), protocol.MemberReadParams{Root: root, Member: w.Member, Dir: w.Dir, Workspace: ws, RootTables: json.RawMessage(`{"node":{"package-manager":"npm"}}`)}); err != nil {
			t.Fatal(err)
		}
	}
	if a := action(planWorkspace(t, p, root, ws, "test", nil), ".:node:install"); a == nil || a.Run.Exec.Env["COREPACK_ENABLE_PROJECT_SPEC"] != "0" {
		t.Errorf("with [node] package-manager: %+v", a)
	}
}

// A file of a package without a test script is the root's to select and to run again; one of a package
// with its own is that package's.
func TestSelectInWorkspaceRootTests(t *testing.T) {
	root, ws := monorepo(t, "npm")
	write(t, root, map[string]string{"package.json": `{"name":"mono","workspaces":["packages/*"],"scripts":{"test":"vitest run"}}`,
		"packages/web/a.test.ts": "", "packages/lib/b.test.ts": ""})
	p := cached(t)
	readWorkspace(t, p, root, ws)
	whole := p.wholeTree(root, p.members.Get(root, "."))
	if got := whole.selectedFiles(root, []string{"packages/web/a.test.ts", "packages/lib/b.test.ts"}); !slices.Equal(got, []string{"packages/lib/b.test.ts"}) {
		t.Errorf("the root selects %v", got)
	}
	for _, f := range []string{"packages/web/a.test.ts", "packages/lib/b.test.ts"} {
		if got := whole.selector(root, runnerVitest, f, "adds"); got == nil || got.Container != f || got.Case != "adds" {
			t.Errorf("%s runs again as %+v", f, got)
		}
	}
}

func (p *Pack) mustPlan(t *testing.T, root, verb string, ids ...string) protocol.PlanResult {
	t.Helper()
	var members []protocol.PlanInput
	var tcs []protocol.BoundToolchain
	for _, id := range ids {
		m := p.members.Get(root, id)
		members = append(members, protocol.PlanInput{Member: id, Dir: m.dir})
		tcs = append(tcs, protocol.BoundToolchain{Member: id, Toolchain: "toolchain:node:24.21.0", Home: "/n"})
	}
	res, err := p.plan(protocol.PlanParams{Root: root, Verb: verb, Platform: protocol.Platform{OS: "linux", Arch: "amd64"}, Members: members, Toolchains: tcs})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// A package whose install root is a directory no member holds is told how to list it; a root
// whose install cannot be planned fails its packages with a pointer to its error.
func TestWorkspaceInstallRootMustBeAMember(t *testing.T) {
	root, ws := monorepo(t, "npm")
	p := New(Options{})
	r, err := p.memberRead(context.Background(), protocol.MemberReadParams{Root: root, Member: "packages/web", Dir: ws[2].Dir, Workspace: ws[1:]})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Diagnostics) != 1 || r.Diagnostics[0].Severity != protocol.SeverityError || !strings.Contains(r.Diagnostics[0].Message, `list "." in the root jk.toml's [workspace] members`) {
		t.Fatalf("diagnostics %+v", r.Diagnostics)
	}

	root, ws = monorepo(t, "pnpm") // no pnpm on PATH: the root fails, and says why; web points at it
	p = New(Options{})
	readWorkspace(t, p, root, ws)
	res := planWorkspace(t, p, root, ws, "build", map[string]string{"PATH": t.TempDir()})
	if len(res.Actions) != 0 {
		t.Fatalf("actions planned without pnpm: %+v", res.Actions)
	}
	var msgs []string
	for _, d := range res.Diagnostics {
		if d.Severity == protocol.SeverityError {
			msgs = append(msgs, d.Message)
		}
	}
	all := strings.Join(msgs, "\n")
	if !strings.Contains(all, "pnpm-lock.yaml names pnpm, which is not on PATH: install pnpm (https://pnpm.io/installation)") || !strings.Contains(all, "web: not built: its packages are installed by member .") {
		t.Fatalf("errors %q", msgs)
	}
}

func TestStripJSONC(t *testing.T) {
	in := "{\n // c \"x\"\n \"a\": \"// not a comment\", /* b */ \"o\": {\"outDir\": \"out\",},\n \"l\": [1, 2, /* t */],\n}"
	want := `{"a":"// not a comment","l":[1,2],"o":{"outDir":"out"}}`
	var v map[string]any
	if err := json.Unmarshal(stripJSONC([]byte(in)), &v); err != nil {
		t.Fatalf("%v: %s", err, stripJSONC([]byte(in)))
	}
	if b, _ := json.Marshal(v); string(b) != want {
		got := string(b)
		t.Fatalf("got %s, want %s", got, want)
	}
}

// member/read names what the member's build writes, and the script that does, when it has one.
func TestMemberReadBuilds(t *testing.T) {
	for _, c := range []struct {
		name, pkg, tables string
		want              []protocol.BuiltDir
	}{
		{"a build script", `{"scripts":{"build":"node b.mjs"}}`, "", []protocol.BuiltDir{{Dir: "dist", By: `the "build" script of package.json`}}},
		{"[node] build and out", `{"scripts":{"bundle":"node b.mjs"}}`, `{"node":{"build":"bundle","out":"public/js"}}`, []protocol.BuiltDir{{Dir: "public/js", By: `the "bundle" script of package.json`}}},
		{"none", `{"scripts":{"lint":"eslint ."}}`, "", nil},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(c.pkg), 0o644); err != nil {
			t.Fatal(err)
		}
		r, err := New(Options{}).memberRead(context.Background(), protocol.MemberReadParams{Root: dir, Member: ".", Dir: dir, Tables: json.RawMessage(c.tables)})
		if err != nil || !slices.Equal(r.Builds, c.want) {
			t.Errorf("%s: %+v, %v; want %+v", c.name, r.Builds, err, c.want)
		}
	}
}

// A dependency of the name of a member is that member only where the install links it: under one
// install root, or by a range that says so. The registry has packages of any name.
func TestMembersOfTheirOwnInstalls(t *testing.T) {
	for _, c := range []struct {
		name, versions string
		linked         bool
	}{
		{"the registry's", "^8.0.0", false},
		{"a directory", "file:../vite", true},
		{"a linked directory", "link:../vite/", true},
		{"another directory", "file:../other", false},
		{"its workspace's", "workspace:*", true},
	} {
		dir := t.TempDir()
		write(t, dir, map[string]string{
			"vite/package.json": `{"name":"vite"}`, "vite/package-lock.json": "{}",
			"web/package.json": `{"name":"web","devDependencies":{"vite":"` + c.versions + `"}}`, "web/package-lock.json": "{}",
		})
		ws := []protocol.WorkspaceMember{{Member: "vite", Dir: filepath.Join(dir, "vite")}, {Member: "web", Dir: filepath.Join(dir, "web")}}
		got := readWorkspace(t, New(Options{}), dir, ws)["web"].DependsOn
		if want := map[bool][]string{true: {"vite"}}[c.linked]; !slices.Equal(got, want) {
			t.Errorf("%s: web depends on %v, want %v", c.name, got, want)
		}
	}
}
