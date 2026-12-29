package nodepack

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

func write(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if filepath.Base(p) == "tsconfig.json" {
			body = configFor(t, dir, body)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDetectOutput(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		cfg   Config
		want  Output
	}{
		{"vite", map[string]string{"package.json": `{"devDependencies":{"vite":"8"}}`, "vite.config.ts": ""},
			Config{}, Output{Dir: "dist", Static: true, Framework: "vite"}},
		{"angular default project", map[string]string{"package.json": `{"name":"x"}`, "angular.json": `{"projects":{"shop":{"projectType":"application","architect":{"build":{"builder":"@angular/build:application","options":{}}}}}}`},
			Config{}, Output{Dir: "dist/shop/browser", Static: true, Framework: "angular"}},
		{"angular outputPath", map[string]string{"package.json": `{}`, "angular.json": `{"defaultProject":"a","projects":{"a":{"architect":{"build":{"builder":"@angular/build:application","options":{"outputPath":"out/a"}}}}}}`},
			Config{}, Output{Dir: "out/a/browser", Static: true, Framework: "angular"}},
		{"angular outputPath object", map[string]string{"package.json": `{}`, "angular.json": `{"projects":{"a":{"architect":{"build":{"options":{"outputPath":{"base":"dist/a","browser":""}}}}}}}`},
			Config{}, Output{Dir: "dist/a", Static: true, Framework: "angular"}},
		{"next standalone", map[string]string{"package.json": `{"dependencies":{"next":"16"}}`, "next.config.ts": `const c = { output: "standalone" };`},
			Config{}, Output{Dir: ".next", Entry: ".next/standalone/server.js", Framework: "next"}},
		{"next export", map[string]string{"package.json": `{}`, "next.config.mjs": `export default { output: 'export' }`},
			Config{}, Output{Dir: "out", Static: true, Framework: "next"}},
		{"next server", map[string]string{"package.json": `{}`, "next.config.js": `module.exports = {}`},
			Config{}, Output{Dir: ".next", Framework: "next"}},
		{"sveltekit adapter-node", map[string]string{"package.json": `{"devDependencies":{"@sveltejs/kit":"2","@sveltejs/adapter-node":"5"}}`},
			Config{}, Output{Dir: "build", Entry: "build/index.js", Framework: "sveltekit"}},
		{"sveltekit static", map[string]string{"package.json": `{"devDependencies":{"@sveltejs/kit":"2","@sveltejs/adapter-static":"3"}}`},
			Config{}, Output{Dir: "build", Static: true, Framework: "sveltekit"}},
		{"nuxt", map[string]string{"package.json": `{}`, "nuxt.config.ts": ""},
			Config{}, Output{Dir: ".output", Entry: ".output/server/index.mjs", Framework: "nuxt"}},
		{"plain", map[string]string{"package.json": `{}`}, Config{}, Output{Dir: "dist", Static: true, Framework: "plain"}},
		{"[node] out", map[string]string{"package.json": `{}`, "vite.config.js": ""}, Config{Out: "public/app/"},
			Output{Dir: "public/app", Static: true, Framework: "vite"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, c.files)
			pj, err := readPackageJSON(dir)
			if err != nil {
				t.Fatal(err)
			}
			if got := detectOutput(dir, pj, c.cfg); got != c.want {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestVersionRequest(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		want  string
		from  string
	}{
		{"nvmrc", map[string]string{".nvmrc": "v22.11.0\n", "package.json": `{"engines":{"node":">=20"}}`}, "22.11.0", ".nvmrc"},
		{"nvmrc lts", map[string]string{".nvmrc": "lts/jod\n", "package.json": `{}`}, "lts", ".nvmrc"},
		{"node-version", map[string]string{".node-version": "24\n", "package.json": `{}`}, "24", ".node-version"},
		{"engines", map[string]string{"package.json": `{"engines":{"node":"^22.12.0 || >=24"}}`}, "22.12.0", "package.json engines.node"},
		{"default", map[string]string{"package.json": `{}`}, DefaultMajor, ""},
		{"unreadable nvmrc word", map[string]string{".nvmrc": "node\n", "package.json": `{"engines":{"node":">=20"}}`}, "20", "package.json engines.node"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, c.files)
			pj, _ := readPackageJSON(dir)
			got, from := versionRequest(dir, pj)
			if got != c.want || from != c.from {
				t.Fatalf("got %q from %q, want %q from %q", got, from, c.want, c.from)
			}
		})
	}
}

func TestDetectManager(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		pm    string // package.json's packageManager
		cfg   Config
		want  Manager
	}{
		{"npm's lock", map[string]string{"package-lock.json": "{}"}, "", Config{}, Manager{Name: "npm", Lock: "package-lock.json"}},
		{"pnpm's lock wins over npm's", map[string]string{"pnpm-lock.yaml": "", "package-lock.json": "{}"}, "", Config{}, Manager{Name: "pnpm", Lock: "pnpm-lock.yaml"}},
		{"yarn 1", map[string]string{"yarn.lock": "# yarn lockfile v1\n"}, "", Config{}, Manager{Name: "yarn", Lock: "yarn.lock"}},
		{"yarn berry, pnp by default", map[string]string{"yarn.lock": "# This file is generated\n\n__metadata:\n  version: 8\n"}, "yarn@4.19.0", Config{},
			Manager{Name: "yarn", Lock: "yarn.lock", Berry: true, Linker: "pnp", Pin: "4.19.0"}},
		{"yarn berry's node-modules linker and release", map[string]string{"yarn.lock": "__metadata:\n", ".yarnrc.yml": "nodeLinker: node-modules\nyarnPath: .yarn/releases/yarn-4.19.0.cjs\n"}, "", Config{},
			Manager{Name: "yarn", Lock: "yarn.lock", Berry: true, Linker: "node-modules", YarnPath: ".yarn/releases/yarn-4.19.0.cjs"}},
		{"bun's text lock", map[string]string{"bun.lock": ""}, "", Config{}, Manager{Name: "bun", Lock: "bun.lock"}},
		{"no lock is npm", map[string]string{}, "", Config{}, Manager{Name: "npm"}},
		{"no lock, [node] names pnpm", map[string]string{}, "", Config{PackageManager: "pnpm"}, Manager{Name: "pnpm"}},
		{"no lock, packageManager pins pnpm", map[string]string{}, "pnpm@12.28.0+sha512.abc", Config{}, Manager{Name: "pnpm", Pin: "12.28.0"}},
		{"a pin of another manager is not this one's", map[string]string{"package-lock.json": "{}"}, "pnpm@12.28.0", Config{}, Manager{Name: "npm", Lock: "package-lock.json"}},
		{"a manager jk does not drive, beside a lock", map[string]string{"pnpm-lock.yaml": ""}, "nub@0.11.6", Config{}, Manager{Name: "pnpm", Lock: "pnpm-lock.yaml", Unknown: "nub"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, c.files)
			c.want.Dir = dir
			if got := detectManager(dir, &PackageJSON{PackageManager: c.pm}, c.cfg); got != c.want {
				t.Errorf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestParseConfig(t *testing.T) {
	cases := []struct {
		raw  string
		warn int
		err  string
	}{
		{`{"version":24,"out":"dist","build":"build:prod"}`, 0, ""},
		{`{"version":24,"dev-port":5173,"steps":[]}`, 2, ""},
		{`{"nonsense":1}`, 0, "[node] unknown key `nonsense` — expected one of: version, out, build, test, package-manager"},
		{`{"biuld":"x"}`, 0, "[node] unknown key `biuld`; did you mean `build`?"},
		{`{"out":"../x"}`, 0, "a path inside the member"},
	}
	for _, c := range cases {
		_, warn, err := parseConfig(json.RawMessage(c.raw))
		if c.err != "" {
			if err == nil || !strings.Contains(err.Message, c.err) {
				t.Errorf("%s: err %v, want %q", c.raw, err, c.err)
			}
			continue
		}
		if err != nil || len(warn) != c.warn {
			t.Errorf("%s: warn %v err %v, want %d warnings", c.raw, warn, err, c.warn)
		}
	}
}

func TestCatalog(t *testing.T) {
	rs := []Release{
		{Version: "v26.1.0", Files: []string{"linux-x64", "osx-arm64-tar", "win-x64-zip"}, LTS: false},
		{Version: "v24.21.0", Files: []string{"linux-x64", "linux-arm64", "osx-arm64-tar", "win-x64-zip"}, LTS: "Krypton"},
		{Version: "v16.20.2", Files: []string{"linux-x64"}, LTS: "Gallium"},
	}
	cases := []struct {
		plat protocol.Platform
		want []string // url suffixes
	}{
		{protocol.Platform{OS: "linux", Arch: "amd64"}, []string{"v26.1.0/node-v26.1.0-linux-x64.tar.xz", "v24.21.0/node-v24.21.0-linux-x64.tar.xz"}},
		{protocol.Platform{OS: "linux", Arch: "arm64"}, []string{"v24.21.0/node-v24.21.0-linux-arm64.tar.xz"}},
		{protocol.Platform{OS: "darwin", Arch: "arm64"}, []string{"v26.1.0/node-v26.1.0-darwin-arm64.tar.xz", "v24.21.0/node-v24.21.0-darwin-arm64.tar.xz"}},
		{protocol.Platform{OS: "windows", Arch: "amd64"}, []string{"v26.1.0/node-v26.1.0-win-x64.zip", "v24.21.0/node-v24.21.0-win-x64.zip"}},
		{protocol.Platform{OS: "linux", Arch: "riscv64"}, nil},
	}
	for _, c := range cases {
		es := Catalog(rs, c.plat)
		var got []string
		for _, e := range es {
			got = append(got, strings.TrimPrefix(e.URL, DistBase))
			if e.ChecksumURL != DistBase+"v"+e.Version+"/SHASUMS256.txt" || e.StripComponents != 1 {
				t.Errorf("%s: %+v", e.URL, e)
			}
			if lts := slices.Contains(e.Channels, "lts"); lts != (e.Version == "24.21.0") {
				t.Errorf("%s: channels %v", e.Version, e.Channels)
			}
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%v: got %v, want %v", c.plat, got, c.want)
		}
	}
}

func TestCollectJUnit(t *testing.T) {
	dir := t.TempDir()
	vitest := `<?xml version="1.0" encoding="UTF-8" ?>
<testsuites name="vitest tests" tests="3" failures="1" errors="0" time="0.01">
    <testsuite name="src/api.test.ts" timestamp="x" hostname="h" tests="3" failures="1" errors="0" skipped="1" time="0.004">
        <testcase classname="src/api.test.ts" name="greets" time="0.002"></testcase>
        <testcase classname="src/api.test.ts" name="fails" time="0.001"><failure message="expected 1 to be 2" type="AssertionError">AssertionError: expected 1 to be 2
    at src/api.test.ts:9:3</failure></testcase>
        <testcase classname="src/api.test.ts" name="later" time="0"><skipped/></testcase>
    </testsuite>
</testsuites>`
	nodeTest := `<?xml version="1.0" encoding="utf-8"?>
<testsuites>
	<testsuite name="math" time="0.001" tests="1" failures="0" skipped="0">
		<testcase name="adds" time="0.0005" classname="test"/>
	</testsuite>
	<testcase name="top" time="0.0002" classname="test" file="DIR/test/top.test.mjs"/>
</testsuites>`
	nodeTest = strings.ReplaceAll(nodeTest, "DIR", dir)
	write(t, dir, map[string]string{"v.xml": vitest, "n.xml": nodeTest, "src/api.test.ts": ""})
	res, err := collectJUnit("web", dir, dir, []string{filepath.Join(dir, "v.xml"), filepath.Join(dir, "n.xml"), filepath.Join(dir, "missing.xml")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var outcomes []string
	for _, c := range res.Cases {
		outcomes = append(outcomes, strings.Join(c.Test.Container, "/")+"#"+c.Test.Case+"="+string(c.Outcome))
	}
	want := []string{"web/src/api.test.ts#greets=passed", "web/src/api.test.ts#fails=failed", "web/src/api.test.ts#later=skipped", "web/test/top.test.mjs#top=passed", "web/math#adds=passed"}
	if !slices.Equal(outcomes, want) {
		t.Fatalf("got %v\nwant %v", outcomes, want)
	}
	if res.Cases[1].Message != "expected 1 to be 2" || !strings.Contains(res.Cases[1].Stack, "api.test.ts:9") || res.Cases[0].DurationMs != 2 {
		t.Fatalf("case detail %+v", res.Cases[1])
	}
	if l := res.Cases[1].Location; l == nil || *l != (protocol.Location{File: "src/api.test.ts", Line: 9, Col: 3}) {
		t.Fatalf("located at %+v", l)
	}
	if len(res.Containers) != 3 || res.Containers[0].Tests != 3 || res.Containers[0].Failed != 1 || res.Containers[0].Skipped != 1 {
		t.Fatalf("containers %+v", res.Containers)
	}
}

// readAndPlan reads a member through the pack and plans it for verb.
func readAndPlan(t *testing.T, dir string, tables string, verb string, req *protocol.BuildRequest, env map[string]string) protocol.PlanResult {
	t.Helper()
	p := New(Options{Index: StaticIndex{}})
	p.cacheDir = t.TempDir()
	in := protocol.MemberReadParams{Member: "web", Dir: dir, Name: "web"}
	if tables != "" {
		in.Tables = json.RawMessage(tables)
	}
	rd, err := p.memberRead(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if len(rd.Toolchains) != 1 || rd.Toolchains[0].Kind != Kind {
		t.Fatalf("toolchains %+v", rd.Toolchains)
	}
	res, err := p.plan(protocol.PlanParams{Verb: verb, Request: req, Platform: protocol.Platform{OS: "linux", Arch: "amd64"},
		Members:    []protocol.PlanInput{{Member: "web", Dir: dir}},
		Toolchains: []protocol.BoundToolchain{{Member: "web", Toolchain: "toolchain:node:24.21.0", Home: "/n"}}, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func ids(acts []protocol.Action) []string {
	var out []string
	for _, a := range acts {
		out = append(out, strings.TrimPrefix(a.ID, "web:node:"))
	}
	return out
}

func TestPlan(t *testing.T) {
	vite := map[string]string{
		"package.json":      `{"scripts":{"build":"vite build","test":"vitest run"},"devDependencies":{"vite":"8"}}`,
		"package-lock.json": "{}", "vite.config.ts": "", "src/main.ts": "",
	}
	cases := []struct {
		name    string
		files   map[string]string
		verb    string
		req     *protocol.BuildRequest
		want    []string
		applied []string
		diag    string
	}{
		{"build plans install, build, test", vite, "build", nil, []string{"install", "build", "test"}, nil, ""},
		{"skip tests", vite, "build", &protocol.BuildRequest{SkipTests: true}, []string{"install", "build"}, nil, ""},
		{"a check build", vite, "build", &protocol.BuildRequest{SkipKinds: []string{"node:t*"}}, []string{"install", "build"}, nil, ""},
		{"compile", vite, "compile", nil, []string{"install", "build"}, nil, ""},
		{"all suites run the default tier", vite, "test", &protocol.BuildRequest{Tests: &protocol.TestSelection{AllSuites: true}}, []string{"install", "build", "test"}, []string{"allSuites"}, ""},
		{"a named suite is not the Node tests'", vite, "test", &protocol.BuildRequest{Tests: &protocol.TestSelection{Suites: []string{"e2e"}}}, []string{"install", "build"}, nil, ""},
		{"run of a static site says there is no server", vite, "run", nil, []string{"install", "build"}, nil, "no server to start"},
		{"no lock fails loudly", map[string]string{"package.json": `{"scripts":{"build":"x"}}`}, "build", nil, nil, nil, "no package-lock.json"},
		{"pnpm not on PATH fails with the remedy", map[string]string{"package.json": `{}`, "pnpm-lock.yaml": ""}, "build", nil, nil, nil, "pnpm-lock.yaml names pnpm, which is not on PATH: install pnpm"},
		{"no build script is said", map[string]string{"package.json": `{}`, "package-lock.json": "{}"}, "build", nil, []string{"install"}, nil, `no "build" script`},
		{"npm's placeholder test is none", map[string]string{"package.json": `{"scripts":{"build":"b","test":"echo \"Error: no test specified\" && exit 1"}}`, "package-lock.json": "{}"}, "build", nil, []string{"install", "build"}, nil, ""},
		{"angular's vitest builder reports junit", map[string]string{"package.json": `{"scripts":{"build":"ng build","test":"ng test"}}`, "package-lock.json": "{}", "angular.json": `{"projects":{"a":{"architect":{"test":{"builder":"@angular/build:unit-test"}}}}}`}, "build", nil, []string{"install", "build", "test"}, nil, ""},
		{"next standalone runs from a staged server", map[string]string{"package.json": `{"scripts":{"build":"next build"}}`, "package-lock.json": "{}", "next.config.ts": `output: "standalone"`}, "run", nil, []string{"install", "build", "stage"}, nil, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, c.files)
			res := readAndPlan(t, dir, "", c.verb, c.req, nil)
			if got := ids(res.Actions); !slices.Equal(got, c.want) {
				t.Fatalf("actions %v, want %v (diags %+v)", got, c.want, res.Diagnostics)
			}
			if !slices.Equal(res.AppliedTests, c.applied) {
				t.Fatalf("applied %v, want %v", res.AppliedTests, c.applied)
			}
			var msgs []string
			for _, d := range res.Diagnostics {
				msgs = append(msgs, string(d.Severity)+": "+d.Message)
			}
			if (c.diag == "") != (len(msgs) == 0) || (c.diag != "" && !strings.Contains(strings.Join(msgs, "\n"), c.diag)) {
				t.Fatalf("diagnostics %q, want %q", msgs, c.diag)
			}
			if c.diag != "" && c.want == nil && !strings.HasPrefix(msgs[0], "error") {
				t.Fatalf("a member not built must be an error: %q", msgs)
			}
		})
	}
}

// A package without the default build script is plain JavaScript: said as context (info, off a
// person's terminal). A script the member's [node] build names that package.json lacks is a
// mistake: a warning.
func TestMissingBuildScriptSeverity(t *testing.T) {
	cases := []struct {
		name, tables string
		want         protocol.Severity
	}{
		{"default script absent", "", protocol.SeverityInfo},
		{"named script absent", `{"node":{"build":"bundle"}}`, protocol.SeverityWarning},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, map[string]string{"package.json": `{}`, "package-lock.json": "{}"})
			res := readAndPlan(t, dir, c.tables, "build", nil, nil)
			var got []protocol.Diagnostic
			for _, d := range res.Diagnostics {
				if d.Code == "node:build" {
					got = append(got, d)
				}
			}
			if len(got) != 1 || got[0].Severity != c.want {
				t.Fatalf("node:build diagnostics %+v, want one %s", got, c.want)
			}
		})
	}
}

// The source a build and its tests read leaves out what the framework's build writes beside the
// sources: next build's next-env.d.ts. What it keeps for itself in its output, its cache, is not
// stored.
func TestSourceInputsLeaveOutWhatTheBuildWrites(t *testing.T) {
	for _, c := range []struct {
		name  string
		files map[string]string
		out   bool // next-env.d.ts left out
	}{
		{"next", map[string]string{"package.json": `{"scripts":{"build":"next build"},"dependencies":{"next":"16"}}`, "package-lock.json": "{}", "next.config.ts": ""}, true},
		{"vite", map[string]string{"package.json": `{"scripts":{"build":"vite build"},"devDependencies":{"vite":"8"}}`, "package-lock.json": "{}", "vite.config.ts": ""}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, c.files)
			res := readAndPlan(t, dir, "", "build", nil, nil)
			var build *protocol.Action
			for i := range res.Actions {
				if res.Actions[i].Kind == KindBuild {
					build = &res.Actions[i]
				}
			}
			if build == nil {
				t.Fatalf("no build action: %+v", res)
			}
			if got := slices.Contains(build.Inputs[0].Exclude, "next-env.d.ts"); got != c.out {
				t.Errorf("next-env.d.ts left out: %v, want %v (%v)", got, c.out, build.Inputs[0].Exclude)
			}
			if got := slices.Contains(build.Outputs[0].Scratch, "cache"); got != c.out {
				t.Errorf("%s/cache left out of the store: %v, want %v", build.Outputs[0].Path, got, c.out)
			}
		})
	}
}

func TestPlanActionShapes(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, map[string]string{
		"package.json":      `{"scripts":{"build":"ng build","test":"node --test"}}`,
		"package-lock.json": "{}", "angular.json": `{"projects":{"a":{"architect":{"build":{"options":{}}}}}}`,
		"inner/jk.toml": "",
	})
	p := cached(t)
	if _, err := p.memberRead(context.Background(), protocol.MemberReadParams{Member: "web", Dir: dir, Name: "web",
		Workspace: []protocol.WorkspaceMember{{Member: "web", Dir: dir}, {Member: "web/inner", Dir: filepath.Join(dir, "inner")}}}); err != nil {
		t.Fatal(err)
	}
	res, err := p.plan(protocol.PlanParams{Verb: "build", Platform: protocol.Platform{OS: "windows", Arch: "amd64"},
		Members:    []protocol.PlanInput{{Member: "web", Dir: dir}},
		Toolchains: []protocol.BoundToolchain{{Member: "web", Toolchain: "toolchain:node:24.21.0"}}, Env: map[string]string{"VITE_API": "x", "PATH": "/usr/bin", "HOME": "/h"}})
	if err != nil {
		t.Fatal(err)
	}
	install, build, test := res.Actions[0], res.Actions[1], res.Actions[2]
	// npm runs as the bound Node with npm's script, never through npm.cmd and cmd.exe.
	if a := install.Run.Exec.Argv; a[0] != "${toolchain}/node.exe" || a[1] != "${toolchain}/node_modules/npm/bin/npm-cli.js" || a[2] != "ci" {
		t.Errorf("install argv %v", install.Run.Exec.Argv)
	}
	if o := install.Outputs[0]; o.Store != protocol.StoreMarked || o.Path != "node_modules" || o.Marker != "node_modules/.package-lock.json" || o.Base != protocol.BaseMember || !o.Optional {
		t.Errorf("install output %+v", o)
	}
	if o := build.Outputs[0]; o.Name != OutputStatic || o.Path != "dist/a/browser" || o.Base != protocol.BaseMember {
		t.Errorf("build output %+v", o)
	}
	src := build.Inputs[0]
	for _, want := range []string{"node_modules/**", "dist/a/browser/**", "inner/node_modules/**", "jk-results.md", ".angular/**", "*.tsbuildinfo", "**/*.tsbuildinfo"} {
		if !slices.Contains(src.Exclude, want) {
			t.Errorf("build source excludes %v, missing %s", src.Exclude, want)
		}
	}
	// What a script gets of the environment is in its key, by digest; the install reads what it reads.
	for _, a := range []protocol.Action{build, test} {
		var names []string
		for _, k := range a.Key.Material {
			names = append(names, k.Env...)
			if len(k.Env) > 0 && k.Value != nil {
				t.Errorf("%s: the plan holds the value of %v", a.ID, k.Env)
			}
		}
		if want := []string{"HOME", "PATH", "VITE_API"}; !slices.Equal(names, want) {
			t.Errorf("%s is keyed on %v, want %v", a.ID, names, want)
		}
	}
	if slices.ContainsFunc(install.Key.Material, func(k protocol.KeyItem) bool { return len(k.Env) > 0 }) {
		t.Errorf("the install is keyed on the environment: %+v", install.Key.Material)
	}
	if !slices.ContainsFunc(build.Inputs, func(in protocol.Input) bool { return in.Action == install.ID }) {
		t.Errorf("build does not take the install: %+v", build.Inputs)
	}
	if !strings.HasPrefix(test.Reports[0].Format, ReportTests) || !strings.Contains(test.Run.Exec.Env["NODE_OPTIONS"], "reporter.mjs") {
		t.Errorf("node --test report: %+v %v", test.Reports, test.Run.Exec.Env)
	}
}

// jk run starts a server a framework names and no other script: a project whose start script is its
// server is told so, with the command that runs it; one whose framework names a server is not.
func TestRunSaysThatAStartScriptIsNotRun(t *testing.T) {
	for _, c := range []struct {
		name string
		pkg  string
		also map[string]string
		want bool
	}{
		{"a build and a start script", `{"scripts":{"build":"tsc","start":"node dist/main.js"}}`, nil, true},
		{"a start script alone", `{"scripts":{"start":"node main.js"}}`, nil, true},
		{"no start script", `{"scripts":{"build":"tsc"}}`, nil, false},
		{"Next.js's server", `{"scripts":{"build":"next build","start":"next start"}}`, map[string]string{"next.config.ts": `output: "standalone"`}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			files := map[string]string{"package.json": c.pkg, "package-lock.json": "{}"}
			maps.Copy(files, c.also)
			write(t, dir, files)
			var said []string
			for _, d := range readAndPlan(t, dir, "", "run", nil, nil).Diagnostics {
				if d.Severity == protocol.SeverityWarning && d.Code == "node:run" {
					said = append(said, d.Message)
				}
			}
			if c.want != (len(said) == 1 && strings.Contains(said[0], "run `npm run start`")) || !c.want && len(said) > 0 {
				t.Errorf("warnings %q, want one: %v", said, c.want)
			}
		})
	}
}

// A member's scripts run in its directory and may write it (svelte-kit sync writes .svelte-kit
// from the build script and from the test script): every script action of one member holds one
// lock named for that directory, so none of them runs beside another, in one job or in two; jk's
// own staging, which writes only its output, holds none, and another member's lock is its own.
func TestScriptsOfOneMemberDoNotRunAtOnce(t *testing.T) {
	svelte := map[string]string{
		"package.json":      `{"scripts":{"build":"svelte-kit sync && vite build","test":"svelte-kit sync && svelte-check"}}`,
		"package-lock.json": "{}", "svelte.config.js": "", "src/app.html": "",
	}
	next := map[string]string{"package.json": `{"scripts":{"build":"next build","test":"node --test"}}`, "package-lock.json": "{}", "next.config.ts": `output: "standalone"`}
	for _, c := range []struct {
		name  string
		files map[string]string
		verb  string
		want  map[string]bool // action id (member-relative) -> holds the member's lock
	}{
		{"build plans install, build and test under one lock", svelte, "build", map[string]bool{"install": true, "build": true, "test": true}},
		{"run's staging holds none", next, "run", map[string]bool{"install": true, "build": true, "stage": false}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, c.files)
			res := readAndPlan(t, dir, "", c.verb, nil, nil)
			lock := "node:member-dir:" + filepath.Clean(dir)
			got := map[string]bool{}
			for _, a := range res.Actions {
				var locks []string
				if a.Cost != nil {
					locks = a.Cost.Locks
				}
				switch {
				case len(locks) == 0:
					got[strings.TrimPrefix(a.ID, "web:node:")] = false
				case slices.Equal(locks, []string{lock}):
					got[strings.TrimPrefix(a.ID, "web:node:")] = true
				default:
					t.Fatalf("%s holds %v, want none or [%s]", a.ID, locks, lock)
				}
			}
			if !maps.Equal(got, c.want) {
				t.Fatalf("holds the member's lock: %v, want %v", got, c.want)
			}
		})
	}
	// Two members: two locks.
	a, b := t.TempDir(), t.TempDir()
	write(t, a, svelte)
	write(t, b, svelte)
	la, lb := readAndPlan(t, a, "", "build", nil, nil).Actions[0].Cost, readAndPlan(t, b, "", "build", nil, nil).Actions[0].Cost
	if la == nil || lb == nil || slices.Equal(la.Locks, lb.Locks) {
		t.Fatalf("two members' locks %+v and %+v: want one each, distinct", la, lb)
	}
}

