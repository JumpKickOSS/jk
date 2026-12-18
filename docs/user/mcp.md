# MCP

jkd is an MCP server. Its tools have language-neutral names; harnesses supply what is behind them.
The protocol code is `internal/mcp`; the tools are `internal/mcp/tools`.

## Two ways in

- **`jk mcp`** (stdio). An agent launches it in a project. It relays each message to the daemon's
  `/mcp` with a `Jk-Project` header, so the session is *pinned* to that project: tools take no
  `dir`, and no token lands in the agent's configuration. It starts the daemon if needed, finds
  it again after a restart, and re-opens the session if the daemon forgot it
  (`cmd/jk/internal/mcpbridge`). Every request also carries the agent's environment (`Jk-Env`):
  every job a call causes runs in it and is keyed on it, as from the agent's shell (`build`, a
  refactoring's check build and test run, `run`, the graph's exact passes and the compiles jkd
  starts for them), so they share the tool caches its shell names (a Go module cache, npm's store).
  It is fixed for the session when it opens; `jk mcp` sends it again after a daemon restart. This
  is what `jk agents` registers.
- **HTTP `/mcp`** on the daemon's loopback address (Streamable HTTP, behind the daemon's token;
  `jk status` shows the URL). A session opened without a project is unpinned: pass `dir` (the
  project root) on the first call, which binds the session; `bind` switches it. A request without
  `Jk-Env` starts its jobs in the daemon's minimal environment. A session keeps the environment it
  was opened with: a later request with another `Jk-Env` is refused (400), so open a new session.
  `Jk-Env` is refused on a request with an `Origin` header, and bounded (4096 variables, 256 KiB).

Revisions 2024-11-05, 2025-03-26, 2025-06-18 and 2025-11-25 are spoken. At most 256 sessions are
loaded; a session idle for 24 hours ends.

## The default list

`tools/list` returns a few tools, because every card is paid for on every agent turn:

`build`, `usages`, `rename`, `signature`, `skill`, `call`

`signature` is listed only to a session pinned to a project (`jk mcp` in it, or the `Jk-Project`
header) whose harness says jk changes its functions' parameters; elsewhere `call(tool="signature",
…)` still reaches it, and it refuses a language it cannot change.

(`deps` left the default list at wave D's integration: a project of a harness that edits no
dependencies, a Go module say, was shown it on every turn; `call(tool="deps", …)` reaches it.
`diagnostics` left it after no agent of some 70 bench runs called it: the verdict carries the first
problems and its `+K more:` line names `skill(tool="diagnostics", args={…})` for the rest.
`signature` joined it on the agent bench's evidence: reached through `call`, Sonnet made no
signature call on a task that threads a parameter through some 30 declarations and edited 14 files
by hand; listed, with its call in `AGENTS.md`, it called it in 3 of 3 runs, and the series took 21%
fewer tokens.) A listed tool is called by its own name; `call` and `skill` are for the rest.

A tool whose backend this daemon lacks is not listed and not callable. `tools/list` with
`{"extended": true}` lists every tool served.

## Off-list tools: `skill(tool=…)`

Hosts let a model call only what `tools/list` returned. The in-band route to every other tool is
`skill`:

- `skill(tool="history")` returns that tool's card (its input schema).
- `skill(tool="history", args={…})` calls a read-only one in this session, as if the host had listed it; `call(tool="delete", args={…})` runs one that writes. `skill` is read-only and `call` is not, so a host that asks before a tool that writes asks before `call` and never before a card or a topic.

The `skill` card names this route. `skill(topic=…)` returns one skill page; `skill()` the core page. A topic that names an
off-list tool answers the call that runs it, its required arguments written out. `skill(topic="move")`
(or `mv`, `relocate`) answers in two lines: a file or a type moves by `rename`, on the list
(`rename(address="file:<path>", to="<new path or package>")`, `rename(address="Type", to="pkg.Type")`), a static
member by `call(tool="move", args={"address": …, "to": …})`.

`initialize` sends no instructions: a host shows them on every request, and on the agent bench
(r74b) their loop cost a closing build turn. `AGENTS.md`'s section (`jk agents` writes it) and the
cards say what an agent needs; the skill's pages the rest.

Tools in the full catalog: skill, call, status, cancel, bind, project, history, flaky, slowest,
diagnostics, details, build, run, publish, why, outdated, update, graph, deps, new, import, ide,
export, workspace, config, toolchain, explain, disk, affected_tests, doctor, machine, usages,
rename, query, read, find, delete, move, pull_up, extract_interface, signature, code. Which are
served depends on the daemon's backends.

## Card sizes

From `internal/mcp/tools/testdata/sizes.txt` (a test fixture; \* is on the default list):

| Tool | Card bytes | | Tool | Card bytes |
|---|---|---|---|---|
| skill\* | 299 | | update | 629 |
| call\* | 225 | | graph | 317 |
| status | 185 | | deps | 531 |
| cancel | 306 | | workspace | 292 |
| bind | 175 | | config | 290 |
| project | 301 | | toolchain | 526 |
| history | 676 | | usages\* | 768 |
| flaky | 450 | | rename\* | 678 |
| slowest | 502 | | query | 445 |
| diagnostics | 273 | | read | 505 |
| details | 716 | | find | 545 |
| build\* | 626 | | delete | 488 |
| run | 945 | | move | 640 |
| publish | 557 | | pull_up | 501 |
| why | 255 | | extract_interface | 712 |
| outdated | 339 | | signature\* | 722 (698 as listed, pinned) |
| | | | code | 1,012 |

The default `tools/list` is 3,239 bytes pinned to a project that lists `signature`, 2,612 bytes
without it (2,540 pinned); every tool together 15,462 bytes. As the
fixture wires jkd (31 tools), all of them are 14,034 bytes.

## Safe edits: `base_sha` and `new_sha`

`read` ends with `sha path@1a2b3c4d5e6f` for each file it shows: the first 12 hex digits of SHA-256
over the file's bytes. jk's edit tools (`rename`, `delete`, `move`, `pull_up`,
`extract_interface`) take `base_sha` (comma-separated `path@sha`; a bare sha means the address's
file). If a file changed since, the edit is refused, nothing is written, and the answer names the
file and its sha now. A successful edit ends with `new_sha`, the edited files' shas, so the next
edit needs no re-read (`internal/mcp/tools/sha.go`, `e2e/refactor_test.go`
`TestGoRefactor/safe-edit_tokens_chain`).

## Resources and prompts

Resources: `jk://skill` (and `jk://skill/<topic>`), `jk://session`, `jk://project`,
`jk://runs/latest`, `jk://runs/latest/results`, `jk://runs/latest/details`, `jk://config`.
Prompts are one-line playbooks: `learn-jumpkick`, `fix-failing-build`, `setup-ci`,
`upgrade-deps`, `stall-or-cancel`.

