package agents

import (
	"bytes"
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// HookOptions is what jk agent-hook was installed with.
type HookOptions struct {
	// Deny is the programs to turn back to jk (another build tool's).
	Deny []string
	// Rename: the nudge may name rename.
	Rename bool
	// Host is the agent whose hook input and reply format the call uses: "" for Claude Code's
	// (which Codex shares), or Copilot.
	Host string
}

// searchers are the programs whose first pattern word the hook reads.
var searchers = []string{"grep", "egrep", "fgrep", "rg", "ag", "ack"}

var (
	segments   = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`&&|\|\||[;&|\n]`) })
	assignment = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`) })
	symbolLike = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*(\.[A-Za-z_$][A-Za-z0-9_$]*)*$`)
	})
	codeShaped = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`[a-z0-9][A-Z]|^[A-Z][a-z]|\.`) })
)

// verdict is what the hook says about one call: a program to turn back, or a symbol to nudge
// toward the code graph (both empty: let it through).
type verdict struct{ deny, symbol string }

// call is one tool call, in the neutral form every host's input is read into.
type call struct {
	shell   bool // a shell command
	command string
	pattern string // a search tool's pattern
}

// Decide is a pre-tool hook's reply to one tool call (the host's pre-tool JSON on stdin): a
// denial for a shell command that runs a program o.Deny names, a nudge toward the code graph for
// a search whose pattern is a symbol, or "" to let the call through unremarked. Input that is
// not a tool call is let through, and so is every read and edit. The reply is in the host's
// format; a host whose pre-tool reply has no place for context (Copilot CLI) gets denials only.
func Decide(input []byte, o HookOptions) string {
	c, ok := readCall(input, o.Host)
	if !ok {
		return ""
	}
	var v verdict
	if c.shell {
		v = bash(c.command, o)
	} else {
		v = verdict{symbol: symbol(c.pattern)}
	}
	switch {
	case v.deny != "":
		return deny(v.deny, o.Host)
	case v.symbol != "":
		return nudge(v.symbol, o)
	}
	return ""
}

// readCall reads a host's pre-tool input.
func readCall(input []byte, host string) (call, bool) {
	if host == Copilot {
		return copilotCall(input)
	}
	var in struct {
		Tool  string `json:"tool_name"`
		Input struct {
			Command string `json:"command"`
			Pattern string `json:"pattern"`
		} `json:"tool_input"`
	}
	if json.Unmarshal(input, &in) != nil {
		return call{}, false
	}
	switch in.Tool {
	case "Bash":
		return call{shell: true, command: in.Input.Command}, true
	case "Grep":
		return call{pattern: in.Input.Pattern}, true
	}
	return call{}, false
}

// copilotCall reads Copilot CLI's preToolUse input: toolName and toolArgs (an object, or that
// object as a JSON string), or the snake_case form it also sends.
func copilotCall(input []byte) (call, bool) {
	var in struct {
		Tool      string          `json:"toolName"`
		ToolSnake string          `json:"tool_name"`
		Args      json.RawMessage `json:"toolArgs"`
		ArgsSnake json.RawMessage `json:"tool_input"`
	}
	if json.Unmarshal(input, &in) != nil {
		return call{}, false
	}
	tool, raw := in.Tool, in.Args
	if tool == "" {
		tool = in.ToolSnake
	}
	if len(raw) == 0 {
		raw = in.ArgsSnake
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		raw = []byte(s)
	}
	var args struct {
		Command string `json:"command"`
		Pattern string `json:"pattern"`
	}
	_ = json.Unmarshal(raw, &args)
	switch strings.ToLower(tool) {
	case "bash", "powershell":
		return call{shell: true, command: args.Command}, true
	case "grep", "rg":
		return call{pattern: args.Pattern}, true
	}
	return call{}, false
}

func bash(command string, o HookOptions) verdict {
	for _, seg := range segments().Split(command, -1) {
		words := strings.Fields(seg)
		for len(words) > 0 && assignment().MatchString(words[0]) {
			words = words[1:]
		}
		if len(words) == 0 {
			continue
		}
		prog := path.Base(strings.ReplaceAll(words[0], `\`, "/"))
		if slices.Contains(o.Deny, prog) {
			return verdict{deny: prog}
		}
		search := slices.Contains(searchers, prog)
		if prog == "git" && slices.Contains(words[1:], "grep") {
			search = true
		}
		if !search {
			continue
		}
		for _, w := range words[1:] {
			if strings.HasPrefix(w, "-") || w == "grep" {
				continue
			}
			if sym := symbol(unquote(w)); sym != "" {
				return verdict{symbol: sym}
			}
			break
		}
	}
	return verdict{}
}

func unquote(w string) string {
	if len(w) >= 2 && (w[0] == '\'' || w[0] == '"') && w[len(w)-1] == w[0] {
		return w[1 : len(w)-1]
	}
	return w
}

// symbol is the code symbol a search pattern is ("" when it is text): a camel-cased, Pascal-cased
// or qualified name, with a word boundary or a call's paren stripped.
func symbol(pattern string) string {
	s := strings.ReplaceAll(pattern, `\b`, "")
	s = strings.TrimSuffix(strings.TrimSuffix(s, `\(`), "(")
	s = strings.TrimSpace(s)
	if !symbolLike().MatchString(s) || !codeShaped().MatchString(s) {
		return ""
	}
	return s
}

func deny(prog, host string) string {
	reason := "This project builds with jk, not `" + prog + "`. Call MCP `build` (`build(kind=build)` builds), else `jk test -a`; " +
		"`deps` or `jk add <package>` / `jk remove <package>` edit dependencies. `skill` has the rest."
	if host == Copilot {
		var b bytes.Buffer
		writeValue(&b, obj("permissionDecision", "deny", "permissionDecisionReason", reason))
		return b.String()
	}
	return reply(map[string]string{"permissionDecision": "deny", "permissionDecisionReason": reason})
}

func nudge(sym string, o HookOptions) string {
	if sym == "" || o.Host == Copilot {
		return ""
	}
	text := "`" + sym + "` looks like a symbol. The code graph answers symbol questions in one call and says whether the answer is complete, " +
		"so use it instead of grepping and reading each match: MCP `usages` (who calls it; transitive=true for everything that reaches it)"
	if o.Rename {
		text += " and `rename` (every edit in one call)"
	}
	text += "; in a shell `jk code usages " + sym + "`. Grep is still right for text that is not a symbol."
	return reply(map[string]string{"additionalContext": text})
}

// reply is the hook's one-line answer in Claude Code's (and Codex's) format, hookEventName first.
func reply(fields map[string]string) string {
	o := obj("hookEventName", "PreToolUse")
	for _, k := range []string{"permissionDecision", "permissionDecisionReason", "additionalContext"} {
		if v, ok := fields[k]; ok {
			o.set(k, v)
		}
	}
	var b bytes.Buffer
	writeValue(&b, obj("hookSpecificOutput", o))
	return b.String()
}
