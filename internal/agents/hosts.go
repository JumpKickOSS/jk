package agents

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
)

// The hosts beyond the first six: where each keeps its MCP servers, its always-on rules and its
// pre-tool hook, in the project and under the user's home. Paths and formats follow each host's
// documentation as Gortex's adapters record it (internal/agents/<host>/adapter.go there).

// More agents jk wires.
const (
	Copilot  = "copilot" // GitHub Copilot CLI
	Windsurf = "windsurf"
	Zed      = "zed"
	Cline    = "cline"
	Kilo     = "kilo" // Kilo Code
	Continue = "continue"
	Kiro     = "kiro"
)

// Project files of those hosts.
const (
	codexConfig    = ".codex/config.toml"
	codexHooks     = ".codex/hooks.json"
	copilotHooks   = ".github/hooks/jk.json"
	windsurfRulesF = ".windsurf/rules/jk.md"
	zedSettings    = ".zed/settings.json"
	clineRulesF    = ".clinerules/jk.md"
	kiloMCP        = ".kilocode/mcp.json"
	kiloRulesF     = ".kilocode/rules/jk.md"
	continueMCP    = ".continue/mcpServers/jk.json"
	continueRulesF = ".continue/rules/jk.md"
	kiroMCP        = ".kiro/settings/mcp.json"
	kiroSteeringF  = ".kiro/steering/jk.md"
)

// Notes a project setup adds for those hosts.
const (
	CodexTrustNote = "Codex reads .codex/ once trusted; review a new hook in /hooks"
	GlobalNote     = "%s keeps MCP servers in your home: jk agents -g registers jk"
	ClaudeUserNote = "Claude Code, every project: claude mcp add --scope user jk -- jk mcp"
)

// homeDirs are, per host, the directories under the user's home whose presence says the host is
// installed (any one of them), slash-separated.
var homeDirs = map[string][]string{
	Codex:    {".codex"},
	Copilot:  {".copilot"},
	Windsurf: {".codeium"},
	Zed:      {zedHomeDir()},
	Cline:    editorStorage("saoudrizwan.claude-dev"),
	Kilo:     editorStorage("kilocode.kilo"),
	Continue: {".continue"},
	Kiro:     {".kiro"},
}

// PresentAt is the hosts whose configuration directory exists under home.
func PresentAt(home string) []string {
	if home == "" {
		return nil
	}
	var out []string
	for _, h := range Hosts {
		for _, d := range homeDirs[h] {
			if exists(home, d) {
				out = append(out, h)
				break
			}
		}
	}
	return out
}

func zedHomeDir() string {
	switch runtime.GOOS {
	case "darwin":
		return "Library/Application Support/Zed"
	case "windows":
		return "AppData/Roaming/Zed"
	}
	return ".config/zed"
}

// editorStorage is an editor extension's settings directories under the home: VS Code's and
// Cursor's global storage on each system.
func editorStorage(ext string) []string {
	var out []string
	for _, base := range []string{"Library/Application Support", ".config", "AppData/Roaming"} {
		for _, editor := range []string{"Code", "Cursor"} {
			out = append(out, base+"/"+editor+"/User/globalStorage/"+ext+"/settings")
		}
	}
	return out
}

// hostMarked reports whether the project already has files of one of the newer hosts.
func hostMarked(root, h string) bool {
	switch h {
	case Codex:
		return exists(root, ".codex")
	case Windsurf:
		return exists(root, ".windsurf") || exists(root, ".windsurfrules")
	case Zed:
		return exists(root, ".zed")
	case Cline:
		return exists(root, ".clinerules")
	case Kilo:
		return exists(root, ".kilocode")
	case Continue:
		return exists(root, ".continue")
	case Kiro:
		return exists(root, ".kiro")
	}
	return false
}

