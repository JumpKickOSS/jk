# Wiring coding agents: `jk agents`

`jk agents [dir]` wires the coding agents on this machine to a project. The daemon writes the files
(`agents/setup`), from the tools it serves and the parts the project's harnesses ship. The code is
`internal/agents`.

The project is the nearest one at or above the directory. In no project, the directory itself is
wired. The search ends at your home directory: a `package.json` or `go.mod` lying there makes no
project of the folders below it, a `jk.toml` does, and a `go.work` one of the modules it lists. Run
in the home itself, `jk agents` wires the home.

| Flag | What |
|---|---|
| (none) | Wire the agents detected: their CLI on `PATH` (`claude`, `cursor-agent`, `gemini`, `opencode`, `agy`, `codex`), Claude Code's own shell (`CLAUDECODE`), or the project already holding that agent's files |
| `-A`, `--all` | Wire every agent jk knows. `JK_AGENTS=all` does the same; `JK_AGENTS=none` wires none |
| `-R`, `--remove` | Take jk's entries back out. A file that held only jk's part is deleted |

A second run with nothing new changes no file. JSON files are merged: jk's keys only, everything
else kept in order, a byte-order mark at the start included. A file jk cannot read as strict JSON
is left alone, with a note.

## What is written

Always: jk's section of `AGENTS.md`, between `<!-- BEGIN:jumpkick form=1 files=… -->` and
`<!-- END:jumpkick -->`. Everything outside the markers is yours. The begin marker lists the files
the wiring holds beside the section, a file wholly jk's with a digest of what jk wrote
(`files=.mcp.json,.cursor/rules/jk.mdc#aefea5589b1c`); commit it with them. A build refreshes the section
where `AGENTS.md` has one. The section is three sentences, each tool with the shell's verb in
parentheses (for an agent without the MCP server):

```
## JumpKick

`jk` builds and tests this project. On a project of a few files, read and edit as usual, and run the tests once, in the same step as your last edit (`jk test`).
Use `rename` (`jk code rename T.m new`) to rename or move a symbol or `file:path`, `signature` (`jk code signature`) to add or drop parameters, and `usages` (`jk code usages`) for its users, where grep would be slow or unsure.
When `rename` succeeds the task is done: it compiled every use, so no re-read, grep or build is needed; for tests, pass `check`.
<!-- jk rewrites this section; put project rules outside the markers. -->
```

On the agent bench (r74b) the old section's length cost little, but these two sentences each
saved a turn: a small project read as usual with the tests run once beside the last edit, and a
rename that succeeded taken as done. The last line is an HTML comment: Claude Code leaves it out of
the agent's context, and whoever opens the file sees it. `signature` is named only in a workspace whose language it
changes parameters in. The rest (the verdict loop, "passed before on identical inputs", moves,
off-list tools) is on the skill's pages (`jk skill`, `skill()`). The
rename lines appear only where jkd serves rename. A harness adds its lines; the Java harness adds that settings live under
`[java]`, dependencies are `group:artifact`, and never to add `pom.xml` or Gradle files
(`packs/java/agents/section.md`).

At a group root (a `jk.toml` of `[workspaces]`, which lists self-contained workspaces and builds
nothing itself) the section is another one: work inside one member, which verbs run over every
member from the root, and which run only in a member. Run `jk agents` in a member too for its own
section. No build runs at the group root itself, so only `jk agents` there rewrites its section.

