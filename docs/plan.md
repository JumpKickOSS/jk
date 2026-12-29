# JumpKick polyglot plan: Go client, Go daemon, language packs, a graph for every language

2026-11-26. Code surveyed at `main@27b3219738` (0.61.0). Builds on `~/src/jk-polyglot-analysis.md`
(2026-11-15), whose language-by-language reasoning (observe / intercept / own) still holds and is
not repeated here. Statements about other ecosystems that I could not confirm today are marked
*(unverified)*.

---

## 1. Decisions

Owner, 2026-11-26:

| # | Decision |
|---|---|
| D1 | **The split happens now. 1.0 is the polyglot core**: a Go `jk`, a Go `jkd`, and Java as language pack number one. Java is still the only language at full depth at 1.0. This replaces the 2026-11-15 decisions "nothing but Java before 1.0" and "rewrite deferred" (epic JK-H9F30's non-goals). |
| D2 | Client and core daemon are **reimplemented in Go**. |
| D3 | Exact graph facts for Java and C# are **compiler-hosted** (javac, Roslyn) in each language's own process, over jk's protocol. Not LSP. Store, linker, query and refactoring engine are Go. |
| D4 | **Go is the second language**, at intercept depth. jk's own repository becomes the first polyglot workspace. |

Mine, made so the plan can proceed; each is cheap to reverse before the phase that depends on it:

| # | Decision | Reverse by |
|---|---|---|
| D5 | Migration is **clean design, staged cutover** (section 3). | start of phase 2 |
| D6 | The protocols stay **newline-delimited JSON over pipes and local sockets**. No WebSockets. | — |
| D7 | Messages are described in **JSON Schema 2020-12**, with an AsyncAPI 3 document generated over them for reading. The envelope becomes **JSON-RPC 2.0** if the phase 0 measurement allows (section 5). | end of phase 0 |
| D8 | **One MCP server, one tool list**, language-neutral names. Packs supply capabilities behind the tools, never tools of their own. | — |
| D9 | Other languages keep the depths already chosen: TypeScript delegates install to npm/pnpm/bun and the lockfile stays theirs; Go, Rust and C/C++ intercept; C# owns SDK-style projects. jk writes its own installer or resolver for an ecosystem only after a scoreboard shows it winning. | per language |
| D10 | Owner, 2026-11-26: the Go client, daemon and protocol contracts live in a **new repository, `~/src/oss/jkd`** (module `jumpkick.build/jkd`). The Java modules stay in `~/src/oss/jk` and become the Java pack. Superseded 2026-11-28 by roadmap decision 2 (`docs/roadmap.md`, `docs/design/cutover.md`): this tree is the new `JumpKickOSS/jk`, module `jumpkick.build/jk`, with the Java the pack needs in `packs/java/jvm`; the Java-only jk is frozen as `jk-java`. | — |

On Go rather than Rust (the earlier analysis leaned Rust for the kernel): Go is now the better
choice for a reason that analysis did not weigh. Two of the four target type checkers are Go
libraries (`go/types`, and the TypeScript 7 compiler), so their graph extractors can run inside
`jkd` with no helper process. (Corrected 2026-11-29: the TypeScript 7 compiler keeps its packages
under `internal/` and cannot be linked; it runs as a process behind its API,
`docs/design/typescript.md`.)

---

## 2. Where the code stands

About 366k lines of main Java in the engine and its libraries, 88k in the client, 25k in
`shared/client-io`, 29k in the graph (`shared/code-graph` + `plugins/graph`).

| Area | Fact | Consequence |
|---|---|---|
| Engine neutrality | By a text heuristic: 31% neutral (~114k), 27% mixed (~98k), 42% JVM (~154k). Neutral: `engine/http` (20k, of which MCP 9.4k), `journal` 11k, `verbs`, `jobs`, sessions, election, containment. JVM: `compile`, `test`, most of `runtime` (58k), `server/io`, `server/resolver`, `server/toolchain` (Maven and Gradle import), `toolchain-jdk`. | The Go core replaces roughly the neutral third plus the neutral half of the mixed third. The JVM 42% stays Java and becomes the Java pack. |
| Plan assembly | `CorePlan.build` adds `parseBuild`, `syncDeps`, `ensureJdk` to every module before it branches to Node (`runtime/CorePlan.java:68-74`). `ModuleShape` is a record of JVM language flags. `BuildPlan` and `Task` are generic. | The DAG types carry over as a design; the planner is the pack's. |
| Cache | `ActionRecordText` names no language and readers skip unknown lines. `StepKinds` are already open namespaced strings (`java:compile`, `node:*`). `ActionKey.forArtifact` is the one generic key; `forJavac`/`forKotlinc`/`forGroovyc` are pack logic. `CacheBackend.Accept` is keyed on `toolchain:jdk:`. Target platform is recorded but never part of the key. | The record format is close to final. Keys need a generic toolchain token and an optional target dimension. |
| Resolver | `PackageSource` takes string ids, but `VersionSet` and `PubGrubSolver` call Maven's `Versions.compare` directly and assume `group:artifact` keys. | The resolver stays in the Java pack as is. A second "own" ecosystem (NuGet) gets its solver in its own pack; a shared Go PubGrub is not needed for 1.0. |
| Toolchains | JDK and Node have separate stacks; `Project` has a field per toolchain; `Lockfile` has typed `JdkPin`/`NodePin` slots. | One toolchain service in `jkd` with a per-pack descriptor (discover, pin, download, verify). |
| Node | Built into the engine (~6.9k lines), a bare fork with regex-scraped output, still requires a Maven `group` and gets `ensureJdk`. | The proof that "special case in the engine" does not scale; it becomes a pack in phase 5. |
| Client wire | JSONL with a `type` field, hand-written encoders, 167 type tokens in one constants file (55 client→engine, 32 acks, 68 events). One request per connection; cancel arrives on a second connection. No schema of any kind. `EventCatalog` (68 rows) is the nearest thing. Same-version client and engine only. HTTP `/api` is a second hand-written model. | A redesign, not a transliteration, is justified: request ids, one multiplexed connection, one model for socket and HTTP. |
| Worker protocol | Launch is hardwired to `java … PluginMain <spec-file>`; stdout JSONL with one of 34 per-plugin prefixes; a per-worker loopback command socket; the memory budget reaches a worker only as `-Xmx`. No non-JVM process speaks it. | Needs a neutral launcher (any argv), a byte budget, and one framing. |
| Client | 88k lines: TUI 15.6k, own terminal layer 4.7k (FFM termios / Windows console, no JLine), own argv parser, engine spawn 10.5k, toolchain commands 9.2k, system commands 14k. MCP is a 539-line stdio relay to the engine. JSONL output is shaped by the client. Imports 165 wire types and ~300 types from other shared modules. | The client is thinner in logic than its size suggests. JDK install and similar client-only commands move behind `jkd`. |
| Client numbers | `--version` 3.9 ms p50; warm no-op build 66 ms; no-op build that starts the engine 1,111 ms; native binary 40.2 MB. | The bars a Go client must meet, and the one (engine start) a Go daemon should beat by a wide margin. |
| Graph model | Nodes have a line, no column or span. Ids are path + name, case-folded, with no language field. All overloads share one node, told apart by JVM descriptors in `extra`. Queries run in a JVM `jk-graph` worker; the smallest repo takes ~4.6 s to index, jk itself 8.9 s, refresh 2.1 s. | The id and position model must change before a second language; an in-`jkd` Go graph removes the worker and its start-up floor. |
| Graph facts | Three Java sources: regex scan (works on broken code), class-file facts via ASM in the engine, and a javac `TaskListener` writing exact reference spans. Every other extractor is a hand-written regex scanner except JS/TS, which runs oxc on Node. No tree-sitter or parser library anywhere. Scala, C#, Go, Python: nothing. | The exact tier already has the right shape for Java. The syntactic tier is weak everywhere and is where a real parser pays. |
| Graph features | Read: usages, find, read, query. Edits: rename, delete, move, pull-up, extract-interface. Rename edits at javac spans, recompiles, and undoes itself if references moved. Anchors: config, env, route, table, column, port, json, bean; pushed on a passing `build` verdict after an edit, and with every `read` of a file's lines. | The verify-by-recompile pattern is the language-neutral refactoring contract. |
| Tests reusable as conformance | `WireContract` (6 cases), frozen-bytes tests for events and `-O jsonl`, `VtScreen` and `TuiModeFixturesTest`. All are Java string literals. `e2e/cli` (35k lines) drives the client in-process. | Conformance data has to be lifted into files before a second implementation can use it. That is phase 0 work. |

---

## 3. Migration: clean design, staged cutover

You asked whether a strangler pattern costs the chance to do it right. It does not, for this
reason: **changing language already makes every line of the core new.** No Java survives in `jkd`
under either strategy, so the classic strangler cost (old code shaping new code) does not apply.
The two strategies end in the same system. They differ only in whether anyone runs the new code
before the end.

What a pure clean-room rewrite would add is risk without added cleanliness:

- The Java engine's 207k lines of tests encode a year of correctness fixes. Behaviour that is not
  re-proved slice by slice against real builds is lost quietly.
- Months with two engines and nothing shipped; the Java side keeps moving and the target drifts.
- Design errors in the pack contract surface only at cutover, when they are most expensive.

What would make a staged cutover unclean is letting the old engine dictate the new boundary. So
the rules are:

1. **The target design is written first and is not negotiable by the old code.** Protocols, record
   formats, the pack contract and the graph schema are designed for the end state (phase 0).
2. **Where old and new disagree, the Java side adapts.** Adapters live in the Java host and are
   deleted with the code they adapt. Nothing Java-shaped enters a Go package.
3. **Formats change freely** (pre-1.0, no versioning). No Go code reads an old format.
4. **Each cutover deletes the Java code it replaces in the same change.** Nothing runs in both.
5. **The client is clean-room**: it is a leaf, so it is written whole and switched in one step.

The one compromise this accepts: in phase 2a `jkd` delegates whole build requests to the Java
host through an interface that phase 2b deletes. It is named temporary and has an end date.

---

## 4. Target architecture

"Engine" stops being the right word. Proposed vocabulary:

| Piece | What | Written in | Lifetime |
|---|---|---|---|
| `jk`, `jkx` | The one front door for every language: CLI, TUI, JSONL, the stdio MCP relay | Go | per command |
| `jkd` | The daemon (`jk daemon run`): everything no language owns | Go | while it has a client, a job, a host, a worker, a graph in memory or an HTTP request open, and ten minutes more |
| **Pack** | Everything one language owns: a descriptor, a host, workers | — | — |
| **Pack host** | The pack's resident brain: reads its manifest tables, resolves, plans, computes keys, extracts graph facts. Started on first use, so a Go-only repository never starts a JVM. | the language's runtime (JVM, CLR, Node), or Go inside `jkd` for Go and possibly TypeScript | resident while used |
| **Worker** | Runs actions: compile, test, package | the language's runtime | pooled |

The processes of a Java build today: the client, the daemon, and one JVM (`jk-java`), which is the
pack's host and serves its compile and test-driving pools on its own threads (`servedBy: "host"`;
`docs/design/runtime-hosts.md`, option B); test JVMs are user code and stay apart. The Java-only jk
had the client, an engine JVM and a compiler JVM, with a `.kts` host and a formatter JVM beside
them. A host and separate workers (`JK_PACK_JAVA_ONE_HOST=0`) is kept for measuring. The daemon is
not there to stay warm (it starts in tens of milliseconds and plans from what the last one kept on
disk): it is the one owner of the runtimes' processes, of the scheduler's slots and the memory
budget across clients, of jobs that outlive their client, and of the HTTP and MCP surfaces.

`jk` and `jkd` are one Go module and one executable, `jk`: the daemon is its `jk daemon run` role
(what a client spawns by its own path and a service manager runs), the Go pack's `GOCACHEPROG`
helper its `jk gocacheprog` role, taken by explicit arguments first thing in `main`, not by the
program's name (`jkx`, the name-taken role, is the client's own).

**`jkd` owns:** sockets and the job model; workspace and member discovery; the action DAG across
members of any language and its scheduler; process launch, leases, containment and memory
admission for every host and worker; CAS, action cache, records, remote cache client; journal,
build records, results file, diagnostics; ETA and explain; the toolchain store and installer;
secrets and credentials; REST API, event stream, web UI; MCP; the graph store, linker, query and
refactoring engine; guards and format as lanes; image build.

**A pack supplies** (the contract, to be written as schema in phase 0):

1. a descriptor: manifest tables it reads, native files it recognises, toolchain kinds, depth;
2. toolchain discovery, pin and download rules;
3. dependency resolution (own) or a lock adapter (native lock stays the truth);
4. a planner: actions with inputs, outputs and keys, including interface digests where the
   language has them (Java ABI, .NET reference assemblies; Go needs none);
5. workers that execute those actions;
6. a test adapter into the neutral result model (container path + case);
7. graph extractors: syntactic and exact, each stating its grade;
8. refactoring support: the semantic check after an edit;
9. project-model export for editors, import from native builds, format and lint adapters,
   packaging kinds.

Concepts a language lacks are left empty, not emulated. There is no universal "scope" or
"annotation processing" phase.

**Depth per language** (unchanged from the earlier analysis):

| Language | Depth | Dependencies | 1.0? |
|---|---|---|---|
| Java, Kotlin, Groovy, Scala | own | jk's PubGrub over Maven | yes, full |
| Go | intercept: `go.mod` is the truth; `GOCACHEPROG`, `go list`, `go test -json` | Go's own | yes, as the proof |
| TypeScript / JavaScript | own the task graph, type-check and tests; delegate install and bundling | npm/pnpm/bun lock, frozen | Node as a pack; depth after |
| C# / .NET | own SDK-style projects; observe the rest; generated `.csproj` | NuGet, in the pack | after 1.0 |
| Rust, C/C++ | intercept (`RUSTC_WRAPPER`, compiler launcher) | native | after 1.0 |

---

## 5. Protocols

Three contracts, all in `protocol/`, all the same framing:

| Contract | Between | Transport |
|---|---|---|
| Client | `jk`, editors, web UI ↔ `jkd` | Unix socket (loopback TCP + token on Windows); the same messages over HTTP + SSE |
| Pack | `jkd` ↔ pack host | a channel of its own (two pipes) |
| Worker | `jkd` ↔ worker | a channel of its own (two pipes) |

- **Framing: one JSON object per line.** Every language has a JSON library and stdio; nothing
  needs a web client. WebSockets would add a dependency to every worker and buy nothing locally.
- **Definition language: JSON Schema 2020-12**, one file per message family. Go structs and Java
  records are generated from it (or checked against it where a hand-written type is kept).
- **AsyncAPI 3** is the right model for "these messages flow on these channels in these
  directions" and uses JSON Schema for payloads, so an AsyncAPI document is generated over the
  same schemas for documentation. Its code generators have no binding for stdio or Unix sockets
  (none found today), so nothing depends on them.
- **Envelope: JSON-RPC 2.0, newline-delimited**, as MCP, LSP and BSP use. It gives request ids,
  responses, notifications and cancellation without inventing them, and one multiplexed connection
  replaces today's connection-per-request and cancel-on-a-second-connection. To confirm in phase
  0: the cost on the hot event stream against today's byte-frozen events. If it measures badly,
  events keep a bare `type` envelope and only requests use JSON-RPC.
- **Language-specific request settings sit in a per-pack section** (`"java": {…}`), never at top
  level. `ProjectInfo` becomes neutral fields plus per-pack sections. Stage and step names are
  strings; clients render steps they have never heard of.
- **Compatibility:** `jk` and `jkd` ship together and stay same-version. The pack and worker
  contracts are what third parties write against; they are frozen at 1.0 and free until then.
- **Conformance:** recorded transcripts as `.jsonl` files beside the schemas, replayed by every
  implementation. Today's Java string-literal goldens are lifted into them.

---

## 6. Client (`jk` in Go)

- Same three output modes, chosen by the same rules `StreamCaps` applies today: interactive ANSI
  with OSC, plain ASCII for non-terminals and CI, and `-O jsonl`.
- The terminal layer is ported, not swapped for a framework, so the TUI looks and behaves the
  same (`golang.org/x/sys` for termios and the Windows console).
- Client-only logic shrinks. JDK and tool installs, auth and repository login become `jkd`
  services behind the wire. What must stay in the client: argv parsing, rendering, starting and
  updating `jkd`, shell activation, and `--version`/`--help` without a daemon.
- `jk mcp` stays a thin stdio relay. The MCP server is in `jkd`.
- **MCP surface:** one tool list. `deps`, `why`, `outdated` take a package as the member's pack
  names it (jkd routes by member, so no ecosystem prefix is needed); `jdk` and `node` become one `toolchain` tool; graph tools address symbols by a
  language-neutral id. Default tools and byte budgets stay as they are.
- Bars: `--version` ≤ 4 ms, warm no-op build ≤ 66 ms, binary smaller than 40 MB, and the lifted
  TUI and JSONL conformance data passing unchanged.

---

## 7. The graph and `jk code`

**In `jkd`, in Go:** the store, linker, query engine, budgets, anchors, and the refactoring
engine (compute edits, apply, ask the pack to verify, undo on failure). No worker process, no
start-up floor.

**Schema changes first** (they block every second language):

- Symbol ids carry a scheme and are SCIP-shaped: language, package system, package, descriptor.
  Overloads are distinct symbols with a pack-defined disambiguator, not JVM descriptors in `extra`.
- Positions are spans (start and end, line and column), not a line.
- Declaration kinds are an open vocabulary over a small shared set.

**Two tiers of fact, per language:**

| Tier | Source | Works when | Grade |
|---|---|---|---|
| Syntactic | A real parser inside `jkd`. tree-sitter is the candidate; a pure-Go runtime (`gotreesitter`, 206 grammars, young, self-reported performance) avoids cgo and keeps cross-compilation trivial. Phase 0 spike decides between it, cgo, and wasm. | Always: broken code, no toolchain installed | declared / inferred |
| Exact | The language's own type checker | The code compiles and the toolchain is present | bound |

| Language | Exact source | Where it runs |
|---|---|---|
| Java | javac `TaskListener` (exists) + class-file facts (exist; move from the engine into the Java host) | Java pack |
| Go | `go/packages` + `go/types` | inside `jkd` |
| TypeScript, JavaScript | The project's own compiler, asked in bulk per tsconfig project: TypeScript 7 through its API (`tsc --api`; `typescript/unstable/sync` in 7.0, `typescript/sync` from 7.1), 6.x and earlier through the JS API. Not linkable into `jkd` (its packages are `internal/`). Measured against a language server and a SCIP index: `docs/design/typescript.md` (proposal, 2026-11-29) | Node pack host |
| C# | Roslyn semantic model | .NET pack |

The anchor extractors (SQL, config, env, routes, Dockerfile, CI, shell) are ported to Go and move
from regex to the syntactic tier where a grammar exists.

**Refactoring parity with JetBrains is a ladder, not a milestone.** Each language climbs the same
rungs and each rung is admitted by the bench: find and usages → rename → move and delete →
signature change → extract and inline → hierarchy moves. Java is on rung three today.

**Dynamically typed languages** (Python, PHP; plain JavaScript gets the TypeScript compiler's
inference, graded `inferred`, `docs/design/typescript.md` section 6) get the syntactic tier and
anchors, which is what SQL and front-end code get today. An exact tier needs a type checker and
none of theirs is written in Go; that is a later decision, per language, by measurement. Answers
never claim completeness the tier cannot give.

---

## 8. Phases

Each phase ends on a gate. Java's scoreboard walls and the agent bench (tier 0, 1 and a sliver of
2) must not regress at any gate. An agent-bench cell is won, even or lost on correct, wall and cost
(`e2e/BENCH.md`, "Agent bench: how a cell is scored").

**Phase 0 — contracts and conformance** (in the Java tree; nothing ships differently)

- `protocol/`: schemas for the client, pack and worker contracts; the pack contract written out.
- Wire messages take their neutral form: per-pack sections, generic toolchain token, optional
  target in keys, tests as container path + case.
- Conformance data lifted into files: wire transcripts, `-O jsonl` bytes, TUI screens.
- Go toolchain in the repository and in the gate.
- Spikes with numbers: JSON-RPC cost on the event stream; idle RSS and start time of a minimal
  `jkd` beside today's engine; tree-sitter runtime choice; TypeScript 7 linkability.
- Gate: schemas validate every message the Java engine sends in a full self-host build.

**Phase 1 — `jk` in Go**

- The Java engine learns the new client contract; the Go client is written against it.
- Gate: conformance files pass, `e2e/cli` scenarios re-expressed against the binary pass on
  Linux, macOS and Windows, latency bars met. Then the Java client and old wire are deleted.

**Phase 2 — `jkd`**

- 2a: `jkd` is the front door. It owns sockets, jobs, sessions, journal, results, CAS and action
  cache, toolchain store, secrets, REST, SSE, web UI, MCP. Builds are delegated whole to the Java
  host (the temporary interface).
- 2b: `jkd` owns the action DAG, scheduler, leases, containment, admission, ETA and explain. The
  Java host is reduced to the pack contract: plan, resolve, keys, facts, plus its workers.
- Gate: self-host green; no JVM runs until a Java module needs one; idle RSS and cold start
  measured against the Java engine and recorded.

**Phase 3 — Go pack** (intercept)

- `GOCACHEPROG` into the CAS, plan from `go list`, tests from `go test -json`, toolchain from
  `go.mod`. jk builds its own Go code.
- Gate: `jk build` on this repository builds Java and Go members in one DAG; `go build` run by
  hand still works and shares the cache.

**Phase 4 — graph core in Go**

- New id and span schema; store, linker, query, anchors and refactoring engine in `jkd`;
  syntactic tier; Java exact facts from the Java host; Go exact facts in-process.
- Gate: graph-retrieval and agent bench at or above today's Java numbers; the same questions
  answered for Go; the `jk-graph` worker deleted.

**Phase 5 — Node as a pack**

- No JDK step, no `group`, a worker in place of the bare fork, lock adapter. TypeScript exact
  facts if the phase 0 spike allowed.

**Phase 6 — 1.0**

- Pack and worker contracts frozen. Per-language pages that say plainly how deep jk goes.

After 1.0: C#/.NET (own), TypeScript depth, Rust, C/C++, the refactoring ladder per language.

Phases 1 and the Java-side half of 2b (reshaping the engine into plan / resolve / keys behind the
pack contract) can run at the same time. Phases 3 and 4 can run at the same time after 2b.

## Status in this repository (2026-11-27, end of day; layout as of the cutover, 2026-11-29)

**The Java section of `jk-lock.toml` is data (2026-12-23).** It was a text per member in the Java-only
jk's own lock format, which the pack rendered and parsed at every hand-over: in the file, on the wire,
in the workers' specs and in temporary files. `LockSection` (`shared/core`) is its one codec: a table
per artifact, plugin and tool shared by the members that pin it alike, a table per member
(`packs/java/DESIGN.md`, "Lock"). Form 2 no longer reads form 1's locks (`release.ReadsSince` 2).

**A lock covers every platform, branch `tk-lock-platforms` (JK-SC8V9, 2026-12-16).** A Java
member's `jk-lock.toml` pinned the locking host's artifact of a dependency whose classifier a POM
spells with a platform property (`${javafx.platform}`, `${os.detected.classifier}`), as jk 0.60.0
did, so a lock made on Linux ran Linux natives on a Mac. Now the effective POM values such a
classifier for each platform (`EffectivePom.platformClassified`, `HostClassifiers.properties(Platform)`),
the solve expands the edge once per classifier the lock's platforms give it (`MavenPackageSource`,
`PubGrubResolver`), and each such row carries `platforms = [...]` (`Lockfile.Artifact.platforms`),
its edges onto other platforms' rows dropped. `cc.jumpkick.host.Platform` is the vocabulary
(`linux|darwin|windows`-`amd64|arm64`, `JK_PACK_JAVA_PLATFORM` sets it for a test), the
classpath walk passes over rows another platform takes (`ClasspathResolver.selected`),
`FrozenCoverage` refuses a frozen build on a platform the lock records as lacking an artifact
(`[[pack.java.unpublished]]`) or was not made for (`platforms`; `packs/java/DESIGN.md`, "Lock"), and
`[java.resolve] lock-platforms` narrows the set (all six by default; `docs/manifest.md`). Another
platform's row pins the repository's `.sha256` without the jar, the jar downloaded when there is
none (OpenJFX, netty publish none). Plugin tools (`[[tool]]`, `Interpolation.Host.LOCKED`) follow
`Platform.ALL` and gained `windows-arm64`. Cold `jk lock` through a counting proxy to Central,
three alternated runs: commons-lang3 and jackson-databind 163 requests and 5.3 MB before and after,
1.9–2.1 s both; OpenJFX 27 (controls, fxml) 146 → 210 requests, 11.0 → 48.2 MB, 2.1–2.7 → 3.7 s
(18 → 34 rows). Tests: `LockPlatformsTest`, `PlatformTest`, `FrozenCoverageTest`,
`ClasspathResolverTest`, `LockfileRoundTripTest`, `JkBuildParserProjectTest`, e2e
`TestJavaLockCoversEveryPlatform` (a Linux lock run as darwin-arm64 and windows-amd64; a narrowed
lock refused). Not verified on a real Mac or Windows host; Gradle module metadata variants by
operating system (`org.gradle.native.operatingSystem`) are not read, and a `jk.toml` dependency's
own `classifier` stays one word.

**signature on the default list, branch `tk-sig-first-class` (2026-12-16).** The default
tools/list is build, usages, rename, signature, skill, call: `signature` is called by its own name,
as rename is, and `call`/`skill` reach the rest (move, find, read, …). `signature` is listed only
to a session pinned to a project whose packs change parameters (`Catalog.Default(project)`), so
any other pays the 2,612 bytes it pays without it. Its card says the request
form in a neutral line (`"name: T <- arg"`, which every language reads since a parameter in another
language's form is), an example, several addresses and what the answer says. `AGENTS.md`'s section
is one line per operation with its call (the CLI's in parentheses), signature's in the task's
words. On the agent bench (Woodpecker, Sonnet, 21 runs an arm) the arm with signature listed took
3.61M tokens against jk-full's 4.56M, and called it in 3 of 3 runs of the task that threads a
parameter through some 30 declarations, where jk-full made none. The listing with signature is
3,226 bytes.

**Change of parameters, branch `tk-change-signature` (2026-12-13).** `jk code signature` and the
MCP `signature` tool (extended list) change a function's parameters at its declarations, its
family over `overrides` and every bound call, in one call, for TypeScript, JavaScript and Go
(`internal/refactor/signature.go`; the lists' spans read at the time of the change by
`syntactic.SignatureSyntax`, no fragment change). Proven as a rename (check build, the same bound
uses per file) or restored; uses it cannot rewrite are listed as not done. The bench's
`ts1-signature` on typeorm is one call of 6.2 s with its hidden check passing. Java since branch
`tk-java-signature` (2026-12-15): `syntactic/javasig.go` reads the lists, javac's facts give the
family and calls, the proof finds each method under the id its new parameter types give it and
holds its overloads to their uses; documentation links' types are rewritten; method references
(where the change moves parameters), constructors and records are refused with the call to make;
an interface's abstract method compiles every member, since a lambda implements it unnamed. The
ladder's Java signature passes at rungs 5 to 500 and on commons-lang. Not built: constructors. A
pack's `RefactorRules.signatures` says jkd reads its lists (Go's, the node and Java packs');
elsewhere the tool refuses, and AGENTS.md's section and a pinned session's instructions
name it (its `signature(…)` call, a default tool since 2026-12-16) only in a workspace of such a pack.
Ceilings raised on the owner's coordinator's word: extended tools/list 15,111 to 15,587, the code
page 2,000 to 2,112, the section 1,536 to 1,624, the instructions 1,000 to 1,030.

**Kept reports, branch `tk-delegate-reports` (2026-12-10, JK-QRDJS).** An exec's report may be
kept in place (`Report.kept` with a `current` pattern over its output lines, `internal/pack/
keptreports.go`): jkd does not clear it before the run, then keeps what the run wrote, or all of
it when the tool said it found it current (results replayed from when the tool wrote them), and
removes the rest. The Gradle pack keeps `build/test-results/test` with Gradle's `UP-TO-DATE` line,
so a comment edit costs what Gradle alone does (0.39–0.40 s against 0.38–0.47 s, was 0.94–1.00 s)
and a compile error never reports an earlier run's cases (`TestKeptReports`, `TestGradleBuild`).
Maven's Surefire keeps no up-to-date state, so its reports stay cleared. A kept report is never
store `marked` nor under a marked tree (refused: `TestValidateDepthAndBases`,
`TestKeptReportUnderAMarkedTree`).

**The daemon stays while it holds something (2026-12-10).** jkd's idle-out is ten minutes (three
hours before), counted from when it last had a client, a job, an HTTP request, or anything in hand
that a successor could not read back from disk (`daemon.Config.Holds`): a pack host or pooled
worker running (`Pipeline.Holds`), a graph in memory or being built, an HTTP request or event
stream open (`Front.Holds`). A countdown that ends with something held starts over; a request on
the HTTP surface starts it over too (`Daemon.Touch`), which a connection on the socket already did.
Hosts and workers idle out by themselves (ten minutes for `jk-java`) and graphs unload after two
minutes without a question, so a machine left alone has no jk process 10 to 20 minutes after its
last command. A service's daemon still runs with `--idle-timeout 0`. `jk mcp` finds or starts a
daemon again and renews its session when the one it knew is gone. Test:
`TestIdleExitWaitsForWhatIsHeld`. Not measured: the wall of a first command after such an exit on
jk's own Java tree.

**One executable (2026-12-10).** `cmd/jk` is the only command built and shipped: `cmd/jkd` moved
to `internal/daemoncmd` and `cmd/jk-gocacheprog` to `internal/gopack/cacheprog`, and `main` hands
`jk daemon run` (the daemon, in the foreground; `--foreground` and jkd's detached mode are gone),
`jk daemon supervise` (the Windows task), `jk daemon graph-parse` and `jk gocacheprog` to them by
their exact words before the client's terminal bootstrap. A client spawns its own executable, links
resolved, with `daemon run --home <home>`; `JK_DAEMON_EXE` is gone. Measured on Linux (release
flags, interleaved, load 6–8): the shipped bytes 72.0 MB (jk 10.5, jkd 58.4, jk-gocacheprog 3.1) →
60.9 MB. The client now links what the daemon does and ran its package initialisers
(`GODEBUG=inittrace=1`: 0.9 → 4.0 ms; `jk --version` 2.1 → 5.5 ms); the package-level regular
expressions, the graph's empty graph and its CRC tables are now built on first use
(`sync.OnceValue`), which leaves 1.8 ms, about 1.5 of it tree-sitter's grammar runtime,
`encoding/gob` and `go/types`. With that, against the three executables (medians of 30, of 15 for
the last): `jk --version` 2.7 → 4.1 ms, the warm no-op `jk build` 7.0 → 9.1 ms, the no-op from no
daemon 43.2 → 42.5 ms. Not done: the two `VersionJar` patterns (`jvmtool.Spec`), and anything
about the third-party initialisers.

**The merge tier runs what a change reaches, branch `gate-affected` (2026-12-09).**
`scripts/ci/affected.sh` maps a change's paths to the gate's stages (unknown path, `go.mod` or the
gate itself: everything); `gate.sh`'s merge tier runs only those unless `--all`, prints its choice
and every skipped stage with the reason, and says how many merges landed since the last passing
batch run (recorded in `JK_GATE_STATE`; a warning past five). `scripts/ci/affected-test.sh`, a
`checks.sh` step, holds the map to the last 20 merges and seven made-up changes and to what each
stage's tests reach (`go list -deps -test`); it found that `web/` reaches the Windows unit lane
(the packages embedding the dashboard). Of the last 20 merges: 1 needed `checks` alone, 8 all but
`guard` and `packtests`, 4 all but `windows`, 7 everything (the gate's own scripts or `go.mod`).
Merge-tier walls at load 36–44: docs-only 80 s (`checks` alone), web-only 64 s (`checks` 21 s,
`windows` 63 s); every stage takes 5.5–6.5 min in today's gates (assemble and seed about 30 s, the
lanes as long as `suites`, 230–260 s, then `packtests` 13–75 s and `selfhost` 40–53 s), so a Go
change saves only `packtests`' replay and a Java-tree change nothing. Proof: dropping `suites` from `internal/pack`'s rule fails the table and the reach check.

**The Go suites in a runner-shaped sandbox, branch `gate-sandbox` (2026-12-09).** `gate.sh`'s
`suites` and `longtmp` run inside `scripts/ci/sandbox.sh` (bubblewrap: host name `runner-x1`, an
empty `HOME` and `XDG_RUNTIME_DIR`, only the checkout, Go, the JDK, Node, Maven and the build home
bound read-only, its own process namespace, a dozen named variables), one run instead of the
narrowed-`PATH` environment, the build home's seed always; their skips are printed and held to
`scripts/ci/expected-skips.txt` (47 in the merge tier: opt-in, slow and network tests, and
the second-JDK tests that passed only on this desktop). Spike: `internal/transport`, `cmd/jk`,
`internal/proc` and four Java e2e tests (pack host sockets, the memory tests' cgroup reads) pass
inside; `TestOwnedByMe` now asks about `/usr`, since a sandbox's `/` is the caller's. Suites wall,
alternated at load 34–42: sandboxed 175 and 177 s, unsandboxed 192 and 187 s. Proof: a test
asserting the workstation's host name and one requiring `claude` on `PATH` both fail in the gate,
and a planted `t.Skip` fails it as a new skip. The batch tier's `starved` stage
(`scripts/ci/starved.sh`) runs the unit packages under `GOMAXPROCS=2` beside 24 busy loops,
`-count=3 -shuffle=on -short`: its first run took 186 s and nothing failed.

**Windows before merge, branch `gate-remote-windows` (2026-12-09).** `scripts/ci/remote-windows.sh`
cross-builds 23 packages' test binaries and the e2e binaries, runs them on a Windows machine over ssh
(`JK_REMOTE_WINDOWS`) in a directory of its own, removed at the end, and fails on what failed there;
`gate.sh` runs it as the `windows` stage (merge: the unit lane, about 55 s; batch: also the e2e lane,
about 4.5 min: 76 tests pass, the Java ones skip without a pack). Unconfigured, the stage is skipped
and the gate's summary lists it as not proven. The e2e harness takes prebuilt binaries
(`JK_E2E_BIN`) without a `go` on PATH. Proof: `openForSync` in `internal/cas/fs_windows.go` opening
without delete sharing turned the lane red (`TestSyncHandleLetsTheFileGo`, the sharing violation)
while Linux stayed green. Since 2026-12-12 (branch `tk-win-ci-reds`) every test there gets a TEMP
spelled by an 8.3 short name, as a hosted runner's is (fsutil sets it on the run's own directory;
the machine's 8.3 names may be off), so a test that holds a path jk prints by its real path against
the short one fails there first; proof: `TestPackInstalledWhileTheDaemonRuns`,
`TestReleaseNamesAPackTheHomeLacks`, `TestABuildDoesGraphWorkOnlyWhenGraphActive` and
`TestElevatedRepositoryRefusal` red in the lane before their fix. A Windows-made Node seed
(`JK_REMOTE_WINDOWS_NODE_SEED`) goes whole, so pnpm, Yarn and Bun's tests run as in CI's Windows jobs.

**The packs' tests on Windows and macOS, branch `fix-win-npm` (2026-12-10).** The Gradle and
node packs' unit tests, run only on Linux, failed on CI's macOS and Windows checks: they expected
the temp directory's own name where the Gradle pack names an installed Gradle by its real path
(`/private/var`, a short name's long form), a Unix job's wrapper on a Windows host (no executable
bit) to run without `sh`, and joined paths with `/`; the products were right. The Windows unit
lane now runs the packs' tests (10 packages, about 5 s more), and the Node e2e tests find npm by
Windows' own `Path`; `TestNodeRefusals` asserts its records on Windows (the goldens stay Unix
output); on a test host's elevated ssh login its builds now run too, since the daemon has its
client's elevation (below), and its `jk test -S` of a name with spaces, which cmd.exe split when npm.cmd's own path was
quoted (a Node under Program Files), passes since `tk-cmd-quoting` (below).

**The daemon has its client's elevation on Windows, branch `tk-daemon-elevation` (2026-12-10).**
An elevated jk (an elevated terminal, an administrator's ssh login, a CI runner) starts and uses an
elevated jkd, an unelevated jk an unelevated one: a person's build has everything their terminal
has. Before, an elevated jk started jkd with a de-elevated token, and an ssh login's jkd, which keeps
OpenSSH's redirection trust, then could not follow the junctions its own npm made (measured on a
test host; a `core:untrusted-junction` warning said so, now gone with its cause). Each elevation has
its own daemon files in `<home>/daemon` (`jkd.*`, `jkd-elevated.*`: endpoint, token, lock, pid, log,
HTTP token and port, child registry), so one user may run two daemons on one home; the elevated one
serves only elevated clients (its tokens carry the High label with no read-up, and its client reads
a token only with that label), and an elevated client never uses the unelevated one. `jk daemon
status`, `start` and `stop` act on the caller's and name the other when it runs (`otherDaemons` in
`-O jsonl`); an installed service's daemon runs unelevated and is not an elevated jk's; `jk cache
nuke` refuses while the other runs. What the two share is protected across processes: the store,
action cache and plan files by content addressing and atomic renames, the journal and toolchains by
their lock files, the worker-lease ledger by its own (one budget for both), and a lock file per
workspace (`<home>/daemon/workspaces/`) now serialises the jobs of both daemons on its output tree;
each keeps its own graph state per workspace (`graphsvc.Config.StateKey`). What an elevated daemon
writes keeps the owner its token gives (BUILTIN\Administrators under UAC, the user on a hosted
runner) and inherits an entry granting the user full control, so either side reads, replaces and
deletes it (`TestHomeSharedAcrossElevations`). A repository an elevated terminal made is still
refused by git to an unelevated jk's jkd, and `jk selective` names the `icacls /setowner` remedy.
Job ids are the home's, and each daemon's journal index follows the other's runs. A fixed
`http-port` serves HTTP from the first of the two, and the other's status and doctor say who has it
and to leave the setting out. The Windows lane runs three of the four tests it left out (`TestNodeModulesAfterNewHome`, `TestHousekeepingVerbs`,
`TestMCPHousekeepingTools`) and `TestElevationsOwnDaemons`.

**A container that shares a home has its own daemon (2026-12-26).** A daemon runs a build with its
own programs, files and limits, and a container that mounts its host's home reached the host's.
Each environment now has its own: the host's files stay directly in `<home>/daemon`, a container's
are the same names in `<home>/daemon/container-<id>`, the id being its root file system in this
boot (`internal/transport/doc.go`, "Containers"). Services, sandboxes and editors with a mount
namespace of their own on the host still use the host's; a home on the container's own file system
(WSL, a CI container) is shared with nobody and uses the plain files. A pid is only ever judged or
signalled among the processes that share its numbers (`proc.Owner.Here`); an owner from elsewhere is
judged by the lock a daemon holds while it runs (`<home>/daemon/alive`). `jk daemon status` and
`jk doctor` name the container of the daemon that answers and the home's others; the files of a
container go a week after its daemon last ran. Store, action cache, journal and workspace locks are
shared as between elevations, the worker-lease ledger and the graph state are not. Tried between
containers of one kernel only: where a home crosses a virtual machine (Docker Desktop), file locks
may not hold between the sides, and a `JK_HOME` of the container's own is the remedy.

**Batch files get their arguments whole on Windows, branch `tk-cmd-quoting` (2026-12-10).** Go
runs a `.cmd` or `.bat` as it runs any program, and CreateProcess hands it to cmd.exe with Go's
command line, quoted by the C runtime's rules: with the batch file's own path quoted, cmd.exe
stripped the first and last quote of the line, so `"…\npm.cmd" "the page is short"` ran
`…\Program` and failed, and an argument holding `&` or `|` ran what followed as a command (measured
on a test host: `a&b` ran `b`, `%PATH%` was expanded). `internal/proc` (`batch.go`) now runs every
batch file as `"<system>\cmd.exe" /d /e:on /v:off /s /c ""<script>" <args>"`: an argument with
anything but letters, digits and `#$*+-./:?@\_` is quoted, a quote in it doubled, backslashes
doubled before a quote, and `%` written as `%%cd:~,%` (cmd.exe's command line has no escape for
`%`); one with a line break or NUL is refused by name. Start does it for every pack's action, and
`proc.Command`/`CommandContext` for the children started outside it (`jk run`, agent hooks,
toolchain probes, the forge CLI, a manager's `--version`). A batch file reads each argument whole
in `%1` and one that forwards `%*` hands a program the same text, read back unchanged by the C
runtime's rules (node.exe and java.exe measured); Go's own runtime and CommandLineToArgvW read `""`
inside quotes by the rule before 2008 and so split an argument holding a quote and then a space
(never a command: cmd.exe's quoted state holds). A batch file that reads its arguments again
itself (`call … %*`, delayed expansion of `!`) is outside what any caller can quote. The Node pack
no longer starts npm or corepack through their launchers on Windows: `node.exe` with
`node_modules/npm/bin/npm-cli.js` (or corepack's `dist/corepack.js`), as `bin/npm` links to
elsewhere. Proof: `TestBatchFileReceivesEveryArgument` runs a batch file from a directory named
with spaces, `&`, parentheses and `%` over a table of 33 arguments, echoing `%1`… and forwarding
`%*` to the test binary and to node.exe; the Windows lane runs `TestNodeWorkspace` again.

**The Java tree cut to what the pack host reaches, branches `gate-java-10a`–`10c` (2026-12-09).**
`packs/java/jvm` lost the Java CLI and its terminal layer (the BSP answers moved into
`server/pack-host`), the engine dashboard, and the 737 main classes no path from the pack host, a
plugin, a service file, a resource or a Go-side name reaches (the old resident engine: its process,
fronts, verbs, jobs, journal, workspace pipeline and ETA), with the tests whose subject went, then the
guard rules that guard nothing shipped (schema freeze, retired keys, coverage band, the design
ratchets) and their baselines. 49 modules to 46, 7,282 tracked files to 4,813, 1.16M lines to 0.76M
(main Java 601k to 396k). The pack's suite (`gate.sh packtests --rerun`): 17,872 tests in 104 s to
11,333 in 63–64 s. `TestSelfHostJavaTree` on the workstation: cold 29.5 s to 23.0–23.5 s, ABI edit
7.4 s to 6.2–6.9 s; no budget moved. The guards' population floors over the modules that shrank
are recorded again at the measured sizes. Follow-ups (branch `tk-java-tree`): `shared/toolchain-jdk`
stays, since the pack host can install a JDK through it (`jk import` of a Gradle build no found JDK
can run: `GradleModelQuery.installJdk` → `JdkEnsure.install`), but loses the 16 classes nothing
reaches; `RetiredKeys` goes (a key an earlier jk read is an unknown key); the auditor's and
publisher's plugin mains go (the pack host audits and publishes in process), with the plugin SDK's
publish extension; the `file-size` and `method-size` rules go; the pinned jk quarantines nothing
(`[test] quarantine = false`). 4,813 tracked files to 4,771, main Java 396k lines to 393k; the
pack's suite 11,333 tests to 11,234 (68 s forced).

**The rest of the old engine deleted from the Java tree (2026-12-23).** `packs/java/jvm` lost what
nothing the pack ships reaches, down to single methods and constants: the resident engine's build
pipeline, planner, ETA, cache and publish code in `server/engine`, their counterparts in the shared
modules, and the tests whose subject went. Reachability was computed from the attributed sources, with
the pack host's and workers' mains, service files, names in resources and reflection as roots;
`shared/jk-api` and `shared/plugin-sdk` count as reached whole, since plugin authors compile against
them. 4,719 tracked files to 3,536, main Java 392k lines to 263k, 46 modules as before. Two parts
went that no live path called: the Java-side secret redactor (jkd masks events in
`internal/secrets`) and the cgroup half of the worker containment. Members only tests call stay where
the class they drive is live. Seven guard rules went with the code they named, and the population
floors of the others are recorded again at the measured sizes.

**The gate's batch tier and the daily unit run, branch `tk-ci-scripts` (2026-12-09, JK-XS6Z7,
JK-H988W, JK-84K1E).** `scripts/ci/gate.sh --tier batch` (once per batch of merges, quiet machine):
the merge stages plus `units` (`scripts/ci/units.sh`, every package but e2e without `-short` or
race), the suites with `-tags slow`, `packtests --rerun`, and `perf` (`scripts/ci/selfhost-perf.sh`)
in place of `selfhost`. CI's daily run gains a `units` job; its self-host job runs
`selfhost-perf.sh` given the commit the last passing daily self-host job measured (the workflow's
run history). `perfgate -measured` prints only the measured and failing rows. The pinned jk's
`packs/java/jvm/.jk/test/quarantine.toml` is named with its classes and removed by
`java-pack-tests.sh` instead of failing the gate as an anonymous tree change.

**Performance budgets as limits, branch `tk-budget-policy` (2026-12-10, JK-QPT8Q; the owner's policy
of the same day).** The self-host limits are a series' worst × 1.25: five alternated pairs of
`TestSelfHostJavaTree` and `TestSelfHostJavaOnly` on the workstation (cold 23.8–26.3 s against the
Java-only jk's 32.1–35.2 s, ABI edit 6.6–7.6 s against 7.6–8.3 s): cold 48 → 33 s, ABI edit 14 → 10
s, no-op 1.0 → 0.2 s, body edit 1.5 → 0.4 s, after the idle-out 3.0 → 1.9 s (one sample at load 12.7
left out), tree peaks 2,900 → 2,800 and 2,500 → 2,150 MiB, jkd's peaks 110 → 150 MiB
(`e2e/BENCH.md`). Each budget carries `set`, its dated reason; the static `reference` and
`tolerance` are gone (the `jvmtree.*` memory maxes are now the Java-only jk's figure × 1.1, which
`TestJVMTree` holds itself). perfgate judges a row with a measured other arm by `ratio` × that arm,
otherwise by `max` (the ratios: cold and ABI edit 1.0, after the idle-out 0.5; on the workstation
the arm is not measured and never fails), names which, prints the arm beside ours, marks a row at
90% of its limit NEAR, and counts those. `perfgate -moves` (in `checks.sh`) fails a limit moved
under an unchanged reason or in a commit touching more than the budgets file and `BENCH.md`.
`affected.sh` sends a change to product code on the self-host build's hot path to the `perf` stage
at the merge tier, run last and alone in place of `selfhost`. `AGENTS.md` states the rule
("Performance budgets").

**Unmodified Maven builds, branch `native-builds` (2026-12-09, JK-MFTXC).** `packs/maven`, hosted in
jkd: a `pom.xml` with no `jk.toml` (the new native file role `build`) is a member, built and tested by
its wrapper or the installed Maven on the JDK the project asks for, as one keyed action per reactor
(`docs/design/native-builds.md`). Surefire's reports become jk's results; `jk test -S` selects
through `-Dtest` and `-pl -am`; compile errors are located through the new `Exec.problems`. No-op
under 0.05 s against plain mvn's 1.35 s (fixture) and 7.0 s (xxl-job); cold and edit builds cost
0.0–0.4 s more than plain mvn (`TestMavenReactor`). 2026-12-16 (JK-TEJMY): green on macOS and
Windows too; the project's real `mvnw`/`mvnw.cmd` and SDKMAN's Maven tested end to end
(`TestMavenWrapper`, `TestMavenFromSDKMAN`); no pack declaring the JDK kind fails naming it
(`TestMavenWithoutJDKKind`); a verb in a module directory builds the reactor above it; CI runs the
Maven tests seeded on all three OSes. Not built: Failsafe, a Maven toolchain kind, `-pl` narrowing
from a module directory, `jk run`, located mojo failures.

**Unmodified Gradle builds, branch `tk-gradle` (2026-12-09, JK-WDCSX).** `packs/gradle`, hosted in
jkd beside the Maven pack: a `settings.gradle[.kts]` or `build.gradle[.kts]` with no `jk.toml` is a
member, built and tested by `gradlew` or the installed Gradle on the JDK the project asks for, as one
keyed action per invocation (`build`, `build -x test`, `classes`, or test tasks with `--tests`),
always `--console=plain --no-scan`, Gradle's daemon left to Gradle (`docs/design/native-builds.md`).
JUnit XML from `build/test-results/test` becomes jk's results; compile errors are located. Refused
before Gradle starts: a build that can publish a build scan (unless `JK_GRADLE_BUILD_SCAN=1`),
Android, other verbs. New neutral native-file role `wrapper`: between build files of several tools
the one with its wrapper wins, both or neither refused naming the files. Shared, moved out of the
Maven pack: `packsdk/junit`, `packs/jvmtool`. Against plain Gradle 9.7.1 on the fixture: no-op 0.01
against 0.40 s, cold and code edit even, a comment edit even since the reports are kept in place
(it was 0.6 s slower, JK-QRDJS) (`TestGradleBuild`, `TestGradleRefusals`). Not built:
a Gradle toolchain kind, the build root from a project directory, `jk run`.

**The wide rename, branch `wide-rename` (2026-12-05, JK-9A06T).** On main it was refused on jk's
tree ("HouseRules.java has no exact facts"): since the graph service lists a file outside every
source root of its member (a guard source) as no build compiles it, the refactorings'
`builtMembers` took such a file for a compiled one that lost its facts. It now asks
`Graph.NoBuild` too (`TestBuiltMembersLeavesOutFilesNoBuildCompiles`); `TestJavaRenameOnTree` fails
on a refusal. Three alternated pairs: 48.2–51.2 s proven against the Java-only jk's 33.6–38.5 s,
which leaves the tree uncompilable. Up to its edits jkd takes 32–36 s (the build-first of 16
members' tests, its critical path `server/engine`'s 1,236 test files in javac, 20–21 s; then a 5 s
graph refresh, JK-7AGYB); the rest is the check build that proves it, 14–15 s (JK-0JB87). The 35 s
target is not met (`e2e/BENCH.md`, "Branch `wide-rename`").

**The wide rename against the Java-only jk, investigated, branch `tk-rename-loss` (2026-12-11,
JK-9A06T).** Its renamed tree builds since 589b61ba took away the one call site it missed (a
fixture source of the Java CLI), and its `build -S` never compiles tests; its edits match ours in
the 131 files both touch, and the 5 lines it edits beyond them name overloads that were not renamed.
Five alternated rounds on a 20-thread machine: 37.0 s median for it, 40.6 s for jkd, proven. Both
compile to the same critical path (`server/engine`'s tests, ~25 s here); the difference is jkd's
proof (check build ~12.5 s, refreshes ~3.5 s) against its 11-12 s of graph work without one.
Applying the first build's reports while it runs and keeping four warm processor loaders were
measured and not kept (median 40.1 s, more jkd memory). Not met: what is left is compile cost
(fixtures `build -S` does not compile, about a second per small compile), not the rename's
(`e2e/BENCH.md`, "Branch `tk-rename-loss`").

**`jk format --check` against the Java-only jk, branch `format-check` (2026-12-05, JK-Z6882).** The
findings are the same file by file on jk's tree (a file the formatter would change; a formatter
failure on a raw U+2028 in a test's literal, JK-RBJN7); the old jk's summary counts only the
failure. The first run's loss was the bench's: it seeded jkd's formatter jars into the Maven
repository only, so jkd confirmed each against Central, serially (100 requests, 0.9–6.6 s). Seeded
as the old jk's store holds them, jkd's first run wins (main 8.2–8.7 s against 8.9–9.4, half the peak).
It still read every tool jar's `.sha1`: `MavenRepo` dropped the checksum that confirmed a copy from
the Maven repository (the memo was written after it), so the next process asked again; fixed,
`MavenRepoM2LookupTest`, 34 requests to none, 0.4–1.2 s off in three alternated pairs; against the
Java-only jk 7.6 s to 8.7 s in two (`e2e/BENCH.md`,
"Branch `format-check`"). Open: the second run (0.05–0.1 s, it hashes every file: JK-GMNBG), and the
first confirmation of `~/.m2` copies being serial (JK-RTDDQ).

**Resolve and plan costs, branch `resolve-costs` (2026-12-03, JK-6GA6J).** Measured on the quiet
box (`e2e/BENCH.md`, "Branch `resolve-costs`"), three alternating pairs: spock-example's warm build
0.75–0.85 → 0.32–0.34 s (the Java-only jk 0.58–0.60): its resolve asked the POM's snapshot
repository, declared ahead of Central, for every jar Central's copy held and for checksums of files
it has not got; now the POM holder's copy settles a warm artifact, checksums of a missing body are
not asked, a mostly-missing repository's checksums follow the body, and a lost `fetch/get` is
cancelled at jkd. Version lists are no longer asked of jk's shelf and Google's Maven for groups
neither serves (assertj 64 + 64 → 0), and a job warms the pack's JDK catalog beside its plan (the
bind's 0.4–0.7 s after a fresh home's resolve → under 1 ms), once the job calls the pack's host: a
plan from the plan cache starts no host for it. Locks byte-identical on spock-example,
assertj and spring-petclinic. Open: assertj's fresh-home build (19.9–23.5 against 14.6–15.1 s), and
a background resolve after `jk import` (written up, not built).

**Tool closures in the resolve, branch `tool-resolve` (2026-12-04, JK-XJXJ6).** A cold resolve
fetched each compiler jar in turn and started a member's compiler closure only at its turn, so
Kotlin's 60 MB compiler jar was assertj's resolve's last 3.5–4.3 s. Now Kotlin's and Scala's
compiler closures start as the resolve starts (`CompilerWarm`: their versions are the lock's tool
versions, known before any graph is solved), a closure's jars and a member's compilers are fetched
at once, and `ToolPins`' closures and digests too. assertj from a fresh home on the workstation,
six alternated pairs: resolve 12.6–14.5 → 11.3–11.9 s, build 20.4–22.2 → 18.8–20.3 s, locks
byte-identical (`e2e/BENCH.md`, "Branch `tool-resolve`"). Running each member's tool pinning beside
the next members' solves was measured and won nothing; left out. Open: `ToolPins`' gain is unmeasured, and the background resolve after `jk import`.

**Member solves together, branch `member-solves` (2026-12-04, JK-NTYMY).** Measured first (phase
trace with the pack host's lines, JFR, bytes per fetch): assertj's cold resolve asks 2,204 requests
(787 POMs, each asked once per resolve already: the process's memos serve every member), spends
under 1 s of CPU, and fetches 172 MB, 166 MB of it jars, on a link that carries about 16 MB/s: its
floor there is about 10.8 s. Members' graphs, which read each other's manifests and never each
other's locks, are now solved up to four at once (`MemberSolves`, the Java jk's workspace-lock
class), answers taken in member order so diagnostics, lock sections, packages and progress are as
before; `jk update` stays one at a time. assertj, five alternated pairs: resolve median 11.98 →
11.27 s, build 19.86 → 19.14 s, a small gain inside main's spread; gson about 1 s less in two pairs;
commons-lang (one member) level; every lock byte-identical (`e2e/BENCH.md`, "Branch
`member-solves`"). Open: the bytes (the background resolve after `jk import`), and fetching a
package's next candidates' POM chains ahead, which a faster link would need (JK-EQM0P).

**What the first compile waits for, branch `early-compile` (2026-12-04, JK-R6WBR): measured, not
built.** On assertj's cold build the critical chain is assertj-core's compile (6.8–7.9 s), and its
member answer is the resolve's last in every run (its test graph shares the link with the Kotlin
compiler and the Spring Boot member), so starting a member's steps when its answer is taken wins
about 0.15 s. Its main graph, its whole compile classpath, is decided at 0.33 s and never
re-decided: compiling on it would be worth an estimated 6.5–7 s (18–22 → 11–15.5 s), and needs a
pack event, an early `plan/actions` for one member and early runs in jkd that fill the action cache
(over a thousand lines; the design is in the ticket). jkd's `JK_PHASES` trace now names each
action's package files (`plan.inputs`) and its run (`action.run`) (`e2e/BENCH.md`, "Branch
`early-compile`").

**Early runs, branch `early-build` (2026-12-05, JK-R6WBR): built.** On a resolve that downloads
(lock mode, online, not adopting, not `jk lock`), the Java pack fetches and checksums a member's
main rows the moment its main graph is decided and says so (`pack/event` `early`); jkd plans that
member's compiles alone (`plan/actions` `early`, outside the plan cache, toolchains bound once per
member per plan) and runs them, with the sibling chains, on the job's scheduler, leases and context
while the resolve goes on; the schedule then takes each over under its own action key, reported as
run in this job with its wall and diagnostics. Only compile actions, never a member with declared
processors (discovered ones on the main classpath do run early),
variants or build plugins; a resolve failure stops them and fails as before; frozen, offline, update
and adopting resolves never ask, so warm and no-op builds do what they did. assertj, four alternated
cold pairs (Google's Central mirror alone: Central answered 429), locks identical: build 23.63–28.12
→ 16.31–17.89 s, the build ending 0.2–0.3 s after the resolve; hoplite (Kotlin) the time after the
resolve 9.4–9.6 → 0.1–3.5 s; gson (Error Prone processor: never early) level; the `jk-java` JVM's
peak median 875 → 937 MiB (max 1207) (`docs/design/early.md`, `e2e/BENCH.md` "Branch
`early-build`"). Second round (the review's fixes): a panic on an early goroutine drops that
member's early run, never jkd; a run that saw its inputs move, or whose reads moved, is not taken
over; its workers are trimmed when the job ends; verbs that compile nothing (`format`, `audit`)
ask for nothing (`StepKindDecl.verbs`); the join names what it waits for; `e2e.TestJavaEarlyCompiles`
against the real Java pack. assertj against origin/main, three alternated pairs on 24 CPUs: 21.99–
24.27 → 14.52–17.52 s, 13 of 13 early compiles taken over in each; on 1, 2, 4, 6 and 8 CPUs
(`taskset`, quiet cores) early runs gained 6.3–14.0 s in every pair, so nothing holds them back by
CPU count; the pack host's peak on few CPUs median 663 → 698 MiB, counted as a loss (JK-781AK).
Open: a join, not a per-key wait (JK-WFPVA); members with declared processors (JK-8WFFK); a
CPU-bound resolve unmeasured (JK-NAKRG).
A release blocker of 0.71.0, branch `scala-noop` (2026-12-06, JK-QN589): the early plan plans a
Scala member whole before dropping its compiles, so it resolved the Scala compiler beside the
resolve's own fetch of it; a fresh resolve listed the closure in resolution order and a read-back in
name order, the tool's digest keys every Scala compile, and the second build after `jk test`
compiled the member again (1 in 32 cold runs on four loaded cores; CI run 47631535557). The closure
is one list now (`ScalaToolResolver.install`); the e2e removes the store's Scala compiler between
builds and fails 3 of 3 without the fix. The same split made a build after the store lost its copy
compile every Scala member again in 0.70.2 (read in the code, unchanged since; not run on 0.70.2).

**Lint under `jk guard`, branch `lint-guard` (2026-12-03, JK-42FVY; roadmap decision 10).** The
lint plugin's check steps (`[java.lint]`: Checkstyle, PMD, SpotBugs, detekt, imported or written by
hand) are planned where the verb runs the guard lanes and judges (`jk guard`, `jk test -g`; not
`guard explain` or `freeze`), and no longer under `jk build`, `jk test`, `jk install` or `jk
publish`. `[java.lint] run-on = "build"` restores the 0.70 behaviour; the key is left out of the
steps' keys, so a table moved between the settings replays. One place decides (`PH/LintVerb.java`);
any other plugin's check runs where the jar is built, as before. `jk import` says once that the
lint runs under `jk guard` (`ImportedLint`); `jk guard`'s description names the lint checks. Under
`jk test -g` the tools hold the `java:check-beside-tests` lock, one at a time beside the test JVMs.
Tests: `LintVerbTest`, `ImportedLintTest`, `TestJavaSaysWhatItDoesNotBuild` (lint, lint guard,
lint run-on build), e2e `TestJavaLint` (build plans none, guard runs and replays, a finding fails
guard not build, run-on back in build from the guard's cache), `TestJavaLintBesideTests`
(`jk test` none, `jk test -g` one at a time), `TestJavaImportKeepsLint`, `TestJavaImportLintAsMaven`,
`TestJavaLintCancel` on `jk guard`. The scoreboard was not re-run: its build rows were measured with
lint in jk's build.

**The first build after `jk import`, branch `build-step` (2026-12-03, JK-T5W0C, JK-1EZZN).**
Attributed per phase on the quiet box (`e2e/BENCH.md`, "Branch `build-step`"): the fresh-home
`build -S` losses to the Java-only jk are the resolve its import does and the Go import leaves to
the first build (decided: the import stays as it is; compare import and build together, and the
warm rows, `JK_E2E_SCOREBOARD_WARM=1`, for the build alone). Fixed on the way: the first build
restarted the import's pack host (the jk.toml moved the output tree; jkd now runs such an import
on the manager the build keeps), the jars the resolve fetched for their digests were downloaded a
second time (fetch/get bodies kept in the CAS), and a repository's not-found died with the pack
host process (`JkdFetch` keeps it beside the version-list cache). Open: spock-example's
snapshot repository is still waited out per coordinate on a cold resolve, and mockito's import
(its own Gradle) was not re-measured.

**Release rehearsal, branch `rehearse-real` (2026-12-03, JK-KP94F).** `scripts/release/rehearse.sh`
updates the real previous release (by default its published files, verified by `verify.sh` against
the key its tag's `install.sh` builds in; or built from the tag) to the candidate through
`jk self update` from the local site; since branch `compat-purge` it has the candidate make a Java
project and new, lock, build, test and guard it, then rolls back and updates again (it no longer
holds a project the previous release made to anything); on `main` after a release the
candidate is the next patch, set in the clone. Against the published 0.70.1 it found the next
release's bug: 0.70.2's `jk lock` dropped a 0.70.1 project's guard pin and `jk guard` then refused
it. **Branch `guard-pins` (JK-NRF9X, JK-E20K9)** fixed it three ways, of which two stand: `jk lock` keeps a guard pin whose jar the store holds without asking a
repository, and one it cannot find again stays in the lock while the resolve fails naming it and
where it looked (ordinary dependencies already behaved so: e2e `TestJavaLockKeepsAVanishedDependency`);
and a lock that differs only in `generated-by` is left alone. The third, answering an earlier
release's starter packs from `packs/java/guards/released.txt`, went with branch `compat-purge`
(below): a starter pack is shipped at this jk's version only. `release.yml`'s checks and
build jobs run alone on `workflow_dispatch` or a `v*-rehearsal*` tag, every upload, signing, publish and
environment skipped by a condition on the event; untested on GitHub until the first dispatch
(`gh workflow run release.yml --repo JumpKickOSS/jk --ref main` after the merge).

**0.71.0 is being cut** from the commit that moves the tree's version to 0.71.0 (branch
`rel-0710`: `packs/java/jvm/jk.toml` and its lock, the pack host, the guard packs' pin, the plugin
fixture, the third-party test's SDK, `packs/java/guards/released.txt`'s 0.71.0 lines (the starter
packs' digests are 0.70.2's), `SECURITY.md`'s supported versions (0.71.x), `CHANGELOG.md`'s
`## 0.71.0`, which says what it carries for a 0.70.2 user). The user docs that name the current
release (`README.md`, `docs/user/README.md`, `docs/user/install.md`) move after it is live, as for
0.70.2 (`fad23d84`). The rehearsal on that commit, published 0.70.2 → 0.71.0: `REHEARSAL PASSED`,
the 0.70.2 project's guard and lock files byte for byte through update, `jk lock` and rollback
(`docs/design/release.md`, "The rehearsal against the real 0.70.2").

**The Java pack is built by the released Go jk (branch `pack-build074`, 2026-12-22).** jk 0.74.0 and
its Java pack, pinned by `packs/java/build-jk.sha256`, build `packs/java/jvm`, whose manifests are in
this jk's format and whose lock that release writes; `move-pin.sh` moves the pin to a later release.
The Java-only jk 0.60.0, its pin, the flat-format translator (`e2e/jktree`), the guards that held the
lock to what 0.60.0 read, and every bench arm that ran a Java-only jk are gone.
`prove-bootstrap.sh` builds the pack again with the pack just built and compares the two byte for
byte.

**Released: 0.75.0 (2026-12-27).** Tag `v0.75.0` on `279b79069`. Full CI on the commit (run
52067978029) was green on the three systems; the release workflow's build (52067980512) and
`rehearse.sh` were rehearsed on it, `govulncheck` found nothing in the six executables, and 47 of
jk-examples' scenarios passed with that build (Android is refused; the benches and ports/netty were
not run). The merge gate, performance included, had passed on `beb16e65b`, five commits before, but
for one test's stand-in plugin. The release run 52071142286, the site, the plugin SDK and the
installers uploaded, the GitHub release marked latest; `verify-release` passed (52136391219). From
clean homes the installer installed it and Java projects built and tested on Linux, macOS arm64 and
Windows, Go projects on the first two. An installed 0.74.3 updated to it, and its project built once
its manifest followed the changelog. In a Windows PowerShell 5.1 window the installer refuses ("no
build for"), as every release's since 0.70.0; the site serves main's corrected `install.ps1` since
the same day, which installs there. The tap, the bucket
and jk-examples name it. The pack is built by it (`packs/java/build-jk.sha256`).

**Released: 0.74.3 (2026-12-25).** Tag `v0.74.3` on `c5e47defd`: on Windows nothing jk starts opens a
console window. The merge gate passed whole, performance included; full CI on the commit (run
51859127431) was green on the three systems, with the Java window test on Windows; the release
workflow's build (51859130064) and `rehearse.sh` were rehearsed on it. The release run 51861738173,
the site, the plugin SDK and the installers uploaded, the GitHub release marked latest;
`verify-release` passed (51865243886). From clean homes the installer installed it and Go and Java
projects built and tested on Linux, macOS arm64 and Windows, where a Go test that fails in a console
window passed. An installed 0.74.2 updated to it. The tap, the bucket and jk-examples name it.

**Deleted: 0.70.2 to 0.74.2 (2026-12-25),** by the owner's decision: their GitHub releases, site
directories and plugin SDK versions; the tags remain. The release index withdraws 0.74.1 and 0.74.2,
whose users move to 0.74.3, and says project form 1 is defunct.

**Released: 0.74.2 (2026-12-25).** Tag `v0.74.2` on `4e4f2c347`. It replaces 0.74.1, whose
installers have no build provenance. Full CI on the commit (run 51820632158): every Linux and Windows
job green, the self-host performance job among them, and the end-to-end suite on macOS; GitHub
cancelled the macOS checks, which passed on a Mac by hand. The merge gate's performance stage was
over its limit in one row (`body-edit-after-idle`, 2.53 s of 1.9 s, on a loaded machine), and the
owner waived it. The release workflow's build and `rehearse.sh` were rehearsed on the commit. The
release run 51826313249, the site, the plugin SDK and the installers uploaded, the GitHub release
marked latest. `verify-release` passed on it (51848549531). From clean homes the installer installed
it and a new Java project built, tested and guarded on the pack fetched at first use on Linux, macOS
arm64 and Windows, where `jk.exe`'s Authenticode signature is valid. An installed 0.74.1 updated to
it; its Java project was locked, tested and guarded once `jk-guards.toml` named the starter guard
pack at 0.74.2. The tap and the bucket hold it, and both were installed from.

**Withdrawn: 0.74.1 (2026-12-25).** The release index names 0.74.2 as its successor, and its GitHub
release is a draft again, so the daily `verify-release` no longer reads it: the run over every public
release passed (51848762419). A home on 0.74.1
left running, with no `jk self update`, moved to 0.74.2 at its first check, within four minutes.

**Released: 0.74.1 (2026-12-25).** Tag `v0.74.1` on `0206a5af0`. Full CI on the commit (run
51781997454): every Linux and Windows job green; its macOS jobs did not run (GitHub cancelled the
node seed), so the checks and the end-to-end suite ran on a Mac by hand: two failures, one a test
that reads a sentence macOS's memory pressure changes, one a shell that machine lacks. The release
workflow's build and `rehearse.sh` were rehearsed one step earlier, on `493128a0b`. The release run
51799872507, the site, the plugin SDK and the installers uploaded, the GitHub release marked latest.
`verify-release` fails on it (51803744786): `SHA256SUMS` lists `install.sh` and
`install.ps1` since this release, and the release workflow attested every other file it lists but not
these two. Every ed25519 signature and Sigstore bundle verified, and the provenance of every other
file and of `SHA256SUMS`, which holds the two digests. The workflow attests them from the next release on. From clean homes the
installer installed it and a new Java project built, tested and guarded on the pack fetched at first
use on Linux, macOS arm64 and Windows, where `jk.exe`'s Authenticode signature is valid. An installed
0.74.0 updated to it; its Java project was locked, tested and guarded once `jk-guards.toml` named the
starter guard pack at 0.74.1, as the release notes say. The tap and the bucket hold it, as scripts,
and both were installed from.

**Released: 0.74.0 (2026-12-22).** Tag `v0.74.0` on `2b0ab509`. Full CI green on `18b6dc94` (run
51028160016), from which the tag differs only in a unit test, the release workflow and its
documentation; the push's checks green on the tag's commit; `rehearse.sh` passed on it (the published
0.73.1 updated to it, rolled back, updated again). The self-host performance job failed there on one
row, a body edit at 0.45 s of 0.4 s, a limit set on the workstation, where it takes 0.19 s
(JK-9JGZ7). The tag stood first on `18b6dc94`: that release run (51078471243) failed once on a unit
test's timing, then in the publish job, which did not pass `JK_RELEASE_NEW_INDEX` for the site's
first release index; it published nothing. The release run 51103976208, the site with its first
`INDEX`, the plugin SDK and the installers uploaded, the GitHub release marked latest,
`verify-release` passed (51109295028). From clean homes the installer installed it and a new Java
project built and tested on the pack fetched at first use on Linux, macOS arm64 and Windows, where
`jk.exe`'s Authenticode signature is valid; on Linux and macOS a Go module's tests passed with no
pack fetched. An installed 0.73.1 updated to it and its Java project built, `jk-guards.toml`
unchanged. The tap and the bucket hold 0.74.0; neither was installed from. jk-examples is on it. To
know: `jk self update` from 0.73.1 says the agent wiring was not re-applied (run `jk agents` in each
project), `jk self rollback` to 0.73.1 is refused (0.73.1 left no record of what it installed), and
0.74.0's installer does not install 0.73.1.

**Released: 0.73.1 (2026-12-17).** Tag `v0.73.1` on `81740164`; full CI green on the commit (run
50099233849; the macOS checks on their second attempt, the first cancelled with no runner), the
release workflow's build rehearsed on it (50099239409) and `rehearse.sh` passed on it (the published
0.73.0 updated to it, rolled back, updated again); the release run 50223469831, the site, the plugin
SDK and the installers uploaded, the GitHub release marked latest, `verify-release` passed
(50226840692). From clean homes the installer installed it and a Java project built on the pack
fetched at first use on Linux, macOS arm64 and Windows, where `jk.exe`'s Authenticode signature is
valid; on Linux a Go module built with no pack fetched. The tap and the bucket hold 0.73.1; neither
was installed from. Not done: the scoreboard and jk-examples on the tip, an update from an
installed 0.73.0 outside the rehearsal, the Sigstore bundles outside the workflow. Known in the
release: `jk code rename --also comments` rewrites a configuration key that only contains the
member's name, and a path to another file of a renamed type's name (as 0.73.0 does).

**Released: 0.73.0 (2026-12-16).** Tag `v0.73.0` on `554cf09d`; full CI green on the commit (run
49873009173; macOS e2e on its second attempt, the first cancelled with no runner; the self-host perf
gate job has no runner and is skipped), the release workflow's build rehearsed on it (49873015884)
and `rehearse.sh` passed on it; the release run 49888158100 (`build.sh: reproducible`), the site, the
plugin SDK and the installers uploaded, the GitHub release marked latest, `verify-release` passed
(49919636574). From clean homes the installer installed it and a new Java project built on the pack
fetched at first use on Linux, macOS arm64 and Windows, where `jk.exe`'s Authenticode signature is
valid; `jk self update --check` on Linux and macOS says it is the latest. The update from 0.72.0 was
exercised by `rehearse.sh` only. The tap and the bucket hold 0.73.0; neither was installed from. Not
done: the scoreboard and jk-examples on the tip (jk-examples' `main` stays at 0.72.0), a Go module
built without the pack, and the Sigstore bundles outside the workflow. Known on the commit: two Go
environment tests fail on macOS outside CI, and one graph-service timing test failed once under load.

**Released: 0.72.0 (2026-12-12).** Tag `v0.72.0` on `eae05d32`; full CI green on the commit (run
48919680277; the self-host perf gate job has no runner and is skipped), the release workflow's build
rehearsed on it (48919683407) and `rehearse.sh` passed on `a59e9626`, three commits earlier (the
commits between change the release workflow, a line of its doc and `jk import` beside two build
tools); the release run 48925036742 (`build.sh: reproducible`, both `jk.exe` Authenticode-signed),
the site, the plugin SDK and the installers uploaded, the GitHub release marked latest,
`verify-release` passed (48993679566). From a clean home on Linux the installer installed it, a Go
module built without the pack and a new Java project built and tested on the pack fetched at first
use; a home on 0.71.1 that had built a Java project updated with `jk self update`, and the project
tested and guarded with its `jk-guards.toml` untouched. On six systems (Linux, two WSL guests, two
Windows hosts, macOS arm64) the installer was run into a home that did not exist and `jk build` run
twice in this repository: Linux and one WSL guest green both times; the other WSL guest and one
Windows host failed tests in the first build and passed the second
(`workspace.TestParseLockIsLinear`; `TestSpawnEndToEnd/concurrent_spawns_elect_one_daemon` and
`pipeline.TestWorkspaceRunAcrossDaemons`); macOS failed `TestGoldenGoVerbs` (`agents`,
`workspace_warning`) both times, the tests comparing `/var` with `/private/var`; the other Windows
host failed `e2e.TestHousekeepingVerbs` both times (`jk cache nuke`'s rename of the cache directory,
Access is denied: the client renamed while the stopping jkd still wrote into it; fixed since). `jk.exe`'s Authenticode signature is valid on both Windows hosts. jk-examples'
`main` is at 0.72.0 (46 of 46 at its root with the release). The tap and the bucket hold 0.72.0; the
formula installed and passed `brew test` on macOS arm64, the Scoop manifest was not tried (no Scoop
on the Windows hosts). Not checked: the Sigstore bundles outside the workflow, and a Windows
terminal that is not elevated.

**Released: 0.71.1 (2026-12-08).** Tag `v0.71.1` on `f03b0e5e`; full CI green on the commit (run
48073843140; the self-host perf gate job has no runner and is skipped), the release workflow's build
rehearsed on it (48073849837) and `rehearse.sh` passed; the release run 48097880609 (`build.sh:
reproducible`), the site, the plugin SDK and the installers uploaded, the GitHub release marked
latest, `verify-release` passed (48118611517). From a clean home on Linux the installer installed
it, a Go module built without the pack and a new Java project built and tested on the pack fetched
at first use. On six systems (Linux, two WSL guests, two Windows hosts, macOS arm64) the home was
deleted, the installer run and `jk build` run twice in this repository: every system ended green
and jk.exe's Authenticode signature is valid on both Windows hosts; two first builds failed on one
test each and passed on the second (`TestPlanCacheInvalidation/a_source_file_removed_from_a_declared_tree`
on a WSL guest, `proc.TestAReleaseTheFileCouldNotTakeIsRecordedOnceItCan` on Windows). No home
updates to it with `jk self update` (the signatures' format changed): the installer is run again.
jk-examples' `main` is at 0.71.1 (46 of 46 at its root with the release). The tap and the bucket
hold 0.71.1; the formula installed and passed `brew test` on macOS arm64, the Scoop manifest was not
tried (no Scoop on the Windows hosts). Not checked: the Sigstore bundles outside the workflow.

**Released: 0.71.0 (2026-12-06).** Tag `v0.71.0` on `2c201e22`; full CI green on the commit (run
47641765185; the self-host perf gate job has no runner and is skipped), the release workflow's build
rehearsed on it (47641767687) and `rehearse.sh` passed from the published 0.70.2; the release run
47647162635 (`build.sh: reproducible`), the site, the plugin SDK and the installers uploaded, the
GitHub release marked latest, `verify-release` passed (47674360467). From clean homes on Linux,
Windows and macOS arm64 the installer installed it, a Go module built without the pack, a new Java
project built, tested and passed its guard on the pack fetched at first use, and jk.exe's
Authenticode signature is valid; a 0.70.2 home that built a Java project updated, built and guarded
with `jk-guards.toml`, `jk.toml` and `jk-lock.toml` untouched, rolled back and updated again. Not
checked: the Sigstore bundles outside the workflow (no cosign here), the update on Windows and
macOS. jk-examples' `main` is at 0.71.0 (every scenario ran against the candidate, the plugin
example and quarkus-rest again with the release). The tap and the bucket still hold 0.70.2: their
commit is the operator's, by hand (`docs/design/release.md`, step 14). Before the tag two faults
were found by CI on the candidate and fixed: a test's write of the graph's page budget raced the
trimmer (test only), and the Scala compiler's jars were listed in two orders, which with this
release's early plan sometimes compiled a Scala member again on the build after a first resolve
(JK-QN589).

**Released: 0.70.2 (2026-12-04).** Tag `v0.70.2` on `5a316283`; `verify-release` passed (run
47397496406) and a clean home installed, created, built and tested a Java project on Linux, Windows
and macOS arm64. The same day 0.70.0 and 0.70.1 were withdrawn on the owner's decision (on Windows
they opened a network-share path an agent named, JK-TB3KA): their GitHub releases, their directories
under jumpkick.build/releases and the plugin SDK's 0.70.0 and 0.70.1 are deleted, and the SDK's
`maven-metadata.xml` no longer lists them; the git tags remain. jumpkick.build serves 0.70.2 as the
only Go release. It was cut from the commit that moves the tree's version to 0.70.2 (branch
`release-0-70-2`: `packs/java/jvm/jk.toml` and its lock, the pack host, the guard packs' pin, the
plugin fixture, the third-party test's SDK, `packs/java/guards/released.txt`'s 0.70.2 lines,
`CHANGELOG.md`'s `## 0.70.2`, which says what it carries for a 0.70.1 user). Since 0.70.1 the
`verify-release` workflow is enabled and has passed for 0.70.0 and 0.70.1 (`verify.sh` follows the
site's redirect, `e3bf51b4`). jk's own Homebrew tap and Scoop bucket (`JumpKickOSS/homebrew-tap`,
`JumpKickOSS/scoop-bucket`) hold 0.70.2's formula and manifest, committed by hand; from the next
release `scripts/release/channels.sh` writes them from the release's files, checked against the
signed `SHA256SUMS`, and the operator commits and pushes them (`docs/design/release.md`, step 14).

**Released: 0.70.0 (2026-12-02).** Tag `v0.70.0` on `126e9054`, CI green on that commit (all
thirteen jobs). The first release build stopped in its checks (the e2e package under `-race` outran
go test's ten minutes; nothing was published), so the tag was moved once, before anything was
signed, to the commit that leaves that package to CI. jumpkick.build/releases serves 0.70.0 and
`latest/LATEST` names it; jumpkick.build/repo serves the plugin SDK 0.70.0 beside the older
versions; jumpkick.build/install.sh and install.ps1 are this tag's. From a clean home on Linux the
installer installs `jk 0.70.0`, `jk self update --check` says it is the latest, a Go module builds
with no pack fetched, and a Java project's first build downloads and verifies the pack (108 MB).
Verified after publishing: the ed25519 signatures and every archive against `SHA256SUMS`
(`scripts/release/verify.sh`, without cosign). Not done at this writing: the `verify-release`
workflow (disabled in the repository's settings), the Sigstore bundles checked with cosign, the
macOS and Windows clean-home checks, the Homebrew tap and Scoop bucket, jk-examples' branch.

**Released: 0.70.1 (2026-12-03).** Tag `v0.70.1` on `dc90209e`, CI green on that commit (all
thirteen jobs); the commits between the version bump and the tag change tests only (five that
assumed work fits a product time budget or read state unlocked, found one per CI run on loaded
runners). jumpkick.build/releases serves 0.70.1 and `latest/LATEST` names it; jumpkick.build/repo
serves the plugin SDK 0.70.1 beside the older versions; the installers are unchanged from 0.70.0
(the served `install.sh` is this tag's). Verified after publishing: the ed25519 signatures and
every archive against `SHA256SUMS` (`scripts/release/verify.sh`, without cosign). From clean homes
on Linux x86-64, macOS arm64 and Windows x86-64: the installer installs `jk 0.70.1`,
`jk self update --check` says it is the latest, a module with `go 1.23` builds with no Go on PATH
and no pack fetched (Linux and Windows download Go 1.27.4; the Mac found Homebrew's, so its
download was not exercised), a Java project from `jk new` builds, tests and passes guard, and the
Windows executables' Authenticode signatures are Valid. An update on each of the three: a home on
0.70.0 with a `jk new` project (guard pack pinned at 0.70.0), `jk self update` says
`Updated jk 0.70.0 -> 0.70.1` and fetches the pack's 0.70.1 files, then build, guard and test pass
with `jk-guards.toml` and `jk-lock.toml` byte-identical. Not done: the `verify-release` workflow
(disabled in the repository's settings), the Sigstore bundles checked with cosign, the Homebrew
tap and Scoop bucket (the repositories do not exist yet), jk-examples' branch. What follows is
what 0.70.1 carries.

**For 0.70.1 (branch `oldgo`).** A Go module whose `go` line is older than 1.24 failed on
a machine without a newer Go: 0.70.0 downloaded the line's last patch (1.23.12) and `go build -json`
does not exist before 1.24. The Go harness now has a floor, Go 1.24 (`gopack.Floor`): the go line is
a minimum raised to it, a download is a current release, an older install is passed over, an exact
request below it is refused before anything runs (`docs/user/workbench.md`, "Which Go builds a
module"; `CHANGELOG.md` 0.70.1). Branch `lockloop` (JK-XQ25N): `jk lock` over a lock missing a pin
a build demands (a Kotlin compiler plugin's `[[plugin]]` row deleted, or never written by a
pre-release jk) said "up to date" because the manifests had not moved, and the build sent the user
back to `jk lock`; a lock job now never resolves frozen, so every pinned kind is written back with
nothing moved, and `jk lock -F` skips the plan cache (`e2e/BENCH.md`, branch `lockloop`).
Branch `impfix`: `jk import` takes a build root's
`settings.gradle*` again (the Java pack's descriptor gives it the role `import`); converting an old
lock whose every member is refused (an Android project) replaces it, so every verb gives the
refusal (`protocol.IsRefusal`: an error of kind `unsupported`); `jk gradle` and `jk mvn` follow the caller's `HOME` (`tool/resolve`'s
`envDefault`: `GRADLE_USER_HOME`, Maven's `user.home`; `argvDefault`: Gradle's `user.home`), as do source dependencies' Gradle and Maven
builds.

What this repository holds against each phase. "Done" means code with tests that pass here
(`go test -race -short ./...`, `go test ./e2e ./packs/java`); "vetted" means `GOOS=windows|darwin go
vet` passes and nothing was run on that platform (since branch `ports`, 2026-11-28, the suites run on
macOS arm64 and Windows 11 amd64 through `scripts/remote-check.sh`: see "Platforms" below). Nothing below has run against the Java engine,
and nothing has run on macOS or Windows.

**Phase 0 — contracts and conformance.** Done: the three contracts as JSON Schema
(`protocol/schema`; 24 client methods and `$/cancel`, with the `graph/*` family; ten more, the housekeeping family, on branch `verbs`), Go types,
examples, 10 conformance transcripts, the AsyncAPI document, the JSON-RPC envelope spike. Not done: the gate (schemas
validate every message the Java engine sends in a self-host build) was never run; the Java
string-literal goldens (`-O jsonl` bytes, TUI screens) are not lifted; no TypeScript 7 spike.
Conformance transcripts are schema-checked; handshake, ping, status, cancel and suspend are
replayed against a daemon, `pack-describe-plan` and `worker-execute` against jkd's pack and worker
side (`internal/pack/conformance_test.go`); `graph.jsonl` is not replayed.

**Phase 1 — `jk` in Go.** Done: build, test, run, history, results, details, flaky (detection, quarantine, issue and release: branch `rest`), slowest, guard, audit, deny (branch `quality`),
status, daemon, doctor, config, env, completion, mcp (stdio relay), web, decide and code, in text,
ANSI and `-O jsonl` (`-O json` is refused with a hint to `jsonl`: there is no one-document form);
failed tests are named with their messages in plain and ANSI output whether a
pack reports them as cases (Go) or diagnostics. `jk run` builds a program and starts it in the
client with the terminal attached (Go and Java, below). A closed stdout (`jk build | head`) no longer
cancels the build: jk stops writing, follows the job to its end and exits with its status (Unix; the
Windows side is vetted only); a run cancelled before any step came to a result keeps its record but
leaves `target/jk-results.md` to the last run that did something. `jk test` selects tests
(`-S <container>[#case]`, `--case`, `-s/--suite`, `-A`, `-I/-E` tags; branch `plan-cache`): the
selection reaches every pack in the plan request, and a job whose selection sets a part that a
pack planning tests does not report applying (`PlanResult.appliedTests`) fails with that said, from
the CLI and MCP alike, instead of running every test (the Go pack applies containers and cases; the
Java pack every part, since the integration on branch `integ`; branch `jdkpick`, JK-P2FBR: the Java
pack's class scan reads `[java.test] extra-src` roots, and its member read is read again when a
member's layout moved, so `-S`/`--case` find guava-tests' classes and a test moved into
`src/test/java` without a jkd restart, `TestJavaSelectUnderTestExtraSrc`). A selection that
matches no test is never green (JK-M01H9, `internal/pipeline/emptyselection.go`): a container
every pack lists in `PlanResult.unmatchedTests` (Go and node say; a pack that cannot tell lists
none) refuses the job before it runs, and a selection under which no test case ran fails after it,
both exit 2 naming the selection (`TestEmptySelectionGo`, `…Node`, `…Java`). A suite every pack
lists in `PlanResult.unknownSuites` (the Java pack says) refuses the job the same way, listing the
pack's `suites`; a suite name that reads as a test container or case, there or in a pack that applies
no suites, gets the `tests=[…]` / `-S` selection that runs it (JK-WD1MD, `TestUnknownSuitesGo`, `…Java`). `-p/--profile` sends `BuildRequest.profile`
after checking the root declares the profile (no pack applies a profile yet); `--update-lock`
resolves in update mode, and `jk update <names>` moves only those (branch `java-reach`); `-r` and
`-F` redo every action, a stateful one from a reset state, so a Java compile is full as under the
Java jk's rebuild (it used to find its Zinc analysis up to date and compile nothing; branch
`integ`, `TestForceRedoesStatefulActions`, `TestJavaForceCompilesEverything`); `-M` is accepted and ignored (jkd writes no timeline); `jkx` (`jk tool run`) runs a tool by
coordinate (branch `zero`, below). Not done: the IntelliJ and VS Code clients (plan §10.3) are not
served by jkd; the Java engine does not
speak this contract, so the client drives only `jkd`; `e2e/cli` scenarios are not re-expressed; the
latency bars (`--version` ≤ 4 ms, warm no-op ≤ 66 ms, binary < 40 MB) were measured only by the
2026-11-27 review, on a three-file Go module (met), not on a large tree.

*Group roots (branch `ws-root`, JK-6YBFA).* A `jk.toml` with `[workspaces]` was parsed
(`workspace.LoadGroup`, `Group.Select`) but no verb ran there: `jk build` at jk-examples' root
said "in no jk workspace or project". The client now runs a group verb in every member the
selection names, one job each on jkd's one scheduler, one after another in the order the root
lists them (the core reads no language's dependencies between members: a member that needs
another is listed after it), and prints one total (`cmd/jk/group.go`); jkd answers the selection
with its packs' claims (`workspace/group`, `internal/pipeline/group.go`), so a member known only by
a `go.mod` counts. Excluded members are named with their reason and the root profile that adds them
back; a failed member fails the run and the others still run; `run`, `dev`, `watch`, `publish` and
`release` are refused. `TestGroupRoot`. Since branch `gap-sched` (JK-S1VF5) every member's job is
submitted at once and jkd's one scheduler runs them under its memory leases and CPU slots (no
limiter in the client); each job writes into a buffer of its own, printed whole in the listed order
once it and every member before it are done, a live terminal showing one line of progress, so the
three output modes read as before. Members are independent: jk reads no order between them (a
member that needs another's product waits for dependencies between workspaces, JK-TVY3F). A plan holds every pack host it
calls until it ends (`planHolds`), since a host asked to yield between `member/read` and
`plan/actions` came back without the members it had read. No lock or single flight that such plans
wait on is held across a host start, which may wait for the memory their held hosts keep: the pack
catalog's ask and a toolchain bind ready (start and hold) their host first and take the lock after
(`Host.Ready`, `toolchain.PackIndex`; JK-ZTP8N: a fresh home's root build stalled for good on it),
and a yield asked of a host still starting takes effect when its first request ends. A lease that
a held lease waits for (an execution's children under its host's or worker's lease) goes first in
the ledger's line and never waits for room that only the line frees (`docs/design/leases.md`
section 23; JK-VEZWM: at 4 GiB the root build stood still for good, hosts' children behind a host
start that waited for those hosts). jk-examples' root: 46 workspaces build
in 57–85 s from a fresh home (174–210 s one at a time) at a 7.4–7.6 GiB peak (3.3–3.7), 7–8 s up to
date after it (35 s: the first build's planning answers stop holding, see `e2e/BENCH.md`) and 0.2
s after that (2.5–2.7 s). The `AGENTS.md` refresh after every build job takes the members' packs from
the workspace and project/info reads a member through the plan cache, so neither starts a pack host
for what is known (JK-XHNTM, branch `shared-host`): the build up to date after the first is 1.7 s
with 5–6 host starts (4.5 s and 35 before), `TestJavaRefreshAndInfoStartNoHost`. MCP's job tools (build, test, publish) refuse at a group root, naming the members to call them
with and the excluded ones (`front` `groupRoot`, JK-MS1F7; `TestGroupRoot`).

*Starting and importing projects (branch `lifecycle`).* `jk new` (alias `create`), `jk init`, `jk
template list|lint` and `jk import` are the neutral `project/*` family (`protocol/project.go`): jkd
picks the pack from the descriptors (`project/new`, or the pack whose `nativeFiles` give the file
the role `import`), serves it from a directory that need not be a workspace yet (a pack manager
rooted there, `Pipeline.managerFor`), and keeps the neutral half: a project made under a `jk.toml`
(up to a repository's top or the home; not under a group root; not with `-N`) is listed in that
root's `[workspace] members` (`workspace.AddMember`, line-preserving, idempotent, globs honoured),
and a project of its own is wired for agents (`agents/setup`). The Java pack answers with jk's own
code (`PH/Projects.java`: `NewProjectOps`, `TemplateLint`, `ProjectImport`, `NewGroupGuess`); the
templates are written in jkd's format and the importer renders it (branch `rewriter`, below). MCP `new` and `import` call the same family. `jk repo
login|logout|list` write jkd's credential store (`creds.Record`, owner-only, the secret on stdin);
`TestJavaShip` publishes with a login stored that way. Measured (load 8, one series each): a warm
`jk new -t app` 0.25–0.29 s against the Java jk's 0.44 s; 0.8 s from no daemon. Tests:
`TestJavaNew`, `TestJavaImport`, `TestRepoVerbs`. Not done: no interactive form (flags and the
template's defaults answer, as the old client without a terminal), no `--frontend` or Node
projects (a Gradle import runs since branch `ide-imp`, its Gradle
download through jkd's fetch since branch `solid`); `repo login <id>` needs `--url` unless the id is a host; no device-flow `jk
auth` (tokens on stdin are stored since branch `zero`), `mvn`/`gradle` passthrough, `jshell`, `node`/`npm`,
`library`, `repo search|refresh` (git and path dependencies since branch `tk-source-deps`). The pack host and
its workers now take `user.home` from the `HOME` jkd always gives them, and end without one (the JVM read the account's password-database home, so
a jkd under a private `HOME`, as in every test, still read the account's `settings.xml` and git
config).

**Phase 2 — `jkd`.** Done: sockets and discovery, sessions, jobs with drain, journal, results file,
agent report, CAS and action cache, toolchain store, one scheduler with leases (see "The daemon's
robustness" below for containment and admission), an
ETA from step history, HTTP API with SSE, web UI, MCP at `/mcp` (it lists only tools with a backend:
deps, why, outdated, update, graph and slowest answer over the packs' deps/* family and the journal
(branch `agents`); run starts, tails and stops the app (branch `verbs`), and its refactoring backend does
rename, delete, move (static members) and pull up (branch `rest`), so extract_interface answers that it is not available;
one job-kind list, the pipeline's), the code graph, and the Java pack
through the real binaries. Suspend now stops the processes of a job's exec actions (SIGSTOP/SIGCONT
to their process groups; thread suspension on Windows, vetted only) besides starting no new step;
actions running on a shared worker (the Java pack's javac pool) are not stopped, they finish. A
soft memory limit is set at start (GOMEMLIMIT, else `--memory-limit`, else a sixteenth of host
memory within 768 MiB..2 GiB). A job's declared secrets (of what a `.env` file of the root or a
member declares, the values of credential-named variables and what looks like a secret in the others, the `[env]` names that read the environment, what a manifest's credential-named
settings take from it, values of 6 characters or more, no variable that says a place and no directory
above the workspace or the homes) are masked as `***` where its events are appended (`internal/secrets`,
`daemon.Job`), so clients, the journal's record, details and results never hold them, and in what a step prints and
reports before jk reads or stores it (`internal/pack/masked.go`; `docs/user/workbench.md` lists what is not
covered), and in jkd's log; a record's arguments and credentials jkd resolves itself are not masked. `/api/history`
reads pages until its limit of records match. 2a (delegating whole builds to the Java engine) was
skipped. Not done: the explain forecast (why a past run's steps ran is done, branch `verbs`), credentials beyond jkd's host files, image
build (the guards lane: branch `quality`, below); the self-host gate is met for this Go repository and for jk's Java tree (`jk build -S`, 64 of 65
members; see the Java pack below); idle RSS and cold
start against the Java engine are measured only inside `TestBenchJava`. The dashboard (`web/`, a Solid
page that jk builds) calls only the routes jkd serves (`internal/httpapi/ROUTES.md`). A job that is turned into a failure after its build (jk run with no program) is
journaled as succeeded first.

**The Java pack** (`packs/java`; host and workers in the Java tree `packs/java/jvm`, module
`server/pack-host`, cut from branch `wip/pack-host` of the Java-only jk at the cutover). Done, through the real `jk` and `jkd` (`e2e/java_test.go`,
`e2e/selfhost_test.go`, `packs/java/java_pack_test.go`): jkd loads the pack, takes its table's
toolchain kind from its describe file, starts the JVM host on a Java member's first use on a JDK its own toolchain service
found, or downloaded itself when none satisfies it (branch `hostjdk`, JK-36XDN: Eclipse Temurin 25
pinned per platform in `packs/java/host-jdk.json`, `pack.json` `host.toolchainDownloads`; verified,
installed into the toolchain store, no JVM involved; `TestHostToolchainBootstrap*`,
`TestJavaFirstRunNoJDK`; proven on Linux, the macOS and the Windows test hosts), and starts no JVM
for a Go-only workspace. Single module, a three-member workspace with
Lombok, a mixed Java + Go workspace, and **jk's own Java tree: `jk build -S` compiles and packages
64 of its 65 members green** (about 6,000 sources; ErrorProne and NullAway on 60 members through
`[java.javac.plugins]`, Lombok, `[java.test] fixtures`, `[java.resources] filtered`, plugin manifests at a module
root, the engine's and the CLI's fat jars with jk's bill of materials, pack-host's lib dir, members
at `[java] version = 17` compiled with `--release` by workers on the pack's JDK 25), and the next run is a
0.6 s no-op (`e2e/BENCH.md`: walls level with or faster than the installed Java jk except cold, 53 s
against 43 s on its warm engine; measured on the flat-format tree before the format change, which
jkd no longer reads; on a rewritten copy `TestSelfHostJavaTree` now gives 57–58 s cold, 1.6 s no-op,
2.3–2.8 s body edit (two runs), against 54 s, 1.8 s and 2.6 s before; on branch `java-tests` 50–51 s cold, about 10 s slower than `main`
the same hour, not explained, with no-op and edits level). The one member left is `clients/intellij`: its `[java.intellij]`
battery is reported as not supported yet and planned no actions. The jkd-built pack host runs and
describes itself byte-for-byte as the one the Java jk builds. Every member, jk's own tree's
included, is read one way: its `jk.toml` in jkd's format, classpaths from the pack's section of
jkd's lock (the test copies are locked by this jk's `jk lock`, branch `compat-purge2`). Tests (`jk test`) run jk's
default suite (every tag a `[test.suites.*]` claims left out) in jk's test environment (sandboxed
homes under the jk home, `[test] env`, `[java.test] jvm-args`, system properties) with jk's
launcher's sandbox flags (`SandboxJvmFlags`: JUnit extension autodetection, the short `@TempDir`
factory, the shared test caches), on the member's JDK unless it is older than the pack's (then
`[java] version` is a language level and the suite runs on the compiler's JDK, as under jk's
engine). One `jk test` of the whole tree through `TestSelfHostJavaTests` (`e2e/BENCH.md`, "POMs, split
suites, the caller's environment"): 18,089 cases in the 56 members that have tests, 17,932 passed,
60 failed, 97 skipped, in 4.5 minutes (18.5 before) at a 7.3 GiB peak for the whole process tree
(4.5 before). That wall was inflated: the copy held the worktree's `.git` file, so jk's tests that
run git after every class ran it against the real checkout (`copySource` now leaves it out); with
a repository of its own the copy's whole suite takes 112–115 s at a 6.5–7.7 GiB peak, 63–64
failures, not classified again (`TestRuntimeHostsJkd`, `e2e/BENCH.md` "Runtime hosts"; the
installed Java jk on the same copy: 204–205 s at 10.7–11.0 GiB). Of the 60 then, none was the pack's: 22 print `Picked up JAVA_TOOL_OPTIONS` and 14 bind
sockets too long for the JDK, both from the harness's private `user.home`; 17 run `git` in the copy
because jk reads the rewritten root's `[workspace] members` as no workspace; 3 parse the rewritten
root manifest; 4 expect jk's `target/test-classes` layout (`server/engine` 36, `shared/core` 10,
`clients/cli` 9, `shared/plugin-sdk` 4, `server/guard` 1; the 15 outside the engine and cli also
fail on `main`). `clients/intellij` is not built. On a third run 41 suites replay
and 15 run (those that start programs, list the environment or reach the network). A test result is keyed on what the tests were found to read (`packs/java/DESIGN.md`):
the caller's variables by name (value digest or unset), files outside the classpath by content
with their directories' listings (jk's JFR recording, `SuiteReads`), the JDK exactly. What a run
read is found by running it, so it is a two-level key (branch `testkeys`): the worker reports the
reads beyond the planned key (`ExecuteResult.reads`), jkd stores the result under the key they give
valued now and keeps the names under the planned key (`internal/action` read sets,
`internal/pack/reads.go`); a lookup values each kept read set again. The first run's result counts:
`jk test` after `jk build` replays (it ran again before, the read set being keyed only from the
second run; `TestJavaFirstTestAfterBuildReplays`, `TestReadsKeyTheFirstRun`). A test action is
answered by its newest run alone (`action.LastRun`, `internal/pack/lastrun.go`): jkd keeps beside
the records how the last run under each planned key ended, and replays only a green, kept run whose
reads hold now, so a plain `jk test` says what `jk test --rerun` would; an environment seen before
runs again (`TestJavaNewestRunAnswers`). A selection's action carries its whole suite's
(`TestReporting.whole`), which jkd keys and never runs: the selection answers only while that key's
last run is not red, and a red selection holds it red (and fresh, when it ran past the tool's
cache). With no last run of its own a machine takes the remote's result under the planned key,
then over its read sets. Such a result reaches other machines through the remote cache (branch
`gofix2`, JK-E9FP5): a read set fit to leave the machine (workspace-relative files, no
credential-named or `.env` variable, a set variable only under the team's key seed) uploads as one
of eight write-once slot records of the planned key, beside its result; a machine that misses
locally gets the slots in the planned key's own remote lookup, values each set with its own
variables and files, and asks for every candidate key in one more lookup; a read set that names a
path outside the workspace or a credential's variable is refused, and the result's key is always
made locally. The same rule holds for the planned key: an env input's value, and key material a pack
marks as made of variables' values (`KeyItem.env`) or of a file that may hold a login
(`KeyItem.personal`), enter it sealed, and with no seed or a credential's variable the action is
host-only: neither uploaded nor asked for (`internal/pack/envkeys.go`). A credential's variable is
one by its name, by a `.env`, or by a credential-named setting of any member or included project that takes it, whatever
its value's length: the job's `secrets.Set`, which the masks, the planning answers and the runs
share and which grows as the job learns of its workspace. Values enter a shared key as an HMAC under the seed (`JK_CACHE_KEY_SEED`, `[cache]
key-seed-file`, else the service's `GET /v0/key-seed`); read-set files are pruned with the last
record naming them (`READS`) (`internal/action/remotereads.go`, `seed.go`,
`TestReadKeyedResultsShareThroughTheRemote`, `TestRemoteCacheSharesReadKeyedTestResults`; user
page `docs/user/remote-cache.md`). One that lists the environment's names (Spring binds its properties so)
is keyed, as jk's engine keys it, on the names the caller's shell holds (the plan's readable
`envNames`) besides the values it read, through the map as by name
(`TestListingTestsAreCachedOnTheNamesAndTheValuesRead`, `TestJavaListingSuiteReplaysAfterBuild`);
one that starts a program or reaches another host is not cached. `jk test -U`'s e2e test resumes the VM
before it detaches (branch `testkeys`, JK-BV59S: a client that closed after the handshake raced
the JDK's agent and left the test JVM suspended at start, `e2e/BENCH.md`). The
test JVM starts from the job's environment (`Action.jobEnv`, handed in `worker/execute`'s `jobEnv`;
jkd's minimal one for a job that carried none) under the module's `[env]` policy as jk applies it
(`strict`: jk's allow-list and the declared names; `scope`: the names it matches), and only what the
policy lets it see is keyed; the JVM option variables pass and are keyed whatever the policy. The
plan runs in the job's environment (`planEnv: *`, bound as jk's `RequestShell`), so `[test] env`'s
`${VAR}` expands from the caller's and is keyed by value (`TestJavaTestsGetTheCallersEnvironment`).
Suites run on a JDK of their own line, as jk's engine forked them on the JDK it ensured for the
module's level (`SetupSteps.ensureJdk`): the pack asks for it beside the member's JDK as a second
toolchain request of role `test` (`ToolchainRequest.role`, `PH/TestJdk`: the line of the `jdk`
table's version when declared, else the tests' level, never below the runner's 17), which jkd binds
from that request alone, downloading it when none is installed (`TestBinderBindsRoles`,
`TestTestsRunOnTheirOwnLine`); offline, the member's JDK serves and the plan warns; the plan says
which JDK ran whose tests (`java:test-jdk`). A jar on the test class path built for a newer line
raises a soft line to it (`PH/ClassLevels`: the newest class-file version of each jar's own
classes, read from jk's store or its repository's tree there, else fetched through jkd's `fetch/get` and kept in that tree, remembered by digest; analysis-ik's ik-core,
`java = 17` with Lucene for 21): the bound JDK serves only at or above it, else the member's or the
pack's, and the plan names the jar; a required line is not widened, and a jar above it is an error
naming the jar (`TestJdkTest`, `ClassLevelsTest`; JK-80Q1H). A JDK stays a soft preference for
building and cache hits. Tests of a level from 8 to 15 run with every package of `java.base` opened to the class path,
as their level's JDKs allowed (`--illegal-access=permit` to 15; hoplite's toolchain-11 tests). The
test JVM's recorded environment view carries the JDK map's field `m`, which kotest's
`withEnvironment` and its kind write to set variables (`EnvEditsTest`). They run with `[test] locale` and `timezone` pinned first
(`-Duser.language=en -Duser.country=US -Duser.timezone=UTC` unless the module says otherwise: jk's
`TestJvm.flags()`; branch `testparity`, `TestTestsRunOnTheJDKTheirKeyNames`), on jk's `ForkSpec`
(`-ea`, and the fast tier's walls on a tiered project) and, as jk's
launcher runs them, a suite is split by class over pull JVMs (as many as its recorded class walls
call for, at most a quarter of the cores, and no more than a run bound by its slowest class ran in;
with no walls at most two, as jk's launcher; a suite under 5 s stays in one; branch `jvmtree`, the
floor from 30 s on branch `ladder`); each JVM is its suite's own, never reused across suites, on the
Java-only jk's first heap unless the suite sets its own (a quarter of jkd's budget, at most 2 GiB,
`-Xms64m -XX:SoftMaxHeapSize=512m`; branch `ladder`, 384 MiB before). The
suites are driven on threads of `jk-java`, the pack's one JVM, which also plans and compiles
(`servedBy: "host"`, sized as the `javac` pool's worker; branch `jvmtree`, `e2e/BENCH.md` "The JVM
tree": at or under the Java-only jk's JVM memory at every peak and at rest measured, commons-lang's
full test 2.2–2.4 GiB against 2.7–3.0); `JK_PACK_JAVA_ONE_HOST=0` splits it into a planner, a `javac`
worker and a `junit` driver for measuring. A test
action declares two run slots per test JVM and their memory as the processes it starts
(`cost.childBytes`: heap plus jk's lease overhead), which jkd leases for the execution apart from
the driver and admits against the host; the ledger's budget
(about 27 GB here) does not bind on this host, the slots do (at one slot per JVM the tree peaked at
10.4 GiB). jk's widening of a pool while it runs and its heap retries are not done. `jk run` starts the main of a member nothing else in the plan depends on
(`java:launch`: the thin jar and its runtime jars, `java -jar` on the member's JDK;
`TestJavaRun`). A sibling that registers an annotation processor, javac plugin or Error Prone
check is read by content by the compiles that discover it. Incremental compile state,
package files fetched by jkd, frozen/lock/update for jkd-format workspaces with the lock in
`jk-lock.toml` (update through `--update-lock`, or `jk update [names]` since branch `java-reach`:
`BuildRequest.update`), warnings replayed on a hit, `toolchain/catalog`. The tests resolve offline from a
private store and Maven repository seeded by copying (`packs/java/javatest`; `SeedLock` from a jk
lock's rows); no child process may see the owner's jk home, store or Maven repository, nor the
user's home: the e2e harness gives every child a private `HOME`, `USERPROFILE`, `XDG_*`,
`APPDATA`/`LOCALAPPDATA` and `-Duser.home` (through `JAVA_TOOL_OPTIONS`; the JVM ignores `HOME`
here), and refuses an environment naming `~/.m2`. Whether the pack host reads a settings file is
not observed directly: on this host none exists, and its `user.home` is now the private one.
The tree's manifests are in this jk's own format, which the pack's model reads as it is written
(`docs/manifest.md`, "The Java pack's reader"). The host answers member/read from memory while every
manifest and the lock keep their stamps. What remains of the accommodations: the Java tree itself
stays flat (the installed Java jk must build it), so jkd builds only a rewritten copy, locked by
this jk's `jk lock` (the Java jk's `jk-lock.toml` is removed from the copy); outputs go to
`<root>/target/<member>/` beside the Java jk's own `target/` (and share `target/jk-results.md` with
it). Not done: the CLI's
native image in a build (`[java.native] enabled = "always"`: only `jk native` links one, branch
`ship`), the `[java.intellij]` battery and the batteries the plugin bridge does not carry (branch
`plugins`, below) (git and path dependencies are built since branch `tk-source-deps`). The pack host's JDK download runs end to end on Linux,
macOS and Windows (branch `hostjdk`); a member's JDK download from the pack's feed on Linux only. Compiler memory (2026-11-27, `e2e/BENCH.md`):
one `javac` JVM now runs every compile of a build (24 slots on this host). jkd's worker pool gives
workers slots, offers a new one no more than its run slots, the pool's budget (`JK_WORKER_MEMORY`),
the host's free memory and half its lease ledger allow, sends `worker/trim` to a worker idle five
seconds, and keeps a shared worker warm across a cancel. On jk's tree the compiler JVMs peak at
1.9–2.7 GiB where 19–20 of them held 11–13.5 GiB, the whole process tree at 1.9–4.0 GiB against
12–14.6 GiB, and cold builds take 39 s where they took 57 s (ABI edit 18 s against 34 s; two runs
each). The pack host is 190–330 MiB where it was 415–490 MiB (malloc arenas capped, a small young
generation). jkd itself now peaks at 65–70 MiB on these builds (the 1.46–1.49 GiB measured then
is gone; see "jkd's own memory" below). The budget and free-memory rules are unit-tested
only; no small host was tried. Against the installed Java jk on the same tree (`e2e/BENCH.md`,
"Runtime hosts"): builds peak at 2.4–2.6 GiB against 3.2–3.8, a minute idle 1.5 GiB against 3.0,
after 15 minutes 77–78 MiB against the engine's 330 MiB; the first no-op after the host's
10-minute idle-out took 7.1–9.8 s (all of it planning on a restarted host) against 2.1–2.4 s
(now 0.2–0.3 s from jkd's plan cache, below), and the ABI edit spent 101–104 CPU-seconds against
62–78. That loss is closed (branch `hosts`):
jkd's compiles gave Zinc no producer analyses, so an API change recompiled every source that read a
sibling's tree as a library (840 of 3,349 files against the Java jk's 204); compiles now read their
producer's analysis through an unkeyed `state` input, checked against the classes they are given,
and the edit compiles 205 files in 8.3–9.1 s and 39–46 CPU-s (Java jk, same session: 9.5–10.7 s,
53–55 CPU-s), every class file equal to a rebuild without state. `jk format [--check]` runs jk's
formatter on the `javac` worker's threads (the same 53 files and 1 error as the Java jk on jk's
tree; 11.2 s against 8.7 s, no formatter JVM). Then still lost: the cold plan (8–9 s; an AOT cache
measured about 10 % off; 2.2–3.1 s on branch `lean2`, below). How a runtime should be hosted: `docs/design/runtime-hosts.md` (steps 1,
3 and 7 in part built, see its scoreboard).

**The plan cache, shared pools, pressure** (branch `plan-cache`; `e2e/BENCH.md`, "The plan
cache"). Done: jkd keeps a pack's `member/read`, `deps/resolve` and `plan/actions` answers and its
`test/collect` answers (by report content) and reuses them without the host while every input
holds: the request, the pack's identity (descriptor, every file of its directory, the host's
runtime), the bound toolchains, the plan environment, the files and trees the descriptor's
`planCache` names (files by content, trees by listing, `dirs` by their own files' names and content) and the reads an answer reports (`internal/pack/plancache.go`). A resolution is
reused only when it moved nothing, a plan only when its pack's resolution moved nothing, never one
holding a step kind the pack calls uncached or an input given by digest without reads; a host
asked after earlier answers came from the cache is first replayed them, and a replayed answer that
differs (its reads left out) makes jkd plan again without the cache. Since branch `replan` a
resolution's package copies are held by their digest when their stat moves, a member's reads are
inputs of the resolution and plan made from it, and a reported read that gives the content it read
(`PlanReads.digests`) is judged by that content rather than by when it was written. The Java pack declares its inputs in `pack.json`
(the manifests, `.env`, the root lock, plugin and worker markers, `.git` HEAD and refs, the `src`,
`test` and `resources` trees of each member, jk home's `config.toml`), from a reading of the host's
code; since the integration the host's `deps/resolve` also reports its reads, Maven's
`settings.xml` files and its own `config.toml` (by the home it runs with, which need not be jkd's),
which the declaration could not name (`TestJavaPlanCacheInputs`: a repository added in `jk.toml`, a
user-config mirror, a settings.xml mirror and a test selection each re-ask the host; before, the
two config files were served stale). Plans holding `java:test` were kept out until branch `lean2` (below). On jk's tree the first no-op after the host idled out takes 0.20–0.29 s with no JVM started
(7.0 s with the cache off, same tree and hour); warm no-op 0.46–0.81 s and body edit 0.36–0.57 s
under load 5–9 (one of each before: 0.60 and 0.54 s); jkd's peak unchanged at 55–74 MiB. A build
with tests still starts the host on every plan (its plan holds `java:test`). Worker pools are the
daemon's, keyed by pack, pool, toolchain and launch: two workspaces share one `javac` JVM (on a
small fixture, 4 processes and 536 MiB resident against 5 and 767); pack hosts stay one per
workspace, since the Java host takes its workspace once at describe. Memory pressure (PSI) sheds
idle hosts and workers (idle a minute under a warning, every idle one when critical; busy ones
never), jobs wait at a machine gate while pressure is critical or available memory is under 5 % of
the host (at least 512 MiB), shedding idle processes first and starting anyway after two minutes,
and leases overbook only with free host memory and normal pressure, charged at a worker's sampled
RSS. A job's `--offline` now reaches `deps/resolve` (it never did), and a spawned jkd, its
hosts and workers keep the proxy variables. Not done: inputs the
Java declaration misses (a plugin descriptor under the root's `plugins/` or a `jk.toml` above a
member: a changed member/read is caught only when another miss replays to the host; extra sources
outside a member are covered because they arrive as digest inputs; `$JK_STORE_DIR` set away from
the home); a daemon-scoped host (`host.scope`); pressure shedding is unit-tested with a fake
source. Under real outside load (branch `aimd`'s contention rig, `docs/design/leases.md` section
20) it never fired: in a memory-limited scope the kernel OOM-killed test JVMs at a PSI `some avg10`
of 0 without swap, and with zram swap the squeeze that slowed two jobs by 15–31% read 1–8%, under
the 10% warning. A lease budget cut under pressure (JK-1TG12) was measured there and dropped.
Free memory short at launch no longer sizes a host or worker under its remembered need, and a
worker or host shared across workspaces is remembered by each workspace it served (branch
`host-squeeze`, JK-91EC0, leases.md section 21): on the rig, memory retries in one run of five
instead of three.

**The manifest format** (`docs/manifest.md`). Done: one `jk.toml` whose top level holds only
what every language has (identity, `pack`, `[workspace] members`, `[uses]`, `[env]`, `[config]`,
`[profiles]`, and the lanes `[test]`, `[publish]`, `[format]`, `[guards]`, `[release]`, `[graph]`,
`[run]`, `[dev]`, `[audit]`; the neutral halves of `[test]`, `[publish]` and `[format]` reach every
pack of a member in member/read); each pack owns exactly its table, named for it (`[java]`, `[go]`), and
that name's subtrees under core tables (`[workspace.java]`, `[profiles.ci.java]`). The toolchain
request is `[<pack>] version`; `java = 25` and `[workspace] modules` are refused with what to
write; `[test]`, `[publish]` and `[format]` are split into a neutral core half the core checks and
a pack half (`[java.test]`, …). The descriptor's manifest section is now the table's toolchain kind
and its keys for suggestions; the core keeps no list of a pack's names. The rewriter from jk's flat
format this branch added is gone since branch `rewriter` (below): `jk new` and `jk import` write
the format. Not done: nothing reads `[release]`,
`[run]` or `[dev]` yet, nor `[graph]` but its `aliases` (`jk code query`, branch `ws-root`) (the Java pack reads `[guards]` and `[audit]` through its
translation, branch `quality`); the core reads one lane key itself, `[format] enforce`, to format
before a guard run (`internal/pipeline/formatfirst.go`).

**What a Java member ships (branch `ship`, 2026-11-28).** Done, with tests that failed before
(`e2e/ship_test.go`: `TestJavaShip`, `TestJavaAppOutputs`, opt-in `TestJavaNativeImage`;
`internal/pipeline/packput_test.go`; `packs/java/unsupported_test.go`; `ShippingTest` in
`server/pack-host`): `jk install`, `jk publish` (`-R`, `--allow-snapshot`, `--dry-run`:
`BuildRequest.publish`; both run the tests first unless `-S`, as jk's did) and `jk native` are
plannable verbs. The Java pack plans, and runs on its
`javac` worker with jk's own classes (`Shipping`, `ShipOps`; `packs/java/DESIGN.md`): the POM of
every member (`InstallPlans.renderedPomBytes` over the lock in hand), a library's
`-sources` jar in every build, as jk's (moved to package, install and publish on this branch for a
measured 450–536 MiB of self-host peak; back in every build since wave A was integrated, where it
costs 27 MiB at the median of three A/B runs) and its javadoc jar when asked (`javadoc = true`, or under publish),
the fat jar and lib dir for every member, the lib-dir and jlink archives (`DistArchive`), the jlink
image (`JlinkImage`, trained and started), the native image under `jk native` only
(`NativeImageDriver`, `Natives`: every program, table or not), the install into the Maven local repository under jk's slot policy
(`InstallPlans.installToM2`, split out and public) and the publish: `MavenPublisher` (public `over`)
whose every request is jkd's `fetch/get` or the new `fetch/put` (pack or worker → jkd; jkd adds the
login it holds for the realm, so the worker never sees one), signed by `GpgSigner` over `[publish]
key-file` with the caller's `JK_GPG_PASSPHRASE`, or Central's bundle (`CentralBundle`,
`CentralBudget`'s size line). The install and publish kinds are never plan-cached. Not done: Sigstore, `jk
install --destination jk` and launcher shims, the native image's
heap retries, and the framework batteries other than Spring Boot's jar and Micronaut
(still refused, `Unsupported`; the generators run since branch `plugins`; Kotlin, Scala and Groovy
compile since branch `langs`); `jk run` gained only `[java.application] jvm-args`, and `jk dev` is
the core's (branch `devloop`, below; `jk watch` is the core's too, branch `verbs`). The pack's lib directory grew from 42 to 54 MB (BouncyCastle and jk-publisher; jk-sigstore's
client is left out by `lib-exclude`).

**The verbs around a build (branch `verbs`, 2026-11-28).** Done, each run end to end through the
real jk and jkd (`e2e/ops_test.go`, `watch_test.go`, `remote_test.go`, `self_test.go`): a neutral
housekeeping family on the client contract (`protocol/ops.go`: `workspace/clean`,
`storage/usage`, `storage/clean`, `toolchains/*`, `build/explain`, `build/affected`) and the verbs
over it: `jk clean`, `jk cache dir|usage|clean|nuke` (nuke stops the daemon, then deletes),
`jk storage`, `jk jobs`, `jk cancel`, `jk explain` (each step of a run against its previous run:
the keyed tokens that moved, or why the same key ran), `jk selective resolve|run` (git changes to
members, widened over uses and the packs' reported edges; tests from the code graph), `jk
toolchain list|install|ensure|home|pin|uninstall|verify` with any pack's kind as a verb (`jk
jdk …`; pins are written to the lock and bind Java builds), `jk activate|hook-env|deactivate|shell`,
`jk stats`, `jk tasks`/`inspect`, `jk wrapper`, `jk watch build|test|run` (polling, debounce, a
change cancels the job in flight), `jk self update|rollback|status` with `install.sh` and
`install.ps1` over a signed layout (`docs/design/release.md`; tested against a local site only,
no release or key exists; see "Release engineering" below), and the remote cache (protocol 0 reads and background uploads,
`internal/action/httpcache`). MCP: explain, disk, affected_tests, doctor, machine and run are
served, and the toolchain tool installs, uninstalls and pins. Not done: the explain forecast,
a URL tool for `jkx` (only coordinates resolve; branch `zero`), `jk trust plugin`, `jk show`, the cache's
`--m2` clean, the rc-file block of `jk activate`; `--offline` does not turn the remote
tier off; the Go pack does not bind its toolchain through the binder, so lock pins do not reach Go
members; install.ps1 runs under PowerShell 7 on Linux (both archive kinds) but has not run on
Windows since it learned to look under `$env:ProgramFiles\Git` for openssl.exe (main's failed there:
Git for Windows keeps its own off PATH; branch `ports`), and the Windows paths run (see "Platforms").


**`jk dev` (branch `devloop`, 2026-12-01, JK-YZ6TD).** A dev session is a job of verb `dev` in jkd
(`internal/devloop`, `internal/pipeline/dev.go`), so a client's Ctrl-C, its disappearance and
jkd's stop (`Job.Stopping`) all end it the same way: the program first, then the sidecars in
reverse start order, each with its process tree (3 s and 15 s of grace). It reads the `[dev]` lane
of the workspace root and of the member it runs in, in the Java-only jk's shape (`[dev] ready`,
`ready-pattern`, `ready-timeout`; `[dev.sidecars.<name>]` `command`, `cwd`, `env`, the probe keys,
`front-door`, `run-before`, `restart`), refusing any other key by name. Sidecars start with the first build; the program is what the run build names
(`protocol.RunCommand`), started once the `run-before` sidecars are ready, with the caller's
environment less jk's own secrets, the `.env` files beneath and `JK_DEV_<NAME>_URL`; with no
`[dev]` probe its front door is the port it logs on a line that says it serves (the heuristic
MCP's `run start` shares, now blind to timestamps and to a database's URL). The workspace is
polled (`internal/fswatch`, shared with `jk watch`); a change rebuilds, and a successful build
restarts the program unless its steps' keys are the running program's (an undone edit is all
cache hits and still restarts); a failed build keeps the program up; a first build that fails on
the configuration (nothing to run) ends the session. Each process is leased and charged at its
resident set; the job lets its builds' events go past the output cap. Events and fields are the
Java-only jk's `-O jsonl` ones, so its `example-dev-smoke.sh` runs unchanged: jk-examples' ten
`dev = true` scenarios pass 5 of 10 (0 before) against jk 0.60.0's 6 of 10 (`e2e/BENCH.md`).
Not done: a Node member's own dev server as an inferred sidecar (the front end is served from the
program's build), a root as a stack of programs, DevTools or class reload, the terminal keys, an
MCP way to start a session; a sidecar's grandchild outlives a SIGKILL of jkd (its direct children
die with jkd). A killed client's session sometimes ran on (CI, twice, JK-AMXFZ): `rpc.Conn` closed
`Done` before cancelling its handlers' contexts, so a submit whose stream woke on `Done` returned
and stopped the `AfterFunc` meant to cancel its job before the cancel came. The Conn now cancels
first (`TestHandlerSeesItsContextEndedWhenDoneCloses`), a submit cancels any job still running
when it returns, and a closed connection cancels every job it submitted and did not detach, for
every verb (`TestSubmitWhoseConnectionClosesFirstCancelsItsJob`, `TestSessionEndCancelsItsJobs`). TestDev's one CI failure after the fix (run 47546075834, JK-CM5XW) was the test's own: it picked the app's port by binding port 0 and closing, and a jkd's dashboard listener was handed that port before the app bound it; the app exited on `address already in use` and the dashboard answered the readiness probe. The e2e port picker now takes ports below the ephemeral range (`e2e/port_test.go`). The product half (JK-PJGHB, branch `dev-ready`): ready now means the session's program serves. Before each start the port of its `ready` URL (or the one its last run printed) is checked; a holder is said with its pid and command (`internal/devloop/holder*.go`: `/proc/net/tcp*` and `/proc/<pid>/fd` after a refused-or-not connection, `lsof` on macOS, `GetExtendedTcpTable` on Windows), and the probe counts only once the listeners on the port are no longer just the holder's; an exited program is never ready, and an exit before ready quotes its last lines (`TestAppPortTakenIsNotReady`, `TestAppReadyBesideTheHolder`, e2e `TestDev/port_taken`). hotel-reservations' session starts PostgreSQL and holds the program for it; the
program then fails because the Java pack leaves `service`'s runtime dependency `postgresql` out
of `rest`'s Boot jar (it passes the smoke with that one dependency declared in `rest`).

**The plugin bridge (branch `plugins`, Java `wip/pack-plugins`, 2026-11-28).** jk's own build
plugins run through one mechanism in the Java pack instead of a port each (`PH/Plugins.java`,
`PluginFork.java`, `PluginBundles.java`). `packs/java/assemble.sh` builds jk's plugin workers and
lays each jar with its POM's runtime closure in `packs/java/plugins/<id>/` (git-ignored); the host
installs their `jk-plugin.toml` manifests into jk's `PluginTableRegistry` at start, so
`[java.<plugin-id>]` parses and validates as `[<plugin-id>]` does under jk (schema defaults,
required keys, contributed platform BOMs, compiler arguments). Planning asks the plugin what it
declares (jk's `describe` op: a fork of the plugin worker, memoized by plugin code, config and
project facts, in memory and under jk's cache directory) and turns each source-generating step into
a `java:plugin-step` action: module and sibling files by content, the classpaths, chained steps'
outputs as inputs, config and tool digests in the key, the declared output directories as outputs;
the compile reads the contributed sources (role `generated-sources`, resources copied into the
classes). A step that reads what no file holds declares a `KeyProbe` (jOOQ's `jdbc-url`: a digest of
the live schema): an action of its own, `java:plugin-probe`, never cached, runs it ahead of the step,
which takes its answer as an input, so an unchanged schema is a hit (`KeyProbes`;
`TestJavaJooqLiveSchema`). A step runs on a `javac` worker slot, which writes jk's spec file
(`SpecWriter`) and forks
the plugin's own JVM on its own classpath (`-Xmx512m`, leased by jkd as `cost.childBytes` 704 MiB),
as jk's engine forked one per step; a plugin never runs inside a pack JVM. A plugin that packages
the main artifact (Spring Boot's boot jar) runs jk's packager as the `java:jar` action, and when the
artifact is self-contained it is the `jk run` program (`java -jar`). The tools a plugin runs (protoc,
the ANTLR tool closure, Boot's loader) are pinned in the member's lock as jk pins them
(`ToolPins.pin`, made public, with a new overload over the pack's repository group, so the
requests go through jkd's `fetch/get`) and fetched at plan time by `PluginBuild.StepTools.fetch` and
`fetchPackagerDependencies` (new public overloads taking a `RepoGroup`). Carried and tested end to
end on fixtures with no network (`e2e/plugins_test.go`): antlr (`TestJavaPluginAntlr`: cached,
grammar edit reruns the step and the compile, a Java edit does not), protobuf (`TestJavaPluginProtobuf`)
and Spring Boot (`TestJavaPluginSpringBoot`: BOM, `-parameters`, boot jar, `jk run`). Carried but
untested here: avro, openapi, jooq, jaxb, json-schema, asyncapi, generator, localizer, taglib (the
same step path; their tools were not seeded). Not carried, still refused by `Unsupported`:
Quarkus, Helidon, JavaFX, Grails, Hibernate, Android,
IntelliJ, lint, minified, jenkins-test, schema-registry and plugin commands (third-party
`[plugins]` run since branch `pluginspi`, below); within a carried plugin, a step that reads the compiled classes, contributes classes or
feeds the tests is warned and not run (Spring Boot's `spring-aot`, named by its manifest's
`native-image-step`, runs for `jk native` alone: `Plugins.nativeStep`), and runtime entries,
repositories and source roots are not handed to a step (a secret of its table is, as `env:NAME`). The plugin worker is a fresh fork per step
(jk's own posture for build plugins), not a pooled jkd worker: nothing is kept warm.

**Third-party build plugins and `jk trust plugin` (branch `pluginspi`, 2026-12-01).** A member
declares a plugin jar under `[java.plugins]` by `path` and `sha256` (the Java-only jk's shape under
`[java]`). The pack copies the
jar into jk's store and hashes the copy (`PH/ThirdPartyPlugins.java`); a match extracts its
`jk-plugin.toml` (data) so the plugin's table validates, a mismatch or a missing file refuses the
member with both digests. The lock gets the `[[plugin]]` row and the SDK floor the plugin compiled
against (`jk-plugin-sdk` and `jk-host` at its manifest's `sdk`, `plugin`-scoped rows), as jk's lock
pinned them. Before a member with declared plugins is planned, the gate (`Planner.pluginsMayRun`)
refuses it unless `<home>/state/trusted-plugins.toml` names the jar's `sha256:` (written by `jk trust
plugin`, `cmd/jk/tool.go`, `internal/trust/plugins.go`, the old file and format; since branch
`jdkrange` the pack never opens it: jkd checks it through the open file and hands over its entries,
`trust/plugins`, `PH/JkdTrust.java`); the trust file and
each declared jar are reads of the plan, so a revoke or a rebuilt jar re-plans. A trusted plugin's
steps are `java:plugin-step` actions keyed on its jar's and floor's digests, forked by the worker from
the store copies (which it re-hashes, and re-checks trust) with only `PATH`, `HOME`, user, locale,
temp and `JAVA_HOME` in the environment. Not done: a declared plugin's packager,
classes transform, test-JVM steps, lock closures and commands. `TestJavaThirdPartyPlugin`,
`TestTrustPlugin`; `docs/user/java/plugins.md`; `e2e/BENCH.md` "Third-party plugin". After the
rebase on `stepcost`: a declared plugin that takes a built-in plugin's id, table or alias (any case)
is refused as its manifest is read (`ThirdPartyPlugins.claimsOfBuiltIns`, from `Members`), before
its lock is resolved, so jk's own worker of that name is never forked for it; what runs in the pack
host is chosen by code origin (`InHostPlugins.bundledJars`: the pack's plugin folder by real path,
fixed at the host's start; no link, `..` or project path), and a declared plugin always forks through
`PluginFork.runDeclared`, which re-reads the trust list and re-hashes its classpath before every
fork (`ThirdPartyClaimsTest`, `ThirdPartyIsolationTest`); a jar or trust list rewritten in place with
size and mtime kept, right after a cached build, refuses the next build (the plan cache's ctime and
content check; the jar memo keys on the same stamp).

**Coordinate pins and plugin closures (branch `tk-plugin-pins`, 2026-12-16).** A declared plugin
may name a published jar (`coordinate = "g:a:v"`, or `group`/`name`/`version`, with its `sha256`):
the pack fetches it through the member's repositories at those bytes only (`MavenRepo`'s pinned
fetch; a re-published jar is refused naming the pin) into jk's store as the member is read
(`ThirdPartyPlugins.check`, `Members`), extracts its manifest by the declared digest
(`PluginDescriptorStore.manifestFor` no longer reads a lock beside the module) and trusts it by
those bytes, as a path pin. Every declared plugin's `[[plugin]]` row carries its `closure`
(`Lockfile.PluginEntry`: one `coordinate sha256:<hex>` line per jar, in classpath order): a coordinate
pin's POM runtime closure, resolved as a tool's (`PluginSdkFloor.closure`, `ToolClosures`), and the
SDK floor when that closure lacks it; a path pin's floor alone. The floor's `plugin`-scoped
`[[artifact]]` rows are gone from the pack's lock (two plugins on one SDK no longer replace each
other's rows). The fork's classpath is the jar and the closure, each loaded from the store at its
digest (a store copy is hashed again once its stamp moved, and deleted and fetched again when its
bytes are not its name) or fetched at it; a repository serving other bytes is refused naming the
jar, the pin and `jk update <plugin>` (`ThirdPartyPlugins.closure`, `load`). A lock-mode resolve
keeps a row that still pins the declared jar; only `jk update` (all, or the plugin named) resolves
the closure again. `FrozenCoverage` refuses a frozen lock with no row for a declaration, a row for
other bytes, or no closure for a plugin that forks (`ThirdPartyPlugins.covers`). Rule packs were
pinned and verified already (`GuardPacks.ensure`, `GuardPins`; a pack is text with no closure).
`ThirdPartyPinsTest`, e2e `TestJavaThirdPartyPluginByCoordinate` (locked closure, a fresh home
frozen then offline, a re-published closure jar and plugin jar each refused on a fresh home).

**Quality and release lanes for Java (branch `quality`, 2026-11-28).** Done, each through the
real `jk` and `jkd` on a fixture (`e2e/quality_test.go`, `e2e/ship_test.go`), the Java half reusing
jk's classes in the pack (`wip/pack-quality`): `jk audit` (jk's `OsvAuditor` over the members' locked
rows, `--severity`, `[audit] ignore` with expiry, `--vex` through `AuditVex`, moved to client-io and
public; refused offline; a loopback OSV in the test), `jk deny` (`PolicyChecker` over each member's
rows and `[java.deny]`), `jk guard` (jk's guard library over the classes jkd compiled: model,
module, workspace and tree lanes, `explain`, `--schema`, `freeze -W`/`--retire`/`--accept-scope`
through a new `Freezer.freeze` overload, SARIF, format first under `[format] enforce` (a failed
pass fails the guard after its rules ran, where jk's engine exited 0: offline with the formatters'
jars not in the store; branch `testparity`, `TestJavaGuardOfflineFormatFails`); on jk's tree
the same red rules and sites as the Java-only jk for every declared rule, `e2e/BENCH.md`), `jk test
-T` (jk's JaCoCo agent and `CoverageTools`, now public), `jk test -U` (`DebugJvm`'s JDWP agent),
`jk format --style`, and the SBOM pair and SLSA provenance on `jk publish` (`ShipEvidence`). The
results are diagnostics whose `data` is the neutral `protocol.Finding` (advisory, policy, rule,
coverage), so the journal and MCP's build answers carry them unchanged. Two old-code fixes:
`WorkspaceScan.modulesListed`'s memo answered a `ManifestOverlay` read with the disk's
(`WorkspaceScanOverlayTest`), and google-java-format 1.28.0 is refused by Spotless on JDK 25
(now 1.34.1). Not done: `src/guard` suites (`jk guard` warns of them), guard rules over built artifacts and reports (the parser refuses them), guard baseline tightening, a
coverage rollup, `-f affected`, lint (PMD, SpotBugs); the format lane's wall loss was not profiled
(quarantine and the same-inputs half of the per-class test cache since branch `rest`; `verify`, the
release flow, the OCI image, `war`, the minified jar, `assemble`, `javadoc`, reachability metadata
and the Portal upload since branches `ide-rel` and `ide-ship`, below).

**IDE, release, the bundles, import and export (branches `ide`, `ide-rel`, `ide-ship`, `ide-imp`; Java `wip/pack-ide`,
worker C4, 2026-11-28).** Done, each with tests that failed before, run through the real `jk` and
`jkd`:
- *IDE.* `ide/model` and `deps/sync` (`protocol/ide.go`): jkd syncs (the lock as a build keeps it,
  every resolved package file laid down under its own name, `<home>/cache/packages/<sha256>/<name>`,
  the members' toolchains bound: `PlanRequest.BindResolved`) and hands each pack listing `ide/model`
  the paths; the pack's model is opaque to the core. The Java pack answers with jk's `IdeOps`
  through a new public overload (`IdeOps.Sources`: locks, jars, JDK homes, siblings handed in) and
  jk's generators (`PH/IdeModels.java`). `jk ide [-p] [-i] [-s]`, `jk vscode`, `jk sync [-s]`, MCP
  `ide`, `GET /api/project/model?dir=&view=` (the pack's `jdt` view, jk's `ProjectModelJson`, for the
  VS Code extension) and `jk bsp` (`internal/bsp`: a neutral BSP 2.1 server relaying the answers jk's
  own BSP builders make, `BspAnswers`; compile and test are jkd jobs whose diagnostics it publishes
  and clears). `TestJavaIde` holds the model the IDE plugins read. The IDE's
  SDKs point at the JDKs jkd bound through pointers in the pack's directory, not `~/.jdks`. The pack's
  lib directory grew from 57 to 60 MB (jk-ide, jk-cli and its terminal for `BspAnswers`). Not done:
  provided jars of batteries, Scala, `kind = "tests"` sibling upgrades, declared test suites in jkd's
  format, BSP run and debug; the plugin's run and test actions need the Go flags (`docs/parity.md`).
- *Release* (`ide-rel`). `jk release --major|--minor|--patch [--publish ci|local|none] [--undo]` in
  Go (`cmd/jk/release.go`: `[release]`, the version moved line by line, install, lock and publish
  jobs, `--undo` through a new `uninstall` job), `jk verify` (a scratch copy rebuilt with every action
  redone, package outputs compared by digest), and the Central Portal upload (`CentralUpload` over
  `CentralPortal.Poster`, every request jkd's `fetch/put` POST with bearer auth or `fetch/get`).
  Tested against throwaway git repositories, a loopback repository and a fake Portal only.
- *Bundles* (`ide-ship`). `jk docs` (the pack's `verbAliases` give it `jk javadoc`), `jk assemble
  --fat|--minified` (the old minified plugin, R8), the war (`WarPackager`), `jk image` (the old
  image-builder plugin over Jib: tarball, push, load; a loopback registry in the test) and native-image
  reachability metadata, planned by the pack with the old code (`Bundles`, `Images`, `BundleOps`,
  `Reachability`). The image builder adds 44 MB to `plugins/`.
- *Import and export* (`ide-imp`). A Gradle build imports through jk's importer end to end: its
  distribution through jkd's `fetch/get` (`ToolDownloads` over a new public `ToolProvisioning.Fetcher`)
  and Gradle under the host's `--gradle-user-home` (before, Gradle's JVM took `user.home` from the
  account and wrote the account's `~/.gradle` even under a private `HOME`). `jk export
  maven|gradle|bom` and MCP `export` are the neutral `project/export`: the pack answers with jk's
  generators over jkd's lock, jkd writes all or none; byte-identical to the Java-only jk's on the old
  test's fixtures.
- *Two fixes on the way.* A plan answered from jkd's plan cache left a restarted host knowing no
  member, so a pack method asked after it (`ide/model`, `deps/tree`) failed with "member … was not
  read" (found on jk's tree after the host idled out): `pack.Manager.Prime` replays the plan's cached
  calls to the host first, and a replay the host disagrees with plans again with `NoCache`
  (`TestPlanCachePrimeReplaysToTheHost`, `TestJavaIdeAfterTheHostIdledOut`). And the deps family now
  widens to the siblings a pack names, as a build does: `jk tree` in a Java member that uses a
  sibling said "lib, which is not in the plan".
Not done: Gradle's own dependency and JDK fetches during evaluation, Sigstore, Dockerfile images,
AOT training, the image base's digest pin, jkd-held registry logins, native-image run with the metadata flags, `release`'s inference of a local publish and its
remote-claim check; `verify` may refresh the user's cache records with the rebuild's.

**Tests, refactorings and the code verbs (branch `rest`, worker C5, 2026-11-28).** Done, each
through the real `jk` and `jkd` on a fixture where it says so. Quarantine (`internal/quarantine`,
`internal/pipeline/quarantine.go`, `TestJavaQuarantine`): an outermost test container that failed
and passes under the same action key passed on a re-run (the executor's per-key ledger,
`internal/pack/testledger.go`; the container result says `passedOnRerun` and the run warns);
`[test] quarantine` (default two re-run passes in twenty runs since the last release) adds it to
`.jk/test/quarantine.toml` (`[[test]]`: `container`, `member`, `reason`, `since`, `issue`,
`issue-url`); a test action whose failures are all in quarantined containers succeeds, is not
cached and says `quarantined flaky test failed, not your change` in the headline, the agent
verdict and the results file; `jk flaky list|show|issue|release`, `tests/quarantine`, MCP flaky
issue and release, `jk test --quarantined`. A red test action run again under its key runs whole
(no class that passed is offered as `settled`: one may fail on what another left in its JVM), and
a key whose last run went red is not answered from the cache until what failed passes; `settled`
carries only what a run whose worker died already reported. `jk test
-X` (`tests.onlyMembers` from -m) and `--rerun` (`BuildRequest.rerunTests`) are unit-tested, not run
on a fixture. Refactorings from exact facts with the language's spelling as pack data
(`RefactorRules.moves`): a static move (`internal/refactor/move.go`, `TestJavaMove`) and pull up
(`pullup.go`, `TestJavaPullUp`), each proven by a rebuild or undone. `jk code read`, `query`,
`rename`, `delete`, `move`, `pull-up`, `extract-interface` and the usages/find flags (`-t`, `-L`,
`-p`, `-E`, `-I`, `-A`) ask jkd's MCP tools through `jk mcp`'s bridge (`cmd/jk/mcpcall.go`,
`TestJavaCodeVerbs`); in agent mode every `jk code` question and refactoring prints the tool's
text as it is and a job verb prints the MCP `build` verdict of its run (`agents/verdict`, no MCP
session), the calls they name next in jk's command-line form (`internal/callform`, `Jk-Calls:
cli`, `TestAgentCLIAnswersAsMCP`), and `jk mcp --tools`
lists only the tools named (the `code` card over usages, find, read, rename and signature is listed
only so); `jk web` opens the dashboard at a terminal (`-n`, `-T`).
Not done: affected tests for Java from exact facts and test-read records (the core's
`build/affected` answers from the graph's impact, which is exact for Java code but knows no
resource a test reads); the per-class cache's cross-key half; an instance move; extract interface;
git and path dependencies; the route, table, column,
port, json and bean anchors; a field's or type's anchors before its uses.

**The Java pack's reach (branch `java-reach`, 2026-11-28).** Done, with tests that failed before
(`packs/java/selection_test.go`, `unsupported_test.go`, `repos_test.go`, `e2e/deps_test.go`,
`internal/pack/fetch_test.go`): a plan's `request.tests` (suites, `allSuites`, include and exclude
tags, containers and cases as `--class` patterns, only-members, guard) and `request.profile` are
read as `jk test` read them (jk's `TestSelection`, `SuiteChoice`, `SuiteFilter.launches`, a new
public `ForkSpec.runnerArgs`), one `java:test` action per launch, keyed by the selection, reads
recorded per selection; an unknown class, suite or profile is a plan error; the plan answers
`appliedTests`. `Unsupported` names generators, framework batteries and build plugins (module not
built, a warning each; a language the pack does not compile, an error since branch `langs`) and artifact-only
features (image, war, dokka, train, Node, minified, deny, and native outside `jk native`:
built, with a warning; jlink, javadoc and sources are built since branch `ship`).
The solve uses jk's own repository group (`RepoGroupBuilder.buildWithoutCredentials`: declared and
user-config repositories, `mirror-of` and settings.xml mirrors, bindings) and sends every remote
request through jkd's new `fetch/get`, which adds jkd's login (`internal/creds`) by realm or host;
the pack holds no secret. `--offline` reaches `deps/resolve`; a spawned jkd keeps the proxy
variables. The `deps/*` family (tree, why, outdated, edit; `protocol/deps.go`) and `jk deps`,
`why`, `outdated`, `add`, `remove`, `update`, `lock` run through jk's `LockGraph`, `Provenance`,
`EdgeSelectors`, `StableVersions`, library catalog and `JkBuildEditor` (new table-path overloads,
so edits land in `[java.*-dependencies]` with comments kept). Credentials beyond jkd's store:
branch `solid` (below). Not done: `jk update` end to end (no newer version in the offline fixtures: the manifest-pin and
update-list paths are untested); coverage and a debugged test JVM are refused, not done; the warnings
`Unsupported` gives on jk's tree (native, node) were not looked at in the self-host log.

**Day-one audit (branch `audit`, 2026-11-29).** `TestJavaNewEveryTemplate` now builds and runs
each template too (`JK_E2E_TEMPLATES_SEED=none` from empty stores): 13 of 13 pass both ways.
`TestJavaDayOneExamples` (opt-in, `JK_E2E_EXAMPLES=<jk-examples>`) rewrites, relocks, builds, tests,
runs and checks each scenario: 16 of 49 green, 6 more failing only `jk guard`, 27 blocked
(`docs/parity-audit.md`). `jk lock` and `jk update` replace a `jk-lock.toml` written by the Java jk
(a build still leaves it alone and warns). Not done: `jk guard` on 11 of 13 templates (the starter
guard packs' lock rule reads the Java jk's lock format; done on branch `guardlock`, below), Node in
Java builds (since built, branch `nodefront`, Phase 5 below), Android, Lint, build
variants, `.jk/scripts` build logic (ignored without a warning), `jk test -g`, `jk mvn`/`jk gradle`.

**Guard packs read jkd's lock (branch `guardlock`, JK-T2TA1, 2026-11-29).** The Java pack ships
the six starter guard packs (`packs/java/guards`) and the templates extend them at the pack's
version; `deps/resolve` pins every pack a guard root's `jk-guards.toml` extends in the Java
section (`[[pack.java.guards]]`: root, pack, version, sha256, source), `jk-guards.toml` being a lock
input; `jk guard` hands jk's engine the lock's facts in jk's format over the lock's path (members'
rows partitioned where they differ, a `[[plugin]]` row per pin); the guard root's `jk.toml` is read as a
workspace's; the manifest rewriter moves a migrated project's starter pins to the pack's version.
`TestJavaNewEveryTemplate` fails on a guard failure: 13 of 13 pass; the 10 jk-examples scenarios
that failed on guard pass it (`docs/parity-audit.md` section 6). Not done: jkd's `jk update` does
not move a guard pack pin in `jk-guards.toml` (the rewriter does, once); a pack the pack does not
ship is fetched when it is pinned, but nothing fetches it again into an empty store before the
guard (the Java jk's `GuardPackFetch` is not wired into `GuardRun`; untested).

**Real projects (branch `scoreboard`, 2026-11-29/30).** `TestRealProjects` (opt-in,
`JK_E2E_SCOREBOARD=<work dir> JK_E2E_NETWORK=1`, a subtest per project, results as JSON;
`TestRealProjectsTable` renders `docs/scoreboard.md`) imports, builds, tests, asks a usages
question of and guards 18 pinned open-source projects from a fresh home, beside their own tool and
the Java-only jk 0.60.0. Fixed with tests: `jk import` leaves out the `[lint]` table the pack's
manifest reading refuses, and says so (`ImportedLint`; since branch `exrows` the pack runs the
table and the import keeps it, `TestJavaImportKeepsLint`); a strict
javadoc that needs `<additionalDependencies>` is imported lenient (`SourceTreePlugins`,
`PomPluginImportTest`); a member's `name.workspace = true` takes the root's
`[workspace.java.dependencies]` pin in the member read and the resolve, and a reference's own
`name =` names its sibling (`Members`, `Resolutions.effective`, `MembersTest`,
`TestJavaImportParentPins`); the Go pack keeps a subtest whose name holds a slash under the test
that ran it (`testjson`, `TestSlashInASubtestName`); jkd's slots default to `GOMAXPROCS`, the
cgroup's CPUs. Branch `testrun` (2026-11-30): multi-release jars are built (`[multi-release]`
entries into `META-INF/versions/<N>/`, an entry's `include`, `Multi-Release: true`, the test JVM
reading the versioned classes; `TestJavaMultiReleaseJar`); `[java.test] classes-per-jvm` (Surefire's
`reuseForks = false` imported as 1; `TestJavaClassesPerJvm`); a test JVM silent for `[test]
idle-timeout` is killed with its running tests failed by name and their stack
(`TestJavaHungTestIsNamed`); tests only in `[test] extra-src` run, and a `<testSourceDirectory>` no
layout has is imported there (`TestJavaTestsOnlyInExtraSrc`); javadoc reads the siblings' classes;
Vintage follows a main-scope `junit:junit`. Not done: see the tickets there (a member's test
classes, the test heap ladder, and those below; Error Prone's processor path on its own project and
`[java.manifest]` in the jar are fixed on branch `resolvefix`).

**Import fixes for the scoreboard (branch `importfix`, worker S12, 2026-11-30).** `jk import` keeps
a POM's Java 8 to 16 (compiled with `--release`; `TestJavaImportKeepsJava8`), writes `java = 9` for
a main tree with `module-info.java` below 9, `maven.compiler.testRelease` as `[javac.test] release`
and `-Xlint:-exports` where Maven's compile excluded the descriptor (`PomLevelImportTest`); Maven
source templates (templating-maven-plugin `filter-sources`, a replacer writing a `.java` before the
compile) become `[java.resources] source-templates`, which the pack runs as the keyed action
`java:source-templates` ahead of the compile (`PH/SourceTemplates.java`,
`TestJavaImportSourceTemplates`); the pack's processes read no `pom.xml` without a `jk.toml` as a
module (`ManifestPaths.manifestsOnly`, `TestJavaImportNestedAggregator`); a Boot jar's main is
found over the compiled classes when none is declared and its errors name `[java.application]`
(`TestJavaPluginSpringBoot`); Kotlin below the floor compiles at `-api-version` of the member's
stdlib (never below 2.0) with older pins raised to what Gradle's graph resolves them to, at least
2.0.21 (`ImportedKotlinTest`; a Maven import keeps 2.0.21), Java 8 is
kotlinc's `-jvm-target 1.8`, and a compiler plugin's exception is a protocol diagnostic
(`CompilerProtocolTest`). A source set's registered output dirs come with the model: a plain
Gradle `Copy` of main's own compiled files into main's output dir (mockito's
`copyMockMethodDispatcher`) imports as `[java.resources] from-classes`, which the compile lays down
after javac; any other writer of an output dir is named in the report, its files not in jk's build
(`GradleOutputDirsTest`, `ClassResourcesTest`). The model query passes `--no-scan`: an import no
longer publishes a Develocity build scan the project configures. Branch `resolvefix` closed
protobuf test protos, `*IT` classes in the default suite and the output root after `jk import`.

**The graph answer on real projects (branch `graphdone`, ticket JK-YRDZ4, 2026-12-01).** The
scoreboard's "not complete" answers waited for nothing: no pass was pending, and the answer did
not say why. Members a build's selection left out are named and compiled by the idle-only
background build a question starts (`View.Unplanned`); files outside every member, and files a
passing compile read the directory of and left out, or under a source root it compiled from (a
package `[java.build] exclude-src` leaves out whole), are ones no build compiles; a member whose
build wrote no facts is named with how jkd's compile of it ended; the usages answer and its
`-O jsonl` summary carry the completeness line; a Java static import of an overloaded method is
an import fact of each overload (up to 8). Tests: `TestUnplannedMembers`,
`TestOutsideEveryMemberIsNoBuild`, `TestLeftOutByTheCompileIsNoBuild`,
`TestLeftOutPackageUnderACompiledRoot`, `TestJavaExcludedSourceIsNoBuild`, `TestUnwrittenMembers`,
`TestTestCompilesUnplannedMembers`, `GraphFactsTest`, `TestJavaGraphUnplannedMember`,
`TestJavaGraphStaticImportOverloads`. Figures: `e2e/BENCH.md` "Branch `graphdone`".

**Facts after a pack update (ticket JK-15TPG, 2026-12-26).** The facts a build reports are of the
pack's build that read them (`Manager.PackBuild`: the content of the pack's files, so the same files
written anew are the same build). A report is found under its own build alone, an incremental compile
is handed none of another build, and the graph drops the facts another build made: their members are
as those not compiled yet, named and compiled by the background build a question starts. That build
(`protocol.TriggerJkd`) runs a cached compile again when no report of the pack's present build is in
the cache (`pack.RunOptions.GraphReports`); every other build takes the hit. On the Java pack's tree
all 44 members (93 reports, 2,736 files) are compiled, about a minute at two actions at once, no
tests run. Tests: `TestGraphReportOfAnotherBuildOfThePack`,
`TestFactsOfAnotherBuildOfThePackAreDropped`, `TestJavaGraphAfterAPackUpdate`.

**The last three red graph cells (branch `graph3`, tickets JK-GJY04, JK-9MPQK, JK-3NRXM,
2026-12-01).** `member/read` carries `sourceFilters` (each source root's declared includes and
excludes; the Java pack's `include-src`/`exclude-src`): a file a root's filters leave out is one no
build compiles from the member's read alone, whoever built the member and whenever (guava-gwt's
two excluded files, whose root no report covered). Groovy's dynamic calls are bound when the
compiled code decides them (`PH/GroovyTypes.java`: a receiver whose run-time class the code shows,
the only method of the name and arity or the overload matching the arguments' run-time classes);
the rest are narrowed to the overloads the arguments allow, carry the context `dynamic Groovy`, and
the completeness line counts them ("N calls are dynamic Groovy (resolved at run time)"). An answer
listing dynamic calls is not complete, as the Java-only jk's; the scoreboard judges both by one
function. guava, assertj and spock-example are exact and complete (4 asks / 23 s, 1 / 3.2 s, 1 /
0.02 s; jkd 350, 168, 37 MiB). Tests: `TestFilteredOutFilesAreNoBuild`, `MembersTest`,
`GroovyCallsTest`, `TestUsagesNamesDynamicCalls`, `TestScoreboardGraphVerdict`, e2e
`TestJavaExcludedRootIsNoBuild`, `TestJavaGraphGroovyDynamicCalls`. Figures: `e2e/BENCH.md` "Branch
`graph3`".

**Resolution, packaging and import for the scoreboard (branch `resolvefix`, worker S16,
2026-11-30).** The processor graph resolves a workspace coordinate, the member's own included, to
the published artifact (Maven's `annotationProcessorPaths` apart from the reactor): guava's Error
Prone gets its Guava (`MavenPackageSource` substitutes per graph, raw edges cached per mode;
`LockOrchestratorWorkspaceSubstitutionTest`). A POM's `<source>`/`<target>` with no `<release>`
imports as `[javac] source-target = true`: the main and test compiles and javadoc take `-source N
-target N` against the build JDK's API, as Maven does, each `[multi-release]` entry still its own
`--release` (`JavacLevel`, `MavenImportRoundTripTest`). `jk test` with no selection leaves out the
classes a declared suite claims (`TestJavaDefaultSuiteLeavesClaimedClasses`). `[protobuf] test-src`
(protobuf-maven-plugin's `test-compile`) generates into the test compile through the plugin
bridge, which now carries a step's test sources (`ProtoCompilerPlanTest`, `PluginsTest`). The jar
carries `[java.manifest]` (`TestJavaJarManifest`). The formatter's slow-file notice is a warning,
not a failed file (`FormatEventsTest`), and the import shortener keeps a reference qualified where
a variable of the same name obscures the type (`FqcnShortenerTest`). jkd gives a workspace a new
pack manager when its output root moves (a `jk.toml` written by `jk import`;
`TestOutputRootFollowsTheManifest`); the new manager reads the root's remembered memory from the
journal as the old one did and takes the ceilings the old one's retries raised
(`TestReplacingManagerInheritsRaisedCeilings`). Gradle's `forkEvery` is `[java.test] classes-per-jvm`
(`TestJavaImportGradleBuild`). A member planned alone takes the root catalog's pins
(`WorkspaceMergeTest`). Not done: gson's JPMS suite on the module path and its ProGuard-processed
test class; see `docs/scoreboard.md`.

**The test JVM's launch (branch `runnerview`, worker S20, 2026-11-30).** A test JVM's class path
is what the build declared plus one boot class (`TestBoot`, as Surefire's booter), which starts
jk's runner in a loader below the tests' with the rows only the launcher and engines `jk lock`
added reach (`ClasspathResolver.testRunnerOnlyRows`, the test action's `runner-classpath`
inputs): assertj's TestNG suite that asserts opentest4j is absent passes. Tests that plug into
the launcher themselves (a `META-INF/services/org.junit.platform.launcher.*` on their class path,
found when the test JVM starts: `PH/LauncherServices`) get those rows on their class path, as the
Java-only jk and Surefire give it; the runner's loader (`TestBoot.RunnerLoader`) defines the
classes its path holds and finds the services jk's runner jar registers on its path alone, so a
member that depends on jk's runner and plugins (the pack host) runs jk's runner (branch
`junit-launcher`, JK-AZ9ZS: 14 of jk's own members' test JVMs died on main). Every launcher execute
runs on one thread `main` whose stack below the JUnit Platform is the JDK's (a `LambdaMetafactory`
class bound to `Launcher.execute`, hidden from stack traces), with the application's loader as
the context loader while a plan executes: AssertJ's 49 soft-assertion stack tests pass. The
Vintage engine's tests are discovered and run one top-level class at a time (`ClassByClass`, as
Surefire's JUnit 4 provider; a class only when its bytes or a supertype's say JUnit 3 or 4), the
other engines' in one request as before: guava-testlib (859,128 cases) and guava-tests (865,223)
complete at their own `-Xmx1536M`, where the whole root's plan ran out of it after 96,393 and
99,012. assertj is green (20511/0/95 against Maven's 20479/0/44); guava's row now fails in jkd,
which holds all 1.7 million cases and is killed at 7.5–10 GiB (`docs/scoreboard.md` ticket 37).
Losses: assertj's sampled test peak 2.9–3.0 GiB against 2.1–2.5 (ticket 42); guava's test wall 879
s against Maven's 509 s (39). Since branch `testjar` (worker S26): a test module runs on the module
path over its siblings' jars (`TestModules`; gson's test-jpms 11/1/0), a nested class an engine
reports alone is left out for every engine as Surefire and Gradle (`MemberClasses`), and a launcher
or engine the module declares stays the tests' (mockito-junit-jupiter 42/0/5 as Gradle's). Since
branch `excludes` (worker S29, JK-FDN50, JK-JEMQR): `jk import` carries Surefire's includes and
excludes (`regex:` patterns, `nested-classes` where a POM's own excludes drop the default) and
Gradle's test include, `java-test-fixtures` jar classpath and jar excludes as `[java.test]
include-classes`, `exclude-classes`, `nested-classes`, `on-jar` and `[java.jar] exclude`, which
the pack honours: guava 1,723,779/1/519 (Maven 1,723,780/0/519), mockito-core 2213/0/74. Since
branch `member-wins` (worker S33, JK-W9QVV) a member's own solve lets the siblings it reaches serve
a published edge onto their coordinates (main and test graphs; a frozen older lock drops such rows):
guava 1,723,780/0/519, Maven's exactly. Since branch `nodaemon` (worker S36, JK-GETMB) the tests'
thread is not a daemon (Surefire's `main`: normal priority, the creator's group and context loader),
so a thread a test makes is not one either; a daemon watch shuts its executor down once the runner's
thread ends, so the idle thread holds no JVM (the runner exits with `System.exit`; a hang is the
parent's idle watch's): commons-lang's `BasicThreadFactoryTest.testNewThreadNoDaemonFlag` passes,
85,487/0/15 on this machine (none of the time-zone failures here), commons-collections 17,949/0/82
in 47.7 s. Not done:
a sibling's tests on a member's jar (scoreboard ticket 51). Tests: `TestJavaRunnerOutOfTheTestsView`, `TestJavaVintageClassByClass`,
`TestThreadTest`, `ClassByClassTest`, `TestRunnerOnlyRowsTest`, `TestJavaTestsRunOnANonDaemonThread`.

**Classes that pass only apart from the split (branch `together`, worker S48, JK-MRAHG, JK-PAVYR,
2026-12-01; `docs/design/leases.md` section 12, `e2e/BENCH.md` "Branch `together`").** A split
suite's test JVMs share the member's working directory, and assertj-core's two converter test
classes race on one file under `target/` when two JVMs run them at once (27 and 81 failures on
main's pack, every assertj test run measured). A suite that ran over two or more JVMs at once and
failed now runs its failing classes (at most five; none after a hang or classes never run) once
more in one JVM, alone, in the same step; a class that passes is reported passed at attempt 2 with
a warning naming it (`java:test-run-apart`), counted on jk test's success line ("N test
containers passed only on a rerun") and in the record (`tests.passedOnRerun`, `jk history show`),
and remembered beside the class walls to run apart from the start until its class files change; a
class that fails again is reported once. `[java.test] rerun-apart = false` turns it off (keyed);
`[test] workers` now pins the suite's JVMs. assertj: 20,479/0/42 on every run before `import2`,
20,504/0/45 after it (Maven 20,498/0/46; 3 of 3 from clean homes each, and each second run, kept apart). Loss: about 4 s of serial wall on later runs (the two
classes after the others). Tests: `SplitRerunTest`, `CaseSpoolTest`, `JkBuildParserTestJvmTest`,
`TestJvmsTest`, `TestLaterAttemptPassIsARerun`,
`TestTestTailCountsRerunContainers`, `TestJavaSplitRaceRunsApart`, `TestJavaSplitRaceSaidAndCounted`.

**Test-step memory and guava's wall (branch `testmem`, worker S39, JK-EGXNS, JK-6P4WT, 2026-12-01;
`e2e/BENCH.md` "Branch `testmem`", `docs/design/leases.md` section 11).** Read as process trees
(`JK_E2E_SCOREBOARD_TRACE=1`): commons-io's 1.7 GiB test peak was its failed build's Checkstyle
and SpotBugs JVMs, still running after jkd cancelled their steps (a cancelled plugin step now kills
its fork and the tools it started); the other JVM rows' excess was two test JVMs, each growing to
its 2 GiB ceiling and keeping a test's gigabyte (test JVMs whose heap the pack plans and the lint
tools' JVMs now size for footprint: `GCTimeRatio=4`, free ratios 10/30; commons-collections and
jackson-core about 0.5 GiB lower at the same walls); guava's test JVMs spent most of their time in
jk's listener parsing unique ids (a start is now unparsed, a Vintage id skips the platform parse
and its walk reads from the innermost segment without a regex), and the host kept the parent id of
every case (488 MB live; now forgotten as each container ends; on a small lease it had run out of
heap and the whole step ran again). The suites' recording no longer takes the JUnit Platform's own
events. mockito's build peak (1,399 MiB, over the Java-only jk's) was a Kotlin compile daemon the
Gradle import had started; the import now compiles a build's Kotlin logic in Gradle's own daemon
(build 450 MiB, import 3.1 → 2.1 GiB). guava on the quiet box: 762 → 594 s, peak 4,950 → 3,393 MiB (Maven there 474 s, 4,591 MiB).
Not done: guava's remaining 120 s (the Vintage engine's per-class discovery, 161 s of guava-tests'
JVM outside its classes, whose own time is Surefire's; its test compile inside the step; jkd's
33 s reading results after the JVM), a remembered heap for test JVMs. Tests: `PluginForkTest`, `LauncherPathTest`, `JUnitUniqueIdsTest`, `TestWatchTest`,
`SuiteReadsTest`, `CaseRunTest`, `TestJvmsTest`, `GradleModelQueryTest`.

**Test walls: guava's and assertj's (branch `testwall`, JK-0ZGFY, JK-9S1PZ, JK-6X2VP, 2026-12-01;
`e2e/BENCH.md` "Branch `testwall`", `docs/design/leases.md` section 14).** A test action's
classes that passed go to a live report as they end, which jkd follows while the action runs (it
read every action's results after its last JVM: guava's step ended 50 s after it, now 9 s); a
cold split counts the Java sources under every test root and `extra-src` (guava-tests ran in one JVM); a split's JUnit 3/4
classes are listed from the root's class files (the listing discovered every class, 66 s, and
queued guava's `*Tester` classes, run on their own); a split suite's JVMs past its first wait for
the other suites' JVMs to end; classes kept together run in one JVM beside the others, apart only
if they still race. guava on the second quiet box: 582.9 → 405.0 s, peak 3,570 → 4,490 MiB (Maven 472.7 s, 4,616 MiB). assertj unchanged
(53.9 / 54.8 s, Maven 58.8): its critical path is assertj-core's test compile under the other
members' work on 7 cores (14–20 s apart, 31–34 s in the run; not the Kotlin compile) and its one
test JVM. Not done: JUnit 3/4 through JUnit 4's own runner (guava-tests' JVM 461 s on JDK 21
against Surefire's 382), the tests' JDK of Surefire's `jdkToolchain` (17 against Maven's 21: 36 s),
the test compile's place in the scoreboard's cells (scoreboard tickets 65–70). Tests:
`TestWorkerFileReportIsReadWhileItRuns`, `TestWorkerRunAgainLeavesOutWhatItReported`,
`CaseSpoolTest`, `TestSourcesTest`, `VintageNamesTest`, `TestJavaVintageSplitRunsWhatOneJvmRuns`,
`TestJvmGateTest`, `SplitRerunTest`, `TestJavaSplitRaceRunsApart`, `TestJavaSplitRaceSaidAndCounted`.

**Blocked rows (branch `blockedrows`, 2026-11-29).** `jk test -g` sends `tests.guard` (the
guard's suites, then the guard lanes; a pack that does not apply it fails the job). A pack's
describe lists `programs`; `jk <program> …` runs `jk tool run -- <program> …`, whose
`tool/resolve` answer now carries `env`: the Java pack provisions Maven and Gradle with jk's
resolvers through jkd's fetch (`PH/ToolPrograms.java`; the Java jk's Maven event spy and its
`-t -X` options are not carried). A plugin step's generated `.kt` joins the Kotlin compile
(protobuf `kotlin = true`). `kind = "tests"` holds in a workspace read member by member, and an
edge to a sibling with no tests to compile is dropped (`TestJavaTestsKindSibling`). A member's
test classes reach the test JVM at a `target/test-classes` path (hard links under the run's
scratch), as ArchUnit's `DoNotIncludeTests` expects. `Unsupported`: a member planned nothing is
an error, not a warning with exit 0; a table jk's model refuses is said not built; build logic
is warned about. `TestJavaDayOneExamples` runs a pack program's check as written. Not done:
Lint, build variants, running build logic, the batteries whose Java was not cut (Quarkus,
carried since branch `quarkus`, Hibernate and JavaFX since branch `batteries2`, Grails and IntelliJ since branch `batteries3`; Android, Lint), third-party plugins, `--aot-cache`, `jk dev`
(`docs/parity-audit.md` section 7).

**Lint, build variants and build logic (branch `exrows`, worker S19, JK-N2DEW, JK-E3648, JK-TMS3R,
2026-11-30).** jk's lint plugin is in `packs/java/jvm/plugins/lint` (its Java brought over from
jk-java, its test closure in the tree's lock) and laid down beside the pack; the bridge carries it:
a step that reads the compiled classes and contributes nothing is a check (`Plugins.check`), stage
`check`, after the compile, planned where the verb builds the jar; every plugin step writes its
findings to a `jk-diagnostics` report (file, line, column, rule), so a warning replays on a cache
hit (the bridge had read the plugin SDK's `sev`/`msg` replies as `severity`/`message` and lost
them). `[java.lint]` builds, and `jk import` writes it again (`ImportedLint` drops it only from a
pack laid down without the plugin; `TestJavaImportKeepsLint`). Build variants: `jk build --variant
<dim>=<value>` (`-i`, `--release`; `BuildRequest.variants`) folds the selection into the member's
model with jk's `VariantApply`; the lock solves every value's dependencies at once and the
classpaths are the selected value's rows; an unselected mandatory dimension is an error naming it
(`TestJavaVariants`). A module's `.jk/scripts` stems (`before-compile`, `after-resources`,
`after-compile`, `before-package`) run as one action each through jk's Groovy and Kotlin script
hosts, keyed on the module's sources, manifest and lock; a `before-compile` script's output is
compiled, the others' laid below the classes (`BuildLogic`, `TestJavaBuildLogic`); a root's
`after-build` and `guard` stems run since branch `rows3` (`PH/RootLogic`); a script added, removed, edited or given `jk: always` replans a no-op since branch `script-replan` (JK-BXJW1: `pack.json` names each member's and the root's `.jk/scripts` as plan cache `dirs`, and plan and resolve answers report a `[java.build] logic` directory as `reads.dirs`; before, the cached plan ran a removed script and failed, and ignored a new one; `TestJavaBuildLogicScriptReplan`, `TestJavaBuildLogicRootScriptReplan`). Day-one: lint/checkstyle, packaging/variants
(`run.sh`), build-logic/line-count and lint/all-tools (Checkstyle, PMD, SpotBugs, detekt) pass
every check; spring-petclinic imports with its `[java.lint]` (nohttp's Checkstyle rules on their
classpath jar) and builds with it (`jk build -S` 15.9 s, 453 MiB, a first build in that home);
profiles-vs-variants gets past its variant and profile and stops at `jk tree
--no-default-features` (features, not built). Against the Java-only jk 0.60.0 on the same
box (a fresh copy, the daemon or engine stopped, its action cache emptied, the store warm; peak of
every process naming the private home; two runs each, load 4.3–7.2): lint/checkstyle `jk build`
2.07/2.06 s and 500/481 MiB against 3.28/3.29 s and 584/598 MiB; line-count 2.51/2.13 s and 568/355
MiB against 3.16/3.12 s and 582/582 MiB; variants (`--variant contentType=demo -S`) 1.30/1.30 s and
330/332 MiB against 1.91/1.85 s and 510/446 MiB. Not done: `--aot-cache` (JK-JPRKD), a member's
variant dependencies reaching its dependents.

**Quarkus (branch `quarkus`, worker S42, JK-B7BT6, JK-K0AB1, 2026-12-01).** jk's Quarkus plugin is
in `packs/java/jvm/plugins/quarkus` (its classes as jk 0.60.0 shipped them, its tests passing in
the tree; Quarkus's bootstrap is a tool the lock pins, not part of the pack) and laid down beside
the pack. The bridge gained the forms it needed, none of them Quarkus's by name: a step that reads
the classes and whose output the packager reads is a product of the compile (`Plugins.product`,
stage `package`, planned where the packager is); a step's runtime entries (`runtime-entries`,
`test-runtime-entries`) and routed repositories (`repositories`, written without credentials,
`StepRoutes`) reach its spec; the closures a plugin resolves for the lock
(`[[contribute.lock-closure]]`) are pinned in the member's lock by the plugin's own fork
(`LockClosures.pin` with a pack `Asker`, told the resolve's network policy) and handed to the
steps that read them as repositories keyed by every file's digest; a step that feeds the test
JVMs (`contributesTestJvmArgs`) runs before the tests and its file's lines start every test JVM
(`StepJvmArgs`), the suite in one JVM when it asks (`TestJvms.one`); a packager writes and declares
what it lays beside the jar (`quarkus-app/`, `lib/`, `app/`, `quarkus/`) and takes a main only if
there is one; `jk image` ships a packager's runnable tree; the plugin's forks run on the host's JDK
when the member's is older. An entry says whether it is another member of the workspace, whose jar no
repository has (`RuntimeEntry.member`), and the fixed ports a framework's tests bind
(`[contribute] test-ports`) are locks its test actions hold (`CaseLaunches.portLocks`), so two such
members take turns. Refused loudly: `jk native` of a Quarkus member. Absent: dev mode.
Tests that failed before: `PluginsTest` (a product, a test-JVM step, Quarkus carried),
`PluginForkTest`, `StepRoutesTest`, `TestJvmsTest`, the plugin's own `QuarkusAugmentArgsTest`, the
Go `TestJavaSaysWhatItDoesNotBuild/quarkus` (now built and planned) and e2e `TestJavaQuarkus` (one
endpoint, one `@QuarkusTest`; network). quarkus-getting-started builds and tests 2/0/0
(`docs/scoreboard.md` note 55) and jk-examples 02-services/quarkus-rest passes build, test,
`jk test -g` (Dev Services on Podman), guard and image (`e2e/BENCH.md`, "Branch `quarkus`").

**Hibernate and JavaFX (branch `batteries2`, worker S49, JK-K0AB1, 2026-12-01).** jk's two plugins
are in `packs/java/jvm/plugins/hibernate` and `plugins/javafx` (their classes as jk 0.60.0 shipped
them; Hibernate's three test classes pass in the tree) and laid down beside the pack. Two bridge
forms, neither named for a framework. A step that replaces the compiled classes
(`transformsClasses`, `PH/ClassesTransform.java`): it reads the compile's classes and writes the
tree again, is planned where the jar is, and its output is the member's classes for everything
that runs or ships them (the jar or a plugin's packager, the member's test JVMs and those of the
members that depend on it, the fat jar, the war, the minified jar, the coverage report), while
compiles against the member read javac's classes by interface and the graph facts stay the
compile's; one such step per member. A plugin's JVM modules (`[contribute.jvm-modules]`,
`PH/JvmModules.java`): the plan carries the prefix and the modules to add, the test worker puts
every classpath jar that declares a module under the prefix on each test JVM's module path with
`--add-modules` (`StepJvmArgs`), and `jk run`'s launch layout copies those jars into `modules/`
beside `lib/`, the program's `--module-path`. Refused loudly: `jk image` and `jk native` of a
member with such a contribution. The OpenJFX platform jar in the lock is the locking host's, as
under jk 0.60.0. Tests that failed before: `PluginsTest` (a classes transform is run and is no
check; both carried), `JvmModulesTest`, Go `TestJavaSaysWhatItDoesNotBuild/javafx` and
`/hibernate` (built, not refused), e2e `TestJavaHibernate` and `TestJavaJavaFX` (network).
jk-examples 02-services/spring-boot-jpa-enhanced passes lock, build, test (6 cases), run and guard;
04-clients/javafx-desktop passes lock, build, test (3) and guard, and its `jk run` stops at "Unable
to open DISPLAY" as jk 0.60.0's does here (`e2e/BENCH.md`, "Branch `batteries2`").

**The no-op after a build (branch `noop`, JK-SDWVW, 2026-12-01; `e2e/BENCH.md` "Branch `noop`").**
The self-host warm no-op is 0.20 s (0.38–0.39 s on main, 0.33–0.34 s before `quarkus`): jk-lock.toml
reads in linear time (its TOML position index was quadratic: 127 ms for the self-host lock), and
plan-cache stamps and output digests taken inside the racy window are verified once more in the
background after it, so the build after a build reads them by stat. Tests: `TestParseLockIsLinear`,
`TestDocumentPositionsAreTheParsers`, `TestPlanCacheSettlesRacyInputs`, `TestRacyDigestIsSettled`.

**A replayed test and the no-op after a build (branch `fastpaths`, JK-3BPTM, JK-G1B2K, JK-485Y9,
2026-12-01; `e2e/BENCH.md` "Branch `fastpaths`").** A replayed `jk test` takes 0.009 s on a 10-case
fixture, 0.015 s on spring-petclinic and 0.035 s on commons-collections' 17,949 cases (were 0.024,
0.37 and 0.18 s; the Java-only jk 0.10, 0.17–0.20 and 0.25–0.31 s); `-O jsonl` of that suite 0.15 s
(0.34 s; old 0.24 s). The self-host no-op is 0.14 s right after the cold build and 0.08 s after
(0.21 and 0.15 s). No input glob walks jkd's output directory (petclinic's lint step was keyed on
`target/jk-results.md` and ran on every test). The racy window is the file system's, probed once
per device (`internal/fstamp/window.go`; 2 s where unprobed, coarse or skewed). A replayed test step
sends a client that shows failures only its containers (the counts), diagnostics and failures, the
cases staying in the restored report; a run of replayed outcomes leaves the test history alone; the
run record is synced after the client heard the job finish; the graph's refresh after a build waits
for 150 ms without a build-shaped job (`internal/front/anchors.go`: when, not what); `-O jsonl` lines
go out in batches, cut from the event's bytes. `JK_PHASES=<file>` traces jk's and jkd's phases
(`internal/phases`). The plan cache's growth after a cold build was its `test/collect` answers, not a
key that moved. Tests: `TestGlobsSkipTheOutputRoot`, `TestRacyWindowIsTheFileSystems`,
`TestWindowOfSamples`, `TestProbe`, `TestReadSetLookupSeesEveryChange`,
`TestReadSetsValueEachFileOncePerLookup`, `TestReplayCountsLeavesPassedCasesOut`,
`TestJSONLReplayForCounts`, `TestReplayLeavesTheHistoryAlone`, `TestSettleDoesNotWaitForTheSync`,
`TestRefreshAfterABuildWaitsForTheNextJob`, `TestLagWriterBatchesLines`,
`TestMachineFastPathWritesTheSameLines`.

**Grails and IntelliJ (branch `batteries3`, worker S54, JK-1A609, 2026-12-01).** jk's two plugins
are in `packs/java/jvm/plugins/grails` and `plugins/intellij` (their classes as jk 0.60.0 shipped
them, plus the IDE's three statistics switches off in IntelliJ's test JVM; their 1 and 5 test
classes pass in the tree) and laid down beside the pack. Grails asked for no step: its manifest's
`[[contribute.source-roots]]` are read by `PH/PluginRoots.java` (the `grails-app/` source roots
join the main compiles' roots, Groovy and Java alike; its resource roots the copied resources),
and its `grails-jar` packager (Boot's, vendored in its worker jar) needed only the existing
packager form; `[packaging] run-system-properties` now reach `jk run`. IntelliJ asked for three
forms, none named for a framework: a plugin's provided jars (`[[contribute.provided-classpath]]`,
`PH/PluginProvided.java`: step tools the lock pins, globbed out of an unpacked archive or a
closure, on the main compile, the test compile and the test JVMs by scope, one keyed input per
tool and the paths in the worker's spec; the test-runtime ones fetched only where tests run, so
`jk build -S` never unpacks the distribution); a step's file of jars for every test JVM
(`contributesTestClasspath`, beside the existing test-JVM arguments, `StepJvmArgs`); and the
JUnit Platform launcher on the tests' class path, not below it, when a provided jar registers a
launcher service (the platform test framework's session listener). A packager's `[packaging]
artifact-extension` names the jar action's output (`<name>-<version>.zip`). Groovy gets the
grails-app roots; Kotlin or Groovy in an IntelliJ member did not see the provided jars (javac
did) until branch `provided-kotlin` (JK-CAYY1): every compile worker (javac and Scala's joint
compile, kotlinc, groovyc, KSP) takes its classpath from `PluginProvided.compileClasspath`, and
the Kotlin, Groovy and KSP compiles ahead of javac take the provided tools' inputs with javac's
classpath (`Langs.classpathOf`), so a changed provided jar compiles them again; e2e
`TestJavaProvidedJarsReachEveryCompiler` (offline: a fake platform in a private repository; a
Kotlin, a Groovy, a mixed and a Java member; the Kotlin member's tests see the `plugins` and
`requires` bundled plugins and not an unnamed one). A member with no plugin table pays one map read per root lookup and nothing else. Tests
that failed before: `PluginsTest` (a step that lists jars for the test JVMs runs; both carried),
`PluginProvidedTest`, `PluginRootsTest`, Go `TestJavaSaysWhatItDoesNotBuild/grails` (network),
e2e `TestJavaGrails` (network) and `TestJavaIntellij` (`JK_E2E_INTELLIJ=1`: the distribution is
about 1 GiB). jk-examples 02-services/grails-app passes lock, build (5 tests), test, run and
guard, its jar entry for entry jk 0.60.0's; 05-recipes/plugins/intellij-plugin passes lock, build
(3 tests in a headless IDE), test, guard and the zip check. Loss: the IDE's tests start
`/sbin/ldconfig` and read the whole environment, which the pack does not cache, so every build
runs them again (about 3 s; jk 0.60.0 cached them), said as "test results not cached: its tests
start programs, which take the whole environment". Rebased onto the two-level test keys
(`testkeys`): Grails's first `jk test` after `jk build`, and the build after it, replay its tests
(the second build re-ran them once before); `grails` and `intellij` are built-in names a declared
plugin may not take, both fork (the in-host set stays `lint` and `quarkus`), and a declared
plugin's provided jars are refused as its other test-JVM forms are. Numbers in `e2e/BENCH.md`,
"Branch `batteries3`".

**The scenarios that still failed (branch `rows3`, worker S23, JK-RM3D1, JK-VV62Q, JK-XZR95,
JK-Y4SZB, JK-H8AW4, JK-01Z3N, JK-GTPA4, 2026-11-30).** 13 of 13 templates and 40 of 49 scenarios
pass every check (`docs/parity-audit.md` section 10, a local jk-examples patch for its stale pins).
jkd plans a pack's members in one `plan/actions` call unless they interleave with another pack's
(`planRounds`; `PlanParams.later` names the members a split leaves for later), so a workspace
guard sees every member; front-end members are modules of the guard's model. The node pack applies
`tests.guard` (its tests are the default tier's). The Java pack runs a root's `after-build` and
`guard` stems (`PH/RootLogic`). `project/import` carries the client's environment (toolchain hints:
`JAVA_HOME`). The Gradle import reads a test task's argument providers. `OutputDecl.keepTimes`
(store packed) restores files with their recorded times: the `--aot-cache` directory and the jlink
image are restored onto their trained caches, and `--aot-cache` is cached.

**The audit again, and the pack beyond the test runner (branch `audit2`, worker S22, JK-WY3W8,
JK-3H99T, JK-B0JVF, JK-JPRKD, JK-0KZEK, 2026-11-30).** Every template and jk-examples scenario run
again on `main@6467e2d` through the harness (`docs/parity-audit.md` section 8): 13 of 13 templates
and 36 of 49 scenarios pass every check, 38 after this branch, and netty's own check (its build
without tests) passes. `jk build -T/--aot-cache` (`BuildRequest.startupCache`) plans
`java:aot-cache` after the jar (`PH/AotCaches`): the Java jk's `target/aot-cache` layout trained by
`AotTraining` (record, create, a run that must map it; CDS before JDK 25), never cached, since a
restored output's jars carry new times and the JVM refuses a cache whose jar time moved
(`TestJavaAotCache`). `jk deps`/`tree` and `jk why` take `-e/--features` and
`-n/--no-default-features` (`DepsParams`), read through jk's `FeatureSelection`. A lock row of a
non-jar Maven type is fetched under its own extension (netty's `tar.gz` GraalVM natives were a
404). `fixtures = true` on a sibling in a jkd workspace puts its compiled fixtures on the test
compile and run (`TestJavaFixturesSibling`); mockito imports, builds its 22 members and runs every
module's tests: 2,422/20/96 in 41 s (14 of the failures are mockito-errorprone's, whose Gradle
`jvmArgs` the import does not carry). A pin a member holds only through a sibling is a floor in
its own solve (`LockOrchestrator.withCarriedFloors`, jk's `carried`): hoplite-aws-kotlin, which did
not resolve, builds. A lock section from a plan of some of a pack's members (`-m`) is no longer
recorded as fresh, so the next whole build resolves the rest instead of refusing them frozen
(`TestLockStatePartialPlanIsNotFrozen`, `TestJavaPartialBuildThenWhole`). The Groovy build-logic
host's seven pinned jars are packages of the member's resolution and inputs of the script's action,
fetched by jkd rather than while planning; `.kts` stems run (`TestJavaBuildLogicKts`). A member's
variant dependencies already reached its dependents (`TestJavaVariantsInWorkspace`). Not done: a
workspace root's `after-build` and `guard` stems; the Kotlin script host's Kotlin, still
provisioned inside the worker; hotel-reservations' guard, planned once per plan round over part of
the workspace; `jk import` binding the pack host's JDK without the client's `JAVA_HOME`.

**Go against the go command (branch `gowall`, 2026-11-30).** A member plans one `go test -json`
over `./...` (or the selected packages), as `go test ./...` runs, not one per package: `jk test`
plans no `go build` before it (it compiles and reports packages without tests), and a compile
error it reports fails the job as a build (exit 1). The build that writes the host's executables
is `GOBIN=<dir> go install ./...` (branch `gofirst`: `go build -o <dir>/` built only the main
packages and what they import, so a package no main imports went uncompiled and `jk test`
compiled it); links remain for other targets and `jk run`. A plan with no test and no vet lists
without `-test`, so a cold module cache fetches no test-only module.
`go vet` is `jk check`'s, and `jk build`'s after the build with `[go] vet = true`. The exact pass
reads build constraints before listing (`gograph/passplan.go`): only the platforms files are for,
cgo sources through cgo's own output in the host pass (`//line` back to the source), tag groups
with this platform's cgo, passes for other platforms and tags checking dependencies from source
(nothing compiles for them), a file no configuration of the toolchain builds (`ignore`, an older
Go's fallback) never built. A usages answer counts only the packages that can use the target's (a
nested module that does not compile and does not import it no longer makes it incomplete), and a
file the pack answers with an exact fragment holding no fact (a `_` directory) counts as one no
build compiles. The pass a background refresh starts after a build yields to the workspace's
builds (`graphsvc/yield.go`), reads only what the builds compiled (`graph/extract` `background`:
a nested module that is not a member waits for a question; JK-6NK8C, branch `goafter`: on
sentry-go it compiled 17 nested modules' dependency trees after `jk test` had returned) and is
listed by `jk status` ("Background") while it runs or waits. Tests: `TestPlanVerbs`, `TestPlanActions`, `TestOutcomeExitCodes`,
`TestPlanPasses`, `TestMemberCgo`, `TestUsagesCompletenessPerPackage`, `TestNoFactsFileIsNoBuild`,
`TestBackgroundPassYieldsToJobs`; the scoreboard's Go rows (`docs/scoreboard.md`). A question
asked as a passing build or test ends waits for the exact pass over what it compiled
(`graphsvc.Config.BuildWait`, 20 s unless the pass is expected to take longer) and says how long
(`TestAnswerAfterABuildWaitsForThePass`; helm: exact on the first ask after `jk test`, 1.9 s, and
after `jk build -S`, 5.0 s). Not done: one `go test` per `go.work` workspace (a process per module
now); helm's `jk test` is still 5.7% over `go test` (1.2 s of it not attributed) and its cold
`jk build -S` 1.13× `go build ./...` (the cache program's cold puts, ~1.8 s).

**Agent wiring and MCP parity (branch `agents`, 2026-11-28).** `jk agents` (agents/setup) writes jk's
AGENTS.md section and each agent's files as the Java jk did (Claude Code: CLAUDE.md import,
`.mcp.json`, settings permissions and the PreToolUse hook; Cursor, VS Code, Gemini, opencode, agy;
the Codex note), from the tool set jkd serves and the parts the workspace's packs ship in their
`agents` directory (the Java pack: `[java]`, group:artifact, never mvn or gradle; skill pages
layout, jdk and a dependencies part); `jk agent-hook` answers the hook without the daemon; a
build refreshes the section where AGENTS.md has one (from the workspace's member packs, asking
no pack host); `jk skill` and the MCP skill serve the same
eight topics (six neutral, two the Java pack's; imports, plugins and guards are not ported: the
features are not in jkd). MCP: deps (relocks through a lock job), why, outdated, update, graph
and slowest are listed and work; `tests=["C#m"]` reaches the job as a container and a case;
`affected` and `deadline_s` are gone from `build` (`TestEveryJobFieldIsServed`); `check=true` reaches a format job; flaky lists, shows, tracks and releases (list and show only until branch `rest`); a file's
usages lead with its stale anchors. The benches: `TestAgentBenchTier0` (the smoke tasks, scripted,
no model) and `TestGraphRetrievalBench` (the earlier bench's questions over MCP) run jkd;
`e2e/agentbench/run` runs the earlier harness's tiers 1 and 2 (`e2e/BENCH.md`,
"Agent benches"), and `e2e/agentbench/bench` runs tiers 0 and 1 with a model on four arms (vanilla,
standard LSP, Gortex, jk) with Java and Go tasks; tier 1 ran three times per
cell, all green (`e2e/BENCH.md`, "Agent bench, tier 1"). Since wave A was integrated, rename and delete (`internal/refactor`) are listed,
`build(kind=install)` installs, and `publish` is a tool of its own (a dry run unless `upload=true`;
`build` never starts a publish). Not done: run (no app backend), an instance move and
extract_interface, explain, affected_tests, disk, new, export, ide, doctor and machine over MCP;
library and `dep:` graph addresses; a field's or type's anchors in its usages (no binds edges).

**The agent surface for the first release (branch `surface`, worker D4, 2026-11-28).** Every tool is
reachable from any host: `skill(tool=X)` answers X's card and `skill(tool=X, args={…})` calls X on
the same session (bind by dir, progress, cancellation and the text backstop as for a direct call);
the instructions name it, not `tools/list extended=true`, which no host's model can send. (Since wave
D's integration `skill` runs only read-only tools and stays read-only; `call(tool=X, args={…})`, on
the default list in place of `deps`, runs the ones that write.) Safe-edit tokens: `read` ends with `sha path@…`, and rename, delete, move,
pull_up and extract_interface take `base_sha` and end with `new_sha`. Every byte ceiling keeps a
literal headroom (`e2e/BENCH.md`, "The agent surface's fixed bytes"). `jk agents` wires 14 hosts:
the seven before, now with Codex for real (its `config.toml` by a comment-keeping merge, its hooks),
plus Copilot CLI (hook, denials only), Windsurf, Zed, Cline, Kilo Code, Continue and Kiro; `-g` writes
each host's user-level MCP entry; `jk doctor` runs each installed hook on a sample call; `jk self
update` re-applies the recorded wirings; `-R` leaves nothing. `jk --help` lists a harness's verbs
(pack.json `verbs`: install, publish, add, deps, ide, …) only in a project of that harness, under its
product ("JumpKick Java commands:"); the AGENTS.md section and the skill's core speak of the workbench
alone. `docs/user/` is started. Not done: the new hosts' formats are from Gortex's adapters and
vendor docs, not checked against the hosts; no model was run against the new route or the tokens;
completion still offers every verb; the MCP tool list is per daemon, not per project, so `deps` is
listed in a Go project when the Java harness is loaded.

**Wave Z integrated (branch `integ`, 2026-11-28).** `plan-cache`, `hosts`, `java-facts` and
`java-reach` merged in that order, and `wip/pack-graph`, `wip/pack-reach` into `wip/pack-host`.
Choices where they met: the pack host keeps Z1's 192 MiB heap (Z2's `pack.json` held 512); a
job's `--offline` reaches `deps/resolve` through either `PlanRequest.Offline` (Z2) or
`BuildRequest.offline` (Z4); `lock` and `format` are both plannable verbs; Java compiles go through
Z1's `compileResident` with Z3's facts session around them. Closed between them, each with a test
that failed before: the host's resolve reports its `settings.xml` and `config.toml` reads (the
plan cache served them stale; `TestJavaPlanCacheInputs`), a fresh declared tree no longer keeps out
an answer that reports reads, and `-F`/`-r` reset each stateful action's state so a forced Java
compile is full (`TestJavaForceCompilesEverything`). Checked and holding without a change: the
Java plan answers `appliedTests`, so `jk test -S` is not refused (`TestJavaPlanCacheInputs`,
`TestSelfHostVerbs`); a host waiting on `fetch/get` is busy to pressure shedding
(`TestHostAwaitingFetchIsNotShed`); graph facts, format and tests in one tools JVM
(`JK_PACK_JAVA_ONE_TOOLS=1`: `packs/java` and the Java e2e tests, `TestJavaExactGraph` among them,
pass); a plan from the cache keeps every action's state inputs and graph reports. Measured on the
merged tree, same session as the Java-only jk (`e2e/BENCH.md`, "After wave Z, integrated"): jkd
wins every row but `format --check` (10.6 s against 8.9 s) and the processes at the test peak (20
against 17); the first no-op after an idle-out is 0.2 s against 1.9 s; the graph facts cost the
cold build 4.4 s and 450 MiB of `javac` peak (2.7 GiB tree with them, 2.3 without). Re-measured
2026-12-08 (`e2e/BENCH.md`, branch `ci-graph`): 1–7 % cold wall, about 5 % CPU, the pack host's
peak +320 MiB on average inside overlapping ranges; no setting yet (JK-XVXM4). Not seen
here: Z3's jkd near 1 GiB during an ABI-edit build with a graph in memory (the self-host test
holds no graph; jkd stayed at 56–80 MiB on builds, 154 MiB during the format check); Z1's cold
plan (8–9 s) was not re-measured.

**Lean 2: the Java side's losses** (branch `lean2`, worker A1, 2026-11-28; `e2e/BENCH.md`, "Lean
2"). Done, each with a test that failed before: the host's cold plan of jk's tree 2.2–3.1 s where
it was 9.0 (the host alone, a replayed capture; 3.5 s for a test plan through jkd on a restarted
host, load 14–19) and a warm one 0.22 s, from memoising overlay parses in `JkBuildParser`, request
facts kept under an overlay (`RequestScope`, each host call a job request), plugin descriptors
registered once per root and `Unsupported`'s manifest reads memoised; the graph facts streamed to
their report (the `javac` peak no longer rises with them; the wall cost is not separable from noise
here); plans holding `java:test` cached: `PlanReads.listings` (one directory's entries) in the
contract, and the host reports what its test keys read (read records, the split count, the files
suites read and their directories, `PATH` places for programs they start, store worker jars);
member/read in a fixed package order (a restarted host's replay always differed and re-planned
everything); `worker/lease` (an execution asks jkd for more memory for the processes it starts) and
the test JVM heap ladder on it (jk's `HeapLadder` and `SuiteHeapRun`, made public); a pool with
nothing left in a run trimmed at once (the whole test suite 90–103 s, 6.5–6.7 GiB, 15 processes at
the peak, where it was 101 s, 7.0 GiB, 28 on the same branch before). Not done: the 6.0 GiB test
peak (the peak is now test compiles overlapping the first suites); `format --check` (11.2 s against
the Java-only jk's 8.9 s, not profiled); planner and tools as one program with roles, which needs a
host that serves pools (`servedBy`, `docs/design/runtime-hosts.md` 5.5); the AOT cache (0.3–0.9 s
off a cold plan, not adopted); hashing the lock's Maven-repository jars on every host start; the
ladder's learned heaps and the retry of a memory kill. On jk's tree a `jk test` with nothing changed
still asks the host for `plan/actions` (66 of 67 answers reused): a suite's read record moved
between runs; on the fixture it starts no planner (`TestJavaTestPlanCached`).

**Wave A integrated (branch `integ`, worker I2, 2026-11-28; `e2e/BENCH.md`, "After wave A,
integrated").** `lean2`, `refactor` (with `refactor-answers`), `agents` and `ship` merged, and
`wip/pack-refactor`, `wip/pack-ship` into `wip/pack-host`; only docs, `pack.json` (the test kind is
cacheable since `lean2`, install and publish are not), `worker.go`, `protocol/methods.go` and the
MCP backends conflicted. Closed between them, each with a test that failed before: `build` over MCP
no longer starts a publish (it would have uploaded): `publish` is a tool of its own, a dry run
unless `upload=true` (`TestPublishIsADryRunUnlessUpload`, `TestMCPBuildKindPublishIsRefused`); a
job dedup compares `skipKinds`, `workers` and `publish`, so an agent's build is never handed the
background test compile's verdict (`TestBackgroundCompileIsNotTheAgentsBuild`); the jlink image's
and native-image's processes are leased (`cost.childBytes`; `TestJavaAppOutputs`,
`TestJavaNativeImage`); the AGENTS.md section, the hook and the skill name rename now that it is
served, and no package rename, move or guard run (`TestAgentsWiring`); a library's sources jar is
in every build again (27 MiB at the median of three A/B runs; `TestContract`,
`TestJavaPlanCacheShipAndRename`); the background test compile runs one action at a time (branch
`lean3`: tree 2,364 MiB, within a cold build's peak; 4 actions 3,598 MiB); version lists through jkd keep jk's one-day metadata cache and stale copy
(`JkdFetchTest`; Central's 429s had been skipping the Java e2e tests). Audited and holding without a
change: the plan cache against install, publish and a rename's second build (install and publish
plans are never kept; a moved type is planned again; `TestJavaPlanCacheShipAndRename`); the
background compile yields to a publish and restarts after it. Measured against the Java-only jk in
one session: jkd wins the cold build, no-ops, body edits, the test suite (97.5 s, 5.9 GiB, 15
processes against 169.2 s, 11.8 GiB, 25), idle memory and the first command after an idle-out, the
graph's usages questions and memory, the small rename and install; it loses the ABI edit (10.2 s
against 9.6, one run), `format --check` (10.6 s against 9.1), the wide rename's wall (53.0 s
against 36.6, though the Java-only jk's left the tree uncompilable), and find, outline, impact and
library questions (2.0–5.6 s against 1.6–1.9, beside a background compile). Not compared: `jk
publish --dry-run` of jk's tree (both refused without the release key).

**Wave B integrated (branch `integ`, worker I3, 2026-11-28; `e2e/BENCH.md`, "After wave B,
integrated").** `lean3`, `verbs`, `plugins`, `quality` and `lifecycle` merged; `wip/pack-plugins`,
`wip/pack-quality` and `wip/pack-life` into `wip/pack-host` without a conflict. Conflicts: docs; the
daemon's and MCP's wiring, `protocol/methods.go` and its tests (both families kept); B2's
`newManager(root)` and B5's `attachManager(e)` (kept B2's, B5's now calls it); two helpers declared
twice (`relTo` with different rules, renamed `relWithin` in `cmd/jk/project.go`; `readFile`).
`protocol/asyncapi.json` regenerates unchanged; `assemble.sh` as merged builds the host, the plugin
bundles and the rewriter in one run. Closed, each with a test that failed before: the plan cache kept
guard's "no jk-guards.toml" plan after the file appeared (`jk-guards.toml` is now a planCache input;
`TestJavaPlanCacheGuardRulesFile`); a plugin's worker fork and the java tools it forks read the
account's `user.home`, not the private `HOME` (`PluginFork` and jk's `TaskExec.ToolRun` pass the
parent's; `TestJavaPluginForksTakeThePrivateHome`, `ToolRunTest`); MCP listed `new` and `import`
with no pack serving them (`TestNewAndImportListedOnlyWhenAPackServesThem`); jk's `TestPickTest`
still expected coverage to be refused; `KeyContract` SUITE and ARTIFACT recorded again. Checked and
holding: a plugin table, the lock's tool pins, audit and deny settings and toolchain pins are
planned again after an edit (`TestJavaPlanCachePluginTableAndToolPins`, `TestJavaAuditDeny`,
`TestJavaToolchainVerbs`); remote cache settings and templates are no plan input; `jk clean` leaves
the sources and the lock and nothing of a plugin build, guard or format, the local and remote caches
restore generated sources (`TestJavaPluginCleanRemoteGuardFormat`); guard and format do not judge
generated code (jk's `TextFiles` skips `target/` too); `jk watch test -I` reruns a plugin step on a
grammar edit (`TestJavaWatchGrammarEditWithSelection`); MCP `build` runs guard and deny, a Java
`guards` skill topic (`TestMCPMergedToolsOnJava`). B4's open choice for the `lib-dir-archive` zip:
jk's `DistArchive` deflates, so jkd keeps deflating. Measured in one session: jkd wins the cold build,
no-ops, the ABI edit (9.9 s against 10.3, one run), the test suite's wall, idle memory, guard's wall,
every graph question (0.10–0.31 s against 1.6–2.1) and the first (8.1 s against 35.6), install and
the small rename; it loses `format --check` (9.8 s against 9.0), the wide rename's wall (53.7 s
against 37.0, the old one again leaving the tree uncompilable), guard's second run's CPU (52 against
21 CPU-s), and its test-suite peak rose to 7,018 MiB from wave A's 6,044 (over the 6.0 GiB target, one
run, not profiled). `jk new`: of 11 templates only `java/spring-boot/hello` builds and passes its test
(in 5 min, resolving Boot's BOM); four fail resolving (a version listing asked of Maven Central under
the offline setting), and the Kotlin, Scala and Groovy ones exit 0 with no test run (a false green;
since branch `langs` they compile and pass, below).
Unverified on the merged tree: `jk test -T` and a `[java.nullness]` template with the network
(Central answered HTTP 429).

**Wave C integrated (branch `integ`, worker I4, 2026-11-28; `e2e/BENCH.md`, "After wave C,
integrated").** `graph-disk2`, `solid`, `langs`, `ide` and `rest` merged; the Java of `wip/pack-langs`,
`wip/pack-ide` and `wip/pack-rest` into `wip/pack-host` (SUITE recorded in `KeyContract`; the
branches' Java had been committed without jk's formatter, so a format commit follows the merges).
Conflicts: the format lane (C3's routed repositories with C2's all-language `formatSpec`), the
Gradle import's downloads (C4's `ToolDownloads` over C3's `JkdHttp`), the pack's descriptor and
methods (`creds/lookup`, `ide/model`, `project/export`), the executor's options (offline, the
credentials asker, quarantine and `rerunTests`), and docs; both sides kept everywhere. Where the
branches disagreed: C3's test refused Kotlin and Groovy sources that C2 compiles (C2 wins); C2's
Scala and Kotlin-format tests passed by reaching Maven Central past C3's offline gate (the gate wins:
they need the network now and say so). Gaps closed, each with a test that failed first:
- *Stale Kotlin classes.* A Java declaration edit in a Kotlin member left Kotlin's incremental state
  untouched: the build passed with classes calling a method that was gone (`NoSuchMethodError` in
  the tests). The state starts over as jk's `LangCompile.javaDeclarationsMoved` does
  (`TestJavaGraphAcrossLanguages`).
- *Graph answers over Kotlin, Scala and Groovy.* Their sources have no graph tier, yet an answer
  about a Java method only Kotlin called said complete with 0 uses, and safe delete and rename went
  through. The pack now names those sources (`graph.unextracted`: suffixes, schemes, roots) and the
  graph counts them as unread; the rename and delete are undone by their proof build (since branch `jvmfacts`, Kotlin and Groovy only until a build reports their facts).
- *Scala past the offline gate.* jk's `ScalaCompile.prepare` built its own repositories (489
  requests in the template test); a new public overload takes the pack's routed ones.
- *Inherited compiler versions.* A member of a jkd workspace did not inherit `kotlin`, `groovy` or
  `scala` from the root's `[java]` (`kotlin/spring-boot/webmvc` asked for a default Kotlin).
- *Kotlin processors.* A Kotlin member's annotation processors warn that kapt and KSP are not built
  (since branch `jvmfacts` KSP runs; only a processor path with no KSP provider warns).
- *Seeding.* `javatest.SeedLock` reads the jk store's per-repository trees (Google's `apksig`; every
  self-host bench had skipped).
- *Tests holding:* the plan cache after a member's first Kotlin file and after the IDE model's
  manifest reads (`TestJavaPlanCacheWaveCInputs`; release settings, the quarantine file and logins are
  read per run, not planned); 26 verbs `--offline` behind a recording proxy send nothing
  (`TestJavaOfflineEveryVerb`); every worker pool declares memory, reuse and an idle-out of at most
  ten minutes (`TestJavaPoolsFollowTheRuntimeHostRules`); the skill pages name only the refactorings
  served and describe the quarantine. BSP and the IDE model read pack answers and the plan, not the
  graph; move and pull up read the on-disk graph and are proven by their rebuild (`TestJavaMove`,
  `TestJavaPullUp`).
Not closed, found here: a body edit to a file dropped other files' exact uses of its methods from graph
answers until the next build (881 sites → 43 on jk's tree; closed on branch `fresh`, below); test sources turn exact about 87 s after a `build -S` (46 s after the first question on branch
`graphlean`, the question's members first); jkd peaks at 192–210 MiB at the first question at 5 Hz
on branch `warm-index` over `0f3a517b` (250–256 at 1 ms for 20 ms, the answer's own read of the
mapped base, JK-8M03Y; anon 160–165; 232 against 244 on the tip, where the segments built four at a
time leave anon at 205–218), 196–240 before it, when every new graph's warm-up scanned the mapped base's
edges (139–140 MiB of file pages for 0.17 s at the index's end, and a scan of 0.2 s after every
edit; now the code-file index reads file summaries written with the snapshot, 1–4 ms); 224–271 before branch
`seg-merge` merged a base's segments within the mapped-pages budget; 263–289 with anon 226–243 before branch `linker-live` collected at once after
a freeze, stopped the linker keeping cached fragments' string tables and checked symbols without
allocating) and 271–305 MiB while the tests turn exact (target 200; 306–350 before `linker-live`, 380–410
before branch `graph-mem` held mapped pages to 24 MiB, 593–601 before the parse helper was accepted on JVM
trees, `e2e/BENCH.md`; left: local symbols in the linker's string table, JK-QDA3Y, the reports' allocation
rate, JK-4ZCXW, report refreshes' GOGC, JK-B5FPE, and the first usages answer's read, JK-8M03Y;
since branch `warm-index` no warm-up scans the mapped base (JK-SB5S6: the rebuild's 1 ms file pages
100–119 → 68–70 MiB); since branch `warm-once` a new base is scanned once, not three
times at the index's end, and the idle window's rebuild peaks at 194–208 MiB against 217–261; since
branch `seg-merge` the merge of a base's segments reads them in order and holds 50–62 MiB of file
pages at most, within the 24 MiB budget of its base, against 103–128, and the rebuild window peaks at
182–203 MiB against 228–245);
an edit landing just after a build, before the graph read that build's report, counted as never
compiled and the fresh-facts step skipped it (fixed on `graphlean`, `TestEditBeforeReportReadIsChanged`); `jk format --check` offline fails with a raw worker error when
the formatter is not in the store; Scala's first resolve needs the network once (a version listing);
a simple-layout member's Kotlin files are not counted as unread. The pack is built under a private
home `build-home.sh` makes once (`JK_PACK_BUILD_HOME`, `packs/java/README.md`), with the released jk
that `packs/java/build-jk.sha256` pins (from the cutover until 2026-12-22 the Java-only jk 0.60.0),
no installed jk.

Branch `solid` (worker C3; `e2e/BENCH.md` "Branch `solid`", shared machine, load 6–62): offline is
offline. jkd refuses the `fetch/get` of a request that asked for no network (by its token or
execution id, `internal/pack/offline.go`) and tells every execution the job's setting; the pack binds
each request's own offline session (`PH/Rpc.java`, where it had installed offline on the process
for good) and its `JkdFetch`/`JkdHttp` throw jk's `OfflineException`, so jk's own fallbacks answer.
Every Java template `jk new` lists builds and passes offline with a recording proxy that saw no
request (`TestJavaNewEveryTemplate`, which now fails on any request and any non-pass). Online: jk's
Central failover (`CentralMirror`) in `JkdFetch`, `PackageFile.mirrors` for Central-bound files
(jkd asks the mirror first, the digest vouching), and jkd waits out a short `Retry-After` or cools the
host down; `TestJavaNew` and `TestJavaCoverage` pass with the network while Central refuses; Spring
Boot's first `jk test` is level with the Java-only jk (7–8 s each). jk's `Http` users (OSV, the JDK
feed, Gradle provisioning, the format lane's tools) go through `fetch/get` (`PH/JkdHttp.java`, POST
for OSV). Logins: after jkd's store misses, the pack's `creds/lookup` answers with jk's
`RepoCredentialResolver` (`TestJavaLoginsAsJkReadsThem`: settings.xml `<server>`, `JK_REPO_<ID>_*`,
jk's binding rule); it holds no store of its own and asks jkd for a forge's token (`creds/forge`). The answer names the
files it comes from, there or not, and jkd keeps it while a stat of each says that none changed, for a
minute at most (`internal/pipeline/credsask.go`).
Guard's second run is 1.9 s and 17 CPU-s (was 65; the Java-only jk 21): the
overlay's manifest scan is memoized and green lanes replay as jk's verdicts do. `servedBy: "host"`
runs the planner and the tools pools in one process (measured, not the default). Not done: the
test-suite peak (5.9–6.7 GiB across six runs of identical code: not shown to have risen, not under
6.0), `format --check` (9.6 s against 9.0, GC in the compiler's compact heap; a flag trial did not
help), a keychain record and the forge token not run, Kotlin/Scala/Groovy
templates (C2's). The pack tests' Spring Boot unsupported case needs the network: offline it had
only passed by reaching Maven Central.

Branch `lean3` (worker B4; `e2e/BENCH.md` "Lean 3", shared machine, load 4–28): every graph question
on jk's tree answers in 0.09–0.36 s during and after the background test compile (compiled
`.gitignore` and extractor globs, a linear name glob, `find` by supertype or annotation from the
target's incoming edges), against the Java-only jk's 1.6–2.2 s; the first question is 8.0–10.1 s
(report lines decoded on every core; target 5 s not met: the parse of 4,110 test and other files and
the base build remain). jkd itself reached 640 MiB while 3,181 test files turned exact and 720
MiB after the first index (the linker rebuilt the base in the heap; branch `graph-disk2`, below,
builds bases on disk and persists deltas). A rename in a language whose uses spell the name
(`RefactorRules.usesSpellName`, the Java pack's) builds only the members whose files spell the old
or new name (jk's tree: 24 of 65 for `Hashing.sha256Hex`, 4 for a private method: 6.2 → 1.5 s); the
wide rename is not faster (58.4 s at load 9; its critical path is the largest members' test
compiles, all in scope). A passing MCP verdict says when another session is editing the same files
or files meeting at an anchor (`TestOverlapsAcrossSessions`); CLI builds carry no session and get
no such line. Not done: the ABI edit (10.2 s; its last step is a 1.0 s `lib-dir-archive` zip that
deflates already-compressed jars again), an instance move, extract interface, package rename and type
move, the route, table, column, port, json and bean extractors, a field's or type's anchors before
its uses, and the planner and tools host as one program.

**Phase 3 — Go pack.** Done: `GOCACHEPROG` into the CAS, plans from `go list`, tests from `go test
-json`, the toolchain from `go.mod`, `jk run` (a main package linked for this machine and started by
the client; `-m <dir>` picks one of several), and exact graph facts through one cached
`gograph.Member` per member, run in jkd's process with the build's `GOCACHEPROG` and handed to the
graph service as typed fragments (no JSON on that path). The pack is injected by the daemon (`internal/daemoncmd`)
(`pipeline.Config.InProcess`); the pipeline names no pack, every pack is offered the same caches in
`pack/describe` (its own `<home>/cache/packs/<pack>` and the CAS root), the Go pack builds its
`GOCACHEPROG` line from that, and typed fragments go through an interface any in-process host may
implement. An on-disk pack with a built-in pack's id is refused at start. `jk build` builds this
repository; Java and Go members build in one DAG (`TestMixedWorkspace`, a fixture). Not done: the
gate on jk's own repository. The `GOCACHEPROG` helper is `jk gocacheprog` (`internal/gopack/cacheprog`). The exact pass uses the
go binary of the member's last plan (before one, an install satisfying its `go.mod`), and runs in
the asker's environment (below), so it shares the build's cache when the asker's go settings are the
build's. Since branch `gorows` (JK-GHKWG, 2026-12-01) the go command keeps its own cache by default
(`GOCACHEPROG` into the CAS is `JK_GO_CACHEPROG=1`: it cost helm's cold build 0.3–0.5 s, its test
step 0.9–1.2 s, and the build's peak 400 MiB), `go list` asks only for the fields the pack reads, its
answer holds through a body edit and a suite's scratch files, and a passed test step replays without
go while its key holds, from the second unchanged run (JK-3X7S9, 2026-12-07): any run in which every
package passed is kept, whether go ran its tests or answered them from its own cache
(`test/collect` says `uncacheable` for a failure or a package with no end), under a key holding
more than go's check reads (every variable but `PWD`, every entry of the member's module root by
stat and content, a link by what it leads to; `.git` and jk's `target/` left out; digested when the
step is about to run, another step's output inside it, a web member's bundle, keyed as that output,
JK-WRWM4); a flag go never
caches under (outside its cacheable set, in the step's flags or `GOFLAGS`: `-count`, `-shuffle`,
profiles) keeps it from being replayed (`TestGoTestReplayAgreesWithGo`, `TestNotPassedWhole`,
`TestTestFlagsCacheable`, `TestDigest` in `internal/treekey`). Until then a run was kept only when go's cache had
answered every package, so an unchanged second build went back through go and through every package
whose go check had moved where jk's key had not: 52 s on a Mac (graphsvc's tests read `.git`), minutes on
Windows (`e2e/BENCH.md`, "A second build with nothing changed"). Files outside
the module that a test reads are checked by neither jk nor go (go's `computeTestInputsID`). On the
five scoreboard rows the no-op build is 0.01 s (helm's `go build ./...` 3.7 s), the cold runs within
noise of the go command's (`e2e/BENCH.md`, "Branch `gorows`", with the second-run cells after the
replay was made sound).

**A new daemon as warm as the last** (2026-12-10; `internal/pack/keep.go`, `digestkeep.go`,
`internal/pipeline/bindkeep.go`). Done: the state that made a long-lived jkd faster than a fresh one
is kept under the home, so a daemon started after another (an idle-out, `jk daemon stop`, a crash)
plans and checks as the one before would have. The plan cache is one file per workspace and output
root under `<home>/cache/plan` (its entries with their stamps, and the descriptor each pack's host
process last gave, under a key of that process's identity, what `pack/describe` told it and the
stamps of the pack's files); the digest memo is one file per workspace under `<home>/cache/digests`
and one for the paths outside every workspace; the binder's memo is `<home>/cache/plan/bindings`,
each binding with a digest of the installs of its kind it was chosen among. A file is read whole,
once per daemon, when its workspace first plans (the bindings at the first bind); it starts with a
word naming its kind and ends with the SHA-256 of what comes before, and its header names the daemon (the binary's
path and file stamp, so two development builds of 0.0.0-dev differ; the version, the platform, a
digest of the environment hosts start in) and the workspace: anything else, cut short or damaged is
ignored and written again. An entry read back is trusted as far as one in memory: stamps checked
before every reuse, under the racy window its device had when it was written (a set stamped too
close to a write stays racy and is read again by content), a digest kept only when it was hashed
outside its window; a binding only while its kind's installs are the same and its home exists (an
install added while no daemon ran binds again, which the daemon's own memo does only after an
install through jk). A planning answer that holds the value of a secret of the request's
environment (a name that reads as a credential, one of jk's own, or a secret a `.env` declares; Java's
`planEnv` is `*`) stays in memory only. Writes are behind the builds: 2 s after the last change, and
at the drain, through a temporary file renamed over the old (owner only, not synced: a `kill -9`
loses at most the last changes), streamed a value at a time: built whole in memory, the write of
jk's own tree's 4 MiB of plan cache and digests raised the daemon's peak in the self-host run from
80–82 MiB to 96–105 MiB; streamed, 84–87 MiB (JK-DW8SZ). On `javatrio` a no-op right after `jk daemon stop` takes 24 ms
(median of 10, the daemon's start included) against 526 ms before, which started the Java host to
describe and bind; warm no-op 9 ms either way; 80 KiB kept. On the Go `tiny` fixture 41 ms against
49 ms, and the no-op hashes no file again (7 before; `TestGoNoOpAfterRestartReadsNothingAgain`).
`TestJavaPlanCacheAfterRestart` proves no host starts and a body edit builds; `internal/pack`'s
`TestPlanCacheKeptAcrossDaemons` and `TestDigestMemoKeptAcrossDaemons`, `internal/pipeline`'s
`TestBindingsKeptAcrossDaemons`. Not kept: the Go pack's go list cache, the toolchain service's
host-home memo (discovery answers it from its own disk cache), the probed racy windows; the load on
jk's own Java tree is not measured.

**Cache keys and environments** (review C1, C3, C5–C8, 2026-11-27; `e2e/keys_test.go`). Done: one
stat stamp (`internal/fstamp`: size, modification and change times, device and inode; volume
serial, file index and ChangeTime on Windows, run there) behind every cache of file facts (the
action digest memo, now bounded and kept across daemons; the workspace fingerprint; go list's cache; the exact pass; the
graph walk; the lock memo; toolchain inspection), so a same-size edit with the old mtime put back
is seen (it gave a stale `jk run` before). File inputs are checked again after a run and before the
store; one that moved is not stored under the old key (warning `core:input-changed`). `jk` sends
its environment with every submit: a job's exec actions run in it and its env inputs are keyed on
it, a variable keyed as unset is removed from the process (and named in `worker/execute`'s
`unset`), and a submit without one (HTTP) gets jkd's minimal environment. An MCP call carries the
environment of its client in `Jk-Env` (`jk mcp` sends the agent's, so `build()` is the build `jk
build` from the agent's shell is: dropped, the agent's Go module cache and proxy cost Woodpecker's
first `build()` a recompile and every Go test, JK-7PA8R); a refactoring's check build and test run,
`run`, the graph's passes and the compiles jkd starts for the graph run in it too; it is the
session's, fixed at initialize; a call without one gets the minimal one. jkd is spawned with
that minimal environment (`internal/minenv`: PATH, HOME, temp, locale, session, `JK_*`, the Go
runtime's knobs), and pack hosts and shared workers get the same, never one client's shell. Which
variables are keyed is the pack's to declare: env inputs, plus, for Go, the effective `go env`
(resolved per plan in the job's environment, so `go env -w` settings and cgo's C-compiler default
count; the C compiler keyed by path and stamp; its own variables as env inputs when cgo is on).
Go tests get the caller's environment and stay uncacheable by jk (go's own test cache keys what
they read). Java tests get the caller's environment, keyed on the variables they were found to read (the
Java pack below). Toolchain identity is exact by default (`toolchainSoft` opts out; Go's build and vet
do); a worker action also keys the install its worker runs on. The Java pack marks every
action it does not flag exact as `toolchainSoft` (`Planner.soften`), and keys the files a test
reads outside its classpath (`TestReads`; C2). Not done: the C compiler's own
version beyond its stamp, and `go.work`'s content, are not keyed; macOS and Windows stamps run
there (`internal/fstamp` and the plan cache's tests, branch `ports`).

**Graph environments** (2026-11-27; `internal/graphsvc/env.go`, `e2e/graphenv_test.go`). Done: a
graph question carries its asker's environment as a submit does: `jk code` sends the client's
(`env` on every `graph/*` request), the refresh after a passing build carries that build's, and
`graph/extract` gets as much of it as the descriptor's `graph.env` names (none when it names none:
the node pack's TypeScript host reads nothing of it; the Go
pack names its go settings, the C toolchain's, PATH, the home and config directories and the proxy
variables, not `*`, so a second terminal's TERM or PWD is not a new identity). The workspace keeps the
last environment it was given, in memory only, and every exact pass runs in it; MCP and HTTP
questions send none and take those facts (the user's shell is closer to the user's builds than
jkd's minimal environment, and an agent's question does not flip the facts back and forth with
the user's), and before any asker gave one the pass runs in jkd's minimal environment. The digest
of what a pack was handed is the identity of its exact facts per member, persisted with them
(digests, never values): an asker whose part differs drops them at once and is answered
syntactically until the pass in its environment lands, and a pass that lands after the
environment changed is discarded. One set of facts per workspace, so two askers with different go
settings alternating re-check the member each time. Not done: a build submitted without an
environment (MCP, HTTP) leaves the graph's as it is rather than using jkd's minimal one; the MCP
verdict's stale-anchor refresh does not know its build's environment (the record does not keep
it); a variable a pack asks for that the asker lacks is still inherited from jkd's own
environment by the go command rather than unset; after a restart, a question without an
environment is answered from the facts on disk and a pass it needs runs in jkd's minimal one.

**Phase 4 — graph core in Go.** Done: SCIP-shaped ids and spans, fragments, the linker with
overlays, snapshots, queries with honest completeness, the syntactic tier (Go on `go/parser`;
Java, TypeScript/JavaScript on pure-Go tree-sitter), env and config anchors, Go exact facts, the graph service, `graph/*`,
`jk code`, the MCP graph tools, stale anchors after an edit. Every question now goes through
`Service.Answer`: it never waits for the exact tier beyond a three-second budget (none for a pass
expected to take longer; JK-7Y9NK), and every answer
says which tier answered (`tier`: exact, mixed, syntactic, from the coverage of the files that answer
rests on, so a TypeScript question beside an exact Go member is syntactic), the pending passes and
when to ask again (`passes`, `askAgainMs`, and one line in the note, in `jk code` text, `-O jsonl`,
`graph/*` and the MCP tools). Complete is now withheld for: files the walk skipped that an extractor
would read (over 4 MiB, a failed extract, and a gitignored file a pack's exact answer or fact
report says its compile reads; `coverage.unread`: what the project's ignore files name is no source
and not counted, JK-A2WYT); files the type
checker reported problems in (the Go pack's platform and tag passes now report theirs); every anchor
answer (matched by literal name). `usages` and `impact` follow one level of overrides edges, so a
call through an interface method a target implements is listed as its own group. The core skips no
directory by name but hidden ones and the root's `target/`; packs name theirs (`graph.skipDirs`; the
Go pack: `testdata`, `vendor`). Partial parses are not cached and are read again after 30 s. Through the real binaries on this repository (`e2e/BENCH.md`): the first question on a
never-indexed tree answers in 2.2–4.5 s (runs on a loaded host) from syntactic facts with every use
of `Store.PutBytes`; the cold exact pass lands 19–27 s later (export data compiled for an empty
cache); the same question is then exact and complete in tens of milliseconds. Not done: an instance
move and extract interface (rename, delete, static move and pull up: "Refactoring" below); coverage by module (one Go file with type errors anywhere in the workspace
makes every Go answer not complete); a gitignored package no exact pass loads (the Go pack names
only the unasked files of the packages it compiles); calls through an interface more than one level up for Go (Java's exact
tier records every overridden method, transitively), and any of them in the syntactic tier (the
answer says so); table, column, port, JSON and bean anchors in code (route anchors in Go and
TypeScript/JavaScript code: "Code-side anchors" below);
deleting the `jk-graph` worker (Java side). The
exact pass after an edit to a package most of the repository imports takes about 2 s in jkd (more
than the 0.4–0.7 s measured in-process for narrower edits; not profiled).

**Outline tier** (branch `tk-outline`, JK-Q28EA; `docs/spikes/outline.md`, `e2e/BENCH.md`
"The outline tier"). Done: a tier below syntactic (`graph.Outline`), for the file types every
repository has that are no code. One extractor per format (`internal/graph/extract/outline`, one
file each behind one `format`). Every format is a hand-written scanner. The spike measured each
against its tree-sitter grammar: the scanners run at 29–149 MB/s from bytes to fragment, and hold
the facts only, where the grammars parse at 1–56 MB/s, hold 4–90 MB of trees, and put errors into
valid Makefiles, Dockerfiles, protobuf and TOML. No grammar is linked, so a format costs nothing in
a repository without its files. The formats:
- YAML and JSON, read as Kubernetes manifests (workloads' containers with their images, ports,
  environment names and sources, commands; Services, ConfigMaps, Ingresses), compose files,
  Helm charts, values and templates, OpenAPI documents, GitHub Actions and GitLab CI workflows
  (jobs, steps, each command line), and forge templates; any other file is outlined by its keys
  to depth two;
- container build files (stages, instructions);
- shell (functions, sourced and run scripts);
- Makefiles (variables, targets, recipe lines, includes, variables taken from the environment);
- Markdown (nested sections, local links);
- protobuf (package, messages, enums, services, RPCs, fields);
- Terraform/HCL (blocks by address, attributes);
- CODEOWNERS (rules, sections), TOML (tables, keys) and properties (keys, grouped).

The anchors the formats add are kinds `image` (by repository, tag and digest dropped), `service`
and `job`, with ports, Helm values as `config` and a Terraform variable's `TF_VAR_` name. Code-side
reads of an environment variable by a literal name (`os.Getenv`, `os.LookupEnv`, `os.Setenv`;
`process.env.NAME`) are declared anchors of the syntactic tier, so a manifest's environment name
reaches the code that reads it. The env and config scanners are of the outline tier. The files a
step, script or recipe runs by path are file mentions. The budgets are the first `MaxBytes`
(1 MiB) of a file, 2,000 declarations and 200 at one level; past any of them the rest is a gap
and the file is not read whole. The walk enters `.github` and `.gitlab`, and no other hidden
directory.

Answers say tier `outline` (or `mixed`). An answer about uses counts an outline file as not
searched ("read at the outline tier only, which records no references"). The fragment and
frozen-state formats changed in place: delete `~/.jk/graph`. Not done: code-side uses of a port or
an image (routes: "Code-side anchors" below); GitLab `include:` files and `!reference` tags; YAML anchors and aliases.

**Code-side anchors for TypeScript, JavaScript and Go routes** (branch `tk-ts-anchors`, a slice of
JK-QT4XD; `internal/graph/extract/syntactic`: `tsanchors.go`, `goroutes.go`, `routes.go`). Done, all at
the syntactic tier (syntax only; a receiver's type is never checked, the exact tier keeps them):
- Environment in TypeScript and JavaScript: `process.env.X` and `["X"]`, `import.meta.env.X` (Vite's
  built-ins left out), `Bun.env.X`, `Deno.env.get/set`, assignments (definitions), destructuring and
  an alias of `process.env`, declared; a `configService.get("UPPER_NAME")` an inferred mention.
- Routes served: Go's net/http patterns, gorilla/mux (`.Methods`), chi (`Route` closures), gin, echo
  and fiber (`Group`, `PathPrefix`); Express, Koa's router, Fastify, Hono, Polka, Restify, hapi and
  Elysia method and `route` calls (declared when the router is made in the file, inferred when only
  an import says so), Nest controllers, Next.js `app/**/route.ts` handlers and `pages/api` routes.
- Clients: `fetch`, `$fetch`, ofetch, axios, ky and Angular's HttpClient, as inferred route mentions
  (method and path; templates and `+` with a static start, a computed base or a scheme and host
  dropped, a computed segment a variable, a `const` string read), with an instance's `baseURL` or
  `prefixUrl` from this file. A route anchor links a TypeScript client to a Go server in one
  workspace through `jk code`, `-O jsonl`, MCP `usages`, `find` and `route:*`, and the stale-anchor
  push after an edit (`TestRouteLinksTypeScriptClientToGoServer`, `TestRouteAnchorsAfterAnEdit`).
- A kind's listing (`usages route:*`, `env:SHOP_*`, any anchor kind; `query.AnchorsOfKind`, shared by
  `jk code usages` and MCP `usages`) names each anchor's use sites as file:line with the
  declaration holding them, not only counts: at most 5 an anchor and 40 in all, each cut said with
  its count and the `usages(address=…)` that names the rest; `-O jsonl` carries every site
  (JK-BHHAW, `TestKindListingNamesUseSites`). Before, agents on the bench's poly1-route listed the
  routes, never asked for one, and grepped for the clients.
- Java servers (branch `tk-routes-more`, JK-SARKG; `javaroutes.go`): Spring MVC and WebFlux
  annotations (the type's `@RequestMapping` joined to the method's `@GetMapping` and kin or
  `@RequestMapping(method = …)`), JAX-RS and Jakarta REST (`@Path` and the method annotations; a
  sub-resource locator is no route), Micronaut controllers, and router calls: Helidon SE (with
  `register("/x", rules -> …)`), Javalin (with `ApiBuilder`'s `path`), Vert.x Web and Spring's
  functional routes (`path`, `nest`). Declared when the file imports the framework, inferred when
  only the annotation's name says so; a router call only in a file importing its framework. The
  Java pack's exact tier emits no anchors, so nothing is doubled: the syntactic ones stay beside
  it, defined by the exact tier's method. A file a build report covers is still parsed when it
  names a package whose forms give anchors (`syntactic.Supersedes`; 81 of the 4,360 files of jk's
  own Java tree, most for `java.net.http`): before, the report's facts made jkd skip it, and a
  cold index after a build had no Java routes. Clients link to a Spring controller with no pack
  at all (`TestRouteLinksClientsToJavaServer`) and to a Java member built with the pack
  (`TestRouteLinksClientsToJavaMember`). Not read: Kotlin (no grammar in the syntactic
  tier), a path from another file's constant, JAX-RS sub-resources reached through a locator.
- Go and Java clients (JK-ZZPR1; `goclients.go`, `javaclients.go`), inferred route mentions as
  TypeScript's: net/http's `Get`, `Head`, `Post`, `PostForm` and `NewRequest`, resty's chains through
  `R()` with a client's `SetBaseURL`; `java.net.http` builder chains, RestTemplate, WebClient and
  RestClient (with a `baseUrl` of the file), and the declarative clients: Feign (`@FeignClient`'s
  path, OpenFeign's `@RequestLine`), Spring's HTTP interfaces, Micronaut's `@Client`, MicroProfile's
  `@RegisterRestClient`. A URL from literals, `+`, `fmt.Sprintf`/`String.format` (a verb a
  variable), a constant of the file; a URI template's `{id}` is a variable. A Go client links to
  the Java server in the routes fixture (`TestRouteLinksClientsToJavaServer`). Not read: URLs built
  with `url.URL`, `url.JoinPath`, a lambda or `UriComponentsBuilder`, JAX-RS's client API, OkHttp
  and Apache's clients, a base configured in another file (now read through a client wrapper:
  below).
- Client wrappers (branch `tk-anchors-polyglot`, JK-ZEBDD; `clientwrap.go`, `goclientwrap.go`,
  `tsclientwrap.go`, `graph.Mounts`): a function or method that makes a request of its parameter
  (a URL built from it as above; in Go also `url.JoinPath`, `path.Join` and a local variable given
  one) is a client wrapper, keyed as a mount is (`go:<package>.<Func>#<place>`,
  `ts:<module>#<Class>.<method>#<place>`), with the prefix it puts before the parameter and the
  method it fixes or takes from another parameter (`{ method }`, `...init`). Its file records a
  client mount (`MountFact.Client`); a call passing a path to a wrapper of another file is a
  `RequestFact`, which the mount table makes a route request under the wrapper's prefix, through a
  chain of wrappers, inferred; one no wrapper resolves links nothing. Calls are found through a
  relative import, a namespace import, `this.method`, a field or variable typed or made with the
  class, a parameter property, and an exported axios or ky instance. A request in another file is
  kept only with a literal `/` in the path its caller passes, so a parameter passed on to a
  helper is no request. On the bench's shop fixture every route's TypeScript and Go client links
  to the Go server (`TestRouteAnchorsThroughClientWrappers`); on this repository the syntactic
  route links went from 7 to 86 and on GitNexus from 58 to 109, none lost; typeorm has no
  server and gains nothing. The extraction of typeorm's TypeScript costs 3% more (1.39 s to
  1.44 s); a cold index of typeorm (2.4 s) and of this repository (7.2 s) did not move. Not read:
  an object literal's methods, an untyped client parameter, an interface's methods, a wrapper
  whose parameter goes to the query, a path passed on with no `/` of its own.
- Deeper client links on a real polyglot project (JK-EYAH1, JK-38ZHE; Woodpecker CI: a gin
  server, its Go SDK, a Vue and TypeScript UI), where no route had a client use. Go route groups
  follow lexical scope (`goroutes.go`: a `:=` or a closure's parameter shadows a group until its
  scope ends; `Group("")` is its receiver's prefix). TypeScript: `this.m` of a method the class
  inherits is the extended class's (of the module, or another module's: the chain then goes
  through the mount table), and a default export's wrappers are also keyed `<module>#default…`,
  which its importers name. Go: `fmt.Sprintf` of a path constant of the file (its leading `%s`
  the base), `u, err := url.Parse(x)` and `u.String()`. The Go exact pass gets the member's
  `[go]` tables with `graph/extract` (`ExtractParams.Tables`, `RootTables`) and lists with its
  tags, `-trimpath` and cgo, every platform and tag pass adding to the member's tags. A compile
  error `undefined: X` names a file of the package behind a build constraint that declares `X`,
  and the tags that build it (`gopack/constraints.go`). Page globals (`global:NAME`, a server's
  rendered `window.NAME = …` to the UI's `window.NAME`) are an anchor kind. On Woodpecker: 131
  routes the server declares, 36 at wrong paths before and none after; 0 routes with a client use
  before, 105 after (88 with a web use, 77 with a Go SDK use; spot checks all true); the exact
  pass's problems 46 to 8 (`//go:build tools` and the like, which no build sets); index 1.3 s
  and the Go exact pass ~46 s cold, unchanged. Not read: a method inherited through a class of
  another module that itself inherits it, `EventSource` streams (`_subscribe`).
- Complete answers on Woodpecker CI (JK-VZJFE). A file's exact pass follows its language: a pack
  says which sources it builds (`graph.suffixes`), and a file goes to the nearest member holding
  it with a pack taking its name (`web/web.go`, a Go file in the node member, to the Go member
  around it); a code file no member holding it takes is one no build compiles (`docs/`, its own
  package, no member). The Go exact pass groups custom tags only while the union builds, per
  directory, what each tag set builds alone with no name declared twice, and reads a file that
  redeclares its package's names (a `man.go` with its own `main`) as the program `go run` builds
  of it: named files, the directory's import path and module (`passplan.go`). A package whose
  every file a tag leaves out is no problem. An input inside another action's in-tree output is
  that output (`treeInputs`): the Go build waits for the web build whose `dist/` it embeds (it
  raced it: a missing input in one of three builds after a UI edit). On Woodpecker: Go answers
  Complete (were "Not complete": 2 syntactic, 5 partial files, 8 problems); TypeScript answers
  keep 3 files outside the tsconfig project (`.prettierrc.js`, `eslint.config.js`,
  `components.d.ts`) as their reason, the 14 docs and root scripts named as no build's.
- Environment usages and rename (JK-67K0B): a TypeScript read through a parameter whose default or
  type is the environment (`env = process.env`, `env: NodeJS.ProcessEnv`), a Go test's `Setenv`,
  and the name in a string or Markdown (inferred) are usages of `env:NAME`. `jk code rename
  env:OLD NEW` edits every place that sets or reads it by its literal name in every language and
  file (`.env`, compose, a workflow, Go, TypeScript), refuses a new name already set or read, and
  proves the edits from the graph read again; no build runs. Places matched by name only and other
  whole-word spellings are candidates (`--also`). Other anchor kinds are refused by name
  (`TestEnvAnchorRenameAcrossLanguages`).
- Uses no compiler checks (JK-NZNVR; `internal/graph/extract/templates`, `internal/refactor/byname.go`):
  a template's expressions (`${a.b}`, `*{b}` under `th:object`, Go's `{{.A.B}}`, `{{ a.b }}`) are
  name mentions (context `template <value>`), inferred or ambiguous, never exact; a property names
  its field and `getX`/`isX`, and a rename matches its accessor's property form through the pack's
  companions. Template uses are candidates the trial may take; one read off a value named for the
  member's type is taken with the planned edits. Comments and documents writing the name as a use
  (`Owner.name`, `owner.name`, `Owner#name`, `[Owner.Name]`; a type's name as a word) are candidates
  "in comments", which the trial never takes (`also=comments`); a declaration's own doc comment
  opening with its name is edited (`TestGoRenameTakesTheTemplateItsTestNeeds`,
  `TestJavaRenameFollowsItsTemplateAndListsComments`, `TestPlanTemplateUses`, `TestPlanInComments`).
- A rename in one call (JK-0QA07, `internal/refactor/trial.go`), for a symbol and an anchor alike:
  the proof is the check build and the compiler's references (a symbol) or the graph read again
  (an anchor). When the planned edits fail it, or their tests fail (they run while candidates
  remain, or with `check`), and candidates remain, the rename writes them with every candidate and tries once more; it keeps that (listing
  each site it took by name) when it proves and its tests pass or fail fewer of the same, else the
  planned edits with their test verdict. Only a failed proof restores every file, saying why both
  attempts failed. A rename proven and passing first time costs one proof. A TypeScript string literal type naming a property (an indexed access's key, a type
  argument constrained to `keyof`, as in `Pick<C, "k">`) is a `bound` reference, edited and
  expected by the proof (`TestEnvAnchorRenameTakesTheUsesItsTestsNeed`, `TestNodeTSRename`,
  `TestAttemptTriesTheCandidatesOnce`, `TestTSHostFactsTypeKeys`).
- A prefix applied in another file (JK-K86NF; `graph.Mounts`, `tsmounts.go`, `gomounts.go`,
  `javamounts.go`, envconfig's `contextPaths`): each extractor records the mounts its file makes
  (`MountFact`: a router key, a prefix, the key it is mounted on, unknown for a computed prefix,
  fallback for one that holds only while nothing else mounts the key) and the key each route is
  declared on (`AnchorFact.Scope`). A key is spelled alike by the file that mounts and the file
  that declares: a TypeScript module's path and export (`ts:src/routes/orders#default`), a Go
  package function and the parameter's place or its return (`go:example.com/m/orders.Register#0`),
  a Java module's framework router (`spring:shop`, under `servlet:shop`), Nest's package root.
  Read: Express, Koa and Hono `use`/`route` of a router variable, a relative import (`import`,
  `require`, `import()`, a namespace's member) or `x.routes()`; Fastify `register` with `prefix`
  and the routes a plugin function declares on its first parameter (inferred); Nest
  `setGlobalPrefix`, `@Module({ controllers })`, `RouterModule.register` with children; chi
  `Mount` of a package function's router and `Route` with a function value; a router or group
  (`r.Group("/x")` in place) passed to a package function whose parameter has a router type;
  Spring's servlet context path, servlet path and WebFlux base path, Jersey's application path and
  Micronaut's context path in a module's `application.properties` or `application.yml` (not a
  profile's file or a later document), JAX-RS `@ApplicationPath`. graphsvc keeps the table
  (`internal/graphsvc/mounts.go`): built from each file's record (its mounts and keys) so a daemon
  started on saved state needs no parse, applied to every syntactic fragment the linker takes or
  reads back, and when a file's mounts change the files with routes on the keys that moved are
  put again from their cached fragments; nothing is parsed twice. A route under a computed prefix
  keeps its own path, inferred; under two mounts it is at both. The routes fixture's Spring
  controller is under its module's context path (`TestRouteLinksClientsToJavaServer`,
  `TestRouteLinksClientsToJavaMember`). Not read: a router passed to a method (its receiver's
  type is not known by syntax) or held in a struct field, tsconfig path aliases, re-exports,
  Nest's prefix exclusions and a module imported by another, Helidon's, Javalin's and Vert.x's
  context paths (set in code), a Jersey application path beside an `@ApplicationPath` (both are
  read; Spring Boot takes the property).
- Not read: computed paths, other frameworks' file routes.
  Configuration keys: the config files jk anchors (`application*.yml`, `bootstrap*`, Helm values)
  are no TypeScript project's, and `node-config`'s files are not anchored, so nothing is added.
  SQL in TypeScript strings and tagged templates waits for the code side of the SQL harness
  (`docs/design/sql.md` step 5): no language's code anchors tables yet. Cost: `e2e/BENCH.md`,
  "Code-side anchors".

**Anchors pushed with read** (branch `tk-mcp-read-anchors`, JK-HDVQ9; `internal/graph/query`
`AnchorsOn`, `internal/mcp/tools` `sourceView`). Done: every view of MCP `read` that returns a
file's lines (a file's content, `#line=N,M`, one symbol or several) ends with `Anchors on these
lines:` and one line per anchor named on them, at its first line, with `(defined here)` and the
other places (other files) that name it, the row `usages file:` prints; nothing at all when the
lines name none, which costs one pass over the file's edges. The block comes after the lines it is
about, so a budget cut drops it before any line. `jk code read` and its `-O jsonl` record are that
answer. Not carried: the structure and headline views (declarations, not lines; `jk code outline`
and `usages file:` list a whole file's anchors), `query`, which already lists anchors as nodes
and edges, and the host agent's own Read, Grep and Edit, which jk sees only through a pre-tool hook
(`internal/agents`), so no result of theirs passes through jk. Cost: `e2e/BENCH.md`, "Anchors in
read".

**A file's importers** (branch `tk-usages-file`, JK-VH2KK; `internal/graph/query` `FileUsages`).
Done: `usages file:<path>` (jk code, its `-O jsonl` sites, MCP) first lists the files that import
the file, from the graph's neutral edges: an `import` or `exports` edge to the file (a module
specifier), to a declaration in it, or to the declared module its declarations are in (a
package imported whole, said as such); then the files that use its declarations without one;
then, where the pack that takes the file says what moving it edits (`RefactorFileMoves.Edits`),
the rename that moves it; then its anchors. TypeScript and JavaScript (relative specifiers and
re-exports), Go (the package's importers) and Java (imports of its types, its package's other
files as uses) have the edges; no Python extractor reads imports yet, and the syntactic tier
reads only relative specifiers as file edges.

**Java exact facts** (branch `java-facts`, Java side `wip/pack-graph`; `e2e/BENCH.md`, "Java exact
graph facts"). Done:
- The facts come from the compile the build already runs, not a second pass. jk's javac
  listener (`References`, the old engine's rename index, now public with a `Names` reader hook)
  tells the pack host's `GraphFacts` every name it attributes. Each compile action (main, test,
  fixtures) writes one exact fragment per source to an output with the neutral report format
  `jk:graph` (`protocol.ReportGraph`). jkd takes that file out of the output tree after the run
  and keeps it in a cache record of its own, `pack.ReportKey(compile key, output)` with the task
  `pack.ReportTask` (`internal/pack/detached.go`, branch `lazy-facts`, JK-DCG89): the compile's
  record names no report, so it is the same with facts or without, and a hit, a restore and a
  remote cache's download carry none. An incremental compile gets its last run's report laid at
  the output's path by jkd (`layPrevious`, from the report task's pointer) and keeps from it the
  facts of the sources it skipped; one handed none, or one of another version, is made full
  (`GraphFacts.covers`). The state copy `graph-facts.jsonl` and the report under `target/` are
  gone. A report record is never heavy in the cache's retention (`HeavyPolicy.Light`), and the
  retention pass counts the graph's marked fragments live (`graphsvc.MarkedBlobs`, JK-FC1C5).
- jkd reads the reports itself, with no pack round trip and no JVM: the pipeline lists every
  plan's graph reports (`graphsvc.Workspace.Reports`) and names the record of each one's last
  build (`Workspace.ReportKey`: the key this process last settled the compile under, else the
  compile task's pointer, which moves on a run and on a restore). Each refresh opens the records
  that changed (`Workspace.OpenReport`), streams them, and decodes only lines whose digest
  changed. A refresh may fetch a record from a remote cache only when it answers a question or
  the workspace already has a graph (`Service.Indexed`'s test, as the CI rule's): the background
  index after a build on a workspace with none reads only what this host holds. Each source's
  facts are laid in only while the file holds the content they were read from. The table keeps
  the record each report was read from, so a later daemon keeps the facts, and a report it cannot
  open (a failed compile, an evicted or remote-only record) leaves the facts that still fit.
- *Graph-active workspaces* (branch `lazy-facts`, JK-8W9X2; `internal/graphsvc/active.go`). A
  workspace is graph-active once a graph question (`Graph`, `Answer`: `jk code`, the graph methods
  and MCP tools), a refactoring (`Settled`) or an agent's MCP session's first call
  (`mcp.Options.OnWorkspace` → `Service.Activate`) used it; the mark is the file `active` in its
  saved state, its time the last such event (a status does not activate). Only an active
  workspace is refreshed after a build (`Background`) and gets the stale-anchor lines; any other
  gets no graph work at all, CI or not, and its `jk-results.md` says "Stale anchors not checked"
  and what starts a graph; `jk code status` has an `Active` row. A graph unused for 14 days, or
  whose root is gone, is deleted at the next cache retention pass (`Service.Expire`, run through
  `Pipeline.AddCacheUser`, then `Sweep` for what only it named); over the cache limit, the least
  recently activated graphs go in the graph tier's turn (`Service.EvictLRU`). A root that cannot be stat'ed
  for another reason than its absence keeps an active graph (logged, judged again next pass); a
  state directory is deleted with its marks last, so one a held file interrupted (Windows) is
  finished at the next pass, and one with an exact pass or write running waits for it. Checked
  with a real jkd on Windows 11 (JK-7YMHE): nothing of jkd's keeps a project from being deleted;
  while an exact pass runs its toolchain process (`go list`, working directory the root) holds
  the folder, as a build's would. No setting. The dashboard has no graph view today; any graph
  method it calls activates as a question does.
- *A results file whole at settle* (branch `results-whole`, JK-5R7P2). The stale-anchor section
  is the journal's tail (`journal.SetResultsTail`, installed by the front's `resultsTail`): it is
  in `jk-results.md` as the run settles, before the job-finished event and so before `jk build`
  returns, and nothing appends to the file after. A workspace that is not graph-active gets "Stale
  anchors not checked"; a graph-active one gets "Stale anchors being checked" naming
  `jk-anchors.md` beside it, which the refresh after the build writes whole (staged and renamed,
  `cas.WriteFileAtomicExisting`: never into an output tree a `jk clean` removed, never beside a
  later run's results) beside both copies; `jk results` prints it after the results. The file is
  rendered from the stale record as it is written, and rewritten when a later refresh drops one of
  its places (`anchors.Service.OnChange`): it never names a place an edit after the build took
  away, whether the edit's refresh came before or after the write (JK-73T9V). Applying a
  rename's candidates (`also`) to an anchor refreshes the graph before answering. The MCP
  verdict still waits for the lines (at most 10 s). Settling the build after the refresh was
  measured and refused: on jk's own tree (9,318 files, graph-active, linker in memory) the refresh
  took 75–78 ms after an 18–20 ms no-op build (once 645 ms) and 113–323 ms after a 3.0 s
  exported-function edit; on the `anchors` fixture 0–1 ms. A no-op would have become four times
  slower, and a cold refresh (no linker in memory) relinks the tree on the answer's path.
- A file with current exact facts is not parsed by the code extractors (`syntactic.ReadsCode`).
- Members with reports count as having an exact tier. The view names the files that changed
  since their member's build.
- What the facts hold:
  - Ids are the syntactic tier's with package fields empty for the workspace. A library symbol
    names its artifact (`maven g:a v` from the jar's pom.properties, else `jar <name>`;
    `jdk <module>`).
  - Overloads are told apart by erased parameter types (`Area#of(Shape).`).
  - Constructors at `new`, `this(…)` and `super(…)`.
  - `read`/`write`/`call`/`type`/`import`, and `inherits`/`implements` from supertype clauses.
  - `overrides` to every overridden method, transitively, not Object's.
  - Annotation uses (context `annotation`), Javadoc links (context `doc`), locals, implicit
    members javac makes trees for (default constructor, record accessors).
- Questions:
  - `Type.m(int, String)` picks an overload, and `Type.Type(…)` names constructors.
  - `usages @Annotation` and `find annotated=`.
  - A library symbol is found by its qualified name, with its artifact.
  - An implementation is no longer counted as a use of the method it overrides.
- Measured on jk's tree (one run each, load 5–25):
  - Cold build +6 % wall and +8 % CPU (41.4 against 39.1 s; 306 against 284 s); ABI edit +4 %
    (19.1 against 18.4 s).
  - The first question indexes in the same wall (10.7 against 10.6 s) at a 582–602 against
    643–670 MiB jkd peak and 43 against 63–72 jkd CPU-s.
  - 3,351 of 7,143 code files exact after `build -S`. Test sources are not compiled by `-S`, and
    the bench fixtures belong to no member.

Not done:
- **Memory with a graph in memory** (branch `refactor`, `e2e/BENCH.md` "Branch refactor"). The
  0.9–1.1 GiB during the build after a body edit of `Hashing.java` was a refresh that ran between
  the edit and its compile (the file parsed by tree-sitter, its ids not the exact ones), then the
  213 name-matched test files relinking to the exact ids again, which started a background
  compaction beside the snapshot merge. The service now starts none (`Linker.MergedByOwner`),
  refreshes after builds and snapshot writes at GOGC 25, and drops the old base's pages: 454–479
  MiB. The 200 MiB target is not met, and while 3,400 test files turn exact at once (the
  background test compile below) jkd peaks near 1 GiB. On branch `graphlean` (quiet pair,
  `e2e/BENCH.md`): 251–275 MiB at the first question (anon 174), 271 in the background compile's
  window, 386 (anon 217) during `TestJavaTestsExactCost`'s compile; what stays above 200 is file
  pages one question reads (66–130 MiB of a 169 MiB snapshot), which no drop between questions
  bounds: the query scans themselves would have to let pages go.
- Mentions from syntactic files carry source-order disambiguators, which never pick an exact
  overload: they link ambiguous to every overload. Under `build -S` the first graph question now
  starts a background compile of the tests that no build compiled (tests not run; it yields to
  any job; `internal/front/testcompile.go`), asked for by its first index once the fact reports are
  read and submitted once the question is answered (branch `test-exact`): on jk's tree they are
  exact 44.9–46.5 s after the question, was 47.2–48.2, the first answer level. Files no
  build compiles (guard sources, templates, JavaScript) stay syntactic and are named.
- Kotlin, Groovy and generated sources outside the workspace. Class-file facts (`JvmFacts`)
  are not used: javac's trees give the same calls, supertypes and annotations with spans.
- **Refactoring** (branch `refactor`, `internal/refactor`, `docs/design/refactoring.md`): the MCP
  `rename` and `delete` tools, for Java and Go. Rename takes a method with its override family, a
  field with its accessors (a record's accessor), a type with its constructors and file; it builds
  first (tests compiled, not run), plans from exact facts, refuses with a reason (a file of a built
  member without exact facts for its content, a library override, a clash in the owner or a
  related type or an edited file's imports, a reserved word), writes after an undo record, builds
  again and proves the compiler's references are the planned ones, else restores every file;
  no test runs (the compile is a rename's proof, JK-03WWZ) unless name matches no compiler saw
  remain or `check` asks; those matches are candidates for `also`. A small edit set's answer shows
  the changed lines as they now read.
  Delete refuses with every use, an override, an entry name or a non-inert annotation, else cuts
  the declaration with its comment lines. The language's rules are descriptor data
  (`protocol.RefactorRules`). Tests: `TestJavaRefactor` (9 cases), `TestGoRefactor`, the
  planner's unit cases. On jk's tree a rename of `Hashing.sha256Hex(Path)` (362 edits, 153 files)
  is proven in 55 s, one of `ZincJavaCompiler.compileJava` (43 edits) in 5–6 s. Not built: package
  renames, type moves but Go's and Java's (branches `tk-go-move`, `tk-java-move`: a type and a file
  to another package, `internal/gopack/gomove`, the Java pack's `TypeMoves`), text and prose candidates, the guard run, an instance move, extract
  interface (a static move and pull up since branch `rest`). Beside the Java-only jk's rename on the same tree (wave A integrated): 53.0 s against
  36.6 s for `sha256Hex` (jkd's proven, the old one's left a fixture use behind), 6.2 s against
  37.3 s for a private overload. TypeScript and JavaScript since branch `tk-ts-exact` (JK-QT4XD,
  `TestNodeTSRename`): proven by the host's type-check of the edited tree, or, for a member with
  none, by the facts after it reporting no new problem in an edited file; a use the compiler did not
  bind is a candidate in any file, never an edit.

**The daemon's robustness** (review C9–C15, branch `fix-daemon`; `e2e/BENCH.md`, "A daemon that
survives crashes"). Done, each with a test that failed before:
- *Succession.* A running record carries its daemon's pid and start; a successor follows a live
  predecessor's runs (re-read on every query) and recovers them only once it is gone. Build
  numbers, histories and recovery of a workspace are serialised across daemons by a lock file.
  The election is still released at the start of a drain, and a drain has no deadline.
- *Retention.* At an idle boundary (10 s after the last job, and after start), jkd runs the
  cache's windows: action records by the reference policy (30 days, memos 90 days or 20,000,
  another jk version's 3 days, heavy outputs 12 h and 2 GiB), the gocacheprog index after Go's own 5 days unused, laid-down
  package files after 30 days, the plan cache and digest files (`cache/plan`, `cache/digests`)
  after 30 days unwritten and past 256 MiB each, graphs after 14 days not active, toolchains jk
  installed after 60 days unused. Then one limit over everything rebuildable in the home
  (`docs/design/cache-limit.md`): 2% of the volume within 4–16 GiB; `JK_MAX_CACHE_SIZE_GB`, else
  `[cache] max-size-gb`, over it; heavy outputs, records, go entries, packages, planning files,
  graphs and toolchains go in that order, least recently used first, a blob counted once, the
  store never under a quarter of the target for the others' size, never what the grace, a running
  job or a toolchain a running jkd holds on disk (a shared lock per install) keeps. A pass is due
  daily, once the cache grew by a quarter of the limit since the last (the running estimate), and
  when the volume runs low (under max(2 GiB, min(10 GiB, 5%))), then to half the limit with an hour's
  hysteresis and a `core:disk-low` warning once per episode (kept on disk across daemons). A job
  that arrives makes the pass yield (after three yields one runs through). `jk cache usage` reports each part, the limit and
  its source, the volume and the last pass. Not bounded: `target/.state`, the packs' own caches
  (counted, not evicted), the small-volume clamp of the Java engine's budget.
- *Torn files.* Settled journal records, `jk-lock.toml` and toolchain trees are synced before they
  are believed; blobs are not (2 ms each here) and are checked by size where a reader trusts one
  unhashed (gocacheprog `get`, output reuse), package files are hashed once per daemon run.
  History readers skip a bad line instead of stopping.
- *Children.* On Linux every child has a parent-death SIGKILL; jkd records its process groups
  under `<home>/daemon/children`, and the next jkd kills what a dead one left (the only net on
  macOS, not run there). On Windows jkd is in a kill-on-close job object of its own, which every
  process it starts joins with its descendants, also those not started through `proc` (the go
  command go/packages and the Go pack's listings run, and that command's compiles); a clean stop
  ends what is left in it and waits for it to exit (`proc.StopTracking`), because Windows kills a
  go command without its compiles and refuses to remove a running process's working directory
  (`TestStoppedDaemonLeavesNothingInTheTree`, JK-H4E45). A client's stop (`jk daemon stop`,
  `cache nuke`, `restart`, `self update`) returns once jkd's process has exited (15 s bound), not
  when jkd answered: jkd writes the plan bindings and digests into `<home>/cache` on its way out,
  and a nuke moved the cache while it did, refused on Windows, a new cache left elsewhere
  (`TestCacheNukeWaitsOutTheDaemon`, `TestHousekeepingVerbs`, JK-3E6YD). A directory moved aside
  (the nuke, a toolchain's removal) waits out a holder of a file under it for 5 s on Windows, then
  names it from the Restart Manager (`osfile.MoveAside`). `kill -9` of jkd mid-build left 0 of 55 processes (2 on `main`). The
  client says "jkd exited before it answered … its log is …". jkd closes every descriptor it
  inherited, and `jk` hands it none (a jkd under `flock` held the lock before).
- *Memory.* Besides what follows, the machine's memory is read (branch `plan-cache`, above):
  pressure sheds idle hosts and workers and holds jobs at a machine gate. Containment is installed and reaches hosts, workers and exec actions (score-only on
  this host: the terminal's cgroup has other processes, so children run at `oom_score_adj` 800;
  the cgroup mode is unit-tested only); the lease ledger is shared through
  `<home>/daemon/worker-leases` by the daemons of one home (a container's daemon has its own); jobs pass heap admission against the
  soft memory limit; `daemon/status` says the mode and the jobs waiting.
- *Smaller.* A connection that sends no hello is closed after 10 s; a job keeps at most 8 MiB of
  output events in memory; the log rolls while jkd runs; a plain-http toolchain archive needs its
  own sha256, a signature or an https checksum file; the client trusts an endpoint and token only
  from files this user owns, and on Windows the daemon directory gets an owner-only protected
  DACL. On Windows the UAC boundary holds (branch `win-elevation`): an elevated client spawns jkd
  with the user's unelevated token (Medium integrity, default DACL granting the user), what an
  elevated process writes in the daemon directory and the home a spawn makes are the user's, and a
  jkd started elevated by hand labels its token and HTTP token High no-read-up, serves no unix
  socket, and is refused to unelevated clients (`internal/transport/doc.go`, "Windows elevation").
Not done: `systemd-run --scope` for the spawned jkd (it stays in the terminal's scope), `go list`
and toolchain probes started outside `proc` get no death signal; the reap tests pass on Windows and macOS (branch `ports`). Self-host
walls and memory show no regression (seven alternating runs, `e2e/BENCH.md`), but one branch run of
four found its second build not a no-op (a `server/engine` step ran), not reproduced or explained.

**jkd's own memory** (`e2e/BENCH.md`, "jkd's own memory"). Done: on jk's Java tree jkd peaks at
64–92 MiB over the cold build, a body edit and the 53-member ABI edit (861, 1,121 and 1,117 MiB
before) and settles at 73–92 MiB; with worker A's line-reader fix (a 64 MiB buffer per child
stream) the walls also came down (no-op 0.66 → 0.23 s, body edit 0.95 → 0.53 s). A refresh streams
its files' facts into the linker; the exact pass keeps no dependency trees and runs at GOGC 25.
its files' facts into the linker; the exact pass keeps no dependency trees and runs at GOGC 25
(this repository's peak during it 933–953 → 413–417 MiB, walls unchanged). Not done: indexing this
repository still peaks at ~670 MiB (tree-sitter's parse memory; every lower bound measured slows
the first answer), it settles at ~180 MiB (~115 after the linker drop), and a large tree that is
asked about costs 1.5–1.9 GiB at peak and ~620–720 MiB resident. Over three whole-tree test runs
the settled jobs held every event and every case of their runs (live heap 66 → 83 → 115 MB): a
settled journal recorder now lets its cases go and settled jobs are forgotten past 32 MiB of events
(`daemon.Config.RetainBytes`), so the live heap goes 55 → 78 → 81 MB; resident size still rises
156 → 205 → 247 MiB (not returned after each run's own peak; not measured further).

**A run's test cases** (branch `casemem`, worker S25, 2026-11-30; JK-DJ9N1, `e2e/BENCH.md`
"Branch `casemem`"). Done: jkd held every case of a run three times (the job's replay log, the
journal's accumulator, the test ledger's watch), about 1 KB live and 2.6 KB resident a case, and
guava's 1.7 million took it to 10 GiB. Now a passed or skipped case is a 16-byte entry and a line in
the run's spill (`internal/journal/spill.go`); failed and aborted cases stay whole; tests.jsonl,
the counts and the test history settle from the spill line by line, and every reader of tests.jsonl
and of the history streams; the details transcript holds no passed case; the ledger spills to a
file of its own; the job lets a passed case go once sent and keeps no slot for it; a stream writes
in batches and wakes only when waited for; `failedCasesOnly` (job/submit, job/attach) sends a client
no frame for a passing case, and jk's renderers ask for it (`-O jsonl` does not). Measured:
300,000 cases 784 → 76 MiB, a million 89 MiB, 300,000 JUnit cases through the Java pack 718–741 →
53–54 MiB, the walls level or under main's. Not done: a report read after the run is still decoded
once and encoded three times per case on one goroutine (about 11 µs a case of jkd's CPU). Since
branch `gofix2` (JK-0KWRS) the submitting connection's stream is subscribed before the runner
starts: a runner that got ahead of it by more than the job's output cap let passed cases go with
nobody attached, and the submitter missed them (push CI's "9964 of 10000 cases";
`TestSubmitterBehindTheRunnerLosesNoCase`).

**Leases that learn** (branch `leaseslearn`, worker S10, 2026-11-30; `docs/design/leases.md`,
`e2e/BENCH.md` "Branch `leaseslearn`"). Done: a lease's ceiling (`${memoryBytes}`, the cgroup cap,
`Demand.Ceiling`) apart from its reservation (`Demand.Bytes`): a worker reserves the largest of
the last ten peaks its pool's process held in the workspace (the ledger's own sample, less its
children's leases), scaled by its size and plus 15 % (at least 64 MiB); an action's processes the
peak its worker reported (`childPeakBytes`, scaled by `cost.scale`); remembered in the journal's
`<workspace>/memory.json`, 30 days. A worker or exec action that died the way its pack says
(`outOfMemory`: exit codes, signals, stderr texts) runs again on twice the ceiling, three times at
most and never past the budget, each a `core:memory-retry` info diagnostic, the build green; the ceiling
that worked is where the pool's next workers start (a floor on the whole worker, its slots not
added again). The Java pack declares how its JVMs die (exit 3, `killed`, `OutOfMemoryError`),
reports its test JVMs' peak (read every 0.2 s) and starts a suite on the heap-ladder rung jkd
leased for. Tests: `internal/pack/learn_test.go` (estimator, retry policy, matcher, floor),
`learn_run_test.go` (toy pack: retried once and green, gives up after three, a crash not retried,
the book's ceiling), `TestAReservationBelowItsCeiling`, `TestMemorySamples`,
`TestJavaTestHeapLadder` (the second run starts where the first ended),
`TestJavaCompileRunsAgainWithMoreHeap`. Measurement settings: `JK_MEMORY_LEARN=0`,
`JK_MEMORY_BUDGET`, `JK_LEASE_TRACE`. Branch `ladder` (worker S18; leases.md section 8): a test JVM
starts on the Java-only jk's first heap (2 GiB here) instead of 384 MiB, reserved at the old 512 MiB
prior apart from that ceiling (`cost.childReserveBytes`); a suite in one JVM that runs out re-runs
only what it did not finish green; where a ladder ended is remembered even when the climb fit in
what the suite held (`childCeilingBytes`); the test runner says its own peak as it ends (Linux);
a host or worker with nothing remembered reserves one slot's declared size, not its ceiling, so a
planning-only command is admitted beside a build on an 8 GiB machine. commons-collections' first
test run 47–48 s (the old jk 48, main 73–75), commons-text's 19 s (old 15, main 27; the rest is one
locale test on JDK 25 against the old's 17, measured before branch `testjdk` ran the tests on a
JDK 17, not measured since). Not done: `cost.scale` for Java compiles (a compile
runs on the shared worker, whose figure is its own), no early retirement of a worker thrashing near
its ceiling (`gcFraction`), a raised ceiling never relaxed before 30 days, the runner's own peak on
macOS and Windows (the 0.2 s reads there), commons-text's first-run peak (3.7 GiB against the old's
3.0–3.5). Branch `walls` (worker S21; leases.md section 9): a host that serves pools reserves its
current phase's remembered peak (`internal/pack/hostphase.go`, `Grant.MarkPeak`), jk's taught test
suite 6.9 GiB reserved at most against main's 9.3; a toolchain role request may name the stage it
serves (`ToolchainRequest.stage`, the Java pack's tests' JDK `test`): jkd binds it from what is
installed, downloads it in the background when nothing is, and waits for it only in a job whose
plan runs that stage (planning that job again with it bound); the resolved packages the store
lacks are fetched in the background after every plan (`internal/pipeline/prefetch.go`), one
download per file across fetchers.

Branch `walls2` (worker S24, 2026-11-30; `e2e/BENCH.md` "Branch `walls2`", `docs/scoreboard.md`):
the tests' JDK is a soft request (the nearest installed JDK at or above the tests' level, as jk's
`JdkResolution` level tier; a `jdk` table's version keeps its line exactly, downloaded when
absent), so a first `jk test` from a fresh home with a JDK 25 installed waits for no download; a
suite's test JVMs are jk's `TestWorkers.autoShare` (the cores over the members whose tests the
plan runs, never below a quarter of them: a quarter gave every suite one JVM on 7 cores); one
`langs` JVM runs a build's Kotlin compiles side by side (Groovy and Scala one at a time in it),
as Gradle's one Kotlin daemon, where a JVM per compile at once stayed up idle beside the test
JVMs; a host-served worker holds its host from its lease to its execution's end, and an
execution whose host restarted before it reached the worker runs again on the new host
(`TestHostServedWorkerOfARestartedHost`, JK-KB8V7), and a child lease that fits only without its
own ancestors (the host that drives it) is clamped to the room they leave instead of waiting ten
minutes for the give-up (`TestAChildLeaseIsClampedToTheRoomItsParentLeaves`); Checkstyle reads the `.java` files under its
roots. The scoreboard harness links the machine's JDKs into the Go jk's private home (the
Java-only jk finds them in `~/.jdks` whatever `HOME` says) and records a Go jk build that fails
in a `[java.lint]` step as imported before building without it, as it did for the Java-only jk.

Branch `leasewait` (worker S27, 2026-11-30; `docs/design/leases.md` section 10, JK-TSJ01): S26's
600 s wait for a 7.1 GiB children's lease on assertj's rerun did not reproduce on `main@60236f7a`
(retest 23.6 s at an 8 GiB budget; walls2's child clamp). Fixed here, each a wait that could end
only at a give-up: `worker/lease` beside the execution's own children's lease (`Demand.Holding`;
it was refused after 2 minutes and the heap ladder failed for a wait), a child's ceiling beside a
host whose ceiling is most of the allowed total and a parent resident past the whole budget
(`fitsBesideItsOwn`), and the host asked to exit for its own child. A clamped children's lease
tells the worker the scale it pays for (`ExecuteParams.scale`) and the Java pack runs that many
test JVMs at once, said (`TestJavaTestRunsNarrowerOnAClampedLease`); a peak measured at a run's
scale replaces the linear prediction from smaller runs. Not done: the prediction on the first
larger split (assertj's six JVMs reserved 5.3–6.3 GiB) and the rerun's race on one file under the
working directory (JK-MRAHG, two assertj-core classes; 63–77 failures in every rerun measured).

Branch `board` (worker S30, 2026-12-01; `docs/scoreboard.md` "The table", `e2e/BENCH.md` "Branch
`board`"): the clean scoreboard on main `96a567b8`, all eighteen projects and every system on
The second quiet box, one run each, no cell carried from a branch. The harness now builds the Java-only
jk's strict javadoc lenient after recording the failure (commons-lang's Java-only jk row: 92.7 s,
85478/9/15), stops the Go jk's jkd when its turn ends, and reads a failing test step's error from
its events file. Found: the tests run on a daemon thread (commons-lang's
`testNewThreadNoDaemonFlag`, scoreboard ticket 52, JK-GETMB); a POM's compiler `<excludes>` are
not imported (guava's guard, ticket 53, JK-XZP48). The table's guava (8 failures) and mockito-core
(1) cells are `96a567b8`'s: both fixed on main since (fixes 39 and 40, branches `excludes` and
`member-wins`, measured on the workstation), re-measured on the second quiet box in branch `board2` (below).

Branch `importfacts` (worker S41, 2026-12-01; JK-XZP48, JK-179XN; `docs/scoreboard.md` fixes 41
and 42, `e2e/BENCH.md` "Branch `importfacts`"). `jk import` writes maven-compiler-plugin's
`<includes>`, `<excludes>`, `<testIncludes>` and `<testExcludes>` as `[java.build] include-src` /
`exclude-src` and `[java.test] include-src` / `exclude-src` (the last was imported before and never
honoured by the pack), and the pack's `JavaSources` gives every reader of a source root the same
files: the main and test compiles, the Java a Kotlin or Groovy compile reads and the javadoc; the
graph keeps a left-out file's syntactic facts (a fragment without facts would hide them: the exact
tier wins, so the pack writes none). guava-gwt's
`ForceGuavaCompilationEntryPoint` stays out: guava's guard passes (was the scoreboard's only guard
failure). An excluded `module-info.java` the main compile keeps (gson) stays compiled. Lint as
Maven runs it: a `<suppressionsLocation>` applies though the rule set names no `SuppressionFilter`
(the step adds one to a copy of the rule set; commons-text's 2,643 findings), and the import keeps
each tool's roots (`checkstyle-sources`, `pmd-sources`, `spotbugs-sources`; commons-io's PMD ran
over its tests); both build as imported with their lint, commons-lang still does. Tests that fail on
main: `TestJavaDeclaredSourceGlobs`, `TestJavaImportCompilerExcludes`, `TestJavaImportLintAsMaven`,
with unit tests in the importer, the lint plugin and the pack host. Not done: the IDE model names
no excluded files (its wire format lists roots, not files), Gradle's `sourceSets` `exclude` is not
imported, and the phase an imported lint runs in is the owner's call (scoreboard ticket 54).

Branch `import2` (worker S44, 2026-12-01; JK-JADQ7, JK-REZ06, JK-7Q6WE, JK-FH06R;
`docs/scoreboard.md` fixes 43 to 46, `e2e/BENCH.md` "Branch `import2`"). `jk import` reads a Maven
build as running on one JDK and says which, first in its report: the runtime the project names
(`.sdkmanrc`, `.java-version`, `.tool-versions`), else the oldest LTS at or above every declared
compiler level and enforcer `requireJavaVersion` (a toolchain-compiled module aside) and 17, never
the JDK the pack host runs on nor what is installed, so a re-import reads the same build
(`ImportJdk`; the reactor is walked once on 17 to read its levels, then imported on the JDK they
pick). `<jdk>` activations and `${java.version}` see that JDK, and the profiles it, the OS or a
property activated are listed: assertj's `(,24)` groovy, kotlin and osgi modules are members (13,
build green, counts Maven's on 21 module by module but assertj-core's 2 cases on 17 and osgi's 7
Maven skips), commons-io's Checkstyle is 12.3.1 as on 17. Surefire's `jdkToolchain` is
`[java.test] jdk` (new: the tests' line apart from the `jdk` table, softly), so guava-tests run on
17 while `[java] jdk` 24 stays the compile's; maven-jar-plugin's `<excludes>` are `[java.jar]
exclude` (guava-gwt's jar as Maven's); a Gradle source set's `include`/`exclude` are `include-src`
/ `exclude-src`. Tests that fail on main: `TestJavaImportJdkProfiles`, `TestJavaImportCompilerExcludes`,
`TestJavaImportGradleBuild`, with unit tests in the importer and `TestJdkTest`. Losses: assertj's
graph answer is no longer complete (291 Groovy calls matched by name, scoreboard ticket 56). Not
done: Surefire's `<skipTests>` (ticket 57), the tests' JDK of a build without a toolchain (ticket
58), maven-source-plugin's `<excludes>` (ticket 59), Gradle's own JDK choice for its model query.

Branch `board2` (worker S52, 2026-12-01; `docs/scoreboard.md` "The table", `e2e/BENCH.md` "Branch
`board2`"): the clean scoreboard on main `60b6e0ed`, all eighteen projects and every system on
The second quiet box, traced, one run each (loads 1–8), no harness change. All eighteen build as imported
and pass `jk guard`; 13 test green (guava at Maven's 1,723,780/0/519, mockito-core 2213/0/74,
assertj 20504/0/45 over 13 members, quarkus 2/0/0), four fail as their own tool does, gson's 2
are tickets 29 and 44; none is red where its own tool is green. The table's earlier caveats
(guava's 8, mockito-core's 1, commons-lang's daemon thread, guava's guard, the Commons lint) are
gone from the cells. Worse than `96a567b8`'s run: assertj's test wall 44.8 → 54.3 s (13 members).
Found: compiler-excluded files keep guava's graph answer mixed (scoreboard ticket 60); Quarkus's
build 1.6× Maven's wall and 1.45× its peak (61); imported lint runs three tool JVMs at once, each
under a plugin JVM (62). jkd stayed under 180 MiB over guava's 1.7 million cases.

**The graph's memory** (branch `graph-disk`; `e2e/BENCH.md`, "The graph's memory"; in-process
figures). Done: Go's syntactic tier parses with `go/parser` (650 files: 0.13–0.17 s and a 20 MiB
heap against tree-sitter's 1.5–1.7 s and ~900 MiB), so indexing this repository peaks at 247–258
MiB (682–734 before) and answers first in 1.15–1.23 s (2.85–3.30); a base graph is built from the linker's string
ids; snapshots are mapped read-only on Unix and the mapped copy replaces the heap graph and the
linker's base after every write; an overlaid graph's snapshot is merged into its mapped base as it
is written, never materialised; the linker's strings live in large chunks. A graph with its
linker dropped holds 89 MiB here and 69–70 MiB on jk's Java tree (134–136 and 237–239 before);
the Java tree's first answer takes 11.3–11.4 s (12.6–16.0) at a 913–948 MiB peak (1,421–1,503). The
stale-anchor refresh after a build (`graphsvc.Background`), on a workspace whose linker is not in
memory, relinks from the fragment cache over the snapshot (`Linker.AssumeBase`, no base build) and
drops the linker once the result is on disk. Since branch `lazy-facts` (JK-8W9X2) it runs only for
a graph-active workspace (below, "Graph-active workspaces"); the CI rule of JK-XVXM4 is gone.

**The graph's memory, part two** (branch `graph-lean`; `e2e/BENCH.md`, "The graph's memory, part
two"). Done: a linker's per-file facts are varint-packed blobs in a file it reads back with pread
(`Linker.SpillTo`; 197 MB of records on jk's Java tree before); once its graph is on disk the
service freezes it (`Linker.Freeze`: string table, per-id tables and indices as sorted arrays in a
mapped file, the heap keeping only later changes) and a later linker thaws from those files with
the units whose blobs changed put again, instead of linking every cached fragment (`ThawLinker`,
also after a restart). Snapshots are byte for byte as before. On jk's Java tree, in-process: a held
linker settles at 70 MiB (406), 95–107 after an edit; a background refresh with no linker in memory
takes 0.46–0.66 s at a 118–188 MiB peak (3.4–7.2 s, 591–624 MiB). Through `jk code` on the Java
tree: the first question 12.0 s at a 627 MiB jkd peak (15.1 s, 897), a question after the idle
linker drop 0.49 s at 84 MiB (3.84 s, 732). `Background` refreshes any workspace that has a graph;
`BackgroundFiles` (2,000) then bounded only a first index unasked (gone since branch `lazy-facts`:
no build indexes a workspace). Go's other-platform exact passes
check against export data from `go list -export` (facts byte-identical on this repository's 682
files; `Member.SourceDeps` keeps the old way). Not done then (branch `graph-disk2` below changed
the first two): the refresh after a build on a large tree rewrote the whole snapshot: with a graph, the
self-host test's jkd peaks at 129 / 322 / 345 MiB on the no-op, body edit and ABI edit (target
100; without a graph it stays at 63–87 MiB since no first index runs); indexing jk's Java tree
peaks at ~630 MiB in-process, and the base build, snapshot write and first freeze after the answer
at ~600 MiB (target 400: a soft memory limit during the read, `Config.IndexMemoryLimit`, holds the
read near 430 MiB but slows the first answer 20–75 %, so it is off); a held linker on this
repository settles at ~97 MiB (target 60; with no linker at all the process holds ~70–88); this
repository's exact pass peaks at 326–342 MiB in-process and jkd at 277–330 MiB (target 200; export
data saved ~70 MiB, the host pass's own syntax and types are the rest), and a cold build cache now
compiles the dependencies for five platforms once (bounded to two listings at a time); not
measured on macOS or Windows.

**The graph on disk** (branch `graph-disk2`, worker C1; `e2e/BENCH.md`, "The graph on disk").
Done: the overlay of changed files is a segment graph in the snapshot's layout (a few words per
edge, `graph/overlay.go`); a change persists as a delta file over the base snapshot
(`graph.WriteDeltaFile`/`MapDeltaFile`, synced, checksummed, naming its base; the table is the
commit point), mapped and carried by the linker (`Linker.AdoptDelta`, `AssumeBase` of a base with
its delta, `Freeze` with changes since the base); a delta past an eighth of its base is merged on
disk at nice 19 (`graphsvc` `mergeLater`); a base from nothing and an overlay past an eighth of its
base are built on disk in file-batch segments merged k ways (`Linker.BuildOnDisk`, `graph/union.go`,
byte for byte the heap build: `TestDiskBuildMatchesHeap`), up to four segments built at once, each
through its own fact reader, written and loaded one at a time (branch `tests-exact`), so no whole
graph is built in the heap;
a refresh of 256 files or more has a helper process parse them into the fragment cache
(`graphsvc.Config.ParseCommand`, `jkd graph-parse`, `TestParseHelper`); graphs across workspaces
held to a memory budget (half jkd's memory limit, `[daemon] graph-memory`; each workspace's tally of
resident mapped pages and owned heap, `graph.Footprint`, shown in `jk daemon status`; the least
recently used unloaded first, no count unless `graph-max-loaded` sets one, `0` for none between
requests; heavy refreshes taking turns under it, the asked-about first, branch `tk-graph-budget`,
`TestMakeRoom`, `TestHeavyTurns`, `TestCountModes`), unload after a TTL of 2 minutes unused (a
question, a refresh that changed the graph or a landed pass is a use, `TestTTLResets`), mapped pages released 15 s after the last
question (`QuietDrop`), and while the graph is worked on at most 24 MiB of them resident (`graph.MappedBudget`,
Linux, branch `graph-mem`); a rename's scoped build starts while the graph indexes
(`refactor.exactViewOverlapped`, `graphsvc.Service.Files`). Every query equals the heap-linked
graph's on this repository and jk's Java tree through edits, a restart and a rebuild
(`TestAnswersEqualOnTree`). The word search `jk code query` ranks with (`query.Search`: one
string arena and offsets, 25 MiB on this repository) is built once per base and kept beside its
snapshot (`search-<checksum>.bin`, `graphsvc` `keepSearch`, read at the first question in words);
an overlaid graph's lays its changed files over its base's (`TestSearchOnOverlay`,
`TestSearchKeptBesideSnapshot`, JK-N5N4N); it scores on every core. The answer's three-hop walk is
`graph.Walk`: the indices by place, an overlay's base and segment merged in `Outgoing`'s and
`Incoming`'s orders, each node read once without its doc (`sameWalks` in
`TestOverlayMatchesScratch`). On jk's tree: the first question 9.6 s at a jkd peak of 273 MiB (626
on main), the 3,184-file exact refresh 346 MiB (672), the self-host builds with a graph 110–225
MiB (131–371), cold-on-disk questions 0.10–0.39 s with the first after an unload 0.37 s, the wide
rename 50.0 s (72.7 s on main in the same session; 53.7 against the Java-only jk's 37.0 in wave B).
Not met: jkd under 200 MiB during a first index (273 MiB; 438 without build reports), at rest
while the background test compile runs (157–181 MiB anon), on a body edit with a graph (225), and
after questions until the quiet drop (407 RSS); within 20 MiB of the no-graph baseline only after
the unload; the first question under 5 s; the wide rename under 35 s (its two javac builds are 43
s). macOS and Windows not run.

**The pack and worker contracts** (review K1–K9, branch `contracts`; `protocol/README.md`,
`docs/writing-a-pack.md`). Done, each with a test that failed before:
- *Version.* `pack/4` in both handshakes, required; jkd refuses another version or none. Before
  1.0 jkd and its packs change together, so nothing reads an earlier version (`protocol/README.md`).
- *Where inputs and outputs live (K1).* Path and glob inputs relative to the workspace root
  (`base: workspace`, keyed `//<path>`), glob `exclude`; outputs in the source tree (`base:
  member|workspace`) for packs at intercept, delegate or observe depth, owned by jkd (cleared before
  a run, restored on a hit, checked to resolve inside their base, never walked by a glob), no two
  overlapping across the plan, none under the output root. A kept report (`Report.kept`, an exec's)
  is left in place before the run and settled after it: what the run wrote, or all of it when the
  tool's output says it found it current; the rest removed (JK-QRDJS).
- *Store modes (K4, K5).* `files` (default; links recorded in a list beside the files and made on
  restore), `packed` (one tar blob), `digest` (only the digest; a stale one is a miss and the tool
  updates it in place, never cleared), `marked` (an installer's tree, `node_modules`: kept in
  bundles of files with its links, Windows junctions and empty directories, judged by one marker file in it; a
  current marker keeps the tree as it is, any other hit lays the stored tree down where nothing is,
  copied or cloned and never hard-linked, the marker last; never cleared). Links are keyed (a glob match by target and the file it
  names; inside a tree as lines of its digest) where they were dropped before. On a generated
  `node_modules` of 30,000 files and 9,300 links (`e2e/BENCH.md`, "Big trees") `packed` was not
  better at restoring (1.3 s against 1.4 s), was 43% larger and four times slower to store warm, so
  `files` stays the default.
- *Toolchains (K3).* An action's toolchain and its `tools` (further toolchains, keyed by exact
  identity) are activated in exec environments and sent to workers as `activate`; hosts and
  workers get their own toolchain's activation at launch.
- *Fetcher (K6).* sha512, sha384 and sha1 digests and npm integrity strings, verified on download
  and found by their sha256 afterwards; logins from `<home>/creds` (`internal/creds`: per realm,
  else per host, the Java engine's record format, owner-only, sent only to an origin they were
  stored for, never in a key, log or event).
- *Reports and SDK (K7).* The neutral `jk:jsonl` report format, read by jkd itself, tailed live for
  exec actions and replayed on hits; `packsdk`, a Go SDK for hosts and workers, used by the toy pack
  and the Go pack.
- *Depth and platforms (K8).* Depth `delegate`; depth decides what outputs may do; `${exe}`,
  `${os}`, `${arch}`, `${pathListSep}` in launches and execs; `host.platforms` in `pack.json`.
- *Dead fields (K9).* `refactor/verify`, `ExecuteParams.secrets` and `deadlineMs`, the
  descriptor's `requestSchema` and `projectSchema` removed; `packageSystems`, `softPin`,
  `MemberReadResult.packages` and `ExecuteResult.durationMs`, `peakRssBytes`, `errors` marked
  deprecated (the Java host still sends them; read by nothing); `worker/report` now feeds
  `daemon/status` (`workers.rssBytes`); `WorkerLaunch.concurrency` and `worker/trim` were already
  implemented by the memory work (K2).
- *Proof.* `TestDelegatePack`: a toy pack at delegate depth (`e2e/delegatepack`, on packsdk, a
  process from `pack.json`) installs a tree of files and links at the workspace root from a root
  lock file, through the real `jk` and `jkd`: cold, no-op (all cached, nothing restored), the tree
  and a `dist` deleted (restored, links intact, nothing runs), a digest-only `dist` deleted (only
  its build runs), the root lock and a shared root config edited (the right actions run),
  `jk:jsonl` test results live, replayed and failing with exit 4.
Not done: one pack plans a member (a second ecosystem inside a member is a nested member of its
own: stated in `protocol/README.md`); fetched archives are not unpacked (`.tgz`, `.nupkg`); no
keychain, environment-variable or netrc credentials (`jk repo login` writes the store since branch `lifecycle`); no TypeScript
or C# types generated from the schemas, no `jk pack test` command; a store-digest check of a 30,000
file tree costs ~0.2 s of stats on every no-op;
the Java host has not moved to the new fields (it still sends the deprecated ones, sends no
contract version, and its junit worker ignores `activate`); Windows and macOS not run (the link
tests skip on Windows).

**SQL (roadmap B).** Plan steps 1–3 built for PostgreSQL (branch `sqlstatic`, `docs/user/sql.md`):
- `packs/sql`: the splitter (dollar quotes, nested comments, `BEGIN ATOMIC`, psql lines, COPY data);
- `packs/sql/catalog`: the catalog model;
- `packs/sql/pgwasm`: libpg_query 18.1.0 as WebAssembly on wazero, committed with its pinned and
  reproducible build;
- a DDL interpreter over its tree, following Smaq's statement list;
- the Flyway, golang-migrate, Prisma and plain layouts;
- dialect sniffing, and a token floor whose facts are inferred.

The graph extractor is registered in jkd through `graphsvc.Config.Extractors`, with the parse helper
given the same. Static mode (`sqlpack.Build`) exists, but no tool serves it. The tree-sitter floor,
Liquibase, Alembic, the agent tools, code-side uses, live mode and other dialects are not built.

Static gaps closed (branch `sql-static`, JK-T36K4):
- **Migrations apply in order in the graph.** A file's place in its series is `graph.File.Order`.
  `graph.AnchorHistory` keeps standing definitions apart from those a later migration undid (a
  table's drop ends its columns). A rename, drop, drop-and-recreate, table rename or schema move
  leaves the old name no longer defined. `anchors.Changes` reports the uses outside the history,
  naming the migration and the new name, and no longer lists the earlier migration's definition.
  Flyway, golang-migrate (`.down.sql` not applied), Prisma and numbered plain files are ordered;
  undo files and unnumbered files are in no series. Tests: `TestMigrationHistory` (16 cases),
  `TestRenameRecordAcrossRefreshes`, `TestAnchorHistory`, `TestFileOrderAndGaps`.
- **Statements not followed are kept** (`graph.File.Gaps`). Such a file is final but partial.
  Answers about a table or column name the gaps of their series and count those files, and
  graph status fills `PartialFiles` (`TestUnfollowedStatementsInAnswers`, `TestGapsCapped`,
  `TestGapsAreFinalButPartial`).
- **Keys, indexes and enums are `sql` symbols**, with a foreign key's uses of its target table and
  columns (`TestKeysIndexesEnumsInTheGraph`, e2e `TestSQLSchemaInTheGraph`). Cost on a synthetic
  300-table schema: graph 2,927 → 4,427 nodes and 4,565 → 6,065 edges, snapshot 661 → 971 KB, jkd RSS within noise (anonymous, 10 s after the index 72–74 → 74–75 MB, after the parser idled out 18.3–19.5 → 18.8–18.9 MB); `e2e/BENCH.md` "Branch `sql-static`".
Not done: a renamed table's columns under the new name (the renaming migration is read alone),
history for keys, indexes and enums, and Liquibase.

Design: designed with measurements (`docs/design/sql.md`): the
parser per dialect (PostgreSQL: libpg_query 18.1.0 as WebAssembly on wazero, tree-identical to
native on 18,453 statements; tree-sitter as the floor; SQLite, MySQL, T-SQL, Oracle candidates
measured), the catalog model and its mapping onto the existing `table:`/`column:` anchors, static
and live mode, the agent tools, and the plan in eight steps.

**Phase 5 — Node as a pack.** First slice built (branch `nodefront`, 2026-11-29): `packs/node`, a
pack at delegate depth hosted in jkd (`internal/daemoncmd/packs.go`, as the Go pack): `package.json` marks a
member (zero-config, no `jk.toml` needed), `[node] version`, `.nvmrc`, `.node-version` or
`engines.node` is the request, served from discovery (nvm, fnm, Volta, mise, asdf, nodenv,
Homebrew, PATH) or installed by jkd's toolchain service from the catalog the pack translates from
nodejs.org's index (archives checked against each release's `SHASUMS256.txt`); `npm ci` keyed on
`package.json`, the lock and `.npmrc`, and on the person's npmrc, `npm_config_*`,
`NODE_ENV` and the platform's C library, kept as store marked judged by
`node_modules/.package-lock.json` (a build's own writes under `node_modules` leave it current;
another checkout of a lock jk installed gets the tree back from the cache, its workspace links
included, `TestNodeModulesRestored`; a project with an install script of its own or a workspace
package's `bin` keeps store digest and installs; on a miss, a new jk home or a changed
`package.json` or lock, `npm ci` runs over the `node_modules` there, whichever home installed it:
JK-MHQCT, `TestNodeModulesAfterNewHome`); the build script's
output (static files, or a server) cached and restored; the test script with Vitest's and `node
--test`'s JUnit reports collected; a member's install, build and test never run at once (each holds
a lock named for the member's directory: npm runs every script there, and a script may write
anywhere in it, as SvelteKit's type sync, run by both the build and `svelte-check`, deletes and
rewrites `.svelte-kit/types`: JK-1CFJW); `jk run` starts Next.js standalone (staged with its static files),
SvelteKit adapter-node and (not run here) Nuxt servers. A Java member that depends on a Node member (or names it
in `[java.node] dir`) lays its static output below its classes under `static/`; a front end no member
builds fails the plan. The eight jk-examples Node scenarios build (`e2e/BENCH.md`, "Node front ends
in Java builds"; `TestNodeFrontEnd`). Run on Windows and macOS (JK-NJSY0, 2026-12-05): CI's Windows and macOS e2e jobs
skip `TestNodeFrontEnd` (no Java pack there) and pass `TestNodeModulesAfterNewHome` on the runner's own Node, so no
download; with binaries cross-compiled on Linux, `TestNodeFrontEnd`, `TestNodeModulesAfterNewHome`,
`TestJavaGuardWholeWorkspace` and `TestNodeDownloaded` (an exact pin, so the release is downloaded from nodejs.org
whatever Node the machine has, its digest compared with `SHASUMS256.txt` by the test) pass on Windows 11 x64
(two hosts, the win-x64 zip) and macOS arm64 (the darwin-arm64 tar.xz). Then (branch `tk-ts-build`,
2026-12-10, JK-WJTE3): a Node workspace (`workspaces` in `package.json`, `pnpm-workspace.yaml`) is a jk
workspace with no `jk.toml`, found by a new `contains` condition on a native workspace file (jkd reads
the file before asking the pack); its root installs once and its packages build in dependency order
on the root's tree, each keyed on the packages it uses; npm, pnpm, Yarn 1, Yarn 2+ (Plug'n'Play and
`node_modules`) and Bun install frozen, found on `PATH`, `yarnPath` or by corepack, refused with the
remedy otherwise; `tsc` errors are located and its `outDir` is the output; a `typecheck` script is a
`node:check` step; Jest's JSON results join Vitest's and `node --test`'s JUnit (node's top-level cases
now grouped by file); `jk test -S` is passed to the runner (then, JK-V1BAR: a test file is one
member's, not a nested member's also; Jest's `-t` joins a case's blocks with spaces, as Jest names
it; a failed case of Vitest, Jest or `node --test` carries its selector, `TestResult.selector`:
its file from the workspace root and its name, so a red verdict's rerun names the failed files
and cases, quoted for a shell, where it named the member, a selection that ran nothing; Angular's
builder and Mocha keep the member-wide offer; `TestRedNodeVerdictNamesTheFailedFile`: 0.27-0.40 s
against the member's 3.3-3.5 s); a run after a passing one hands the
changed files to `vitest related` or `jest --findRelatedTests` and says so; a jk.toml workspace mixes
Node and Go members in one plan (`TestNodeWorkspace`, `TestNodeManagers`, `TestNodeTypeScript`,
`TestNodeGoWorkspace`, `TestNodeRefusals`; the managers and TypeScript from `JK_E2E_NODE_SEED`,
`packs/node/test-seed.sh`). Then (branch `tk-node-host`, 2026-12-11, JK-7NRBK): the TypeScript host,
a worker pool `node/ts` of one Node process per workspace (a pool's new `scope: "workspace"`), on
the members' bound Node with the project's own TypeScript, runs a `tsc --noEmit` type-check step
warm between builds (the JS API's builder program: an edit rechecks what it can affect; 7.0's
native `tsc` as a child per check); started on demand, trimmed, idled out, its ceiling 4 GiB or
half a smaller budget with the action's estimate as its first reservation (`cost.reserveBytes`)
and the learned peak after; a heap-limit death retried at twice the ceiling; a worker that dies of
anything else replays its execution once on a fresh one, a warning (`core:worker-replay`, every
pool); `$/cancel` stops a check and keeps the host (`runtime-hosts.md` 5.6 "As built",
`typescript.md` section 8; `TestNodeTSHost*`, `TestTSHost*`, `TestWorkspaceScopedPoolRunsAProcessPerWorkspace`,
`TestWorkerDeathRunsAgainOnceOnAFreshWorker`; `e2e/BENCH.md` "Branch `tk-node-host`"). Then (branch
`tk-ts-exact`, 2026-12-11, JK-QT4XD): the graph's exact tier for TypeScript and JavaScript members, on
that host. A pack may answer its exact tier on a worker pool (`graph.worker`, the worker method
`worker/extract`), leased, cancelled, retried and replayed as an execution is; the host answers it
from the check's own builder program through the project's TypeScript 6.x JS API: declarations,
bound references through import and export aliases, calls, reads and writes, type, inherits,
implements and overrides edges, imports and re-exports, on the syntactic tier's ids so its anchors
stay. JavaScript the compiler does not check has its property accesses `inferred` and a gap;
config-less members stay syntactic, saying so; `node_modules` is skipped
(`typescript.md` section 8 "Exact facts, as built"; `TestTSHostFacts*`, `TestExactPass*`,
`TestNodeTSGraphExact`; the epic's acceptance item 0, a TypeScript and a JavaScript package built,
tested and answered exactly through `jk code`, `-O jsonl` and MCP offline: `TestNodeTSAndJSAcceptance`;
against tsserver on ky and typeorm's 3,294 files, `e2e/BENCH.md` "Branch `tk-ts-exact`": typeorm's
first exact answer 12.1 s, 2.3 s after a body edit's build, a proven rename 3.4-7.7 s, jkd within
the graph budgets at 260-270 MiB peak and 121-131 MiB idle, the host 1.46 GiB). Then (branch
`tk-ts-first-answer`, 2026-12-12, JK-58YSK): a pass after the build reads the check's program
rather than a fresh checker's, keeps fragments as text, answers by digest the fragments jkd holds
(`ExtractParams.Held`, `ExtractResult.Same`), and the host collects once when idle: typeorm's
first exact answer 5.8 s, 0.79 s after a body edit's build, the host 0.63 GiB at rest, on
typeorm's own TypeScript 6.0.3 (`e2e/BENCH.md` "Branch `tk-ts-first-answer`"). On TypeScript 7
every cut but the check's program holds too (`typescript.md` section 8, "TypeScript 7.0's own
API": the native check is its own `tsc` process; an unchanged snapshot keeps the compiler's
program and checker).
CI runs the Node tests on all three OSes (branch `tk-ci-node-seed`, 2026-12-11, JK-B2RS6): every job
that runs them restores the Node seed (`packs/node/test-seed.sh`, which now makes it on Windows too),
cached one per OS and architecture on the script's hash (`.github/actions/node-seed`) and made on a
miss only by Linux's checks job and a `node-seed` job on macOS and Windows; a test that wants Node or
the seed fails under `CI` instead of skipping.
Then (branch `tk-ts70-exact`, 2026-12-12, JK-3XAH3): TypeScript 7 members answer exactly from their
own compiler's API, which 7.0 exports as `typescript/unstable/sync` (7.1 as `typescript/sync`); 0.72.0
left them syntactic. No compiler is fetched: measured on ky and nest, a 7.1 or 6.0 read beside the
project's 7.0 names every default-library declaration under its own version and, for 6.0, reports
185 errors where 7.0 reports 21 (`typescript.md` section 8, "TypeScript 7.0's own API";
`TestTSHostFacts*` on 6.0.3 and 7.0.2, `TestNodeTS7AnswersExact`).
Then (branch `tk-vue-sfc`, 2026-12-14, JK-0A3PZ): Vue single-file components. The syntactic tier
reads a `.vue` file's script blocks in place (`internal/graph/extract/syntactic/sfc.go`); the host
builds a member's program through the project's own Vue tooling (vue-tsc's `@vue/language-core` and
`@volar/typescript`, loaded from the project) and keeps a component's facts where its generated code
maps back to the same name, script and template alike (`tshost/vue.cjs`; `typescript.md` section 8,
"Vue single-file components"). On Woodpecker CI's web UI (107 components): the exact pass's 67
problems, all "Cannot find module './X.vue'", are gone, and 174 files answer exactly where 67 did.
Not done: components on TypeScript 7 (the tooling has no route through the native API), Vue's
template-only names (kebab-case tags, `v-bind` shorthands that do not spell the name).
Container images of every pack's members are built by jkd itself (`internal/image`,
`docs/design/images.md`, JK-T6535).
Not done: `jk dev` Node servers, project references (JK-BEDVM). Before it, the contracts a
delegate-depth pack needs were in place (above). Decided with measurements, awaiting the owner (branch `tsdecide`, 2026-11-29,
`docs/design/typescript.md`, prototypes in `docs/spikes/typescript/`): exact facts from the
TypeScript 7.1 API in bulk (nest, 1,841 files: 8.0–8.2 s, 2.4 GiB peak; the 6.0 JS API 11.9–12.2 s,
2.0 GiB; the same bindings on all 146,864 references), not a language server (tsserver 12–12.5 min for
3,000 positions) nor SCIP (no incremental, 97.0% agreement); install, build and test through the
package manager's scripts as keyed actions; plain JavaScript compiler-inferred plus runtime answers.
Of it, the install, build and test through the package managers is built (above), and the facts
on the project's own compiler: 6.x's JS API, 7's native API.

**Phase 6 — 1.0.** Not started; the pack and worker contracts are versioned (`pack/4`) but not
frozen.

**Kotlin, Scala and Groovy (branch `langs`, worker C2, 2026-11-28; `e2e/BENCH.md` "Branch
`langs`").** Done, each through the real jk and jkd on fixtures (`e2e/langs_test.go`): a member with
sources of a language the pack does not compile fails the job (an error, `TestJavaOtherLanguagesNeverFalseGreen`
failed before: the three exited 0 with no test run). Kotlin and Groovy compile with jk's own
`KotlinCompiler` and `GroovyCompiler` plugins, in process on a new `langs` worker pool (one compile
per JVM, a JVM per compile at once, leased, idled out by jkd; each compiler closure, resolved at plan
time through the member's repositories by jk's `KotlinBtaResolver` and `GroovyToolResolver`, in a
child-first class loader), as a `java:compile-kotlin` or `-groovy` action ahead of javac whose
classes javac reads and lays into the member's classes; Scala as jk's joint Zinc compile
(`ZincJavaCompiler.compileResidentMixed`, new) in place of the javac compile, on the same pool. Kotlin
is incremental in the action's state (jk's BTA IC with classpath snapshots: a body edit compiles one
file of three, `TestJavaKotlinMixed`), runs its compiler plugins (Spring's all-open, `[[kotlin-plugins]]`),
reads the Java roots' declarations, and its test compile is the main compile's friend; Groovy's joint
sweep runs the member's processors (Lombok). Java and the language call each other both ways in each
fixture; located errors, failing tests (exit 4), `jk run` of `MainKt`. `jk format` formats Kotlin
with ktfmt beside Java (`FormatPlans.formatSpec`, new; `TestJavaFormatKotlin`). Micronaut is carried
by the plugin bridge (BOM, `-parameters`; untested end to end). Six language templates passed in a
private home, including `kotlin/spring-boot/hello`, but the two Scala ones only by reaching Maven Central
past the offline gate (jk's `ScalaCompile.prepare` built its own repositories; fixed in the wave C
integration, after which they need the network once, below). Old classes made public: `KotlincSpec`,
`GroovycSpec`. Against the Java-only jk on a 150-file member per language (two rounds, load 2–51):
jkd wins Kotlin's cold build, interface edit, peak and resident memory, and Scala's and Groovy's
edits in the quieter round; it loses Scala's resident memory a minute after (663–669 against
170–201 MiB), Kotlin's body edit by 0.1 s in one round, and the first `jk format --check` on jk's
tree by 3.8–4.9 s (its two Kotlin files now go through ktfmt, as under the Java-only jk; the fetch of
ktfmt into the test's private store is not separated from its run); Scala's and Groovy's cold walls and
Groovy's edits are not settled between the rounds. Not done: kapt (KSP since branch `jvmfacts`,
below), Dokka, scaladoc, groovydoc, exact graph facts for Scala, Kotlin and Groovy in one member (refused), Spock and Kotest (untested), scalafmt (untested), Quarkus,
Helidon, JavaFX, Grails, Micronaut's AOT step, third-party `[plugins]` and
plugin-declared verbs (still refused or warned by `Unsupported`).

**Kotlin and Groovy facts, KSP, the langs worker (branch `jvmfacts`, worker D1, 2026-11-28;
`e2e/BENCH.md` "Branch `jvmfacts`").** Kotlin and Groovy have exact graph facts: the member's javac
compile reads the classes their compile wrote (ASM; `PH/LangFacts.java`, as the old graph's
`JvmFacts` read class files) and reports one fragment per source beside Java's, with `GraphFacts`'
ids, so uses bind Java↔Kotlin↔Groovy both ways: calls, field and property reads and writes (a
Kotlin property's accessors are declared at its name, so a rename takes them along), types,
imports, supertypes, overrides (bridges included), annotations; a span is the name's token on the
instruction's line, and an instruction no token spells (a null check, a string template) gives no
fact. Groovy's dynamic calls are graded inferred on a known receiver (ambiguous over overloads),
else a name mention, and answers resting on one are not complete. jkd tracks a source of a pack's
`unextracted` suffix by its digest (`internal/graphsvc/compiledonly.go`) and counts it unread only
while no report holds facts for its content; Scala stays unread. Proven by `TestJavaGraphKotlinExact`
and `TestJavaGraphGroovyExact` (usages complete, renames across the boundary kept by their rebuild,
a safe delete refused). Not read: inline-function calls, operator conventions, delegated
properties, Groovy's dynamic property access, locals; an edited Kotlin or Groovy file is unread
until it is compiled again (no syntactic tier), which since wave D's integration the fresh-facts
step does for a question that touches it, as for a Java file (`TestJavaFreshFactsKotlin`). KSP runs ahead of a Kotlin compile with processors (a `java:ksp`
action, jk's round through `PlannerKsp.command`, new); kapt is not built (jk had none) and the round
says so. Closures planned while the pack is offline resolve under an offline session (they had
asked for listings the gate refused): all 13 templates pass offline from a seeded store. The langs
worker releases its Scala compilers 25 s after its trim and asks to be retired
(`WorkerReport.Retire`, new in the worker contract): Scala's tree a minute after 679 → 368 MiB,
still over the Java-only jk's 178. `jk format` without its tools offline says so; its findings on
jk's tree match the Java-only jk's. The background test compile runs two actions at once (was one):
test sources exact 55 s after the first question on jk's tree, was 81 s (load 4–7). Not met: 45 s,
10 s for the question's members (not ordered by the question), and the tree's peak (+367 MiB over a
cold build, +241 with one action: jkd holds the graph beside it).

**Next**

1. Java: the agent bench's tier 2 for both systems (tiers 0 and 1 ran with a model on 2026-11-29,
   `e2e/BENCH.md` "Agent bench, tier 1"; the Go jk's Java losses there come from commons-lang's test
   compile, the JMH annotation processor, fixed on branch `commonslang` with the test driver's heap,
   and petclinic's Spring Boot table); `jk run` for Java is done; jkd's peak during a wide rebuild is
   60–80 MiB without a graph in memory, 454–479 MiB with one, and near 1 GiB while thousands of
   files turn exact at once ("Refactoring" below); a graph question on a `build -S` tree starts a
   test compile that takes the tree to 1.9–2.3 GiB (after wave C; 3.2 GiB after wave A), and jkd
   holds 143–530 MiB with a graph against a 200 MiB target.
2. Run the phase 0 gate (schemas against a Java engine self-host build) or retire it formally now
   that the Java side speaks the pack contract instead.
3. Profile the ~2 s exact pass after a widely imported package changes; pass the member's pinned
   toolchain to the exact pass.
4. An instance move and extract interface on the refactoring engine (rename, delete, a static move
   and pull up exist); the
   wide rename's first build (about 30 s compiling every member's tests) is where jkd loses to the
   Java-only jk's rename.
5. Measure the phase 1 latency bars on macOS and Windows hosts (the suites run there since branch
   `ports`; `scripts/remote-check.sh <host>` repeats it).
6. The JVM languages' gaps (branches `langs` and `jvmfacts` above): Scala's facts; a Kotlin and
   Groovy syntactic tier for the edited, unbuilt file; inline calls; the frameworks the bridge still refuses (Quarkus'
   augmentation, Helidon's binding on JDK 27, JavaFX's module path for tests and `jk run`); the
   `langs` worker's collector and heap measured on a larger member.
7. The Java host (`server/pack-host`): the junit worker
   applies `worker/execute`'s `activate` (PATH, `JAVA_HOME`) to the test JVM before `env`; count
   in-flight executions atomically (review K2). Test results are `jk:jsonl` since branch
   `commonslang` (`test/collect` reads compile diagnostics only).

**The daemon as a user service** (branch `release`; `docs/design/daemon-service.md`). Done: `jk
daemon install-service` / `uninstall-service` write and load a systemd `--user` unit, a launchd
LaunchAgent or a Task Scheduler logon task (`internal/service`: unit text and manager commands are
pure functions, table-tested for all three on any host, run through an injectable runner) that runs
the jkd a spawn would, in the foreground with no idle timeout, named for the home's hash, restarted
only after a crash. Once installed a client that finds no daemon starts the unit rather than
spawning (`transport.DialOptions.Start`; a silent unit gets 2 s, then a spawn, safe by the
election), `jk daemon stop` settles the unit after the drain, `restart` goes through the manager,
`status` shows the unit's state. Tests: unit tests, `e2e/service_test.go` under the
`JK_SERVICE_DRY_RUN` hook, and one real `systemctl --user` run here (kill -9 restarted in 2 s,
stop stayed stopped, restart handed a spawned daemon to the unit, uninstall left nothing). Run for
real on macOS and Windows 11 (branch `ports2`): launchd installs, restarts a `kill -9`ed jkd in
2 s, stays stopped after `jk daemon stop`, uninstalls clean; Task Scheduler installs (the task's
user now from the process token: an ssh session's `USERDOMAIN` is `WORKGROUP`), runs and
uninstalls, but **does not restart a killed jkd** (`RestartOnFailure` covers only a failed start).
Not done: a restart on Windows; no `Type=notify` readiness, so a start is "up" when the socket
answers.

**Release engineering** (branch `release`, worker D3, 2026-11-28; `docs/design/release.md`).
Done, each run here:
- **Licence files.** `LICENSE` (Apache-2.0), `NOTICE`, `SECURITY.md`, `CONTRIBUTING.md` and
  `.gitattributes`.
- **Third-party notices, generated** (`internal/release/notices`, `licenses`):
  - The root `THIRD_PARTY_NOTICES.md` covers every module the shipped commands link on all six
    platforms, the Go distribution, and every npm package in the dashboard. CI fails while it is stale.
  - The Java pack's notices cover its 123 distinct third-party jars (`packs/java/cmd/jk-pack-notices`, run by
    `assemble.sh`). 46 artifacts state no licence a tool can read; they are named in
    `packs/java/licenses.toml`, each checked against its POM on Maven Central.
  - An unknown licence fails both generators.
- **`jk-dist`** (`internal/release/dist`) builds the release from one host: static
  `CGO_ENABLED=0 -trimpath` binaries for linux, darwin and windows on amd64 and arm64, and
  deterministic archives with each pack's `dist.toml` files.
  - `scripts/release/build.sh` builds the release twice, from two paths, and compares the bytes.
    All six platforms took 1 min 53 s at load 34 and gave the same `SHA256SUMS`, after
    `cmd/jk/wrapper/jk.bat` was made `-text`.
  - It also signs (the ed25519 `SHA256SUMS.sig`/`LATEST`, mandatory), verifies a site, writes the
    Homebrew formula and Scoop manifest, and stamps the release keys into the binaries
    (`release.BuiltinKeys`). It refuses a build whose installers name other keys.
- **Signing evidence.** Sigstore keyless bundles and SLSA provenance (GitHub attestations) come from
  the release workflow. A daily workflow re-verifies every published release.
- **Installers.** `install.ps1` now runs under PowerShell 7 on any OS and is tested
  (`TestReleasePipeline`: this platform's `.tar.gz` and the Windows `.zip`, refusals of an
  untrusted key, no key, and a tampered archive).
- **How packs ship and are found.** The Java pack ships inside each archive (about 125 MiB each).
  jkd finds the packs beside its own `bin/` (`TestReleaseShipsJavaPack`: installed, then `jk test`
  with no `JK_PACKS`). Homebrew and Scoop install a script that runs the jk in `~/.jk`.
- **CI** (`.github/workflows`, actions pinned by commit, `actionlint` clean):
  - checks and e2e on three OSes;
  - Java pack, slow, network and self-host jobs;
  - the performance gate: `e2e/perfgate` over the suite's `metric` lines, against
    `e2e/perf-budgets.toml`, each limit with its dated reason; where a job measured the Java-only
    jk's arm, it is printed beside ours and the `against` ratio judges.
- **The dashboard offline.** Its build holds all it needs, and the CSP names no other origin; the
  browser tests (`web/e2e`) fail on a request to one.
- **The e2e suite runs its tests in parallel**, in two bounded pools: a general one, and a JVM one
  of 3. `go test`'s own `-parallel` is lifted so queued JVM tests do not hold back the rest.
  `TestRepository`, `TestCodeGraphOnRepository` and `TestReleaseShipsJavaPack` moved behind
  `-tags slow`.
  - The default `go test ./e2e` passes in 345 s at a mean load of 48 (24 cores, shared). Before:
    10.5 min, past Go's 10-minute default timeout.

Not done:
- **Nothing ran on GitHub, macOS or Windows.**
- **Not reproduced: the jars themselves.** The release reproduces the binaries and the archives.
- **No notarization** (decided: not now). Authenticode is wired (below).
- **Owner steps remain.** The key, the secrets, the site upload and the tag are the runbook's
  (release.md, "Releasing 0.70.0"); no tap or bucket repositories.

**The Java pack's own JUnit suite runs green (branch `packsuite`, JK-KEBS9, 2026-11-30).** Every
module of `packs/java/jvm`, built and tested by the pinned Java jk 0.60.0 in a private build home:
136 of 17,515 tests failed on main (`a003a90b`); none fail now (results below). Three causes. Tests
that read files of jk-java's root (its `docs/user` manual, `jk.toml.schema.json`, installers,
`hosting/`, `templates/`, `.nvmrc`, the starter guard packs' old place): retargeted where the
subject is still here (the starter packs to `packs/java/guards`, the template trees to the ones the
engine jar ships, `.nvmrc` to `clients/web/jk.toml`'s `node`, `SelfHostingTomlTest` to this
workspace's 44 modules, `docs-say-what-is` to a page the rule covers) and deleted where it is
jk-java's or the Go product's (`JkTomlSchemaTest`, `InstallerCopyTest`, `InstallerEngineStopTest`,
`WebappTemplateShapeTest`, `FrameworkTemplateEnvScopeTest`, and the methods that held the manual's
tables, the template mirror, the `cli`/`plugin` templates and the update table against files not
here). A private home: the test JVM keeps the account's `user.home` while `HOME` names the private
one, under which jk roots `@TempDir`; `NewProjectOps.assertAllowedParent` now also accepts the
engine process's own `HOME` (`USERPROFILE`), and `HermeticReads` the short temp root under it.
And the longer temp paths put an engine socket behind the short `/tmp/jk-<user>` link, which the
socket stand-ins of `EngineElectionTest`, `EngineSpawnSilentPeerTest` and `EngineWireEnsureOnceTest`
now make as an engine does. `scripts/ci/java-pack-tests.sh` runs the suite as a gate stage (every
failure listed, non-zero on any): 17,494 tests in 44 modules pass (rebased onto main's `afd33403`); with every compile redone
(`-r`, the store warm) 124 s wall and an engine-scope memory peak of 9,026 MiB, tests alone
(`--rerun`) 81 s and 7,381 MiB, results cached 50 s and 6,742 MiB (one run each, load 10–36). In the daily CI and the merge gate since branch `ciguard` (the owner's
choice). Left: the official catalogue's templates other than `app`/`library` have no source in
this repository, so their per-template checks are gone with them.

**Release 0.70.0 prepared (branch `release070`, worker P2, 2026-11-29).** Version 0.70.0 wired: the
binaries take it from the tag, the Java pack's descriptor says it (`PackHostMain.VERSION`) and a
release build refuses a shipped pack that describes another version (`dist.CheckPackVersion`);
`CHANGELOG.md` has its notes, which the GitHub release uses, and a build without them is refused.
`release.yml`: the release key leaves the unprotected build job for the approved publish job;
Authenticode as jk-java did it (Azure Artifact Signing over OIDC in `artifact-signing`), with
`jk-dist windows-exes` and `swap-signed` proving each signed file is the build plus a signature,
skipped loudly without its secrets; a draft GitHub release until `upload-site.sh` has put the
version on `gs://jumpkick/releases` and `hosting.sh` the installers on Firebase. Both installers
now refuse a replayed `LATEST`. `scripts/release/dry-run.sh` (now `rehearse.sh`) ran the whole flow here with a
throwaway key: 0.69.9 to 0.70.0, rollback, the refusals (`docs/design/release.md`, Status). Not run:
the workflows on GitHub, cosign, a real Authenticode signature.

**Windows and macOS follow-ups (branch `platp1`, worker platp1, 2026-12-01; JK-JM8HX, JK-SXAGQ,
JK-7K5F2).** The pipeline opens a workspace by its real path: a build through a link and a question
by the real path shared nothing before (two entries, two pack hosts, two graphs), which failed
`TestJavaRefactor` on macOS (`TestJavaRefactorThroughALink`, `TestWorkspaceThroughALinkIsTheSameWorkspace`
fail on Linux without it). `osfile.OpenToOthers` is the Windows ACL counterpart of the POSIX mode
checks: trust lists and their directory (write), logins (read), the client's daemon-directory check
(any), doctor; the state directory and the daemon directory are made owner-only through one shared
implementation (build-tagged tests ran on the Windows host). A toolchain install drops the binder's
memos of its kind (the Mac's commons-text stayed on JDK 25 after jk installed 17). Not done: the
import's JDK-profile fold against the tests' soft JDK (commons-text on a host with only JDK 25), and
a Windows ACL check in the Java pack host's own read of the plugin list (Java cannot look up a SID).

**One spelling of a path in every record (branch `tk-mac-golden`, 2026-12-12).** A directory jk
keeps (a workspace, its outputs, the home, a job's directory) is named in every record by its real
path. Since `platp1` the workspace was, while the home kept JK_HOME's spelling and a job's
directory its client's: under macOS's `/var` link one `job-finished` carried `resultsPath` real and
`detailsPath` not. `transport.Paths` now names the home by its real path for every client and jkd,
a job takes its directory by its real path, and the client compares jkd's paths with its working
directory (the shell's `$PWD` spelling) by real paths (`relUnder`): `jk agents` in a linked
directory no longer named it back, and `jk verify` no longer rebuilt at a path made of `../` steps.
Not jk's own and kept as found: a toolchain's home (Homebrew's `opt` link outlives an upgrade), a
variable's value. The e2e harness gives jk `PWD` as a shell does (it had none, which hid the split);
`TestPathsThroughALink` makes its own links, so Linux holds it. Mac, default TMPDIR, Java seeded:
`./e2e` 268 passed, 3 failed, 58 skipped, then the one of this kind (`TestJavaIde`) fixed; not of
this kind, failing on `origin/main` too: `TestGoldenJavaNewAndPacks` (a JDK download the golden
lacks) and `TestJavaNewEveryTemplate` (`cp --reflink`, which BSD `cp` refuses).

**macOS end-to-end (branch `mace2e`, worker mace2e, 2026-12-02; JK-EW7EM).** The full e2e suite on
the Mac test host (private homes, network, a Temurin 25 named only by `JAVA_HOME`) failed 6 tests;
three product causes, each with a unit test that runs on Linux, and three test assumptions. The toolchains calls (`jk toolchain
list`, `home`, `install`, `pin`, the hook's activation) discovered with jkd's minimal environment
only: jk now sends its environment and discovery reads the kinds' home variables from it, as a
job's (`TestToolchainVerbsReadTheCallersHomeVariables`). A job without hints (the graph's fresh
compile, MCP, HTTP) that found no install downloaded a JDK into the store, unlogged, 300 MB and 5 s
per fresh compile: it now takes what a hinted job bound first, as a pack host does, and a download
is logged (`TestBinderTakesAHintedBindingWithoutHints`). `jk ide` holds its hosts from before the
plan to the model call (`Host.Hold`, `TestHeldHostDoesNotIdleOut`): the binding's download had
outlasted the 1.5 s idle bound and a fresh host was asked for a model of members it never read.
Test assumptions: `TestJavaIde`'s preview path (the real path), `TestShellHook`'s JDK (the hook's
shell has no `JAVA_HOME`; now linked into the private `~/.jdks`), the heap tests' zeroed arrays
(macOS compresses them: 78 MiB remembered for 500 MiB). Mac after: e2e 163 passed, 0 failed, 43
skipped (`e2e/BENCH.md`, "Branch `mace2e`").

**Idle pack hosts bounded across workspaces (branch `idle-hosts`, JK-4FR0Y, 2026-12-04).** An
out-of-process host serves one workspace (its root is in `pack/describe`), and was retired only by
its own idle-out (`idleMs`, 10 minutes for `jk-java`), memory pressure, or a lease waiter; a new
host's lease overbooks on free memory before any idle host is asked to yield, so a daemon building
many workspaces in turn kept one JVM per workspace (the examples run: 51 idle hosts, 7.4 GiB).
Now the daemon keeps at most two idle hosts of a pack across its workspaces (`pack.HostSet`,
`JK_PACK_IDLE_HOSTS`, 0 for no bound): past that the least recently used idle one is shut down;
busy hosts never count. `jk daemon status` lists every running host with its workspace and resident
set (it showed one per pack), and says what holds leased memory past the budget (overbooked leases,
resident sets above leases, other daemons). Tests: `TestIdleHostsPastTheBoundRetireLeastRecentlyUsed`,
`TestNoIdleHostBoundKeepsEveryHost`, `TestOverBudgetSaysWhy`, `TestStatus`, the overbook snapshot,
`TestJavaIdleHostsBoundedAcrossWorkspaces` (e2e). Eight one-class workspaces built in turn: hosts
after the last 8 (1,532 MiB) before, 2–3 (≤ 490 MiB, 253 MiB settled) after; the Java-only jk
0.60.0 on the same eight: 2–4 JVMs, 1,131 MiB at most, 382 MiB idle. The cost: a workspace whose
host was retired starts it again (a no-op build 554 ms against 19 ms warm). One host shared by
every workspace is the larger design (filed; built in branch `planning-host`, below).

**One pack host per identity for the whole daemon (branch `planning-host`, JK-FWEA7, 2026-12-08).**
A pack host process is the daemon's, one per pack, pack directory, toolchain home and launch
(`pack.HostSet`, `pack.hostIdentity`); each workspace's manager holds a handle (`pack.Host`) that
reaches the process of the identity it resolves to (the toolchain home with the job's hints; a
call without a job's environment keeps the home of the process the handle reached last, so an
idle-out does not move the plan cache's identity), and
every request about a workspace names its root (`pack/3`: `root` on member/read,
workspace/members, deps/resolve, plan/actions, test/collect, graph/extract, creds/lookup, the deps
family, ide/model, project/export, and on a fetch/get a host sends for such a request, answered
with that workspace's logins). The Java host keeps each workspace's state under its root
(`Workspaces`) and its settle drops all but the four most recently used workspaces' state. What jkd
learns of a host's or worker's memory is the daemon's (`<journal>/memory.json`; the per-workspace
`alsoRemember` workaround is gone). A plan whose host went away mid-way is made again once on a
fresh host; a second death is the job's error. In-process hosts stay per workspace. jk-examples'
root, three builds from a seeded store: one host start where there were 140–143 (at most 1 host
alive, 29–34 before), first build 42.7–51.5 s against 51.6–54.5 s, peak 4.6–6.2 GiB against
5.8–6.3, the second build 0.19–0.26 s and 1.4 GiB against 1.5–1.6 s and 2.0–2.1 GiB; at rest the one
host that compiled everything stays warm, 444–461 MiB against two planning hosts of 192–205 MiB (a
loss, `e2e/BENCH.md` "Branch `planning-host`"). Tests: `TestWorkspacesOfOneIdentityShareOneHostProcess`,
`TestHostIdentity`, `TestHostCrashMidPlanIsPlannedAgainOnAFreshHost`,
`TestHostCrashTwiceMidPlanIsThePlansError`, `TestAHostsMemoryIsTheDaemonsWhicheverWorkspaceLaunchesIt`,
`TestProcessMemorySamples`, the Java `WorkspacesTest`.

---

**Platforms (branch `ports`, 2026-11-28).** jk and jkd ran on macOS 27.2 arm64 (an M4) and on
Windows 11 amd64 (native) for the first time, through `scripts/remote-check.sh <host>`: build, vet,
`go test -short ./...`, `go test ./e2e`, the Java pack's tests and its e2e tests with the host's
JDK, and `TestPortsBench` (`e2e/BENCH.md`, "Branch `ports`"). The short suite and the e2e suite
without the pack pass on both. Fixed on the way: children see their directory as named (`PWD`
for go list and every step: macOS's `/var/tmp` is a link, and go list's paths fell outside the
member); macOS counts file-backed pages as available (a busy 16 GiB Mac offered every worker one
slot); on Windows an elevated session's daemon directory is its own (owned by Administrators,
the token's default owner), files open sharing delete and rename with POSIX semantics
(`internal/osfile`: the graph's spill and frozen files, the journal, cacheprog's entries), the
graph maps its snapshot as on Unix, `SyncTree` flushes through a writable handle, the plan cache
reads `file:///C:/…` and escaped package URLs (it kept no resolve answer there), jkd reports its
working set; BSP's inverseSources matches through links; the graph's platform passes list with an
architecture their GOOS has (plan9 and solaris have no arm64, so on Apple Silicon the files only
they build stayed syntactic); install.sh finds an OpenSSL that checks ed25519 (macOS's LibreSSL
cannot). Found open on Windows and fixed by reading at wave D's integration, **confirmed by a run after
the cut** (branch `ports2`): install.ps1's openssl (Git's, off PATH, found; a signature that does
not verify no longer ends the install on PowerShell 5.1), gopack's `TestExtractUsesGraphCacheProg`
and `TestCacheProgStarts`, the cgo spike left out (`TestCodeGraphOnRepository`, which since the cut
misses its 20 s budget on every platform), and the pack host's `user.home`, which was not enough:
`jk new`'s group guess walked up from a project under the profile into the account's `.gitconfig`;
the host now keeps the account's home (`jk.account.home`) and the walk passes it by. Also fixed
there: the Java pack builds on Windows (`build-home.sh` takes the release's zip under Git for
Windows' sh), the third-party notices read a `licenses/` directory once on a case-insensitive file
system and find Homebrew's Go licence, a failed exec quotes its captured output, the Java tree's
`ShortTempDirs` stays out of the account's home, and tests that assumed Unix paths. Still open: `TestJavaOfflineEveryVerb` needs packages the remote seed lacks; jkd's
self-RSS on macOS is still the runtime's figure. The self-host tree builds on both
(`e2e/BENCH.md`, "Branch `ports2`"; Windows 2.9× Linux's cold build). Linux arm64: built, and
tested under qemu-user emulation only. Not run: Windows on arm64, macOS on amd64, Linux arm64
natively, the Java-only jk beside it on those hosts.

**A repository with no `jk.toml`; tools, trust and forge logins (branch `zero`, worker D5,
2026-11-28).** Done, each through the real binaries: a directory with a `go.mod` and no `jk.toml`
is a project and one with a `go.work` a workspace of the modules it uses, found from the root or
any member (`TestZeroConfigGoWork`). The core parses no native file: a descriptor's native file of
role `workspace` is asked of its pack through the new pack method `workspace/members` (the Go
pack answers from the go.work's `use` lines; the file is stamped into the workspace's
fingerprint, so an edit reloads it). A module the go.work does not use stands alone, and the go
command's own refusal to build it there is what jk reports. A root with no `jk.toml` gets its
output tree, results file included, under `<home>/out/<name>-<hash>` (`workspace.OutputDir`):
`jk build`, `test`, `run`, `results`, `code` and `mcp` write nothing into the tree, and `jk agents`
only the files it reports (`TestZeroConfigGoModule`). `jkx` and `jk tool run|install|list|uninstall|dir`
resolve a Maven coordinate through `tool/resolve` (client and pack method), which the Java pack
answers with jk's own `ToolResolver` (`TestJavaToolRun`, with `JK_E2E_NETWORK=1`; a warm `jkx` is
0.30 s). `jk trust add|remove|list` keeps the Java engine's allowlist file and gates a URL tool
(`internal/trust`, the old test cases). `jk auth login --with-token|logout|status|token` keeps forge
tokens by host in the Java engine's layout and finds them in its order (`TestAuthVerbs`,
`internal/creds`); the forge store reads only the verb's environment (its variables, `JK_FORGE_CLI`, the
PATH a forge's CLI is found on), so a test's private environment never reaches the user's `gh`. Not done: `package.json`
and `Cargo.toml` workspaces (the mechanism takes them; no pack declares them); a Java project
without a `jk.toml`; URL, script, catalog and git tools; `trust plugin` and `trust import`; the OAuth
device flow and keychains; and nothing in jkd uses a forge token yet (git dependencies are absent).

Branch `fresh` (worker D2; `e2e/BENCH.md` "Fresh facts on ask", shared machine, load 16–52):
- *Edits keep the compiler facts they did not invalidate.* An edited file's syntactic declarations
  take the ids its stale exact facts gave them (same parent, kind, name, and signature or the only
  one left; `internal/graph/kept.go`), so other files' exact uses stay bound; the edited file's own
  facts stay syntactic. jk's tree, body edit, `--no-fresh`: 885 of 886 sites (was 43 of 881).
  When the edited file's parse stopped early (the parse deadline was wall time, which a loaded machine
  could outlast; that gave the `--no-fresh` answer of 0 sites a CI runner gave, JK-FZT5Y; it is now
  the parse's own CPU time, JK-8EBQG), what the stale exact facts declare
  and the partial parse does not stays declared, with no span (its lines are the old content's),
  and the file is partial, so the answer is not complete (`keepStaleDecls`).
  That cut is the one route found to CI's exact answer for that edit (branch `gap-tests`): with jkd
  starved (stopped 300 ms in every 302) the first parse of the edited file ran 3.0-3.9 s against its
  306 ms deadline and, without `keepStaleDecls`, `--no-fresh` answered 0 sites and no target, three
  runs of three; with it, the three bound sites. jkd's log names a cut parse (`graph: a parse
  stopped at its limit`, with wall and limit), and every answer's note names its file. The other routes by which a refresh dropped an unchanged
  file's compiler facts are closed too: a tree-sitter tree with a syntax error is partial, as a Go
  file with one is (error recovery swallowed an edited class's members, or the tree stopped short
  of the source: `TestBrokenEditKeepsOtherFilesExactUses`); an edited file's stale exact fragment
  that cannot be read back is the linker's error, so it is dropped and relinked rather than answer
  with no target (`TestLinkerStaleExactReadBackFailureIsAnError`); and an edit after the linker was
  thawed, relinked from the cache, restarted or dropped cold keeps the bound uses
  (`TestEditAfterLinkerDropKeepsOtherFilesExactUses`).
- *Fresh on ask.* Every graph question (graph/*, `jk code`, the MCP graph tools) first builds the
  members a build gave facts whose files changed since and that the question touches (files that
  spell the question's name, or its file), compile only (tests skipped, or compiled and not run
  when a changed file is a test source), within the members' last such compile's wall and a
  quarter more, between 3 s and 8 s, and 8 s when none is known yet (the first after jkd starts) (`internal/front/fresh.go`; JK-WD1MD:
  commons-lang's StringUtils recompiles in 1.8-5 s): inside it the answer is exact and says what
  was built; past it the earlier facts answer, say the changed files match by name only and name
  the call that waits for the compile (`build(jid=N)`), and the compile goes on; a failed
  compile's errors come with the answer and the same content is not built again.
  `fresh=false` (`--no-fresh`) skips it; nothing stale costs a map lookup. The scope is read by a
  text match of the bare name, not from the member graph.
- *Refactorings* skip their own first build when their scope is fresh (`graphsvc.View.FreshFor`:
  nothing changed, every declared report written, no pass pending or failed, and every
  never-compiled file one no build compiles); the wide rename 31.8 s at load 46 (55.0 s), proven.
  Members of tests alone (an empty report) now count their files as uncompiled, so the background
  test compile covers them.
- *Unread files.* Every walked text file no extractor claims, and every text file over the size
  bound that no code extractor would read, counts in each answer's coverage
  (`coverage.unsearched`) and is named by why in its completeness line (by kind, or by path when
  there are two at most); it does not withhold complete from an answer about code (no type
  checker reads it either); binary files are not counted. The outline, anchors and read of such a
  file say it was not read ("Not complete: … was not read by the graph (why)") rather than answer
  as if it were empty or absent.
- *Usages* count sites verified (bound or declared) beside unverified (matched by name only).
- *Not met:* jkd under 200 MiB with a graph (514–584 MiB in the first question and test compile
  window, 297–382 MiB while answering); the batched on-disk merge of a large refresh is not built.

**Wave D integrated (branch `integ`, worker I5, 2026-11-28).** `ports`, `release`, `zero`,
`surface`, `fresh` and `jvmfacts` merged into `integ`, `wip/pack-zero` into `wip/pack-host`. What
the merge itself changed, each with a test:
- *Unread counting with compiled-only sources* (`fresh` against `jvmfacts`): the no-extractor count
  leaves out the files a pack compiles; those count after the reports, by whether their facts are
  for their content. An edited Kotlin or Groovy file a build had reported is changed since its
  build (`fileRec.Reported`), so the fresh-facts step compiles it and a refactoring builds first
  (`TestUnextractedSourceTakesReportedFacts`, e2e `TestJavaFreshFactsKotlin`: 0.48 s at load 5).
  An edit that lands before the graph took the build's facts (milliseconds after a build) leaves
  the file never compiled for the graph, in either language, and the step does not run: not fixed.
- *The MCP route* (`surface` against `fresh`): `skill` runs read-only tools and is read-only;
  `call` runs the ones that write; `status`, `project` and `history` are marked read-only; `deps`
  left the default list. Default list 2,984 bytes, the whole list 14,856 (ceiling raised to 15,300).
- *Outputs under the home* (`zero` against `release` and `ports`): the tree notes its root, the
  retention pass removes the trees of repositories that are gone or chose a `jk.toml`, `jk cache
  usage` names the part, and the key resolves links and folds case on Windows.
- *Zero configuration and the agent texts* (`zero` against `surface`, `fresh`): a Go-only
  repository with no `jk.toml`, on a daemon with the Java pack, is told no JVM word and no `target/`,
  gets only the files `jk agents` reports, and counts its text files unread
  (`TestZeroConfigGoModuleNoHarnessWords`). `go.mod` itself counts as a file no extractor reads.
- *Agents are not held* (2026-12-22): jk no longer limits what an agent may do; its host's
  permissions do. Removed everywhere: the path confinement (MCP, HTTP, an agent-started `-C`/`-D`),
  decisions for outward jobs and `jk decide`, the `POST /api/jobs` allow-list, packs' `requestKeys`,
  the refused MCP `import`, and the `permissions.ask` rules of `jk agents` (`TestAgentsAreNotHeld`,
  `TestCallsRunWithoutAsking`, `TestHTTPPaths`). The entries below describe them as they were built.
- *Security* (`release`'s SECURITY.md): `jk self update` refuses a stale or replayed `LATEST`;
  `JK_GPG_PASSPHRASE` reaches only the publish action (the job's environment), not jkd, hosts or
  workers, and the remote-cache token stays with jkd; `JKD_PPROF` needs the HTTP token. The three
  gaps it listed are closed (`safety`, 2026-11-29): MCP's `dir` and file arguments stay in the
  session's workspace or `[agent] roots` (`internal/mcp/confine.go`, `osfile.Within`); outward jobs (publish upload, install,
  uninstall, image) from MCP or `POST /api/jobs` wait on a decision, also from a host that cannot
  ask; `POST /api/jobs` takes `httpapi.DefaultJobVerbs` or `[agent] http-verbs` and drops `env`;
  `jk agents` writes per-verb rules and `permissions.ask` for the outward verbs instead of
  `Bash(jk *)` (`TestAgentChannelBoundaries`, `TestConfine*`, `TestOutwardJobs*`,
  `TestClaudePermissionsAreNarrow`). Branch `dir-confine` (JK-7ZCKX, 2026-12-03): the dashboard's
  routes are confined too: every path an HTTP route takes (a query's or body's `dir`, a job's
  `build.targetDir`, `cacheDir`, `audit.vex`, `image.tarball`, a history id's workspace) is declared
  where the route is registered and checked by one layer (`internal/httpapi/confine.go`): absolute
  or 400, then inside a workspace jkd serves (opened by the pipeline or kept by the journal) or
  `[agent] roots`, cleaned and as the kernel walks it, links resolved (`mcp.Confinement.Allows`,
  MCP's own test), else 403 naming the reason. On 0.70.1 a token holder could read another
  project's model, run a sibling's tests (`POST /api/jobs` test), have the Java pack's audit write
  its VEX document anywhere, and cancel every job (`POST /api/cancel {"dir":"/"}`)
  (`TestHTTPConfinement/routes_confined_to_served_workspaces`, `TestConfinedRoutes`, `TestConfinedShortNames` on
  Windows, unrun). Claude Code 2.1.335 matches the rules as meant, checked in the real CLI against a
  fake Messages API on loopback (`TestClaudeCodeMatchesJkRules`, JK_E2E_CLAUDE=1): every allowed
  verb runs bare and with arguments; other verbs, chained, piped, substituted, redirected,
  variable-prefixed or path-qualified commands are held; the ask list holds under a user's
  `Bash(jk *)`. Claude Code ignores a project's `permissions.allow` until the folder is trusted.
  Branch `packs-confine` (JK-66M8P, JK-1CTMH, 2026-12-03): a job's `build.packs` (each pack's own
  request options, opaque to the core) is held by one rule (`pack.ConfinedRequestPaths`, reached
  through `httpapi.Options.PackPaths`): a key is taken from HTTP only when its pack's descriptor
  lists it in `requestKeys`, as a value or as a path (then confined like the rest); anything else
  is a 400 naming the key. Only the Go pack reads a section (`race`, `short`, `testFlags`); it
  declares `race` and `short`. On main before it, `testFlags: ["-coverprofile=<outside>"]` over
  HTTP wrote the profile outside every workspace (`TestHTTPConfinement/job_pack_sections_confined`,
  `TestConfinedPackSections`). MCP's tools take no pack section and the CLI sends none.
  `GET /api/history/{id}` and `/details` take the ids `GET /api/history` gives (`<n>@<absolute
  workspace>`, `/` escaped as `%2F`; every real id was a 400 before) with the workspace still
  confined (`TestHTTPConfinement/history_record_by_id`, `TestRoutes`).
- *Security, the pre-release review's holes* (`secfix`, 2026-12-01): every output path, removal,
  state directory, test ledger and the results file is judged as the kernel walks it from the
  workspace root (`osfile.LinkOnTheWay`, shared with MCP's path check and `jk clean`); a link or
  junction on the way is refused before anything is cleared or written, unless it leads into a
  directory the user names (`[build] output-links-into`, `JK_OUTPUT_LINKS_INTO`)
  (`TestOutputsNeverThroughALink`, `TestLinkedOutputTreeRefused/build`). A cache restore lays down
  no link out of its tree, nothing through a link, no two entries one path on a case- or
  normalization-insensitive file system (`action.FoldCollision`), no hard link or special file
  (`TestRestoredTreesStayInside`, `TestRestoredLinkListsStayInside`). A wrapper's Gradle or Maven
  from a URL the repository chose is installed by host and sha256 under `<tools>/<slug>-wrapper/`,
  never as its version; an official URL shares the version's install and a pin that disagrees with
  its recorded digest is refused (`ToolInstallKeyTest`). jk's own secrets have one definition
  (`internal/secrets` `OwnPattern`, the Java `ChildEnv` held equal by `TestJavaChildEnvWithholdsJksOwnSecrets`)
  and reach no build or test process, `jk run`'s program or a started app; the passphrase only the
  signing step of a publish (`Action.secrets`) (`TestJksOwnSecretsReachNoProcess`). `jk import`'s
  Gradle run gets a minimal environment plus `[import] env` / `JK_IMPORT_ENV` (`ImportEnvTest`); MCP
  `import` is refused unless `[agent] import = true`. Trust lists another user could write trust
  nothing; `jk trust plugin` takes only `sha256:`; the self-update unpacker is bounded and refuses a
  bare `..`; `install.sh`'s curl is https-only, TLS 1.2+. Not run: Windows junctions (vetted code
  path only), macOS's case and normalization folding on a real APFS volume.
- *Windows* (`ports`' three failures, fixed by reading, run on Windows on branch `ports2`): install.ps1's openssl probe,
  the GOCACHEPROG helper checked before the exact pass, the cgo spike out of the repository graph
  test without a C compiler; and the pack host's `user.home` (`USERPROFILE`), which the plugin forks
  and the KSP JVM now take, with the account's home kept aside for `jk new`'s group guess. Test JVMs get no `user.home` of jk's (the account's, as under the old jk).
- *A half-copied pack* (the cause of the six Java e2e failures D4 saw on `main`: its worktree had no
  `plugins/`): `javatest.Assembled` fails a test on a pack with `lib/` but no `plugins/`;
  `assemble.sh` stamps `lib/SOURCE` with the pack host's commit, which the Java tests log.
- *The pack host's guards*: D1's and D5's Java failed jk's guards (8 errors); fixed, and
  `jk test -m server/pack-host -X` passes (81 tests) on a private home.

**The repository cutover** (2026-11-29, `docs/design/cutover.md`). This tree is the new
`JumpKickOSS/jk` as cut, not yet pushed: module `jumpkick.build/jk`, the Java the pack needs in
`packs/java/jvm` (43 modules of `wip/pack-host` at `3bdf502438`), built by the released Java jk
0.60.0 pinned by SHA-256 (`packs/java/build-home.sh`; no installed jk, no other checkout). From a
clean clone with the old trees and the owner's homes hidden: the pack assembles, `checks.sh`, the
e2e and pack suites with the network, `TestSelfHostJavaTree` (cold 35.1 s, jkd at most 70 MiB, tree
2,056 MiB) and the pack host's own 81 tests pass (Appendix A there). The house rules that scanned parts of the old
repository that were not carried (the VS Code and IntelliJ clients, `e2e/cli`, `e2e/engine`, the
docs, workflows and scripts) are removed or trimmed and re-baselined, and `jk test -m
server/pack-host -X` passes with its guards; the 113 sites `jk guard` then reported in code
that came over (mostly `server/pack-host`) are fixed in the code; it is red only on 3 `target-dir`
homonyms left for the owner (cutover §7). The engine tests that fork the
graph plugin lost it (`plugins/graph` stayed behind). Found on the clean machine, fixed on `safety`
(2026-11-29): toolchain discovery reads a kind's home variables (its descriptor's `discover.env`,
the Java pack's `JAVA_HOME`) from the submitting job's environment as well as jkd's own
(`toolchain.Hints`), and bindings and host runtimes are remembered per those values; nothing else
of the client's environment reaches discovery, and jobs from MCP or HTTP carry none
(`TestJavaClientJavaHome`, `internal/toolchain` tests). Test JVMs record with
`-Xlog:jfr+startup=error`, so `jk build` and `jk test` on a `jk new` project print no JFR note
(`TestJavaNew`). A failed exec action whose captured report holds no error its pack knows says the
tool's last five lines, captured ones included (`stepEvents.remember`, also `ports2`'s fix for a
GOCACHEPROG helper that does not start): a go command that refuses a module outside the `go.work`
is named in the verdict (JK-5R2Z9; `TestZeroConfigGoWork` now runs vet alone, so the race between
the build and vet steps cannot hide it). A `jk` whose spawned jkd is still running at the 15 s
ready timeout waits for it up to 2 min (`TestWaitReadyWaitsForALiveChild`): at load 200 two e2e
Java tests had failed with exit 70 while jkd was still starting.

Branch `smallbugs` (worker S3, 2026-11-29; the audit's small bugs and the post-cut test flakes,
JK-25CJB, JK-8EJCM):
- *The first graph answer after a build.* On a Go repository the exact pass started only at the
  first question, and a member's first pass also lists every other platform, compiling the standard
  library for each on a cold cache (cobra 9.7 s, of which the host pass is 0.3 s). Now the refresh
  after a passing build starts the pending passes of a graph-active workspace of at most 2,000
  files (`backgroundPassFiles`), warm or cold (its cold linker is dropped once the result is on disk), and a member's first
  pass asks for the pack's quick facts first (`graph/extract` `quick`, answered `partial`: the Go
  pack's host pass alone, `gograph.Member.ExtractHost`); they land at once (tier mixed, a note that
  says so), the full pass follows (the quick call has started its other platforms' listings, so
  it lists from a warm cache), and only a whole pass is a wall to estimate from; a full call's
  answer is whole whatever it says. cobra (load
  9–14): the first `usages Command.Execute` right after `jk build` is 14 of 14 sites verified, was
  13 of 15 syntactic until 10.2 s later; go-sqlite3: 12 verified, was 0 of 213 (`TestQuickFactsFirst`,
  `TestExtractHostFirst`, `TestBackground`). Not fixed: go-sqlite3's cgo sources stay syntactic after
  the full pass (38 of 87 files).
- *Dotted names in `find`*: `Owner.member`, `pkg.Type`, a qualified name (`#`, `::`, a parameter
  list, globs; a Go package by its declared name) match the qualified name at a name boundary
  (`TestFindDotted`).
- *`jk agents` keeps symlinks*: writes go through a link to its target; `CLAUDE.md` or `GEMINI.md`
  that is `AGENTS.md` gets no import and no second Gemini context entry; a removal that empties a
  linked file empties the target; an owned rule file that is a link is left alone with a note
  (`TestInstallKeepsAgentsSymlinks` and two more).
- *`TestOnRefreshAndIndexed`*: `Graph` took its view after releasing the refresh's lock, and a
  background snapshot adoption could replace the graph in between; the view is now taken under the
  refresh's lock (a 200 ms sleep in the old gap failed the test every time).
- *`TestCodeGraphOnRepository`* (with `-tags slow`): since the cut its copy held 8,400 files, 6,400
  of them the Java tree, and the first question indexed them all (11.3 s at load 2–7 on `main`,
  24–28 s on the loaded platform runs: proportional to the files, no slowdown per file); since the
  agent bench's hidden task module came (17:25) the answer after the pass was also not complete
  (its files do not compile outside a task's sandbox; completeness is per workspace). The copy
  leaves both out: first answer 1.6 s, the full exact tier 67 s after it on a cold build cache
  (`main` on the whole copy: 71 s), pass (load 5–13).

**A fresh home** (branch `freshhome`, worker S5, 2026-11-29/30; `e2e/BENCH.md` "A fresh home").
- *The library registry on demand.* A manifest naming a library the bundled catalog lacks
  (`easymock = "5.6.0"`, as the Java-only jk's import writes it) was refused on a fresh home: the
  pack never fetched jk-libraries' registry (the old engine did before every lock). Now a manifest
  read (`member/read`) or `jk deps add` that meets an unknown name fetches `libraries.toml` through
  jkd's `fetch/get` (the mirror settings as before, `JK_LIBRARIES_DIST_MIRROR`) into
  `<store>/libs.global.toml` and reads again (`PH/LibraryRegistry.java`); a fresh copy (12 h) and a
  failed source (10 min) are not asked again. Since branch `replan` the copy only adds names the
  bundled catalog lacks (the bundled layer is above it), so it is an input only of the reads that
  used it. A refused read or `jk deps add` looks again whenever a copy is on disk, not only when
  its own fetch changed it: a group's members are read at once in hosts of their own, and a copy
  another host fetched after the refusal is fresh, so nothing changes here (JK-MBYAX, "unknown
  library `testng`" in 1 of 19 first builds at jk-examples' root). `member/read` carries the job's
  offline, so jkd
  refuses the fetch and the refusal names the missing file, its URL and how to get it. No
  background refresh: a stale copy is refreshed only when a name is unknown. The Go `jk import`
  writes full coordinates and never needed it.
- *Files no build compiles.* `member/read` names each member's source roots (`sourceRoots`; the
  Java pack: every language's main and test roots and `extra-src`). A code file outside them (a
  `.java` under `src/test/resources`) is graded as one no build compiles: not stale, not awaiting
  a compile, counted as `coverage.noBuild`, named in the answer, and no bar to complete; its
  name-matched sites are shown, not counted. The roots persist in the graph's table. The Go pack
  needs none: it already states what the go command never builds (`gograph.NeverBuilt`).
- commons-lang from an empty home: build and test green, `usages CharSequenceUtils.indexOf` and
  `usages -t MemberUtils.isPackage` complete (were "Not complete: 2 of 629 files"). On jk's tree
  the background test compile now ends exact and complete (`TestJavaTestsExactCost`, 46 s as
  before; it stayed mixed for 210 files no build compiles).

**What a plugin step costs** (branch `stepcost`, worker S57, 2026-12-01; tickets JK-WH33T, JK-ZEN4B,
JK-6AB2S; `docs/design/leases.md` section 13, `e2e/BENCH.md` "Branch `stepcost`").
- *One process per plugin step.* jk's lint and Quarkus plugins, whose workers only fork their tool,
  run in the pack host (`PH/InHostPlugins`: their own class loader, loaded once; `ChildEnv` tells
  the run of each process it starts, killed on cancel, a later one as it starts, the step's thread
  interrupted: `InHostCancelTest`); only jk's `lint` and `quarkus` (a closed list; any other plugin
  is forked); `JK_PACK_PLUGINS_IN_HOST=0` forks them as before (`TestJavaLint` fails on the forked
  shape).
- *Leases learn plugin steps.* A plugin step reports its processes' peak, descendants included
  (`childPeakBytes`); jkd reserves that next time instead of the declared 704 MiB.
- *JVMs sized for their life.* Lint tools on the serial collector; Quarkus's closure, augmentation
  and test-model forks on the serial collector and C1; the host collects before a plugin step's
  tool starts (no compile in flight, at most every 10 s).
- *The lock closure reads the store.* Quarkus's closure worker reads the store's mirrors after its
  seed (`lock-closure-held.<n>`): 450 of 518 files were there already; the closures 3.2-3.5 and
  0.7-1.3 s, were 17.7-18.0 and 5.2-5.7.
- Measured on the quiet box, two alternated pairs: build peaks commons-io 1,452 → 1,008,
  commons-lang 1,627 → 1,369, commons-text 1,143 → 764, commons-collections 1,031 → 673, Quarkus
  691 → 525 MiB; Quarkus's build 28.9-35.8 → 15.4-20.4 s (Maven 17.6-22.6). Still losing to
  Maven's `package`: commons-io and commons-text's peaks (lint runs, `package` none) and Quarkus's
  peak (host beside the augmentation).

**The merge gate in the tree; the guard on every push** (branch `ciguard`, 2026-12-01; tickets
JK-CW7TG, JK-VWP0P, JK-BHPS8; `docs/design/release.md`, "CI" and "The merge gate").
- `scripts/ci/gate.sh [stage...]`: the orchestrator's gate cleaned up, stages `assemble guard checks
  suites longtmp selfhost packtests` (`assemble`, then the lanes guard, checks, suites and longtmp
  side by side, then `packtests` and `selfhost` each alone), each with its rc, wall and log; failing tests
  listed, no timing judged (the self-host walls are `scripts/ci/selfhost-perf.sh`'s, once per batch); refuses an unfinished rebase or a conflict marker; non-zero
  when any stage failed or the working tree changed. The pinned jk only in a private build home
  (short, outside the checkout, refused inside it), its engine stopped and waited for before the
  guard; the Go suites with the real `HOME`, no `JK_HOME`, and a CI runner's `PATH`.
- CI, per push: `guard (java tree)` beside `checks`: `jk guard` over `packs/java/jvm` with `CI` set
  (a size cap, an unformatted file fail it).
- CI, daily: the pack's own Java suite (`--rerun`, `JK_WORKER_BUDGET_MB=6144`) and the plugin
  batteries (`JK_E2E_NETWORK=1`, by name pattern) as jobs of their own; the network job leaves the
  batteries out. The build home is cached (`actions/cache`, keyed on the pin and the lock), and the
  network, battery and self-host jobs seed the tests' stores from it.
- Fixed: a push to `main` cancelled the daily run (one concurrency group), so no daily run ever
  finished; the pack artifact lacked `bin/` (the manifest rewriter).
- Not verified until GitHub runs it: the cache paths and sizes, the guard's wall on a 4-vCPU
  runner, the suite's peak there.

**The daily CI run's failures (branch `cired`, worker cired, JK-Z41VH, 2026-12-02).** The
scheduled run on `c2bdfea4` and the hand-started run on `dbdcc2d3` read job by job
(`e2e/BENCH.md`, "Branch `cired`"). Product: on Windows a background record sync held the file
without sharing delete, so pruning that run failed (`cas` syncs through `osfile`); a working
directory in 8.3 short names (GitHub's Windows runners' TEMP) found no file in the graph (the
client spells it out with `osfile.LongPath`, graphapi judges an absolute file by its real path
too). CI: `e2e.sh` ran nothing on macOS and passed (bash 3.2's empty array under `set -u`); the
macOS and Windows checks leave e2e to the e2e job; `test-seed.sh` seeds Groovy 6.0.0. Tests: a
test's temp directory is removed after its daemon stops; the case test's `-O jsonl` bound is
measured against the plain run from a returned heap; `TestRepository` 30 minutes;
`RepoGroupSilentTest` no longer depends on the runner's `~/.m2/settings.xml` (`TestJavaFreshFactsKotlin`
failed again; branch `cired2`). Reproduced and verified on the Windows test host with a short-name TEMP
(the whole e2e suite and the short unit suites pass there) and on the macOS test host (e2e and
the Java pack's Go suites). Not verified until GitHub runs it: the macOS and Windows checks
without e2e, the Linux slow and java-pack jobs, and the network, battery and self-host jobs,
which no daily run has reached yet.

**The follow-up run's failures (branch `cired2`, JK-Z41VH, 2026-12-02).** Run 46845184128 on
`3d56f7e8` (`e2e/BENCH.md`, "Branch `cired2`"): the case test's `-O jsonl` bound did not allow
for what the 8 MiB cap on held cases costs in resident memory (jkd held to the cap; it now logs
`heldPeakBytes` and the test checks the cap itself), and that failure also failed
`TestRepository`'s nested build; `TestJavaHungTestIsNamed`'s 3 s window cut a starved JVM before
its test started; a Windows graphsvc test raced its own first index; the Windows e2e job's
performance gate judged a cold standard-library compile against a fixed 30 s (now also against
go alone on the runner); the batteries, network and self-host jobs were skipped by `needs: java`
(they now run when the pack was assembled). Still unexplained: `TestJavaFreshFactsKotlin`'s
compile outlasting 30 s in the java job (0.6 s here, 3.7 s on four loaded CPUs); its next failure
logs jkd's log.

**The third run's failures (branch `cired3`, JK-Z41VH, 2026-12-02).** Run 46868603249 on
`95f7a529` (`e2e/BENCH.md`, "Branch `cired3`"): `TestRepository`'s nested build ran the
repository's tests at go's ten minutes a package, and on 4 vCPUs the nested e2e package and the
whole-tree graph tests timed out (it now runs them as the checks do, `-short`, with 25 minutes); a
PUT's file stayed open until the HTTP client got round to cancelling the body (product: `Http.put`
now ends the body's passes itself); the pack suite's settings boundary left the settings property
unset between classes, so a late read reached the runner's `~/.m2/settings.xml`; the batteries'
/proc watcher missed a JVM caught between fork and exec; the pack's own offline tests went on under
the network job's `JK_E2E_NETWORK`. The self-host gate on a hosted runner now holds jkd to the
Java-only jk building the same tree in the same job (`TestSelfHostJavaOnly`), by the workstation
budgets' ratios; the absolute walls stay the workstation gate's. The Windows runner's first Go
build (66 s against go's 16 s there) is explained and fixed on branch `cired4`, below.

**The fourth run's failures (branch `cired4`, JK-Z41VH, 2026-12-02).** Run 46888663303 on
`77aeefd8` (`e2e/BENCH.md`, "Branch `cired4`"). Windows: the first build's plan took 40.6 s because
toolchain discovery resolved the go on PATH with `filepath.EvalSymlinks`, which fails on a path
through a junction, and the runners' tool cache reaches each Go through one; no install satisfied
the go line, and jk downloaded and installed Go 1.25.14 into its store on every first build.
Discovery now resolves through `osfile.RealPath` (junctions included); the first build of
`TestTinyBuild` refuses a Go install and logs the plan's parts. Network job:
`TestCodeGraphOnRepository`'s first answer (21.1 s against 20) and `TestRepository`'s nested build
(a 2 s bound on a broken file's extract) failed under the load of running the slow job's tests a
second time beside the network suite; the job leaves them to the slow job, and the extract bound
is relative to the same file whole. `TestJavaSaysWhatItDoesNotBuild/build_logic` failed once with
"resolving app: null" and is not reproduced; a message-less exception there is now named by its
class and frame, its trace logged.

**The fifth run's failure (branch `cired5`, JK-Z41VH, 2026-12-02).** Run 46906451141 on
`4052b17e` (`e2e/BENCH.md`, "Branch `cired5`"): twelve jobs green; on Windows
`TestMCPHousekeepingTools` got `STARTED ... named no port` with no line of the app's output. MCP's
`run start` judged an app that named no port started once it had been alive 3 s, counted from its
start whatever `timeout_s` said, so a first line later than that (the loaded runner), or a server
still logging its start-up at 3 s, read as a program that serves nothing; `jk dev` counted quiet
from the start too. Both now share `devloop.StartedWithoutPort`: 3 s of quiet after the last line,
15 s before the first (`run start` cuts it at its deadline). The job's re-run passed unchanged.

**jk-examples at its upstream main; Android refused (branch `examples2`, worker S68, JK-QD2T3,
JK-SEGFA, 2026-12-01).** `TestJavaDayOneExamples` runs each scenario in a subtest of its own from a
clean private home, runs an upstream checkout's `setup.sh` when the network is allowed (netty and
nowinandroid build from their checkouts, not the overlay), logs each built jar's sha256, repeats a
test check with `JK_E2E_DAYONE_REPEAT=1`, and counts a scenario whose `scenario.toml` says
`refused = "<text>"` as refused as documented when a step says that text (jk-examples' convention,
added with this branch; its `scripts/scenarios.py check` does the same). On jk-examples' upstream
main: 41 of 49 before, 44 of 49 after, the two Android scenarios refused as documented
(`e2e/BENCH.md` "Branch `examples2`"). Android (the owner's decision of 2026-12-01: not carried by
0.70.0) stops before any work everywhere: a member's `[android]` table (`PH/Unsupported`: the
member named, the reason, Gradle and AGP meanwhile, decision 7), `jk import` of a Gradle build that
applies AGP (`PH/Android.gradleFiles` reads the scripts and `gradle/*.versions.toml`, nothing runs
and nothing is written) and `jk android` (a program the pack lists and refuses in `tool/resolve`);
a battery refused at the manifest read now names its member. Tests: `TestJavaRefusesAndroid`,
`TestJavaSaysWhatItDoesNotBuild/android`, `AndroidTest`. Not done: jk 0.52+'s `-SNAPSHOT` naming of
every build but release and publish (two scenarios; done on branch `snapnames`, below); rest's integration suite in hotel-reservations
reran on a repeat `jk test -g` (JK-A61NN; replays on main by 2026-12-03, and the guard lane since
branch `test-replay`, below).

**Maven Central's rate limit** (branch `mirrors`, worker S69, 2026-12-01; ticket JK-X8A1F;
`docs/user/java/dependencies.md` "Mirrors and Maven Central's rate limit", `e2e/BENCH.md` "Branch
`mirrors`").
- *The mirror first, checksums too.* A Central file's `.sha1` is asked of Google's mirror beside its
  bytes, and of Central only for what the mirror lacks (`ChecksumSidecars`, `DownloadLeg.Vouch`);
  bytes Central serves, Central vouches for. Version lists stay on Central (a day's cache, the
  mirror once Central refuses). `JK_CENTRAL_MIRROR=bytes` keeps the former split (Central vouches
  for every unpinned file: one Central request per file a cold lock pins, which is what tripped
  the limit), `off` Central alone. Locks and the store record Central, never the mirror; a
  `mirror-of` table or `settings.xml` mirror replaces both (`CentralVouchesTest`, `CentralMirrorTest`).
- *One host ledger per jkd* (`internal/pipeline/netledger.go`): a 429's cooldown is the daemon's,
  shared by every workspace's `fetch/get` and by package downloads (which retried a 429 five times,
  waiting up to 2 min each); a Retry-After is bounded to an hour; a host that refused gets 2
  requests at once instead of 32. Each job's outcome carries its traffic by host (`network`:
  requests, 429s, requests not sent, time waited, cooldown end), a host that refused it is said
  once as a note, and `jk status` lists every host since jkd started (`netledger_test.go`).
- *Reference arms on the mirror.* The scoreboard gives Maven a private `settings.xml` (`-s`) and
  the Gradle wrapper an init script that send Central's URLs to Google's mirror
  (`JK_E2E_SCOREBOARD_REF_MIRROR=0` turns it off); each Go jk step records its `network`.

**In-host plugins hardened; Groovy exactness** (branch `exactness`, worker S71, 2026-12-01;
tickets JK-P02ZZ, JK-6HKDA; `docs/design/leases.md` section 13, `e2e/BENCH.md` "Branch
`exactness`").
- *No in-host plugin ends the host.* The plugin loader rewrites `System.exit`, `Runtime.exit` and
  `Runtime.halt` calls into throws as it defines each class (`InHostPlugins.NoExit`; JDK 25 has no
  security manager; reflection not covered); guard `in-host-plugins-never-exit` over the lint and
  Quarkus plugins and the SDK and host classes their jars carry, the four fork entry points
  excepted (`InHostCancelTest.aPluginCannotEndTheHost`).
- *Every thread a plugin starts is the step's.* `ChildEnv.track` is inheritable and keyed by the
  plugin's class loader; a pool thread that inherited nothing goes to the loader's runs in flight
  (`InHostCancelTest` modes `executor`, `pool`: killed on cancel, in the step's peak).
- *A real Checkstyle cancelled through jkd* (`TestJavaLintCancel`): gone within 10 s of Ctrl-C;
  the next build runs at once in the same host.
- *The pre-tool settle is atomic with a compile's start* (one lock for the check, the collection
  and a tool run counting itself in) and a plugin step's never runs during a test run; what it
  buys alone is not measured.
- *Groovy: only a `final` field typed from its one write is exact.* Any other field (a property,
  `private` or not) is a lead: the call is graded inferred and counted in "N calls are dynamic
  Groovy", since another member's compile may write it through the setter or by name
  (`GroovyCallsTest`, `TestJavaGraphGroovyCrossMemberWrite`). Cross-member write evidence is not
  checked.

**Output names as jk 0.52+: a snapshot unless the build is a release** (branch `snapnames`, worker
S79, 2026-12-01; ticket JK-316MQ; `e2e/BENCH.md` "Branch `snapnames`",
`docs/user/java/packaging.md` "Output names").
- *jkd decides the kind of build* (`internal/releasetree`, neutral): in git a release is a clean
  checkout of the `[release] tag` (read from the refs; `git status` only when HEAD carries the tag),
  jk release's own jobs (`BuildRequest.cut`) are the release being cut, and outside git `jk publish`
  is one too; every other build is a snapshot. The verdict rides on the request to the packs
  (`BuildRequest.release`); `jk publish` of a snapshot inside git is refused before anything builds
  with jk's words; the build says `Release 1.2.3 (tag v1.2.3)` or why a tagged tree is a snapshot.
- *The Java pack names* every output `<version>-SNAPSHOT` in a snapshot (not doubled), through the
  carried `SnapshotQualifier`, bound per request in `Rpc.scoped`: `Member.version()` is the one
  name the jar, POM (its sibling edges too), sources and javadoc jars, fat and minified jars, war,
  lib-dir archive, plugin packagers' facts (Spring Boot, Quarkus, Grails, the IntelliJ zip) and the
  image's default tag take; filtered resources already said `-SNAPSHOT`. member/read, the lock and
  the solve keep the declared version.
- *The key covers where outputs go* (`internal/pack`): a hit used to report a renamed output
  restored and lay nothing down; a release and a snapshot now never share a record.
- *A plugin's jar names the worker host* (`PluginModule.WORKER_MAIN`), as jk 0.60.0's: hello-plugin
  builds byte for byte as jk 0.60.0 builds it, so jk-examples' pin serves both.
- *`jk mvn`'s Maven distribution*, a Central file, comes through jk's Central failover: Google's
  mirror first, Central for what it lacks, its checksum as every Central file's (`ToolDownloads`).
- Tests: `TestJavaSnapshotNames`, `TestOutputPathsAreKeyed`, `internal/releasetree`,
  `MembersTest`, `SidecarPomTest`, `ToolDownloadsTest`; 13 e2e test files and two of the pack's
  Go tests that spelled plain names now spell the snapshot's. Not done: the refusal to install a snapshot over
  its installed release (jk's `InstallPlans`), group-root tag prefixes in the verdict.

**The host at rest and the spread of its cold peak** (branch `hostmem`, worker S64, 2026-12-01;
tickets JK-R89G5, JK-DD7FJ; `docs/design/leases.md` section 15, `e2e/BENCH.md` "Branch `hostmem`").
- *Seeing the host.* `pack.json`'s `host.argsEnv`/`argsBefore` (generic, in `internal/pack`): a
  variable of jkd's environment adds runtime flags to the host's launch; the Java pack's is
  `JK_PACK_HOST_JVM_ARGS` (keys nothing). `TestJavaHostMemory` and the self-host test's
  `JK_E2E_HOSTMEM_OUT` write NMT, heap, metaspace, code cache, threads, `smaps_rollup`, a live
  histogram, a JFR old-object dump or a heap dump.
- *The floor.* `-Xms64m` → `InitialHeapSize=64m MinHeapSize=16m`; `MarkStackSize=512K` (G1's
  concurrent mark stack was 32 MiB of every host); host at rest after a small build 199–203 →
  158–162 MiB.
- *A build's compiles stayed live.* Error Prone's per-compile caches hold a javac type softly, and
  HotSpot kept a soft reference an hour (a second per free MiB of a 3.8 GiB maximum): after jk's
  cold build 331 MiB of every compile's trees stayed live until the next build.
  `SoftRefLRUPolicyMSPerMB=1`: 66 MiB live, the host 495 MiB 10 s after the build (892–927),
  430–640 at the settled no-op (770–1,070). Also: a returned file manager is detached from its
  compile's context; the idle compiler closes its idle plugin loaders 25 s after its trim.
- *The spread.* G1 grew the host's heap to 1.3–1.9 GiB around a live part under 0.55, as far as
  its pause-time threshold (1 % while the heap is small against its maximum) happened to be
  crossed: ten cold peaks 1,935–2,402 MiB. `GCTimeRatio=4` took them to 1,513–1,937 (median 1,721)
  but cost cold wall (0.5–1.7 s against main `5bb124dd`, six alternated rounds) and 3 % CPU, so it
  is out: G1's own ratio keeps the host at rest (settled no-op 849 → 490 MiB) and 89 MiB of the
  peak at main's wall. A run that skipped a
  pool's actions now trims the processes it used when it ends (`Executor.Done`), the one way the
  code let a grown host outlive the next builds' seconds (the 2.5 GiB that stayed once; not
  reproduced).

**Repository logins for plugin steps; pins a migration keeps; compilers in the lock** (branch
`pins`, worker S84, 2026-12-01; tickets JK-G7SZB, JK-5JBTY; `SECURITY.md` "Repository logins",
`e2e/BENCH.md` "Branch `pins`").
- *A plugin step's routed repositories get their logins at run time.* An action names the
  registries its step's own resolver opens (`Action.logins`: realm and URL; no secret, not keyed);
  while it runs the worker asks jkd (`worker/logins`, worker contract), which answers only for a
  registry that action declared, from its store then the planning pack's `creds/lookup` with the
  job's environment (`internal/pack` `loginGranter`, `internal/pipeline` `registryFetch.login`).
  The Java pack hands them to jk's own plugin in the host's memory (`InHostPlugins`, a scoped value
  the plugin's SDK reads as it parses its spec, `StepLogins`) or on a forked plugin's standard input
  (`-Djk.plugin.logins=stdin`); the lock-closure path (`jk lock`, Quarkus's deployment closure)
  hands the pack host's own lookup the same way. A third-party plugin's action withholds them: jkd
  says only that one exists and the step is refused naming the repository; a per-repository grant
  is not built. A file repository takes none. Tests: `TestLoginGranter`,
  `TestLoginsReachTheWorkerThatAskedAndNothingElse` (the plan, events and every cache file without
  the login), `RepositoryLoginsTest` (a fake repository requiring Basic and Bearer: in-host and
  forked plugins resolve with the logins and get 401 without; the spec file, the fork's command line
  and environment hold none), `StepLoginsTest`, `TestJavaThirdPartyPluginLogins` (refusal; nothing
  printed, under the home but `creds/`, or in the workspace holds the login). Quarkus's own closure
  path against an authenticated repository is not exercised end to end (it needs the network).
- *A relock keeps what platform-managed roots reached.* `LoweredPins` read a root left to the
  platform (`=platform-managed`) as a pin below every release and released its whole graph before
  the old lock became preferences (jk 0.54 to 0.60 do the same), so a migration moved kitchen-sink's
  `istack-commons-runtime` 4.2.0 → 4.1.2 and `hibernate-models` 1.3.1 → 1.1.2 and micronaut-http's
  `jakarta.inject-api` 2.0.1.MR → 2.0.1 (`LockKeepsNewestPinTest`). A move a migration still makes
  is said with its reason (`LockMoves`). Fresh locks of five examples by this jk and jk 0.60.0 match
  but ktor-petshop's per-member solve (`e2e/BENCH.md`).
- *What a compile runs is in the lock.* A Kotlin compiler plugin's jar is a `[[plugin]]` row (as
  jk 0.60.0 pinned it; carried by a migration), fetched only with its digest, one no row pins
  refused; the Kotlin build-tools, Groovy and Scala compiler closures are `[[tool]]` closure rows with
  a row per jar, and a compile is held to them, a lock without them said with a warning
  (`CompilerPins`, `CompilerPinsTest`).
- *A sibling member's runtime dependencies reach its consumer.* `WorkspaceMerge` carries a
  sibling's externals by scope (main and export into main, runtime into runtime, all into test for
  a test-only reach; provided, optional, test, dev not), so the consumer's lock section, run class
  path and Boot jar hold them (hotel's rest and PostgreSQL's driver; `WorkspaceMergeTest`,
  `TestJavaSiblingRuntimeDependency`).


**A test JVM's heap learned; the width of a fresh-JVM-per-class suite** (branch `heapnotes`,
worker S86, 2026-12-02; ticket JK-RM596; `docs/design/leases.md` section 16, `e2e/BENCH.md` "Branch
`heapnotes`").
- *jkd, language-neutral*: an execution's result says what one of its processes needed
  (`childDemandBytes`); the action says what that grows with and holds under (`cost.childSize`,
  `cost.childBasis`); jkd keeps them in the children's `memory.json` sample and hands the next run
  the largest demand under the same basis, grown with the size (at most × 2)
  (`ExecuteParams.childDemandBytes`; `TestChildDemand`, `TestChildDemandIsRememberedAndHandedBack`).
- *The Java pack*: each test JVM reports its heap at its fullest (`HeapWatch`); the next run's
  `-Xmx` is 1.3 times the suite's, 256 MiB to a quarter of RAM, the basis its JDK line and JVM flags,
  the size its test sources; a climb's rung is kept; a suite's own `-Xmx` is left alone
  (`TestHeaps`, `TestJavaTestHeapIsLearned`, `TestJavaTestOwnHeapIsLeftAlone`). A suite of a JVM per
  class runs as many at once as its work pays for (`TestJvms.perClassWidth`), and `[test] workers`
  pins it. The deprecated `durationMs` and `peakRssBytes` are no longer sent in a worker result.
- *Measured* on the second quiet box: second runs jackson-core 2.0–2.4 → 1.9–2.0 GiB, commons-collections
  1.9–2.1 → 1.8, assertj 2.35–2.48 → 2.29–2.30; commons-io 0.68–0.76 → 0.57–0.62 GiB first run and
  0.82–1.17 → 0.58–0.61 second (Maven 0.58), 13–35 % less CPU, its quiet first-run wall 173 → 189 s
  (Maven 317). guava unchanged (417–425 against 415–460 s over three pairs, 1723780/0/519).

**The Android import refusal narrowed to what Gradle applies** (branch `androidnarrow`, worker
androidnarrow, 2026-12-02; ticket JK-MSNER; `e2e/BENCH.md` "Branch `androidnarrow`"). `jk import`
refused any Gradle build that mentioned AGP (mockito: `apply false`, a catalog entry, an Android
project included only with an SDK). `server/toolchain` `GradleAndroid` now decides: before Gradle,
a project the settings include at top level whose `plugins {}` applies an Android plugin (id,
`kotlin("android")`, a catalog alias resolved through `gradle/*.versions.toml`) without
`apply false`, or a top-level `apply plugin:`; after Gradle, the projects its model applies an
Android plugin to (`pluginClasses`, the lint plugin excepted); a build Gradle cannot evaluate that
mentions AGP is refused, not scanned. Whole-build, naming the Android projects. mockito imports to
the same 23 manifests as with the refusal off and tests 2213/0/74; hoplite and spock-example
unchanged. Tests: `GradleAndroidTest` (each form, Groovy and Kotlin DSL, the model, the fallback),
`AndroidTest`, `TestJavaRefusesAndroid`, `TestJavaImportGradleAndroidDeclaredNotApplied`.

**Nothing compiles after a Go verb returns** (branch `goafter`, worker goafter, 2026-12-02; ticket
JK-6NK8C; `e2e/BENCH.md` "Branch `goafter`"). The session series saw go compiles under jkd after
the last step: the graph refresh after a passing build ran the Go pack's exact pass over every
module in the member's tree, and sentry-go's 17 nested modules (which no jk build compiles) cost
85–91 s of CPU after `jk test` returned. A pass no question asked for now sends `graph/extract`
`background` and the Go pack reads only the member's own module and nested modules whose answer
holds (`gograph.Member.ExtractBuilt`); the rest is deferred, persisted, to the next question.
`jk status` lists exact passes running or queued ("Background"; `BackgroundWork`). sentry-go
after the verb: 2.3–2.8 s of CPU, at most one go process; the first question after it pays the
rest (exact in 4.5 s, was 0.03 s). Tests: `TestGoNothingCompilesAfterTheVerbReturns`,
`TestBackgroundPassLeavesTheColdRestToAQuestion`, `TestWorkListsThePasses`,
`TestExtractBuiltLeavesNestedModules`, `TestStatus`.

**Test and guard results that replay: the guard lane, and suites that start a program** (branch
`test-replay`, worker w-replay, 2026-12-03; tickets JK-A61NN, JK-8BWDB; `e2e/BENCH.md` "Branch
`test-replay`"). On main a repeat `jk test -g` already replayed hotel-reservations' suites, its
integration suites included (the two-level test keys since `testkeys`), but the guard action was
planned `cacheable: false` and ran its worker every time (145–190 ms of a 0.27–0.36 s repeat, its
world key a stat of every file under the root, `node_modules` included: 43,026 files there). Now
`PH/Quality.guard` plans it cacheable for a judgement (explain and freeze always run), keyed on a
digest of its spec (manifests, lock view, the request), the classes and classpath and the caller's
`CI`; `PH/GuardRun` reports what its lanes read (`ExecuteResult.reads`): every file the text rules'
corpus walk meets (`TreeCorpus.scan`: the corpus and the binaries beside it, which an `api` rule may
read) by content, the listing of each directory the walk entered less the children it skipped, the baseline and rules file, the lane evidence's listing; a
corpus that moved during the run is not kept. Its diagnostics go to a `jk-diagnostics` report
(`Exec.spoolDiagnostics`), which jkd says again on a hit, and the lane verdicts' own key is the
corpus now, not the whole root. hotel-reservations' repeat `jk test -g` 0.08–0.09 s against main's
0.27–0.31 s (load 7, interleaved), `jk guard` 0.13 s against 0.28–0.30 s (the Java-only jk:
0.27 s for both). Suites that start a program (`PH/TestPrograms`): keyed on the program's file
(absolute as named; a bare name as every `PATH` entry up to the first executable) by content and
on every variable a child could see, by name and value with `envAllNames`, a readable digest of
the names (`TestInputs.wholeNames`); a program named relative to where it ran, or bare on Windows,
leaves the suite uncached with one note a run. Tests: `TestJavaTestGuardReplays`,
`TestJavaEnumeratingSuiteKeysEveryVariable`, `TestJavaProgramStartingSuiteKeysTheProgram`,
`TestJavaUnknowableProgramStaysUncached`, `GuardRunTest`, `TreeCorpusTest`, `TestProgramsTest`,
`TestReadsTest`. Not run: `TestJavaIntellij` (the 1 GiB IDE) against the real `/sbin/ldconfig`.

**Every template has its source here and is made, tested, built and guarded (branch
`templates-home`, JK-ZH3SG, JK-RDQT3, 2026-12-03; roadmap decision 9).** Before: `jk new` offered
the engine jar's seven and the plugins' nine; the other ten (`java/cli`, `java/cli-native`,
`java/plugin`, `java/spring-boot/{mcp,webapp,webmvc-security-actuator-jpa-h2}`, `kotlin/cli`,
`kotlin/ktor-3`, `kotlin/spring-boot/{webapp,webmvc-security-actuator-jpa-h2}`) came only from a
`git` clone of `JumpKickOSS/jk-templates`' head, made on the first `jk new` of one (unversioned
against the release, and once there it shadowed the shipped copies), and nothing built any of
them. Now the ten are in the engine jar beside the seven (from `jk-java/templates/`, identical to
the catalogue's head) and `[templates] official` defaults to none.
`TestJavaNewEveryTemplate` (`e2e/templates_test.go`, in the default e2e suite) takes every
`.jk-template.toml` under `packs/` (no list), fails on one `jk template list` does not offer or
one listed with no source here, and for each: `jk new`, every manifest it wrote read by the core,
`jk test` with at least one test run, `jk build`, a git snapshot, a
second `jk build`, `jk guard` (the starter pack pinned in the lock), `git status` empty. Offline
(copies of this machine's stores, every request to a recording proxy) 19 pass, 7 skip naming the
network (a Node member, a `maven()` default looked up at `jk new`, packages not here); 85 s at
load 3. With `JK_E2E_NETWORK=1` (CI's daily network job runs it) the 7: `groovy/grails/hello`
exited 0 having run no test (it had none: now `NoteTest`), `java/quarkus/hello`, both
`spring-boot/webapp`, `kotlin/ktor-3` pass; `java/plugin` failed (its test JVM's `PluginMain`
lacked `cc.jumpkick.host.Log`, the same on released 0.70.1) and `kotlin/quarkus/hello` failed
(`ApplicationCoroutineScope` not found, the same on 0.70.1); both pass since branch
`template-bugs` (below). Fixed on the way: an offline pack (`JK_PACK_JAVA_OFFLINE`) made
`jk new` under an online session (Quarkus' `maven()` default asked Central, `$jk_release$` the
Java-only jk's release site), now offline (`Projects.offlineByPack`); `$jk_release$` is the
pack's release, as `$jk_version$` (a development pack pinned an unpublished `-SNAPSHOT` SDK).
Restored from jk-java, retargeted: `FrameworkTemplateEnvScopeTest`, `WebappTemplateShapeTest`.
JK-RDQT3 reproduced on Linux with the released 0.70.1 in a clean home (`jk new` fetched the pack
and a JDK in 11 s, printing neither note, and `jk build` then had nothing to say): every request
that is not a job now carries a progress sink in the session (`daemon/progress`,
`protocol/README.md`; JK-KJV3Y replaced the earlier `daemon/note` text) and `jk` shows it through
the running command's console and flags (`tui.ProgressView`: a live row with a bar and OSC 9;4, terse
`jk:` milestones on plain output, a `download` record on `-O jsonl`, nothing for `-q` and agents),
so the pack's first use and the host JDK's download come from the same steps (`packDir`,
`bootHost`, `fetchReport`) for `jk new` as for a build, where they are a Downloads row and notes
(`TestReleaseShipsJavaPack` makes the first use `jk new`; `TestProgressDialShowsTheDaemonsProgress`,
`TestSessionProgressFollowsTheCommandsFlags`). `jk pack install`, `jk self update` and
`jk toolchain install` show their downloads through the same view.

**Every verb by audience (JK-94Y0M, branch `out-sweep`, 2026-12-08).** The verbs that run no job
print through their `tui.Console`: `Hint` (one `  note:` form, 78 columns, dropped by `-q`),
`Warn`, `Fail`, `Diagnostic` (the human gate a job's diagnostics pass), and under `-O jsonl` each
is a record on stdout (`message`, `hint`, `warning`, `error`, `diagnostic`) with stderr empty; a
usage error under `-O jsonl` is one `error` record (`args.App.UsageRecord`). Copy over 78 columns
was cut verb by verb (`AGENTS.md`, "Output: three audiences"); file lists of `jk agents` and
`jk import` and a complete graph answer's completeness line are `-v` only (agents keep them in
`-O jsonl` and MCP); `jk self update` and `jk pack install` end with their own line. Held by
`TestFlagDiscipline` (37 verbs under ten flag sets, in process), `TestFlagDisciplineHintsShow`,
`TestConsoleAudiences`, `TestUsageErrorRecord`, `TestRefusingDaemon`, `TestReleaseProgressSettles`
and e2e `TestOutputFlags` (15 verbs through the real binaries). Not done: the JVM's "Picked up
JAVA_TOOL_OPTIONS" line (JK-JC8XN: it needs the pack to mark the line, not the renderer); plain
output prints `!` for a failure and a warning alike.

**Output guardrails (JK-J3GSP, branch `out-guard`, 2026-12-09).** Goldens of real output through
the real binaries in ANSI (`JK_FORCE_ANSI`: chrome and colour, no live region, since the harness
has no terminal), plain and quiet (`e2e/golden_test.go`, `e2e/testdata/golden`): the Go
fixture's up-to-date, failing and warning builds, `jk test`, `jk tasks`, `jk code usages` and
`status`, `jk doctor`, `jk agents`, `jk wrapper`, usage errors; `jk new` and `jk pack list` with the
Java pack; `jk pack install`, `jk self update` and `-v`. The same runs' `-O jsonl` records are
asserted by field beside each golden (`jsonlRecords`), not pinned byte for byte (every added field
churned them). One scrub (`scrubOutput`) removes times, sizes, paths, ports, hashes, pids and
dates; a golden changes only with `-update-output-goldens`, a run that always fails and is refused
under CI. Members' settle lines print in the order they finish, so a golden names the members the
product fixes no order between (`anyOrder`: web builds and tests on lib's build, not lib's tests)
and holds their lines as a set, counters in place and names sorted.
`TestJavaQuietPassingBuild` builds a Java project with `[java.image]`, a test JDK, a lock written
and a loopback registry answering 429 with a one-second Retry-After that jkd waits out: ANSI and
plain print the Build line alone (beside the JVM's `Picked up JAVA_TOOL_OPTIONS` line, JK-JC8XN), `jk-results.md` and `-O jsonl` name the `java:test-jdk` diagnostic, the lock note and the
network note (the image is jk image's and is said nowhere). `cmd/jk`'s `TestNoRawHumanOutput`
fails on a write to a stream past `tui.Console` outside `rawWrites` (payloads and protocol streams,
each with its reason) and on `os.Stdout`/`os.Stderr` in the packages jk prints through;
`TestHumanCopyFitsAHint` measures every hint argument, result note and `…Note`/`…Hint` constant
in `cmd/` and `internal/` against 78 columns. Not done: goldens on Windows (paths and the
console differ); a real terminal (no pty in the harness); a 429 from a repository asked before
another fails the resolve rather than failing over (jkd's cooldown refusal stops the version-list
leg), so the scenario's 429 is one waited out.

**What holds a test step's peak over Maven's; check steps one at a time beside the tests** (branch
`test-heap`, worker w-heap, 2026-12-03; tickets JK-47RXW, JK-EGXNS; `docs/design/leases.md` section 17,
`e2e/BENCH.md` "Branch `test-heap`"). The session series' test peaks over Maven's read again as
process trees (the series now traces each step and takes variables for the jk arm): none is the
learned heap (gson's and petclinic's JVMs start at its 256 MiB floor, commons-io and guava set their
own). commons-io's `body-edit-test` (1,878 against 1,438 MiB) was its three imported lint tools at
once beside the test JVMs; an action's cost may now name locks (`protocol.Cost.Locks`, the
scheduler's named mutexes, not keyed), and the Java pack's check steps take one where the verb
runs the member's tests, so the tools run in turn off the critical path: commons-io `body-edit-test` 1,885-1,947 → 1,298-1,323 MiB over three
alternated pairs at 0.1-0.8 s more of a 127 s wall (inside the spread). gson's
`test` is the host compiling six members' tests (1.0 GiB resident: heap 536 committed, metaspace
142, code 88), which Maven's `package` compiled; petclinic is no longer over. Not kept: the host at
`GCTimeRatio=4` (gson about 90 MiB lower at equal walls, but branch `hostmem`'s cold-wall cost on
jk's tree), the serial collector for test JVMs (10-30 MiB a JVM, no peak moved). Tests:
`TestJavaLintBesideTests`, `TestNodeCarriesCostLocks`.

**The last two templates pass: the plugin SDK's POM and the pack's conditional dependencies
(branch `template-bugs`, JK-SKECW, JK-HFEDQ, 2026-12-03).** `java/plugin`: jk's test runner starts
the test JVM through the SDK's `PluginMain`, which the tests' class path supplies when the module
depends on the SDK; the published jk-plugin-sdk 0.70.0 and 0.70.1 POMs declare jk-host twice
(compile, then test scope from the tree's `fixtures = true` edge), Maven and jk keep the last, so
jk-host was not on a plugin project's class path. `jk-dist sdk` now drops a staged POM's
test-scoped edges and refuses one declaring a coordinate twice or lacking a compile edge onto
jk-host at the release's version (`internal/release/dist/sdk.go`, `TestStageSDKPOMKeepsTheHostEdge`);
the tree's POM writer skips a sibling's fixtures edge and any repeat of an edge
(`PublishablePom`, `PublishablePomTest`); the template pins jk-host beside the SDK (needed while
the SDK it names is 0.70.0 or 0.70.1); `TestJavaThirdPartyPlugin` stages the tree's SDK as
`jk-dist sdk` does and its plugin names only the SDK and has a test (the release rehearsal builds
the same plugin against the published SDK): with the 0.70.1 POM it fails with the template's
error. `kotlin/quarkus/hello`: the pack host's lock (`Resolutions`) never handed the solve the
plugins' `[contribute.resolution.conditional-dependencies]` rules, so `quarkus-rest-kotlin` and
`quarkus-vertx-kotlin` were never locked (the Java template has no conditional dependency to
miss); now it does (`ResolutionsTest`, `TestJavaQuarkusConditionalDependencies`, the smallest
project: quarkus-rest and quarkus-kotlin, no source), and a lock the earlier pack wrote gains the
rows on the next `jk build`. With the network both templates pass every step (8.3 s and 31.7 s,
load 4.7).

**What jk lock hands its solver (branch `solver-settings`, JK-XX1KM, 2026-12-03).** Audited every
input the Java jk's `LockPipeline` gives `LockOrchestrator` against the pack host's `Resolutions`;
five were missing, each confirmed by a fixture locked with jk 0.60.0 and the tree's pack, and now
passed at the shared layer (`MemberSolve`): the member's `[java.resolve]` policies (`platform`,
`unmapped`, `pom-repositories`: the pack solved at the defaults whatever the manifest said); the
compiler versions (`LockPipeline.toolVersions`, now shared: a floating `kotlin`
resolved to one release, a platform's Kotlin family moved to the compiler's, the lock's `kotlin` and
`scala` fields written; Spring Boot 3.5's BOM had left kotlin-reflect 1.9.25 beside the 2.4.21
stdlib); in a jkd workspace the root's `[java.repositories]` (with every member's, as the Java
jk's one solve joined them) and the root's `[java.resolve]` for the keys a member does not write;
and `jk update` floating from the lock it replaces, with the repositories' version lists asked
afresh (it solved afresh, and a transitive version could go down). Deliberately different or moot:
git and path dependencies (built since branch `tk-source-deps`, as included members), the JVM environment (only Android sets one;
refused), pins as floors (the import's probe), `--features`/`--platform`/`--sources` (no such
flags), the JDK level when no `java` is declared (the pack builds at its host's release), the
merged workspace solve (per member by design). Ten jk-examples scenarios lock alike on both but
ktor-petshop's two per-member rows (`e2e/BENCH.md`). Tests: `ResolutionsTest` (real solves over
fixture repositories), `TestJavaLockSolverSettings`.

**The critical chain keeps headroom** (branch `sched-chain`, worker w-sched, 2026-12-04; ticket
JK-V11NE; `docs/design/leases.md` section 18, `e2e/BENCH.md` "Branch `sched-chain`"). assertj's test
step was its core's test compile (30–31 s in the build, 18.5–19.1 s alone) then one 20 s test JVM:
slots are not cores, and a dozen members' compiles and suites ran beside the compile. The scheduler
orders ready steps by remaining chain in milliseconds (`sched.Job.Price`: the steps' remembered walls
of runs that did the work; the pack's `cost.weight` times its kind's rate for a step never run; a job
with neither orders as before), and a running or just-ready step whose chain is twice a waiting
step's keeps `Headroom` slots (jkd: half) from the steps far off its chain while their estimated work
fits beside it, one slot always left to them. The Java pack weighs compiles and suites by their
sources (`PH/Weights`). assertj 52.0 → 46.9 s warm, 55.5 → 46.6 s cold, session `test` 53.2 → 47.6 s
and `body-edit-test` 27.8 → 26.4 s (alternated pairs, the second quiet box), peaks level; gson,
commons-text level. Rebased on 5e21c5f9, seven alternated self-host pairs (the workstation): the cold
tree peak level, 2,089 → 2,030 MiB median (the ~200 MiB rise of two runs against three did not
recur; at most 17 compiles in the host at once on main, 12–13 here), the cold wall 36.3 → 36.8 s (a
loss, six of seven pairs); assertj on the workstation's 7 CPUs 34.2 → 32.5 s (five pairs). Tests:
`internal/sched/chain_test.go`,
`TestJavaActionsWeighTheirSources`.

**A test JVM's death by memory read from its own words too** (branch `oom-shape`, 2026-12-04; ticket
JK-PW64Q; `docs/design/leases.md` section 19). CI run 47423121881: a test JVM that kept its heap full
died starved ("OutOfMemoryError thrown from the UncaughtExceptionHandler in thread jk-test-runner")
without the heap mark (HotSpot never ran `OnOutOfMemoryError`: its report is not among the JVM's
lines), and the heap ladder, which read the mark alone, failed the step. The pack now reads each test
JVM's death from the mark, HotSpot's report and the JVM's own death lines (`PH/TestJvmEnd`): an
unmarked heap death climbs (said so), and Metaspace, direct buffer memory, native threads and the
array limit, which a larger heap does not cure (Metaspace had climbed four times), are named and not
climbed. Tests: `TestJvmEndTest`, `TestJavaTestHeapClimbsWithoutItsMark` (no mark by construction:
outputs under a `;` directory), `TestJavaTestMemoryAHeapDoesNotCure`; `TestJavaTestHeapIsLearned`
60 of 60 on 2 and 4 loaded CPUs (main 20 of 20; the CI death did not recur). Not proven: which allocation left the CI JVM unreported.

**Test sources exact during the first index** (branch `test-exact`, 2026-12-05; ticket JK-5DT3Z;
`e2e/BENCH.md` "Branch `test-exact`"). On `main` jk's test sources were exact 48–49 s after the first
graph question (the Java-only jk's first answer, 35.9 s after its 86 s cold build, covers them): the
background compile waited out the 8.3 s first index, then built the question's members with their
prerequisites' tests (62.7 s of javac over two actions) before the rest, though the answer's coverage
counts every syntactic file of its language, so it turned exact only with the last one. A question's
first index now names, once it has read the fact reports, the built members with code files no
report covers (`graphsvc.WithUncompiled`), and the compile starts then, in one build; the view adopts
it or cancels it. Beside the index, exact 39.5–41.6 s but **the first answer 8.7–8.8 → 10.7–11.2 s**
(JK-NCKGF). Traced: the pack host's JVM ran at 5 cores beside the index, 32.8 of its 52.5 CPU-s
C1/C2 compiler threads, and the index's threads, sharing 12 cores, did the same work 1.24× slower
(no shared JVM, lock, second read or disk; five busy loops alone cost main's index 1.2 s, one javac
action 1.2 s, the plan alone 0.15 s). So the build is now submitted when the question's request ends
(`testCompiles.releaseAfter`), in one build, without the idle wait. Alternated pairs (load 5.3–13.3):
the first answer 8.5–8.7 → 8.6–9.0 s (level; the one 9.0 a slow index with nothing beside it);
everything exact 47.2–48.2 → 44.9–46.5 s; tree peak level. **Not met**: exact about 40 s with the
first answer kept (that needs a compile beside the index at less CPU: the pack host's JIT is half of
every compile's CPU); the ticket's 45 s in two pairs of four; the question's members within 10 s
(JK-HZ4AQ); the tree at a cold build's peak. The question-first build's prerequisites' tests:
JK-D7NNS. Tests: `TestFirstIndexNamesUncompiledEarly`, `TestTestsCompileDuringTheFirstIndex`,
`TestTestsCompileEarlyDropped`, `TestTestsCompileEarlyWaitsForTheAnswer`,
`TestTestsCompileEarlyReleasedByTheView`.

**The pack host's JIT** (JK-PG2VW, branch `jit-cpu`, `e2e/BENCH.md`): javac built its own
processor-path loader in every task and loaded Error Prone and NullAway through it, so the host
loaded 251,000 classes and unloaded 240,000 over a self-host sequence and its C1/C2 threads were
147 of a cold build's 246 CPU-s. javac now loads through the pooled loader (`SharedProcessorPath`),
the build-end trim keeps one idle loader per path, and the host runs `-XX:CICompilerCount=4`.
A compile releasing its loader empties the static caches of the classes it defined (`PluginCaches`,
JK-97DAQ): Error Prone's kept the last compile, 370 MiB live in the host at rest after guava's session.
The idle loaders close at once when memory is wanted (`worker/trim` with `memoryWanted`: an
execution's processes short of the budget, a waiting lease for a busy host's room, memory pressure),
else at the 25 s settle (branch `loader-pressure`, `e2e/BENCH.md`).
Alternated pairs (load 5–13): cold 35.6–36.6 → 31.1–31.6 s (JIT 143–147 → 69–70 CPU-s), ABI edit
10.5 → 8.2–8.5 s, body 0.4 → 0.2–0.3 s, exact 45.9–49.0 → 38.6–38.7 s after the first question with
its answer level; host RSS at rest lower. Beside the index the first answer is still 10.4–11.0 s
(not free; it stays after the answer). Settled on branch `jit-peaks` (JK-DC12K, more alternated
pairs): the warm no-op's sample and assertj's test peak are noise (assertj 3,021–3,649 → 2,830–3,254
MiB, lower in 3 of 4). The 6-CPU ABI edit's peak is a real loss: medians 1,134 → 1,247 MiB, higher
in 6 of 8 pairs, with the edit 1.3–2.4 s faster. It comes from the three pooled loaders the build-end
trim keeps (one per processor path, ~5,000 classes, ~31 MB of metaspace and their compiled code) plus
G1's sizing. They go at the 25 s settle, and every peak stays below the Java-only jk's. Tiered
settings (C1 only, C2 only) lose wall time; an AOT cache wins 1.2–2.6 s cold but holds 5–34 MiB
more at rest and has no lifecycle (JK-NASZV). Neither is kept. Tests:
`a_plugin_class_outlives_its_compile_on_the_same_processor_path`,
`a_trim_keeps_the_latest_idle_loader_of_a_path_and_closes_the_others`, `TestJavaHostGivesHeapBack`.

**A base built on disk builds its segments four at a time** (JK-5DT3Z, branch `tests-exact`,
2026-12-06, `e2e/BENCH.md`). Measured on `main` first: test sources exact 39.1–41.5 s after the first
question (the ticket's 45 s met since `jit-cpu`), the Java-only jk's first answer 36.4 s after its
94.3 s cold build. Of jkd's 40 s, the refresh after the background compile's build was 4.2–4.5 s, a
whole base rebuilt on disk (`compactOnDisk`: the test reports turn ~3,000 of 6,845 files exact, past
an eighth of the base), as were every other refresh during the build, the wide rename's refresh
after its build-first (JK-7AGYB) and the first index's link: 4.8 of 6.1 CPU-s of it built the
segments one after another. `segment` changes nothing of the linker but its fact reader's cache, so
`compactOnDisk` now builds up to four at once, each with its own reader, kept in path order and
written and loaded one at a time (loading reads every page). Four alternated pairs (load 3.9–6.4):
the first answer 8.2–8.4 → 6.7–6.8 s (link 3.7–3.9 → 2.3 s), everything exact 37.5–37.8 →
33.6–34.7 s, jkd's peak level. The wide rename: its refresh 4.6–4.7 → 2.9–3.0 s, its wall 39.2–42.3
→ 38.6–41.0 s, within noise. Compiled beside the index the tests were exact at 28.1–28.5 s, but the
first answer 8.0–8.2 s against the kept arm's 6.8–6.9 (owner's call, JK-0XHQG). The tree's peak
while the tests turn exact was above a cold `build -S`'s (the host's javac on the tests and jkd's
graph). The owner retired that bar on 2026-12-10 (JK-SFS3G, branch `tk-tests-exact-bar`): the peak
is held to its own budget, `graph.tests-exact.tree-peak` at 3,290 MiB from a series of five runs
(1,971–2,632 MiB), which `TestJavaTestsExactCost` records and fails over. Beside it is the
like-for-like reference, a cold build that compiles the tests and runs none (2,303–2,592 MiB; the
host 2,218–2,504 there against 1,782–2,418 in the background compile). Not met: a question's
members within 10 s (JK-HZ4AQ). Tests:
`TestDiskBuildSegmentsAtOnce`, `TestDiskBuildMatchesHeap` (1–3 workers, `-race`).

**The build after a fresh home's first** (JK-54H8P, branch `replan`, 2026-12-07, `e2e/BENCH.md`).
At jk-examples' root the build right after a fresh home's first asked the Java pack's hosts again
for most workspaces (7.3–9.1 s), though nothing of theirs had changed. There were three causes: the
library registry appearing partway through (26 reads, 26 resolutions), package copies the store
hard-linked (26 resolutions) and the suite records a test run writes (32 plans). The registry now
only adds names the bundled catalog lacks and is reported by the reads that used it, with the content
they read (`PlanReads.digests`, judged by content rather than by write time); the host's kept member
answers hold that content too. A resolution's package copies are held by their digest. A member's
reads are inputs of the resolution and plan built on it. A replayed answer is compared without its
reads. A suite's plan reads a `.reach` file of the commands and hosts it started and its split,
each written only when it changes. Now 3.3–3.7 s: four workspaces with a real change of their own,
each starting a pack host the memory leases shed. The 2 s target is not met at the root; one
workspace is 0.1 s. Tests: `TestStampSetPackageCopiesByDigest`,
`TestPlanCacheLaterAnswersTakeTheMemberReads`, `TestPlanCacheKeepsAReadByTheContentItRead`,
`TestPlanCacheReplayLeavesTheReadsOut`, `TestJavaTestRunLeavesItsPlan`,
`TestJavaPlanCacheLibraryRegistry`, `LibraryRegistryTest`, `TestReadsTest`,
`JkBuildParserCatalogMemoTest`.

**A refactoring builds only what its scope consumes; three scoreboard losses re-measured** (branch
`scoreboard3`, 2026-12-08, JK-9A06T, JK-GAK9C, JK-5DT3Z, `e2e/BENCH.md`). `BuildRequest.MembersOnly`
keeps of a plan the named members' actions and those they consume (`pack.PlanRequest.Want`, a
reachability prune over the action graph); the refactor engine's builds of a member scope set it, so
the wide rename's build-first no longer compiles the tests of every dependency of the 16 members it
builds: 24.1–26.6 → 23.0–23.9 s in three alternated pairs, the rename 38.3–40.0 s proven against the
released Java-only jk 0.60.0's 37.1–42.8 s (its tree then fails to compile; `TestJavaRenameOldJk` now
takes that jk from a build home, `~/.jk` being the Go jk). The 35 s target is not met: 19 s of the
build-first is javac on `server/engine`'s 1,236 test files and the check build is 11 s. jkd with a
graph peaks at 330–343 MiB while the tests turn exact (live set 137 MB at the peak: a base rebuilt in
four segments, a refresh's parse, the reports' facts) and 246–262 MiB at a first index's end: the
200 MiB target needs a smaller live set through every refresh or the lower GC goal the owner declined
(JK-B5FPE). Test sources are exact 33.6–36.7 s after the first question; a question's members within
10 s cannot be met for `usages Hashing.sha256Hex(Path)`, whose `server/engine` tests take 19 s to
compile (JK-HZ4AQ). Tests: `TestKeepConsumed`, `TestRenameBuildsWhileIndexing`.

**jkd's memory with a graph, held to the owner's bar; the question's members first** (branch
`restate`, 2026-12-08/09, JK-GAK9C, JK-HZ4AQ, JK-5DT3Z, `e2e/BENCH.md` "Branch `restate`"). The owner
replaced "under 200 MiB at every instant" with: idle with a graph loaded under 150 MiB, a burst above
200 MiB under 15 s and under 350 MiB, within 20 MiB of the no-graph level once unloaded. The graph
benches (`TestJavaTestsExactCost`, `TestJavaRenameOnTree`, `TestSelfHostJavaTree` with a graph)
sample jkd at 5 Hz and record its peak, its seconds above 200 MiB and its idle level, held by
`e2e/perf-budgets.toml` and by the benches themselves; the self-host run's steps with a graph have
their own entries. Idle grew about 1 MiB/s for a minute after the last question (176–218 MiB): the
lease sampler read every process's stat on the host with fresh strings every two seconds per lease,
and that garbage faulted back the heap the idle pass had returned. `proc.LiveRSS.TreeRSS` now reads
`/proc` into reused memory (1 allocation a call, was 8,300): idle 122–126 MiB (tests-exact) and
136–145 (rename), flat; first answer and everything-exact level in alternated pairs. Bursts:
tests-exact 10–12 s over 200 MiB, peak 313–391 MiB (six runs of thirteen over 350, on both sides of
the change: the peak bar holds in the median only); rename 277–317 MiB, 6–8 s. A first question's
background compile now builds the members it touches first, as a later question's does (the view
that adopts the compile its first index started sets them; was one build of every member):
JK-HZ4AQ, the restated JK-5DT3Z item that replaces "exact within 10 s". Tests: `TestBursts`,
`TestTreeRSSReadsTheTreeWithoutGarbage`, `TestTestsCompileEarlyQuestionMembersFirst`.

**A hung test is cut at a bound from its history** (branch `tk-hung-test`, 2026-12-15, JK-X6BYE).
A Woodpecker bench agent's `jk test` waited 600.7 s for Go's default `-timeout` on an RPC test a
changed mock had hung; the fixture's hang took 602.4 s and was reported "test timed out after
10m0s at _testmain.go:48". jkd hands a test action's pack the member's container history
(`${testTimes}`: a `TestTimes` file of each container's remembered walls and whether it was cut
before it was ever timed); the pack finds and stops a hung test. The Go pack runs go test under
`jk gotest` (`internal/gopack/testwatch`): it passes the `-json` stream through as it is written
and follows each package from its `start` event, its bound `max(90 s, 5 x its slowest remembered
wall)`, 6 minutes when never timed, 24 when cut untimed. Past it, a `jk-cut` event names the
package's running tests and how long each ran, then SIGQUIT goes to that package's test binary (a
child of go test named `<elem>.test`; on Windows the binary is ended, no dump); go test reports the
package failed and runs the rest. When the binary cannot be told apart (two of one name, no
process table) the whole run is ended and every unfinished test reported. go test's arguments are
untouched: a first version passed the bound as `-timeout`, which go keys its test cache on, and a
refactoring's proof after an agent's first build replayed nothing. testjson reads the cut event
and the dump: each test still running is a `cut` case with how long it ran, the goroutine it is
blocked in and the `_test.go` line; jkd adds what its package took before (the walls the bound was
drawn from), and the message every channel shows ("hung: still running after 1m30s, cut at jk's
1m30s bound (example.com/hung/hang took at most 15ms before); blocked (chan receive) in rpc.(*Client).Call at client.go:321"). A cut is never cached
nor timed in the history, and ranks in no slowest list. A caller's `-timeout` (request or
`GOFLAGS`) is theirs and the run is not watched; go's own timeout panic is still read as a cut.
The Java pack's own hang watch (`TestWatch`, `[test] idle-timeout`) is unchanged. On the e2e
fixture (floor 2 s) a hang with no history ended its run in 12.2 s (8 s bound, compile included),
with history in 2.3 s. Tests: `TestHungTestIsCut`, `TestBound`, `TestWatchCutsAPackagePastItsBound`,
`TestWatchEndsWhatItCannotQuit`, `TestMainCutsAHungPackage`, `TestWatchCutsTheRunningTests`,
`TestTimeoutCutsTheRunningTests`, `TestCutCase`, `TestWriteTestTimes`, `TestCutCaseIsNotTimed`,
`TestTestStepWatch`.

**Path dependencies, through included members** (branch `tk-source-deps`, 2026-12-16; ticket
JK-TVY3F). `lib = { path = "../lib" }` in `[java.dependencies]` was warned and skipped (the class
it named failed to compile). The core gained one neutral concept: an *included member*, a project
outside the workspace that a member builds from source. The pack's member/read answers
`includes` (`protocol.Include`: a name and an absolute directory); `pack.Manager.Plan` stops after
the reads with `PlanError.Includes`; the pipeline loads each directory as a workspace of its own and
adds its members to a copy of the workspace (`workspace.Include`: ids `@<name>` and
`@<name>/<id>`, `Member.From`, read with their own root's tables, the fingerprint and the lock's
inputs covering their manifests), keeps it for the next jobs, and plans again; `IDs()` leaves them
out of every default selection, and the plan's `Want` keeps of their actions only what the
workspace's own members consume (`wantOwn`: a consumer's `jk test` compiles `@lib` and never
tests it). The Java pack turns the path edge onto the listed member into a workspace edge
(`SourceDeps`), so everything a sibling has follows: classes by interface, its dependencies in the
consumer's solve, its coordinate served, its own lock section; it refuses a missing directory, one
without a `jk.toml` and a path onto a member, and reports the target's manifest among its reads.
Outputs go under the consumer's output tree (`target/@lib`), never into the project. The included
project's own `jk-lock.toml` is ignored by design: it resolves in the consumer's solve and is
pinned in the consumer's lock (`"@lib"`), which alone reproduces the build. Not done: a Maven or
Gradle build as the target. Tests: `TestJavaPathDependency` (e2e: built, cached, edit reaches the consumer, tests
not run, gone and member paths refused), `TestInclude`, `TestWantOwn`, `TestNewIncludes`,
`SourceDepsTest`.

**Git dependencies** (branch `tk-source-deps`, 2026-12-16). `lib = { git = "<url>", tag | branch |
rev, path }` was warned and skipped. An include may now name a git repository instead of a
directory (`protocol.Include` `git`, `ref` as `tag:`/`branch:`/`rev:`, `path`); the pipeline
fetches it before including it (`sourceFetch`, `internal/gitsrc`): the system git, with
`GIT_CONFIG_NOSYSTEM`, `GIT_CONFIG_GLOBAL=/dev/null`, `GIT_TERMINAL_PROMPT=0` and the caller's
`GIT_*` dropped, into a bare mirror per URL (fetches with `fsckObjects`; a `rev` no ref reaches
fetched by id) and a tree per commit under `<home>/cache/git`, written from `ls-tree` and `cat-file
--batch` (no attributes, filters or hooks), its entries refused when one would leave the tree
(absolute or climbing paths, `.git`, backslashes, case collisions, a file or link under another,
links out by text or when followed; on Windows a link is a file of its target), recorded with each
file's blob id and stamp, and checked on every use (`manifest.verify`: an edit, addition or removal
fails naming the commit; a deleted tree is laid down again). A URL with a credential is refused
before anything runs and never repeated; `path` is cleaned with either separator and kept inside. The lock gained core-owned `[[source]]` rows (name, git, ref, path,
commit, tree): a build uses the pin, resolves the reference only when there is none, and `jk
update` resolves it again (`jk update <name>` that one); `jk lock` of every member writes only the
pins used. A pinned commit already fetched builds offline and with the repository gone; a tree id
that differs from the pin's fails. Unlike a path include, a git include is not kept in the cached
workspace: every job includes it again from the lock's pin, which is what lets `jk update` move it.
Not done: submodules (a warning names each when the commit is pinned), `verify-signed` (refused), shallow fetches (the mirror holds every branch and
tag), the fetch as a scheduled action with progress (it runs inline in planning, before the plan
is shown). Tests: `TestJavaGitDependency` (e2e: a `file://` repository, pinned, kept on the moved
branch, moved by `jk update`, frozen with the repository gone, a missing tag, the cache's tree
edited), `TestJavaGitDependencyRefusesACredential`, `TestCheckoutRefusesAHostileTree`,
`TestLayEntriesRefuses`, `TestCheckoutIsTheTreeAsCommitted`, `TestCheckoutNoticesAChangedTree`,
`TestCheckoutConcurrent`, `TestResolveARevNoRefReaches`, `TestSourceFetch`,
`TestSourcePins`, `TestLockSources`, `internal/gitsrc` tests, `SourceDepsTest`.

**Composite builds** (branch `tk-source-deps`, 2026-12-16). `[java.includes] <name> = "<dir>"` (a
member's own or its root's; the translation to jk's model drops it) asks for another workspace as
an include; once its members are listed (`@<name>/<id>`), the pack reads each one's coordinate
from its manifest and its root's (`[java] group`, `name`, `version`) and turns every dependency of
the member on that `group:artifact` into a workspace edge onto it (`SourceDeps.composite`). The
whole graph is substituted: every coordinate an include provides is served in the member's solve
(`Resolutions.siblingModules`), and one the solved lock's rows reach through a published artifact
makes the included member a sibling of the member (`Members.reach`), which resolves again
(`Resolutions.reached`), frozen or not. A
version written that is not the source's is a warning naming both; one coordinate served by two
included members is an error. The core needed nothing new beyond a guard: an include asked for
again once included (a workspace whose root is no member) fails instead of planning in a loop.
Not done: two included members of one name (the pack's sibling lookup is by name); a member reached
only transitively is not in member/read's `dependsOn` (its actions are pulled in by the inputs).
Tests: `TestJavaCompositeBuild` (e2e: built from source, tests not run, the version difference
stated, the lock's `@platform/lib` section and no published row, a missing directory),
`TestJavaCompositeBuildWholeGraph` (reached only through a published artifact; a workspace, both
orders; frozen), `SourceDepsTest`, `ManifestTranslationTest`.

## 9. Risks

| Risk | Guard |
|---|---|
| Java regresses while the core moves | Scoreboard and agent bench at every gate; each cutover is one subsystem |
| The pack contract fits Java only | Go pack (phase 3) and Node pack (phase 5) land before the 1.0 freeze; three packs at three depths |
| Go daemon is not actually lighter | Measured in phase 0, before anything depends on it |
| The Java host is still a large resident JVM | It starts on demand and exits when idle; its heap no longer holds the journal, cache index, HTTP or graph |
| Pure-Go tree-sitter is immature | Spike in phase 0; cgo or wasm as fallbacks; the syntactic tier is behind one interface |
| TypeScript 7 cannot be embedded | Confirmed (2026-11-29): not linkable; its API process driven from the Node pack host, `docs/design/typescript.md` |
| `GOCACHEPROG` status. It was experimental in Go 1.24; stable in 1.25 is *(unverified)* | Confirm against the release notes at the start of phase 3 |
| 1.0 slips while Maven-shop adoption work waits | Inner-loop Java work continues in the Java pack throughout; only core-touching work must take the neutral form |
| Second-system effect | The target design is frozen at phase 0 and changed only by a measured finding |

**The release flow: the Java pack on first use, one version, the SDK, tap and bucket** (branch
`relflow`, 2026-12-01; JK-APNVS, JK-AK562, JK-Y282H). A pack's `dist.toml` names a payload: the Java
pack's `lib/`, `plugins/` and `guards/` are one archive per release (`jk-pack-java-<v>.tar.gz`,
107 MB, in `SHA256SUMS`), the platform archives keep the stub with `payload.json` pinning its
digest (25–29 MB, were 132–139). jkd runs such a pack from `<home>/pack-payloads/<pack>/<v>`,
fetched the first time its host starts (the job's notes say so), resumed when cut, verified before
unpacking by the self-update's extractor, renamed into place, one install at a time
(`internal/release/packpayload.go`, `pack.Config.PackDir`); `jk pack list|install [--from]`,
`install.sh --with-java`, `install.ps1` `JK_INSTALL_WITH=java`; `jk self update` fetches the new
version's when the home used the old one and prunes the rest; a checkout's pack never fetches.
`packs/java/jvm/jk.toml` is 0.70.0 (`TestOneVersion` holds pack host, guard pins, notes and the
plugin fixture to it); `jk-dist sdk` stages `jk-host` and `jk-plugin-sdk` for jumpkick.build/repo
and `jk-repo-<v>.sha256` joins the signed release (`upload-repo.sh`); `jk-dist verify` checks each
stub's pin; `scripts/release/rehearse.sh` (was `dry-run.sh`) runs the runbook's steps 8–15 against
a local site (`docs/design/release.md`, the runbook and the pre-tag checklist). Tests:
`TestPackPayload*`, `TestBuildPayload`, `TestStageSDK`,
`TestReleasePipeline` (a payload pack through `jk pack install` and both installers),
`TestReleaseShipsJavaPack` (slow: a Java build through a first-use fetch). A release binary
records the packs it ships (`release.Packs`, stamped by `jk-dist`): a table named for one the home
lacks says the pack is not installed and `jk self update <v>`; one put in the home after the daemon
started says `jk daemon restart`, and `jk pack install` restarts a daemon without it
(`TestReleaseNamesAPackTheHomeLacks`, `TestPackInstalledWhileTheDaemonRuns`). Not done: the tap and
bucket repositories, the SDK on Central, everything the runbook lists under "What only the real
release proves".

**A member takes the root's workspace facts** (branch `migrate-rest`, worker w-migrate,
2026-12-03; ticket JK-5JBTY). Besides version, group, the language versions, the catalog, BOMs and
managed pins, a member of a workspace in jkd's format takes, by the Java jk's rules
(`WorkspaceLoader`), the root's profiles (so `jk test -p ci`, which jkd checks against the root,
reaches a member that declares none), `[test.suites.<n>]`, `[publish]` with `[java.publish]`
(`skip` excepted), the `[java.image]` registry facts and `[env] scope` (`RootInheritance`, read from
the root's `jk.toml`). jkd refuses the Java jk's `[env] strict`.
Tests: `MembersTest` (one per key), `TestJavaMembersTakeTheRootsProfilesAndSuites`, `TestRewrite`.

**No backwards compatibility before 1.0** (branch `compat-purge`, JK-8X21J, 2026-12-06;
`AGENTS.md`). Removed: `jk migrate` and the recognition of jk 0.60's manifests and locks
(`internal/workspace/legacy.go`, `JK_LEGACY_LOCK`, the lock's set-aside and adopt path in jkd and
the Java pack, `pack.json` `"migrate"`, `docs/user/java/migrating.md`); `internal/oldhome`, `jk
storage --remove-old` and the first start's move of the Java jk's action records; the starter
guard packs of earlier releases (`packs/java/guards/released.txt`, the rewriter's guard pins,
`TestStarterPacksRecorded`): a starter pack pinned at another version is refused, naming the pin
to write and `jk lock`; the rehearsal's check that an older release's project keeps working (it
now proves install, update and rollback, and a project the new release makes); the earlier
client's command words (`jk engine`, `jk inspect`, `--rebuild`, `jk jdk del`, hidden option
aliases); the agents setup's removal of an older jk's every-verb rule; the pack contract's
fallbacks (`pack/2`, required both ways; `packageSystems`, `softPin`, member/read's `packages`,
`worker/execute`'s `durationMs`, `peakRssBytes` and `errors` gone); plugin trust by group prefix;
the singular `resourceRoot` of a resources action. An earlier jk's `jk-lock.toml` is a foreign lock
(a build warns, `jk lock` replaces it). Branch `compat-purge2` took the rest: the Java pack's
jk-workspace mode (a root holding the Java jk's `jk-lock.toml` read as jk's own, with its sidecar
POMs, worker jars and fat-jar SBOM), so the self-host test and the benches over jk's tree lock their
copy with this jk's `jk lock` (JK-HHV06); the Java-only jk's compatibility code in `packs/java/jvm`
the pack can reach (retired engine layouts and verbs, the store layout marker, plugin trust by name
or group, the retired templates clone; JK-YCQX2); and the word "engine" for jkd (`X-Jk-Daemon-Epoch`,
the dashboard, the MCP relay, the skill topic; JK-EYWCX). Branch `rewriter` took the manifest
rewriter (below). For the next release's notes: delete `~/.jk` (an earlier
jk's leftovers are no longer listed or removed), run `jk lock` where a lock was written by jk 0.60
or earlier, pin starter guard packs at the new version in `jk-guards.toml` and run `jk lock`,
rewrite a jk 0.60 `jk.toml` by hand or import the project again (`jk import`), and install the
Java pack the release ships (a pack built before speaks `pack/1` and is refused).

**`jk new` and `jk import` write the format (branch `rewriter`, JK-KX7BZ, 2026-12-06).** The Java
pack wrote the Java-only jk's flat `jk.toml` from its templates and its importer and then ran its Go
rewriter over every file; both now write the format in one step and the rewriter is gone from what
jk ships (`packs/java/cmd/jk-manifest-rewrite`, `packs/java/manifest`, the pack's `bin/`, the
release's `go-commands` in a pack's `dist.toml`, which only it used, and its Windows signing:
six executables now). The 36 template manifests are in the format;
jk's importer renders it (`JkBuildRenderer`: the identity at the top level, `[java]` and its
sub-tables, `[test]`/`[java.test]`, `[publish]`/`[java.publish]`, `[format]`/`[java.format]` and
`[profiles.<n>.java]` split, `[workspace] members`, `[workspace.java.dependencies]`), and decides
what the rewriter decided after it: a module whose node build is all it has is the node pack's
(`pack = "node"`, `[node]`), a JVM root's side-by-side front end becomes a member of its own
(`FrontEndManifests`); its report rows name the tables as written (`became [java.lint]`). A
template made as a workspace member drops its inherited identity from the format directly
(`MemberScaffold`).
`TestJavaNewEveryTemplate` reads every manifest `jk new` wrote with the core's loader. Measured in
`e2e/BENCH.md` ("jk new and jk import without the rewriter").

---

## 10. Open, with defaults (none blocks phase 0)

1. **Names.** `jkd` for the daemon, "pack" / "pack host" / "worker" for the rest. Default: adopt.
2. **One binary or two.** Decided (2026-12-10): one executable, `jk`; the daemon and the Go cache
   helper are roles it takes by its arguments (`jk daemon run`, `jk gocacheprog`).
3. **The IntelliJ and VS Code clients.** Default: both move to the client contract (VS Code over
   HTTP + SSE, generated types) in phase 1.
4. **Dojo.** Its records should take the phase 0 neutral header before Stage 1 stores anything.
5. **Board.** JK-H9F30 needs its non-goals rewritten and a child epic per phase. Not filed yet.

---

## Sources checked today

- TypeScript 7.0's programmatic API (exported only as `typescript/unstable/*`, read in its package on 2026-12-12), 7.1 beta making it `typescript/sync`: [TypeScript 7.0 announcement](https://devblogs.microsoft.com/typescript/announcing-typescript-7-0/), [InfoQ on 7.1 beta](https://infoq.com/news/2026/11/typescript-7-1-beta)
- Pure-Go tree-sitter runtime: [gotreesitter](https://pkg.go.dev/github.com/odvcencio/gotreesitter)
- `GOCACHEPROG`: [cmd/go cacheprog](https://pkg.go.dev/cmd/go/internal/cacheprog), [Go 1.24 release notes](https://go.dev/doc/go1.24)
- AsyncAPI Go generators and custom transports: [go-asyncapi](https://bdragon300.github.io/go-asyncapi/features), [asyncapi-codegen](https://github.com/lerenn/asyncapi-codegen)
