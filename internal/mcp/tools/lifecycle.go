package tools

import (
	"context"
	"fmt"
	"strings"

	"jumpkick.build/jk/internal/mcp"
)

// Lifecycle makes projects: from a pack's template, or from another build tool's files (the
// project/* family). Nil: new and import are not listed.
type Lifecycle interface {
	// Serves says whether a loaded pack answers the tool (new, import): a tool no pack serves
	// would only ever answer "not available" and is not listed.
	Serves(tool string) bool
	Templates(ctx context.Context, dir, lang string) ([]TemplateRow, error)
	New(ctx context.Context, n NewProject) (NewAnswer, error)
	Import(ctx context.Context, i ImportBuild) (ImportAnswer, error)
}

// TemplateRow is one template a pack renders.
type TemplateRow struct {
	ID, Language, Description, Pack string
}

// NewProject is a project to make: Target (absolute) from Template, answered by Params.
type NewProject struct {
	Dir, Target, Name, Template, Lang, Layout string
	Params                                    map[string]string
	NoMember, Preview                         bool
}

// NewAnswer is what a new project wrote (or, previewed, would write) and the agent files wired.
type NewAnswer struct {
	Dir, Template, Workspace, Manifest string
	Files, Wired, Notes                []string
}

// ImportBuild is an import of another tool's build file (Source, else the one found in Dir).
type ImportBuild struct {
	Dir, Source        string
	Profiles           []string
	Overwrite, Preview bool
}

// ImportAnswer is what an import did.
type ImportAnswer struct {
	Source, Error string
	Exit          int
	Wrote, Issues []string
}

const newDescription = "Make a project from a template (as jk new; default app): action=templates lists them; preview=true lists the files without writing. Inside a project it becomes a member."

func (s *Set) newTool() mcp.Tool {
	props := []mcp.Prop{
		mcp.P("action", mcp.OneOf("create", "templates")),
		mcp.P("name", mcp.String("Project name; its directory under dir")),
		mcp.P("dir", mcp.String("Where the project goes (default: the bound dir)")),
		mcp.P("template", mcp.String("Template id from action=templates, a path or a URL")),
		mcp.P("lang", mcp.String()),
		mcp.P("group", mcp.String()),
		mcp.P("layout", mcp.String()),
		mcp.P("params", mcp.Schema{Type: "object", Description: "Template answers, key: value"}),
		mcp.P("standalone", mcp.Boolean("A project of its own even inside a workspace")),
		mcp.P("preview", mcp.Boolean()),
	}
	// name and template are paths too: confined like dir (a template may be a local directory,
	// which is read; name is where the project is written).
	spec := mcp.Spec{Name: "new", Description: newDescription, Input: withGoal(props), Paths: []string{"name", "template"}}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		if s.b.Lifecycle == nil {
			return mcp.ErrorText(unavailable("new") + "\n"), nil
		}
		dir := c.Dir()
		if strings.EqualFold(c.Action("create"), "templates") {
			rows, err := s.b.Lifecycle.Templates(ctx, dir, c.Str("lang"))
			if err != nil {
				return failed(err)
			}
			var b strings.Builder
			for _, r := range rows {
				fmt.Fprintf(&b, "%s (%s): %s\n", r.ID, r.Language, r.Description)
			}
			return mcp.Text(b.String()), nil
		}
		name := strings.TrimSpace(c.Str("name"))
		if name == "" {
			return mcp.Result{}, mcp.InvalidParams("new: name the project (its directory under dir)")
		}
		if dir == "" {
			return mcp.Result{}, mcp.InvalidParams("new: requires arguments.dir, where the project goes")
		}
		// The confinement check reads a path lexically; the file system resolves a link before a
		// `..` after it. A name is a directory under dir, so neither absolute nor climbing.
		if escapesDir(name) {
			return mcp.Result{}, mcp.InvalidParams("new: name is the project's directory under dir: no absolute path and no ..")
		}
		params := map[string]string{}
		if m, ok := c.Args["params"].(map[string]any); ok {
			for k, v := range m {
				params[k] = fmt.Sprint(v)
			}
		}
		if g := c.Str("group"); g != "" {
			params["group"] = g
		}
		tmpl := c.Str("template")
		if tmpl == "" {
			tmpl = "app"
		}
		if !strings.Contains(tmpl, "://") && (strings.HasPrefix(tmpl, "~") || hasDotDot(tmpl)) {
			return mcp.Result{}, mcp.InvalidParams("new: a template path stays in the workspace: no ~ and no ..")
		}
		a, err := s.b.Lifecycle.New(ctx, NewProject{Dir: dir, Target: joinPath(dir, name), Name: name, Template: tmpl,
			Lang: c.Str("lang"), Layout: c.Str("layout"), Params: params, NoMember: c.Flag("standalone"), Preview: c.Flag("preview")})
		if err != nil {
			return failed(err)
		}
		var b strings.Builder
		if c.Flag("preview") {
			fmt.Fprintf(&b, "would make %s from %s; nothing written: call again without preview to create\n", a.Dir, a.Template)
			for _, f := range a.Files {
				b.WriteString("  " + f + "\n")
			}
			if a.Manifest != "" {
				b.WriteString("jk.toml:\n" + a.Manifest)
			}
			return mcp.Text(b.String()), nil
		}
		fmt.Fprintf(&b, "created %s from %s (%d files)", a.Dir, a.Template, len(a.Files))
		if a.Workspace != "" {
			fmt.Fprintf(&b, ", a member of %s", a.Workspace)
		}
		b.WriteString("\n")
		if len(a.Wired) > 0 {
			b.WriteString("agent files: " + strings.Join(a.Wired, ", ") + "\n")
		}
		for _, n := range a.Notes {
			b.WriteString("note: " + n + "\n")
		}
		fmt.Fprintf(&b, "bind {dir: %s} next\n", a.Dir)
		return mcp.Text(b.String()), nil
	}}
}

