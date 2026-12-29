package nodepack

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// rootBuilt is a workspace in a new directory whose root's build script [node] build names, and its plan.
func rootBuilt(t *testing.T, script string, files map[string]string, members ...string) (root string, plan func(verb string) protocol.PlanResult) {
	t.Helper()
	root = t.TempDir()
	write(t, root, map[string]string{"package-lock.json": "{}", "package.json": `{"name":"mono","workspaces":["packages/*"],"scripts":{"build":"` + script + `"}}`})
	write(t, root, files)
	ws := []protocol.WorkspaceMember{{Member: ".", Dir: root}}
	for _, m := range members {
		ws = append(ws, protocol.WorkspaceMember{Member: m, Dir: filepath.Join(root, filepath.FromSlash(m))})
	}
	return root, func(verb string) protocol.PlanResult {
		t.Helper()
		p := New(Options{})
		for _, w := range ws {
			in := protocol.MemberReadParams{Root: root, Member: w.Member, Dir: w.Dir, Workspace: ws}
			if w.Member == "." {
				in.Tables = json.RawMessage(`{"node":{"build":"build"}}`)
			}
			if _, err := p.memberRead(context.Background(), in); err != nil {
				t.Fatal(err)
			}
		}
		return planWorkspace(t, p, root, ws, verb, nil)
	}
}

func outputPaths(a *protocol.Action) []string {
	var out []string
	for _, o := range a.Outputs {
		out = append(out, o.Path)
	}
	slices.Sort(out)
	return out
}

// takes reports whether a waits for the action id: its output is an input, or it is a dependency.
func takes(a *protocol.Action, id string) bool {
	return slices.Contains(a.Deps, id) || slices.ContainsFunc(a.Inputs, func(in protocol.Input) bool { return in.Action == id })
}

// The root's build is keyed on all it may read: every member's sources and what lies there that nothing
// declares, not what it or a tool's cache writes.
func TestRootBuildReadsTheWorkspace(t *testing.T) {
	root, plan := rootBuilt(t, "node build.mjs", map[string]string{
		"packages/core/package.json": `{"name":"core","main":"dist/i.js","scripts":{"test":"node --test"}}`, "packages/core/src/i.ts": "", "packages/core/dist/i.js": "",
		"packages/raw/package.json": `{"name":"raw","main":"index.js"}`, "packages/raw/index.js": "", "packages/raw/dist/hand.js": "",
		"packages/core/node_modules/x/x.js": "", "packages/core/tsconfig.tsbuildinfo": "",
	}, "packages/core", "packages/raw")
	key := func() string { return keyOf(t, action(plan("build"), ".:node:build"), root, root) }
	for _, c := range []struct {
		file  string
		moves bool
	}{
		{"packages/core/src/i.ts", true},
		{"packages/core/src/new.ts", true},
		{"packages/core/lib/undeclared.js", true}, // what it writes that nothing declares
		{"packages/raw/index.js", true},
		{"packages/raw/dist/hand.js", true}, // no file of raw's says that a build writes it
		{"scripts/helper.mjs", true},
		{"packages/core/dist/i.js", false},
		{"packages/core/node_modules/x/x.js", false},
		{"packages/core/tsconfig.tsbuildinfo", false},
		{"packages/core/.turbo/log", false},
	} {
		before := key()
		write(t, root, map[string]string{c.file: "changed"})
		if got := key() != before; got != c.moves {
			t.Errorf("%s: moved the key %v, want %v", c.file, got, c.moves)
		}
	}
}

