package front

import (
	"context"

	"jumpkick.build/jk/internal/mcp"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/protocol"
)

// lifecyclePipeline is the pipeline's project/* family.
type lifecyclePipeline interface {
	ProjectTemplates(ctx context.Context, in protocol.TemplatesParams) (protocol.TemplatesResult, error)
	ProjectNew(ctx context.Context, in protocol.NewProjectParams) (protocol.NewProjectResult, error)
	ProjectImport(ctx context.Context, in protocol.ImportParams) (protocol.ImportResult, error)
	// Serves says whether a loaded pack's descriptor lists method.
	Serves(method string) bool
}

// Serves is tools.Lifecycle: new needs a pack serving project/new, import one serving
// project/import.
func (m mcpLifecycle) Serves(tool string) bool {
	switch tool {
	case "new":
		return m.p.Serves("project/new")
	case "import":
		return m.p.Serves("project/import")
	case "export":
		_, ok := m.p.(exportPipeline)
		return ok && m.p.Serves("project/export")
	}
	return false
}

// mcpLifecycle is tools.Lifecycle over the pipeline: the same projects as jk new and jk import,
// a project of its own wired for agents as jk new wires one.
type mcpLifecycle struct {
	p      lifecyclePipeline
	agents *agentsService
}

func (m mcpLifecycle) Templates(ctx context.Context, dir, lang string) ([]tools.TemplateRow, error) {
	r, err := m.p.ProjectTemplates(ctx, protocol.TemplatesParams{Env: mcp.EnvOf(ctx), Dir: dir, Lang: lang})
	if err != nil {
		return nil, err
	}
	var out []tools.TemplateRow
	for _, t := range r.Templates {
		out = append(out, tools.TemplateRow{ID: t.ID, Language: t.Language, Description: t.Description, Pack: t.Pack})
	}
	return out, nil
}

func (m mcpLifecycle) New(ctx context.Context, n tools.NewProject) (tools.NewAnswer, error) {
	r, err := m.p.ProjectNew(ctx, protocol.NewProjectParams{Env: mcp.EnvOf(ctx), Dir: n.Dir, Target: n.Target, Name: n.Name, Template: n.Template,
		Lang: n.Lang, Layout: n.Layout, Params: n.Params, NoMember: n.NoMember, DryRun: n.Preview})
	if err != nil {
		return tools.NewAnswer{}, err
	}
	a := tools.NewAnswer{Dir: r.Dir, Template: r.Template, Workspace: r.Workspace, Manifest: r.Manifest, Files: r.Files, Notes: r.Notes}
	if r.Workspace == "" && !n.Preview && m.agents != nil {
		w, err := m.agents.AgentsSetup(ctx, protocol.AgentsSetupParams{Dir: r.Dir})
		if err != nil {
			a.Notes = append(a.Notes, "agents not wired: "+err.Error())
		}
		for _, ch := range w.Changes {
			a.Wired = append(a.Wired, ch.File)
		}
		a.Notes = append(a.Notes, w.Notes...)
	}
	return a, nil
}

func (m mcpLifecycle) Import(ctx context.Context, i tools.ImportBuild) (tools.ImportAnswer, error) {
	r, err := m.p.ProjectImport(ctx, protocol.ImportParams{Env: mcp.EnvOf(ctx), Dir: i.Dir, Source: i.Source, Profiles: i.Profiles, Overwrite: i.Overwrite, DryRun: i.Preview})
	if err != nil {
		return tools.ImportAnswer{}, err
	}
	return tools.ImportAnswer{Source: r.Source, Error: r.Error, Exit: r.Exit, Wrote: r.Wrote, Issues: r.Issues}, nil
}
