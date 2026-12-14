package pack

import (
	"path/filepath"
	"slices"
	"testing"

	"jumpkick.build/jk/protocol"
)

// A path input inside another action's in-tree output is an input of that output (the
// scheduler orders the reader after the writer, and the key is what the writer wrote): Woodpecker
// CI's Go tests embed web/dist, which the web member's build replaces.
func TestTreeInputs(t *testing.T) {
	root := filepath.FromSlash("/ws")
	web := filepath.Join(root, "web")
	build := func() *PlannedAction {
		return &PlannedAction{Root: root, Dir: web, Action: protocol.Action{ID: "web:node:build",
			Inputs:  []protocol.Input{{Role: "source", Glob: "src/**"}, {Role: "source", Path: "dist/stale.js"}},
			Outputs: []protocol.OutputDecl{{Name: "dist", Path: "dist", Kind: "dir", Base: protocol.BaseMember}, {Name: "cache", Path: "cache"}}}}
	}
	for _, tc := range []struct {
		name string
		in   []protocol.Input
		want []protocol.Input
	}{
		{
			name: "embeds of the bundle: one input of the output, after the sources",
			in: []protocol.Input{{Role: "source", Path: "web/web.go"}, {Role: "embed", Path: "web/dist/index.html"},
				{Role: "embed", Path: "web/dist/assets/a.js"}, {Role: "source", Path: "z.go"}},
			want: []protocol.Input{{Role: "source", Path: "web/web.go"}, {Role: "embed", Action: "web:node:build", Output: "dist"},
				{Role: "source", Path: "z.go"}},
		},
		{
			name: "relative to the workspace, under another role",
			in:   []protocol.Input{{Role: "test-data", Path: "web/dist/a.js", Base: protocol.BaseWorkspace}},
			want: []protocol.Input{{Role: "test-data", Action: "web:node:build", Output: "dist"}},
		},
		{
			name: "a sibling with the output's name as a prefix is no part of it",
			in:   []protocol.Input{{Role: "source", Path: "web/distribution/a.go"}, {Role: "source", Path: "web/cache/x"}},
			want: []protocol.Input{{Role: "source", Path: "web/distribution/a.go"}, {Role: "source", Path: "web/cache/x"}},
		},
		{
			name: "a tree holding the bundle stays, and keys the bundle as the output",
			in:   []protocol.Input{{Role: "env", Env: "HOME"}, {Role: "tree", Path: ".", Tree: true}},
			want: []protocol.Input{{Role: "env", Env: "HOME"}, {Role: "tree", Path: ".", Tree: true}, {Role: "tree", Action: "web:node:build", Output: "dist"}},
		},
		{
			name: "a tree beside the bundle: unchanged",
			in:   []protocol.Input{{Role: "tree", Path: "server", Tree: true}},
			want: []protocol.Input{{Role: "tree", Path: "server", Tree: true}},
		},
		{
			name: "nothing inside an output: unchanged",
			in:   []protocol.Input{{Role: "source", Path: "main.go"}, {Role: "env", Env: "HOME"}},
			want: []protocol.Input{{Role: "source", Path: "main.go"}, {Role: "env", Env: "HOME"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := build()
			reader := &PlannedAction{Root: root, Dir: root, Action: protocol.Action{ID: ".:go:test", Inputs: slices.Clone(tc.in)}}
			treeInputs(map[string]*PlannedAction{w.ID: w, reader.ID: reader})
			if !slices.EqualFunc(reader.Inputs, tc.want, sameInput) {
				t.Errorf("inputs %+v, want %+v", reader.Inputs, tc.want)
			}
			// The writer's own read of its output stays a path.
			if !slices.EqualFunc(w.Inputs, build().Inputs, sameInput) {
				t.Errorf("the writer's inputs changed: %+v", w.Inputs)
			}
			n := node(reader, protocol.Descriptor{})
			if dep := slices.Contains(n.Deps, w.ID); dep != !slices.EqualFunc(tc.in, tc.want, sameInput) {
				t.Errorf("deps %v", n.Deps)
			}
		})
	}
}

func sameInput(a, b protocol.Input) bool {
	return a.Role == b.Role && a.Path == b.Path && a.Glob == b.Glob && a.Action == b.Action && a.Output == b.Output &&
		a.Env == b.Env && a.Base == b.Base && a.Tree == b.Tree
}
