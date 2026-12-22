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
	// Deny is the programs that get a reminder of jk (another build tool's).
	Deny []string
	// Host is the agent whose hook input and reply format the call uses: "" for Claude Code's
	// (which Codex shares), or Copilot.
	Host string
}

// assignment is a shell word that sets a variable before the program (NAME=value).
var assignment = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`) })

// Decide is a hook's reply to one tool call (the host's JSON on stdin): a reminder that the
// project builds with jk, in the host's format, for a shell command that runs a program o.Deny names (in any
// stage of any of its pipelines), or "" to let the call through unremarked. Input that is not a
// shell call is let through.
func Decide(input []byte, o HookOptions) string {
	command, ok := readCommand(input, o.Host)
	if !ok {
		return ""
	}
	if prog := denied(parseShell(command), o.Deny); prog != "" {
		return remind(prog, o.Host)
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

// copilotCommand reads Copilot CLI's postToolUse input: toolName and toolArgs (an object, or that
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

// remind is the hook's one-line note on prog, which runs all the same: context for the agent, with
// no permission decision, so the host's own rules on the command stand. Claude Code and Codex
// put it beside the command's result, and so does Copilot CLI, whose hook runs after the command
// (its preToolUse takes no context).
func remind(prog, host string) string {
	note := "This project builds with jk. `" + prog + "` is fine where the task needs it, such as moving the build to jk or comparing the two. " +
		"Otherwise use MCP `build` (`build(kind=build)` builds) or `jk test -a`; " +
		"`deps` or `jk add <package>` / `jk remove <package>` edit dependencies. `skill` has the rest."
	v := obj("additionalContext", note)
	if host != Copilot {
		v = obj("hookSpecificOutput", obj("hookEventName", "PreToolUse", "additionalContext", note))
	}
	var b bytes.Buffer
	writeValue(&b, v, nil, false)
	return b.String()
}
