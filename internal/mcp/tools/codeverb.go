package tools

import (
	"context"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/mcp"
)

// codeVerbs are the questions and changes the code tool faces, in its card's order: each verb
// is the tool of that name, which answers it.
var codeVerbs = []string{"usages", "find", "read", "rename", "signature"}

// codeArgs are the arguments the code tool passes on: the union of what its verbs take that an
// agent needs (the faced tools take more; their own cards list them).
var codeArgs = []string{"address", "name", "to", "params", "also", "dir"}

// codeDescription describes; it does not prescribe. What each verb guarantees is in its answer.
const codeDescription = "Code graph questions and refactorings, by verb. usages: every use of address at file:line, and whether that is all. " +
	"find: declarations whose name matches (a glob). read: address's source. rename: address to `to`, every use edited, compiled. " +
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
			"each an old one's name or position (1 is the first), \"...\" the rest, or a declaration + \" <- arg\"")))
	}
	props = append(props, mcp.P("dir", mcp.String()))
	spec := mcp.Spec{Name: "code", Description: codeDescription, Input: mcp.ObjectOf(props, "verb"), OnRequest: true}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		verb := strings.ToLower(strings.TrimSpace(c.Str("verb")))
		if !slices.Contains(verbs, verb) {
			return mcp.Result{}, mcp.InvalidParams("verb is one of %s", strings.Join(verbs, ", "))
		}
		if unknown := c.Unknown(append([]string{"verb"}, codeArgs...)...); len(unknown) > 0 {
			return mcp.Result{}, mcp.InvalidParams("code does not take %s", strings.Join(unknown, ", "))
		}
		args := map[string]any{}
		for k, v := range c.Args {
			if k != "verb" {
				args[k] = v
			}
		}
		return c.Delegate(ctx, verb, args)
	}}
}