const importDescription = "Write jk.toml from another build tool's files (those a harness reads), as jk import; it runs the project's own build (Gradle) to read the model, so it is refused unless the operator allows it ([agent] import = true): otherwise ask the person to run jk import. preview=true writes nothing."

// importRefusal is the import tool's answer when the operator has not allowed it.
const importRefusal = "refused: import runs the project's own build (its Gradle or Maven build files) to read the model, and on the agent channel nobody was asked. Ask the person to run `jk import` in %s themselves (running it is their consent), or to allow it for agents with [agent] import = true in their jk config.toml.\n"

func (s *Set) importTool() mcp.Tool {
	props := []mcp.Prop{
		mcp.P("dir", mcp.String()),
		mcp.P("source", mcp.String("The build file (default: the one found in dir)")),
		mcp.P("profiles", mcp.Strings("The build's profiles to activate")),
		mcp.P("overwrite", mcp.Boolean()),
		mcp.P("preview", mcp.Boolean()),
	}
	spec := mcp.Spec{Name: "import", Description: importDescription, Input: withGoal(props), Paths: []string{"source"}}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		if s.b.Lifecycle == nil {
			return mcp.ErrorText(unavailable("import") + "\n"), nil
		}
		dir, err := c.RequiredDir()
		if err != nil {
			return mcp.Result{}, err
		}
		if !s.b.AllowImport {
			return mcp.ErrorText(fmt.Sprintf(importRefusal, dir)), nil
		}
		src := c.Str("source")
		if src != "" {
			src = joinPath(dir, src)
		}
		a, err := s.b.Lifecycle.Import(ctx, ImportBuild{Dir: dir, Source: src, Profiles: c.List("profiles"),
			Overwrite: c.Flag("overwrite"), Preview: c.Flag("preview")})
		if err != nil {
			return failed(err)
		}
		var b strings.Builder
		verb := "wrote"
		if c.Flag("preview") {
			verb = "would write"
		}
		for _, w := range a.Wrote {
			b.WriteString(verb + " " + w + "\n")
		}
		for _, is := range a.Issues {
			b.WriteString("issue: " + is + "\n")
		}
		if a.Exit != 0 {
			msg := a.Error
			if msg == "" {
				msg = fmt.Sprintf("the import of %s stopped (exit %d)", a.Source, a.Exit)
			}
			return mcp.ErrorText(b.String() + msg + "\n"), nil
		}
		if !c.Flag("preview") {
			b.WriteString("imported " + a.Source + "; build(kind=build) next\n")
		}
		return mcp.Text(b.String()), nil
	}}
}

// escapesDir reports a path that is absolute (either separator style, or a drive) or climbs.
func escapesDir(p string) bool {
	return strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) || (len(p) > 1 && p[1] == ':') || hasDotDot(p)
}

// hasDotDot reports a `..` segment (either separator style).
func hasDotDot(p string) bool {
	for _, seg := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return true
		}
	}
	return false
}

// joinPath is p under dir unless p is absolute (either separator style).
func joinPath(dir, p string) string {
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) || (len(p) > 2 && p[1] == ':') {
		return p
	}
	sep := "/"
	if strings.Contains(dir, `\`) && !strings.Contains(dir, "/") {
		sep = `\`
		p = strings.ReplaceAll(p, "/", sep) // one separator in a Windows path (svc/api: svc\api)
	}
	return strings.TrimRight(dir, `/\`) + sep + p
}
