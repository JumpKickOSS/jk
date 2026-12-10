# JumpKick

Two products, one engine, one binary (`jk`):

- **JumpKick** (the *workbench*) is for coding agents and the people who direct them. A resident
  daemon, `jkd`, builds and tests your project, keeps a code graph of it, and serves both over MCP:
  an agent builds, reads a short verdict, edits, and builds again. For each ecosystem a *harness*
  drives that ecosystem's own tool (`go` for Go, JumpKick Java for the JVM).
- **JumpKick Java** is the build tool for the JVM: an action cache, incremental compiles, test
  selection, toolchains, dependency locking, packaging and publishing. It is the native tool the
  workbench's Java harness drives, and reads `jk.toml` with a `[java]` table.

The neutral verbs (`build`, `test`, `run`, `code`, `agents`, `mcp`, …) are always there; the Java
verbs (`add`, `publish`, `install`, `native`, …) appear in a project whose `jk.toml` has `[java]`.
A Go module needs no `jk.toml`.

## State

The current release is 0.71.1: install it with the installers, Homebrew or Scoop
([`docs/user/install.md`](docs/user/install.md)), or build from source (below). What works today,
run on Linux:

- Go: build and test through `go` with jkd's cache (`GOCACHEPROG`), exact graph facts from
  `go/packages`.
- Java, Kotlin and Groovy (and Scala compiles and tests): builds, tests with selection, the lock,
  packaging, publish, exact graph facts across the three languages, through the Java harness
  (`packs/java`), whose JVM side is the earlier Java-only jk's engine used as a library.
- The code graph (`jk code`, the MCP tools), rename and safe delete proven by rebuilding, the agent
  verdict, the dashboard, agent-host wiring (`jk agents`).

What is not done or not proven: TypeScript, SQL, Python and later languages; driving an unmodified
Maven or Gradle build; CI has never run on GitHub; macOS and Windows have passed the checks once,
not the self-host build; parity with the Java-only jk is partial (`docs/parity.md`); the scoreboard
against it still has losses (`e2e/BENCH.md`). `docs/roadmap.md` is the order of work and its last
section the state against the first-release list.

## Build from source

```
go build -o <dir>/ ./cmd/jk
```

One executable: the client, the daemon it starts (`jk daemon run`) and the Go cache helper (`jk
gocacheprog`). That is enough for Go projects. For Java, build the harness's JVM side once from `packs/java/jvm`:

```
JK_PACK_BUILD_HOME=/var/tmp/jk-pack-build packs/java/assemble.sh
```

It downloads the released Java jk 0.60.0 into that private directory, checks it against the
SHA-256 digests in `packs/java/jvm/.jk/ci/ci-bootstrap.sha256`, and fetches the Java dependencies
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
| `packs/java/` | The Java harness: descriptor, build scripts, Go tests; `jvm/` its Java source |
| `web/` | The dashboard |
| `e2e/` | Tests driving the real binaries |

The Java-only jk this grew from is frozen as `JumpKickOSS/jk-java`.

## Licence

Apache-2.0 (`LICENSE`, `NOTICE`, `THIRD_PARTY_NOTICES.md`).
