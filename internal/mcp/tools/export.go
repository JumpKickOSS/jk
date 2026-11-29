package tools

import (
	"context"
	"strings"

	"jumpkick.build/jk/internal/mcp"
)

// Exports writes a project out in another build tool's format (project/export); a Lifecycle
// backend that also exports implements it. A format is a pack's word.
type Exports interface {
	Export(ctx context.Context, e ExportAsk) (ExportAnswer, error)
}

// ExportAsk is one export of the project at Dir.
type ExportAsk struct {
	Dir, Format        string
	Options            map[string]string
	Overwrite, Preview bool
}

// ExportAnswer is what an export wrote (or, previewed, would write) and its notes; Refused names
// the files that are there, when Overwrite was not given (nothing is written then).
type ExportAnswer struct {
	Format                string
	Files, Wrote, Refused []string
	Notes                 []string
}

const exportDescription = "Write the project out in another build tool's format, as jk export (a format is its pack's word; an unknown one answers the formats there are). Returns the paths written; read them yourself. preview=true writes nothing; overwrite=true replaces files that are there. IDE files: ide."

func (s *Set) exports() (Exports, bool) {
	if s.b.Lifecycle == nil || !s.b.Lifecycle.Serves("export") {
		return nil, false
	}
	e, ok := s.b.Lifecycle.(Exports)
	return e, ok
}

func (s *Set) exportTool() mcp.Tool {
	props := []mcp.Prop{
		mcp.P("format", mcp.String("The target format, the pack's word")),
		mcp.P("dir", mcp.String()),
		mcp.P("scope", mcp.String("The lock scopes a format freezes, the harness's words")),
		mcp.P("out", mcp.String("Where a one-file format writes, relative to the project")),
		mcp.P("overwrite", mcp.Boolean()),
		mcp.P("preview", mcp.Boolean()),
	}
	spec := mcp.Spec{Name: "export", Description: exportDescription, Input: withGoal(props, "format"), Paths: []string{"out"}}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		ex, ok := s.exports()
		if !ok {
			return mcp.ErrorText(unavailable("export") + "\n"), nil
		}
		dir, err := c.RequiredDir()
		if err != nil {
			return mcp.Result{}, err
		}
		opts := map[string]string{}
		for _, k := range []string{"scope", "out"} {
			if v := strings.TrimSpace(c.Str(k)); v != "" {
				opts[k] = v
			}
		}
		a, err := ex.Export(ctx, ExportAsk{Dir: dir, Format: c.Str("format"), Options: opts, Overwrite: c.Flag("overwrite"), Preview: c.Flag("preview")})
		if err != nil {
			return failed(err)
		}
		var b strings.Builder
		for _, n := range a.Notes {
			b.WriteString("note: " + n + "\n")
		}
		if len(a.Refused) > 0 {
			return mcp.ErrorText(b.String() + "refused, nothing written: " + strings.Join(a.Refused, ", ") + " exist; overwrite=true replaces them\n"), nil
		}
		verb, paths := "wrote", a.Wrote
		if c.Flag("preview") {
			verb, paths = "would write", a.Files
		}
		for _, p := range paths {
			b.WriteString(verb + " " + p + "\n")
		}
		return mcp.Text(b.String()), nil
	}}
}