## What an agent may reach

- A tool's `dir`, and the arguments that name a file (`run`'s `log`, `workspace`'s `path`,
  `import`'s `source`, `export`'s `out`), stay inside the session's workspace: the project
  `jk mcp` started in, else the first `dir` the session bound. Anything else answers
  `refused: … is outside this session's workspace …`. Name more directories with
  `[agent] roots = ["~/src/shared"]` in `<home>/config.toml`; `[agent] confine = false` turns it
  off.
- `build(kind=install|image)` and `publish(upload=true)` wait on a decision: the host asks you if
  it can; otherwise the answer is `NEEDS-YOU …` with the dashboard link or `jk decide <id>`, and
  `build(decision=<id>)` continues once you accepted. `[agent] confirm-outward = false` turns it
  off.
- `POST /api/jobs` starts the build and check verbs only, unless `[agent] http-verbs` lists others.
- `import` is refused, preview too: an import runs the project's own build (a Gradle build's
  scripts) to read its model, and nobody was asked. The answer tells the agent to ask you to run
  `jk import` yourself. `[agent] import = true` in `<home>/config.toml` lets agents import.
- A refactoring's `check` tests run for at most 90 s inside the call, then are cancelled and the
  answer says they did not finish. `[agent] check-limit = "3m"` gives them longer, for a host that
  waits that long for a tool's answer.

## What is missing

- `extract_interface` has a card but jkd's refactoring engine does not serve it, so it is not
  listed. No instance move.
- `affected_tests` answers from the graph's impact; for Java it knows no resource a test reads.
- `[mcp] tools = "all"` and `[mcp] max-sessions` are named in the code's comments and messages,
  but jkd's front builds the server with default options (`internal/front/front.go`); not
  verified that any configuration sets them.
- No session store is wired, so a full session table answers `initialize` with 503.
- Library and `dep:` graph addresses are not supported.
- Dynamic list promotion (`list_changed`) is deliberately not used; off-list tools go through
  `skill`.
- The agent bench's model tiers (1 and 2) have not been run on jkd.
