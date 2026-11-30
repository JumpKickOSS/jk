package nodepack

import (
	"context"
	"io"
	"testing"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/pack/packtest"
	"jumpkick.build/jk/protocol"
)

// bindNode binds every member's node request to one install, as jkd's toolchain service would.
type bindNode struct{}

func (bindNode) Bind(_ context.Context, _ *pack.Host, member string, reqs []protocol.ToolchainRequest) ([]protocol.BoundToolchain, error) {
	var out []protocol.BoundToolchain
	for range reqs {
		out = append(out, protocol.BoundToolchain{Member: member, Toolchain: "toolchain:node:24.21.0", Home: "/opt/node"})
	}
	return out, nil
}

// TestContract drives the pack through jkd's side of the pack contract: describe, member/read and
// plan/actions on a two-member workspace, every message checked against the schemas, the actions
// validated against the descriptor (depth delegate's in-tree outputs, stores, exec substitutions).
func TestContract(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"web/package.json":      `{"name":"web","scripts":{"build":"vite build","test":"vitest run"},"devDependencies":{"vite":"8"}}`,
		"web/package-lock.json": "{}", "web/vite.config.ts": "", "web/src/main.ts": "",
		"site/package.json":      `{"name":"site","scripts":{"build":"next build"},"dependencies":{"next":"16"}}`,
		"site/package-lock.json": "{}", "site/next.config.ts": `export default { output: "standalone" }`,
	})
	serve := func(ctx context.Context, rwc io.ReadWriteCloser) error {
		return New(Options{Index: StaticIndex{}}).Serve(ctx, rwc)
	}
	for _, verb := range []string{"build", "run"} {
		r := packtest.Run(t, packtest.Peer{Pack: PackName, Serve: serve}, packtest.Options{
			Members: []pack.Member{{ID: "web", Dir: root + "/web", Pack: PackName}, {ID: "site", Dir: root + "/site", Pack: PackName}},
			Verb:    verb,
			Bind:    bindNode{},
		})
		if r == nil || r.Plan == nil || len(r.Plan.Actions) < 5 {
			t.Fatalf("%s: the plan holds too few actions: %+v", verb, r)
		}
	}
}
