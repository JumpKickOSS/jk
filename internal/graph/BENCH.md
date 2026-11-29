# internal/graph benchmarks

Measured 2026-11-26 on an AMD Ryzen 9 7900X (12 cores, 24 threads), 31 GiB RAM,
Linux 7.3.4 (Fedora 45), go1.27.3 linux/amd64. Each number is the median of 3
runs (`-count=3`); the heavy benchmarks ran 5 iterations per run.

## Workload

`bench_test.go` builds a synthetic workspace: 10,000 files in 100 packages. Each
file declares one type and 20 methods (two of them overloads of one name). It
has 80 exact references (calls and plain references to random methods anywhere)
and 20 mentions: 10 bare type names, 5 `Owner#member` lookups and 5 env reads.
It also defines 2 env anchors. That is **1,000,000 occurrences**, which link into
**240,000 nodes and 1,229,974 edges** (including 210,000 containment edges).

## Results (second wave: interned linker, overlay graph)

The first-wave numbers are kept for comparison in the "before" columns.

| What | Before | Now | Notes |
|---|---|---|---|
| Link everything from scratch (`Put` × 10,000 + `Graph`) | 2.35 s, 2.26 GB | 2.49 s, 2.36 GB, 11.3 M allocs | The first `Graph` builds the base; the string table is now sorted so equal graphs are equal bytes |
| Re-link one file's mentions (`Put` + resolve) | 0.245 ms | 0.177 ms, 154 KB | |
| **Re-link one file and get a queryable graph** (`Put` + `Graph` + `Callers`) | 1.06 s | **0.65 ms** avg, 1.7 ms worst over 2,000 edits of one file | The graph is the base with the changed files laid over it |
| **Edit a different file each time** (`Put` + `Graph` + `Callers`, 2,000 edits back to back) | 83 ms avg, 595 ms worst (overlay rebuilt per call, measured before it was incremental) | **16 ms** avg, 104 ms worst; 12 bases adopted | The overlay grows to ~300 files before a background compaction replaces the base; the worst calls coincide with a compaction (2.5 s of build on another core plus its GC) |
| Write snapshot | 14.5 ms | 11.9 ms, 87.3 MiB | An overlaid graph is written as the graph built from scratch (same bytes) |
| Load snapshot from memory | 11.2 ms | 11.0 ms, 2 allocs | 8.3 GB/s |
| Load snapshot from a file in the page cache | 21.5 ms | 20.7 ms | first run 36.6 ms |

Queries, on a loaded snapshot and on a graph with 100 files changed since its
base (an overlay of ~12,000 edges; its merged indices are built on first use):

| Query | Base ns/op | Overlay ns/op |
|---|---|---|
| `Node(id)` | 360 | 374 |
| `Find(name)` | 267 | 306 |
| `Prefix(p, 20)` | 1,587 | 3,558 |
| `Callers(sym)` | 1,120 | 1,276 |
| `Callers` of one symbol, repeated | 528 | 570 |
| `Callees(sym)` | 983 | 872 |
| `FileEdges(path)` | 12,291 | 10,686 |
| `FileAnchors(path)` | 12,778 | 12,627 |
| `Neighbors(type, Both)` | 5,990 | 6,563 |
| `ShortestPath` (6 hops at most) | 585,502 | 4,052,674 |
| `Reach(sym, In, 3, call)` | 15,053 | 29,811 |

Path searches on an overlay walk node ids as strings (no integer adjacency), so
`ShortestPath` is ~7× slower there until the next compaction.

Memory (`JKD_GRAPH_BENCH=1 go test -run TestBenchMemory -v`; heap after GC):

| Held | Before MiB | Now MiB |
|---|---|---|
| Fragments kept by the linker | 415 | **0** (a `Loader` reads one back when a merge needs it) |
| Linker state | 533 | **145** |
| The built base `Graph` | 87 | 87 |
| One edit's overlay | – | < 0.01 |
| A loaded snapshot beyond its own bytes | 0 | 0 |
| **Linker + fragments + graph** | **1,035** | **232** |

