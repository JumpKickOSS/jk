# jk protocol contracts

Three contracts, one framing. Every connection carries newline-delimited JSON-RPC 2.0: one JSON
object per line, no batches (as MCP's stdio transport). The runtime is `internal/rpc`; this
directory is the definition.

| Contract | Between | Transport | Methods |
|---|---|---|---|
| client | `jk`, `jkx`, editors, web UI ↔ `jkd` | Unix socket (loopback TCP + token on Windows); the same messages over HTTP + SSE | 24 and `$/cancel` |
| pack | `jkd` ↔ pack host | two files of its own, named by `JK_PROTOCOL_IN` and `JK_PROTOCOL_OUT` | 12 and `$/cancel` |
| worker | `jkd` ↔ worker | the same | 6 and `$/cancel` |

The pack and worker contracts carry a version, `pack/4` (`protocol.ContractVersion`), in both
handshakes (`DescribeParams.contract`, `Descriptor.contract`, `WorkerHelloParams.contract`,
`WorkerHelloResult.contract`), and jkd refuses a host or worker that answers another version, or
none, naming both. Before 1.0 jkd and the packs it ships change together: a change that is more
than an added optional field, method or event type moves the version, and nothing reads the
version before it. A pack written in Go uses
`packsdk` (framing, `$/cancel`, the version, the methods list, worker reports); every pack is
checked by `internal/pack/packtest`; `docs/writing-a-pack.md` walks through one.

| Path | What |
|---|---|
| `schema/*.schema.json` | JSON Schema 2020-12, one file per message family (the definition) |
| `schema/client-output.schema.json` | The lines `jk -O jsonl` prints: a job's events under the envelope (`schema`, `ts`, `type`), and each record of the client's own by its type. Generated from the client's Go types (`go test ./cmd/jk -run TestClientOutputSchema -update-client-output`); not a message of the protocol. `validate.Line` checks a line against it, as every test of `cmd/jk` and `e2e` that reads one does |
| `*.go` | Go types for every message (package `protocol`) and the method registry `Methods`. The package imports only the standard library and `protocol/schema`, so speaking the protocol costs a binary no schema library and no graph model |
| `schema/schema.go` | Package `protocol/schema`: the embedded schema files, a dependency-free leaf |
| `validate/` | Package `protocol/validate`: `Validator` over the schemas (the JSON Schema library lives here only) |
| `graphwire/` | Package `protocol/graphwire`: `graph/extract`'s fragments decoded into, and encoded from, `internal/graph`'s model |
| `asyncapi.json` | AsyncAPI 3.0 document over the registry and schemas, for reading. Generated: `go run ./protocol/cmd/asyncapi` (which also refreshes `schema/graph-fragment.schema.json` from `internal/graph`) |
| `conformance/*.jsonl` | Recorded transcripts every implementation replays; format in `conformance/doc.go` |
| `SPIKE-jsonrpc-envelope.md` | The D7 measurement: cost of the JSON-RPC envelope on the event stream |

Tests prove: every schema compiles; every method's example params and result satisfy their schema
and round-trip through the Go type; Go struct fields and schema properties match one for one (and
no required property is `omitempty` in Go); every exported Go message type is reached by an
example; the envelope's error codes are exactly `internal/rpc`'s; the AsyncAPI document is current
and its references resolve; every transcript replays (schemas, senders, request/response pairing,
event ordering).

## Schema files

| File | Family |
|---|---|
| `envelope` | JSON-RPC request, notification, response, error object, error codes, `$/cancel` |
| `common` | Pack names and sections, toolchain token, step kind, member, digest, platform, location, diagnostic, the neutral test model, package refs |
| `client-session` | `hello`, `ping`, `daemon/status`, `daemon/shutdown`, `daemon/progress` |
| `client-job` | `job/submit` (with the neutral `BuildRequest`), `job/attach`, `job/cancel`, `job/suspend`, `job/resume`, `JobOutcome` |
| `client-events` | `job/event`: the build event stream (25 event types) |
| `client-project` | `project/info` |
| `client-prompt` | `env/ask` (daemon asks the client) |
| `client-history` | `history/list`, `history/get`, `history/details`, `history/last`, `tests/flaky`, `tests/slowest`, `steps/slowest`: the journal's queries |
| `client-graph` | `graph/usages`, `graph/find`, `graph/outline`, `graph/impact`, `graph/status`: the code graph's questions |
| `pack-describe` | `pack/describe` and the descriptor (with each toolchain kind described as data: `ToolchainKindDecl` and its parts), `pack/event`, `workspace/hold`, `pack/shutdown` |
| `pack-toolchain` | `toolchain/discover`, `toolchain/inspect`, `toolchain/select`, `toolchain/catalog`, the `Download` and its `Signature`, the lock's `ToolchainPin` |
| `pack-resolve` | `member/read`, `workspace/members`, `deps/resolve` |
| `pack-plan` | `plan/actions` and the action model |
| `pack-test` | `test/collect` |
| `pack-graph` | `graph/extract` |
| `graph-fragment` | One extractor's facts for one file or compilation unit. A byte-identical copy of `internal/graph/fragment.schema.json` (the source; a test holds the copy to it, `go run ./protocol/cmd/asyncapi` rewrites it); in `ExtractResult` each fragment travels as raw JSON; `protocol/graphwire` decodes it into `graph.Fragment` (validating it) |
| `worker` | worker launch spec, `worker/hello`, `worker/execute`, `worker/event`, `worker/report`, `worker/trim`, `worker/shutdown`, and `ReportLine` (a line of the neutral `jk:jsonl` report format) |

## Methods

Direction is sender → receiver. "req" expects a response; "notif" does not.

### Client contract

| Method | Direction | Kind | What |
|---|---|---|---|
| `hello` | client → jkd | req | First on every connection (anything earlier is `invalid-request`): client version, purpose (`connect` or `probe`), capabilities. A `connect` from a different version is answered `version-skew` (with `data.daemonVersion`); a `probe` is always answered, and a probe connection may then call only `ping`, `daemon/status` and `daemon/shutdown` (others: `unsupported`) |
| `ping` | either | req | Liveness; empty result |
| `daemon/status` | client → jkd | req | Vitals, memory budget and leases, jobs, pack hosts, workers, endpoints |
| `daemon/shutdown` | client → jkd | req | `drain` (finish running jobs, refuse new) or `now`; optional deadline; optional wait-until-drained. Before it answers, the daemon stops listening and releases its election, so a successor can start while it drains |
| `daemon/progress` | jkd → client | notif | While jkd serves a request that is not a job (`project/new`, `toolchains/install`, a dependency question) and fetches something on its behalf (a pack's files on first use, a runtime for a pack's host, a toolchain): the task's id and title, its phase (`download`, `verify`, `unpack`, `done`, `failed`), bytes done of total, and a detail (where from, where installed, why it failed). A job carries the same as `downloads` rows and `note` events. `jk` draws it as a progress row on a terminal, terse `jk:` milestones on plain output, a `download` record on `-O jsonl` |
| `job/submit` | client → jkd | req | Start a job. Held open until the job settles; every `job/event` of the job precedes the response, which is the `JobOutcome`. `detach` answers at once |
| `job/attach` | client → jkd | req | Stream an existing job's events (from `fromSeq`) to this connection, then its outcome |
| `job/cancel` | client → jkd | req | Cancel by job id, or every live job under a dir. Idempotent: unknown is `cancelled: false`, not an error |
| `job/suspend` | client → jkd | req | Ctrl-Z: stop a job's processes; its countdown stands still |
| `job/resume` | client → jkd | req | `fg` |
| `job/event` | jkd → client | notif | One event of a job's stream |
| `project/info` | client → jkd | req | The parsed project: neutral fields plus per-pack sections |
| `history/list` | client → jkd | req | Runs newest first, a page at a time (`next` cursor), filtered by `dir` (any directory inside a workspace), `under`, verb, status, state, trigger, session, origin, `since`/`until`, `failed`, `skipNoop`. Each row is the head of a record |
| `history/get` | client → jkd | req | One run's record exactly as the journal writes it (phases, members and steps with walls, diagnostics, test totals), by `dir` + `build`, or by daemon `job` id. An unknown run is `unknown-job` |
| `history/details` | client → jkd | req | A page of a run's details transcript from its newest end: event types (default diagnostics and step results, `*` for all), `tail`, `next` cursor, `maxBytes`; events stay raw job events |
| `history/last` | client → jkd | req | The newest settled run of a workspace matching a filter (the last result); no `run` when there is none |
| `tests/flaky` | client → jkd | req | Tests whose recent runs disagree (passed on a rerun, or flipped twice), with their outcome marks |
| `tests/slowest` | client → jkd | req | Tests (or containers) ranked by the median of their recent walls. Separate from `steps/slowest` because the params differ (`containers`, defaults) and each result is a closed, typed list rather than a union picked by a `what` field |
| `steps/slowest` | client → jkd | req | Steps ranked by the median of their recent walls that did work |
| `graph/usages` | client → jkd | req | Every use of a symbol or anchor (`Type.method`, a symbol id, `env:NAME`, `file:<path>`): targets, sites with grades, tally, coverage, an honest `complete`, and the rendered answer (`text`) cut to a token budget. The graph is refreshed first, and the answer never waits long for the exact tier: every graph answer says which tier it rests on (`tier`: exact, mixed, syntactic), the exact passes still running (`passes`) and when asking again should give the type-checked answer (`askAgainMs`), and its `note` says the same in one line |
| `graph/find` | client → jkd | req | Declarations (and, without kinds, anchors) whose name matches a glob |
| `graph/outline` | client → jkd | req | A file's declarations, nested, and the anchors it names |
| `graph/impact` | client → jkd | req | Everything that depends, transitively, on symbols or files, with hops and the best path's grade |
| `graph/status` | client → jkd | req | The workspace's graph: none or ready, files by tier, nodes, edges, members' exact tier and pending pass, the tier a question would get now, last index and refresh (`refresh` brings it up to date first, waiting for the exact passes) |
| `env/ask` | jkd → client | req | A job's process read environment variables the request did not carry; the submitting client answers from its environment |
| `$/cancel` | either | notif | Cancel the request with this id (the caller's context ended) |

### Pack contract

| Method | Direction | Kind | What |
|---|---|---|---|
| `pack/describe` | jkd → pack | req | First on the pipe, with jkd's contract version. Descriptor: the host's contract version, depth (own, intercept, delegate, observe: what its actions may do), manifest table read (its toolchain kind and keys), native files recognised (truth/lock/import/marker/workspace), toolchain kinds (each described completely: level rule, identity template, channels, vendors, discovery, inspection, activation, catalog), resolution mode (own/lock-adapter/none), step kinds, worker launch specs, optional methods served, graph tiers |
| `toolchain/discover` | jkd → pack | req | Where installs of a kind may live (globs, env vars, executables on PATH) |
| `toolchain/inspect` | jkd → pack | req | Identify installs: home → `toolchain:<kind>:<identity>`, version, vendor, features |
| `toolchain/select` | jkd → pack | req | A member's request and the lock's `ToolchainPin` → a pin: an installed home, or a download (url, a digest or a checksum file with an optional Ed25519 signature, archive layout) that jkd fetches and verifies; `exact` when only that identity may build |
| `toolchain/catalog` | jkd → pack | req | For a kind whose catalog says `fromPack`: its downloadable builds as jkd's catalog entries, translated by the pack from an upstream feed (the Java pack: the JetBrains JDK feed). An entry's `realm` names the login its archive is asked for with, at the archive's own origin only. jkd asks at most once per TTL, sooner when a file `reads` lists changed, keeps the answer on disk, and selects from it itself |
| `member/read` | jkd → pack | req | The workspace's `root` (as every request about a workspace), a member's core fields (`name`, `version`, `description`: core keys, never among the tables), its manifest tables (parsed by jkd), the same tables of the workspace root (`rootTables`, for inheritance: the member's own key wins), native files, and every member of the workspace (`workspace`: id, name, dir, packs, so a pack can name siblings) → name, version, member deps, toolchain requests, declared packages, its project section, diagnostics (which may name a manifest key instead of a location) |
| `deps/resolve` | jkd → pack | req | `frozen` / `lock` / `update` (below): resolved packages (with file digests and where to fetch them) and the pack's own lock section, which jkd stores without reading. With `early` (lock mode, online, a pack declaring an early step kind whose `verbs`, when given, name the plan's verb): each member's early resolution is kept as soon as it is decided, its packages fetched and verified first, and said with a `pack/event` of type `early` (`docs/design/early.md`); `early` is not part of the request's identity. With `builds` (a plan follows) a resolution this machine cannot build from is an error in every mode; a lock section beside an error is whole, and jkd writes it though the request fails |
| `fetch/get` | pack → jkd | req | A document a resolution reads (an index, metadata, a manifest, a file a lock records), by URL and `realm`: jkd fetches it under its credentials (as for package files), proxies and the job's offline setting, writes it under the pack's cache directory and answers the path, or `notFound` (404, 410). Offered when `pack/describe` says `fetch`; the pack never handles a secret; `signed` are the headers of a request the pack signed itself (an object store), sent as they are and never with a login or past a redirect. A registry's refusal is an error whose `data` holds its HTTP `status` (and the store's own `code`, of a signed request) |
| `fetch/put` | pack → jkd | req | Upload a file (an artifact, a signature, a checksum) to `url`, under jkd's login for `realm`, its proxies and the job's offline setting; jkd tries a failure again, and answers the registry's `status` for the pack to judge (401 and 403 are errors). `signed` are the headers of a PUT the pack signed itself, the condition it holds under included: sent once, with no login and past no redirect, every answer the result, a refusal with the store's `code` and nothing more of what it said |
| `creds/login` | pack → jkd | req | The login jkd sends the registry at `url` under `realm`, for a client of the pack's that opens it while the pack plans (a step asks `worker/logins`). jkd alone reads its login store; a login it holds and may not use is an error naming the file |
| `creds/forge` | pack → jkd | req | The token jkd holds for a git forge (`forge`, `host`), for a package registry the forge runs: the job's environment, the forge's command, `jk auth login` |
| `job/env` | pack → jkd | req | Variables, by name, of the environment of the job the pack's request or execution serves; `unknown` when jkd holds none for it |
| `plan/actions` | jkd → pack | req | Members + request → actions (below). The pack never runs anything here. With `early`: planned from the members' early resolutions while the resolve runs, only the actions of early step kinds, keyed as the final plan keys them; never a resolve, a member without an early resolution refused; no diagnostic shown. For `image`, the answer's `images` describe container images (base, layers, entrypoint) and jkd builds them (`docs/design/images.md`) |
| `test/collect` | jkd → pack | req | An action's declared reports in the pack's own formats (compiler messages, lint findings, test results; `Action.reports`) → diagnostics and the neutral test model; called after the action ends, success or failure, once per format, and again on a cache hit. After a run, `uncacheable` in the answer keeps that run's result out of the cache (the tool the action ran declined to reuse its own answer, say); a report that cannot be collected does the same. A report in the neutral `jk:jsonl` format needs none: jkd reads it itself |
| `graph/extract` | jkd → pack | req | Graph fact fragments for files, per tier (syntactic, exact): `internal/graph`'s fragment model, SCIP-shaped symbol ids, byte-column spans |
| `pack/event` | pack → jkd | notif | Progress / label / output / diagnostic of a request that passed a `token`; `early` (a member and its early resolution's packages) on a `deps/resolve` that asked for it |
| `workspace/hold` | jkd → pack | notif | A workspace the host serves is `held`, or no longer; sent to a pack whose `methods` list it. A job, a plan or a question holds its workspace from before its first request until it ends, and the host keeps what it was told of a held workspace (the members read, their resolution) however many others it serves meanwhile |
| `pack/shutdown` | jkd → pack | req | Finish, answer, exit |
| `$/cancel` | either | notif | Cancel a request |

### Worker contract

A pool's launch spec (in the descriptor) names its argv, the toolchain kind `${toolchain}` refers
to, and optionally `toolchainRequest`: the level the worker process itself needs. Without it a
worker runs on the toolchain the action names (workers are keyed by that identity); with it, on an
install of the kind satisfying the request, found as a pack host's is, so a JVM worker built for 25
compiles a member at 17 with `--release` while the action stays keyed by the member's JDK.

A host and a worker keep what they keep outside a workspace under the homes jkd starts them with:
`JK_HOME`, the jk home the daemon serves, and the user's home, `HOME` (`USERPROFILE` on Windows).
Both are always set, to absolute paths; a process that lacks one ends rather than work out its own.

Workers are the daemon's: one process per pool, toolchain identity and launch serves every
workspace. A pool with `scope: "workspace"` is keyed by the workspace too, and what jkd learns of
its memory is the workspace's: for a runtime whose warm state is one workspace's program (a
TypeScript checker), where sharing would only add eviction and let one workspace's crash cost
another's. The workspace has one process of such a pool: an execution or a pass that finds its
slots taken waits for one rather than start a second process, which would answer from a cold
program.

`concurrency` is the most executions one worker may run at once. jkd offers a new worker at most
that many, no more than its run slots, and fewer when the pool's memory budget (`JK_WORKER_MEMORY`,
such as `javac=4g`) or the host's free memory allow fewer. It gives the worker `defaultBytes` plus
`perSlotBytes` for each slot past the first, held to `maxBytes` (that is `${memoryBytes}`), and
fills a worker's slots before it starts another. A cancelled execution on a worker that accepted
more than one slot gets `$/cancel` and ends at once in jkd; the worker stays up for its other
executions. jkd sends `worker/trim` once to a warm worker that has sat idle five seconds, and
with `memoryWanted` when memory is wanted now: before an execution starts processes the budget is
short for (their lease waited for memory, was clamped or granted past the budget, or the ledger
would pass the budget were they to reach their ceiling), when the ledger asks a busy host that
serves a pool to yield, and under memory pressure; the worker then gives back also what it keeps
warm only for speed, even while other work runs in it. The
memory a worker last reported (`worker/report`, or the trim's answer) is what `daemon/status`
counts for the worker pools (`workers.rssBytes`).

That size is the worker's *ceiling*; what jkd *reserves* for it is the most a worker of the pool
held resident before (remembered in the journal, the workspace's for a workspace-scoped pool; scaled
up when the worker is offered more, plus 15 % and at least 64 MiB), never above the ceiling, and the
ledger charges the worker's resident set whenever that is more. Before anything is remembered it
reserves the pool's `defaultBytes`, or the `cost.reserveBytes` of the action that starts the worker:
the pack's estimate from the action's size, so a generous ceiling reserves nothing it does not
expect to use. The processes an execution starts (`cost.childBytes`) are reserved the same way from
what the worker reported they held (`childPeakBytes` in the result, scaled by `cost.scale`);
`childBytes` in `worker/execute` says what jkd leased for them. A pool's `memory.outOfMemory`
(`exitCodes`, `signals`, `lines`) says how its runtime dies of memory: an execution such a death cut
short runs again on a worker twice the size, at most three times and never past the budget, each
retry a `core:memory-retry` info diagnostic on the step, and the size that worked is where the pool's next
workers start. Its `limits` (`name`, `lines`, `remedy`, `arg`) are the runtime's limits apart from
that size, read first: a death one names runs again once with the launch's own `arg` doubled when
exactly one launch argument sets it, else fails the step naming the limit and the remedy. An exec action's `outOfMemory` does the same for its process and `${memoryBytes}`
(`docs/design/leases.md`). A worker that dies of anything else during an execution (a crash, a kill
jkd did not send) costs nothing jkd cannot rebuild: the execution runs again once on a fresh worker,
a `core:worker-replay` warning on the step, and a second death is the step's error.

| Method | Direction | Kind | What |
|---|---|---|---|
| `worker/hello` | jkd → worker | req | First on the pipe: contract version, memory budget in bytes, offered concurrency, network policy. Answer: contract version, pid, runtime, accepted concurrency |
| `worker/execute` | jkd → worker | req | Run one action: the pack's opaque `spec`, materialised inputs (role, path, digest) and outputs, the keyed environment (`env`, `unset`) and what the action's toolchains activate (`activate`: PATH entries, variables) for any process the worker starts for it. Several in flight up to the concurrency. Result: status, exit code, produced outputs (digest when known), `retire`, and `uncacheable` (why the result must not be stored: the execution read what the key does not hold) |
| `worker/event` | worker → jkd | notif | `progress`, `label`, `output`, `diagnostic`, `test-case`, `test-container`, tied to an execution by its `exec` token; `fragments`, some of a `worker/extract`'s fragments sent before its result, so that a large member's answer travels as lines under the framing's 64 MiB bound (jkd takes them in order, before the result's) |
| `worker/extract` | jkd → worker | req | A pack's exact pass (the pack contract's `graph/extract` fields and answer), on a worker of the pool the descriptor's `graph.worker` names: a runtime whose warm state is a workspace's program (a TypeScript checker) answers the graph and the builds from the same process. jkd runs it as an execution: on the member's toolchain (the last plan's binding, else an install of the kind), under the pool's lease, scope and memory learning (the first reservation `reserveBytes` + `perFileBytes` per file), again on twice the ceiling after a death of memory, once on a fresh worker after any other death; `$/cancel` cancels it; its `worker/event`s carry its `exec` token |
| `worker/report` | worker → jkd | notif | RSS (required), heap figures for collected runtimes, GC share, in-flight count; about once a second while busy |
| `worker/trim` | jkd → worker | req | Nothing in flight: give memory back; answered with a report. `runEnded` when the run that used the worker ended (some of its actions never ran) rather than after the idle wait: a process that serves several pools or jobs then gives nothing back while any of them runs anything in it. `memoryWanted` when memory is wanted now (a lease waits for room the process holds, an execution's processes would pass the budget, the machine is under pressure): give back also what is kept warm for speed, even while other work runs |
| `worker/shutdown` | jkd → worker | req | Finish in-flight work, answer, exit |
| `$/cancel` | either (in practice jkd → worker) | notif | Cancel one execution |

## Design notes (rules every implementation follows)

**Envelope.** JSON-RPC 2.0 for everything, events included; the measurement is in
`SPIKE-jsonrpc-envelope.md`. Method names are `family/verb` in lowerCamel, or a bare
connection-level verb (`hello`, `ping`); `$/` is the runtime's. Ids are integers from a
per-connection counter; peers echo whatever id they receive.

**Errors.** JSON-RPC's standard codes, LSP's `RequestCancelled` (-32800), and a jk range inside the
server-error band: -32000 request-failed, -32001 version-skew, -32002 shutting-down, -32003
deadline, -32004 queue-wait, -32005 memory-budget, -32006 disk, -32007 already-running, -32008
auth, -32009 unknown-job, -32010 unsupported; -32011..-32099 reserved. Details go in `error.data`.
A reader treats an unknown code in the jk range as request-failed. Each replaces one of the Java
wire's string codes. Requests that are idempotent by nature (`job/cancel`, `job/suspend`) answer an
unknown job in the result, not as an error.

**Streams.** A request may produce many notifications before its response. The runtime guarantees
FIFO writes and FIFO reads, so a caller sees every event of a request before the call returns. Events
name what they belong to in their own params, never in the envelope, so the same object travels over
a socket, as the `data` of an SSE frame (event name = `type`), and into the journal:

- client: `job/submit` carries a caller-chosen `origin`; every `job/event` carries the daemon's
  `job` id (daemon-wide, because other clients attach to it) and `seq` (from 1, consecutive per job,
  so SSE can resume with `Last-Event-ID` and a reader can detect a gap). The job's first event
  (`job-queued` or `job-started`) also carries the `origin`, which is how a caller with several
  submits in flight learns which job is its own. No event of a job follows its submit's response.
- worker: `worker/execute` carries a jkd-chosen `exec` token; every `worker/event` carries it.
- pack: a request takes a `token` of jkd's; `pack/event` and what the pack asks of jkd carry it.

Cancelling the request (its context, hence `$/cancel`) cancels the work it started.

**Neutral core.** Nothing outside a per-pack section names a language. A toolchain is
`toolchain:<kind>:<identity>`. A step or action kind is an open namespaced string (`java:compile`,
`go:test`, `core:fetch`); clients render kinds, event types and phases they do not know. A test is
a container path plus a case (`{"container":["app.MainTest","Nested"],"case":"adds()"}`). One rule
for every language: a test's parents belong in the container path and only the leaf is the case.
Go's `TestX/a/b` is `{"container":["example.com/pkg","TestX","a"],"case":"b"}`, a top-level
`TestX` is `{"container":["example.com/pkg"],"case":"TestX"}`, and joining `container[1:]` and the
case with `/` gives back the `go test -run` name. A parent with cases below it is reported as a
container, not as a case. A container's counts include every case below it, so totals are summed
over outermost containers only. Language settings go in
`"packs": {"java": {…}}` in both `BuildRequest` and `ProjectInfo`, and each pack publishes the
schema of its sections in its own documentation (the descriptor's `requestSchema` and
`projectSchema` were read by nothing and left the contract; a pack checks its own sections).
Java's `jdksDir`,
`graalHomes`, `graalInstalls`, `debugJvm` and tail args move into `packs.java`; `skipNode` becomes
`skipKinds: ["node:*"]`.

**Workspaces.** A pack host is the daemon's, not a workspace's: one process per pack, toolchain
home, pack directory and launch serves every workspace whose plan needs it. So every pack request
about a workspace names it in `root` (its absolute root directory): `member/read`,
`workspace/members`, `deps/resolve`, `plan/actions`, `test/collect`, `graph/extract`,
`creds/lookup`, `deps/*`, `ide/model`, `project/export`; `pack/describe` names none. A host keeps
what it learns of a workspace under its root, since member ids repeat across workspaces. A
`fetch/get` a host sends while serving such a request carries the request's `root`, and jkd
answers it for that workspace (its pack's `creds/lookup` asked with that root). A request that may
make the pack ask jkd for something (a file, a login) carries a `token` of jkd's as well, and the
asking names it: jkd answers for that request's workspace, with its job's environment and its offline
setting. A token of no running request is refused, whatever root it comes with, and so is an asking
that names neither while the host serves several workspaces.

**Members.** A member is its workspace-relative directory with forward slashes; the root (or the
only project) is `"."`, never `""`, so an omitted member is never confused with the root. Java's
absolute `dir` on every event is gone: events are smaller and machine-independent.

**Toolchains are data.** A pack describes every toolchain kind it provides completely in its
descriptor (`ToolchainKindDecl`): how a soft request is met (`level`: how many version numbers name
a level, and whether newer levels serve), the identity template, channels, vendor aliases and
ranking, where installs live (`discover`), how a home is recognised and its version read without
running anything (`inspect`: markers, a version file, else a probe command below the home), what it
puts in the environment (`activate`), and where builds are downloaded (`catalog`, inline or an index
URL). jkd's one toolchain service runs the kind from that alone (Go: `internal/toolchain`'s
`Descriptor` is this type); `toolchain/discover`, `toolchain/inspect` and `toolchain/select` are
optional refinements, the last for upstream indexes a pack translates itself (Go's go.dev index).
A download is verified before unpacking: a sha256 `digest`, or a `checksumUrl` whose `signature`
is checked when given. The lock's row is a `ToolchainPin`: kind, identity, the request it answered,
`exact`, and per-platform sha256 digests (key `os-arch[-variant][-libc]`).

**Resolution and the lock.** `frozen`: the lock is the truth; a member it does not cover, or whose
manifest it no longer satisfies, is an error diagnostic (exit 6), never a new resolution. `lock`:
keep what the lock holds where it still satisfies the manifests, resolve the rest, answer the new
section. `update`: resolve again, moving `update` (or everything) to the newest admitted versions; the members in `hold` are resolved as `lock` resolves them.
A section the pack cannot use (a merge or an edit broke it) is an error in every mode, naming what is
wrong and `jk lock`: resolving in its place would move versions nobody asked to move. Only a request
with `repair` (`jk lock` itself, `relock` in the job's request) resolves and writes the section again,
keeping what of it still reads, and says so in a warning. `deps/edit` carries the section (`lock`), so
that one the pack cannot use fails the edit before a manifest is written.
jkd keeps each pack's section in the workspace's `jk-lock.toml` with the digest of the manifest
inputs it came from; it asks `frozen` while that digest still matches and `lock` otherwise, and
writes a section back only when it changed.

**Package files are fetched by jkd.** A resolved file names its `digest` (`sha256:`, `sha384:`,
`sha512:` or `sha1:` with hex, or a Subresource Integrity string such as npm's `sha512-<base64>`),
a `url` (a repository's https URL, or a `file:` URL of a copy already on the machine) and, when a
download needs credentials, a `realm`; the pack never handles a secret. jkd takes the file from
its CAS (by sha256; a file of another digest is found by the sha256 it had when first fetched),
else fetches it (retries and 429 handling as for toolchain downloads, the declared digest
verified) into the CAS, and lays it down where actions read it. A download's credential comes
from jkd's store (`<home>/creds`, `internal/creds`: a login per realm, else per host, in the Java
engine's record format), and is sent only to an origin it was stored for: never in a key, a log
line, an event or the journal. Files are not unpacked (a `.tgz` or `.nupkg` is laid down whole).

**Actions.** jkd computes an action's key from its kind, toolchain token, optional target platform,
the digests of its inputs with their roles, and the pack's key material (a key-scheme `version` plus
named values or digests; one that took a variable's value names the variable in `env`, one over a
person's own file that may hold a login says `personal`, and jkd seals both as it seals an env input). The key holds the toolchain's exact identity by default, and for an action
on a worker whose pool runs on a toolchain of its own, the identity of the install that worker runs
on (a test's verdict and a linked binary depend on the patch release that made them);
`toolchainSoft` lets any install of the kind the key material admits build the action and take its
hits (a compile whose output the pack vouches for across patch releases). An output may declare an interface digest (`self`, another `output`, or `reported`
by the worker); a dependent input with `"interface": true` is keyed on it, so a change that keeps
the interface does not invalidate the dependent (Java ABI, .NET reference assemblies; Go declares
none); a `reported` interface comes back in the worker's `ProducedOutput.interfaceDigest`. Inputs
come from exactly one source: a path, a glob, another action's output, a resolved package, an
environment variable, or a literal digest. Paths and globs are relative to the member, or with
`base: workspace` to the workspace root (a root lock file, a shared configuration; keyed by the
workspace-relative path, `//pnpm-lock.yaml`); a glob may `exclude` patterns, may say `written` where the run writes among its matches itself (a result they moved under is not kept, without a warning), and never walks into
an output of the plan that lies in the tree. A match that is a symbolic link is keyed by its
target (and, for a link to a file, the file's digest); a link inside a directory input is a line
of the tree's digest, never followed; a directory input, or the directory a glob's fixed part
names, that is itself a link is followed, and keyed by what is behind it. Outputs are relative to the member's output directory, or,
for a pack at intercept, delegate or observe depth, with `base: member` or `workspace` to the
source tree (`node_modules`, `dist`, `obj`: what an ecosystem insists on). jkd owns every declared
output: it clears it before the action runs, restores it on a hit unless it is already current,
and touches it at no other time (no glob walks it, no clean step removes it); its path must
resolve inside its base. No two outputs of one member, and no two in-tree outputs of a plan, may
be or lie under the same path, and an in-tree output may not lie under jkd's output directory.
**How an output is kept** is its `store`: `files` (default; a blob per file, and a tree with links
gets a small link list beside them, the links made after the files on restore), `packed` (the tree
as one archive blob, links and executable bits kept), or `digest` (only the digest: a hit needs
the output on disk still to have it, else the action runs; jkd never clears such an output, so the
tool that owns it, an installer or an incremental compiler, updates it in place, whatever earlier
run, under this jk home or another, left it there (refused only when it is a link, or not a
directory for a `dir` output, not a regular file for a `file` one); for a delegate
tool that owns its incrementality, this is the mode between "store everything" and "always run"),
or `marked` (an installer's directory, `node_modules`: kept whole, its small files in bundles, with
its links, Windows junctions and empty directories, and judged by one `marker` file in it, a path relative to the
output's base; a hit whose marker has its stored digest leaves the tree as it is, the builds' own
caches under it included; any other hit removes it and lays the stored tree down, copied or
cloned and never hard-linked, the marker last, so another checkout gets the tree its tool made
without running the tool; a link may leave the tree but not its base; never cleared before a run;
outputs naming one marker are judged and restored together).
An action names its toolchain and, in `tools`, further toolchains (node beside a JDK, dotnet beside
node), each keyed by its exact identity; each, the toolchain first, contributes its kind's
activation (PATH entries, variables) to the action's processes: an exec's environment, and
`worker/execute`'s `activate` for the processes a worker starts. A host or worker process gets
its own toolchain's activation at launch. Execution is either `worker` (a pool of the pack plus an opaque `spec`) or `exec` (any argv,
with `${toolchain}`, `${pack}`, `${memoryBytes}`, `${memoryMiB}`, `${output:<name>}`,
`${input:<name>}`, `${env:<name>}` (the job's value of a variable the action takes as an input, so
that a pack's options and the person's both hold), the platform's `${exe}`, `${os}`, `${arch}` and `${pathListSep}` and, in an
action that runs tests, `${testTimes}` substituted: see `Exec` in `pack-plan`).
`${testTimes}` is the path of a file jkd writes for the run and removes after it (`TestTimes`):
what each of the member's outermost test containers took in its remembered runs. The pack's
runner takes a test for hung when its container runs far longer, stops it, and names what was
still running, each such case marked `cut` (never a pass, never cached, never timed). `${pack}` is the pack's directory (where
its `pack.json` is, or for a pack hosted inside jkd the directory of jkd's executable, where its
helpers ship). An exec may send its standard output and error to a declared file output
(`stdout`, `stderr`; one name for both interleaves them), the job's secrets masked in it as in every
report the action writes to jk's output tree, once it ran; a captured stream does not reach the
client as output lines. Any action may declare reports (`reports`: an output and its format). The format `jk:jsonl` is
neutral and read by jkd itself: one `ReportLine` per line (a `worker/event` payload of type
`test-case`, `test-container` or `diagnostic`, without `exec`); an exec's `jk:jsonl` file report is
also read while it runs, so its results reach clients live. Any other format is the pack's, read
through `test/collect`.
**Declared report outputs are kept and collected whatever the exit:** after the action ends,
non-zero exit included, jkd hands them to `test/collect` (once per format) and forwards the
diagnostics and test results; the failed action stays failed and is not cached. A cache hit
restores the reports with the other outputs and collects them again, so their diagnostics and
results replay (`replayedFrom` set on test results and diagnostics). An exec's report may be
**kept** (`kept`, with an optional `current` pattern over the exec's output lines): jkd leaves its
output in place before the run, for a tool that keeps its own reports current between runs (a
build tool's up-to-date test task writes nothing). After the run jkd keeps of it what the run
wrote (a file new or whose stat stamp moved), or all of it when a line matched `current` (the
tool's word that it found the report current: its results are then stamped `replayedFrom` the
time the tool wrote them); it removes every other file, so a report a run that stopped early left
behind is never read or stored as this run's. A forced run, or a test action under a rerun of the
tests, clears it first. Its output is store `files` or `packed`: no report is `digest` or
`marked`, and like any in-tree output it may not lie under a marked tree. Test-running actions say whether their worker
streams neutral results (`tests.results: neutral`) or their reports carry them (`native`). An action
may ask for **state** (`state: true`): a directory jkd keeps per member and action across runs (an
incremental compiler's analysis), never keyed, cached or restored and untouched by a cache hit,
handed to the worker as `stateDir` and to an exec as `${state}`; the action must build correctly
from an empty one.

**Outcomes.** `JobOutcome.exitCode` is decided by jkd and the client exits with it: 0 succeeded,
1 failed, 2 a project or configuration the workspace could not read, 4 the build ran and only test
steps failed, for failing tests, 6 dependency resolution failed, 70 an internal error, 130
cancelled. Every `step-finished` of a cacheable action carries its action `key`; a cache hit is
`status: cached`, with `restored: true` when the outputs were laid down from the CAS (absent when
the outputs on disk already matched). A step whose output is an installer's tree spends its time
in its tool and in jk, so its `step-finished` has `phases`: `run`, then `save` with the files and
bytes kept, or `restore` alone. A `step-label` with a `phase` says that part begins (`save` and
`restore` only for a tree large enough to be waited for), at most one a tree and phase.

**Diagnostics** may name a dotted key of the member's jk.toml (`manifestKey`) instead of a
location; jkd turns it into file:line:col before a client sees it. Locations reach clients relative
to the workspace root.

**Workers.** Launch is any argv from the descriptor; jkd substitutes `${toolchain}`, `${pack}`,
`${memoryBytes}`, `${memoryMiB}`, `${tmp}`, `${exe}`, `${os}`, `${arch}` and `${pathListSep}`, applies the
toolchain's activation, and sets `JK_MEMORY_BUDGET_BYTES`. A pack host's `pack.json` may override
its argv and env per platform (`host.platforms`, keyed `<os>` or `<os>-<arch>`). The budget is bytes; a JVM
pack turns it into `-Xmx${memoryMiB}m` in its own argv, the core never says `-Xmx`. The network
policy reaches a worker only in `worker/hello` and `worker/execute`, never from its environment.
`reuse: warm` workers serve many executions until idle or `retire`.

**Optional fields** are omitted, never `null`. An empty list is omitted like any optional field;
the schemas therefore never require an array that may be empty. Durations are integer `…Ms`, sizes
integer `…Bytes`, instants Unix milliseconds.

**Closed schemas, tolerant readers.** Every object schema is closed (`additionalProperties` /
`unevaluatedProperties: false`) so writers cannot drift; readers ignore unknown fields and unknown
event types (Go: `DecodeJobEvent` returns `*UnknownEvent`), so a reader is not broken by a field
it does not use. jk and jkd ship together and stay same-version; the pack and worker contracts freeze at 1.0.

**Kept from the Java wire because it was already neutral and good:** the job model's states and the
queued-for-memory reasons, holds and clock gaps, the per-step `predictedMs` and `rung`, the
diagnostic's dedupe references (`textId`, now `sameAs` for a repeat), the env-ask protocol (values
only in the answer, never logged), cancel's idempotent answer, and the step/stage split.

## Java wire families not yet modelled

Folded into the new model (no gap): `job-queued`/`job-start`/`job-finish` → `job-queued`,
`job-started`, `job-finished` events and the submit's outcome; `plan-module`/`plan-task`/`plan-done`
→ one `plan` event; `module-start`/`module-finish`/`buildplan-start`/`buildplan-finish` →
`member-started`/`member-finished`; `task-start`/`task-finish`/`task-wait`/`label` → `step-*`;
`progress`/`tick-update` → `step-progress`; `workspace-progress` → `progress`; `eta`; `hold-start`/
`hold-end` → `hold-*`; `suspended` → `clock-gap`; `warn`/`error-line`/`buildplan-diagnostic` →
`diagnostic`; `class-finish` → `test-container`; `output`; `note`; `downloads`; `preflight`/
`invocation-phase` → `phase`; `workspace-finish` → `job-finished`; `cancel-request`/`cancel-ack`,
`job-control-request`/`ack` → `job/cancel`, `job/suspend`, `job/resume`; `env-ask`/`env-answer` →
`env/ask`; `hello`/`hello-ack`, `ping`/`pong`, `status`/`status-ack`, `shutdown`/`bye`;
`project-info-request`/`ack` → `project/info`; `error` frame and its codes → JSON-RPC errors;
`heartbeat` → dropped (one multiplexed connection; `ping` either way).

Handled outside the method set: transport auth (`auth`, `auth-ack`, `auth-proof`) is the
loopback-TCP handshake below JSON-RPC, specified in `internal/transport`'s package documentation
(the lines are kept, with `auth-error` for a refusal). Daemon handover (`drain-status`,
`drain-done`, `stop-sessions`, `sessions-stopped`) is gone: a successor says `hello` as a probe and
sends `daemon/shutdown` `drain`; the predecessor releases its endpoint before answering and
finishes its jobs on the connections it has.

Not modelled yet (each needs its own family; until then a verb's arguments can ride
`job/submit.args` and its results the generic events):

| Java family | Tokens | Note |
|---|---|---|
| Calibration | `calibrate-request`, `calibrate-ack` | |
| Explain / forecast | `explain-request`, `explain-module`, `explain-task`, `explain-edge`, `explain-done`, `forecast-request`, `forecast-ack`, `module-graph-request`, `module-graph-ack`, `exec-plan-request`, `exec-plan-ack` | Should reuse the `plan` event's shape |
| Lock / update streams | `lock-request`, `update-request`, `lock-module`, `lock-package`, `lock-phase`, `lock-finish`, `update-rewrite`, `update-change` | Pack side exists (`deps/resolve`, `LockChange`); client verb events do not |
| Dependency reads | `tree-request`/`ack`, `why-request`/`ack`, `outdated-request`/`progress`/`ack`, `deny-check-request`/`ack`, `audit-request`, `audit-finding` | Package ids must name their ecosystem (`PackageRef`) |
| Tests | `affected-tests-request`/`ack` | `slowest-tests` is `tests/slowest` |
| Graph queries (client) | `graph-request`, `graph-progress`, `graph-ack` | The read questions are the `graph/*` family; edits (rename, move, …) are not modelled |
| Guards | `guard-freeze-*`, `guard-test-*`, `guard-commit-msg-*`, `guard-docs-*`, `guard-explain-*`, `guard` | |
| Format / import | `format-request`, `format-file`, `import-request`, `import-note` | |
| Catalogs and scaffolding | `freshen-catalog-*`, `catalog-read-*`, `new-project-*`, `new-project-form-*`, `template-lint-*`, `generate-*` | |
| Editing and decisions | `edit-request`/`ack`, `decisions-request`/`ack` | |
| Editors | `ide-model-request`/`ack` | Project-model export, plan section 4 item 9 |
| Tools and provisioning | `provision-request`/`progress`/`result`, `tool-resolve-request`, `script-prepare-request`, `git-fetch-request`, `mvn-results-request`/`result` | Toolchain-shaped ones should become `toolchain/*` on the client contract |
| Cache maintenance | `cache-prune-request`, `prune-wait`, `cache-inventory-request`/`ack` | |
| Metrics, stats | `metrics-*`, `stats-*` | `history-*` is the `history/*` family; per-run test results and the step history's raw samples are not exposed yet |
| Plugin commands | `plugin-command-request`/`ack` | |
| Per-verb plan results | `PlanFinish{Cache,Format,GitFetch,Image,Import,Lock,Outcome,Publish,Script,Tool}Event` | Verb-specific outcomes; `JobOutcome` has only the common fields |
| Client-side rows | `node-*` (`-O jsonl` rows), `timeline` | Client output, not wire |
| SSE-only frames | `status`, `cache`, `session`, `episode`, `action`, `decision`, `presence`, `notify`, `notice`, `alert`, `machine`, `engines`, `plan` | Dashboard vitals and the session log |

On the worker side, the Java plugin protocol's per-op spec lines (`config`, `cp` with roles,
`source`, `layout`, `java-home`, `repository`, `secret`, …) become the pack's opaque `spec` plus
materialised inputs with roles; `describe`/`step`/`packager`/`command` declarations become the
pack descriptor; `provenance`, `compiled`, `cp-snapshot`, `pin`, `finding`, `file`, `wrote` reply
lines are not modelled (pack-specific, or belong to verbs above).

**Depth is behaviour.** `own`: outputs only under jkd's output directory. `intercept` and
`delegate`: outputs may also lie in the source tree. `observe`: every output but a report is
`store: digest`. jkd refuses an action its pack's depth does not allow.

**One pack plans a member.** Several packs may have a part in one member (workspace discovery
lists them, primary first), but only the primary plans it: the plan, member/read, toolchain
binding and the output directory are per member, and two packs writing one member's tree would
need an ordering between them nobody declared. A member with an ecosystem inside it (an ASP.NET
project's `ClientApp/package.json`, a Java service's `web/`) makes that directory its own member
(a nested member is allowed: the deepest member holding a directory owns it) with its own pack,
and depends on it; the outer member's actions take the inner one's outputs as inputs, across
packs, as any cross-pack dependency (`PlanParams.upstream`).

## Not yet decided here

- How a pack declares the step kinds' display order and the stages' order.
- Whether `plan` should stream per member for very large workspaces (one line today).
- The HTTP + SSE binding (paths, auth) is `internal/httpapi`'s (`ROUTES.md`); the daemon names its
  endpoint and the owner-only token file in `daemon/status` (`http.url`, `http.tokenPath`).
