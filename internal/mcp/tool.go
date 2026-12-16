package mcp

import "context"

// Tool is one MCP tool. Spec is the only place its wire name is written;
// tools/list and tools/call both read it, so the two cannot drift.
type Tool interface {
	Spec() Spec
	// Call runs the tool. An *Error with CodeInvalidParams becomes a result
	// flagged isError (the model corrects the call); any other *Error is a
	// protocol error; any other error is a result flagged isError carrying its
	// text.
	Call(ctx context.Context, c *Call) (Result, error)
}

// Spec is what tools/list publishes for one tool.
type Spec struct {
	// Name is the wire name; the server name scopes it, so no prefix.
	Name string
	// Description is the prose the model reads, on every turn.
	Description string
	// Input is the arguments' schema.
	Input Schema
	// ReadOnly is the one hint hosts act on: a read-only tool needs no
	// permission prompt.
	ReadOnly bool
	// Paths are the arguments besides dir that name a file or directory,
	// relative to the call's dir when not absolute: the server holds them to
	// [Options.Confine] before the tool runs. Not on the card.
	Paths []string
	// Quiet are arguments the tool reads that its card leaves out to stay short (a skill page
	// names them): taken and checked like Input's, named when a call is refused, not on the card.
	// A call with an argument in neither is refused before the tool runs.
	Quiet []Prop
	// Forward is the argument naming another tool whose arguments go in args (call, skill): an
	// argument refused here that the named tool takes is said to belong inside args.
	Forward string
	// Hints say what an argument the tool does not take means, for one agents are known to
	// send: its refusal says the hint in place of the nearest name. Not on the card.
	Hints map[string]string
	// Values says what a value an argument does not take means, for one agents are known to send
	// (a verb the tool has under another name): the refusal says it, with the call to make, built
	// from the call's arguments, in place of the values the argument takes; "" for none. Not on
	// the card.
	Values func(arg string, args map[string]any) string
	// OnRequest lists the tool only to a client that names it (ToolsHeader, `jk mcp --tools`):
	// it faces tools the catalog lists already, so no default or extended list carries it.
	OnRequest bool
}

// Card is the tools/list row; a pinned session's card has no dir.
func (s Spec) Card(pinned bool) Object {
	input := s.Input
	if pinned {
		if _, ok := input.Prop("dir"); ok {
			input = input.Without("dir")
		}
	}
	o := Obj("name", s.Name, "description", s.Description, "inputSchema", input)
	if s.ReadOnly {
		o = o.With("annotations", Obj("readOnlyHint", true))
	}
	return o
}

// Result is a tools/call result: text content, optionally structured content
// beside it, and the isError flag.
//
// The loop tools answer text alone: hosts that see structuredContent show the
// model that instead of the text, which would hide the verdict.
type Result struct {
	Text       string
	Structured any
	IsError    bool
}

// Text is a text-only result.
func Text(s string) Result { return Result{Text: s} }

// ErrorText is a text-only result flagged isError.
func ErrorText(s string) Result { return Result{Text: s, IsError: true} }

// MarshalJSON writes content, structuredContent, isError.
func (r Result) MarshalJSON() ([]byte, error) {
	o := Obj("content", []Object{Obj("type", "text", "text", r.Text)})
	if r.Structured != nil {
		o = o.With("structuredContent", r.Structured)
	}
	if r.IsError {
		o = o.With("isError", true)
	}
	return o.MarshalJSON()
}

// Envelope is the structured answer of an extended tool: schema, type,
// truncated, next (a cursor or null), an optional hint, then its fields.
func Envelope(typ string, fields Object, truncated bool, next any, hint string) Object {
	o := Obj("schema", 1, "type", typ, "truncated", truncated, "next", next)
	if hint != "" {
		o = o.With("hint", hint)
	}
	for _, m := range fields {
		if _, taken := o.Get(m.Key); !taken {
			o = append(o, m)
		}
	}
	return o
}

// Structured is a result of an envelope with a one-line summary; an envelope
// with an error field is flagged isError, so a failed action never reads as
// success to a generic client.
func Structured(envelope Object, summary string) Result {
	r := Result{Text: summary, Structured: envelope}
	if v, ok := envelope.Get("error"); ok && v != nil && v != "" {
		r.IsError = true
	}
	return r
}

// Resource is one resources/list row.
type Resource struct {
	URI         string
	Description string
	MimeType    string
}

// ResourceContents is one resources/read answer.
type ResourceContents struct {
	URI      string
	MimeType string
	Text     string
}

// Prompt is one prompts/list row and its text.
type Prompt struct {
	Name        string
	Description string
	Text        string
}

// Catalog is what a Server serves: the tools, which of them the default
// tools/list answers, the instructions, the resources and the prompts.
type Catalog interface {
	// Tools is every tool, in registration order.
	Tools() []Tool
	// Default is the names the default tools/list answers a session pinned to
	// project (or an unpinned one, project ""), in reading order; empty means
	// every tool.
	Default(project string) []string
	// Instructions is the playbook initialize answers for a session pinned to
	// project, or for an unpinned one when project is "": a pinned session's
	// mentions no dir.
	Instructions(project string) string
	// Resources is resources/list.
	Resources() []Resource
	// ReadResource is resources/read; c carries the reader's session (and so
	// its bound dir) and no arguments.
	ReadResource(ctx context.Context, c *Call, uri string) (ResourceContents, error)
	// Prompts is prompts/list and prompts/get.
	Prompts() []Prompt
}
