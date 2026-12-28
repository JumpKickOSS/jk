# JumpKick: the workbench for coding agents and JumpKick Java, in Go

This repository holds JumpKick's client (`jk`, `jkx`) and daemon (`jkd`) in Go, the protocol
contracts every language pack speaks, and the packs: the Go pack built in, and the Java pack in
`packs/java`, whose JVM side is Java source in `packs/java/jvm`. The order of work is
`docs/roadmap.md`; the design is `docs/plan.md` (its Status section is the truth about what
exists); read both before changing anything.

The Java-only jk this replaces is frozen as `JumpKickOSS/jk-java`, checked out at
`~/src/oss/jk-java`. It is a **read-only reference**: read it to learn what a behaviour is and why
(its tests and comments record a year of fixes), never edit it and never build the pack from it. The Java the pack needs (43 modules cut on 2026-11-29 from branch
`wip/pack-host`, `docs/design/cutover.md`; 49 by 2026-12-09, then cut to the 46 the pack host
reaches) now lives here, in `packs/java/jvm`, and changes here.

## Rules

1. **Clean design.** Read the Java source to learn what the behaviour is and why (its tests and
   comments record a year of fixes). Then write idiomatic Go to the target design in
   `docs/plan.md`. Do not transliterate classes.
2. **No language words in the core.** Nothing under `internal/` or `cmd/` names Java, the JVM,
   Maven, a classpath or a JDK, except as one value of a neutral field in a test fixture. A
   toolchain is `toolchain:<kind>:<identity>`. A step kind is an open namespaced string
   (`java:compile`). A test is a container path and a case. In `jk.toml` the top level holds only
   what every language has; a pack's settings live under its own table, named for the pack
   (`[java]`, `[java.test]`, `[workspace.java]`), and the core keeps no list of a pack's keys
   (`docs/manifest.md`).
3. **No backwards compatibility before 1.0.** See "Before 1.0: no backwards compatibility" below.
   It is an anti-goal, not a preference, and it outranks every other habit of care.
4. **Dependencies.** Standard library first. Already in `go.mod`: `golang.org/x/sys`,
   `golang.org/x/term`, `github.com/santhosh-tekuri/jsonschema/v6`, and the ones listed under Checks. No cgo. Do not add a
   dependency or edit `go.mod`/`go.sum`; if one is needed, say so in your report.
5. **Platforms.** Linux, macOS and Windows. Platform code goes in `_unix.go` / `_windows.go`
   files behind one interface. `GOOS=windows go vet ./<pkg>/...` and `GOOS=darwin` must pass.
   On Windows no process jk starts may open a console window: start every process with
   `internal/proc` (`Command`, `CommandContext`, `Start`, `Detach`), never `os/exec` or creation
   flags of your own (`TestEveryLaunchIsHere` refuses it; `internal/proc/console.go` says why).
6. **Tests.** Every package has table-driven tests. Behaviour ported from Java carries the cases
   its Java tests cover. Tests use `t.TempDir()`, never a real home directory, and no network.
   Nothing exists for a test alone: `scripts/ci/deadcode` refuses a new Go function no executable
   reaches, and its allow list only shrinks.
7. **Scratch space** is `/var/tmp`, never `/tmp`: one folder a task, `/var/tmp/jk/<who>-<what>/`,
   removed when the task ends. **The three-day rule**: a home, cache, seed or build folder there goes
   three days after its last use, unless renewed on that host. What you still need, renew
   (`scripts/dev/scratch.sh keep <path> --why "..."`, three days at most; only the owner writes a
   longer date); never renew what you are done with. `scripts/dev/scratch.sh` lists what a sweep
   would delete and why. An agent never runs `sweep` and never installs a timer for it: the owner does.
   Go's build cache has no size limit of its own: `scratch.sh gocache` holds it to 40 GiB, the gate
   runs it, and anyone may.
8. **Git.** Never add agent attribution to commits. Stage explicit paths.
9. **Homes and credentials.** Every `jk`, `jkd`, pack host, worker or JVM you start runs with
   `JK_HOME` (and `HOME`, `user.home`, `GRADLE_USER_HOME`, the store and Maven repository) set to a
   private directory under `/var/tmp`. Never let one write the owner's `~/.jk`, `~/.jk/store`,
   `~/.m2`, `~/.gradle`, `~/.gitconfig` or `~/.config/gh`; the e2e helpers refuse it, do not weaken
   them. Set `JK_FORGE_CLI=0` (otherwise `gh auth token` hands the real token to a child). Never
   run an auth or login command, never print or copy a credential, and never commit a key, token
   or a path under someone's home.
