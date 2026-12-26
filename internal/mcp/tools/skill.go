package tools

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/mcp"
)

const skillDescription = "How to use jk (loop, verdict). topic= one page; tool= an unlisted tool's card and how to run it."

// callDescription is the route to an off-list tool that writes.
const callDescription = "Run a tool that writes, by name: tool=, args= (skill(tool=) shows its card)."

// toolPages are the tools whose usage a topic covers: asked for by the
// tool's name, the topic answers.
var toolPages = map[string]string{
	"usages": "code", "rename": "code", "delete": "code", "move": "code", "pull_up": "code",
	"extract_interface": "code", "signature": "code", "flaky": "tests",
}

// skillTool is the skill, and the in-band route to every tool: a host lets
// the model call only what tools/list returned, and the default list is a few
// cards, so skill(tool=X) answers X's card and skill(tool=X, args={…}) calls a
// read-only X on this session as if the host had listed it; an X that writes
// is run by call (callTool), which is not read-only, so a host that asks
// before a tool that writes asks there and nowhere else. Dynamic list
// promotion (list_changed) is not used: hosts handle it badly.
func (s *Set) skillTool() mcp.Tool {
	spec := mcp.Spec{Name: "skill", Description: skillDescription, ReadOnly: true,
		Input: mcp.ObjectOf([]mcp.Prop{mcp.P("topic", mcp.String()), mcp.P("tool", mcp.String()), mcp.P("args", mcp.AnyObject())}), Forward: "tool"}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		if name := strings.TrimSpace(c.Str("tool")); name != "" {
			return s.reach(ctx, c, name)
		}
		topic := strings.TrimSpace(c.Str("topic"))
		if topic == "" {
			return mcp.Text(s.served(s.skills.Core())), nil
		}
		if text, ok := s.skills.Topic(topic); ok {
			return mcp.Text(s.served(text)), nil
		}
		// Not an error: an agent that guessed a topic gets its next move in
		// the same answer.
		name := toolName(topic)
		topics := "Topics: " + strings.Join(s.skills.Topics(), ", ") + "; no topic gives the core.\n"
		if callform.MovesFile(name) && s.listed(c, "rename") {
			return mcp.Text(s.movesBy(callform.Of(ctx)) + topics), nil
		}
		if t := s.byName[name]; t != nil && name != "skill" {
			how := "call it directly. "
			if !s.listed(c, name) {
				how = s.runs(name) + " runs it. "
			}
			if page, ok := toolPages[name]; ok {
				if text, ok := s.skills.Topic(page); ok {
					return mcp.Text("`" + name + "` is an MCP tool: " + how + "Its page, topic " + page + ":\n\n" + s.served(text) + topics), nil
				}
			}
			return mcp.Text("`" + name + "` is an MCP tool, not a topic: " + how + t.Spec().Description + "\n" + topics), nil
		}
		return mcp.Text("No skill topic `" + name + "`. " + topics), nil
	}}
}

// runs is how the model runs off-list tool name, its required arguments written out to fill in:
// skill for a read-only one, call for one that writes.
func (s *Set) runs(name string) string {
	t := s.byName[name]
	if t == nil {
		return ""
	}
	var args []string
	for _, a := range t.Spec().Input.Required {
		if a != goalArg && a != "dir" {
			args = append(args, strconv.Quote(a)+": \"…\"")
		}
	}
	via := "call"
	if t.Spec().ReadOnly {
		via = "skill"
	}
	return via + "(tool=\"" + name + "\", args={" + strings.Join(args, ", ") + "})"
}

// movesBy is the answer to an agent asking how to move (skill(topic="move")): a file or a type
// moves by rename, on its list, and a member to another type by move, which is not. An agent told
// only "move is an MCP tool: call(…)" moved the file by hand on the agent bench (JK-FHSZG).
func (s *Set) movesBy(form callform.Form) string {
	text := "A file moves by rename, which fixes what imports it: " + form.MoveFile("", "") +
		"; a type to another package: " + form.Rename("Type", "pkg.Type") + ".\n"
	if s.byName["move"] != nil {
		text += "A static member to another type: " + form.Move("Type.member", "Other") + ".\n"
	}
	return text
}

