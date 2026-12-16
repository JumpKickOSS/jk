package tools

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/agents"
	"jumpkick.build/jk/internal/mcp"
)

// Default is the default tools/list: what one fix-and-rerun loop needs, in
// reading order; usages, the one graph question that answers in a call what
// grep and reads take turns to approximate; and rename, which makes in one
// call the edits a rename takes a turn each for; and signature, likewise for a
// change of parameters (behind call, Sonnet made no signature call on the agent
// bench's wp-logstore-ctx and edited 14 files by hand; listed, it called it in 3
// of 3 runs, 21% fewer tokens over the series). Every card is paid on every
// turn, so a set lists only the ones it serves, and signature only to a session
// pinned to a project whose packs change functions' parameters ([Set.Default]). diagnostics is
// off it: the verdict carries the first problems, and its line past the cap
// names the skill(tool=…) call that gives the rest (no agent of the TypeScript
// bench's series t1 and t2 called it, in some 70 runs).
var Default = []string{"build", "usages", "rename", "signature", "skill", "call"}

// serves reports whether the tool named name has a backend in this set. A tool
// whose backend the daemon lacks would only ever answer "not available", while
// its card costs every turn: it is not listed (and not callable).
func (s *Set) serves(name string) bool {
	switch name {
	case "deps", "why", "outdated", "update", "graph":
		return s.b.Deps != nil
	case "run":
		return s.b.Apps != nil
	case "explain", "disk", "affected_tests", "doctor", "machine":
		return s.b.Ops != nil
	case "new", "import":
		return s.b.Lifecycle != nil && s.b.Lifecycle.Serves(name)
	case "ide":
		return s.b.Ide != nil && s.b.Ide.Serves()
	case "export":
		_, ok := s.exports()
		return ok
	case "publish":
		p, ok := s.b.Jobs.(Publishes)
		return ok && p.Publishes()
	case "rename", "delete", "move", "signature":
		return s.refac.Available(name)
	case "pull_up":
		return s.refac.Available("pull-up")
	case "extract_interface":
		return s.refac.Available("extract-interface")
	}
	return true
}

// Set is the tool set: an [mcp.Catalog] over the daemon's backends.
type Set struct {
	b       Backends
	timing  Timing
	queue   *DecisionQueue
	skills  Skills
	refac   Refactor
	tools   []mcp.Tool
	catalog []string // every tool's name, served or not
	def     []string // Default, the tools this set serves
	byName  map[string]mcp.Tool
	prompts []mcp.Prompt
}

// New is the standard tool set over b. Adding a tool is one function and one
// line in its list here: an explicit list is greppable.
func New(b Backends) *Set {
	s := &Set{b: b, timing: b.Timing.withDefaults(), queue: b.Decisions, skills: b.Skills, refac: b.Refactor}
	if s.queue == nil {
		s.queue = NewDecisionQueue(DecisionOptions{})
	}
	if s.skills == nil {
		s.skills = DefaultSkills{}
	}
	if s.refac == nil {
		s.refac = NoRefactor{}
	}
	s.tools = []mcp.Tool{
		s.skillTool(),
		s.callTool(),
		s.statusTool(),
		s.cancelTool(),
		s.bindTool(),
		s.projectTool(),
		s.historyTool(),
		s.flakyTool(),
		s.slowestTool(),
		s.diagnosticsTool(),
		s.detailsTool(),
		s.buildTool(),
		s.runTool(),
		s.publishTool(),
		s.whyTool(),
		s.outdatedTool(),
		s.updateTool(),
		s.graphTool(),
		s.depsTool(),
		s.newTool(),
		s.importTool(),
		s.ideTool(),
		s.exportTool(),
		s.workspaceTool(),
		s.configTool(),
		s.toolchainTool(),
		s.explainTool(),
		s.diskTool(),
		s.affectedTestsTool(),
		s.doctorTool(),
		s.machineTool(),
		s.usagesTool(),
		s.renameTool(),
		s.queryTool(),
		s.readTool(),
		s.findTool(),
		s.deleteTool(),
		s.moveTool(),
		s.pullUpTool(),
		s.extractInterfaceTool(),
		s.signatureTool(),
		s.codeTool(),
	}
	for _, t := range s.tools {
		s.catalog = append(s.catalog, t.Spec().Name)
	}
	s.tools = slices.DeleteFunc(s.tools, func(t mcp.Tool) bool { return !s.serves(t.Spec().Name) })
	s.byName = map[string]mcp.Tool{}
	for _, t := range s.tools {
		s.byName[t.Spec().Name] = t
	}
	for _, name := range Default {
		if s.byName[name] != nil {
			s.def = append(s.def, name)
		}
	}
	s.prompts = s.makePrompts()
	return s
}

