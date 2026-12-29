package nodepack

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/protocol"
)

// installPrint is what jkd keys the install on, as far as the plan says it: its toolchain, its
// key material, each input by role and name, an environment input with the job's value, a path
// or glob input with the content of the files it names (jkd digests them; here they are hashed
// the same way for the comparison).
func installPrint(t *testing.T, a *protocol.Action, dir string, env map[string]string) string {
	t.Helper()
	var parts []string
	parts = append(parts, "toolchain "+a.Toolchain)
	for _, k := range a.Key.Material {
		parts = append(parts, "key "+k.Name+"="+*k.Value)
	}
	for _, o := range a.Outputs {
		parts = append(parts, fmt.Sprintf("output %s %s %s %s %s", o.Name, o.Path, o.Kind, o.Store, o.Marker))
	}
	hash := func(p string) string {
		b, err := os.ReadFile(p)
		if err != nil {
			return "absent"
		}
		h := sha256.Sum256(b)
		return hex.EncodeToString(h[:8])
	}
	for _, in := range a.Inputs {
		switch {
		case in.Env != "":
			v, ok := env[in.Env]
			parts = append(parts, fmt.Sprintf("env %s=%q %v", in.Env, v, ok))
		case in.Path != "":
			parts = append(parts, "path "+in.Path+" "+hash(filepath.Join(dir, in.Path)))
		case in.Glob != "":
			matches, _ := filepath.Glob(filepath.Join(dir, filepath.FromSlash(strings.TrimSuffix(in.Glob, "/**"))))
			sort.Strings(matches)
			for _, m := range matches {
				parts = append(parts, "glob "+in.Glob+" "+filepath.Base(m)+" "+hash(m))
			}
		}
	}
	sort.Strings(parts)
	return strings.Join(parts, "\n")
}

