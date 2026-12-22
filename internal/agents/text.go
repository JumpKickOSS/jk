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
//	hook.json        {"deny": ["<program>", …]}: programs an agent need not run in this project
//	                 (another build tool), which the hook answers with a reminder of jk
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
	// Rename: the rename tool is served.
	Rename bool
	// Signature: the signature tool is served, for a pack the workspace uses.
	Signature bool
}

// Section is jk's AGENTS.md section: a few lines, then each pack's lines. On the agent bench
// (r74b, JK-SW4M0) its length hardly mattered but two sentences did: reading a small project as
// usual, with the tests run once beside the last edit, and a successful rename taken as done. Each
// tool is written as its MCP name with the CLI's verb in parentheses, for an agent with no MCP (a
// host that is not wired, `jk agents` with none); rename's carries its arguments, as an agent with
// no MCP ran `jk code rename --help` first in 28 of 30 renames on the agent bench (r75a). It names
// signature beside rename where it is served (Caps.Signature). Saying both find the uses
// themselves, no usages first, did not stop it: 18 of 20 signature runs still called usages first
// (tk-answers, 2026-12-19). What it no longer says (the verdict loop, "passed
// before on identical inputs", moves, the route to off-list tools) is on the skill's
// pages. It names only what caps says is served, and speaks of the workbench alone: what only a
// harness does (editing dependencies, packaging, publishing) is in that harness's lines, so it
// appears only in a project of that harness.
func Section(caps Caps, packs []Pack) string {
	var b strings.Builder
	b.WriteString("## JumpKick\n\n")
	b.WriteString("`jk` builds and tests this project. On a project of a few files, read and edit as usual, and run the tests once, in the same step as your last edit (`jk test`).\n")
	if caps.Rename {
		b.WriteString("Use `rename` (`jk code rename T.m new`) to rename or move a symbol or `file:path`, ")
		if caps.Signature {
			b.WriteString("`signature` (`jk code signature`) to add or drop parameters, ")
		}
		b.WriteString("and `usages` (`jk code usages`) for its users, where grep would be slow or unsure.\n")
		b.WriteString(RenameDone + "\n")
	} else {
		b.WriteString("Use `usages` (`jk code usages`) for who uses a symbol, where grep would be slow or unsure.\n")
	}
	b.WriteString(rewriteComment + "\n")
	for _, p := range packs {
		if p.Section != "" {
			b.WriteString(p.Section + "\n")
		}
	}
	return b.String()
}

// rewriteComment tells whoever edits AGENTS.md that the section is jk's. It is an HTML comment, which
// Claude Code strips from the context it sends (21 fewer tokens on every request, measured on the
// agent bench, tk-knobs, 2026-12-19) while a person, or an agent that reads the file to edit it,
// still sees it.
const rewriteComment = "<!-- jk rewrites this section; put project rules outside the markers. -->"

// RenameDone is the section's sentence on a rename that succeeded. It promises what rename proves:
// it builds after its edits and finds every use the compiler bound, and it runs tests only when
// asked (check) or when it edited by name. A task that asks for tests passes check, so the tests
// run in the rename's call: on the agent bench (r75a, ts001) a task naming `npm test` was followed
// by a closing build in 9 of 10 renames when the sentence said only "unless the task asks for tests".
const RenameDone = "When `rename` succeeds the task is done: it compiled every use, so no re-read, grep or build is needed; for tests, pass `check`."

// GroupSection is jk's AGENTS.md section at a group root (a jk.toml of [workspaces]), which builds
// nothing itself: its members do, so it says where to work and which verbs run over them, and what a
// member's own section says it leaves there. It names no pack's lines, as the root has no packs, and
// every agent reads it on every request, so it is three sentences.
func GroupSection() string {
	return "## JumpKick\n\n" +
		"This repository groups self-contained `jk` workspaces, the `[workspaces] members` of `jk.toml`: work inside one (`cd <member>`; in a call to jk's MCP server, `dir` is its absolute path), where its own `jk.toml` and `AGENTS.md` apply.\n" +
		"From here `jk build`, `test`, `format`, `install`, `guard`, `lock`, `update`, `clean` and `explain` run over every member, `-m <member>` over that one; a member left out by default is named with why, and `jk build -p <profile>` adds it back.\n" +
		"`jk run`, `release` and `publish` run only in a member.\n" +
		rewriteComment + "\n"
}

// Deny is every program the packs remind an agent of jk on, sorted, once each.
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
// reminds on.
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
		b.WriteString("- Rename `T.m`: jk `rename` once. It compiles every use itself; when its answer says the task\n")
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
		b.WriteString("  then compiles them: when its answer says the task is done, it is.\n")
	}
	b.WriteString("- Who calls `T.m`: `usages` once. Its answer says whether it is complete; a complete one is final.\n")
	return b.String()
}
