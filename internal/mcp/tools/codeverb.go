package tools

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/mcp"
)

// codeVerbs are the questions and changes the code tool faces, in its card's order: each verb
// is the tool of that name, which answers it.
var codeVerbs = []string{"usages", "find", "read", "rename", "signature"}

// codeArgs are the arguments the code tool passes on, in its card's order: the union of what its
// verbs take that an agent needs (the faced tools take more; their own cards list them). Each verb
// takes those of them its tool declares (verbArgs); the server holds a call to the card first.
var codeArgs = []string{"address", "name", "to", "also", "params", "dir", "token_budget"}

// codeDescription describes; it does not prescribe. What each verb guarantees is in its answer.
const codeDescription = "Code graph questions and refactorings, by verb. usages: every use of address at file:line, and whether that is all. " +
	"find: declarations whose name matches (a glob). read: address's source. rename: address to `to` (file:path to a path moves it), every use edited, compiled. " +
	"signature: address's parameters set to params at every call, compiled."

// codeTool is one card over the graph tools (usages, find, read, rename, signature): for a
// client that lists few tools (`jk mcp --tools build,code`). It is listed only when a client
// names it: the default and extended lists carry the tools it faces.
func (s *Set) codeTool() mcp.Tool {
	verbs := slices.DeleteFunc(slices.Clone(codeVerbs), func(v string) bool { return !s.serves(v) })
	props := []mcp.Prop{
		mcp.P("verb", mcp.OneOf(verbs...)),
		mcp.P("address", mcp.String("Type.member, Type, file:<path>, env:NAME, route:GET /x")),
		mcp.P("name", mcp.String()),
	}
	if slices.Contains(verbs, "rename") {
		props = append(props,
			mcp.P("to", mcp.String()),
			mcp.P("also", mcp.String("ids of uses rename listed unedited (c1,c3), or all")))
	}
	if slices.Contains(verbs, "signature") {
		props = append(props, mcp.P("params", mcp.Strings(
			"each an old one's name or position (1 is the first), \"...\" the rest, or a declaration + \" <- arg\"; a rest ...xs redeclared \"xs: T[]\" takes them as one list")))
	}
	props = append(props, mcp.P("dir", mcp.String()))
	// token_budget is quiet: the call a cut answer names passes it (callform.Code.UsagesBudget).
	spec := mcp.Spec{Name: "code", Description: codeDescription, Input: mcp.ObjectOf(props, "verb"), OnRequest: true,
		Quiet: []mcp.Prop{mcp.P("token_budget", mcp.Integer())}}
	if slices.Contains(verbs, "rename") {
		spec.Values = func(arg string, args map[string]any) string {
			if arg != "verb" {
				return ""
			}
			v, _ := args["verb"].(string)
			return moveHint(v, args, callform.Code)
		}
	}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		// The server has held the call to this card (verb one of verbs, every argument one of
		// codeArgs); what is left is the verb's own: an argument the faced tool does not take.
		verb := c.Str("verb")
		takes := s.verbArgs(verb)
		var wrong []string
		for k := range c.Args {
			if k != "verb" && !slices.Contains(takes, k) {
				wrong = append(wrong, k)
			}
		}
		if len(wrong) > 0 {
			slices.Sort(wrong)
			return mcp.ErrorText(fmt.Sprintf("code: %s: not an argument of verb %s; code with verb %s takes %s.\n",
				strings.Join(wrong, ", "), verb, verb, strings.Join(takes, ", "))), nil
		}
		args := map[string]any{}
		for k, v := range c.Args {
			if k != "verb" {
				args[k] = v
			}
		}
		if callform.Of(ctx) == callform.MCP {
			// The verb's answer names its follow-up calls as this client makes them: through code.
			ctx = callform.With(ctx, callform.Code)
		}
		return c.Delegate(ctx, verb, args)
	}}
}

// verbArgs is the code tool's arguments that verb's tool declares, in the code card's order.
func (s *Set) verbArgs(verb string) []string {
	faced := s.Tool(verb)
	if faced == nil {
		return nil
	}
	declared := faced.Spec().Input.Properties
	var out []string
	for _, a := range codeArgs {
		if slices.ContainsFunc(declared, func(p mcp.Prop) bool { return p.Name == a }) {
			out = append(out, a)
		}
	}
	return out
}

// moveHint answers a request to move a file by a verb jk does not have (callform.MovesFile):
// the rename that moves it and fixes its imports, in form, built from the request's address and
// to; "" for another verb.
func moveHint(verb string, args map[string]any, form callform.Form) string {
	if !callform.MovesFile(verb) {
		return ""
	}
	address, _ := args["address"].(string)
	to, _ := args["to"].(string)
	return fmt.Sprintf("no verb %s; a file moves, its imports fixed, by rename: %s", strings.TrimSpace(verb), form.MoveFile(address, to))
}
