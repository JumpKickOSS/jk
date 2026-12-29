# Writing a language pack

A pack teaches jkd one ecosystem. jkd owns the scheduler, the cache, the toolchain store, package
downloads, credentials, events and the journal; the pack says what a member is, what its
toolchains are and which actions build, test and run it. The contracts are in
`protocol/README.md` (read its design notes first) and `protocol/schema/`; this page is the
walk-through. Worked examples in this repository:

| Example | What it shows |
|---|---|
| `e2e/delegatepack` | A pack at **delegate** depth shaped like Node: a root lock file, an install into `node_modules` at the workspace root (files and links), builds writing `dist` in the member, tests reporting `jk:jsonl`, two toolchains per action. Driven through the real binaries by `e2e/delegate_test.go` |
| `internal/pack/internal/toypack` | A host and a worker with every worker feature (interfaces, state, reports, cancel, concurrency) |
| `internal/gopack` | The Go pack (intercept depth), hosted inside jkd through the same contract |
| `packs/java` + jk's `server/pack-host` | The Java pack (own depth), a JVM host and workers (hand-rolled RPC, not packsdk) |

## 1. The files jkd loads

A pack is a directory jkd finds, when it starts, under `<jk home>/local-packs`: the place for a person's
own packs, which jk reads and never writes. (`<jk home>/packs` is the release's: an update replaces it.)
`--packs` and `$JK_PACKS` name other directories, for development; their packs stand before any other
of the same name. Otherwise a name two packs have loads neither of them, and a project that needs it
is told both places. A pack of another contract version than jkd's (`describe.json`'s `contract`) is
not loaded either: rebuild it with the `packsdk` of that jk.

```
<dir>/<pack>/pack.json       how to start the host
<dir>/<pack>/describe.json   the host's pack/describe answer, written by the pack's build
<dir>/<pack>/…               the host and its helpers (${pack} in argv)
```

```json
{"pack": "node", "describe": "describe.json",
 "host": {"argv": ["${pack}/bin/node-pack${exe}", "host"],
          "toolchain": "node", "toolchainRequest": "20",
          "memory": {"defaultBytes": 268435456}, "idleMs": 600000,
          "platforms": {"windows": {"env": {"NODE_PACK_SHELL": "cmd"}}}}}
```

`describe.json` lets jkd claim members and register toolchain kinds before any host runs; build it
from the host itself (`node-pack --describe`) so it cannot drift. Substitutions in argv and env:
`${pack}`, `${toolchain}` (the home the host runs on, chosen by `toolchain` and
`toolchainRequest`), `${memoryBytes}`, `${memoryMiB}`, `${tmp}` (the daemon's own directory for
temporary files, in the jk home and removed with the daemon), and the platform's `${exe}` (`.exe` on
Windows), `${os}`, `${arch}` (Go spellings) and `${pathListSep}`. `platforms` overrides argv and
env per `<os>` or `<os>-<arch>`. `name` is what people see the host process called (`jk status`,
jkd's log; the Java pack's is `jk-java`); without it, `pack host <pack>`. A host that serves worker pools itself
(`servedBy: "host"` on the pool) declares `memory.perSlotBytes` as the pool does: jkd then sizes it as
that pool's worker, a slot per core within the machine's free memory (never under what jkd remembers it needed, when others hold that memory), and `${memoryBytes}` is that size. The host gets jkd's minimal environment (never a user's shell),
its toolchain's activation, and `JK_MEMORY_BUDGET_BYTES`. `argsEnv` names a variable of jkd's own
environment whose words are added to argv before the first element equal to `argsBefore` (at the
end without one): a diagnostic switch for the host's runtime that keys nothing (the Java pack's
`JK_PACK_HOST_JVM_ARGS`, for Native Memory Tracking or a GC log).

A host's runtime is found among the installs jkd knows; its catalog, when the pack serves one
(`toolchain/catalog`), comes from the host itself, so with nothing installed the host could never
start. `toolchainDownloads` names a file beside `pack.json` that breaks the circle: builds of the
host's kind, each pinned by sha256, which jkd downloads, verifies and installs into the toolchain
store itself when nothing satisfies `toolchainRequest` (the same identity and tree a
`jk toolchain install` makes). They are also the kind's inline catalog entries, so
`jk toolchain install <kind> <request>` needs no host. A relative `url` is joined to `baseUrl`, or
to the value of the variable `baseUrlEnv` names when the job's environment sets it (a mirror, a test's server):