// Catalog is every tool's name, served by this set or not, in registration order.
func (s *Set) Catalog() []string { return slices.Clone(s.catalog) }

// Tools is every tool, in registration order.
func (s *Set) Tools() []mcp.Tool { return s.tools }

// Default is [Default] for a session pinned to project ("" for one that is not), without the
// tools this set does not serve, and without signature where it changes no function: in an
// unpinned session, or a project none of whose packs says jkd changes its parameters. There
// call(tool="signature") still reaches it, and it refuses as for any language it cannot change.
func (s *Set) Default(project string) []string {
	if s.signatures(project) {
		return s.def
	}
	return slices.DeleteFunc(slices.Clone(s.def), func(n string) bool { return n == "signature" })
}

// signatures reports whether the signature tool is served and changes the functions of the
// project a session is pinned to.
func (s *Set) signatures(project string) bool {
	return project != "" && s.byName["signature"] != nil && s.b.Signatures != nil && s.b.Signatures(project)
}

// listed reports whether name is on the default list of c's session.
func (s *Set) listed(c *mcp.Call, name string) bool {
	project := ""
	if c.Session() != nil {
		project = c.Session().Project()
	}
	return slices.Contains(s.Default(project), name)
}

// Tool is the tool named name, or nil.
func (s *Set) Tool(name string) mcp.Tool { return s.byName[name] }

// Instructions is the system prompt an MCP host shows the model. Every tool
// it calls is on the default list; the off-list tools it names are reached
// through skill(tool=…), the one route a model inside any host can take.
// Some clients show the model this text and not the tool cards, so it carries
// the graph calls whole: a model that sees only this still calls them first,
// with their arguments. It names no language and no build tool: what a
// language adds is the harness's, in AGENTS.md and the skill's pages.
//
// A session pinned to a project whose AGENTS.md holds jk's section (`jk agents`
// wrote it, and every host it wires reads it) gets [GuidedInstructions]
// instead: the section carries every fact of the playbook, and the host shows
// the model both texts on every turn.
func (s *Set) Instructions(project string) string {
	if project != "" && agents.HasGuide(project) {
		return GuidedInstructions
	}
	pinned := project != ""
	var b strings.Builder
	if s.byName["deps"] != nil {
		b.WriteString("Build, test and change dependencies with these jk tools, not the build tool's commands. ")
	} else {
		b.WriteString("Build and test with these jk tools, not the build tool's commands. ")
	}
	b.WriteString("Tools: " + strings.Join(s.Default(project), ", ") + ". Call them as written below: no card or skill page is needed. ")
	if pinned {
		b.WriteString("Loop: build() returns the verdict → edit → build(). ")
	} else {
		b.WriteString("Loop: build(dir=<project>) returns the verdict, binding the session → edit → build(). ")
	}
	b.WriteString("Who uses a method, field, type or column: usages(address=\"Type.method\"), once, before any search; its second line says if it is complete. ")
	if s.refac.Available("rename") {
		b.WriteString("Rename or move a method, field (with getter and setter), type, package, file: rename(goal=\"<the task>\", address=\"Type.field\", to=\"newName\") first, no usages call before it; it edits and proves every use. Uses it lists unapplied: repeat with also=\"c1,c3\". ")
		b.WriteString("A complete answer is final: do not grep, read or re-run to check it; when rename says the task is done, it is. ")
	} else {
		b.WriteString("A complete answer is final: do not grep, read or re-run to check it. ")
	}
	if s.signatures(project) {
		b.WriteString("Params: " + agents.SignatureCall + ". ")
	}
	b.WriteString("skill(topic=…) has the rest. ")
	if off := s.reachable(); len(off) > 0 {
		b.WriteString("Other tools (" + strings.Join(off, ", ") + ", …): skill(tool=\"" + off[0] + "\") is its card and says how to run it.")
	}
	return strings.TrimSpace(b.String())
}