func TestDescriptor(t *testing.T) {
	d := New(Options{}).Descriptor()
	if d.Pack != "node" || d.Depth != protocol.DepthDelegate || d.Manifest.Toolchain != Kind || len(d.Toolchains) != 1 {
		t.Fatalf("%+v", d)
	}
	if !slices.ContainsFunc(d.NativeFiles, func(n protocol.NativeFile) bool { return n.Pattern == "package.json" && n.Role == "marker" }) {
		t.Fatalf("native files %+v", d.NativeFiles)
	}
	// Workspaces: a package.json naming them, and pnpm's own file; workspace/members answers.
	if !slices.ContainsFunc(d.NativeFiles, func(n protocol.NativeFile) bool {
		return n.Pattern == "package.json" && n.Role == "workspace" && n.Contains == `"workspaces"`
	}) || !slices.ContainsFunc(d.NativeFiles, func(n protocol.NativeFile) bool {
		return n.Pattern == "pnpm-workspace.yaml" && n.Role == "workspace" && n.Contains == ""
	}) ||
		!slices.Contains(d.Methods, "workspace/members") {
		t.Fatalf("workspace files %+v, methods %v", d.NativeFiles, d.Methods)
	}
	if !d.Toolchains[0].Catalog.FromPack || !slices.Contains(d.Methods, "toolchain/catalog") {
		t.Fatalf("catalog %+v %v", d.Toolchains[0].Catalog, d.Methods)
	}
}

