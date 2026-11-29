package agents

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// What jk doctor needs to prove the installed hooks fire: which hook command each hooked host's
// file runs, a sample call in that host's input format, and a check of the reply.

// HookedHosts are the hosts jk installs a pre-tool hook for, with the project file that holds it.
var HookedHosts = []struct{ Host, File string }{{Claude, claudeSettings}, {Codex, codexHooks}, {Copilot, copilotHooks}}

// InstalledHook is the jk hook command host's hook file at root runs: "" when the file or its jk
// entry is absent, an error when the file does not read as JSON.
func InstalledHook(root, host, file string) (string, error) {
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	o, err := parseObject(data)
	if err != nil {
		return "", err
	}
	hooks, _ := o.vals["hooks"].(*object)
	if hooks == nil {
		return "", nil
	}
	if host == Copilot {
		pre, _ := hooks.list("preToolUse")
		for _, e := range pre {
			if eo, ok := e.(*object); ok && copilotJK(eo) {
				for _, k := range []string{"bash", "command", "powershell"} {
					if cmd, _ := eo.vals[k].(string); isJKHook(cmd) {
						return cmd, nil
					}
				}
			}
		}
		return "", nil
	}
	pre, _ := hooks.list("PreToolUse")
	for _, e := range pre {
		eo, ok := e.(*object)
		if !ok {
			continue
		}
		hs, _ := eo.list("hooks")
		for _, h := range hs {
			if ho, ok := h.(*object); ok {
				if cmd, _ := ho.vals["command"].(string); isJKHook(cmd) {
					return cmd, nil
				}
			}
		}
	}
	return "", nil
}

// ParseHook reads the options of a jk hook command (as HookCommand and hostHook write them).
func ParseHook(command string) HookOptions {
	var o HookOptions
	f := strings.Fields(command)
	for i := 0; i < len(f); i++ {
		switch {
		case f[i] == "--rename":
			o.Rename = true
		case f[i] == "--deny" && i+1 < len(f):
			i++
			o.Deny = strings.Split(f[i], ",")
		case strings.HasPrefix(f[i], "--deny="):
			o.Deny = strings.Split(strings.TrimPrefix(f[i], "--deny="), ",")
		case f[i] == "--host" && i+1 < len(f):
			i++
			o.Host = f[i]
		}
	}
	return o
}

// Probe is a sample call for one host's installed hook and what the reply must be.
type Probe struct {
	Input []byte
	// What is the sample, for a report ("mk --version is denied").
	What  string
	check func(reply []byte) error
}

// Check is nil when the hook's reply is the one the sample calls for.
func (p Probe) Check(reply []byte) error { return p.check(bytes.TrimSpace(reply)) }

// NewProbe is the sample call for a hook installed for host with options o: a command running
// the first program o denies, else a symbol-shaped search the hook nudges (on a host whose reply
// has no place for a nudge, the search must pass unremarked).
func NewProbe(host string, o HookOptions) Probe {
	shell := func(cmd string) []byte {
		if host == Copilot {
			args, _ := json.Marshal(map[string]string{"command": cmd})
			b, _ := json.Marshal(map[string]any{"toolName": "bash", "toolArgs": string(args)})
			return b
		}
		b, _ := json.Marshal(map[string]any{"hook_event_name": "PreToolUse", "tool_name": "Bash", "tool_input": map[string]string{"command": cmd}})
		return b
	}
	field := func(reply []byte, key string) string {
		var r struct {
			Out map[string]string `json:"hookSpecificOutput"`
		}
		var flat map[string]any
		if host == Copilot {
			if json.Unmarshal(reply, &flat) != nil {
				return ""
			}
			s, _ := flat[key].(string)
			return s
		}
		if json.Unmarshal(reply, &r) != nil {
			return ""
		}
		return r.Out[key]
	}
	if len(o.Deny) > 0 {
		cmd := o.Deny[0] + " --version"
		return Probe{Input: shell(cmd), What: "`" + cmd + "` is denied", check: func(reply []byte) error {
			if field(reply, "permissionDecision") != "deny" {
				return fmt.Errorf("`%s` was not denied (reply %q)", cmd, reply)
			}
			return nil
		}}
	}
	const cmd = "rg LedgerService.post"
	if host == Copilot {
		return Probe{Input: shell(cmd), What: "`" + cmd + "` passes (no program to deny; Copilot CLI takes no nudge)", check: func(reply []byte) error {
			if len(reply) != 0 {
				return fmt.Errorf("`%s` got %q", cmd, reply)
			}
			return nil
		}}
	}
	return Probe{Input: shell(cmd), What: "`" + cmd + "` is nudged toward usages", check: func(reply []byte) error {
		if !strings.Contains(field(reply, "additionalContext"), "usages") {
			return fmt.Errorf("`%s` was not nudged (reply %q)", cmd, reply)
		}
		return nil
	}}
}