// Its outputs are what it writes in the packages it builds, held to by digest and never emptied; with
// the compiler's own notes where the output is gone. Beside a package that builds itself it is not
// replayed, but where it says what it writes.
func TestRootBuildOutputs(t *testing.T) {
	core := func(extra string) string { return `{"name":"core","main":"dist/i.js"` + extra + `}` }
	project := `{"compilerOptions":{"composite":true,"outDir":"dist","rootDir":"src"}}`
	for _, c := range []struct {
		name, script string
		files        map[string]string
		outputs      []string
		replayed     bool
	}{
		{"an entry in dist", "node b.mjs", map[string]string{"packages/core/package.json": core("")}, []string{"dist", "packages/core/dist"}, true},
		{"an entry in build", "node b.mjs", map[string]string{"packages/core/package.json": `{"name":"core","exports":{".":{"types":"./build/i.d.ts"}}}`}, []string{"dist", "packages/core/build"}, true},
		{"a package of sources", "node b.mjs", map[string]string{"packages/core/package.json": `{"name":"core","main":"src/i.ts"}`}, []string{"dist"}, true},
		{"tsc -b, never run", "tsc -b", map[string]string{"packages/core/package.json": core(""), "packages/core/tsconfig.json": project}, []string{"dist", "packages/core/dist", "packages/core/tsconfig.tsbuildinfo"}, true},
		{"tsc -b, its output there", "tsc -b", map[string]string{"packages/core/package.json": core(""), "packages/core/tsconfig.json": project, "packages/core/dist/i.js": ""}, []string{"dist", "packages/core/dist"}, true},
		{"beside a package's own build", "node b.mjs", map[string]string{"packages/core/package.json": core(`,"scripts":{"build":"vite build"}`)}, []string{"dist"}, false},
		{"tsc -b beside a package's own build", "tsc -b", map[string]string{"packages/core/package.json": core(`,"scripts":{"build":"vite build"}`),
			"tsconfig.json": `{"files":[],"references":[{"path":"packages/lib"}]}`, "packages/lib/package.json": `{"name":"lib","main":"dist/i.js"}`, "packages/lib/tsconfig.json": project}, []string{"dist", "packages/lib/dist", "packages/lib/tsconfig.tsbuildinfo", "tsconfig.tsbuildinfo"}, true},
		{"tsc -b into the output of a package's own build", "tsc -b", map[string]string{"packages/core/package.json": core(`,"scripts":{"build":"vite build"}`),
			"tsconfig.json": `{"files":[],"references":[{"path":"packages/core"}]}`, "packages/core/tsconfig.json": project}, []string{"dist", "tsconfig.tsbuildinfo"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			members := []string{"packages/core"}
			if _, ok := c.files["packages/lib/package.json"]; ok {
				members = append(members, "packages/lib")
			}
			_, plan := rootBuilt(t, c.script, c.files, members...)
			a := action(plan("build"), ".:node:build")
			if got := outputPaths(a); !slices.Equal(got, c.outputs) {
				t.Errorf("outputs %v, want %v", got, c.outputs)
			}
			for _, o := range a.Outputs {
				if strings.HasPrefix(o.Path, "packages/") && o.Kind == "dir" && (o.Store != protocol.StoreDigest || !o.Optional) {
					t.Errorf("%+v: want one held to by digest alone", o)
				}
			}
			if got := a.Cacheable == nil || *a.Cacheable; got != c.replayed {
				t.Errorf("replayed: %v, want %v", got, c.replayed)
			}
			if a.Cost == nil || len(a.Cost.Locks) != 1+len(members) {
				t.Errorf("locks %+v, want the root's and its packages'", a.Cost)
			}
		})
	}
}

// What is done in the packages comes before the root's build, or after it, by who builds what they use;
// and its result keys the tests after it.
func TestRootBuildOrder(t *testing.T) {
	files := map[string]string{
		"packages/core/package.json": `{"name":"core","main":"dist/i.js","scripts":{"typecheck":"tsc --noEmit","test":"node --test"}}`,
		"packages/tool/package.json": `{"name":"tool","main":"dist/i.js","scripts":{"build":"vite build"}}`,
		"packages/app/package.json":  `{"name":"app","dependencies":{"mid":"*"},"scripts":{"build":"vite build","test":"vitest run"}}`,
		"packages/mid/package.json":  `{"name":"mid","main":"src/i.ts","dependencies":{"core":"*"}}`,
	}
	root, plan := rootBuilt(t, "node b.mjs", files, "packages/core", "packages/tool", "packages/app", "packages/mid")
	res := plan("build")
	const r = ".:node:build"
	for id, want := range map[string]bool{"packages/core:node:check": true, "packages/core:node:test": true, "packages/app:node:build": true, "packages/app:node:test": true, "packages/tool:node:build": false} {
		a := action(res, id)
		if a == nil {
			t.Fatalf("no %s", id)
		}
		if got := takes(a, r); got != want {
			t.Errorf("%s comes after the root's build: %v, want %v", id, got, want)
		}
		if takes(action(res, r), id) == want {
			t.Errorf("the root's build comes after %s: %v", id, !want)
		}
	}
	// The root is not replayed, for app and tool build themselves: what it left in them, or anywhere, is
	// told by no output, so the tests are keyed on the tree.
	key := func() string {
		return keyOf(t, action(plan("test"), "packages/core:node:test"), root, filepath.Join(root, "packages/core"))
	}
	before := key()
	write(t, root, map[string]string{"packages/mid/src/i.ts": "changed"})
	if key() == before {
		t.Error("a source the root's build reads does not key the tests after it")
	}
}