// installHost wires one of the newer hosts in the project.
func installHost(r *Result, root, h string, o Options) {
	text := func(front string) string { return front + hostRules(o.Caps, Deny(o.Packs)) }
	switch h {
	case Codex:
		r.step(codexConfig, func() (Change, error) { return mergeTOMLServer(r.w, root, codexConfig, false) })
		hook := HookCommand(o.Packs)
		r.step(codexHooks, func() (Change, error) {
			return mergeJSON(r.w, root, codexHooks, func(j *object) error { return putHook(j, "Bash", hook) }, dropHooks)
		})
		r.Notes = append(r.Notes, CodexTrustNote)
	case Copilot:
		hook := hostHook(Copilot, o.Packs)
		r.step(copilotHooks, func() (Change, error) {
			return mergeJSON(r.w, root, copilotHooks, func(j *object) error { return copilotWire(j, hook) }, copilotStrip)
		})
		r.Notes = append(r.Notes, fmt.Sprintf(GlobalNote, "Copilot CLI"))
	case Windsurf:
		r.step(windsurfRulesF, func() (Change, error) {
			return owned(r.w, root, windsurfRulesF, text("---\ntrigger: always_on\n---\n"))
		})
		r.Notes = append(r.Notes, fmt.Sprintf(GlobalNote, "Windsurf"))
	case Zed:
		r.step(zedSettings, func() (Change, error) {
			return mergeJSON(r.w, root, zedSettings, zedWire, dropServer("context_servers"))
		})
	case Cline:
		r.step(clineRulesF, func() (Change, error) { return owned(r.w, root, clineRulesF, text("")) })
		r.Notes = append(r.Notes, fmt.Sprintf(GlobalNote, "Cline"))
	case Kilo:
		r.step(kiloMCP, func() (Change, error) {
			return mergeJSON(r.w, root, kiloMCP, mcpServers(stdioServer()), dropServer("mcpServers"))
		})
		r.step(kiloRulesF, func() (Change, error) { return owned(r.w, root, kiloRulesF, text("")) })
	case Continue:
		r.step(continueMCP, func() (Change, error) {
			return mergeJSON(r.w, root, continueMCP, mcpServers(stdioServer()), dropServer("mcpServers"))
		})
		r.step(continueRulesF, func() (Change, error) {
			return owned(r.w, root, continueRulesF, text("---\nname: JumpKick\nalwaysApply: true\n---\n"))
		})
	case Kiro:
		r.step(kiroMCP, func() (Change, error) { return mergeJSON(r.w, root, kiroMCP, kiroWire, dropServer("mcpServers")) })
		r.step(kiroSteeringF, func() (Change, error) { return owned(r.w, root, kiroSteeringF, text("---\ninclusion: always\n---\n")) })
	}
}

// removeHosts takes the newer hosts' entries back out of the project.
func removeHosts(r *Result, root string, caps Caps, packs []Pack) {
	r.step(codexConfig, func() (Change, error) { return mergeTOMLServer(r.w, root, codexConfig, true) })
	r.step(codexHooks, func() (Change, error) { return unmergeJSON(r.w, root, codexHooks, dropHooks, dropHooks) })
	r.step(copilotHooks, func() (Change, error) { return unmergeJSON(r.w, root, copilotHooks, copilotUnwire, copilotStrip) })
	r.step(zedSettings, func() (Change, error) {
		drop := dropServer("context_servers")
		return unmergeJSON(r.w, root, zedSettings, drop, drop)
	})
	for _, f := range []string{kiloMCP, continueMCP, kiroMCP} {
		r.step(f, func() (Change, error) {
			drop := dropServer("mcpServers")
			return unmergeJSON(r.w, root, f, drop, drop)
		})
	}
	deny := Deny(packs)
	for _, f := range []struct{ file, front string }{
		{windsurfRulesF, "---\ntrigger: always_on\n---\n"}, {clineRulesF, ""}, {kiloRulesF, ""},
		{continueRulesF, "---\nname: JumpKick\nalwaysApply: true\n---\n"}, {kiroSteeringF, "---\ninclusion: always\n---\n"},
	} {
		r.step(f.file, func() (Change, error) { return dropOwned(root, f.file, f.front+hostRules(caps, deny)) })
	}
}

// hostOfFile is the host a project or home file belongs to.
var hostOfFile = map[string]string{
	codexConfig: Codex, codexHooks: Codex, copilotHooks: Copilot, windsurfRulesF: Windsurf, zedSettings: Zed,
	clineRulesF: Cline, kiloMCP: Kilo, kiloRulesF: Kilo, continueMCP: Continue, continueRulesF: Continue,
	kiroMCP: Kiro, kiroSteeringF: Kiro,
}