func TestAngularVitestReports(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, map[string]string{"package.json": `{"scripts":{"test":"ng test"}}`, "package-lock.json": "{}",
		"angular.json": `{"projects":{"a":{"architect":{"test":{"builder":"@angular/build:unit-test"}}}}}`})
	res := readAndPlan(t, dir, "", "test", nil, nil)
	test := res.Actions[len(res.Actions)-1]
	if len(test.Reports) != 1 || test.Run.Exec.Env["JK_NODE_RUNNERS"] != `{"ng":[]}` {
		t.Fatalf("ng test with the Vitest builder writes no JUnit report: %+v %v", test.Reports, test.Run.Exec.Argv)
	}
	write(t, dir, map[string]string{"angular.json": `{"projects":{"a":{"architect":{"test":{"builder":"@angular/build:karma"}}}}}`})
	res = readAndPlan(t, dir, "", "test", nil, nil)
	// Not to watch, and no reporter.
	if test := res.Actions[len(res.Actions)-1]; test.Run.Exec.Env["JK_NODE_RUNNERS"] != `{"ng":false}` {
		t.Fatalf("Karma's builder is given %s", test.Run.Exec.Env["JK_NODE_RUNNERS"])
	}
}

// jk test -g runs a member's tests (the default tier's) unless [test] guard-suites leaves the
// default tier out, and says the node pack has no guard lane (the Java-only jk ran a front end's
// tests on every test run and no guard of its own).
func TestPlanGuard(t *testing.T) {
	files := map[string]string{"package.json": `{"scripts":{"build":"b","test":"node --test"}}`, "package-lock.json": "{}"}
	guard := &protocol.BuildRequest{Tests: &protocol.TestSelection{Guard: true}}
	cases := []struct {
		name, tables string
		want         []string
		applied      []string
		diag         string
	}{
		{"default guard suites", "", []string{"install", "build", "test"}, []string{"guard"}, "runs its tests"},
		{"guard suites naming the default tier", `{"test":{"guard-suites":["default","integration"]}}`, []string{"install", "build", "test"}, []string{"guard"}, "runs its tests"},
		{"guard suites leaving it out", `{"test":{"guard-suites":["integration"]}}`, []string{"install", "build"}, nil, "none of it"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, files)
			res := readAndPlan(t, dir, c.tables, "test", guard, nil)
			if got := ids(res.Actions); !slices.Equal(got, c.want) || !slices.Equal(res.AppliedTests, c.applied) {
				t.Fatalf("actions %v applied %v, want %v %v (diags %+v)", got, res.AppliedTests, c.want, c.applied, res.Diagnostics)
			}
			if len(res.Diagnostics) != 1 || res.Diagnostics[0].Severity != protocol.SeverityInfo ||
				!strings.Contains(res.Diagnostics[0].Message, "no guard lane") || !strings.Contains(res.Diagnostics[0].Message, c.diag) {
				t.Fatalf("diagnostics %+v", res.Diagnostics)
			}
		})
	}
}

