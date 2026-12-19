package agents

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// HookOptions is what jk agent-hook was installed with.
type HookOptions struct {
	// Deny is the programs to turn back to jk (another build tool's).
	Deny []string
	// Host is the agent whose hook input and reply format the call uses: "" for Claude Code's
	// (which Codex shares), or Copilot.
	Host string
}

// assignment is a shell word that sets a variable before the program (NAME=value).
var assignment = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`) })

// Decide is a pre-tool hook's reply to one tool call (the host's pre-tool JSON on stdin): a
// denial, in the host's format, for a shell command that runs a program o.Deny names (in any
// stage of any of its pipelines), or "" to let the call through unremarked. Input that is not a
// shell call is let through.
func Decide(input []byte, o HookOptions) string {
	command, ok := readCommand(input, o.Host)
	if !ok {
		return ""
	}
	if prog := denied(parseShell(command), o.Deny); prog != "" {
		return deny(prog, o.Host)
	}
	return ""
}

// readCommand reads a host's pre-tool input: the shell command it runs (false: not a shell call).
func readCommand(input []byte, host string) (string, bool) {
	if host == Copilot {
		return copilotCommand(input)
	}
	var in struct {
		Tool  string `json:"tool_name"`
		Input struct {
			Command string `json:"command"`
		} `json:"tool_input"`
	}
	if json.Unmarshal(input, &in) != nil || in.Tool != "Bash" {
		return "", false
	}
	return in.Input.Command, true
}

// copilotCommand reads Copilot CLI's preToolUse input: toolName and toolArgs (an object, or that
// object as a JSON string), or the snake_case form it also sends.
func copilotCommand(input []byte) (string, bool) {
	var in struct {
		Tool      string          `json:"toolName"`
		ToolSnake string          `json:"tool_name"`
		Args      json.RawMessage `json:"toolArgs"`
		ArgsSnake json.RawMessage `json:"tool_input"`
	}
	if json.Unmarshal(input, &in) != nil {
		return "", false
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
	}
	_ = json.Unmarshal(raw, &args)
	switch strings.ToLower(tool) {
	case "bash", "powershell":
		return args.Command, true
	}
	return "", false
}

// denied is the first program of the command that deny names ("" when none).
func denied(p []pipeline, deny []string) string {
	for _, pl := range p {
		for _, st := range pl {
			if prog, _ := st.program(); slices.Contains(deny, prog) {
				return prog
			}
		}
	}
	return ""
}

// deny is the hook's one-line denial of prog: Copilot CLI's form, or Claude Code's (and Codex's),
// hookEventName first.
func deny(prog, host string) string {
	reason := "This project builds with jk, not `" + prog + "`. Call MCP `build` (`build(kind=build)` builds), else `jk test -a`; " +
		"`deps` or `jk add <package>` / `jk remove <package>` edit dependencies. `skill` has the rest."
	v := obj("permissionDecision", "deny", "permissionDecisionReason", reason)
	if host != Copilot {
		v = obj("hookSpecificOutput", obj("hookEventName", "PreToolUse", "permissionDecision", "deny", "permissionDecisionReason", reason))
	}
	var b bytes.Buffer
	writeValue(&b, v, nil, false)
	return b.String()
}
