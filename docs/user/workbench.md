# The workbench

JumpKick the workbench is four things around one daemon.

## The daemon

`jkd` runs in the background, one per jk home (`$JK_HOME`, default `~/.jk`). The first `jk`
command starts it. It holds the jobs, the build journal, a content-addressed cache with an action
cache, the toolchain store and the code graph. Every `jk` verb is a request to it.

- `jk status` (or `jk daemon status`): the daemon, its jobs, memory and endpoints.
- `jk daemon stop` waits for jobs; `--now` cancels them. `jk daemon restart`.
- The log is `<home>/daemon/jkd.log`. `jk doctor` checks the install.
- A private `JK_HOME` gives a sandbox its own daemon, cache and store.
- Besides its socket, jkd serves HTTP on loopback: a dashboard (`jk web`), a REST API and MCP at
  `/mcp`. `[daemon] http = false` in `<home>/config.toml`, `jkd --no-http` or `JK_HTTP=0` turn it
  off.

## The verify loop

`jk build` and `jk test` (MCP `build()`) plan the workspace through its harnesses, run every action
through one scheduler and the cache, and answer with a verdict. An action whose inputs did not
change is restored, not run again. `-F` / `-r` redo every action. `jk explain` says why each step
of a run ran. `jk verify` rebuilds a scratch copy from scratch and compares the packaged outputs by
digest. See [agent-loop.md](agent-loop.md).

## The code graph

The daemon keeps a graph of declarations, references and anchors (names such as environment
variables that code and config share). Every answer states its tier and whether it is complete.
See [graph.md](graph.md).

## MCP

The daemon serves the build, the graph and refactorings as MCP tools. `jk mcp` relays an agent's
stdio to it. `jk agents` writes each agent's configuration. See [mcp.md](mcp.md) and
[agents.md](agents.md).

## Harnesses

A harness knows one ecosystem. jkd finds them in `jkd --packs <dir>`, `$JK_PACKS`, then
`<home>/packs`; each is a directory with a `pack.json`.

| Harness | Native tool | Depth today |
|---|---|---|
| Go (`internal/gopack`, built in) | `go` | Builds and tests through `go` with `GOCACHEPROG` into jkd's cache; exact graph facts from `go/packages`. A directory with only `go.mod` needs no `jk.toml` (`e2e/build_test.go`, `TestTinyBuild`) |
| Java (`packs/java`) | JumpKick Java | Full depth: jk's own compiler, test runner and packaging in a JVM host. See [java/README.md](java/README.md) |

A Go-only workspace never starts a JVM (`TestGoOnlyStartsNoJVM`). Java and Go members build in one
action graph.

## Around the build

`jk watch build|test|run` reruns on change. `jk run` builds and starts the program with the
terminal attached. `jk history`, `results`, `details`, `slowest`, `stats` and `flaky` read the
journal. `jk clean`, `cache`, `storage`, `jobs`, `cancel`, `selective`, `tasks`, `toolchain` and
`wrapper` handle the rest. Run `jk <verb> --help` for flags.

## What is missing

- Only Go and the JVM have harnesses. TypeScript/JavaScript and SQL are the next phase; Python
  after that (`docs/roadmap.md`).
- The IntelliJ and VS Code clients are not served by jkd (`docs/plan.md`, Phase 1).
- Dashboard screens still answered "not served" (501): Console and Sessions, Activity, the
  notices bell, the files pane and viewer, the new-project wizard (`internal/httpapi/ROUTES.md`).
- `jk explain` covers past runs only; the forecast (what would run) is not done.
- `jkx` / `jk tool run` is not available. `jk dev` is absent. `-p/--profile` is sent but no
  harness applies a profile yet. `-M` is accepted and ignored.
- `--offline` does not turn the remote cache tier off. Lock pins from `jk toolchain pin` do not
  reach Go members.
- The core does not read the `[release]`, `[graph]`, `[run]` or `[dev]` lanes of `jk.toml` yet.
- Latency targets were measured only on a small Go module, not a large tree. jkd's memory with a
  graph loaded misses its 200 MiB target in most windows (`e2e/BENCH.md`, "Not met").