`check` (on `rename` and `signature`) runs the tests that reach the change, not the whole suite:
the test containers the code graph links to the renamed or re-parameterised declaration within two
hops (a test that uses it, or uses a declaration whose body the change edited) and every test
source the change edited. The compile stays whole. The answer says what ran: `12 tests in 3
containers that use StringUtils.isEmpty passed in 7.9 s (build #12); the rest of the suite did not
run: build() runs it.` When the graph links no test to it, the edited members' tests run whole and
the answer says why. The check steps the packs' check runs by default (Go's vet) run after the
proof's build, over the members it built: `build #2 of the workspace root passed, vet included`.
What they find never fails the proof or undoes the change. The answer says which findings are in
files the change edited, the first with its place (`vet included (build #3: 1 finding in a file
this change edited, calc/twice.go:6 …)`), and how many are in files it did not edit (`2 in files
this change did not edit`: jk does not say when those came); a step that did not pass adds its verdict's first line, one cancelled says so. Without `check`
the answer names them as `check steps not run: vet`. The tests have 90 s inside the call (`[agent] check-limit` in
`<home>/config.toml`); past it they are cancelled and the answer's first line is `Tests did NOT
finish: …`, with how many had passed and the call that runs them. The rename is kept either way:
the compile proved it.

Per agent:

| Agent | Files |
|---|---|
| Claude Code | `CLAUDE.md` imports `AGENTS.md`; `.mcp.json` `mcpServers.jk`; `.claude/settings.json` allows `mcp__jk` and jk's read, build, test and code verbs (`Bash(jk build *)`, …), enables the server, and adds the PreToolUse hook on `Bash` |
| Cursor | `.cursor/mcp.json` `mcpServers.jk`; `.cursor/rules/jk.mdc` (always on) |
| VS Code | `.vscode/mcp.json` `servers.jk` (stdio), where the project has `.vscode/` (or with `-A`) |
| Gemini | `.gemini/settings.json` `mcpServers.jk` (trusted); `context.fileName` reads `AGENTS.md` |
| opencode | `opencode.json(c)` `mcp.jk` (local) |
| agy | `.agents/rules/jk.md` (always on) |
| Codex | `.codex/config.toml` `[mcp_servers.jk]` (merged line by line, your comments kept); `.codex/hooks.json` PreToolUse on `Bash`. Codex reads `.codex/` only in a trusted project, and runs a new hook only after you review it in `/hooks` |
| Copilot CLI | `.github/hooks/jk.json` postToolUse; it reads `AGENTS.md` itself; MCP entry machine-wide only |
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
with the same content, in its own indentation and line endings (an object you wrote on one line
comes back one entry per line). The files `AGENTS.md`'s marker lists that this jk no longer writes
go too, on the list's rules (only a jk-shaped entry, only `jk.<ext>` in an agent's directory still
as jk wrote it). When one cannot be taken out (a file jk cannot parse that may hold jk's entry,
one it cannot write), `-R` warns with what to do and exits non-zero, its headline "not all removed":
it keeps `AGENTS.md`'s section and list, and the record of what it made, so the next `jk agents -R`,
once you fixed it, finishes (a build does not take the section out). The warning is on stderr, or a
`warning` record and the result's `warnings` under `-O jsonl`.

**Checking and updating.** `jk doctor` runs each installed hook (Claude Code, Codex, Copilot CLI) on
a sample call and reports ok, skip (not wired) or a failure. jk's section of `AGENTS.md` opens
with `<!-- BEGIN:jumpkick form=1 -->`, the form the wiring was written in: off CI, the first job of
a newer jk (the one that writes `jk-lock.toml` at its form, or in a repository with no `jk.toml`
and no lock any job, the marker being the record there) rewrites the files `jk agents` wrote there
that still hold jk's entry and says so in one notice line, whether it ran from the shell or over
MCP. So `jk agents` never needs running again after an update, a fresh clone or on another
machine; only to write a file someone deleted, or to wire another agent. The one exception: with
updates switched off (`JK_AUTO_UPDATE=0`, `[config] auto-update = false`) jobs write nothing by
themselves, and the first job (per daemon) ends with one notice saying `jk agents` brings the
wiring to this form; run it then. In CI (any of the usual CI variables: `CI`, `GITHUB_ACTIONS`, `GITLAB_CI`, `JENKINS_URL`,
`TF_BUILD`, … listed in `docs/design/project-form.md`) nothing is written and nothing is said but an
info fact. An agent's own `CI=true` verification build is such a run for that command, and
uploads nothing to a remote cache (`docs/user/install.md`, "In CI"). A rewrite is all or nothing: a file jk cannot read or edit (JSON with comments, a
trailing comma), or cannot write (a read-only file or directory), leaves every file and the form as
they are, with a warning naming it and ending `fix it, then build` (once per daemon; again when
the cause changes); the marker is written last, so a form is never claimed for
files that do not carry it. It keeps each file's indentation, line endings and spelling, checks
that its edit changes nothing of yours before writing it, and of a `jk` server entry changes only
the arguments: a `command` you set (`/opt/jk`), `env` and your other keys stay. Markers taken out by hand mean the project is not wired, and
nothing is rewritten; markers that are not one pair, a marker quoted in a code block, a form that
is not a number, or a file that links outside the project are left as they are (`jk agents` says
why; a job says it only under `-v` and to agents). An older jk updates itself first, and never
rewrites a newer form's wiring: `jk agents` (and `jk agents -R`) refuses there, naming the command
that updates jk first, and refuses a marker whose form is not a number until it is fixed. Over MCP, the answer of whichever tool ran the job that rewrote the wiring
ends with the notice.

**A file jk no longer writes.** When a newer jk (or `jk agents`) no longer writes a file the
marker's list names, it takes it out: a file wholly jk's (`.cursor/rules/jk.mdc`) is deleted while
it is still exactly what jk wrote, with the directories that leaves empty; one you edited stays,
named (`left .cursor/rules/old.mdc (edited by hand)`), and is yours from then on. From a shared file
(`.mcp.json`, `.claude/settings.json`, `.codex/config.toml`) only jk's entry goes, and only while
it holds jk's server or hook; one jk cannot parse (JSON with comments) stops the job until you take
jk's entry out by hand. The notice names
each (`rewrote AGENTS.md for form 2 (jk 0.75.0), removed .old/rules/jk.md, jk's entry in
.old/mcp.json: commit them`). Nothing is taken out through a symlink or outside the project, and a
marker without a list takes nothing out. No `jk agents` run un-wires one agent (none of detect, all
or none says to); `jk agents -R` takes out everything, the listed files included. The user-level wiring (`-g`) is recorded in `<JK_HOME>/agents.json` with its
form and rewritten once by the first daemon of a newer form (`docs/design/project-form.md`).

## The hook

Claude Code's PreToolUse hook (and Codex's and Copilot CLI's) runs `jk agent-hook`, which answers
without the daemon: it never dials, starts or waits on one, and keeps no state. It matches only
shell tool calls (`Bash`; Copilot CLI's `bash` and `powershell`). Its posture:

- **Remind, never block.** A shell command that runs a program the harness names, in any stage of
  any of its pipelines, runs, and the agent reads beside its result that the project builds with jk
  and which call to make. It costs no turn, and your permission rules decide as they would without
  it. The Java harness names `mvn`, `mvnw`, `gradle`, `gradlew` (`packs/java/agents/hook.json`).
  Copilot CLI's hook runs after the command, since the one before it cannot add context.
- **Let everything else through, unremarked.** Searches, reads and edits pass with no reply.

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

`jk mcp --tools build,code` lists only the tools named, in that order:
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
