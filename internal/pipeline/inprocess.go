package pipeline

import (
	"context"
	"io"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/protocol"
)

// InProcessPack is a pack hosted inside jkd. The pipeline treats it as any pack: it reaches jkd's
// caches through pack/describe's cache offer, as packs on disk do, and the graph service gets its
// fragments typed when its host can hand them over (FragmentExtractor), as any in-process host
// may. internal/daemoncmd injects the ones jkd ships; the pipeline names none.
type InProcessPack struct {
	// Descriptor is what its host answers pack/describe, as the pipeline needs it before any host
	// runs: its claims, toolchain kinds and step kinds.
	Descriptor protocol.Descriptor
	// Dir is ${pack} in its actions: where its helpers ship. Config.HelperDir by default.
	Dir string
	// New makes the pack's host for one workspace.
	New func() InProcessHost
}

// InProcessHost is an in-process pack's host: it serves the pack contract on rwc.
type InProcessHost interface {
	Serve(ctx context.Context, rwc io.ReadWriteCloser) error
}

// FragmentExtractor is an in-process host that hands graph/extract's answer over as typed
// fragments, with no JSON on the way (partial as protocol.ExtractResult.Partial). The host has
// been described first, and params names the workspace's root as the contract's call does.
type FragmentExtractor interface {
	ExtractFragments(ctx context.Context, params protocol.ExtractParams) (frags []*graph.Fragment, diags []protocol.Diagnostic, partial bool, err error)
}
