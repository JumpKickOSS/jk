package agents

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Pack is what one language pack adds to the agent wiring, read from the directory its pack.json
// names ("agents"):
//
//	section.md       lines added to jk's AGENTS.md section, after the neutral ones
//	hook.json        {"deny": ["<program>", …]}: programs an agent should not run in this project
//	                 (another build tool), which the hook turns back to jk
//	skill/<topic>.md skill pages; one named as a core page is appended to it
//
// Every file is optional.
type Pack struct {
	Name    string
	Section string
	Deny    []string
	Topics  map[string]string
}

// LoadPack reads a pack's agents directory.
func LoadPack(name, dir string) (Pack, error) {
	p := Pack{Name: name, Topics: map[string]string{}}
	if b, err := os.ReadFile(filepath.Join(dir, "section.md")); err == nil {
		p.Section = strings.TrimRight(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
	} else if !errors.Is(err, os.ErrNotExist) {
		return p, err
	}
	if b, err := os.ReadFile(filepath.Join(dir, "hook.json")); err == nil {
		var h struct {
			Deny []string `json:"deny"`
		}
		if err := json.Unmarshal(b, &h); err != nil {
			return p, fmt.Errorf("%s: %v", filepath.Join(dir, "hook.json"), err)
		}
		p.Deny = h.Deny
	} else if !errors.Is(err, os.ErrNotExist) {
		return p, err
	}
	pages, _ := filepath.Glob(filepath.Join(dir, "skill", "*.md"))
	for _, f := range pages {
		b, err := os.ReadFile(f)
		if err != nil {
			return p, err
		}
		text := strings.ReplaceAll(string(b), "\r\n", "\n")
		if !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		p.Topics[strings.TrimSuffix(filepath.Base(f), ".md")] = text
	}
	return p, nil
}

// Caps is what the daemon serves an agent, so the texts name only what works.
type Caps struct {
	// Deps: the dependency tools (deps, why, …) are served.
	Deps bool
	// Rename: the rename tool is served.
	Rename bool
	// Signature: the signature tool is served and changes this workspace's functions.
	Signature bool
}

// SignatureCall is the signature tool's call as the section and the MCP instructions write it: a
// declaration in the language's own form, the argument calls pass after " <- ", "..." the rest.
const SignatureCall = `signature(address="T.m,U.m", params=["<declaration> <- <argument>", "..."])`

// Section is jk's AGENTS.md section: one line per operation, the MCP call to copy with the CLI's
// in parentheses for an agent with no MCP (a host that is not wired, `jk agents` with none), then
// each pack's lines. It names only tools on the default tools/list that caps says are served, and
// skill for the rest. It is the MCP server's playbook too: a session pinned to a project whose
// AGENTS.md holds it is sent one line of instructions instead of the playbook again
// (tools.Set.Instructions), so every fact those instructions carry is here. It speaks of the
// workbench alone: what only a harness does (editing dependencies, packaging, publishing) is in
// that harness's lines, so it appears only in a project of that harness.
func Section(caps Caps, packs []Pack) string {
	var b strings.Builder
	b.WriteString("## JumpKick\n\n")
	b.WriteString("**JumpKick** (`jk`) builds, tests and indexes this project: its MCP tools, the CLI in parentheses.\n")
	b.WriteString("jk rewrites this section; put project rules outside the markers.\n\n")
	b.WriteString("- Test, fix what the verdict names, rerun: `build()` (`jk test -a`), `build(tests=[T])`, `build(kind=build)`. ")
	b.WriteString("Done when OK. \"Passed before on identical inputs\": verified, not rerun.\n")
	b.WriteString("- Who uses `T.m`, `T.f`, `T`, `env:NAME`: `usages(address=\"T.m\")` (`jk code usages`). A complete answer is final: no grep or re-read to check it.\n")
	if caps.Rename {
		b.WriteString("- Rename or move `file:<path>` or a type to `pkg.T`: `rename(goal=…, address=…, to=\"new\")` (`jk code rename`) first, no `usages` before it; done when it says the task is done.\n")
	}
	if caps.Signature {
		b.WriteString("- Change a function's parameters at its declaration and every call: `" + SignatureCall + "` (`jk code signature`). A declaration as the language writes it; `\"...\"` keeps the rest.\n")
	}
	b.WriteString("- Find, read, more: `skill(topic=…)`, a tool's card `skill(tool=…)` (`jk skill`).\n")
	for _, p := range packs {
		if p.Section != "" {
			b.WriteString(p.Section + "\n")
		}
	}
	return b.String()
}

// Deny is every program the packs turn back to jk, sorted, once each.
func Deny(packs []Pack) []string {
	var out []string
	for _, p := range packs {
		for _, d := range p.Deny {
			if d = strings.TrimSpace(d); d != "" && !slices.Contains(out, d) {
				out = append(out, d)
			}
		}
	}
	slices.Sort(out)
	return out
}

// HookCommand is the command an agent's pre-tool hook runs: jk agent-hook, with the programs it
// turns back.
func HookCommand(packs []Pack) string {
	cmd := HookPrefix
	if deny := Deny(packs); len(deny) > 0 {
		cmd += " --deny " + strings.Join(deny, ",")
	}
	return cmd
}

// HookPrefix starts every command jk's hook entries run.
const HookPrefix = "jk agent-hook"

// agyRules is agy's always-on workspace rule (measured on the earlier system: without it agy
// reads every file the graph names).
func agyRules(caps Caps) string {
	var b strings.Builder
	b.WriteString("---\ntrigger: always_on\n---\n")
	b.WriteString("jk's MCP answers say whether they are complete; a complete one is final. `usages` takes `Type.method` as\n")
	b.WriteString("the task names it: no file needs finding or opening first.\n\n")
	b.WriteString("- Who calls `T.m`: call_mcp_tool jk `usages` once and write its list as the answer. Opening the\n")
	b.WriteString("  files it names costs turns and changes nothing: do not.\n")
	if caps.Rename {
		b.WriteString("- Rename `T.m`: jk `rename` once. It runs the edited tests itself; when its answer says the task\n")
		b.WriteString("  is done, reply, without searching for the old name or re-reading files.\n")
	}
	b.WriteString("- jk `skill` only when a verdict names a topic.\n")
	return b.String()
}

// cursorRules is Cursor's always-on rule (measured on the earlier system: without it Cursor
// greps before it calls the graph).
func cursorRules(caps Caps) string {
	var b strings.Builder
	b.WriteString("---\ndescription: JumpKick (jk) code graph\nalwaysApply: true\n---\n")
	b.WriteString("This project's code is indexed by jk's code graph, on the `jk` MCP server. For a question about\n")
	b.WriteString("or a change to a function, method or type, use it, not Grep or file reads:\n\n")
	if caps.Rename {
		b.WriteString("- Rename `T.m`: call `rename` first, before any search or read. It edits every use in one call,\n")
		b.WriteString("  then runs the edited tests: when its answer says the task is done, it is.\n")
	}
	b.WriteString("- Who calls `T.m`: `usages` once. Its answer says whether it is complete; a complete one is final.\n")
	return b.String()
}