// TestInstallKeyedOnWhatDecidesTheTree: npm's install tree comes back from the cache only under
// its own key, so every input that changes what npm ci writes changes the key: the lock, the
// manifests (the root's and each workspace package's), the project's .npmrc, the person's own
// npmrc (~/.npmrc, or the one npm_config_userconfig names), npm_config_* settings and NODE_ENV,
// the Node (the toolchain), npm's version and the platform (system, processor, C library). What
// changes nothing npm writes keys nothing (the cache's place, offline, output, PATH), so a fresh
// copy with a cache of its own still finds the tree.
func TestInstallKeyedOnWhatDecidesTheTree(t *testing.T) {
	type world struct {
		dir  string
		home string
		env  map[string]string
		plat protocol.Platform
		tc   string
		npm  string // the version npm --version answers: pnpm stands in, whose identity is its version
	}
	setup := func(t *testing.T) *world {
		root, _ := monorepo(t, "npm")
		w := &world{dir: root, home: t.TempDir(), plat: protocol.Platform{OS: "linux", Arch: "amd64", Libc: "gnu"}, tc: "toolchain:node:24.21.0"}
		w.env = map[string]string{"PATH": "/usr/bin", "HOME": w.home, "npm_config_cache": "/c1"}
		write(t, w.home, map[string]string{".npmrc": "registry=https://registry.npmjs.org/\n"})
		return w
	}
	plan := func(t *testing.T, w *world) string {
		_, ws := monorepo(t, "npm")
		base := ws[0].Dir
		for i := range ws {
			rel, _ := filepath.Rel(base, ws[i].Dir)
			ws[i].Dir = filepath.Join(w.dir, rel)
		}
		p := New(Options{})
		readWorkspace(t, p, w.dir, ws)
		var members []protocol.PlanInput
		var tcs []protocol.BoundToolchain
		for _, m := range ws {
			if osfile.IsFile(filepath.Join(m.Dir, "package.json")) {
				members = append(members, protocol.PlanInput{Member: m.Member, Dir: m.Dir})
				tcs = append(tcs, protocol.BoundToolchain{Member: m.Member, Toolchain: w.tc, Home: "/n"})
			}
		}
		// The job's environment as jkd hands it over: only what the descriptor's PlanEnv names.
		env := pack.SelectEnv(p.Descriptor().PlanEnv, w.env)
		res, err := p.plan(protocol.PlanParams{Root: w.dir, Verb: "build", Platform: w.plat, Members: members, Toolchains: tcs, Env: env})
		if err != nil {
			t.Fatal(err)
		}
		a := action(res, ".:node:install")
		if a == nil {
			t.Fatalf("no install: %+v", res.Diagnostics)
		}
		for _, k := range a.Key.Material { // the person's settings may hold a login; a file that is not there holds none
			if want := strings.HasPrefix(k.Name, "user-config ") && *k.Value != "absent"; k.Personal != want {
				t.Errorf("%s %s: personal %v", k.Name, *k.Value, k.Personal)
			}
		}
		return installPrint(t, a, w.dir, w.env)
	}
	cases := []struct {
		name   string
		change func(t *testing.T, w *world)
		same   bool
	}{
		{"lock", func(t *testing.T, w *world) {
			write(t, w.dir, map[string]string{"package-lock.json": `{"lockfileVersion":3}`})
		}, false},
		{"root manifest", func(t *testing.T, w *world) {
			write(t, w.dir, map[string]string{"package.json": `{"name":"mono","private":true,"workspaces":["packages/*"],"overrides":{"x":"1"}}`})
		}, false},
		{"workspace package manifest", func(t *testing.T, w *world) {
			write(t, w.dir, map[string]string{"packages/web/package.json": `{"name":"web","dependencies":{"react":"18"}}`})
		}, false},
		{"project npmrc", func(t *testing.T, w *world) { write(t, w.dir, map[string]string{".npmrc": "legacy-peer-deps=true\n"}) }, false},
		{"own npmrc", func(t *testing.T, w *world) { write(t, w.home, map[string]string{".npmrc": "omit=dev\n"}) }, false},
		{"userconfig elsewhere", func(t *testing.T, w *world) {
			write(t, w.home, map[string]string{"other.npmrc": "omit=optional\n"})
			w.env["npm_config_userconfig"] = filepath.Join(w.home, "other.npmrc")
		}, false},
		{"npm setting", func(t *testing.T, w *world) { w.env["npm_config_omit"] = "dev" }, false},
		{"npm setting, upper case", func(t *testing.T, w *world) { w.env["NPM_CONFIG_INSTALL_STRATEGY"] = "nested" }, false},
		{"NODE_ENV", func(t *testing.T, w *world) { w.env["NODE_ENV"] = "production" }, false},
		{"node", func(t *testing.T, w *world) { w.tc = "toolchain:node:22.12.0" }, false},
		{"processor", func(t *testing.T, w *world) { w.plat.Arch = "arm64" }, false},
		{"system", func(t *testing.T, w *world) { w.plat.OS = "darwin" }, false},
		{"C library", func(t *testing.T, w *world) { w.plat.Libc = "musl" }, false},
		{"cache place", func(t *testing.T, w *world) { w.env["npm_config_cache"] = "/c2" }, true},
		{"offline", func(t *testing.T, w *world) {
			w.env["npm_config_offline"] = "true"
			w.env["npm_config_prefer_offline"] = "true"
		}, true},
		{"output", func(t *testing.T, w *world) {
			w.env["npm_config_loglevel"] = "silly"
			w.env["npm_config_progress"] = "false"
		}, true},
		{"PATH", func(t *testing.T, w *world) { w.env["PATH"] = "/opt/bin:/usr/bin" }, true},
		{"a source file", func(t *testing.T, w *world) { write(t, w.dir, map[string]string{"packages/web/src/main.ts": "x"}) }, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := setup(t)
			before := plan(t, w)
			c.change(t, w)
			after := plan(t, w)
			if (before == after) != c.same {
				t.Errorf("key unchanged %v, want %v\nbefore:\n%s\nafter:\n%s", before == after, c.same, before, after)
			}
		})
	}
}