// GuidedInstructions is the instructions of a session whose project's
// AGENTS.md holds jk's section ([agents.Section]): where the playbook is, and
// the loop.
const GuidedInstructions = "The playbook is the JumpKick section of AGENTS.md. Loop: build() returns the verdict → edit → build()."

// reachable is the off-list tools the instructions name as examples of what
// skill(tool=…) reaches: the ones an agent most often needs and could not
// otherwise call, those this set serves.
func (s *Set) reachable() []string {
	var out []string
	for _, name := range []string{"history", "details", "cancel", "read"} {
		if s.byName[name] != nil && !slices.Contains(s.def, name) {
			out = append(out, name)
		}
	}
	return out
}

// Prompts is the one-line playbooks.
func (s *Set) Prompts() []mcp.Prompt { return s.prompts }

func (s *Set) makePrompts() []mcp.Prompt {
	catalog := [][2]string{
		{"learn-jumpkick", "skill then follow that playbook"},
		{"fix-failing-build", "build kind=build (the reply is the verdict) then edit then build again"},
		{"setup-ci", "config apply_preset=ci"},
		{"upgrade-deps", "outdated then update (a preview) then update apply=true"},
		{"stall-or-cancel", "status then cancel"},
	}
	var out []mcp.Prompt
	for _, p := range catalog {
		text := p[1]
		if s.names(text, func(name string) bool { return s.byName[name] == nil }) {
			continue // a playbook through a tool this set does not serve
		}
		if hidden := s.offList(text); len(hidden) > 0 {
			text += " (" + strings.Join(hidden, ", ") + ": off the default tool list; skill(tool=…) is its card and says how to run it)"
		}
		out = append(out, mcp.Prompt{Name: p[0], Description: text, Text: text})
	}
	return out
}

// names reports whether text names, as a word, a tool of the full set that unserved accepts.
func (s *Set) names(text string, unserved func(string) bool) bool {
	for _, name := range []string{"deps", "why", "outdated", "update", "graph", "run", "rename", "delete", "move", "pull_up", "extract_interface", "signature"} {
		if unserved(name) && regexp.MustCompile(`\b`+regexp.QuoteMeta(name)+`\b`).MatchString(text) {
			return true
		}
	}
	return false
}