// hostHook is the hook command for a host whose hook input and reply are not Claude Code's.
func hostHook(host string, packs []Pack) string {
	return HookPrefix + " --host " + host + strings.TrimPrefix(HookCommand(packs), HookPrefix)
}

func jsonInt(n int) json.Number { return json.Number(fmt.Sprint(n)) }

// hostRules is the always-on rule the newer hosts read beside AGENTS.md (after the host's own
// front matter): the build verb, the programs not to run, and the code graph's one-call answers.
func hostRules(caps Caps, deny []string) string {
	var b strings.Builder
	b.WriteString("This project builds with JumpKick (`jk`), whose tools are on the `jk` MCP server. Test and build with\n")
	b.WriteString("`build()` (in a shell `jk test -a`)")
	if len(deny) > 0 {
		b.WriteString(", never with `" + strings.Join(deny, "`, `") + "`")
	}
	b.WriteString(".\n\n")
	b.WriteString("- Who calls `T.m`: `usages` once. Its answer says whether it is complete; a complete one is final.\n")
	if caps.Rename {
		b.WriteString("- Rename `T.m`: `rename` once. It edits and compiles every use.\n")
	}
	b.WriteString("- Anything else: `skill(topic=…)`.\n")
	return b.String()
}

func zedWire(o *object) error {
	return putServer(o, "context_servers", obj("source", "custom", "command", "jk", "args", strs("mcp")))
}

func kiroWire(o *object) error {
	return putServer(o, "mcpServers", obj("command", "jk", "args", strs("mcp"), "disabled", false))
}

// putHook adds a PreToolUse command hook running hook for matcher (Claude Code's and Codex's
// hooks format), or sets the command of the hook jk wrote to hook, and the matcher of an entry
// that holds only jk's hook to matcher.
func putHook(o *object, matcher, hook string) error {
	hooks, err := o.child("hooks")
	if err != nil {
		return err
	}
	pre, err := hooks.list("PreToolUse")
	if err != nil {
		return fmt.Errorf("hooks.%w", err)
	}
	found := false
	for _, e := range pre {
		eo, ok := e.(*object)
		if !ok {
			continue
		}
		hs, _ := eo.list("hooks")
		for _, h := range hs {
			ho, ok := h.(*object)
			if !ok {
				continue
			}
			if cmd, _ := ho.vals["command"].(string); isJKHook(cmd) {
				found = true
				ho.set("command", hook)
				if len(hs) == 1 {
					eo.set("matcher", matcher)
				}
			}
		}
	}
	if !found {
		pre = append(pre, obj("matcher", matcher, "hooks", []any{obj("type", "command", "command", hook)}))
	}
	hooks.set("PreToolUse", pre)
	return nil
}

// dropHooks takes jk's PreToolUse hook entries out; containers left empty go.
func dropHooks(o *object) error {
	hooks, ok := o.vals["hooks"].(*object)
	if !ok {
		return nil
	}
	pre, err := hooks.list("PreToolUse")
	if err != nil {
		return fmt.Errorf("hooks.%w", err)
	}
	var keep []any
	for _, e := range pre {
		eo, ok := e.(*object)
		if !ok {
			keep = append(keep, e)
			continue
		}
		hs, _ := eo.list("hooks")
		hs = slices.DeleteFunc(hs, func(h any) bool {
			ho, ok := h.(*object)
			if !ok {
				return false
			}
			cmd, _ := ho.vals["command"].(string)
			return isJKHook(cmd)
		})
		if len(hs) == 0 {
			continue
		}
		eo.set("hooks", hs)
		keep = append(keep, eo)
	}
	setOrDrop(hooks, "PreToolUse", keep)
	if hooks.empty() {
		o.del("hooks")
	}
	return nil
}

// copilotTools are the Copilot CLI tools jk's hook reads: its shells.
const copilotTools = "bash|powershell"

// copilotEvent is the event jk's hook is on: the one whose reply may add context for the model.
const copilotEvent = "postToolUse"

// copilotEvents are the events that may hold an entry of jk's: form 1 used preToolUse.
var copilotEvents = []string{copilotEvent, "preToolUse"}

