package front

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"jumpkick.build/jk/internal/bsp"
	"jumpkick.build/jk/internal/httpapi"
	"jumpkick.build/jk/internal/mcp"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/protocol"
)

// idePipeline is the pipeline's ide/model.
type idePipeline interface {
	IdeModel(ctx context.Context, in protocol.IdeModelParams) (protocol.IdeModelResult, error)
	Serves(method string) bool
}

// mcpIde is tools.IdeFiles over the pipeline: the files jk ide writes, .bsp/jk.json naming the
// jk on PATH (an IDE starts it as the user's jk).
type mcpIde struct {
	p       idePipeline
	version string
}

func (m mcpIde) Serves() bool { return m.p.Serves("ide/model") }

// ideKinds are the files jk ide writes by default, in the packs' words.
var ideKinds = []string{"idea", "vscode"}

func (m mcpIde) Ide(ctx context.Context, r tools.IdeRequest) (tools.IdeAnswer, error) {
	kinds := r.Kinds
	if len(kinds) == 0 {
		kinds = ideKinds
	}
	res, err := m.p.IdeModel(ctx, protocol.IdeModelParams{Dir: r.Dir, Env: mcp.EnvOf(ctx), Write: kinds, DryRun: r.Preview, Sources: true, Bsp: true})
	if err != nil {
		return tools.IdeAnswer{}, err
	}
	var a tools.IdeAnswer
	for _, d := range res.Diagnostics {
		if d.Severity == protocol.SeverityError {
			return a, fmt.Errorf("the workspace does not resolve: %s", d.Message)
		}
		a.Warnings = append(a.Warnings, d.Message)
	}
	if res.Sync != nil {
		a.Fetched, a.Have = res.Sync.Fetched, res.Sync.UpToDate
	}
	for _, md := range res.Models {
		a.Files = append(a.Files, md.Wrote...)
		a.Notes = append(a.Notes, md.Notes...)
	}
	a.Root = bsp.Root(res.Models)
	if a.Root == "" {
		a.Root = r.Dir
	}
	if r.Preview {
		a.Files = append(a.Files, a.Root+"/.bsp/jk.json")
		return a, nil
	}
	p, err := bsp.WriteConnection(a.Root, "jk", m.version, bsp.Languages(res.Models))
	if err != nil {
		return a, err
	}
	a.Files = append(a.Files, p)
	return a, nil
}

// httpIde is httpapi.IdeModels over the pipeline, nil when it makes no models.
func httpIde(f *Front) httpapi.IdeModels {
	ip, ok := f.cfg.Pipeline.(idePipeline)
	if !ok {
		return nil
	}
	return httpIdeModels{ip}
}

type httpIdeModels struct{ p idePipeline }

func (h httpIdeModels) IdeModel(ctx context.Context, params json.RawMessage) (json.RawMessage, error) {
	var in protocol.IdeModelParams
	if err := json.Unmarshal(params, &in); err != nil {
		return nil, invalid("ide/model params: " + err.Error())
	}
	in.Env = nil // as a job's: what is asked over HTTP chooses no environment (fromHTTP)
	r, err := h.p.IdeModel(ctx, in)
	if err != nil {
		return nil, rpcErr(err)
	}
	for _, d := range r.Diagnostics {
		if d.Severity == protocol.SeverityError {
			return nil, rpcErr(fmt.Errorf("the workspace does not resolve: %s", d.Message))
		}
	}
	if len(r.Models) == 0 {
		return nil, rpcErr(errors.New("no pack of this workspace makes an IDE model"))
	}
	return r.Models[0].Model, nil
}