// TestInstallRestorable: npm's tree is a marked output (node_modules, and each workspace package's
// own node_modules, judged by npm's marker) unless an install would write outside it: an install
// script of the project's own packages, a workspace package's executables (npm makes the file
// executable in place); said once, as context. Every other manager keeps the marker's digest.
func TestInstallRestorable(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		want  string // the outputs: name path store
		why   string
	}{
		{"npm workspace", nil, "modules node_modules marked; modules-1 packages/lib/node_modules marked; modules-2 packages/web/node_modules marked", ""},
		{"root prepare", map[string]string{"package.json": `{"name":"mono","private":true,"workspaces":["packages/*"],"scripts":{"prepare":"husky"}}`},
			"modules node_modules digest; modules-1 packages/lib/node_modules digest; modules-2 packages/web/node_modules digest", `package.json has a "prepare" script`},
		{"package postinstall", map[string]string{"packages/lib/package.json": `{"name":"@mono/lib","scripts":{"postinstall":"node gen.js"}}`},
			"modules node_modules digest; modules-1 packages/lib/node_modules digest; modules-2 packages/web/node_modules digest", `packages/lib/package.json has a "postinstall" script`},
		{"package executables", map[string]string{"packages/lib/package.json": `{"name":"@mono/lib","bin":{"greet":"cli.js"}}`},
			"modules node_modules digest; modules-1 packages/lib/node_modules digest; modules-2 packages/web/node_modules digest", "packages/lib/package.json names executables"},
		{"package executables directory", map[string]string{"packages/lib/package.json": `{"name":"@mono/lib","directories":{"bin":"bin"}}`},
			"modules node_modules digest; modules-1 packages/lib/node_modules digest; modules-2 packages/web/node_modules digest", "packages/lib/package.json names executables"},
		{"root build script", map[string]string{"package.json": `{"name":"mono","private":true,"workspaces":["packages/*"],"scripts":{"build":"tsc -b"},"bin":{"x":"x.js"}}`},
			"modules node_modules marked; modules-1 packages/lib/node_modules marked; modules-2 packages/web/node_modules marked", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root, ws := monorepo(t, "npm")
			write(t, root, c.files)
			p := New(Options{})
			readWorkspace(t, p, root, ws)
			res := planWorkspace(t, p, root, ws, "build", nil)
			a := action(res, ".:node:install")
			if a == nil {
				t.Fatalf("no install: %+v", res.Diagnostics)
			}
			var got []string
			for _, o := range a.Outputs {
				got = append(got, o.Name+" "+o.Path+" "+o.Store)
				if o.Marker != "node_modules/.package-lock.json" || !o.Optional || o.Kind != "dir" {
					t.Errorf("output %+v", o)
				}
			}
			if strings.Join(got, "; ") != c.want {
				t.Errorf("outputs %q, want %q", strings.Join(got, "; "), c.want)
			}
			said := ""
			for _, d := range res.Diagnostics {
				if d.Code == "node:install" {
					said = d.Message
					if d.Severity != protocol.SeverityInfo {
						t.Errorf("%s: %s, want info", d.Severity, d.Message)
					}
				}
			}
			if (said == "") != (c.why == "") || !strings.Contains(said, c.why) {
				t.Errorf("said %q, want %q", said, c.why)
			}
		})
	}
}