```json
{"source": "Acme Builds", "baseUrl": "https://example.org/dl/", "baseUrlEnv": "NODE_PACK_RUNTIME_URL",
 "entries": [{"vendor": "acme", "version": "20.19.1", "platform": {"os": "linux", "arch": "amd64"},
              "url": "v20.19.1/node-v20.19.1-linux-x64.tar.gz", "sha256": "…", "sizeBytes": 30000000,
              "archive": "tar.gz", "stripComponents": 1}]}
```

The Java pack's is `packs/java/host-jdk.json` (Eclipse Temurin), refreshed and checked against the
vendor's checksums by `TestHostJDKTable`.

## 2. The host

In Go, use `packsdk` (`jumpkick.build/jk/packsdk`): it does the framing, `$/cancel` (a handler's
context ends), the contract version, the optional-methods list and shutdown.

```go
func main() {
	packsdk.RunHost(packsdk.Host{
		Describe:   describe,   // required
		ReadMember: readMember, // required
		Plan:       plan,       // required
		Resolve:    resolve,    // optional: deps/resolve
		Collect:    collect,    // optional: test/collect, for the pack's own report formats
	})
}
```

In another language, speak newline-delimited JSON-RPC 2.0 (one object per line, no batches) on the
two files the environment names: read jkd's messages from `JK_PROTOCOL_IN`, write yours to
`JK_PROTOCOL_OUT`. Open both before anything else runs, and hand neither variable to a process you
start. Standard output and error are the log, whoever prints there; standard input is empty. Follow the omit-don't-null rule, and generate types from
`protocol/schema` (the schemas are closed, so a writer cannot drift). Answer `pack/describe`
with `"contract": "pack/4"`: jkd refuses another version, or none. An added optional field,
method or event type keeps the version; ignore what you do not know.

