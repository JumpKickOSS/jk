package nodepack

import (
	"encoding/json"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/packsdk"
	"jumpkick.build/jk/protocol"
)

// keyOf is what a's key holds as a string: its inputs with the files their paths and globs name now
// and those files' content, and its material.
func keyOf(t *testing.T, a *protocol.Action, root, dir string) string {
	t.Helper()
	b := *a
	b.Run, b.Tests = protocol.Run{}, nil
	files := snapshot{}
	for _, in := range a.Inputs {
		base := dir
		if in.Base == protocol.BaseWorkspace {
			base = root
		}
		switch {
		case in.Path != "":
			f := filepath.Join(base, filepath.FromSlash(in.Path))
			if !osfile.IsFile(f) {
				t.Fatalf("%s: input %+v is no file", a.ID, in)
			}
			files["path "+in.Base+in.Path] = packsdk.FileDigest(f)
		case in.Glob != "":
			all := snapshot{}
			all.add(sourceTree{dir: base, exclude: in.Exclude}, "")
			for f, d := range all {
				if matchSegments(strings.Split(in.Glob, "/"), strings.Split(f, "/")) {
					files["glob "+in.Base+f] = d
				}
			}
		}
	}
	out, err := json.Marshal([]any{b, files})
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// TestNodeKeyInputs: every kind of file outside a package that its build, type-check and tests read is
// in their keys, one row per kind: each edit is made alone and must move exactly the keys of the
// packages named.
func TestNodeKeyInputs(t *testing.T) {
	tree := map[string]string{
		"package.json":                 `{"name":"mono","private":true,"workspaces":["packages/*"]}`,
		"package-lock.json":            "{}",
		"tsconfig.base.json":           `{"compilerOptions":{"strict":false}}`,
		"config/strict.json":           `{"compilerOptions":{"strict":true}}`,
		"babel.config.js":              "",
		"README.md":                    "",
		"packages/app/package.json":    `{"name":"app","dependencies":{"mid":"*","ui":"*"},"scripts":{"build":"vite build","typecheck":"tsc --noEmit","test":"vitest run"}}`,
		"packages/app/tsconfig.json":   "{\n  // shared\n  \"extends\": [\"../../tsconfig.base\", \"../../config/strict.json\", \"@w/tsconfig/base.json\"],\n  \"references\": [{ \"path\": \"../../shared\" }],\n}\n",
		"packages/app/src/main.ts":     "",
		"packages/mid/package.json":    `{"name":"mid","main":"src/index.ts","dependencies":{"lib":"*"}}`,
		"packages/mid/src/index.ts":    "",
		"packages/lib/package.json":    `{"name":"lib","main":"src/index.ts"}`,
		"packages/lib/src/index.ts":    "",
		"packages/lib/dist/old.js":     "",
		"packages/ui/package.json":     `{"name":"ui","main":"dist/index.js","dependencies":{"core":"*"},"scripts":{"build":"vite build"}}`,
		"packages/ui/src/index.ts":     "",
		"packages/core/package.json":   `{"name":"core","main":"dist/index.js","types":"src/index.ts","scripts":{"build":"vite build"}}`,
		"packages/core/src/index.ts":   "",
		"packages/tsc/package.json":    `{"name":"@w/tsconfig"}`,
		"packages/tsc/base.json":       "{}",
		"packages/alone/package.json":  `{"name":"alone","scripts":{"build":"vite build"}}`,
		"packages/alone/src/index.ts":  "",
		"shared/tsconfig.json":         "{}",
		"shared/src/shared.ts":         "",
		"shared/node_modules/x/x.js":   "",
		"packages/other/.env":          "",
		"packages/other/tsconfig.json": "{}",
		"packages/ts/package.json":     `{"name":"ts","scripts":{"typecheck":"tsc --noEmit"}}`,
		"packages/ts/tsconfig.json":    `{"extends":"../../tsconfig.paths.json","include":["src","../../typings/**/*.d.ts"],"files":["../../globals/node.ts"]}`,
		"packages/ts/src/main.ts":      "",
		"tsconfig.paths.json":          `{"include":["never/*"],"compilerOptions":{"baseUrl":".","paths":{"@lib/*":["libs/lib/src/*"],"@one":["libs/one/src/index.ts"],"@dep":["node_modules/dep/index.d.ts"]}}}`,
		"typings/v1/a.d.ts":            "",
		"globals/node.ts":              "",
		"libs/lib/package.json":        `{"name":"notnamed","scripts":{"build":"vite build"}}`,
		"libs/lib/src/lib.ts":          "",
		"libs/lib/README.md":           "",
		"libs/one/src/index.ts":        "",
		"libs/one/src/beside.ts":       "",
		"never/x.ts":                   "",
		"node_modules/dep/index.d.ts":  "",
	}
	const app, alone, ui, ts = "packages/app", "packages/alone", "packages/ui", "packages/ts"
	everyone := []string{app, alone, ui, ts}
	for _, c := range []struct {
		name, file string
		moves      []string
	}{
		{"an unbuilt package's source", "packages/mid/src/index.ts", []string{app}},
		{"the source of an unbuilt package it uses", "packages/lib/src/index.ts", []string{app}},
		{"a new file of an unbuilt package", "packages/lib/src/new.ts", []string{app}},
		{"an unbuilt package's output", "packages/lib/dist/old.js", nil},
		{"a built package's source", "packages/ui/src/index.ts", []string{ui}},
		{"a built package's manifest", "packages/ui/package.json", []string{app, ui}},
		{"a built package's source its types enter", "packages/core/src/index.ts", []string{app, ui}},
		{"the root's tsconfig", "tsconfig.base.json", everyone},
		{"a config file made at the root", "vite.config.ts", everyone},
		{"the root's environment file", ".env.production", everyone},
		{"the root's browserslist", ".browserslistrc", everyone},
		{"the root's package.json", "package.json", everyone},
		{"a tsconfig extended elsewhere", "config/strict.json", []string{app}},
		{"a tsconfig package", "packages/tsc/base.json", []string{app}},
		{"a referenced project's config", "shared/tsconfig.json", []string{app}},
		{"a referenced project's source", "shared/src/shared.ts", []string{app}},
		{"a referenced project's packages", "shared/node_modules/x/x.js", nil},
		{"a file no tool looks for", "README.md", nil},
		{"another package's config", "packages/other/tsconfig.json", nil},
		{"a source a path alias of an extended tsconfig leads to", "libs/lib/src/lib.ts", []string{ts}},
		{"a new source there", "libs/lib/src/new.ts", []string{ts}},
		{"a file beside those sources", "libs/lib/README.md", nil},
		{"a file a path alias names", "libs/one/src/index.ts", []string{ts}},
		{"a source beside it", "libs/one/src/beside.ts", []string{ts}},
		{"a file include matches", "typings/v1/a.d.ts", []string{ts}},
		{"a file files names", "globals/node.ts", []string{ts}},
		{"the include of the tsconfig its own replaces", "never/x.ts", nil},
		{"an installed package an alias names", "node_modules/dep/index.d.ts", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			write(t, root, tree)
			var ws []protocol.WorkspaceMember
			for _, id := range []string{".", app, "packages/mid", "packages/lib", ui, "packages/core", "packages/tsc", alone, ts, "libs/lib"} {
				ws = append(ws, protocol.WorkspaceMember{Member: id, Dir: filepath.Join(root, filepath.FromSlash(id))})
			}
			keys := func() map[string]string {
				p := New(Options{})
				readWorkspace(t, p, root, ws)
				res := planWorkspace(t, p, root, ws, "build", nil)
				out := map[string]string{}
				for i := range res.Actions {
					a := &res.Actions[i]
					if a.Kind != KindInstall {
						out[a.ID] = keyOf(t, a, root, filepath.Join(root, filepath.FromSlash(a.Member)))
					}
				}
				return out
			}
			before := keys()
			for _, id := range []string{app + ":node:build", app + ":node:check", app + ":node:test", alone + ":node:build", ui + ":node:build", ts + ":node:check"} {
				if before[id] == "" {
					t.Fatalf("%s is not planned: %v", id, slices.Sorted(maps.Keys(before)))
				}
			}
			text := " "
			if strings.HasSuffix(c.file, ".json") {
				text = tree[c.file] + "\n"
			}
			write(t, root, map[string]string{c.file: text})
			after := keys()
			for id, k := range before {
				member, _, _ := strings.Cut(id, ":")
				if !slices.Contains(everyone, member) {
					continue
				}
				if moved := after[id] != k; moved != slices.Contains(c.moves, member) {
					t.Errorf("%s: key moved %v, want %v", id, moved, !moved)
				}
			}
		})
	}
}

