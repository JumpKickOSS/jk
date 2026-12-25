# JumpKick

Two products, one engine, one binary (`jk`):

- **JumpKick** (the *workbench*) is for coding agents and the people who direct them. A resident
  daemon, `jkd`, builds and tests your project, keeps a code graph of it, and serves both over MCP:
  an agent builds, reads a short verdict, edits, and builds again. For each ecosystem a *harness*
  drives that ecosystem's own tool (`go` for Go, JumpKick Java for the JVM, npm and its kin for
  Node, Maven or Gradle for a build that keeps them).
- **JumpKick Java** is the build tool for the JVM: an action cache, incremental compiles, test
  selection, toolchains, dependency locking, packaging and publishing. It is the native tool the
  workbench's Java harness drives, and reads `jk.toml` with a `[java]` table.

The neutral verbs (`build`, `test`, `run`, `code`, `agents`, `mcp`, …) are always there; the Java
verbs (`add`, `publish`, `install`, `native`, …) appear in a project whose `jk.toml` has `[java]`.
A Go module needs no `jk.toml`.

## State

The current release is 0.74.1: install it with the installers, Homebrew or Scoop
([`docs/user/install.md`](docs/user/install.md)), or build from source (below). What works today:

- Go: build and test through `go` with jkd's cache (`GOCACHEPROG`), exact graph facts from
  `go/packages`.
- Java, Kotlin and Groovy (and Scala compiles and tests): builds, tests with selection, the lock,
  packaging, publish, exact graph facts across the three languages, through the Java harness
  (`packs/java`), whose JVM side is the earlier Java-only jk's engine used as a library.
- A Maven or Gradle build with no `jk.toml`: `jk build` and `jk test` through its own wrapper or
  installed tool (`packs/maven`, `packs/gradle`); Android is refused.
- TypeScript and JavaScript (`packs/node`): npm, pnpm, Yarn and Bun installs, build and test
  scripts, a warm type-check, exact graph facts from the project's own TypeScript, Vue components.
- SQL (`packs/sql`): PostgreSQL schemas and migrations, read by PostgreSQL's own parser, as graph
  anchors for tables and columns.
- The code graph (`jk code`, the MCP tools) with an outline tier for other file types, rename and
  safe delete proven by rebuilding, the agent verdict, the dashboard, agent-host wiring
  (`jk agents`).
- CI (`.github/workflows/ci.yml`): the checks on Linux on every push; daily, the checks on macOS
  and Windows, the end-to-end suite on all three, the Java pack's suites on Linux. 0.74.1 was green
  there on Linux and Windows, its macOS part run by hand; it installed from a clean home and built a
  new Java project on Linux, macOS arm64 and Windows (`docs/plan.md`, Status).

What is not done or not proven: Python and later languages; Scala's exact graph facts and refactoring;
an SQL agent tool, SQL linked from code, and exact parsing of other SQL dialects
(`docs/user/sql.md`); verbs past build and test on a Maven or Gradle build; the self-host build
and performance gate in CI, which has no runner for them (the budgets in `e2e/perf-budgets.toml`
are held on Linux only, and the self-host build ran on macOS and Windows once, `e2e/BENCH.md`,
"Branch `ports2`"); macOS on amd64 and Windows and Linux on arm64 natively. Parity with the
Java-only jk is partial (`docs/parity.md`); the scoreboard against it still has losses
(`e2e/BENCH.md`, `docs/roadmap.md`). `docs/roadmap.md` is the order of work.

## Build from source

```
go build -o <dir>/ ./cmd/jk
```

One executable: the client, the daemon it starts (`jk daemon run`) and the Go cache helper (`jk
gocacheprog`). That is enough for Go projects. For Java, build the harness's JVM side once from `packs/java/jvm`:

```
JK_PACK_BUILD_HOME=/var/tmp/jk-pack-build packs/java/assemble.sh
```

It downloads the released jk that `packs/java/build-jk.sha256` pins into that private directory,
checks it against the SHA-256 digests there, and fetches the Java dependencies
from Maven Central; it needs a JDK 25 (or lets jk install one) and never writes your `~/.jk` or
`~/.m2`. Point jkd at the result with `JK_PACKS=<this repo>/packs`.

## Where to read

- [`docs/user/`](docs/user/README.md): the user documentation, each page ending with what is missing.
- [`docs/roadmap.md`](docs/roadmap.md): decisions and the order of work.
- [`docs/parity.md`](docs/parity.md): feature parity with the Java-only jk, row by row.
- [`e2e/BENCH.md`](e2e/BENCH.md): every measurement, with the load beside it.
- [`docs/plan.md`](docs/plan.md): the design; its Status section is what exists.
- `CONTRIBUTING.md`, `AGENTS.md`, `SECURITY.md`.

## Layout

| Path | What |
|---|---|
| `cmd/` | `jk`, the one executable: the client, and the daemon (`internal/daemoncmd`) and Go cache helper as its roles |
| `internal/` | The language-neutral core: daemon, pipeline, cache, scheduler, graph, MCP, HTTP |
| `protocol/` | The contracts every harness speaks, with JSON Schemas |
| `packs/` | The harnesses beside Go's: `java/` (`jvm/` its Java source), `node/`, `sql/`, `maven/`, `gradle/` |
| `web/` | The dashboard |
| `e2e/` | Tests driving the real binaries |

The Java-only jk this grew from is frozen as `JumpKickOSS/jk-java`.

## Licence

Apache-2.0 (`LICENSE`, `NOTICE`, `THIRD_PARTY_NOTICES.md`).
