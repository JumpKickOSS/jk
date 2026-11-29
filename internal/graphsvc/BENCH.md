# graphsvc measurements

AMD Ryzen 9 7900X (12 cores, 24 threads), 31 GiB, Fedora 45 (Linux 7.3.4), btrfs on NVMe,
go1.27.3, GOMAXPROCS 24, 2026-11-27. The measured tree is a `git archive` copy of this repository
at `41a5898` in `/var/tmp` (641 files tracked by the service, 485 Go files read by the host pass,
55.6k nodes and 287k edges with exact facts). "Before" is the code at `41a5898` (run from a second
copy), "after" the working tree of this change. Another agent was building on the machine for most
of the session (load average 2 to 38); the after/before tables below were taken at load 1 to 9
unless marked, and single figures are good to about ±20 %. Everything is in-process (tests in this
package): nothing here went through `jk`/`jkd`, so the e2e numbers in `e2e/BENCH.md` are not
re-measured (see "What is not in these numbers").

The exact tier in these runs is `gograph.Member` (internal/gopack/gograph) called in-process the
way the Go pack's graph/extract would call it once it delegates to it, with the fragments going
through the same JSON wire form (protocol/graphwire) as the pack contract. "Legacy" is the pack's
graph/extract as of `41a5898` (`legacyExtract` in exact_bench_test.go, a copy of its pass loop).

## Reproduce

```
# the service: first question, exact pass, edits, restart in-process, unload, queries
JK_GRAPHSVC_DIR=<copy> JK_GRAPHSVC_EXACT=1 JK_GOCACHE=<dir> JK_GRAPHSVC_STATE=<dir> \
  go test ./internal/graphsvc -run TestIndexDirectory -v
# a daemon restart in a fresh process, from the state the run above left
JK_GRAPHSVC_DIR=<copy> JK_GRAPHSVC_EXACT=1 JK_GOCACHE=<dir> JK_GRAPHSVC_STATE=<dir> \
  go test ./internal/graphsvc -run TestRestartFootprint -v
# one exact pass, legacy and Member, per pass; JK_GOCACHE=cold gives each arm an empty cache
JK_GRAPHSVC_DIR=<copy> JK_GOCACHE=<dir|cold> go test ./internal/graphsvc -run TestExactPassProfile -v
# syntactic recall and precision against the exact tier (also runs in the normal suite)
JK_RECALL_DIR=<copy> go test ./internal/graphsvc -run TestSyntacticRecallOnRepository -v
```

## 1. A question never blocks on the exact tier

Before: `internal/front` answered every graph question through `Settled` under a 60 s timeout
(`settleWait`), so the first question on a fresh tree waited for the first exact pass, which took
longer than 60 s on a cold build cache (70.7 s in e2e/BENCH.md; 88.7 s in-process below), and then
answered from syntactic facts anyway. That is why the orchestrator saw exactly 1:00.03 and a
syntactic answer.

After: `Service.Answer` refreshes, waits for a pending pass at most `Config.AnswerWait` (1 s), not
at all when the pass is expected to take longer, a quarter of it when there is no estimate, and
says which tier answered, how far the pass is, and that asking again gives the exact answer.
`internal/front` must call it (see the report); measured in-process:

| First question on a never-indexed tree (warm Go build cache) | Before | After |
|---|---|---|
| Wall | up to 60 s (the e2e run: 60.0 s), then syntactic | **2.2 s**: syntactic index 1.95 s + 0.25 s look at the pass |
| `Store.PutBytes` uses in that answer | 1 (of 23) | **23 of 23** (1 declared, 22 inferred), `complete false` |
| What it says | "exact pass pending for member ." | tier `syntactic`, "exact pass pending (member . running 250ms (no earlier pass to estimate from)): this answer is from syntactic facts only (graded declared, inferred or ambiguous, never bound); ask again for the exact answer once it lands" |
| Asking again after the pass (1.4 s later) | 30 ms, exact | 7 ms, tier `exact`, 23 bound, `complete true` |

`Status` shows the pass: member `.`: "exact pass running 280ms (no earlier pass to estimate from)";
after one pass the estimate is the last wall ("running 1.2s of about 4.1s").

## 2. Syntactic recall (Go methods of this repository)