**One host, many workspaces.** jkd keeps one host process per pack, toolchain home, pack
directory and launch for the whole daemon, not one per workspace: every workspace whose plan
needs that host is served by it. So every request about a workspace names it: `root`, the
workspace's absolute root directory, on `member/read`, `workspace/members`, `deps/resolve`,
`plan/actions`, `test/collect`, `graph/extract`, `creds/lookup`, the `deps/*` family, `ide/model`
and `project/export`. Keep what you learn about a workspace under its root (member ids repeat
across workspaces: `"."` is every workspace's root member), never under a member id alone, and
let two workspaces' requests run at once. A `fetch/get` you send while serving such a request
names its `root` too, so jkd answers it with that workspace's logins. A client of your own that
must hold a login asks jkd for it (`creds/login`, or `creds/forge` for a git forge's token): never
read `<home>/creds`. Your own `creds/lookup` answer names in `files` every file it comes from, with those
that are not there and would change it: jkd asks again when one changes, and else keeps the answer for a
while. pack/describe names no
workspace. A host that keeps a lot per workspace should drop the least recently used ones'
when it is asked to give memory back (`worker/trim`, for a host that serves pools), so it does
not grow with every workspace it has seen.

### Depth

Pick the depth that says what your actions must do; jkd enforces it.

| Depth | Outputs may live | Use it for |
|---|---|---|
| `own` | only under jkd's output directory (`target/<member>/`) | jkd lays everything out: Java, C# SDK-style projects with a generated `.csproj` |
| `intercept` | also in the source tree | the native tool stays the truth and jkd hooks its cache: Go, Rust |
| `delegate` | also in the source tree | the ecosystem tool does the work where it insists: npm/pnpm's `node_modules`, `dotnet build`'s `obj/` |
| `observe` | anywhere, `store: digest` only | jkd runs the tool and records results, storing nothing |

### member/read

jkd hands you the member's core fields, its `jk.toml` tables for your pack (`[node]`,
`[workspace.node]`, the neutral `[test]` and `[publish]` halves), the root's same tables, your
native files that are present, and every member of the workspace. Answer its name, version,
member dependencies (`dependsOn`, member ids), toolchain requests (`{kind, request}` — several
kinds are fine: node and a JDK) and your own `section` (what `project/info` shows). A problem is a
diagnostic, which may name a manifest key instead of a location.

### The plan cache

Declare `planCache` in the descriptor (or in `pack.json` for a host that cannot say yet) and jkd
reuses your `member/read`, `deps/resolve` and `plan/actions` answers without starting your host,
for as long as everything they depend on holds: the request's JSON, your identity (descriptor,
version, every file of the pack's directory, the runtime the host started on), the plan
environment (`planEnv`), the bound toolchains, and the inputs you name:
- `files`: paths whose content matters (`{"path": "package.json"}`; `"base": "workspace"` for the
  root's, `"home"` for the jk home's), stamped absent when missing;
- `trees`: directories whose listing matters (a file added or removed anywhere below); a content
  edit inside one does not re-plan;
- `dirs`: directories whose own files matter, by name and content, not the directories below (a
  directory of hook scripts the plan lists and reads, such as `.jk/scripts`): a file added, removed
  or edited there re-plans; a missing one costs one stat to check;
- `uncachedKinds`: step kinds whose keys come from state you cannot name (a plan holding one is
  never reused).

Each answer may also report `reads` (absolute `files`, `trees`, `listings` and `dirs`, or
`uncacheable` with a reason). A resolution is reused only when it moved nothing (frozen, or a lock answer equal to the
lock it was given); a plan only when its pack's resolution moved nothing; a plan holding an input
given by `digest` only when it reports its reads. When an answer must come from your host after
earlier ones came from the cache, jkd first replays those requests to it, so a host that keeps
what it was told answers as one asked from the start would; a replayed answer that differs from
the cached one makes jkd plan again without the cache. Declaring `planCache` also promises that
`test/collect` answers from the report bytes alone (jkd reuses it for the same bytes). Leave it out
if you cannot name your inputs: nothing is then reused. `JK_PLAN_CACHE=0` turns the cache off.

### Early resolutions (optional)

If part of a member's resolution is decided long before the whole resolve ends (the Java pack's
main graph, which is the member's compile classpath, is decided before its test graph is solved
and downloaded), jkd can compile on it while the rest downloads. Mark the step kinds that may run
then with `"early": true` in `stepKinds`, and name the verbs whose plans hold them in its `verbs`
(omitted: every verb; jkd asks for nothing early for a verb no early kind names, so a format or
audit run pays nothing for it). jkd then sends `deps/resolve` with `early: true` in lock
mode, online: keep each member's early resolution as soon as it is decided, fetch and verify its
packages first, and send `pack/event` `{type: "early", member, packages}` (`Progress.Early` in
`packsdk`). jkd answers it with `plan/actions` `{early: true, members: [that member]}`: plan from
the early resolutions alone (never resolve; refuse a member you keep none for) and answer only the
actions that may run early, keyed exactly as your plan after the resolve will key them. An action
keyed otherwise is only wasted work: jkd takes an early run over only under the same key. Your
diagnostics there are not shown, and an error in them keeps the member out. Clear the early
resolutions when the resolve answers. `docs/design/early.md` has the whole flow.

### Test selection

`request.tests` carries `jk test`'s selection (`suites`, `allSuites`, `includeTags`,
`excludeTags`, `containers`, `cases`). Answer `appliedTests` in `plan/actions` with the parts your
plan honoured. A job whose selection sets a part that a pack planning test actions did not list
fails, naming the pack and the parts, rather than run every test. Answer `unmatchedTests` with the
`containers` that name no test of the members you planned tests for (none when you planned no
tests, or cannot tell): a container every pack lists fails the job before it runs, naming it.
Answer `unknownSuites` with the `suites` no member you planned has, and `suites` with those they
have: a suite every pack lists fails the job before it runs, naming the suites there are and, for a
name that reads as a test container, the `tests` selection that runs it. A
job whose selection ran no test case at all fails after the run whatever the packs said, so report
no stand-in case for a test file in which no test ran.

`request.tests.coverage` (`jk test --coverage`) asks for the tests' coverage. List `coverage` in
`appliedTests` when your test actions measure it, and report it as a notice of code `coverage` whose
data is a finding of kind `coverage` with its counters and the report's path. A pack that does not
list it has its tests run without, and jkd warns that `--coverage` does nothing for them.

### Your request section