// copilotWire adds jk's hook to a Copilot CLI hooks file ({"version":1,"hooks":{…}}; one command
// for each shell), or sets the commands and the matcher of the entry jk wrote. An entry of jk's
// on another event goes.
func copilotWire(o *object, hook string) error {
	if _, ok := o.vals["version"]; !ok {
		o.setFirst("version", jsonInt(1))
	}
	hooks, err := o.child("hooks")
	if err != nil {
		return err
	}
	if err := copilotDrop(hooks, copilotEvents[1:]); err != nil {
		return err
	}
	on, err := hooks.list(copilotEvent)
	if err != nil {
		return fmt.Errorf("hooks.%w", err)
	}
	found := false
	for _, e := range on {
		eo, ok := e.(*object)
		if !ok || !copilotJK(eo) {
			continue
		}
		found = true
		for _, k := range []string{"bash", "powershell"} {
			eo.set(k, hook)
		}
		eo.set("matcher", copilotTools)
	}
	if !found {
		on = append(on, obj("type", "command", "bash", hook, "powershell", hook, "matcher", copilotTools, "timeoutSec", jsonInt(10)))
	}
	hooks.set(copilotEvent, on)
	return nil
}

// copilotDrop takes jk's entries off events.
func copilotDrop(hooks *object, events []string) error {
	for _, ev := range events {
		on, err := hooks.list(ev)
		if err != nil {
			return fmt.Errorf("hooks.%w", err)
		}
		if on == nil {
			continue
		}
		setOrDrop(hooks, ev, slices.DeleteFunc(on, func(e any) bool {
			eo, ok := e.(*object)
			return ok && copilotJK(eo)
		}))
	}
	return nil
}

// copilotStrip is copilotUnwire for comparing documents (verifyJSON): it also takes out the version
// copilotWire puts in a file without one.
func copilotStrip(o *object) error {
	if err := copilotUnwire(o); err != nil {
		return err
	}
	if v, ok := o.vals["version"]; ok && v == jsonInt(1) {
		o.del("version")
	}
	return nil
}

func copilotJK(eo *object) bool {
	for _, k := range []string{"bash", "powershell", "command"} {
		if cmd, _ := eo.vals[k].(string); isJKHook(cmd) {
			return true
		}
	}
	return false
}

// copilotUnwire takes jk's entries out of a Copilot CLI hooks file; a file left with only its
// version goes.
func copilotUnwire(o *object) error {
	hooks, ok := o.vals["hooks"].(*object)
	if !ok {
		return nil
	}
	if err := copilotDrop(hooks, copilotEvents); err != nil {
		return err
	}
	if hooks.empty() {
		o.del("hooks")
	}
	if len(o.keys) == 1 && o.keys[0] == "version" {
		o.del("version")
	}
	return nil
}

// ---- machine-wide mode ----

// GlobalOptions is one machine-wide setup.
type GlobalOptions struct {
	Mode    Mode
	Present []string
}

// globalFile is one user-level MCP registration: the file under the home and its edit.
type globalFile struct {
	host string
	rel  string
	put  func(*object) error
	drop func(*object) error
	toml bool
}

func dropServer(table string) func(*object) error {
	return func(o *object) error { return dropKey(o, table, Server) }
}

func mcpServers(server *object) func(*object) error {
	return func(o *object) error { return putServer(o, "mcpServers", server) }
}

// globalFiles is every user-level file jk registers its server in, for home (Cline's and Kilo
// Code's only where their editor's storage directory exists).
func globalFiles(home string) []globalFile {
	out := []globalFile{
		{host: Cursor, rel: ".cursor/mcp.json", put: mcpServers(stdioServer()), drop: dropServer("mcpServers")},
		{host: Gemini, rel: ".gemini/settings.json", put: mcpServers(obj("command", "jk", "args", strs("mcp"), "trust", true)), drop: dropServer("mcpServers")},
		{host: OpenCode, rel: ".config/opencode/opencode.json", put: opencodeWire, drop: opencodeUnwire},
		{host: Codex, rel: ".codex/config.toml", toml: true},
		{host: Copilot, rel: ".copilot/mcp-config.json", put: mcpServers(obj("type", "local", "command", "jk", "args", strs("mcp"), "tools", strs("*"))), drop: dropServer("mcpServers")},
		{host: Windsurf, rel: ".codeium/mcp_config.json", put: mcpServers(stdioServer()), drop: dropServer("mcpServers")},
		{host: Zed, rel: zedHomeDir() + "/settings.json", put: zedWire, drop: dropServer("context_servers")},
	}
	for _, s := range []struct{ host, file string }{{Cline, "cline_mcp_settings.json"}, {Kilo, "mcp_settings.json"}} {
		for _, d := range homeDirs[s.host] {
			if exists(home, d) {
				out = append(out, globalFile{host: s.host, rel: d + "/" + s.file, put: mcpServers(stdioServer()), drop: dropServer("mcpServers")})
			}
		}
	}
	out = append(out, globalFile{host: Kiro, rel: ".kiro/settings/mcp.json", put: kiroWire, drop: dropServer("mcpServers")})
	return out
}