The same 10,000 fragments as the cache would store them: 52 MiB in the binary
form, 108 MiB as JSON.

Fragment encodings (`go test -bench FragmentCodec`, the workspace's 100-occurrence
fragments):

| Form | Bytes per fragment | Decode | Encode |
|---|---|---|---|
| binary (`MarshalBinary`) | 5,462 | 35.9 µs (152 MB/s), 722 allocs | 66 µs |
| JSON (`MarshalJSON`) | 11,332 | 194.6 µs (58 MB/s), 2,325 allocs | 93 µs |

## How the linker got here

- **Interned ids.** Every string (symbol ids, names, relations, paths, contexts)
  is held once in an append-only table; facts are flat records of uint32 ids and
  packed spans, allocated to size; indices with one member per key (almost all
  of them) are a flat map of 16-byte values; per-symbol counters are dense
  slices. Qualified names are hashed, not stored, and verified on lookup.
- **No retained fragments.** With a `Loader` the linker keeps only each file's
  merged facts. A file covered by one fragment can rebuild it from those facts;
  only a merge of two fragments on one file (an exact one and a syntactic one)
  whose other side is not the fragment in hand reads one back. A read-back
  failure leaves `Put` without effect.
- **Overlay over an immutable base.** `Linker.Graph` returns the last full graph
  (the base, the same CSR arrays the snapshot maps) with the files changed since
  laid over it: their base edges are hidden, their current edges added, and
  every node they touched looked up again (kept only where it differs from the
  base). Each call carries the previous overlay's per-file parts and recomputes
  only files changed since; the merged indices are built on the first query.
  Every query merges base and overlay in the base's own orders, so the answers,
  and the snapshot bytes, equal a graph built from scratch
  (`TestOverlayMatchesScratch` checks every query after every step, with
  overlays, forced compactions, background compactions and a loader).
- **Compaction.** When the overlay passes 1/32 of the base's edges a new base is
  built on another goroutine from an immutable view of the linker's facts and
  adopted by a later `Graph`; past 1/4 it is built at once. `Linker.Compact`
  builds one now.

## What this says

- **One edit now costs about its own file**: 0.65 ms to re-link and answer,
  against 1.06 s. A long burst of edits to different files stays well under
  50 ms on average, but single calls reach ~100 ms while a compaction runs,
  because the full build (2.5 s, 2.4 GB allocated) competes for CPU and GC. A
  cheaper full build (building from interned ids directly, not via string
  specs) is the next lever; not done.
- **Memory is a quarter of what it was**, and fragments live only in the cache.

## Re-run

```
go test ./internal/graph/ -run '^$' -bench 'LinkFull|ResolveOneFile|SnapshotWrite|SnapshotLoad' -benchtime=5x -count=3
go test ./internal/graph/ -run '^$' -bench 'RelinkOneFile|RelinkWalk' -benchtime=2000x
go test ./internal/graph/ -run '^$' -bench 'Queries' -count=1
go test ./internal/graph/ -run '^$' -bench FragmentCodec
JKD_GRAPH_BENCH=1 go test ./internal/graph/ -run TestBenchMemory -v
```

The syntactic tier's numbers (extraction speed, link of real sources, binary
size of the grammars) are in `extract/syntactic/BENCH.md`.

## Later changes (2026-11-27)

- `Graph.Memo`: per-graph memo for indices a query builds over the whole graph. `query`'s
  scheme-aware coverage (every file's schemes) now costs ~19 ms once per graph on this repository
  instead of on every usages question; graphsvc computes it as soon as it has a graph.
- The linker narrows Unique name mentions with several candidates (callables for a call, then the
  file's own and imported namespaces) before linking them inferred or ambiguous; `LinkFull` above
  is unchanged (2.42 s against 2.39 s for the code before, same run); in a CPU profile of this
  repository's first index (641 fragments) resolution takes 0.08 s, the candidates' qualified
  names memoized per resolve pass.