// A tsconfig that includes a whole workspace is keyed on its sources and on no member's output: its own
// among them, or each build would run the next one again.
func TestIncludedWorkspaceLeavesOutOutputs(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"package.json": `{"workspaces":["*"]}`, "package-lock.json": "{}",
		"app/package.json": `{"name":"app","scripts":{"build":"tsc"}}`, "app/tsconfig.json": `{"include":["../**/*"]}`,
		"app/src/a.ts": "1", "app/dist/a.js": "1", "lib/package.json": `{"name":"lib","scripts":{"build":"tsc"}}`,
		"lib/src/b.ts": "1", "lib/dist/b.js": "1",
	})
	ws := []protocol.WorkspaceMember{{Member: ".", Dir: root}, {Member: "app", Dir: filepath.Join(root, "app")}, {Member: "lib", Dir: filepath.Join(root, "lib")}}
	key := func() string {
		p := New(Options{})
		readWorkspace(t, p, root, ws)
		return keyOf(t, action(planWorkspace(t, p, root, ws, "build", nil), "app:node:build"), root, filepath.Join(root, "app"))
	}
	before := key()
	write(t, root, map[string]string{"app/dist/a.js": "2", "lib/dist/b.js": "2", "lib/node_modules/x/x.js": "2"})
	if key() != before {
		t.Error("an output moved the key")
	}
	write(t, root, map[string]string{"lib/src/b.ts": "2"})
	if key() == before {
		t.Error("a source did not move the key")
	}
}

