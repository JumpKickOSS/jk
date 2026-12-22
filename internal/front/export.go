package front

import (
	"context"
	"strings"

	"jumpkick.build/jk/internal/mcp"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/protocol"
)

// exportPipeline is the pipeline's project/export.
type exportPipeline interface {
	ProjectExport(ctx context.Context, in protocol.ExportParams) (protocol.ExportResult, error)
}

// Export is tools.Exports over the pipeline: the same export as jk export.
func (m mcpLifecycle) Export(ctx context.Context, e tools.ExportAsk) (tools.ExportAnswer, error) {
	ep, ok := m.p.(exportPipeline)
	if !ok {
		return tools.ExportAnswer{}, errNoExport
	}
	r, err := ep.ProjectExport(ctx, protocol.ExportParams{Env: mcp.EnvOf(ctx), Dir: e.Dir, Format: e.Format, Options: e.Options, Overwrite: e.Overwrite, DryRun: e.Preview})
	if err != nil {
		return tools.ExportAnswer{}, err
	}
	a := tools.ExportAnswer{Format: r.Format, Wrote: r.Wrote}
	for _, f := range r.Files {
		a.Files = append(a.Files, f.File)
	}
	for _, d := range r.Diagnostics {
		if d.Code == protocol.ExportExistsCode {
			a.Refused = append(a.Refused, strings.TrimSuffix(strings.TrimPrefix(d.Message, "refusing to overwrite "), " (pass --overwrite)"))
			continue
		}
		a.Notes = append(a.Notes, string(d.Severity)+": "+d.Message)
	}
	return a, nil
}

type exportError string

func (e exportError) Error() string { return string(e) }

const errNoExport = exportError("this jkd cannot export projects")