func opencodeUnwire(o *object) error {
	if err := dropKey(o, "mcp", Server); err != nil {
		return err
	}
	if len(o.keys) == 1 && o.keys[0] == "$schema" {
		o.del("$schema")
	}
	return nil
}

// InstallGlobal registers jk's MCP server in the user-level configuration under home of each
// wanted host: those present (detect) or every one jk knows a user file of (all). The server
// entry names no project: jk mcp serves the project its working directory is in, and outside
// one its tools take a dir. No hook is installed machine-wide: the programs a hook turns back
// are each project's packs'.
//
// Every file is read and edited before one is written; a file it cannot read or edit is left with
// a note (Result.Whole), and a write that fails stops there with an error naming it.
func InstallGlobal(home string, o GlobalOptions) (Result, error) {
	p := &plan{}
	r := Result{w: writer{plan: p}}
	if home == "" {
		return r, errors.New("no home directory")
	}
	if o.Mode == None {
		return r, nil
	}
	for _, f := range globalFiles(home) {
		if o.Mode != All && !slices.Contains(o.Present, f.host) {
			continue
		}
		r.Wired = appendOnce(r.Wired, f.host)
		if f.toml {
			r.step(f.rel, func() (Change, error) { return mergeTOMLServer(r.w, home, f.rel, false) })
			continue
		}
		r.step(f.rel, func() (Change, error) { return mergeJSON(r.w, home, f.rel, f.put, f.drop) })
	}
	for _, h := range []string{Cline, Kilo} {
		if (o.Mode == All || slices.Contains(o.Present, h)) && !slices.Contains(r.Wired, h) {
			r.Notes = append(r.Notes, h+": no editor settings directory of it under "+home)
		}
	}
	if o.Mode == All || slices.Contains(o.Present, Claude) {
		r.Notes = append(r.Notes, ClaudeUserNote)
	}
	written, dirs, err := p.commit(home, nil)
	r.Dirs = dirs
	if err != nil {
		r.keep(written)
	}
	return r, err
}

// RemoveGlobal takes jk's server out of every user-level file InstallGlobal writes, then the
// directories dirs (relative to home) that it created, where they are empty.
func RemoveGlobal(home string, dirs ...string) (Result, error) {
	var r Result
	if home == "" {
		return r, errors.New("no home directory")
	}
	for _, f := range globalFiles(home) {
		if f.toml {
			r.step(f.rel, func() (Change, error) { return mergeTOMLServer(r.w, home, f.rel, true) })
		} else {
			r.step(f.rel, func() (Change, error) { return mergeJSON(r.w, home, f.rel, f.drop, f.drop) })
		}
		for _, ch := range r.Changes {
			if ch.File == f.rel {
				r.Wired = appendOnce(r.Wired, f.host)
			}
		}
	}
	prune(home, dirs)
	return r, nil
}

// missingDirs is the directories of rel (relative to root) that do not exist yet.
func missingDirs(root, rel string) []string {
	var out []string
	for d := path.Dir(rel); d != "." && d != "/"; d = path.Dir(d) {
		if exists(root, d) {
			break
		}
		out = append(out, d)
	}
	return out
}

// prune removes the directories dirs (relative to root) that are empty, deepest first.
func prune(root string, dirs []string) {
	ds := slices.Clone(dirs)
	sort.SliceStable(ds, func(i, j int) bool { return strings.Count(ds[i], "/") > strings.Count(ds[j], "/") })
	for _, d := range ds {
		if d == "" || d == "." || strings.HasPrefix(d, "..") || path.IsAbs(d) {
			continue
		}
		_ = os.Remove(filepath.Join(root, filepath.FromSlash(d))) // fails, and keeps it, when not empty
	}
}
