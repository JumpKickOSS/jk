# JumpKick user documentation

These pages describe what the code in this repository does today. Each page ends with
**What is missing**: the gaps found in the code, `docs/plan.md` (Status) and `docs/parity.md`.
The current release is 0.71.0; [install.md](install.md) says how to install it.

## Two products, one engine

**JumpKick** (the *workbench*) is for coding agents and the people who direct them. A resident
daemon, `jkd`, builds and tests your project, keeps a code graph of it, and serves both to agents
over MCP. An agent runs build, reads a short verdict, edits, and builds again. For each ecosystem a
*harness* drives that ecosystem's own tool: for Go it drives `go` (through `GOCACHEPROG`); for the
JVM it drives JumpKick Java. Start at [workbench.md](workbench.md).

**JumpKick Java** is a build tool for the JVM: an action cache, incremental compiles, test
selection, toolchains, dependency locking, packaging and publishing. For Java it is the native tool
that the workbench's harness drives. It reads `jk.toml` with a `[java]` table. Start at
[java/README.md](java/README.md).

Both are the same `jk` binary and the same daemon. The neutral verbs (`build`, `test`, `run`,
`code`, `agents`, `mcp`, …) are always listed. The Java verbs (`add`, `publish`, `install`,
`native`, …) are listed in `jk --help` only inside a project whose `jk.toml` writes `[java]`.

## Vocabulary

| Word | Meaning |
|---|---|
| workbench | The agent-facing product: daemon, graph, MCP, verify loop |
| harness | The piece that knows one ecosystem and drives its native tool. The code calls it a *pack* (`packs/`, `pack.json`) |
| native tool | What a harness drives: `go`, and for the JVM, JumpKick Java |
| `jk` | The client binary. Every verb talks to the daemon |
| `jkd` | The daemon. One per jk home (`$JK_HOME`, default `~/.jk`); the first `jk` command starts it |
| member, workspace | A project directory, and a root `jk.toml` that lists members |
| verdict | The short build report an agent reads (see [agent-loop.md](agent-loop.md)) |
| tier | How a graph fact is known: `exact` (a type checker) or `syntactic` (a parser) |

## Pages

Workbench:
- [workbench.md](workbench.md): what it is
- [install.md](install.md): install and `jk self`
- [agent-loop.md](agent-loop.md): build, verdict, edit, build
- [graph.md](graph.md): `jk code` and the graph tools
- [sql.md](sql.md): SQL schemas and migrations as graph anchors
- [mcp.md](mcp.md): the MCP server and its tools
- [agents.md](agents.md): `jk agents` and the hook
- [remote-cache.md](remote-cache.md): sharing step results between machines, and what never leaves yours
- [dev.md](dev.md): `jk dev`: the program, its `[dev.sidecars]`, a rebuild and restart on every change

JumpKick Java:
- [java/README.md](java/README.md): the build tool
- [java/manifest.md](java/manifest.md): `jk.toml` with `[java]`
- [java/dependencies.md](java/dependencies.md): add, remove, lock, why, outdated, update
- [java/tests.md](java/tests.md): test selection, suites, flaky tests
- [java/packaging.md](java/packaging.md): install, publish, assemble, native, image, release
- [java/plugins.md](java/plugins.md): build plugins: declaring, trusting (`jk trust plugin`), writing one
- [java/migrating.md](java/migrating.md): a project of the Java jk (0.60 and earlier): `jk migrate`, what is one-way, your `~/.jk`

## What is missing

- Pages describe the code on `main`, which can be ahead of the latest release (`CHANGELOG.md`).
- Supported languages today: Go (harness in this repository) and Java, Kotlin, Groovy and Scala
  (the Java harness, whose JVM code is in `packs/java/jvm`). TypeScript, SQL, Python and the rest are planned (`docs/roadmap.md`).
- Driving an unmodified Maven or Gradle build is not done; Java goes through JumpKick Java only.
- Nothing has been run on macOS or Windows. Those builds pass `go vet` only.
