# Wiring coding agents: `jk agents`

`jk agents [dir]` wires the coding agents on this machine to a project. The daemon writes the files
(`agents/setup`), from the tools it serves and the parts the project's harnesses ship. The code is
`internal/agents`.

| Flag | What |
|---|---|
| (none) | Wire the agents detected: their CLI on `PATH` (`claude`, `cursor-agent`, `gemini`, `opencode`, `agy`, `codex`), Claude Code's own shell (`CLAUDECODE`), or the project already holding that agent's files |
| `-A`, `--all` | Wire every agent jk knows. `JK_AGENTS=all` does the same; `JK_AGENTS=none` wires none |
| `-R`, `--remove` | Take jk's entries back out. A file that held only jk's part is deleted |

A second run with nothing new changes no file. JSON files are merged: jk's keys only, everything
else kept in order. A file jk cannot read as strict JSON is left alone, with a note.

## What is written

Always: jk's section of `AGENTS.md`, between `<!-- BEGIN:jumpkick -->` and
`<!-- END:jumpkick -->`. Everything outside the markers is yours. A build refreshes the section
where `AGENTS.md` has one. The section is one line per operation, each the MCP call to copy with
the shell's verb in parentheses (for an agent without the MCP server): build and test, `usages`,
`rename`, `signature` (named only in a workspace whose harness changes its functions' parameters)
and `skill` for the rest. A harness adds its lines; the Java harness adds that settings live under
`[java]`, dependencies are `group:artifact`, and never to add `pom.xml` or Gradle files
(`packs/java/agents/section.md`).

Per agent:

| Agent | Files |
|---|---|
| Claude Code | `CLAUDE.md` imports `AGENTS.md`; `.mcp.json` `mcpServers.jk`; `.claude/settings.json` allows `mcp__jk` and jk's read, build, test and code verbs (`Bash(jk build *)`, …), makes the outward and authority verbs ask (`publish`, `release`, `install`, `image`, `self`, `repo`, `auth`, `decide`, …), takes out an older `Bash(jk *)`, enables the server, and adds the PreToolUse hook on `Bash\|Grep` |
| Cursor | `.cursor/mcp.json` `mcpServers.jk`; `.cursor/rules/jk.mdc` (always on) |
| VS Code | `.vscode/mcp.json` `servers.jk` (stdio), where the project has `.vscode/` (or with `-A`) |
| Gemini | `.gemini/settings.json` `mcpServers.jk` (trusted); `context.fileName` reads `AGENTS.md` |
| opencode | `opencode.json(c)` `mcp.jk` (local) |
| agy | `.agents/rules/jk.md` (always on) |
| Codex | `.codex/config.toml` `[mcp_servers.jk]` (merged line by line, your comments kept); `.codex/hooks.json` PreToolUse on `Bash`. Codex reads `.codex/` only in a trusted project, and runs a new hook only after you review it in `/hooks` |
| Copilot CLI | `.github/hooks/jk.json` preToolUse (denials only: its reply has no place for a nudge); it reads `AGENTS.md` itself; MCP entry machine-wide only |
| Windsurf | `.windsurf/rules/jk.md` (always on); MCP entry machine-wide only |
| Zed | `.zed/settings.json` `context_servers.jk`; no `.rules` file (Zed would read it instead of `AGENTS.md`) |
| Cline | `.clinerules/jk.md`; MCP entry machine-wide only |
| Kilo Code | `.kilocode/mcp.json`; `.kilocode/rules/jk.md` |
| Continue | `.continue/mcpServers/jk.json`; `.continue/rules/jk.md` (always on) |
| Kiro | `.kiro/settings/mcp.json`; `.kiro/steering/jk.md` (always included) |

Every MCP registration runs `jk mcp` ([mcp.md](mcp.md)).

**Machine-wide.** `jk agents -g` writes each detected host's user-level MCP entry under your home
(never a hook: the programs a hook turns back are a project's); `-g -R` takes them out. The entry
names no project: `jk mcp` serves the project its working directory is in, and outside one every
tool takes `dir`. Claude Code gets a note to run `claude mcp add --scope user` instead.

**Removing.** `jk agents -R` (and `-g -R`) takes out everything jk wrote, created directories too;
a test installs every host and removes them, then checks the tree is byte for byte as before
(`TestRemoveRestoresTheTree`, e2e `TestAgentsRemoveLeavesNothing`). A JSON file of yours comes back
with the same content, re-indented to two spaces if it was not.

**Checking and updating.** `jk doctor` runs each installed hook (Claude Code, Codex, Copilot CLI) on
a sample call and reports ok, skip (not wired) or a failure. Each wiring is recorded in
`<JK_HOME>/agents.json`; `jk self update` re-applies them with the new jk.

## The hook

Claude Code's PreToolUse hook (and Codex's and Copilot CLI's) runs `jk agent-hook`, which answers
without the daemon: it never dials, starts or waits on one. It matches only `Bash` and `Grep` tool
calls. Its posture:

- **Deny other build tools.** A shell command whose program the harness names is turned back to
  jk with the call to make instead. The Java harness names `mvn`, `mvnw`, `gradle`, `gradlew`
  (`packs/java/agents/hook.json`).
- **Nudge symbol searches, once.** A search whose pattern is the project's symbol is let through
  with one line naming the call to copy, address filled in: `jk: usages(address="deleteStoredLogs")
  lists every use the compiler binds, in one call.` An alternation of names (`A|B`, `A\|B`,
  `-e A -e B`) gets one line naming a call per name, at most four (`usages` takes one address).
  The rules, one set for every agent (`internal/agents/hook.go`):
  - the search is a `grep`, `egrep`, `fgrep`, `rg`, `ag`, `ack` or `git grep` pattern, or the
    `Grep` tool's. In a pipeline it is the first search stage's pattern: a later `grep` filters
    what it found. An inverted pattern (`-v`) and an option's value (`--include`, `--exclude`,
    `-g '!…'`) are never the search;
  - the pattern is a name or an alternation of names, each a plain or dotted identifier (with
    `\b`, a call's paren and a leading dot taken off) in camel case, Pascal case or dotted; any
    other pattern is text. A file name (`_test.go`, `flags.go`: a dotted name with no capital and
    a short lowercase extension) or a path is not a symbol, nor are a word's spellings
    (`Enabled|enabled`) or a search that ignores case;
  - a command that edits (a redirection into a file, `sed -i` or any in-place, `-w`, `--write` or
    `--fix` flag, a script that writes a file, `mv`, `cp`, `rm`, `tee`, a git command that changes
    the tree, `find -delete`) or builds or tests (`make`, or a program's `build`, `test`, `vet`,
    `check`, `compile`, `install`, `run`, `lint`) is not a search: the agent has decided;
  - a name is nudged once per agent session: the hook keeps the names it nudged in a small file
    per session (the input's `session_id`, hashed) under `<JK_HOME>/agent-hook/`, never in the
    project; a session's first record removes those of sessions idle for a week;
  - a name the workspace does not declare (each part of a dotted one) is a library's and is not
    nudged. The hook reads that from the graph state jkd last wrote under `<JK_HOME>/graph/` (the
    snapshot mapped without its checksum, a few names looked up: well under a millisecond); with
    no state yet, or no `cwd` in the input, every symbol is nudged.
- **Never block Read or Edit.** The hook is not registered for them, and any other tool call is let
  through.

## The skill

`jk skill` prints the core page agents read; `jk skill <topic>` one topic; `jk skill -l` lists
them. The neutral topics are code, dependencies, tests, workspaces, lockfile and engine. The Java
harness adds layout, jdk, guards and packaging, and appends to dependencies. MCP `skill(topic=…)`
serves the same pages, with lines naming tools the daemon does not serve removed.

## Agents on the command line

An agent can use jk from its shell alone. Agent mode (`-a`, `JK_AGENT=1`, or found: stdout not a
terminal and a coding-agent CLI's mark such as `CLAUDECODE`) makes the command line answer as the
MCP tools do:

- A job verb (`jk build`, `jk test`, any but `jk run` and `jk dev`) prints only the verdict the
  MCP `build` tool answers for that run, made by the same function (the problems, what ran and what
  passed before on identical inputs, the stale-anchor lines), asked of jkd as `agents/verdict`: no
  MCP session is opened, so a build in a shell does not make the graph active. Where jkd has no
  record of the run, the usual lines are printed instead.
- `jk code usages`, `find`, `read`, `rename`, `signature` and the other refactorings print the
  tool's answer as it is, its completeness and searched lines and a refusal's text included; the
  exit status says whether it failed.
- A call the answer names next is the shell's: `jk test -S …`, `jk results -A`, `jk code usages
  …`, `--also c1,c2`, `jk code signature …` where an MCP client reads `build(kind=test, tests=[…])`,
  `skill(tool="diagnostics", …)`, `usages(address=…)`, `also="c1,c2"` and `signature(…)`. Every
  answer names its follow-up calls in one place (`internal/callform`), in the asking channel's
  form (the `Jk-Calls: cli` header jk sends; `TestAgentCLIAnswersAsMCP` holds the two equal after
  that mapping, and the shell's free of tool calls).

`jk mcp --tools build,code` lists only the tools named, in that order, and sends no instructions:
`code` is one card over usages, find, read, rename and signature (`{verb, address, …}`), listed
only to a client that names it; each verb takes the arguments its tool declares, and a call is
refused naming them. The default list is unchanged; the agent bench's `jk-mcp-min` arm
uses this (`e2e/BENCH.md`).

## What is missing

- Hooks on Claude Code, Codex and Copilot CLI only; the others get MCP registration and rules.
- The newer hosts' paths and formats come from other tools' adapters and the vendors' docs; none
  was checked against the host itself. Windsurf's machine-wide file may live elsewhere in practice.
- Skill topics for imports and plugins are not ported (their features are not in jkd).
- The Java harness's `layout` skill page still says Kotlin, Groovy and Scala are not compiled,
  which is out of date: they compile since branch `langs` (`docs/plan.md`).
- Nothing here has run on Windows or macOS (`go vet` only).