// The transitive packages' builds are inputs too: a built package may import another at run time, so
// its own output need not move when that one's does.
func TestTransitiveBuildsAreInputs(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"package.json": `{"workspaces":["*"]}`, "package-lock.json": "{}",
		"app/package.json":  `{"name":"app","dependencies":{"ui":"*"},"scripts":{"build":"vite build"}}`,
		"ui/package.json":   `{"name":"ui","main":"dist/i.js","dependencies":{"core":"*"},"scripts":{"build":"vite build"}}`,
		"core/package.json": `{"name":"core","main":"dist/i.js","scripts":{"build":"vite build"}}`,
	})
	ws := []protocol.WorkspaceMember{{Member: ".", Dir: root}}
	for _, id := range []string{"app", "ui", "core"} {
		ws = append(ws, protocol.WorkspaceMember{Member: id, Dir: filepath.Join(root, id)})
	}
	p := New(Options{})
	readWorkspace(t, p, root, ws)
	a := action(planWorkspace(t, p, root, ws, "build", nil), "app:node:build")
	for _, up := range []string{"ui:node:build", "core:node:build"} {
		if a == nil || !slices.ContainsFunc(a.Inputs, func(in protocol.Input) bool { return in.Action == up }) {
			t.Errorf("app's build does not take %s: %+v", up, a)
		}
	}
}

// [node] out takes the output itself out of the sources, and the directory above it only when that
// one is an output by its name.
func TestOutputTop(t *testing.T) {
	for out, want := range map[string]string{
		"dist": "dist", "dist/app/browser": "dist", "web/dist": "web/dist", "web/dist/app/browser": "web/dist",
		"src/generated": "src/generated", "client/build": "client/build", ".next": ".next", "lib": "lib", "www": "www",
	} {
		if got := outputTop(out); got != want {
			t.Errorf("outputTop(%s) = %s, want %s", out, got, want)
		}
	}
	dir := t.TempDir()
	write(t, dir, map[string]string{"package.json": `{"scripts":{"build":"node build.js"}}`, "package-lock.json": "{}",
		"web/src/main.ts": "1", "web/dist/main.js": "1"})
	key := func() string {
		res := readAndPlan(t, dir, `{"node":{"out":"web/dist"}}`, "build", nil, nil)
		for i := range res.Actions {
			if res.Actions[i].Kind == KindBuild {
				return keyOf(t, &res.Actions[i], dir, dir)
			}
		}
		t.Fatalf("no build: %+v", res)
		return ""
	}
	before := key()
	write(t, dir, map[string]string{"web/dist/main.js": "2"})
	if key() != before {
		t.Error("the output moved the key")
	}
	write(t, dir, map[string]string{"web/src/main.ts": "2"})
	if key() == before {
		t.Error("a source beside the output did not move the key")
	}
}

// A change outside the package runs its whole suite, even beside an edit of its own that the runner
// could relate tests to.
func TestRelatedTestsNotForAChangeOutside(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"package.json": `{"workspaces":["*"]}`, "package-lock.json": "{}",
		"app/package.json": `{"name":"app","dependencies":{"lib":"*"},"scripts":{"test":"vitest run"}}`, "app/src/a.ts": "1",
		"lib/package.json": `{"name":"lib","main":"src/i.ts"}`, "lib/src/i.ts": "1",
	})
	ws := []protocol.WorkspaceMember{{Member: ".", Dir: root}, {Member: "app", Dir: filepath.Join(root, "app")}, {Member: "lib", Dir: filepath.Join(root, "lib")}}
	p := New(Options{})
	p.cacheDir = t.TempDir()
	readWorkspace(t, p, root, ws)
	related := func() bool {
		t.Helper()
		a := action(planWorkspace(t, p, root, ws, "test", nil), "app:node:test")
		return slices.Contains(a.Run.Exec.Argv, "related")
	}
	if related() {
		t.Fatal("related tests without a last pass")
	}
	pp := p.pending[root+"\x00app:node:test"]
	if _, ok := pp.snap[outsideMark+filepath.ToSlash(path.Join(filepath.ToSlash(root), "lib/src/i.ts"))]; !ok {
		t.Fatalf("the snapshot leaves out the package it uses: %v", pp.snap)
	}
	if err := os.MkdirAll(filepath.Dir(pp.file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeLastPass(pp.file, &lastPass{Snap: pp.snap}); err != nil {
		t.Fatal(err)
	}
	write(t, root, map[string]string{"app/src/a.ts": "22"})
	if !related() {
		t.Error("an edit of its own alone does not run the related tests")
	}
	write(t, root, map[string]string{"lib/src/i.ts": "22"})
	if related() {
		t.Error("only the related tests run though a package it uses changed")
	}
}