// No step kind of the node pack is one its check verb plans for every member: the type-check runs
// only where package.json has the script, so a proof's answer never names it as not run.
func TestNoCheckDefault(t *testing.T) {
	for _, k := range StepKinds {
		if k.CheckDefault {
			t.Errorf("%s is declared planned by every check", k.Kind)
		}
	}
}

// A package.json that is none is the member's own problem, named where it is, not a failed request.
func TestMemberReadOfABrokenPackageJSON(t *testing.T) {
	for name, c := range map[string]struct {
		text      string
		line, col int
		why       string
	}{
		"a comma too many":  {"{\n  \"name\": \"x\",,\n}\n", 2, 15, "invalid character ','"},
		"cut short":         {"{\n  \"name\": \"x\",\n", 0, 0, "unexpected end"},
		"empty":             {"", 0, 0, "unexpected end"},
		"another structure": {"{\n  \"scripts\": [1]\n}\n", 2, 0, `"scripts" holds a JSON array`},
	} {
		dir := t.TempDir()
		write(t, dir, map[string]string{"package.json": c.text})
		res, err := New(Options{}).memberRead(context.Background(), protocol.MemberReadParams{Root: dir, Member: ".", Dir: dir})
		if err != nil || len(res.Diagnostics) != 1 {
			t.Errorf("%s: %+v %v", name, res, err)
			continue
		}
		d := res.Diagnostics[0]
		if d.Severity != protocol.SeverityError || !strings.Contains(d.Message, c.why) || d.Location.File != filepath.Join(dir, "package.json") || c.line > 0 && d.Location.Line != c.line || c.col > 0 && d.Location.Col != c.col {
			t.Errorf("%s: %+v %+v", name, d, d.Location)
		}
	}
}