`request.packs.<your pack>` is yours: options the core never reads (the Go pack's `race`, `short`
and `testFlags`). A caller may send any key: read what you know, and
refuse what you do not take.

### Toolchains are data

Describe each kind completely in the descriptor (`ToolchainKindDecl`): the level rule, identity
template, discovery (env vars, directory globs, executables on PATH), inspection (marker files, a
version file, else a probe), **activation** (PATH entries below the home, variables such as
`DOTNET_ROOT={home}`) and a catalog (inline, an index URL, or `toolchain/catalog` from the pack).
jkd selects, downloads, verifies and installs from that alone. Planning receives the bound
toolchains (`PlanParams.toolchains`); an action names one as `toolchain` and others in `tools`,
each keyed by exact identity unless `toolchainSoft`, and jkd activates all of them in the action's
processes. That is what makes `npm` (a `#!/usr/bin/env node` script) run on the pinned node.

## 3. Actions

`plan/actions` answers actions; it never runs anything. Each has an id unique in the plan, a
member, a declared kind (`node:install`), inputs, outputs, key material (`key.version` plus named
values or digests: bump the version whenever the pack's own logic changes what an action
produces; an item made of a variable's value, or a digest over one, names the variable in `env`, or
the value reaches the cache's records and a guessable digest of it a shared cache; one over a file of
the person's that may hold a login says `personal`, for the same reason), and how it runs: `exec`
(any argv) or `worker` (a pool of yours and an opaque spec).

A plan for a verb that exists for one thing (`install`, `publish`, `native`, `docs`, `assemble`,
`image`) sets `delivers` on the action that makes it, not on what leads up to it. A job of such a
verb in which no member asked for has one fails before anything runs, naming the members.

An action that is work only for another (under `test`, the build of a package that has no tests) sets
`onDemand`. jkd leaves it out unless an action that does run names it, reads what it writes, or is of a
member that depends on its member.

For `image`, answer `images` beside the actions instead of an action that delivers: each says a base
image, the layers over it (which files, from which action, go where) and how the program starts, and
jkd builds, pushes, loads or archives it. `PlanInput.image` has the member's `[image]` settings, whose
`platforms` say what to build for. `protocol/conformance/pack-image.jsonl` is a whole exchange;
`docs/design/images.md` has the fields.

**Inputs** come from exactly one source. Paths and globs are member-relative by default; with
`"base": "workspace"` they are relative to the workspace root: the root `pnpm-lock.yaml`,
`tsconfig.base.json`, `Directory.Build.props`, `Directory.Packages.props`, `global.json`,
`nuget.config`. A glob takes `exclude` patterns (`"exclude": ["**/*.d.ts"]`) and never walks into
an output of the plan that lies in the tree, so `**/*.ts` does not read `node_modules`. A match
that is a symbolic link is keyed by its target (and the file it names), never followed into a
directory. Other sources: another action's output (optionally only its interface digest), a
resolved package, an environment variable (keyed by value, or as unset), a literal digest.

**Outputs** are relative to the member's output directory by default. A pack at intercept,
delegate or observe depth may put one in the tree with `"base": "member"` or `"workspace"`.
jkd owns a declared output: it clears it before the run, restores it on a hit unless it is
already current, refuses a path that resolves outside its base, and touches it at no other
time. No two in-tree outputs of a plan may overlap, so declare the root `node_modules` once, on
the member that installs it. Choose how the cache keeps each output:

| `store` | Kept | Use it for |
|---|---|---|
| `files` (default) | a blob per file; links in a small list beside them | most outputs, and `node_modules`: restores in parallel, shares blobs across versions |
| `packed` | the tree as one tar blob | a tree you want as one object (fewer CAS entries); not faster to restore here (`e2e/BENCH.md`, "Big trees") |
| `digest` | only the digest | a tool that owns its incrementality (`tsc -b`, `dotnet build`, vitest's cache): a hit when the output is still what the record says, else the tool runs; jkd never clears it |

**Reports.** Write absolute paths as your tool says them: jkd keeps a report with the checkout's own
directory taken out and puts the present one in on a cache hit, so a second checkout reads its own
paths. For test results and diagnostics, write the neutral `jk:jsonl` format (one
`ReportLine` per line: a `worker/event` payload of type `test-case`, `test-container` or
`diagnostic`, without `exec`; `packsdk.ReportWriter` writes it) to a file output and declare it
`{"output": "report", "format": "jk:jsonl"}`. jkd reads it itself, live while the action runs, and
replays it on a cache hit, so its writer only appends to it: a file truncated or replaced meanwhile,
or a line that is no record, draws a warning on the step. A tool's own format (JUnit XML, TRX) needs `test/collect` instead.
Test identity: the container path holds every parent, the case is the leaf. A delegate tool that
keeps its own reports current (a Gradle test task it finds up to date writes nothing) declares the
report `"kept": {"current": "<a pattern over its output lines>"}`: jkd does not clear it before an
exec runs, and after the run keeps what the run wrote, or all of it when a line matched (the
tool's word that the report is current; its results replay from when the tool wrote them), and
removes the rest, so a report an earlier run left is never this run's (`packs/gradle`).

**State.** `"state": true` gives an action a directory kept across runs (`${state}`, or
`stateDir` for a worker), never keyed or restored: an incremental compiler's analysis.

**A hung test.** Finding one is the pack's: its runner knows what is running and how to stop it.
jkd hands it the history. An exec action that runs tests and writes `${testTimes}` gets the path
of a `TestTimes` file, written for the run and removed after it: what each of the member's
outermost containers took in its remembered runs (the test history `jk slowest` reads), and which
was cut before it was ever timed. When a container runs far longer, the pack stops it and marks
each case still running `cut`, with the bound, how long it ran and, as its message, where it was
blocked; jkd adds the longest its outermost container took before (what the bound was drawn
from), and the sentence every channel shows first ("hung: still running after 1m30s, cut at jk's
1m30s bound (example.com/hung/hang took at most 15ms before)"). A cut
is a failure, never cached, and not remembered as the test's time. The Go pack runs go test under
`jk gotest` (`internal/gopack/testwatch`), which follows the `-json` stream as it is written and
gives each package `max(90 s, 5 x its slowest remembered run)` from its first test event, 6
minutes when never timed, 24 when cut before it was ever timed; past it, SIGQUIT to that package's
test binary (its goroutine dump says where each test is blocked; on Windows the binary is ended)
while the other packages run on. go test's own arguments are untouched, so its cache keys results
as a plain run's; a `-timeout` in the request or `GOFLAGS` is the caller's bound, and the run is
not watched.

## 4. Workers

A worker pool (`WorkerLaunch` in the descriptor) is a process jkd keeps warm and sends many
executions; use one when starting the tool costs more than the work (a compiler daemon, Roslyn's
shared metadata). `concurrency` is the most executions one process may run at once; jkd offers
fewer when memory is short, sizes the process by `memory` (`${memoryBytes}`), sends `$/cancel` for
a cancelled execution and keeps the worker for its others and the next, however many slots it
offered (a worker of `concurrency` 1 is stopped instead), and `worker/trim` when it idles or a
run that used it ends (`runEnded`: give nothing back while the process runs anything). Keep warm
what makes the next execution fast; when the trim says `memoryWanted` (an execution's processes
are short of the budget, a lease waits for the room the process holds, or the machine is under
memory pressure), give that back too, even while other executions run. A pool whose warm state is
a workspace's (a compiler's programs) declares `scope: "workspace"`: jkd then starts a process per
workspace root and remembers each one's memory apart. The size is a ceiling, not a reservation:
jkd sets aside what it learned the pool's process held, and before that the `defaultBytes`, or what
the action that starts the process names in `cost.reserveBytes` (an estimate from the work's size).
A worker that dies of memory (`memory.outOfMemory`) runs its execution again at twice the size,
unless its last words name one of `outOfMemory.limits`, a limit the size does not raise (a JVM's
Metaspace): that runs again once with the launch's own argument for it doubled, or fails naming the
limit and its remedy. One that dies of anything else runs it again once on a fresh worker, a warning. In Go:

```go
packsdk.RunWorker(packsdk.Worker{
	Execute: func(ctx context.Context, x *packsdk.Execution) (protocol.ExecuteResult, error) {
		cmd := exec.CommandContext(ctx, tool, args...)
		cmd.Env = x.Environ(nil) // activation, keyed env, keyed-unset removed
		x.Label("compiling")
		…
		return protocol.ExecuteResult{Status: "succeeded"}, nil
	},
	Report: func() protocol.WorkerReport { return protocol.WorkerReport{RSSBytes: rss()} },
})
```

A worker that started processes applies `activate`, then `env`, then removes `unset`. If a run
read something its key does not hold and can name it, report it in `reads`: variables of the job's
environment (`env`), absolute `files`, directories whose listing it depends on (`dirs`, with names
to leave out), and entries of the action's `key.readable` (material the plan knows, keyed only for
a run that reads it). jkd values each itself, stores the result under the key they give, and keeps
the names under the planned key, so the next request of the same tree replays when they still
hold (a two-level key; a test action's first run counts). If it cannot name what it read (it
started a program, reached the network), answer `uncacheable` with why.

## 5. Packages and credentials

A pack that resolves (`resolution: own`) or reads a native lock (`lock-adapter`) answers
`deps/resolve` with packages whose files name a digest (`sha256:`/`sha512:`/`sha1:` hex, or an
integrity string like npm's `sha512-…`), a URL and, for a private feed, a `realm` (the repository
id). jkd fetches, verifies and lays them down; the pack never sees a secret. Logins live in
`<jk home>/creds/repo/<realm>` or `<jk home>/creds/host/<host>`, owner-only, first line
`bearer|basic <origin>...` then the token (or username and password): `internal/creds`. A pack at
delegate depth whose tool downloads for itself (npm, pnpm) declares `resolution: none` or reads
the lock and lets the tool fetch: jkd then hands it no credential.

Your lock section comes back as you answered it, unless a merge or a hand changed it in
`jk-lock.toml`. Make a changed one detectable (the Java pack records a digest per member) and refuse
it with an error naming `jk lock`; resolve in its place only when the request says `repair`, and warn.
Then keep what still reads as preferences, and resolve a list that may have lost a line (a closure)
again. `deps/edit` carries the section too (`lock`): refuse a changed one before you write a manifest.

A request may name only some members, so keep the rows of the others, except of a member that
`workspace` does not list: it was renamed or taken out, and its rows go. An included member (`@…`) is
listed only when a member of the request includes it: drop its rows only when the request is about the
whole workspace. With no `workspace`, drop nothing.

## 6. One pack per member

Only a member's primary pack plans it. A member with another ecosystem inside it (an ASP.NET
project's `ClientApp/package.json`) makes that directory a member of its own (members may nest)
with its own pack, and the outer member depends on it and takes its outputs as inputs.

## 7. Testing a pack

`internal/pack/packtest` drives a pack as jkd does and checks every line on the wire against the
schemas: describe, unknown methods, member/read, resolve, plan (validated, stable across two
plans), and with `Build: true` two builds, the second all hits.

```go
packtest.Run(t, packtest.Peer{Pack: "node", Descriptor: &desc}, packtest.Options{
	Members: []pack.Member{{ID: ".", Dir: dir, Pack: "node"}}, Build: true,
})
```

Then an e2e test through the real `jk` and `jkd` (see `e2e/delegate_test.go`): build, no-op (all
cached, nothing restored), delete an in-tree output (restored), edit a root input (the right
actions run again).

## Checklists

**A Node pack (delegate).** Native files `package.json` (truth), `pnpm-lock.yaml` /
`package-lock.json` (lock), `pnpm-workspace.yaml` (workspace). Kinds `node` (and `pnpm` if it is
pinned as a toolchain) with activation. One install action on the root member: inputs the root
lock and every `package.json` (base workspace), output `node_modules` (base workspace; `files`).
Per member: type-check and bundle with `dist` (base member; `digest` when `tsc -b` owns it),
tests writing `jk:jsonl`. Exclude `node_modules` and `dist` from source globs.

**A C# pack (own).** Native files `*.csproj` (truth), `Directory.Build.props`,
`Directory.Packages.props`, `global.json`, `nuget.config` (root inputs, base workspace). Kind
`dotnet` with activation `DOTNET_ROOT={home}` and `bin` on PATH. Resolution own (NuGet, digests
`sha512-…` from `contentHash`, realms for authenticated feeds). Outputs under `target/` only; a
compiler worker pool with `concurrency` above one; a reference assembly as the compile's interface
(`interface: reported`).
