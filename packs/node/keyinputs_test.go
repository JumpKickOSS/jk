package nodepack

import (
	"cmp"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"jumpkick.build/jk/internal/pack/packtest"
	"jumpkick.build/jk/protocol"
)

// TestNodeKeyKinds: every kind of input the pack writes into a key has a row here, whose edit, made
// alone, must move it. What of a package's surroundings is read is TestNodeKeyInputs' to say.
func TestNodeKeyKinds(t *testing.T) {
	tree := map[string]string{
		"ws/package.json":           `{"name":"mono","private":true,"workspaces":["packages/*"]}`,
		"ws/package-lock.json":      "{}",
		"ws/tsconfig.base.json":     "{}",
		"ws/packages/app/.npmrc":    "",
		"ws/packages/app/app.ts":    "",
		"ws/packages/app/public/x":  "1",
		"ws/packages/ui/ui.ts":      "",
		"ws/packages/ui/dist/ui.js": "",
		"ws/packages/app/package.json": `{"name":"app","dependencies":{"ui":"*","ext":"file:../../../ext"},` +
			`"scripts":{"build":"next build","typecheck":"tsc --noEmit","test":"vitest run"}}`,
		"ws/packages/app/next.config.ts": `output: "standalone"`,
		"ws/packages/app/tsconfig.json":  `{"extends":["../../tsconfig.base.json","../../../out/base.json"],"include":["../../../out/types"]}`,
		"ws/packages/ui/package.json":    `{"name":"ui","main":"dist/ui.js","scripts":{"build":"vite build","test":"node --test"}}`,
		"ext/package.json":               `{"name":"ext","main":"dist/x.js","scripts":{"build":"vite build"}}`,
		"ext/package-lock.json":          "{}",
		"out/base.json":                  "{}",
		"out/types/a.d.ts":               "",
		"home/.npmrc":                    "",
	}
	type job struct {
		edit      map[string]string
		verb      string
		app       string // the app's table
		req       *protocol.BuildRequest
		env       map[string]string
		platform  string
		toolchain string
		tsHost    string
		noCache   bool // the pack has no cache directory
	}
	kinds := packtest.ReadKeyKinds(t, ".")
	whole := true
	selected := &protocol.BuildRequest{Tests: &protocol.TestSelection{Cases: []string{"greets"}}}
	for _, c := range []struct {
		name, kind string
		job        job
	}{
		{"a source", "source files", job{edit: map[string]string{"ws/packages/app/app.ts": "1"}}},
		{"a source outside the workspace", "source digest *", job{edit: map[string]string{"out/types/a.d.ts": "1"}}},
		{"the root's config", "config file", job{edit: map[string]string{"ws/tsconfig.base.json": "{ }"}}},
		{"a config outside the workspace", "config digest *", job{edit: map[string]string{"out/base.json": "{ }"}}},
		{"the install's config", "config files", job{edit: map[string]string{"ws/.npmrc": "x=1"}}},
		{"the root's manifest", "manifest file", job{edit: map[string]string{"ws/package.json": tree["ws/package.json"] + "\n"}}},
		{"a package's manifest", "manifest files", job{edit: map[string]string{"ws/packages/ui/package.json": tree["ws/packages/ui/package.json"] + "\n"}}},
		{"the manifest of a package outside the workspace", "manifest digest *", job{edit: map[string]string{"ext/package.json": tree["ext/package.json"] + "\n"}}},
		{"the lock", "lock file", job{edit: map[string]string{"ws/package-lock.json": "{ }"}}},
		{"the lock, by what it installs", "modules output", job{edit: map[string]string{"ws/package-lock.json": "{ }"}}},
		{"a built package's source, by its output", "upstream output", job{edit: map[string]string{"ws/packages/ui/ui.ts": "1"}}},
		{"a server's public file", "public files", job{verb: "run", edit: map[string]string{"ws/packages/app/public/x": "2"}}},
		{"a source, by the server's build", "built output", job{verb: "run", edit: map[string]string{"ws/packages/app/app.ts": "1"}}},
		{"a variable a build bakes in", "env variable", job{env: map[string]string{"NODE_ENV": "production"}}},
		{"the person's options for Node", "key node-options", job{verb: "test", env: map[string]string{"NODE_OPTIONS": "--no-warnings"}}},
		{"the person's npm settings", "key user-config *", job{edit: map[string]string{"home/.npmrc": "x=1"}}},
		{"the script's text", "key command", job{edit: map[string]string{"ws/packages/ui/package.json": `{"name":"ui","main":"dist/ui.js","scripts":{"build":"vite build -d"}}`}}},
		{"the script run", "key script", job{app: `{"node":{"test":"typecheck"}}`}},
		{"the output directory", "key out", job{app: `{"node":{"out":"other"}}`}},
		{"the manager", "key manager", job{edit: map[string]string{"ws/yarn.lock": "__metadata:\n  version: 8\n", "ws/package.json": `{"name":"mono","packageManager":"yarn@4.0.0","workspaces":["packages/*"]}`,
			"ws/.yarnrc.yml": "yarnPath: .yarn/yarn.cjs\n", "ws/.yarn/yarn.cjs": ""}}},
		{"the platform", "key platform", job{platform: "darwin"}},
		{"the tests selected", "key selection", job{req: selected}},
		{"jk's TypeScript host", "key checker", job{tsHost: "host.cjs"}},
		{"the files that place jk's reporter in a script", "key placed", job{noCache: true}},
		{"the Node", "toolchain", job{toolchain: "toolchain:node:24.22.0"}},
	} {
		whole = t.Run(c.name, func(t *testing.T) {
			top := t.TempDir()
			write(t, top, tree)
			root := filepath.Join(top, "ws")
			dirs := map[string]string{".": root, "packages/app": filepath.Join(root, "packages", "app"), "packages/ui": filepath.Join(root, "packages", "ui"), "../ext": filepath.Join(top, "ext")}
			var ws []protocol.WorkspaceMember
			for _, id := range []string{".", "packages/app", "packages/ui", "../ext"} {
				ws = append(ws, protocol.WorkspaceMember{Member: id, Dir: dirs[id]})
			}
			items := func(j job) packtest.Items {
				t.Helper()
				p := New(Options{})
				p.tsHost = j.tsHost
				if !j.noCache {
					p.cacheDir = filepath.Join(top, "cache")
				}
				in := protocol.PlanParams{Root: root, Verb: cmp.Or(c.job.verb, "build"), Request: j.req, Platform: protocol.Platform{OS: cmp.Or(j.platform, "linux"), Arch: "amd64"},
					Env: map[string]string{"HOME": filepath.Join(top, "home")}}
				for k, v := range j.env {
					in.Env[k] = v
				}
				for _, w := range ws {
					rd := protocol.MemberReadParams{Root: root, Member: w.Member, Dir: w.Dir, Workspace: ws}
					if w.Member == "packages/app" && j.app != "" {
						rd.Tables = json.RawMessage(j.app)
					}
					if _, err := p.memberRead(context.Background(), rd); err != nil {
						t.Fatal(err)
					}
					in.Members = append(in.Members, protocol.PlanInput{Member: w.Member, Dir: w.Dir})
					in.Toolchains = append(in.Toolchains, protocol.BoundToolchain{Member: w.Member, Toolchain: cmp.Or(j.toolchain, "toolchain:node:24.21.0"), Home: "/n"})
				}
				res, err := p.plan(in)
				if err != nil {
					t.Fatal(err)
				}
				for _, d := range res.Diagnostics {
					if d.Severity == protocol.SeverityError {
						t.Fatal(d.Message)
					}
				}
				return packtest.Keyed{Root: root, Dirs: dirs, Env: in.Env}.KeyItems(t, res.Actions...)
			}
			before := items(job{})
			write(t, top, c.job.edit)
			kinds.Moved(t, before, items(c.job), c.kind)
		}) && whole
	}
	// jk image's: what lays a server out and installs its packages is TestServerImageKeys', and what the
	// image's layers read is in the keys of jkd's own steps.
	kinds.Cover(t, "app output", "deps output", "site output", "key npm", "key spec", "key install")
	if whole {
		kinds.Done(t)
	}
}
