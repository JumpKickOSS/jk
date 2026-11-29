package tools

import (
	"context"
	"fmt"
	"strings"

	"jumpkick.build/jk/internal/mcp"
)

// IdeFiles writes IDE project files from the packs' IDE models (ide/model), as jk ide does.
// Nil, or Serves false (no loaded pack models IDEs): the ide tool is not listed.
type IdeFiles interface {
	Serves() bool
	Ide(ctx context.Context, r IdeRequest) (IdeAnswer, error)
}

// IdeRequest is what to write: Kinds in the packs' words (empty: every kind jk ide writes).
type IdeRequest struct {
	Dir     string
	Kinds   []string
	Preview bool
}

// IdeAnswer is what was written (or, previewed, would be).
type IdeAnswer struct {
	Root          string
	Files, Notes  []string
	Warnings      []string
	Fetched, Have int
}

const ideDescription = "Write IDE project files, as jk ide: kind=idea (.idea, *.iml), vscode (.vscode, Eclipse metadata) or all (default); .bsp/jk.json too. Dependencies are synced first (lock, jars, sources). preview=true lists the files without writing."

func (s *Set) ideTool() mcp.Tool {
	props := []mcp.Prop{
		mcp.P("kind", mcp.OneOf("all", "idea", "vscode")),
		mcp.P("dir", mcp.String()),
		mcp.P("preview", mcp.Boolean()),
	}
	spec := mcp.Spec{Name: "ide", Description: ideDescription, Input: withGoal(props)}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		if s.b.Ide == nil {
			return mcp.ErrorText(unavailable("ide") + "\n"), nil
		}
		dir, err := c.RequiredDir()
		if err != nil {
			return mcp.Result{}, err
		}
		var kinds []string
		switch k := strings.ToLower(strings.TrimSpace(c.Str("kind"))); k {
		case "", "all":
		case "idea", "vscode":
			kinds = []string{k}
		default:
			return mcp.Result{}, Invalid("kind is idea, vscode or all")
		}
		preview := c.Flag("preview")
		a, err := s.b.Ide.Ide(ctx, IdeRequest{Dir: dir, Kinds: kinds, Preview: preview})
		if err != nil {
			return failed(err)
		}
		var b strings.Builder
		verb := "wrote"
		if preview {
			verb = "would write"
		}
		for _, f := range a.Files {
			b.WriteString(verb + " " + f + "\n")
		}
		for _, w := range a.Warnings {
			b.WriteString("warning: " + w + "\n")
		}
		for _, n := range a.Notes {
			b.WriteString("note: " + n + "\n")
		}
		if a.Fetched > 0 {
			fmt.Fprintf(&b, "fetched %d packages\n", a.Fetched)
		}
		if preview {
			b.WriteString("nothing written; call again without preview to write\n")
		} else {
			fmt.Fprintf(&b, "%d IDE files for %s; restart or reload the project in the IDE\n", len(a.Files), a.Root)
		}
		return mcp.Text(b.String()), nil
	}}
}