10. **Building the Java pack.** `JK_PACK_BUILD_HOME=/var/tmp/<yours>/buildhome packs/java/assemble.sh`:
    it builds `packs/java/jvm` with the released jk that `packs/java/build-jk.sha256` pins,
    downloaded into that private home (`packs/java/build-home.sh`). That release writes
    `packs/java/jvm/jk-lock.toml` and the guards' baselines; a jk built from this tree never does
    (its project form may be one the release does not read). On a shared machine pass `JK_PACK_SEED_M2=<a seeded Maven repository>` to stay off Maven Central's
    quota. Copy `packs/java/lib`, `plugins/` and `describe.json` (git-ignored) into a new
    worktree, or the Java tests skip. A full-tree build or self-host test takes
    `flock /var/tmp/jkd-selfhost.lock` around `go test`, never around a daemon left running.

11. **An error is not "not there".** Only the error that says so (`fs.ErrNotExist`,
    `NoSuchFileException`) means a thing is absent; any other is returned or said. Example:
    `b, err := os.ReadFile(lock); if err != nil { return nil }` takes a lock it may not read for no
    lock and resolves anew; write `if errors.Is(err, fs.ErrNotExist) { return nil, nil }`, then
    `if err != nil { return nil, err }`.

## Before 1.0: no backwards compatibility

jk is before 1.0 and its owner is its only user. **Backwards compatibility is an explicit
anti-goal.** A breaking change is wanted whenever it gives a cleaner design or cleaner code. The
best design wins over every installed home, project, lock and script that exists today.

Forbidden, with no exceptions, not "for now" and not "to be safe":

- **No shims, adapters, deprecated aliases or re-exports.** Rename or delete a symbol, package,
  file, verb, flag, environment variable, `jk.toml` key, MCP tool or HTTP route outright, and
  change every caller.
- **No reading of anything an earlier jk wrote.** Lock files, the store, the journal, action
  records, the graph, caches, `config.toml`, state files, wire messages: change the format in
  place. No version field, no dual parse, no old key or old name accepted, no silent migration,
  no "move the old one aside". An older file fails with a plain error, or is ignored and rebuilt
  when it is a cache.
- **No upgrade paths between jk versions.** Nothing answers an earlier release's pins, layouts or
  defaults; no record of what earlier releases shipped; no test that an earlier release's project
  or home still works.
- **No shallow renames.** When a term changes, it changes in the whole stack: files and
  directories, packages, types, keys, contracts, the Java pack, tests, fixtures and docs.
- **No promises in prose.** Docs, the changelog and release notes never say an older project,
  home or lock keeps working.

When a change breaks existing state (`~/.jk`, a project's `jk-lock.toml` or `jk-guards.toml`, an
installed binary), make the clean break and say in your report what to delete or regenerate
("delete `~/.jk`", "run `jk lock`"). The changelog says the same in one line.

Do not ask whether to keep a fallback, a migration or an alias: the answer is no. If you find
yourself writing "existing users", "older homes", "so nothing breaks" or "for compatibility",
stop and delete instead. Compatibility code found in the tree is a defect: remove it, or file a
ticket naming it.

What this does not forbid, because it is the product and not compatibility with jk's own past:
importing another tool's project (Maven, Gradle), reading the ecosystem's formats (POMs, Maven
repositories, `package.json`), and the installer and `jk self update` fetching, verifying and
swapping in a release.

One exception, the owner's: two jk versions may share a home (CI runs the release a project's form
chooses beside the installed one). Neither reads the other's records and neither deletes them while
they are in use. The code it covers, and no more: the record format in an action's key
(`internal/action/key.go`, `Build`), the prune that leaves another version's record and the blobs it
spells until it is unused for three days (`internal/action/prune.go`, `otherFormat` and
`spelledDigests`), and a kept file's name (`internal/pack/keep.go`, `keepName`).

## Output: three audiences

Every fact a run produces has one home by its audience; follow this when you emit or render one.

1. **A person at a terminal (ANSI)** sees errors, warnings and notices, and nothing on success
   but the settle line and its animation. No telemetry, no lectures about verbs they did not run.
2. **A person reading plain output** (`--no-ansi`, pipes, CI logs) sees the same facts, plus terse
   `jk:` milestones of at most 80 columns where there is no animation.
3. **Agents** (`-O jsonl`, the details transcript, `jk-results.md`, MCP) get everything, whatever
   the flags. A change that drops a fact from these channels is a defect: prove with a test that
   it is still there.