// reach is skill(tool=name): the tool's card, or with args a read-only tool's
// answer.
func (s *Set) reach(ctx context.Context, c *mcp.Call, name string) (mcp.Result, error) {
	name = spaceOrDash().ReplaceAllString(strings.ToLower(name), "_")
	t := s.byName[name]
	if t == nil {
		return mcp.Result{}, mcp.InvalidParams("no tool %s; tools: %s", name, strings.Join(s.toolNames(), ", "))
	}
	if !c.Has("args") || name == "skill" || name == "call" {
		if s.listed(c, name) {
			// Its card is the one the host already shows: on the agent bench (tk-measure,
			// 2026-12-19) 13 of 20 signature runs asked for it, 995 bytes each, and learned nothing.
			return mcp.Text("`" + name + "` is on your tool list: call it directly; its card there is all of it.\n"), nil
		}
		card, _ := c.Card(name)
		return mcp.Text("Card of `" + name + "`; " + s.runs(name) + " runs it with args as its inputSchema says.\n" + string(mcp.MustMarshal(card)) + "\n"), nil
	}
	if !t.Spec().ReadOnly {
		// Not an error: the next move is in the answer, and nothing ran.
		return mcp.Text("`" + name + "` writes, so skill does not run it: " + s.runs(name) + " does (your host may ask first). Nothing ran.\n"), nil
	}
	return s.delegate(ctx, c, name)
}

// delegate runs tool name with the call's args on the same session.
func (s *Set) delegate(ctx context.Context, c *mcp.Call, name string) (mcp.Result, error) {
	args, err := objectArg(c.Args["args"])
	if err != nil {
		return mcp.Result{}, mcp.InvalidParams("args must be an object of %s's arguments: %v", name, err)
	}
	return c.Delegate(ctx, name, args)
}

// callTool runs any tool by name, the writing ones off the default list among
// them: it is not read-only, so a host that asks before a tool that writes
// asks before it.
func (s *Set) callTool() mcp.Tool {
	spec := mcp.Spec{Name: "call", Description: callDescription,
		Input: mcp.ObjectOf([]mcp.Prop{mcp.P("tool", mcp.String()), mcp.P("args", mcp.AnyObject())}, "tool"), Forward: "tool"}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		name := spaceOrDash().ReplaceAllString(strings.ToLower(strings.TrimSpace(c.Str("tool"))), "_")
		if s.byName[name] == nil || name == "call" || name == "skill" {
			return mcp.Result{}, mcp.InvalidParams("no tool %q to call; tools: %s", name, strings.Join(s.toolNames(), ", "))
		}
		return s.delegate(ctx, c, name)
	}}
}

// objectArg is an object argument, also when the model sent it as JSON text.
func objectArg(v any) (map[string]any, error) {
	switch a := v.(type) {
	case map[string]any:
		return a, nil
	case string:
		if strings.TrimSpace(a) == "" {
			return map[string]any{}, nil
		}
		d := json.NewDecoder(strings.NewReader(a))
		d.UseNumber()
		var out map[string]any
		if err := d.Decode(&out); err != nil {
			return nil, err
		}
		if out == nil {
			out = map[string]any{}
		}
		return out, nil
	}
	return nil, errors.New("not an object")
}

// toolNames is every tool this set serves, in registration order.
func (s *Set) toolNames() []string {
	out := make([]string, 0, len(s.tools))
	for _, t := range s.tools {
		out = append(out, t.Spec().Name)
	}
	return out
}

var spaceOrDash = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`[\s-]+`) })

// toolName is the tool a guessed topic means: "extract interface" and
// "pull-up" spell extract_interface and pull_up, and a first word alone
// ("extract") names the one tool with a page that it starts.
func toolName(topic string) string {
	name := spaceOrDash().ReplaceAllString(strings.ToLower(strings.TrimSpace(topic)), "_")
	if _, ok := toolPages[name]; ok {
		return name
	}
	var starts []string
	for t := range toolPages {
		if strings.HasPrefix(t, name+"_") {
			starts = append(starts, t)
		}
	}
	if len(starts) == 1 {
		return starts[0]
	}
	if name != "" {
		return name
	}
	return strings.TrimSpace(topic)
}