`TestSyntacticRecallOnRepository`: every method (and function) declared in the module with at least
one exact use (go/types, host platform); a site is a file:line:col; precision counts syntactic sites
in files the exact tier read. Same tree, same exact facts.

| | Before | After |
|---|---|---|
| Method sites found (recall) | 7,544 of 11,443: **65.9 %** | 10,831 of 11,443: **94.7 %** |
| Precision, all syntactic method sites | 99.1 % | 81.7 % |
| — declared (bound by syntax: receiver or variable of known type) | 6,513 sites, 100 % | 6,513, 100 % |
| — inferred (one candidate) | 1,097 sites, 94.0 % | 3,114, 90.9 % |
| — ambiguous (2 to 4 candidates, one edge each) | 0 | 3,626 edges, 41.0 % |
| Methods with exact uses and no syntactic one | 500 of 2,488 | 117 of 2,488 |
| Function sites (recall / precision) | 98.6 % / 100 % | 98.6 % / 100 % |
| `Store.PutBytes` | 1 of 23 | 23 of 23, all correct |

Why `Store.PutBytes` linked once: the 22 other calls are on variables whose type the syntax cannot
know (`s := newStore(t)`, `f.store` of a fixture built elsewhere); the extractor emits them as a
Unique name mention `PutBytes` (kinds method and field), and the name has two declarations in the
repository, the method and the `cacheprog.Stats.PutBytes` int64 field, so the linker dropped every
one. The linker now narrows a Unique name with several candidates: for a call, to callables; then
to candidates in the file's own package or a package it imports (both read from the fragment: the
package clause and the import mentions, so no format change). One left is inferred; two to
`graph.MaxUniqueAmbiguous` (4) are linked ambiguous; none plausible or more than 4 still links none.
Ambiguous edges are graded and rendered as leads, never counted as complete. Caps measured: 1 →
recall 81.7 % precision 97.1 %; 2 → 88.5 % / 90.8 %; 3 → 91.3 % / 86.3 %; 4 → 94.7 % / 81.7 %;
8 → 97.3 % / 75.0 %.

## 3. The exact pass

### Where the 70.7 s went (cold build cache, before)

`TestExactPassProfile` (legacy arm, `JK_GOCACHE=cold`, load 9 → 38 during the run):

| Pass (main module unless named) | Packages loaded | Files read | Wall |
|---|---|---|---|
| host | 56 | 485 | 14.0 s |
| GOOS=darwin / windows / freebsd / solaris / plan9 | 8 / 8 / 3 / 2 / 2 | 7 / 12 / 2 / 1 / 1 | 9.7 / 10.7 / 11.7 / 14.7 / 9.5 s |
| -tags=race | 1 | 1 | 10.5 s |
| 8 nested modules (testdata, spikes; one uses cgo) | 1–8 each | 1–14 each | 0.05–0.6 s, cgoref 6.8 s |
| **Total, in sequence** | | **548** | **88.7 s** |

Almost all of it is `go list -export` compiling export data: for the host, the repository and its
standard-library closure; for each other platform the whole closure again (the packages with
platform files are internal/daemon, internal/proc, internal/term, internal/transport, internal/cas,
… whose closures are most of the repository); for `-tags=race` everything again, because a build
tag changes every compile's cache key. Type-checking and emitting all 548 files took about 0.4 s of
it (the warm host pass is 0.53 s including go list). Fragment JSON encode, decode and linking in the
service are another ~0.9 s on a first pass (below).

### What changed (gograph.Member)

- Host pass: one `go list -export -deps -test` without type-checking, then each target package is
  keyed by its files' contents and its direct imports' export files; only targets whose key moved
  are parsed and type-checked (in parallel, imports from export data shared per pass). Fragments
  are kept in binary form between calls; type-checker state is dropped when the call returns.
- Implements to interfaces of packages the type's package does not import are computed from
  per-package method-set summaries (exported methods by alias-free signature), so a package
  checked earlier keeps its share. This also fixes a legacy bug: its cross-package implements
  edges (go/packages' `types.Implements` between types seen through different test-variant
  instances of shared dependencies) differed from run to run on the same tree (for example
  journal.Recorder → daemon.Recording present in one run and absent in the next). Member's facts
  are identical run to run (digest checked over 3 runs) and contain every edge any legacy run
  produced (548 files compared: 546 identical, 2 with 5 more implements/overrides edges, for
  pipeline.Pipeline → front.Pipeline, plus the 3 never-built fixtures the legacy copy here did not
  report).
