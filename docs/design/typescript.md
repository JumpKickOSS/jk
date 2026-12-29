# TypeScript and JavaScript: where exact facts come from, the Node host, build and test depth

Status: decision proposal with measurements (2026-11-29, worker Q5, branch `tsdecide`; ticket
JK-PRY2J under epic JK-H3BGX; it also answers JK-ED02F's TypeScript question). No product code: the
prototypes are in `docs/spikes/typescript/`. The owner accepts or changes the recommendation
(questions in section 9).

**Short answer.** Exact TypeScript and JavaScript facts come from the compiler's own API, asked in
bulk by a Node harness host that jkd manages: **TypeScript 7's native compiler through its API**
(`tsc --api`, a Go binary spoken to over stdio, with Microsoft's JS client in the host), and the
**TypeScript 6.0 JS API** in the same host as the fallback for a project the native compiler
refuses. A language server is not the graph's source: asked one position at a time, and only at
the references, it took 9–12× the native API's whole-project time on ky (4–6× the 6.0 API's) and
minutes on a large repository (tsserver: 12–12.5 minutes and
4.7–5.8 GiB for 3,000 positions on nest), and it answers implementations only within the projects it
has loaded. It is the right tool for the oracle tier (JK-ED02F): one question about code jk hosts
no compiler for. A SCIP index agrees on 97–99.5% of references but has no incremental mode (every
edit is a 13 s re-index on nest) and cannot tell overloads apart; it stays an import path. The
package manager stays the truth for install, build and test; jk keys them as actions, skips a
no-op, selects tests with the runner's own `related` mode, and restores `node_modules` from its
cache in a fresh tree. Plain JavaScript gets the same compiler (inferred, with `@types` acquired the
way tsserver does it), graded lower, plus what only a live runtime can answer.

## 1. Where the numbers come from

**Machine.** All runs below are on the quiet box: an i7-12700H, in a container capped at 7 CPUs
and 10 GiB, load average 0.4–1.8 at each start, three runs per cell unless stated (two for the
installs and the tsserver nest runs). The owner's machine was out of the question: at the time it ran
eight workers at load 141–263 with swap full, and a diagnostics pass that takes seconds here did not
finish there in 9 minutes. The box presents 20 vCPUs over P- and E-cores; one early nest run at twice the others' wall
was thrown out and every cell was rerun three times.

**Repositories** (public, shallow clones of their default branch on 2026-11-29):

| | Language | Files | Lines | Identifiers | Packages installed |
|---|---|---|---|---|---|
| `sindresorhus/ky` @3541888 | TypeScript, one package | 98 `.ts` | 36k | 54,921 | 16,272 files, 177 MiB (`npm install`, no lock) |
| `nestjs/nest` @50e2c19 | TypeScript, npm workspaces, 9 packages, project references | 1,841 in the program (2,298 tracked) | 271k | 340,276 | 51,447 files, 596 MiB (`npm ci --legacy-peer-deps`, as its CI) |
| `expressjs/express` @43fca52 | plain JavaScript (CommonJS) | 142 `.js` | 22k | 29,438 | 6,527 files, 67 MiB |

A `tsconfig.jkfacts.json` per repository widens the project to tests as well as sources (ky's own
`tsconfig.json` covers `source/` only, nest's excludes `*.spec.ts`): whole-project facts include the
tests. Express gets a `jsconfig` with `allowJs`, `checkJs: false`, with and without type packages.

**Tools** (into the scratch directory only; Node 24.22.0 copied into scratch): `typescript@6.0.3`
(the last JS compiler), `typescript@7.1.0-beta` (the native compiler with its API; 7.0.2 is
`latest`, and its API, exported as `typescript/unstable/*`, was missed then: section 8, "TypeScript
7.0's own API"), `typescript-language-server@6.1.0` over tsserver, the native compiler's own
`tsc --lsp --stdio` from 7.1.0-beta, `@sourcegraph/scip-typescript@0.6.2` (on TypeScript 6.0.3).

**What a "fact" is here.** For every identifier in every non-declaration file of the project: the
declaration(s) it binds to (through aliases to the original), whether it is itself a declaration
name; for every call, `new` and decorator whose callee has more than one signature declaration,
the overload the checker resolved; for every class and interface, its `extends` and `implements`
targets. Positions are line and UTF-16 column of the name. This is what `graph/extract` at tier
`exact` must return for a file.

## 2. The candidates, measured

### 2.1 Whole-project facts (cold process, nothing cached)

| | ky | nest | express (no types / with `@types`) |
|---|---|---|---|
| (a1) TS 6.0 JS API in Node: wall to facts | 2.89–2.92 s (program 0.68–0.69 s) | 11.9–12.2 s (program 2.08–2.11 s) | 1.29 s / 1.61–1.69 s |
| (a1) peak memory (one process) | 620–653 MiB | 2.00–2.06 GiB | 473–475 / 602–608 MiB |
| (a2) TS 7.1 native API, client in Node: wall to facts | 1.33–1.37 s (snapshot 73–77 ms) | 8.0–8.2 s (snapshot 0.27–0.30 s) | 0.65–0.71 s |
| (a2) peak memory (Node client + native process) | 558–582 MiB (client 297–311) | 2.37–2.46 GiB (client 753–759 MiB) | 300–391 MiB |
| (c) scip-typescript index | 3.45–3.68 s, 530–540 MiB, 4.7 MB index | 12.9–13.3 s, 1.36 GiB, 37 MB index | 2.0 s, 442 MiB |
| (b) native `tsc --lsp`, a definition request at every reference | 36,877 requests: 10.6 s of requests, 11.9 s wall, server peak 291 MiB | 3,000 sampled in 717–743 files: 40.5–42.8 s; whole project extrapolated about 3 min; server peak 908–950 MiB | 15,542 requests: 3.6 s, 4.4–4.5 s wall, 242 MiB |
| (b) tsserver through typescript-language-server | 36,877 requests: 15.2 s, 16.4 s wall, server peak 1,249 MiB | 3,000 sampled: 720–750 s; single requests waited 281–570 s; server peak 4.7–5.8 GiB | 15,542 requests: 7.8 s, 8.8 s wall, 1,007 MiB |

Peaks are the whole process tree's resident memory sampled every 50 ms (`meas.go`), or for the
language servers the servers' own `VmHWM` (the client is not counted). The native client's 753 MiB
on nest is the JS client's decoded syntax trees, which it caches; a host that releases each file's
tree after extracting it (the API has `RetainedSourceFile` and `clearSourceFileCache`) should cut
it, not measured. The tsserver runs used nest's own TypeScript 5.9.3, as an editor would.

The language server's cost is not the request (p50 0.2–0.5 ms on both servers) but opening files
and loading projects: on nest the native server's p90 is 38–40 ms and p99 160 ms, each newly opened
file in another of nest's tsconfig projects loads that project; tsserver's p90 is 7–803 ms and its
worst requests wait minutes while projects load. The extrapolation for the whole of nest
(1,841 files at the measured ~54 ms per opened file, plus 249,139 references at 0.3 ms) is about
3 minutes against 8 s in bulk; it was not run.

### 2.2 After a one-file edit

Edit: a statement added to the first function body of `source/core/Ky.ts` (ky, 1 importer) and of
`packages/core/injector/injector.ts` (nest, 30 importers); then an exported constant appended; then
the revert. Times are per edit, ranges over the three edits and three runs.

| | ky: the file's facts | nest: new program or snapshot | nest: the file's facts | nest: its 30 importers' facts | nest: the file's diagnostics |
|---|---|---|---|---|---|
| (a1) TS 6.0 (LanguageService, new program) | 67–137 ms | 64–223 ms | 56–141 ms | 0.66–1.03 s | 24–81 ms |
| (a2) TS 7.1 (snapshot update) | 29–43 ms | 5–9 ms | 38–50 ms | 0.34–0.49 s | 14–19 ms |
| (c) SCIP | full re-index, 3.5 s | full re-index, 12.9–13.3 s | | | none |
| (b) native LSP: the next definition in the file; pull diagnostics | 2–6 ms; 12–21 ms | | 25–44 ms; 16–51 ms | | |
| (b) tsserver: the next definition; diagnostics | 14–21 ms; push only | | 28–867 ms; push only | | |

What must be re-extracted after an edit: the file itself, and, when its exports changed, the files
that import it (the module graph from the compiler's resolution says which). A body edit changes no
other file's bindings because the graph's ids are names, not positions.

### 2.3 Fidelity

TS 6.0's facts are the reference; the others are compared position by position (`compare.mjs`).

| | ky | nest | express (with `@types`) |
|---|---|---|---|
| (a2) TS 7.1 vs 6.0: references bound to the same declarations | 23,693 of 23,693 (100%) | 146,864 of 146,864 (100%) | 9,329 of 9,547 (97.7%) |
| (a2) the same resolved overload, where both report one | 1,158 of 1,231 (94%) | 11,068 of 11,105 (99.7%) | 522 of 529 |
| (a2) `implements` / `extends` edges | 0 / 11 equal | 353 / 317 equal | — |
| (c) SCIP: same declarations | 21,727 of 21,834 (99.5%) | 142,292 of 146,699 (97.0%) | 8,210 of 8,311 (98.8%) |
| (c) SCIP: overloaded calls | names every overload (481) or none in the repository | every overload (2,660), one (12, 2 of them the resolved one), none (8,785) | — |
| (c) SCIP: class-level `implements` | — | 249 of 353 | — |
| (b) native LSP: answer equals the compiler's or contains it (sources / tests) | 99.2% / 99.9% of 36,877 | 99.1% / 97.1% of 3,000 | 88.2% / 96.7% of 15,542 |
| (b) tsserver: the same | 94.8% / 98.2% | 71.9% / 47.3% (1,063 of 3,000 empty) | 91.0% / 99.8% |
| (b) `implementation` on the 15 most implemented interfaces: classes found of the compiler's 317 | — | native 56, tsserver 30 | — |

What the differences are:
- **7.1 against 6.0** binds identically on both TypeScript repositories. Of the overload
  differences, all 73 on ky and 25 of 37 on nest are calls into the default library, whose
  `lib.*.d.ts` files differ between the two releases (the declaration positions differ, not
  necessarily the choice); 8 on nest go into other packages' declarations; 4 are in the repository:
  a call on an intersection of two application interfaces in nest's CORS spec resolves to
  `NestNodeApplication`'s overload on 6.0 and `NestExpressApplication`'s on 7.1, which is a real
  difference in overload resolution. Express differs on 2.3% of references (JavaScript's inference); not
  examined one by one.
- **SCIP** follows a policy, not a fault: `new X()` binds to the constructor, not the class (most of
  the 3%); object literals that set a contextually typed property count as definitions of that
  property, so a symbol's "definitions" are every such literal (decoded, the nest index lists up to
  thousands per symbol); `local N` symbols are per document. It has one symbol for all overloads.
  Its `isImplementation` relationships include members (2,040 on nest) but miss 104 of the 353
  class-level edges.
- **The language servers** answer like an editor, not a graph: the native server adds the type's or
  constructor's declaration to a definition (a superset in 1–3%); tsserver stops at the import
  binding in files no tsconfig covers (ky's tests, nest's specs fall into inferred projects) and
  returns nothing while projects load. `implementation` finds only what the loaded projects contain.

### 2.4 Start-up and what the user must have

| | Start to first answer | Installed on the user's machine |
|---|---|---|
| (a1) TS 6.0 API | 0.68 s (ky) – 2.1 s (nest) to a program | Node, `typescript@6` (the project's own or one jk provisions) |
| (a2) TS 7.1 API | 73–297 ms to a snapshot, the native process included | Node for the client and the `typescript@7.1` package (34 MiB, the native binary per platform) |
| (c) SCIP | the whole index | Node, `@sourcegraph/scip-typescript` and its TypeScript |
| (b) native LSP | 5 ms to initialize; first definition 85 ms (ky), 527 ms (nest) | the `typescript@7.1` package; no Node needed by the server |
| (b) tsserver | 61–80 ms to initialize; first definition 353–366 ms (ky), 600 ms (nest) | Node, `typescript-language-server`, the project's TypeScript |

### 2.5 What else was weighed

- **Linking the native compiler into jkd.** `microsoft/typescript-go` (module
  `github.com/microsoft/typescript-go`, Go 1.26) keeps its compiler under `internal/` beside `cmd/`
  (its repository's top level, read 2026-11-29): a Go module outside it cannot import it. Vendoring a fork would add the largest
  dependency jkd has, tie jkd's Go version to the compiler's, and make jkd the compiler's release
  train. Rejected; the `--api` process is the supported boundary (it is what the plan's open
  "TypeScript 7 linkability" spike asked; plan section 7).
- **Speaking the API protocol from Go, no Node.** Possible: the native process speaks MessagePack
  tuples over stdio, JSON payloads and a binary encoding of syntax trees. The client says "the
  protocol is unversioned; both sides (this JS channel and the Go child process) must be built from
  the same tree" (`dist/api/syncChannel.js`), so a Go client
  would break with any release, and the binary tree decoder would be ours to keep in step. It would
  save the Node client's memory (753 MiB on nest). Left as a measured experiment once Microsoft
  versions the protocol (section 9, question 2).
- **The 7.1 API is beta.** `typescript@latest` is 7.0.2; 7.1.0-beta (and nightly `7.1.0-dev`)
  exports the API as `typescript/sync`. 7.0.2 exports the same session as `typescript/unstable/sync`
  (no `batch`, `updateSnapshot` for `createSnapshot`): this spike missed it, and a 7.0 project now
  reads its facts through it (section 8, "TypeScript 7.0's own API"). The prototype met two rough edges: an `implements` entry is a
  `TypeReference` (`typeName`), not 6.0's `ExpressionWithTypeArguments`; decoded nodes are not
  identity-stable (compare positions, not objects). Both are handled in `facts-ts71.mjs`.

## 3. Decision

1. **The graph's exact tier for TypeScript and JavaScript is the compiler's API, asked in bulk,
   per tsconfig project, by the Node harness host.** The native compiler through its API (7.1 or
   later) is the default: 1.5–2.2× faster to whole-project facts than the 6.0 JS API, about 2× faster
   after an edit, the same bindings on every reference measured. The 6.0 JS API is the fallback in
   the same host for a project the native compiler refuses or when the 7.x API is absent. Checked
   with 7.0.2, it rejects `moduleResolution` `node10` (also spelled `node`) and `classic`, `target:
   ES5`, `baseUrl`, `downlevelIteration`, and AMD and System modules: common in older repositories,
   so the fallback is not rare. ky and nest are accepted as they are.
   The answer names the compiler that produced it.
2. **Which compiler version.** The project's own `typescript`, always: 6.x and earlier through
   its JavaScript API, 7.0 through `typescript/unstable/sync`, 7.1 and later through
   `typescript/sync`. A compiler jk provisions is not needed and not used: measured (section 8,
   "TypeScript 7.0's own API"), another compiler's facts name every default-library declaration
   under its own version and report other errors (6.0.3 finds 185 errors in 14 of nest's files
   where its own 7.0.2 finds 21 in 9), so they are not the facts the build's type-check sees.
   A member whose compiler exports no API answers at the syntactic tier with the reason.
3. **Language servers are not a source of bulk facts.** They are the oracle tier (section 7).
4. **SCIP is interoperation**: import of an index a project already has, export of jk's graph. Not
   the exact source: no incremental index, no overloads, a definitions model that differs from the
   compiler's.

## 4. The Node harness host (`docs/design/runtime-hosts.md` 5.6, made concrete)

**Topology.** One Node host per (Node runtime identity, workspace) per jkd. Not per Node version
and workspace set: the program state is per tsconfig project and does not share across workspaces
(unlike the JVM's loaded classes), so a daemon-scoped host would only add eviction logic, and a
crash would cost every workspace. Inside the host: one API session (one native `tsc --api` child,
or the 6.0 compiler in-process), one snapshot holding every tsconfig project of the workspace's
TypeScript members (project references included, as the snapshot loads them). The native compiler
child is the host's own process, not a separate jkd-managed worker: it lives and dies with its
session.

**Memory.** jkd leases the host by measured RSS of the host and its child, as for the Java host
(`worker/report`). Caps from the lease: `--max-old-space-size` for the Node heap (the 6.0 compiler
lives there: 1.3–1.5 GiB of heap on nest); `GOMEMLIMIT` for the native compiler, a Go program,
which takes the Go runtime's soft limit. Measured needs at 1,841 files: 2.0–2.5 GiB at the peak of
a cold whole-project extraction; after it, 1.6–1.8 GiB resident (6.0). No flat default lease: the
ceiling (`--max-old-space-size` from `${memoryMiB}`) and the reservation are apart
(`docs/design/leases.md`). The host declares a modest default (the measured 2.0–2.5 GiB peak),
jkd reserves what the host last held in the workspace, and a host that dies of its heap limit
(`outOfMemory`: `JavaScript heap out of memory`, `aborted`) runs again on twice the ceiling, at most
three times, each a warning; the size that worked is remembered.

**Threads.** No `worker_threads` for facts: they do not share a heap, so a second thread would
load a second program. The native compiler checks on its own goroutines. Tests and bundlers run as
the runner's own processes, which own their pools (Vitest forks, Jest workers).

**Idle-out and trim.** Trim level `gc`: `global.gc()` (the host runs with `--expose-gc`), and the
API client's source-file cache cleared. Level `drop`: dispose the snapshot (the native process
frees its program); the next question rebuilds it, measured at 0.3 s (snapshot) plus the extraction
of what was asked. Idle-out 10 minutes as the Java host; restart is cheap here (a snapshot in
73–297 ms against the JVM's 7–10 s of planning), so no plan cache is needed for the graph.

**Which Node.** The host is jk's code, so it runs on a Node jk provisions and pins
(`toolchain:node:<version>`, through the toolchain store), whatever the project uses. The project's
scripts, its tests and its install run on the project's Node (`engines`, `.nvmrc`,
`.node-version`, `packageManager`, Volta's pin), discovered or provisioned the same way. The host
never runs project code: no plugins (`compilerOptions.plugins` is a language-service feature, not a
compiler one), no `runExternalCode`.

**Crash isolation.** A crash, an OOM of the host or of its native child, costs that workspace's
snapshot and in-flight extractions; jkd replays them once on a fresh host (the rule every runtime
host follows), then reports the member at the syntactic tier with the crash in the answer.

## 5. Build and test depth

**The package manager and its scripts stay the truth** (plan D9). jk reads `package.json`,
`packageManager`, the lockfile (`package-lock.json`, `pnpm-lock.yaml`, `yarn.lock`, `bun.lock`) and
the workspaces list (`workspaces`, `pnpm-workspace.yaml`); `workspace/members` answers members from
it with no `jk.toml`. What jk drives, as actions with keys it owns:

| Action | Tool (the user's) | Key | Outputs | What jk adds |
|---|---|---|---|---|
| install | `npm ci` / `pnpm install --frozen-lockfile` / `yarn install --immutable` / `bun install --frozen-lockfile` | lockfile, every member's `package.json`, the manager's version, Node's, the platform | `node_modules` trees (in-tree outputs), marker | skips a no-op without starting npm; restores the tree from the cache into a fresh worktree |
| build | the member's `build` script (`tsc -b`, a bundler) | tracked inputs of the member and its workspace dependencies, the install key | declared in-tree outputs | skip and replay; outputs restored in a fresh tree |
| type-check | `tsc -b --noEmit` or the script | as build | none | the same |
| test | `test` script; Vitest, Jest, `node --test`, Mocha detected | inputs, the build's key | results | replays a passing suite; selects files with the runner's own related mode |

Measured on nest through a prototype harness (`harness.sh`) against the tools run directly
(box; load 2.5–5.6 at the starts, raised by the runs' own Vitest workers):

| | Tools run directly | Through the harness's keys |
|---|---|---|
| install on an installed tree | `npm install`: 1.36–1.46 s | key hit: 0.01 s (the first series had no marker yet and ran `npm ci`: 1.76 s) |
| build, cold (`tsc -b packages`, TypeScript 5.9.3) | 5.98–6.13 s, peak 0.80–0.85 GiB | 6.37–6.47 s (the build, plus 0.4 s to store 1,480 outputs) |
| build, no-op | 0.10 s | 0.02 s |
| build, a fresh tree (outputs removed) | 6.0 s again | restored from the cache: 0.03–0.04 s; `tsc -b` then finds it up to date (0.10 s) |
| build after a body edit in `core/injector/injector.ts` | 1.28–1.34 s | 1.44 s (a miss: the same `tsc -b`) |
| build after reverting the edit | 1.28–1.33 s | 0.05 s (the earlier key hits) |
| tests, whole suite (`vitest run`, 364 files) | 20.9–23.5 s, 133–146 CPU-s, peak 1.2 GiB | first run 22.2–22.8 s |
| tests, nothing changed | 22.0–23.2 s (Vitest reruns all) | replayed: 0.02 s |
| tests after the body edit | 22.4–23.1 s (all 364 files) | `vitest related`: 53 files, 5.55–5.72 s, 31 CPU-s |

Two series each (the first harness series had a key bug that hid edits; its build rows after the
cold one are discarded, its other rows kept). Load 2.5–5.6 during the test rows: Vitest's own
workers on the box's 7 CPUs. The native compiler builds the same project references in 0.92–0.96 s
cold (TypeScript 7.0.2, `tsc -b packages`, against 6.0 s): an opt-in type-check action could use it,
but the project's own `tsc` stays the build.

Installs, the three repositories, two runs each (`install-bench.sh`):

| | nest | ky | express |
|---|---|---|---|
| cold, empty cache | 15.9–16.0 s, tree peak 0.70–0.78 GiB | 16.2–22.9 s | 8.2–10.8 s |
| warm cache, no `node_modules` | 11.6–11.8 s, 1.16–1.18 GiB | 7.8–8.2 s | 2.7–2.8 s |
| no-op (`npm install` on an installed tree) | 1.24 s | 1.79–1.82 s | 0.36–0.37 s |
| restore the tree from a cache: copy / hardlinks | 3.2–3.4 s / 2.3–2.6 s | 1.0–1.1 s / 0.8 s | 0.42–0.43 s / 0.33 s |
| jk's key check (hash of lock and manifests) | under 10 ms | | |

So the install is worth keying: a no-op costs jk a hash instead of 0.4–1.8 s of npm, and a fresh
worktree or clone gets its tree in 3.2 s instead of 11.6 s (copy, which every platform has; reflinks
on APFS, btrfs and XFS would be cheaper, not measured on this overlay file system). Hardlinks are
not offered: tools write into `node_modules` (caches, patched files), and a write through a
hardlink would corrupt the cached copy. pnpm's own store already links; for pnpm jk keys and skips
and leaves the linking to pnpm. npm 11 lists the dependencies whose install scripts the
project's `allowScripts` does not cover (`npm install-scripts ls`: 5 in nest, among them
esbuild, nx, es5-ext and `@apollo/protobufjs`), but 11.13 and 11.17 still ran them (2026-12-26); a tree
restored by jk is the tree npm made, so the same scripts have or have not run, and the key includes
`allowScripts` (pnpm's `onlyBuiltDependencies`, Bun's `trustedDependencies`).

**Test selection** is the runner's: `vitest related <files>`, `jest --findRelatedTests <files>`;
for `node --test` and Mocha, jk passes the test files whose import closure (from the graph) reaches
the changed files. Selection is never claimed for a runner jk cannot ask; the answer says the whole
suite ran.

**Counts and unknown cases.** `packs/node/testrun/place.cjs` is loaded into every Node process of a
test script (`NODE_OPTIONS`), however the script starts its runner (`npm-run-all`, `concurrently`,
`cross-env`, nx), and leaves a mark when a runner starts, beside the report the runner writes. A
mark with no report is a runner whose cases are not in the count, and the verdict names it; a script
that starts none where jk can see (turbo keeps `NODE_OPTIONS` from its tasks) has cases unknown,
never none. The report of `node --test` is jk's own (`reporter.mjs`): Node's JUnit writer escapes
quotes in a name twice, writes control characters no XML reader takes, and on Node 20 and 22
says nothing of a case's file. A test that only holds subtests is a suite there and no case.

**What a test run builds.** `jk test` plans a package's `build` on demand (`Action.OnDemand`) when no test
script of the package runs: it is built for a tested package that uses it, and otherwise not, nor is it
type-checked. A package's own build runs before its tests, whether or not they read it.

**`CI`** is `true` for installs, builds and type-checks. A test script has it only from the job's
environment, and is keyed on every variable but the session's (`packs/node/env.go`; so are the build and the type-check scripts): Vitest and Jest then write a new test's snapshots, and watch nothing, as
their input is no terminal. `react-scripts test` and what wraps it watch unless `CI` is set, so jk sets it
for them and has `place.cjs` add `--ci=false`, which writes the snapshots. Playwright's report of a
failure is not served.

**The root's `[node]`.** `build`, `test` and `out` in the root `jk.toml` are the root package's when the
root is a member, as in every npm, pnpm, Yarn or Bun workspace; `version` and `package-manager` are every
member's. The packages' tests follow a root build named there, since they often read it with no
dependency in `package.json` to say so. That build is keyed on the whole tree, what nothing declares
included, and its outputs are the packages' that have no build script, kept by digest and never laid down; beside a
package that builds itself it is not replayed, unless it is a `tsc -b` whose configurations say what it writes
(`packs/node/rootbuild.go`).
Without it jk does not run the root's build script. Where that script does work of its own (`tsc -b`, a bundler)
and a package has no script, a warning names the package and the setting; a script that has the packages run
theirs (`pnpm -r build`, `turbo run build`) is context.

**A workspace root's `test` script** runs after the builds of the packages it may test (they have tests,
the root uses them, their `package.json` names an entry, or a test file lies in them; an application with
none of these is not built) and is keyed on the whole tree, unless all it does is to hand over to the
packages (`pnpm -r test`, `turbo run test`), whose own scripts run then. A root script that runs one runner over all packages and packages with scripts of
their own run a test twice, as the project's own commands do.

**Built** (branch `tk-ts-build`, 2026-12-10): workspaces with no `jk.toml` from `workspaces` and
`pnpm-workspace.yaml` (each package a member; the root installs, its packages use its tree and
build after the packages they depend on); npm, pnpm, Yarn 1, Yarn 2+ (Plug'n'Play and
`node_modules`) and Bun, each with its frozen install, found on `PATH` (or `yarnPath`, or corepack
when `packageManager` pins it), refused with the remedy otherwise; the build's `tsc` errors as
located diagnostics and its `outDir` as the output; a `typecheck` script as its own step; Vitest,
Jest (`--json`), `node --test` and Mocha (exit status only) detected; `jk test -S` mapped to each
runner's files and names; after a passing run, the files changed since it handed to `vitest related`
or `jest --findRelatedTests`, the answer saying so, its results carrying the last pass's other test
files as replayed and its pass keyed as the whole suite's, so the next build with nothing changed
replays it (it ran the whole suite again: JK-WRWM4); a selection's pass is no pass of the suite, a
run that finds no related test stands by the last pass, and the whole suite runs when Node, the
installed packages, the script or a baked variable changed, or a file that is no program; and (branch `tk-node-restore`, 2026-12-10, JK-2ZB5B)
npm's tree restored from the cache in another checkout, as "Restoring `node_modules`" below says.
Not built: the restore for pnpm, Yarn and Bun (each runs its install there), selection by import closure for `node --test`
and Mocha, Mocha's reports. Measured on a TypeScript package (8 sources, 8 Vitest files, TypeScript
7.0.2, Vitest 5.1.2, npm 11.13.0, Node 24.15.0, offline; five alternated pairs, `e2e/BENCH.md`):

| | `npm ci && npm run build && npm test` (cold) / `npm run build && npm test` | `jk test` |
|---|---|---|
| cold | 1.07–1.10 s | 1.17–1.20 s |
| no-op | 0.54–0.55 s | 0.02 s |
| one-file edit | 0.56–0.59 s | 0.62–0.63 s |

The cold run loses 0.1 s (jkd's start, the tree's digest, storing the outputs) and the edit 0.05 s:
`vitest related` walks the module graph for longer (0.36 s) than this fixture's eight one-line test
files take to run whole (0.31 s); on nest it ran 53 of 364 files in a quarter of the suite's time.

**Restoring `node_modules`** (branch `tk-node-restore`, 2026-12-10, JK-2ZB5B). npm's install
declares its trees (the root's `node_modules` and each workspace package's own) as store `marked`,
judged by `node_modules/.package-lock.json`: the core keeps their files in bundles in the CAS (below) with a
list of their links, junctions and empty directories, and a hit whose marker file is absent or
different removes the trees and lays the stored ones down, the marker last, so a restore cut short
is a miss next time. A current marker keeps the tree, the builds' own caches under it included.
The key is the lock, every member's `package.json`, the project's `.npmrc`, the person's
(`npm_config_userconfig` or `~/.npmrc`, by content), `npm_config_*` and `NODE_ENV` but the settings
that change nothing written (cache, offline, log level, progress, fund, audit …), npm's version,
Node's, and the platform with its C library. Not restored (store digest, `npm ci` runs, an `info`
diagnostic says why): a root or workspace package with an install script of its own (npm runs it
in the package, outside `node_modules`) or a workspace package with `bin` (npm makes its targets
executable, outside the tree). Then, and with pnpm, Bun and Yarn (their trees come from their own
stores), the trees are kept by digest only, still judged by the manager's marker: a tool's cache
under them (Vitest's, Vite's) changes neither the install nor a tree input holding it, a Go
module's tests around a web member (JK-WRWM4).

Each manager's key also holds what it reads of its own: pnpm's `pnpm_config_*`, Yarn's `YARN_*` and Bun's
`BUN_CONFIG_*` beside npm's `npm_config_*` (all but what only moves a store or changes the output), and the
person's settings files by content (pnpm's `config.yaml` and `auth.ini`, `.yarnrc`, `.bunfig.toml`). A value may
be a login: the plan names the variable, and the record holds a digest.

The shape, measured on btrfs (a restore into an empty place; `e2e/BENCH.md`):

| | a generated tree of 30,000 files and 9,300 links | the seed's TypeScript tree (1,129 files, 73 MB) |
|---|---|---|
| per-file CAS, staged copy and rename (RestoreMapped) | 1.31–1.39 s | 42–44 ms |
| per-file CAS, hard links | 0.93–0.96 s | 37 ms |
| one tar blob (store packed) | 1.26–1.27 s | 94–99 ms |
| per-file CAS, each file created in place, directories made once | 0.80–0.93 s | 26–32 ms |
| the same, cloned | 0.76–0.77 s | 19–39 ms |

The tree is laid down the fourth way, from bundles since JK-N31ZT (a clone at 1 MiB and over): as fast as hard links, with no
byte shared with the cache. A hard link would be: `TestMarkedTreeNeverSharesBytes` shows an edit
through one rewriting the stored blob, and that the marked restore, under a cache that may link,
never links. The tar was slower here and 43% larger (`e2e/BENCH.md`, "Big trees").

**Bundles** (JK-N31ZT). A blob a file was right for restoring on btrfs and wrong for the first
install on NTFS, where making and renaming 17,415 blobs took 19 s beside npm's 8.5 s. The files are
kept in bundles instead (`internal/bundle`, which knows nothing of installs):

- The files in path order, their bytes one after another; a run of them is one blob. A file of 256 KiB
  and over is a blob alone, so its blob is its bytes and is cloned where the file system can.
- A run ends before it would pass 1 MiB or 1,024 files and, once it holds 128 KiB, before a file whose
  name's hash says so (one in 128). Only names and sizes decide, so a package more or less moves the
  ends near it and no others, and two locks' trees share the bundles of what they have in common.
- The record names the runs in order (`@tree/<output>/<number>`), and an index (`@index/<output>`), text:
  a line `<files> <bytes>` for each run, then a line `<bytes> <x or -> <path>` for each file of it.
  A file's place is the sum of the sizes before it. The links and empty directories are a list beside
  it (`@links/<output>`).
- A save reads each file once: for its own digest, which the tree's is made of, and into its run. A
  restore reads and checks a whole run before it writes a file of it, creates each file in place, and
  lays the marker last. A current marker opens neither the index nor a run.

Nothing is dead in a store of such runs: a run lives while a record names it, and goes with the last
one. What a changed package costs is the runs around it and the index, written whole. Within one tree
a text many packages hold is no longer kept once. Considered and measured: runs of up to 4 MiB (a
third more written for each change, four times the memory), and an index that names a digest, a run
and an offset for every file, so that a save writes only the bytes an earlier tree lacks (its index
is 2.5 times the size, which takes back what it saves, and a small tree after a large one keeps the
large one's runs: 53 MiB of dead bytes; `e2e/BENCH.md`, "What a first web install costs").

On NTFS jk adds 1.2 s to `npm ci` of 18,175 files and 1.7 s of 42,863 (19.6 and 40.5 s with a blob a file), and
a restore takes half of npm's time where the scanner leaves both out. Where it does not, every new
file costs about 2 ms whoever writes it: the save adds some 12 s, and a restore (51 s) is slower than
npm from its own cache (34 s). Lanes, folders, handles and renames change nothing there.

On the TypeScript package below, a fresh checkout's whole `jk build` (install and `lib/` restored,
tests cached) takes 0.051–0.058 s against npm's own `npm ci` with its warm cache at 0.41–0.44 s
(five alternated rounds; before, jk ran `npm ci` there: 0.43–0.47 s). The cold build pays for
storing the tree: with a blob a file 1.15–1.20 s against 1.08–1.12 s for a jk that stores none, with bundles
1.08–1.12 s (JK-HVM7A, five rounds: `e2e/BENCH.md`). On btrfs bundles bring what a save adds to 18,175
files from 1.21 s to 0.22 s.

**Not owned by jk:** the resolver, the lockfile, the bundler's graph. jk writes its own installer
only after a scoreboard shows it winning (D9).

## 6. Plain JavaScript

**The tier its tooling allows: compiler-inferred, graded below exact, with runtime answers on
top.** The same host runs the same compiler on JavaScript (`allowJs`, `checkJs: false`, the
project's `jsconfig.json` when it has one), which binds CommonJS `require`, `module.exports`,
classes, functions and JSDoc types. Measured on express against the TypeScript repositories:

| | express, no type packages | express, `@types` acquired | ky | nest |
|---|---|---|---|---|
| identifier references bound to a declaration | 52.5% | 68.6% | 96.7% | 96.5% |
| property-access names bound | 12.1% | 20.1% | 96.0% | 91.7% |
| whole-project facts (7.1 / 6.0) | 0.65–0.71 / 1.29 s | 0.71 / 1.61–1.69 s | | |

So in plain JavaScript at least four property accesses in five have no declaration the compiler can name. Honest grading: a reference the compiler bound in a `.js` file is `inferred`
(not `bound`); an unbound property access falls to the syntactic tier's name match and says so; an
answer about a JavaScript member never claims completeness for property references.

**Acquired type packages.** tsserver acquires `@types` for JavaScript projects (automatic type
acquisition). jk does the same into its own store, never into the project, for the packages in the
lock (`@types/node` and the test framework's at least): it took express from 52.5% to 68.6% of
references bound (unbound ones from 10,759 to 7,111).

**The runtime's strengths, used.**
- **Ask the live runtime where a name comes from.** `js-origin.cjs` loads a module in Node and asks
  the inspector for each exported function's `[[FunctionLocation]]`: express's 88 exports were all
  located to their file and line (`json` → `node_modules/body-parser/lib/types/json.js:47`) in
  136 ms (93 ms to load, 43 ms to ask). This answers "what is `express.json`" where static binding
  stops at an assignment. It runs project code, so it is an explicit, permissioned action (the
  answer says the fact came from a run), never part of a background refresh.
- **Cheap single tests.** Express's whole Mocha suite runs in 1.84–2.01 s (1,290 tests), one file
  (`test/res.send.js`, 76 tests) in 0.26 s. A doubtful reference is confirmed by running the test
  file that covers it, and the answer says so.

What it does not reduce: TypeScript members keep the exact tier; a workspace that mixes `.ts` and
`.js` grades per file.

*As built* (section 8): a checked `.js` file is graded as TypeScript; in an unchecked one only a
property access is `inferred`, since a name bound by scope or by an import is the language's
binding, not the compiler's guess.

## 7. The language-server oracle tier (JK-ED02F), settled by these numbers

- **When it is asked.** Only for a question the syntactic tier cannot settle in a language jk
  hosts no compiler for (Rust, Python before its pack, C/C++ and the like), or for an unsaved or
  uncompilable buffer: which declaration does this call bind to, did this edit leave errors. Never
  to build a graph: position by position the native TypeScript server needed 9× the bulk API's time
  on ky and about 3 minutes extrapolated on nest, and tsserver 12–12.5 minutes for 3,000 positions.
- **How its answers are graded.** A tier of its own, `oracle`, between syntactic and exact. Its
  answers are editor answers: supersets (the type beside the value) and, for implementations and
  references, only what its loaded projects contain (56 of 317 classes); so an oracle answer is
  never `complete`.
- **How it is cached.** Per (server identity and version, the project's config files' digests,
  the asking file's digest, position); invalidated by any edit in the project, since a definition
  elsewhere may move. Cheap to ask again (p50 0.2–0.5 ms once the project is loaded).
- **How the process is managed.** As a runtime host: started on the first question, leased by its
  RSS (242 MiB to 5.8 GiB measured, so the lease matters), idled out after 10 minutes, shed first
  under pressure (it holds nothing jkd cannot rebuild). Before adopting a server for a language,
  measure its start, memory and latency as section 2 does; tsserver's minutes-long waits on a
  multi-project workspace are what that measurement is for.
- **TypeScript does not use the oracle**: it has the compiler host. The native `tsc --lsp` is the
  server jkd would hand an editor if it ever proxies one, not a fact source.

## 8. Implementation plan

Each step ends with the checks green and a row in `e2e/BENCH.md`.

**Built so far** (branch `nodefront`, 2026-11-29, for the Java builds' front ends): of step 1, the
`toolchain:node` kind (discovery, inspection, a catalog the pack serves from nodejs.org's index, jkd's
installer); of step 2, members from `package.json` with no `jk.toml`; of step 5, the install, build
and test actions with the keys of section 5 (npm only; no related-mode selection). The planning runs in Go inside jkd (`packs/node`); the Node host
of section 4, the facts and everything after step 2 are not started. Then (branch `tk-ts-build`,
2026-12-10) step 2's workspaces and step 5 but the tree's restore, as section 5's "Built" says;
then (branch `tk-node-restore`) npm's tree restored from the cache. Then (branch `tk-node-host`,
2026-12-11) step 1's host, for the build's type-check first: `runtime-hosts.md` 5.6 "As built".
Where it differs from section 4: the host runs on the Node the project's members are bound to
(discovered or from jk's store, as the pack binds it) and loads the project's own TypeScript, since
the check it answers is the project's `tsc --noEmit` and must give that compiler's verdict
(section 4's jk-provisioned Node and compiler stay the plan for facts, JK-QT4XD); it is a worker
pool scoped to the workspace, not a pack host speaking `pack/describe` (the planning stays in Go);
its first reservation is the action's estimate (512 MiB and 1 MiB per source file), not a flat
default. Its request surface is `worker/execute` with an `op` in the spec (`check` today): the
facts ticket adds ops to the same host. What it does not have yet: project references (`tsc -b`)
— a `tsc --build` script still runs as a command (JK-BEDVM).

**Exact facts, as built** (branch `tk-ts-exact`, JK-QT4XD). Where it differs from step 3:

- *The route.* A pack's descriptor may answer its exact tier on one of its worker pools
  (`graph.worker`: the pool, a reservation and a per-file estimate); jkd sends the pass as
  `worker/extract` (the pack contract's `ExtractParams` plus the worker's `exec` and the member's
  `cwd`) to a worker of that pool on the member's bound toolchain, leased, cancelled with `$/cancel`,
  retried on twice the ceiling after a heap-limit death and replayed once after any other, as an
  execution is (`internal/pack/graphworker.go`). The node pack names `node/ts`, so the pass runs on
  the same warm process, and the same builder program, as the workspace's type-check: on the test
  fixture a pass after the build takes 19 ms. The answer's fragments travel in `fragments` worker
  events of at most 8 MiB ahead of the result, since every message is one line under the
  framing's 64 MiB bound and a large project's answer is past it (typeorm's 3,294 files write
  32 MiB; three copies of it in one project, 9,880 files, 98 MiB; JK-1X0FS). A pass the compiler
  throws in answers an error of one line (what threw, and where), so the answer and `jk code
  status` say the pass failed and why: TypeScript 6 overflows its stack on an import chain of
  about 12,000 modules, in `tsc` too. Such a failure is the pass's answer on those files: jkd
  runs it again when the member's files or settings change, a build passes or the daemon
  restarts, not because a question asked (`internal/graphsvc/failed.go`).
- *The compiler.* The project's own TypeScript, never a jk-provisioned one, since its facts must
  agree with the verdict the build gives: 6.x and earlier through their JavaScript API, in the
  host; TypeScript 7 through its native API (below, "TypeScript 7.0's own API").
- *Which program reads a file* (6.x JS API): where an editor's language service reads it. The
  member's `tsconfig.json` (else `jsconfig.json`) project first; then the projects it references
  (`references`, at any depth, each with what it `extends`), so a solution's files are read in
  their own project; then the nearest configuration above the file, when it includes it; else an
  inferred program, as tsserver's inferred project: the member's loose files (an `eslint.config.js`,
  a `components.d.ts`, a script under `tools/`) as roots, with the nearest configuration's module
  resolution, paths, libraries and types (none: a bundler's resolution), JavaScript allowed and
  not checked. A project other than the member's builds a program only when it includes a file
  asked. An inferred program shares its project's parsed files, and a project read through its
  Vue tooling the plain project's (allowJs, checkJs and allowNonTsExtensions change no parse or
  bind). On Woodpecker CI's web member the inferred program of its 3 loose files costs 8–11% of a
  cold pass (3.11 to 3.38 s, 3.84 to 4.25 s in a noisier series) and 13% of its peak (737 to 830
  MiB), and the host's peak after an edit's pass falls (950 to 835 MiB: the plain program shares
  the Vue one's files); on typeorm (4 loose files of 3,297), about 1% and nothing. Only a file no program reads keeps the syntactic tier's facts, named (a
  component without its project's Vue tooling). The native compiler reads the member's project
  alone; a member without a configuration stays syntactic there, with a note.
- *The facts.* Declarations (classes, interfaces, type aliases, enums, functions, methods,
  properties, parameter properties, accessors, namespaces, variables) with visibility, signature,
  JSDoc and extent; references graded `bound` when the checker names the declaration, through
  import and export aliases to what they name (a call through a namespace import, a default
  import, a re-export under another name); `call`, `read`, `write` (an object literal's property
  on a contextual type), `type`, `inherits`, `implements`, `overrides` (a member against the
  same-named member of each heritage type), `import` and `exports` (the name a re-export gives is
  `inferred`); a string key (`o["k"]`) is the property the checker finds for it, as `o.k` is.
  A string literal type naming one is `bound`: an indexed access's key (`C["k"]`, the checker's own
  symbol for it, as the language service's rename has it) and a type argument whose parameter is
  constrained to `keyof` another argument or a type (`Pick<C, "k">`, `Own<C, "k">` for
  `Own<T, K extends keyof T>`; alone or in a union), the property of the type the checker gives
  that argument. The compiler checks each against the type's keys, so a rename edits it and its
  proof expects it; the language service's rename leaves the `Pick` key and its check then fails.
  Neither compiler's API gives the unresolved constraint, so its shape (`keyof T`) is read from
  the generic's declaration; a key of a parameter constrained to any key (`Omit`'s) names nothing.
  Ids are the syntactic tier's (`ts . . . \`src/shapes\`/total().`), so a file's exact fragment
  replaces its syntactic one declaration for declaration and the syntactic tier's anchors
  (environment, routes) stay, held by the exact declaration. A declaration in a dependency is named
  by its package (`ts npm typescript 6.0.2 \`lib/lib.es5\`/Array#`). Overloads carry no
  disambiguator (one id for all of a name's signatures), as in the syntactic tier.
- *An object literal's properties* (`tshost/contextual.cjs`) go to the declarations of the literal's
  contextual type, asked of the checker and then taken apart as it takes it apart: without null and
  undefined, a union's members narrowed by the literal's own discriminants, an intersection's parts, a
  type parameter by its constraint, an array's or tuple's element. Shorthand, methods, spreads and
  destructuring with defaults go the same way.
- *What a test puts in a module's place* (`tshost/mocks.cjs`). The objects that a mock's factory gives are
  followed within its file, and an export of a `__mocks__` file overrides the module's of its name; a
  factory that cannot be followed is a `may-use` edge with the context `stand-in`, which a rename's answer names.
- *A moved file's package entries* (`tshost/entries.cjs`) are edited by what each `tsconfig*.json` of the
  package writes from the file; what names it otherwise is a note of the answer to `Moves`.
- *What a build of the workspace wrote* (`tshost/sources.cjs`). A declaration in a `.d.ts` that a member's
  build wrote is named as its source's, by the first of these that tells: the declaration map; the
  outputs of the package's tsconfigs, their references and `extends` followed; the path (`dist/a.d.ts`
  for `src/a.ts`) for a file that looks like an output; in a bundle, the one module reached from the
  entry that declares the name. The reference has the context `built`; one that none tells keeps the
  built file's symbol, and the core counts it as a possible use of every declaration of the name
  (`graph.Unlisted`), so no answer is complete over it. The pass names the built files it read, and
  those an unresolved import would find (`ExtractResult.Beside`); the graph does not walk them, so jkd
  keeps their size and time and asks for the member again when one changes, comes or goes.
- *One extractor, every compiler.* `facts.cjs` may use only what the oldest compiler and the native view
  have: `TestTSHostFactsAskOnlyWhatACompilerHas` fails on any other name, and
  `TestTSHostFactsNewestReleases` (network, `JK_E2E_NETWORK=1`) reads the newest release of every minor.
  A compiler installed anew ends the host that loaded the old one (`WorkerReport.Retire`,
  `GraphSupport.Installed`).
- *Plain JavaScript* (section 6): a `.js` file the compiler checks (`checkJs`, or `// @ts-check`)
  is graded as TypeScript is. One it does not check is read by the same compiler: a name bound by
  scope or an import is `bound` (the binding is the language's, not a guess), a property access is
  `inferred`, and the file carries a gap saying why, so an answer resting on it is not complete.
- *A pass after an edit* (step 4, in part; JK-4A33C). The core asks for every file of the member;
  the host answers a file from its last pass while it is the same source file the builder program
  kept and nothing it reads changed what it exposes. An edited file is read again; when what it
  exposes changed, so is every file importing it, and from there each file importing a file the
  change reached whose own declaration signature changed or whose declaration file names a reached
  file: what a file reads of another's exports is what that declaration file says, so one that is
  the same and names none of them hands nothing on (`TestTSHostShapeReach`). Without declaration
  files (TypeScript 7's API emits none) and for a deleted file, every file importing it directly
  or through others (the importers as the checker resolves each import, so an `export *` chain and
  a module augmentation are followed). The rule before JK-4A33C, the files naming the changed
  file's declarations, missed facts: a file can read a changed member through another file's types
  without naming the changed file (typeorm: a method added to `OrmUtils` read 237 files then; the
  closure through every importer reads 3,032, the declaration files' reach 51, in 0.42 s). What
  a file exposes is its text less the bodies of functions with a declared return type and, on
  TypeScript 6, else its declaration file's signature (the builder's own `computeDtsSignature`, taken
  in the program before the edit and in the new one); TypeScript 7's API emits no declarations, so
  there a body edit under an inferred return type reads the importers again. A created or deleted
  file re-resolves every kept file's imports (a new file an import finds, one gone); a changed script
  or a module declaring globals or augmenting another, or other options, reads everything again
  (`TestTSHostShapeCutoff`, each case on 6.0.3 and 7.0.2 against a cold host's fragments and errors;
  `TestTSHostFactsReuse`). The host drops `stripInternal` and `removeComments`, which only shape an
  emit it never makes and would hide from a signature an `@internal` type or an inherited comment.
  The check's builder starts from the same signatures, so a body edit checks the edited file alone
  (typeorm: 1 of 3,587 files, 0.2 s, where the builder's first edit after a cold check took its
  text hash for a signature and checked every importer), and the importers a change of shape or a
  deleted file reaches start from theirs, so a changed export checks where it reaches (typeorm: 43
  to 50 files, not 3,032; `TestTSHostCheckAfterAShapeChange`). Each fragment is written in one canonical
  order (declarations and references by span, the symbol table in first use), so a file whose facts
  did not change keeps its digest whatever the checker met first (`TestTSHostFactsCanonical`). A pass after the
  build's check, with nothing changed since, reads the check's own program and checker, not a new
  one's; a file's errors are the builder's (`TestTSHostFactsKeepTheChecksProgram`,
  `TestTSHostFactsErrorsAreTheChecks`). The call names the digests of the fragments jkd holds
  still current (`Held`); the host answers each of its fragments that is byte for byte one of
  them by the digest (`Same`), so an edit's answer carries the files it read again
  (`TestTSHostFactsByDigest`, `TestExactTierByDigest`). Two seconds idle, the host runs one
  compacting collection, giving back the pages its peak took. Not built: the core asking for the
  changed files alone.
- *A pass on a host that has just started* (JK-R1H4J). A host ended while idle, given back under
  memory pressure, or started by a daemon that just started holds no facts, and read all of
  typeorm's 3,288 files again after a rename or a signature change (6 s of the call's 10). Each
  answer now names its *basis* (`ExtractResult.Bases`): one identity of every input a program's
  facts are a function of, the host's own code, the compiler's root and version, the options, the
  root names and project references, the installed tree's records (`node_modules/.package-lock.json`
  and the other managers' state, and each `package.json`, from the project's directory to the
  filesystem's root), the workspace root, and the path and text digest of every source file the
  program holds, the lib and `node_modules` declaration files among them. jkd keeps with each
  fragment the digest it came as and that basis (`table.json`, so a daemon that starts still has
  them) and sends them back beside `Held` (`ExtractParams.HeldBases`), leaving out a file the pass
  located a problem in (an answer by digest carries no diagnostics). The host records the basis of
  the first program it makes for a project, the tree before the change as the proof builds it; on
  the first pass it takes jkd's fragments held under that basis as the facts of that program's
  files, without reading them, then runs the usual rule above from that program to the pass's:
  the files the change reaches are read again, a created or deleted file re-resolves each kept
  file's imports (a held one's imports as the first program resolved them, against the pass's),
  and other options read everything again. On typeorm (two rounds, alternated with the code
  before): a signature change on a cold host or a cold daemon 9.5–11.5 s to 3.8–3.9 s, its pass
  6.1–7.0 s to 0.48 s; a rename's pass 2.6–2.9 s to 1.7–1.9 s (its call stays 9.4–10.7 s: the
  proof's program before the change and its check of the 2,294 files the class reaches); a move's
  call 3.6–3.8 s either way (it does not wait for the pass, which takes 4.4 s and reads the moved
  file's 1,950 importers again). After each, cold, every file's fragment digest equals a recompute's
  with nothing held (`TestTSHostFactsSeed` holds the same on the seed).

  Why it is sound. A file's facts are a function of the program's inputs, and the basis names every
  one: two programs of one basis are the same program, so a fragment read under a basis is the
  fragment the host would read under it now, byte for byte (each is written in one canonical order).
  The host asserts nothing else: the held fragment is only answered by its digest (`Same`), so jkd
  keeps what it already holds, and a digest jkd does not name now, or names under another basis, is
  read again. From the first program on, the rule is the warm host's, whose soundness is above. A
  moved file is a deleted file and a created one: the deleted file's importers, directly and
  through others, are read again, the moved file is new and read, and each held file whose imports
  resolve elsewhere now is read; a held fragment of the old path is not asked for. Where no basis
  can be named the host reads every file, as before: TypeScript 7's native compiler (its programs
  hold no file versions), a project with Vue components, a host whose first program is already the
  tree after the edit (an edit by hand with no proof before the pass), and the first pass after the
  host's code or the compiler changed.

  Rejected: holding the facts in the host across its restart (a file per project the host would
  write and trust, with the same identity question, and a second store beside jkd's); keying a held
  fragment on its own file's digest and its imports' (a file reads its importees' declaration files
  transitively, globals and the lib, so that key is the basis in pieces, and gets a module
  augmentation wrong); keeping the host alive longer by a blanket timer (memory: 0.8 GiB resident
  idle on typeorm, for every project an agent ever touched).
- *The skipped directory.* `node_modules` is named in the pack's `graph.skipDirs`: no member's own
  sources are there.

*Acceptance* (the epic's item 0): a TypeScript package (tests on Node's own type stripping) and a
checked JavaScript one (JSDoc types) build, test and answer `usages` at the exact tier, every site
bound, through `jk code`, `-O jsonl` and MCP, offline on the seed (`TestNodeTSAndJSAcceptance`); a
7.0 package answers at the exact tier, complete, every site bound (`TestNodeTS7AnswersExact`).

*Rename* (`docs/design/refactoring.md`): `jk code rename` and MCP `rename` plan from these facts
and keep the edit only once the host's proof of the edited tree holds (no file the change can
reach has a new error: `docs/design/refactoring.md`, "A pack's proof"), or, where the host cannot
tell, the build's type-check of the edited tree on the host passes. An aliased import or re-export keeps its own name (`export { total as sum }` becomes
`export { sumAreas as sum }`), as tsserver's rename does by default.

*Why a member's rename is proven over every file its class reaches* (JK-TYQ90, 2026-12-14). The
bench's rename of `ColumnMetadata.getEntityValue` is proven by checking again the 2,294 files its
class's declaration file reaches (5.1 s), not the files that spell `getEntityValue` or the new name.
Checking only the files that mention either name as an identifier or a string key is not sound,
and no cheap test says when it would be:

- *Structural typing.* `const h: HasArea = new Shape()` in a file that imports `HasArea` from one
  module and `Shape` from another spells neither name, and is an error once `Shape.area` is renamed
  (the host's own test, `packs/node/proof_test.go`, has the one-file form). The same holds for an
  argument passed where an interface is expected, a return type, a generic constraint, `implements`
  against an interface declared elsewhere, and `satisfies`.
- *Names made from other names.* `` `get${Capitalize<K>}` `` over `keyof C` turns `area` into
  `getArea`: a file calling `getArea()` spells neither name. A mapped type (`{ [K in keyof C]: … }`,
  `Pick<C, Names>` with `Names` declared in a third file), an indexed access through a key type
  declared elsewhere, and `keyof C` flowing into a parameter do the same without a template literal.
- *Declaration merging* and module augmentation add members to the class from other files; those
  spell the name and would be kept, but what they merge into is again reached structurally.

Deciding "the class never reaches a mapped, template literal, `keyof` or indexed access type, nor
an assignment to another type" is a question about the checker's instantiations, which happen at
inferred call sites (typeorm's `FindOptionsWhere<Entity>`, a mapped type over an entity's members,
is instantiated wherever a repository is queried): answering it means checking those sites, which
is the cost it would save. A syntactic stand-in (the program declares no such type at all) never
holds on typeorm. So a member's rename is checked over the files its declaration reaches, and on a
class most files read that is close to the whole project.

**TypeScript 7.0's own API** (branch `tk-ts70-exact`, 2026-12-12, JK-3XAH3). What was true on
npm that day: `latest` is 7.0.2 (2026-07-08), `beta` 7.1.0-beta (2026-10-20), `rc` 7.1.1-rc
(2026-12-04), `next` a daily 7.2.0-dev. 7.0.2's package exports its native compiler's API as
`typescript/unstable/sync` (and `unstable/async`, `unstable/ast`, `unstable/ast/is`, …): the same
session over stdio as 7.1's `typescript/sync`, with a checker (`getSymbolAtLocation` on one node or
an array, `getAliasedSymbol`, `getResolvedSignature`, `getTypeAtLocation`, `getPropertyOfType`,
`getContextualType`, `getExportsOfModule`, …), programs with diagnostics and snapshots updated by
file changes. It lacks 7.1's `batch` and calls `createSnapshot` `updateSnapshot`; 7.1.1-rc's other
difference the extractor meets is a heritage clause's entry (a type reference in 7.1, an expression
with type arguments in 7.0 and 6.x). Section 2.5's "7.0.2 has no API" was wrong.

So the three routes the ticket weighed had a fourth, which won: **the project's own 7.0 through its
own API.** (a) a compiler jk fetches (7.1 or 6.0, pinned and hashed in its store) while the project
builds with 7.0; (b) 7.0's `tsc --lsp` as an oracle; (c) nothing until 7.1 is `latest`. Measured
on ky (1feef4d) and nest (f4ec6fd), Node 24.15.0, every compiler on the same checkout and options:

| Spike extractor (section 2's, each identifier's binding by position) | ky: wall, tree peak | nest: facts, wall, tree peak |
|---|---|---|
| 6.0.3, JS API | 2.69–3.05 s, 535–537 MiB | 5.9–6.4 s, 8.57–8.73 s, 1.24 GiB |
| 7.0.2, `unstable/sync` | 1.45–2.14 s, 518–546 MiB | 5.0–5.4 s, 8.61–9.02 s, 1.48–1.52 GiB |
| 7.1.1-rc, `sync` | 1.38–1.89 s, 523–553 MiB | 4.7–5.7 s, 7.63–8.72 s, 1.27–1.37 GiB |

Three alternated rounds, load 3–6.6 (other agents' work; no quiet box). nest's wall includes a full
semantic check after the facts. 7.0.2 without `batch` asks each alias and overload one call at a
time (about 27 µs a call against 4 µs per node in an array of 20,000, measured on ky) and is as fast
as 7.1.1-rc within the noise.

What differs between the project's 7.0.2 and the compiler (a) would read facts with, position by
position (the spike's comparison) and in jk's own fragments (the host's, below):

| | 7.0.2 against 7.1.1-rc | 7.0.2 against 6.0.3 |
|---|---|---|
| ky, nest: references to a declaration in the project (positions) | 23,656 of 23,656; 114,818 of 114,821 equal | the same |
| ky, nest: resolved overloads (positions) | 941 of 1,237; 3,583 of 5,114 equal: the rest are default-library declarations moved a line or more (7.1's `lib.*.d.ts` differ), 76 and 9 into `lib.dom.d.ts` at another place | 1,241 of 1,241; 5,111 of 5,125 (14 resolved to another overload or file: `Buffer` for an ES5 type, `https` for `http`) |
| jk's fragments: declarations | equal (1,145; 27,830) | 3 of nest's differ |
| jk's fragments: references | equal but every reference into the default library: 1,009 of ky's 3,807, 8,184 of nest's 72,762 name it under the fact compiler's version (`ts npm typescript 7.1.1-rc lib/lib.es5/…`) | the same, and 60 more of nest's differ |
| compiler errors in the files (a file with one is partial) | equal: none; 21 in 9 files | none; 185 in 14 files (164 more, of type-only names used as values or namespaces) |

So (a) gives facts the build does not see: ids that name another compiler (the version is in every
default-library id, so an answer would name it where nobody asked) and, for 6.0, errors the
project's compiler does not report. It also needs what the owner has not decided: a download of
35 MiB (7.1.1-rc's package and native binary per platform) or 24 MiB (6.0) that the person did not ask
for. (b) was not measured again: the spike's 9–12× the API's time in bulk on ky and about three
minutes extrapolated on nest are the server asked position by position, and here the API answers
from the same compiler. (c) leaves every new project syntactic until Microsoft moves `latest`.

*Built:* the host's native route (`tshost/native.cjs`). A 7.x compiler is a `NativeCompiler`:
checks still run its `tsc`; for facts the host keeps one API session per compiler (its native
`tsc --api` a child of the host, which inherits `GOMEMLIMIT` from the lease, and whose memory jkd
counts with the host's tree), and per pass a snapshot of the member's tsconfig project told which
of its own files changed, were created (the configuration's file list) or deleted since the last;
a change to `tsconfig.json`, `jsconfig.json`, `package.json` or the installed tree's record (npm's
`node_modules/.package-lock.json`, pnpm's, Yarn's, Bun's lock) reads everything again and starts a
new epoch of the facts cache. The facts are `facts.cjs`'s, read through a view of the native
checker in the JavaScript API's names: a file's identifiers, names and string literals asked in one
array, symbols wrapped once per snapshot with their declarations resolved to the snapshot's nodes,
a constructor's symbol through its class's `__constructor`, a binding pattern's hole (a nameless
binding element in 7.x) skipped. The fragments name `typescript 7.0.2`, the project's own. A
TypeScript 7 that exports neither entry answers syntactic with a warning saying so. Tests:
`TestTSHostFacts*` run on every compiler of the seed; `TestNodeTS7AnswersExact` through jk.

The first answer's cuts (above, "Exact facts, as built") on the native route: the fragments kept
as text and written in pieces, the walk's one switch on a node's kind, answering by digest what jkd
holds, and the idle collection are the shared extractor's and the host's, so they hold for both
routes (`TestTSHostFactsByDigest`, `TestTSHostFactsInPieces`, `TestTSHostCollectsWhenIdle` run on
6.0.3 and 7.0.2); a digest is only ever of the text the pass itself wrote this time or kept from a
pass whose reuse the cache allowed. Keeping the last program is the native compiler's own: a pass
that finds nothing changed takes a snapshot told of no change, and the compiler keeps its program
and checker (on nest's 1,201 files, the same 25,286 type queries and every file's errors: 1.0-1.2 s
after an edit, 0.35 s unchanged; `TestTSHostFactsNativeKeepsTheLastProgram` holds the host's
account of it). What does not carry over is the pass reading the check's own program: the native
check is its `tsc` run as a process of its own, so the first pass after a build has a checker of
its own to fill.

*Bounded, and Windows.* The API is synchronous, so a compiler process that stops answering would
block the host's one thread for good. The host notes the process's pid as the API starts it, marks
progress at the snapshot and at every file, and a watchdog thread stops the process when a step
outlives 120 s; the blocked read fails, the session is dropped, and the pass answers a warning, its
member syntactic (`TestTSHostFactsNativeAPIThatHangs`). On Windows 7.0.2 does not follow a created
or deleted file it is told of (probed: a new script never entered the program, a deleted file stayed
in it even after `invalidateAll`; the path's form made no difference), so there a created or
deleted file reads the project again in a new process, a new epoch (`TestTSHostFactsReuse` on the
Windows lane).

The host itself (`worker/extract` over every tracked code file, the member's own `tsconfig.json`;
`hostbench.cjs` beside `run-host.sh` in the branch's scratch; three alternated rounds, load 1.8–3.0,
each run's answer checked; peak of the host's process tree):

| | ky (31 files answered): cold, unchanged, a body edit, its revert, peak | nest (1,201): the same |
|---|---|---|
| 6.0.3, JS API | 0.60–0.66 s, 11–19 ms, 106–112 ms, 104–110 ms, 393–406 MiB | 4.98–5.73 s, 0.81–0.86 s, 1.20–1.39 s, 1.07–1.25 s, 1.47–1.49 GiB |
| 7.0.2, `unstable/sync` | 0.26–0.29 s, 9–12 ms, 56–67 ms, 60–64 ms, 281–301 MiB | 4.08–4.11 s, 0.74–0.79 s, 0.98–1.01 s, 0.96–1.03 s, 1.56–1.66 GiB |
| 7.1.1-rc, `sync` | 0.30–0.32 s, 16–21 ms, 75–77 ms, 76–80 ms, 293–300 MiB | 4.32–5.01 s, 0.87–1.21 s, 1.12–1.85 s, 1.10–1.34 s, 1.54–1.59 GiB |

A body edit reads the edited file alone where its shape is its text's (JK-4A33C); under an inferred
return type, its importers too (on TypeScript 6 the declaration signature spares them). A change of
the options or the installed tree starts a new compiler process: 7.0.2 keeps a session's first
options through `invalidateAll` (probed with a new `noUnusedLocals`). On nest the native route's tree holds about 0.1 GiB more than 6.0's (the API
client's decoded trees beside the native process); not cut here.

Not built: facts of a project with references (JK-BEDVM), acquired `@types` and the runtime origin
question (step 6), the extraction of a config-less member through an inferred program (JK-YKMXS).

**Vue single-file components** (branch `tk-vue-sfc`, 2026-12-14, JK-0A3PZ). A `.vue` file is
blocks: `<template>`, `<script>`, `<script setup>`, styles and custom blocks.

- *Syntactic tier* (`internal/graph/extract/syntactic/sfc.go`). The top-level blocks are found as
  Vue's SFC parser finds them (a template's own nested templates counted, comments skipped, a
  script's content raw up to its closing tag); the script blocks with code in the file (not `src=`)
  are parsed as one file of their language (`ts`, `tsx`, else JavaScript; another `lang` is not
  read) whose every byte outside them is a space but line ends, so lines and byte columns are the
  component's, CRLF included. The component declares itself, its module's default export
  (`ts . . . \`src/X.vue\`/default.`, kind `constant`, subkind `component`), at its first block's
  tag name: what a default import of it names. The module is the path with its `.vue`, as the
  compiler names it. Template expressions are not read at this tier.
- *Exact tier* (`packs/node/tshost/vue.cjs`). When the project installs vue-tsc (or
  `@vue/language-core` and `@volar/typescript` alone), the host loads them from the project, never
  its own copy, and builds the member's program through their `proxyCreateProgram`, the route
  `vue-tsc` itself takes: the configuration is parsed with the extensions the tooling claims, so
  its file list holds the components, an import of `./X.vue` (or one through `paths`) resolves, and
  each component is the TypeScript the tooling generates from it, script and template, with a map
  back (Volar 2.4's language holds both; 2.5, from vue-tsc 3.4.5, gives the scripts by file name).
  The facts walk the generated file; a name is kept only where a mapping a reference may
  follow (the tools' own find-references test: `navigation`) carries it to the same text in the
  component, and a declaration only where its name, and the names of the declarations around it
  that its id names, map so (`__VLS_Props#id` is no declaration). A template's use of a script
  binding (`{{ title }}`, `@click="load"`, `api.getRepo(2)`) is so bound, at its place in the
  template; the type query the generated code wraps a template value in is a use as a value. A
  default import of a component names the component's own declaration. The program is a project of
  its own beside the plain one a `tsc --noEmit` check reads (that check never holds a component).
  Errors come back located in the component, through the tooling's own diagnostic map.
- *Without the tooling*, or on TypeScript 7 (the tooling patches the JavaScript API's
  `createProgram`; the native compiler has none), components keep the syntactic facts, the pass
  says how many and why in one `info` note, and a "Cannot find module" for an import of a
  component that is there (relative, or through `paths`) is dropped as no error of the project:
  its own checker, vue-tsc, resolves it.
- *What a template uses* (`packs/node/tshost/components.cjs`, JK-J1KSG). The generated code differs with
  each line of vue-tsc, so the facts do not depend on where it writes a name: what it does not carry is read from
  Vue's own tree of the template (`<repo-card>` for `RepoCard`, `:sub-title` and `v-model:x` for a prop, `@done` for an
  event, `#extra` for a slot, a `:label` with no value). A component's props, events and slots are declared as
  `default.label.`, `default.emits.done.` and `default.slots.extra().`, whatever form declares them. A rename keeps the
  hyphenated spelling (`RefactorRules.hyphenated`). Read alike with vue-tsc 2.0.24 to 3.4
  (`TestTSHostVueVersions`: the last of each line, once, after edits and in new programs); with a version before that
  the components keep syntactic facts and the pass says so. A template in another file or language, and a name of
  the script that a template writes and no reading placed, is a gap: the answer is not complete.
- *One component, generated more than once*. The tooling (to 2.2) generates other code for a component it has
  generated twice, and Volar hands on the file it made first, so the map is kept with the file it was made for.

Measured on Woodpecker CI's web UI (Vue 3.5, TypeScript 6.0.3, vue-tsc 3.4.0; 70 TypeScript files
and 107 components; one host, `hostbench`-style driver, three runs, load 22–40 from other work):

| | before | after |
|---|---|---|
| the exact pass's problems | 67, all "Cannot find module './X.vue'" | 0 |
| files answered exactly | 67 (no component) | 174 (107 components) |
| pass wall, cold | 1.40–1.55 s | 3.34–4.19 s (`vue-tsc --noEmit` alone: 3.09–3.53 s, 0.67 GiB) |
| host tree peak | 516–522 MiB | 732–737 MiB |
| `usages WoodpeckerClient.restartPipeline` | 0 sites ("Nothing uses it") | 1 site, bound, in `PipelineWrapper.vue` |
| `rename WoodpeckerClient.restartPipeline` | refused: the build's vue-tsc fails at the component | 2 edits in 2 files, proven by the build |

A pass after a component's edit reads that component again (the others are kept): 0.1 s on the test
fixture (`TestTSHostVueFacts`). Tests: `sfc_test.go` (blocks, languages, CRLF, positions),
`TestTSHostVueFacts` and `TestTSHostVueWithoutTooling` (6.0.3 and 7.0.2), `TestNodeVueComponents`
(usages, the pass's problems, rename and its proof through jk), on the Node seed's `fixtures/vue`
(TypeScript 6.0.3, vue 3.5.47, vue-tsc 3.4.0) and `fixtures/vue20` to `vue33`, the last vue-tsc of each older line; the
tests skip without them, and fail in CI.

1. **Node toolchain and host skeleton** (JK-7NRBK): `toolchain:node` in the store (discover, pin,
   download, verify); a Node pack host speaking `pack/1` over stdio (`pack/describe`, hello,
   `worker/report`, `worker/trim` at `gc` and `drop`, idle-out); its descriptor; jkd's lease on
   host plus child. Test: a fixture host starts, reports, trims, idles out, recovers from a kill.
2. **Members and planning from `package.json`**: `workspace/members` from `workspaces` and
   `pnpm-workspace.yaml`; `member/read` of scripts, the lock and the tsconfig graph; zero-config
   (no `jk.toml`). Test: ky, nest and express fixtures (reduced) list their members.
3. **Exact facts** (JK-QT4XD; built on the 6.x JS API, "Exact facts, as built" above): `graph/extract` tier `exact` through the 7.1 API, one fragment per
   file, SCIP-shaped ids (`npm <package> <version> <path>/<descriptor>`, overloads disambiguated by
   declaration order), implements and extends edges, resolved overloads; the 6.0 fallback; the
   compiler named in every answer. Test: the prototype's comparison as a test on a reduced fixture
   (the two compilers agree), and through jk: `graph/usages` exact on a TypeScript member.
4. **Incremental**: changed files to a snapshot update; re-extract the file and, when its exports
   changed, its importers. Test and measure: nest's one-file edit under 0.6 s to fresh facts.
5. **Build and test** (JK-WJTE3): install, build, type-check and test actions keyed as section 5;
   the tree restored from the cache in a fresh worktree; selection through the runner's related
   mode. Test: a no-op build and test start no Node process; nest's numbers against the tools.
6. **JavaScript**: the `inferred` grade for `.js`, acquired `@types` in jk's store, the runtime
   origin question as a permissioned tool. Test: express answers say their tier.
7. **Cross-language anchor**: a route or API anchor linking a TypeScript member to a Java or Go
   member in one workspace (the epic's second acceptance item).
   *Built at the syntactic tier (branch `tk-ts-anchors`): TypeScript and JavaScript routes served
   and requested, environment reads, Go servers' routes; a TypeScript client links to a Go server
   (`docs/plan.md`, "Code-side anchors"). Java servers' routes (Spring, JAX-RS, Micronaut,
   Helidon, Javalin, Vert.x; branch `tk-routes-more`): a TypeScript client links to a Spring
   controller, under the context path its module's configuration sets. A prefix applied in
   another file (Express's `use`, Fastify's `register`, Nest's global prefix and modules, chi's
   `Mount`) is a mount the graph service applies.*
8. **The oracle tier** for a long-tail language, on these rules (JK-ED02F), measured per server.
9. **Bench rows**: scoreboard (wall, memory, resident against the project's own tools) and agent
   bench rows.

## 9. Questions for the owner

1. **Beta API.** Built on what the project has: 7.0's API is exported as `unstable`, 7.1's is a
   release candidate (7.1.1-rc, 2026-12-04). The host reads both; a later release that changes the
   API's shape fails the member's pass with the host's error until the host follows it. Accept
   the project's own unstable API as the source, as 7.0 projects now get it?
2. **Node in the host, or Go speaking the API directly?** Node now (Microsoft's client, the
   supported route; costs about 0.75 GiB on nest). A Go client would drop Node from the graph's
   path but tracks an unversioned protocol. Revisit when the protocol is versioned?
3. **jk-provisioned TypeScript for facts**: not needed, since every TypeScript since 7.0 exports
   its API and earlier ones have the JavaScript API; measured against the project's own compiler,
   another's facts differ (section 8, "TypeScript 7.0's own API"). Closed unless a compiler with
   neither turns up.
4. **Acquiring `@types` for JavaScript** from the registry into jk's store (network, as tsserver
   does): acceptable, and on by default?
5. **Caching `node_modules`** as an install action's output: built for npm (section 5,
   "Restoring `node_modules`"); disk per lock, shared by file. Wanted for pnpm, Yarn and Bun too?
6. **Memory**: a TypeScript workspace of nest's size costs 2.0–2.5 GiB at its graph's cold
   extraction and about 1.7 GiB while warm. Is a 4 GiB default lease per Node host acceptable on the
   machines you target, beside the Java host?

## Prototypes (`docs/spikes/typescript/`)

| File | What |
|---|---|
| `facts-ts6.mjs` | (a1) whole-project facts and one-file edits through the 6.0 JS API (LanguageService) |
| `facts-ts71.mjs` | (a2) the same through the 7.1 native API (`typescript/sync`, batched requests) |
| `scip2facts.mjs` | decodes a SCIP index into the same shape |
| `lsp-client.mjs`, `lspcmp.mjs` | (b) a minimal LSP client: definition at sampled references, implementation, references, an edit; classification against the compiler |
| `compare.mjs` | position-by-position comparison of fact files |
| `jsstats.mjs`, `js-origin.cjs`, `js-tests.sh` | plain-JavaScript binding rates, the live-runtime origin probe, single-test timing |
| `harness.sh`, `install-bench.sh` | build and test through keyed actions against the tools; install timings |
| `run-*.sh`, `diags.mjs` | the drivers used for the tables; a diagnostics summary used to fix the configs |
| `meas.go` | wall, CPU and sampled process-tree peak RSS of a command (`go run meas.go <cmd>`; build-tagged `ignore`) |

They assume a scratch root at `/var/tmp/q5` with the tools installed as section 1 says; they are
measurement scripts, not product code.