Severities: `error`, the verb failed; `warning`, the person must act; `notice`, the verb's answer
or what the person asked for (shown quietly); `info`, operational (a person sees it under `-v`).
A `Note` is operational (`-v` only) unless its kind says otherwise: `result`, the verb's answer
(shown); `network`, a registry's rate limits (shown when the run failed). A note the person must
act on is a warning diagnostic instead. The gate is `internal/tui` (`humanSees`, `heldNotes`);
emitters choose the severity and kind, never the renderer's mode.

A verb that runs no job prints through its `tui.Console`: `Out` for its answer, `Hint` for a note
(one `  note:` line within 78 columns, `tui.HintFits`; `-q` drops it), `Warn` for what the person
must act on, `Fail` for the failure, `Diagnostic` for a diagnostic (the same gate). Under `-O
jsonl` the console turns each into a record on stdout and stderr stays empty; never write to
stderr around it. A remedy in an error stays whole; a lecture is cut to a hint or to the docs.

Tests hold this: `cmd/jk`'s `TestNoRawHumanOutput` fails on a write to a stream past the console
(a payload a script reads is listed in `rawWrites` with its reason), `TestHumanCopyFitsAHint`
measures every hint, result note and `…Note`/`…Hint` constant, the e2e goldens
(`e2e/testdata/golden`, changed only with `-update-output-goldens`) pin what a person sees (ANSI,
plain, quiet) with the `-O jsonl` records of the same runs asserted field by field beside them,
and `TestJavaQuietPassingBuild` pins a real build in the three modes.

## Performance budgets

The budgets in `e2e/perf-budgets.toml` are limits. Staying inside them is part of done for any
change on the build path (`scripts/ci/affected.sh` names the paths; the merge gate's `perf` stage
runs for them). To see the table on a branch: `scripts/ci/selfhost-perf.sh` on a quiet machine,
the tree committed.

An agent over a limit first gets back under it. If the feature is worth the cost, it argues for a
raise on its ticket: alternated before/after measurements, what it tried, and the limit it
proposes. Only the owner approves a raise, and the agent never merges one itself. A raise or a
tightening is its own commit touching only the budgets file (and `e2e/BENCH.md`), its `set` reason
dated and naming the feature and its measured cost, or the series; `perfgate -moves` in
`checks.sh` holds this. Limits are tightened when a series shows 15% or more of room. Windows and
macOS have no performance limits yet.

## Layout