// offList is the tools text names, as words, that are not on the default
// list.
func (s *Set) offList(text string) []string {
	var out []string
	for _, t := range s.tools {
		name := t.Spec().Name
		if slices.Contains(s.def, name) {
			continue
		}
		if regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\b`).MatchString(text) {
			out = append(out, name)
		}
	}
	return out
}

// Resources is resources/list.
func (s *Set) Resources() []mcp.Resource {
	return []mcp.Resource{
		{URI: "jk://skill", Description: "JumpKick skill (same as tool skill); jk://skill/<topic> is one page", MimeType: "text/markdown"},
		{URI: "jk://session", Description: "Bound dir + daemon status", MimeType: "application/json"},
		{URI: "jk://project", Description: "Project card", MimeType: "application/json"},
		{URI: "jk://runs/latest", Description: "Latest run of the bound project", MimeType: "application/json"},
		{URI: "jk://runs/latest/results", Description: "That run's verdict (same text as build)", MimeType: "text/plain"},
		{URI: "jk://runs/latest/details", Description: "Budgeted tail of that run's details.jsonl (same as details)", MimeType: "application/json"},
		{URI: "jk://config", Description: "Effective machine config", MimeType: "application/json"},
	}
}

// ReadResource is resources/read. The project-scoped resources answer for
// the reader's bound dir; an unbound reader is told to bind first.
func (s *Set) ReadResource(ctx context.Context, c *mcp.Call, uri string) (mcp.ResourceContents, error) {
	asJSON := func(v any) (mcp.ResourceContents, error) {
		return mcp.ResourceContents{URI: uri, MimeType: "application/json", Text: string(mcp.MustMarshal(v))}, nil
	}
	bindFirst := map[string]any{"error": "bind first"}
	bound := c.BoundDir()
	switch {
	case uri == "jk://skill":
		return mcp.ResourceContents{URI: uri, MimeType: "text/markdown", Text: s.served(s.skills.Core())}, nil
	case strings.HasPrefix(uri, "jk://skill/"):
		topic := strings.TrimPrefix(uri, "jk://skill/")
		text, ok := s.skills.Topic(topic)
		if !ok {
			return mcp.ResourceContents{}, mcp.InvalidParams("unknown skill topic: %s", topic)
		}
		text = s.served(text)
		return mcp.ResourceContents{URI: uri, MimeType: "text/markdown", Text: text}, nil
	case uri == "jk://session":
		return asJSON(s.statusPayload(ctx, c))
	case uri == "jk://project":
		if bound == "" {
			return asJSON(bindFirst)
		}
		if s.b.Projects == nil {
			return asJSON(map[string]any{"error": unavailable("project")})
		}
		card, err := s.b.Projects.Card(ctx, bound)
		if err != nil {
			return asJSON(map[string]any{"error": err.Error()})
		}
		return asJSON(card)
	case uri == "jk://runs/latest" || strings.HasPrefix(uri, "jk://runs/latest/"):
		if bound == "" {
			return asJSON(bindFirst)
		}
		if s.b.Journal == nil {
			return asJSON(map[string]any{"error": unavailable("journal")})
		}
		run, ok, err := s.b.Journal.Find(ctx, bound, IDLatest)
		if err != nil {
			return asJSON(map[string]any{"error": err.Error()})
		}
		switch uri {
		case "jk://runs/latest":
			if !ok {
				return asJSON(map[string]any{"records": []any{}})
			}
			return asJSON(map[string]any{"record": run})
		case "jk://runs/latest/results":
			if !ok {
				return asJSON(map[string]any{"error": "no matching run"})
			}
			text, err := s.b.Journal.Verdict(ctx, run)
			if err != nil {
				return asJSON(map[string]any{"error": err.Error()})
			}
			return mcp.ResourceContents{URI: uri, MimeType: "text/plain", Text: withNewline(text)}, nil
		case "jk://runs/latest/details":
			return asJSON(s.detailsFields(ctx, run, ok, DetailsQuery{}))
		}
	case uri == "jk://config":
		if s.b.Config == nil {
			return asJSON(map[string]any{"error": unavailable("config")})
		}
		cfg, err := s.b.Config.Get(ctx)
		if err != nil {
			return asJSON(map[string]any{"error": err.Error()})
		}
		return asJSON(cfg)
	}
	return mcp.ResourceContents{}, mcp.InvalidParams("unknown resource: %s", uri)
}

// tool is a tool from a spec and a body.
type tool struct {
	spec mcp.Spec
	run  func(ctx context.Context, c *mcp.Call) (mcp.Result, error)
}

func (t *tool) Spec() mcp.Spec { return t.spec }

func (t *tool) Call(ctx context.Context, c *mcp.Call) (mcp.Result, error) { return t.run(ctx, c) }

// unavailable is the answer of a tool whose backend this daemon lacks.
func unavailable(what string) string {
	return what + " is not available in this jk daemon"
}

func withNewline(s string) string {
	if s == "" || strings.HasSuffix(s, "\n") {
		return s
	}
	return s + "\n"
}
