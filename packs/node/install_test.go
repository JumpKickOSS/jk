package nodepack

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/osfile"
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
		env := map[string]string{}
		for k, v := range w.env {
			for _, pat := range p.Descriptor().PlanEnv {
				if k == pat || strings.HasSuffix(pat, "*") && strings.HasPrefix(k, strings.TrimSuffix(pat, "*")) {
					env[k] = v
				}
			}
		}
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