// skillPages are the language-neutral pages: SKILL.md (the core) and one file per topic.
//
//go:embed skill/*.md
var skillPages embed.FS

// coreTopics is the neutral topics in reading order; topicAliases the names an agent may ask
// them by.
var (
	coreTopics   = []string{"code", "dependencies", "tests", "workspaces", "lockfile", "daemon"}
	topicAliases = map[string]string{"deps": "dependencies", "lock": "lockfile", "workspace": "workspaces", "test": "tests"}
)

func page(name string) string {
	b, err := skillPages.ReadFile("skill/" + name + ".md")
	if err != nil {
		panic(err) // embedded: present at build time
	}
	return string(b)
}

// DefaultSkills is the language-neutral skill: the core page and the neutral topics. A daemon
// with packs serves [WithPackPages], which adds each pack's.
type DefaultSkills struct{}

// Core is SKILL.md.
func (DefaultSkills) Core() string { return page("SKILL") }

// Topic is one page.
func (DefaultSkills) Topic(name string) (string, bool) {
	if a, ok := topicAliases[name]; ok {
		name = a
	}
	if !slices.Contains(coreTopics, name) {
		return "", false
	}
	return page(name), true
}

// Topics is the page names, in reading order.
func (DefaultSkills) Topics() []string { return slices.Clone(coreTopics) }

// PackPage is a skill page a pack ships: a topic of its own, or, named as a neutral topic, a
// part appended to that page.
type PackPage struct {
	Pack, Topic, Text string
}

// WithPackPages is base with the packs' pages: one named as a topic of base is appended to it,
// the rest are topics of their own after base's, in the order given.
func WithPackPages(base Skills, pages []PackPage) Skills {
	return packSkills{base: base, pages: pages}
}

type packSkills struct {
	base  Skills
	pages []PackPage
}

func (p packSkills) Core() string { return p.base.Core() }

func (p packSkills) Topic(name string) (string, bool) {
	text, ok := p.base.Topic(name)
	if a, alias := topicAliases[name]; alias {
		name = a
	}
	for _, pg := range p.pages {
		if pg.Topic != name {
			continue
		}
		if ok {
			text = mcp.WithNewline(text) + "\n" + pg.Text
		} else {
			text, ok = pg.Text, true
		}
	}
	return text, ok
}

func (p packSkills) Topics() []string {
	out := p.base.Topics()
	for _, pg := range p.pages {
		if !slices.Contains(out, pg.Topic) {
			out = append(out, pg.Topic)
		}
	}
	return out
}

// served is a skill page without the lines that name a tool this set does not serve: a table
// row or paragraph that calls `name(…)` or starts with `name`, for a tool of the full catalog
// the set left out. A page never sends an agent to a tool it cannot call.
func (s *Set) served(text string) string {
	var gone []string
	for _, name := range s.catalog {
		if s.byName[name] == nil {
			gone = append(gone, name)
		}
	}
	if len(gone) == 0 {
		return text
	}
	lines := strings.Split(text, "\n")
	out := lines[:0]
	for _, l := range lines {
		drop := false
		for _, name := range gone {
			if strings.Contains(l, "`"+name+"(") || strings.HasPrefix(l, "`"+name+"`") || strings.Contains(l, `tool="`+name+`"`) {
				drop = true
				break
			}
		}
		if !drop {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// SkillPage is the skill as this set serves it: the core page for "", else the topic's ("" for
// a topic there is none of), without the lines naming tools the set does not serve.
func (s *Set) SkillPage(topic string) string {
	if topic == "" {
		return s.served(s.skills.Core())
	}
	text, ok := s.skills.Topic(topic)
	if !ok {
		return ""
	}
	return s.served(text)
}

// SkillTopics is the skill's topics.
func (s *Set) SkillTopics() []string { return s.skills.Topics() }