- Other platforms and tags: only files the host does not build; one `go list -deps` per platform
  without `-export` (nothing compiles), all at once and beside the host's type-checking; each file
  goes to the first platform that builds it; those targets are type-checked from source, their
  dependency closure (standard library included) without function bodies, at most two passes at a
  time, with a parse cache shared between passes.
- Nested modules run concurrently (8 at a time); one whose files, go.mod, go.sum and go.work did
  not change since the last call (and that replaces nothing with a local directory) answers as
  last time without running go list.
- The service decodes only fragments that differ byte-for-byte from the member's last answer.

### Before and after

| Exact pass, whole repository | Before (legacy, in sequence) | After (Member) |
|---|---|---|
| First pass, cold `GOCACHE` | 88.7 s | **15.6 s** (host 11.0 s compiling std + repo export data; nested modules beside it, the cgo one 12.5 s); 17.9 s in the service run |
| First pass, warm `GOCACHE` | 1.9 s | **1.0–1.1 s** in the extractor; 1.4 s in the service (+0.19 s JSON decode, +0.53 s apply) |
| First pass after `go build ./...` + `go test -run XXX ./...` through `jk-gocacheprog` (same `GOCACHEPROG` for the extractor) | not measured | **1.08 s** (host pass 0.43 s, go list 0.19 s); `go list -export -deps -test` alone 0.34 s |
| Nothing changed | 1.9 s | 0.31–0.40 s (no package checked; go list host 0.15 s, platform listings 0.08 s beside it) |
| Edit of a leaf package (`cmd/jk-gocacheprog/main.go`, a function appended) | e2e: 4.1 s; in-process ≈ 1.9 s + decode/apply | **0.38–0.40 s** in the service (extractor 0.26–0.27 s: 1 package checked, 59 reused; JSON encode 0.11 s; decode 5 ms; apply 2 ms) |
| Edit of `internal/graph/linker.go` (exported API changes: 18 dependents re-checked, the race-tagged file's closure re-checked from source) | as above | **0.72 s** (go list 0.14 s); 1.96 s when go list recompiled the dependents' export data under load 38 |

What remains on a leaf edit: go list 0.14 s (the go command hashing the module), keying 485 files
0.06 s, one package checked, and 0.11 s of JSON encoding of every fragment for the pack contract
(fragments go through graphwire even in-process; a typed in-process path would remove it, outside
this change). The cold first pass is still 11 s of compiling export data for this machine's build
cache; with the build's own cache (GOCACHEPROG) it is the 0.43 s host pass after any `jk build`.

## 4. Memory

RSS from /proc, "live" the heap after a forced collection. The test process idles at 16 MiB (jkd
idles at 10.8 MiB). Warm Go build cache.

| | Before | After |
|---|---|---|
| Peak during the first index and first exact pass | 1,767–1,886 MiB | **886–960 MiB** |
| Peak during a syntactic-only first index | 1,692–1,831 MiB | 740–820 MiB |
| Settled after the first exact pass (no manual action) | 476–1,125 MiB (live 144–152 MiB) | **183 MiB** (live 93 MiB) |
| Same, after a manual `debug.FreeOSMemory` | 206–218 MiB | 183 MiB (the service already did it) |
| Restart in a fresh process: snapshot loaded, first question answered | 42 MiB (Graph) | 65 MiB (Answer, query memo built) |
| …then one edit and its exact pass (linker rebuilt, extractor's first pass) | 475 MiB | **157–162 MiB** |
| …after the idle linker drop (`Config.LinkerIdle`, 2 min) | — (never) | 94–104 MiB |
| …after the idle unload (`Config.IdleUnload`, 15 min) | — (never) | 69–80 MiB (live 13–23 MiB: grammars, the extractor's cache) |
| Next question after an unload (table + snapshot load) | — | 18 ms |

Where it went:

- The 1.8 GB peak was the syntactic tier, not the type checker: 24 tree-sitter parses at once, each
  holding arenas and GLR scratch of about a thousand times its source (a 52 KB file: 87 MB), and the
  runtime keeps every released arena under 128 MB in a process-wide free list the collector cannot
  reclaim (live heap after all parses: 1.25 GB, of which ~900 MB tree-sitter arenas and scratch).
  Now: the source bytes parsed at once are bounded (`syntactic.ParseBytes`, 128 KiB), the arena
  pools are drained every MiB of parsed source and after a bulk read, and a bulk read (≥ 256 files)
  runs at GOGC 50. Cost: the syntactic first index went from 1.38 s to ~1.95 s. Bounds measured:
  384 KiB → ~1.0 s, 1.4–1.5 GB; 128 KiB → 1.6–1.8 s, 0.95 GB (0.75 GB with GOGC 50); 64 KiB →
  2.3–2.7 s, 0.7 GB.
- Settled RSS was mostly freed heap the runtime had not returned. The service now returns it two
  seconds after a bulk read or an exact pass (debounced, so the snapshot write and an overlay
  compaction that follow are included).
- Live heap settled with exact facts (heap profile, 123 MB sampled): linker file states ~23 MB and
  interned strings ~15 MB, the built graph ~22 MB, the extractor's cached fragments ~10 MB (binary)
  plus summaries, tree-sitter grammars ~10 MB, the snapshot mapping 0 (none loaded). Type-checker
  state is not retained (dropped when Extract returns).
- The snapshot is read into the heap (zero-copy over the file's bytes, ~10 MB here), not mmapped:
  graph strings point into it and may escape into answers, so it could never be unmapped safely,
  and at this size it is not where the memory is. Not done.

## 5. Refresh, restart and queries

| | Before (BENCH of 41a5898 / this tree) | After |
|---|---|---|
| Refresh, nothing changed | 6.6–7.3 ms | 6.6–7.7 ms |
| Restart, first question (fresh process, snapshot, no linker) | 11–18 ms in-process; e2e 2.9 s (it re-ran the exact pass and waited for it) | **15–20 ms**, tier exact |
| First edit after a restart (linker rebuilt from 641 cached fragments) | 0.43–0.66 s | 0.62–0.65 s (unchanged; a background warm-up after load would hide it, not done: it would hold the linker's memory) |
| Index of a new checkout with every fragment in the key index | 0.39 s | 0.50–0.57 s |
| `query.Usages("Linker.Put")` | 15.6–23.6 ms every call on this tree (the old BENCH's 30 µs predates the scheme-aware coverage, which reads every file's edges per question) | **81–120 µs**; the first call on a new graph 19 ms, which the service now spends on another goroutine as soon as it has the graph (`query.Warm`, memoized per graph by `graph.Graph.Memo`) |
| `query.Find("Graph")` | 36 µs | 39 µs |

The 2.9 s first query after a restart in e2e is not reproduced in-process: here the restart loads
the snapshot and runs no pass when nothing changed. A pass pending in the table (state written
while a pass ran) now runs in the background and the question does not wait for it unless it is
expected to land within AnswerWait.

## 6. Housekeeping

- Fragment blobs and key-index entries are swept (`Service.Sweep`, a minute after start and every
  6 h): keys no table names and blobs no table or loaded workspace refers to, older than an hour;
  in the daemon's CAS only blobs the service marked as its own. TestSweep: after one edit the old
  key and both old blobs go, a foreign CAS blob stays, a restart parses nothing.
- Nested .gitignore files, .git/info/exclude and negations are honoured; `__pycache__` and
  `bower_components` are pruned besides node_modules, vendor and target (TestWalkNestedGitignore).
- Fixture files the Go pack reports as never built keep their syntactic declarations and count as
  read by the exact tier (TestExactFileWithoutFactsKeepsSyntacticDecls). This already held at
  `41a5898` (the linker keeps syntactic facts an exact fragment does not cover); the comment in the
  Go pack saying otherwise is wrong.

## What is not in these numbers

- Nothing went through `jk`/`jkd`: `internal/front` still calls `Settled` with a 60 s timeout and
  the Go pack still runs its own pass loop until they call `Service.Answer` and `gograph.Member`.
- The GOCACHEPROG figure needs the pack to pass the build's GOCACHEPROG to the extractor.
- macOS and Windows were vetted only.