| Path | What |
|---|---|
| `protocol/` | The three contracts: Go types and the method registry (package `protocol`, stdlib only); `schema/` JSON Schema 2020-12 (embedded, package `protocol/schema`); `validate/`; `graphwire/` (graph fragments on the wire); `conformance/` recorded `.jsonl` transcripts; `asyncapi.json` (generated) |
| `cmd/jk` | The one executable. The client: every verb (build, test, run, history, results, details, flaky, slowest, status, daemon, doctor, config, env, completion, mcp, web, code), rendering in the three output modes, the stdio MCP relay (`internal/mcpbridge`); before any of that, `main` hands the roles that are not the client to their packages: `jk daemon run`, `supervise`, `graph-parse` and `jk gocacheprog` |
| `internal/daemoncmd` | The daemon process (`jk daemon run`, what a client spawns and a service runs): pipeline services, then `internal/front` (`--no-http`, `--http-addr`); `jk daemon supervise` (Task Scheduler) and `jk daemon graph-parse` |
| `internal/gopack/cacheprog` | The `GOCACHEPROG` helper sharing jkd's CAS (`jk gocacheprog`) |
| `internal/rpc` | Newline-delimited JSON-RPC 2.0: framing, multiplexed connection, cancellation |
| `internal/transport` | `Listen` / `Dial` over a Unix socket (loopback TCP + token on Windows), daemon paths (socket, tokens, log), discovery and spawn, `WriteOwnerOnly` (0600; a protected DACL on Windows) |
| `internal/daemon` | The daemon: sessions, job registry, event fan-out, drain, the history and graph families, the in-process face the fronts use (`local.go`) |
| `internal/front` | What jkd serves beside its socket: the HTTP API and dashboard (`internal/httpapi`, `web/`), MCP at `/mcp` (`internal/mcp`), their backends over daemon, pipeline, journal and graph; the graph service and the anchors push |
| `internal/httpapi` | REST routes, SSE streams, security gates, static serving (`ROUTES.md`) |
| `internal/mcp`, `internal/mcp/tools` | The MCP server (protocol, sessions, HTTP and stdio transports) and the one neutral tool list |
| `web/` | The dashboard: a Solid 2 application (`src/`), a jk workspace member built into `dist/`, which the executable embeds; its tests in a real browser (`e2e/`); its rules: `web/AGENTS.md` |
| `internal/pipeline` | The build pipeline: workspace → members → plan through the packs → one scheduler → events, journal, outcome; project/info; status figures; toolchain listing; the graph service's Source |
| `internal/pack` | The daemon's side of the pack and worker contracts: hosts, plan to action graph, execution through the cache |
| `internal/gopack` | The Go pack (intercept depth); `gograph` its exact graph extractor on `go/packages` |
| `internal/journal` | Build records, results file, details transcript, histories, the agent report (`AgentVerdict`, `AgentProblems`) |
| `internal/cas`, `internal/action` | Content-addressed store; action records, keys, action cache |
| `internal/bundle` | Many small files kept as few blobs of the store: where a run of them ends, their index, laying them down again |
| `internal/sched`, `internal/proc` | Action DAG scheduler; process launch, leases, containment, admission |
| `internal/toolchain` | Toolchain store: discover, pin, download, verify, install |
| `internal/workspace` | `jk.toml` (format: `docs/manifest.md`), workspace and member discovery, configuration layers |
| `internal/graph` | Code graph: ids, spans, nodes, edges, grades, fragments, linker, snapshot; `query` (usages, find, outline, impact), `textuse` (names in strings), `extract/syntactic` (tree-sitter), `extract/envconfig` (env and config anchors), `extract/outline` (the outline tier: the file formats' scanners), `extract/templates` (template expressions' member names) |
| `internal/srctree` | A project's files as jk shows them: the ignore files' rules, and the read-only, root-confined tree the file routes serve |
| `internal/graphsvc` | The graph per workspace in jkd: walk, CAS-cached fragments, exact passes through the packs, snapshot, incremental refresh |
| `internal/graphapi` | The `graph/*` client methods over a graph (query results in wire form) |
| `internal/image` | Container images: layers, configuration, archives, the registry client and its logins, held bases (`docs/design/images.md`); knows no language and no manifest |
| `internal/anchors` | What a hand edit left under an old name: the stale record and the lines a passing verdict ends with |
| `internal/term`, `internal/tui`, `internal/cli/args`, `internal/cli/output` | Terminal layer; rendering of job events; argument parsing and dispatch; output-mode selection |
| `packs/` | Out-of-process language packs as jkd loads them (`--packs`, `$JK_PACKS`, `<home>/packs`): `packs/java` (descriptor, `assemble.sh` and `build-home.sh`, contract tests) |
| `packs/node` | The node pack, hosted in jkd as the Go pack is: npm's install, build and test scripts as keyed actions on a Node from discovery or jk's store (catalog from nodejs.org's index), JUnit reports, `jk run` of Node servers; the first slice of the TypeScript/JavaScript harness (`docs/design/typescript.md`) |
| `packs/java/jvm` | The Java pack's JVM source: the 44 modules of the Java-only jk the pack host reaches, at their old relative paths (`server/pack-host` is the host and workers), and `plugins/transformer`, written here; root `jk.toml` and `jk-lock.toml`, guards and baselines; built by the released jk `packs/java/build-jk.sha256` pins, no `.go` file in it |
| `scripts/dev` | Tools for whoever works on jk: `scratch.sh`, the three-day rule for `/var/tmp` (rule 7) |
| `e2e` | Go tests driving the real `jk` binary, client and daemon (fixtures, this repository; `BENCH.md`) |
| `docs/spikes/` | Measured answers to the open questions in the plan |

## Checks

```
gofmt -l .            # prints nothing
go vet ./...
go test ./...
GOOS=windows go vet ./... && GOOS=darwin go vet ./...
```

Also in `go.mod`: `github.com/pelletier/go-toml/v2`, `golang.org/x/tools` (`go/packages` for the
Go pack's exact facts), `github.com/odvcencio/gotreesitter` (import grammar packages one by one; see
`docs/spikes/tree-sitter.md`), `github.com/google/go-containerregistry` (image references, manifests and configurations for
`internal/image`: `name`, `v1` and `v1/types` only; its `remote` and `authn` bring the Docker CLI's
packages), `github.com/ulikunitz/xz` (`.tar.xz` toolchain archives, registered
in `internal/toolchain`; the SQL harness's compressed WebAssembly module),
`github.com/tetratelabs/wazero` (runs PostgreSQL's parser as WebAssembly in `packs/sql/pgwasm`).

`protocol/` is shared. Change it only where your own contract needs it, keep the change small,
regenerate `protocol/asyncapi.json` (`go run ./protocol/cmd/asyncapi`), and leave
`go test ./protocol/...` green. Read `protocol/README.md` first: its numbered design decisions bind
every package.