// TestInstallKeyedOnTheManagersOwnSettings: beside npm's variables each manager reads its own, in the
// spellings it takes, and a settings file of the person's: what changes the tree changes the key,
// what only moves a store, a cache or the output does not, and no value is in the action, for it may
// be a login.
func TestInstallKeyedOnTheManagersOwnSettings(t *testing.T) {
	linux, mac, windows := protocol.Platform{OS: "linux", Arch: "amd64"}, protocol.Platform{OS: "darwin", Arch: "amd64"}, protocol.Platform{OS: "windows", Arch: "amd64"}
	const berry = "__metadata:\n  version: 8\n"
	for _, c := range []struct {
		name, manager string
		lock          string // the lock's text, when it says which Yarn
		plat          protocol.Platform
		env           map[string]string
		file          string // a settings file under the home, there afterwards
		same          bool
	}{
		{name: "pnpm's variable", manager: "pnpm", env: map[string]string{"pnpm_config_node_linker": "hoisted"}},
		{name: "pnpm's in capitals", manager: "pnpm", env: map[string]string{"PNPM_CONFIG_SHAMEFULLY_HOIST": "true"}},
		{name: "npm's, which older pnpms read", manager: "pnpm", env: map[string]string{"npm_config_node_linker": "hoisted"}},
		{name: "pnpm's store, cache and output", manager: "pnpm", same: true, env: map[string]string{"pnpm_config_store_dir": "/s", "PNPM_CONFIG_CACHE_DIR": "/c", "pnpm_config_state_dir": "/t",
			"pnpm_config_offline": "true", "pnpm_config_reporter": "silent"}},
		{name: "another manager's variable", manager: "pnpm", same: true, env: map[string]string{"YARN_NODE_LINKER": "pnpm", "BUN_CONFIG_REGISTRY": "http://x/"}},
		{name: "pnpm's file", manager: "pnpm", file: ".config/pnpm/config.yaml"},
		{name: "pnpm's file, moved", manager: "pnpm", env: map[string]string{"XDG_CONFIG_HOME": "xdg"}, file: "xdg/pnpm/auth.ini"},
		{name: "pnpm's file on a Mac", manager: "pnpm", plat: mac, file: "Library/Preferences/pnpm/config.yaml"},
		{name: "pnpm's file on Windows", manager: "pnpm", plat: windows, env: map[string]string{"LOCALAPPDATA": "local"}, file: "local/pnpm/config/config.yaml"},
		{name: "Yarn 1's variable", manager: "yarn", env: map[string]string{"yarn_production": "true"}},
		{name: "Yarn's variable", manager: "yarn", lock: berry, env: map[string]string{"YARN_NODE_LINKER": "pnpm"}},
		{name: "Yarn's in small letters", manager: "yarn", lock: berry, env: map[string]string{"yarn_node_linker": "pnpm"}},
		{name: "Yarn's cache", manager: "yarn", lock: berry, same: true, env: map[string]string{"YARN_CACHE_FOLDER": "/c"}},
		{name: "npm's in mixed case", manager: "npm", env: map[string]string{"Npm_Config_Omit": "dev"}},
		{name: "Bun's variable", manager: "bun", env: map[string]string{"BUN_CONFIG_SKIP_INSTALL_PACKAGES": "1"}},
		{name: "Bun's global store", manager: "bun", env: map[string]string{"BUN_INSTALL_GLOBAL_STORE": "1"}},
		{name: "Bun's cache and output", manager: "bun", same: true, env: map[string]string{"BUN_INSTALL_CACHE_DIR": "/c", "BUN_CONFIG_VERBOSE_FETCH": "1", "BUN_CONFIG_MAX_HTTP_REQUESTS": "4"}},
		{name: "Bun's file", manager: "bun", file: ".bunfig.toml"},
		{name: "Bun's file, moved", manager: "bun", env: map[string]string{"XDG_CONFIG_HOME": "xdg"}, file: "xdg/.bunfig.toml"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, ws := monorepo(t, c.manager)
			if c.lock != "" {
				write(t, root, map[string]string{"yarn.lock": c.lock, ".yarnrc.yml": "yarnPath: .yarn/yarn.cjs\nnodeLinker: node-modules\n", ".yarn/yarn.cjs": ""})
			}
			home, tools := t.TempDir(), t.TempDir()
			for _, x := range []string{"", ".cmd"} {
				write(t, tools, map[string]string{c.manager + x: ""})
			}
			plat := c.plat
			if plat.OS == "" {
				plat = linux
			}
			print := func(add map[string]string) string {
				t.Helper()
				env := map[string]string{"PATH": tools, "HOME": home}
				for k, v := range add {
					if k == "XDG_CONFIG_HOME" || k == "LOCALAPPDATA" {
						v = filepath.Join(home, v)
					}
					env[k] = v
				}
				p := New(Options{})
				p.versions.run = func(string, map[string]string) string { return "9.9.9" }
				readWorkspace(t, p, root, ws)
				var members []protocol.PlanInput
				var tcs []protocol.BoundToolchain
				for _, w := range ws[:3] {
					members = append(members, protocol.PlanInput{Member: w.Member, Dir: w.Dir})
					tcs = append(tcs, protocol.BoundToolchain{Member: w.Member, Toolchain: "toolchain:node:24.21.0", Home: "/n"})
				}
				res, err := p.plan(protocol.PlanParams{Root: root, Verb: "build", Platform: plat, Members: members, Toolchains: tcs, Env: pack.SelectEnv(planEnv, env)})
				if err != nil {
					t.Fatal(err)
				}
				a := action(res, ".:node:install")
				if a == nil {
					t.Fatalf("no install: %+v", res.Diagnostics)
				}
				text, err := json.Marshal(res)
				if err != nil {
					t.Fatal(err)
				}
				for k, v := range add {
					if installReads(Manager{Name: c.manager}, k) && len(v) > 4 && strings.Contains(string(text), v) {
						t.Errorf("%s's value is in the plan", k)
					}
				}
				return installPrint(t, a, root, env)
			}
			places := map[string]string{} // where the files are is no change of its own
			for _, k := range []string{"XDG_CONFIG_HOME", "LOCALAPPDATA"} {
				if v, ok := c.env[k]; ok {
					places[k] = v
				}
			}
			before := print(places)
			if c.file != "" {
				write(t, home, map[string]string{c.file: "a: setting\n"})
			}
			if after := print(c.env); (before == after) != c.same {
				t.Errorf("key unchanged %v, want %v\nbefore:\n%s\nafter:\n%s", before == after, c.same, before, after)
			}
		})
	}
}
