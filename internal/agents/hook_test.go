package agents

import (
	"encoding/json"
	"strings"
	"testing"
)

// bashCall is Claude Code's pre-tool input for a shell command.
func bashCall(cmd string) []byte {
	b, _ := json.Marshal(map[string]any{"session_id": "s1", "cwd": "/w", "hook_event_name": "PreToolUse", "tool_name": "Bash",
		"tool_input": map[string]string{"command": cmd}})
	return b
}

// grepCall is Claude Code's pre-tool input for its Grep tool.
func grepCall(pattern string) []byte {
	b, _ := json.Marshal(map[string]any{"session_id": "s1", "cwd": "/w", "hook_event_name": "PreToolUse", "tool_name": "Grep",
		"tool_input": map[string]any{"pattern": pattern}})
	return b
}

// copilotCall is Copilot CLI's preToolUse input for tool with args.
func copilotCall(tool string, args map[string]string) []byte {
	b, _ := json.Marshal(map[string]any{"toolName": tool, "toolArgs": args})
	return b
}

// A shell command that runs another build tool, in any stage of any pipeline, gets a reminder in the
// host's format and no permission decision.
func TestHookReminds(t *testing.T) {
	o := HookOptions{Deny: []string{"mk", "mkw"}}
	cp := HookOptions{Deny: o.Deny, Host: Copilot}
	for _, tc := range []struct {
		name string
		in   []byte
		o    HookOptions
		want string // the reply's prefix
	}{
		{"first program", bashCall("mk test"), o, `{"hookSpecificOutput":{"hookEventName":"PreToolUse","additionalContext":"This project builds with jk`},
		{"after &&", bashCall("cd x && mk -q build"), o, `{"hookSpecificOutput":{"hookEventName":"PreToolUse","additionalContext":"This project builds with jk`},
		{"after an assignment, by path", bashCall("FOO=1 ./mkw build"), o, `{"hookSpecificOutput":`},
		{"absolute path", bashCall("/usr/bin/mk"), o, `{"hookSpecificOutput":`},
		{"after ;", bashCall("true; mk"), o, `{"hookSpecificOutput":`},
		{"after an edit", bashCall("sed -i s/a/b/ x; mk build"), o, `{"hookSpecificOutput":`},
		{"in a subshell", bashCall("(cd x && mk)"), o, `{"hookSpecificOutput":`},
		{"a Windows path", bashCall(`C:\tools\mk.exe build`), o, `{"hookSpecificOutput":`},
		{"in a pipe after a grep", bashCall("grep -rn postEntry . | mk"), o, `{"hookSpecificOutput":`},
		{"after xargs", bashCall("ls | xargs -n 1 mk"), o, `{"hookSpecificOutput":`},
		{"copilot bash", copilotCall("bash", map[string]string{"command": "mk x"}), cp, `{"additionalContext":"This project builds with jk`},
		{"copilot powershell", copilotCall("powershell", map[string]string{"command": "mkw build"}), cp, `{"additionalContext":"This project builds with jk`},
		{"copilot args as a string", []byte(`{"toolName":"bash","toolArgs":"{\"command\":\"mk x\"}"}`), cp, `{"additionalContext":"This project builds with jk`},
		{"copilot snake case", []byte(`{"tool_name":"bash","tool_input":{"command":"mk x"}}`), cp, `{"additionalContext":"This project builds with jk`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := Decide(tc.in, tc.o)
			if !strings.HasPrefix(r, tc.want) || !strings.Contains(r, "This project builds with jk") || strings.Contains(r, "\n") || strings.Contains(r, "permissionDecision") {
				t.Errorf("%s: %s, want a one-line reminder starting %s", tc.in, r, tc.want)
			}
		})
	}
}

// Everything else passes unremarked: commands that run no denied program, a here-document's
// lines, other tools, input that is no tool call, and every search, whatever its pattern (the
// hook adds no context to a search for a code-shaped name the workspace declares, on any host).
func TestHookSilent(t *testing.T) {
	o := HookOptions{Deny: []string{"mk", "mkw"}}
	cp := HookOptions{Deny: o.Deny, Host: Copilot}
	for _, tc := range []struct {
		name string
		in   []byte
		o    HookOptions
	}{
		{"jk", bashCall("jk test"), o},
		{"ls", bashCall("ls -la"), o},
		{"a denied name as an argument", bashCall("echo mk"), o},
		{"a here-document's lines are data", bashCall("cat <<'E'\nmk build\nE"), o},
		{"a redirection's file", bashCall("echo x > mk"), o},
		{"grep for a declared name", bashCall("grep -rn deleteStoredLogs ."), o},
		{"grep for a qualified name", bashCall("grep -rn 'Ledger.post' src"), o},
		{"rg alternation", bashCall(`rg "LogFind|LogAppend"`), o},
		{"git grep", bashCall(`git grep -n "\bLedgerService\("`), o},
		{"grep in a substitution", bashCall("cat $(grep -rl postEntry .)"), o},
		{"Grep tool", grepCall("Ledger.post"), o},
		{"Grep tool alternation", grepCall("LogFind|LogAppend|LogDelete|StepFinished"), o},
		{"copilot bash grep", copilotCall("bash", map[string]string{"command": "grep -rn postEntry ."}), cp},
		{"copilot grep", copilotCall("grep", map[string]string{"pattern": "Ledger.post"}), cp},
		{"copilot rg", copilotCall("rg", map[string]string{"pattern": "Ledger.post"}), cp},
		{"copilot read", copilotCall("view", map[string]string{"path": "mk"}), cp},
		{"Read", []byte(`{"tool_name":"Read","tool_input":{"file_path":"mk"}}`), o},
		{"Edit", []byte(`{"tool_name":"Edit","tool_input":{"file_path":"x","old_string":"a","new_string":"mk"}}`), o},
		{"empty", nil, o},
		{"not json", []byte("not json"), o},
		{"no deny list", bashCall("mk build"), HookOptions{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if r := Decide(tc.in, tc.o); r != "" {
				t.Errorf("%s: %s, want silence", tc.in, r)
			}
		})
	}
}
