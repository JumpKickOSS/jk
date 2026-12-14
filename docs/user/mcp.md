# MCP

jkd is an MCP server. Its tools have language-neutral names; harnesses supply what is behind them.
The protocol code is `internal/mcp`; the tools are `internal/mcp/tools`.

## Two ways in

- **`jk mcp`** (stdio). An agent launches it in a project. It relays each message to the daemon's
  `/mcp` with a `Jk-Project` header, so the session is *pinned* to that project: tools take no
  `dir`, and no token lands in the agent's configuration. It starts the daemon if needed, finds
  it again after a restart, and re-opens the session if the daemon forgot it
  (`cmd/jk/internal/mcpbridge`). This is what `jk agents` registers.
- **HTTP `/mcp`** on the daemon's loopback address (Streamable HTTP, behind the daemon's token;
  `jk status` shows the URL). A session opened without a project is unpinned: pass `dir` (the
  project root) on the first call, which binds the session; `bind` switches it.

Revisions 2024-11-05, 2025-03-26, 2025-06-18 and 2025-11-25 are spoken. At most 256 sessions are
loaded; a session idle for 24 hours ends.

## The default list

`tools/list` returns six tools, because every card is paid for on every agent turn:

`build`, `diagnostics`, `usages`, `rename`, `skill`, `call`

(`deps` left the default list at wave D's integration: a project of a harness that edits no
dependencies, a Go module say, was shown it on every turn; `call(tool="deps", …)` reaches it.)

A tool whose backend this daemon lacks is not listed and not callable. `tools/list` with
`{"extended": true}` lists every tool served.

## Off-list tools: `skill(tool=…)`

Hosts let a model call only what `tools/list` returned. The in-band route to every other tool is
`skill`:

- `skill(tool="history")` returns that tool's card (its input schema).
- `skill(tool="history", args={…})` calls a read-only one in this session, as if the host had listed it; `call(tool="delete", args={…})` runs one that writes. `skill` is read-only and `call` is not, so a host that asks before a tool that writes asks before `call` and never before a card or a topic.

The server instructions name a few off-list tools this way (`history`, `details`, `cancel`,
`read`). `skill(topic=…)` returns one skill page; `skill()` the core page.

A session pinned to a project whose `AGENTS.md` holds jk's section (`jk agents` writes it) gets one
line of instructions instead, pointing at that section: the section carries the same playbook, and
a host shows the model both on every turn.

Tools in the full catalog: skill, call, status, cancel, bind, project, history, flaky, slowest,
diagnostics, details, build, run, publish, why, outdated, update, graph, deps, new, import, ide,
export, workspace, config, toolchain, explain, disk, affected_tests, doctor, machine, usages,
rename, query, read, find, delete, move, pull_up, extract_interface. Which are served depends on the
daemon's backends.

## Card sizes

From `internal/mcp/tools/testdata/sizes.txt` (a test fixture; \* is on the default list):

| Tool | Card bytes | | Tool | Card bytes |
|---|---|---|---|---|
| skill\* | 285 | | why | 255 |
| status | 190 | | outdated | 339 |
| cancel | 306 | | update | 653 |
| bind | 175 | | graph | 317 |
| project | 265 | | deps\* | 555 |
| history | 640 | | workspace | 292 |
| flaky | 450 | | config | 290 |
| slowest | 502 | | toolchain | 526 |
| diagnostics\* | 273 | | usages\* | 717 |
| details | 762 | | rename\* | 711 |
| build\* | 650 | | query | 367 |
| run | 984 | | read | 427 |
| publish | 581 | | find | 438 |
| delete | 517 | | move | 645 |
| pull_up | 530 | | extract_interface | 741 |

The default `tools/list` is 3,208 bytes (3,088 pinned); every tool together 14,424 bytes. As the
fixture wires jkd (26 tools), all of them are 11,751 bytes and the instructions 958 bytes (924
pinned).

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
