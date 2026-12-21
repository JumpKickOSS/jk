# The cache limit

One number bounds everything in the jk home that jk can rebuild or download again, so "jk keeps
at most X of cache" is true. The code is `internal/pipeline/cachelimit.go` (the limit, the low-space
rule, when a pass is due) and `internal/pipeline/maintain.go` (the pass); the eviction inside the
shared store is `action.Prune` (`internal/action/prune.go`).

## What counts

| Store | What | Rebuildable | Bound before | Bound now | Counted |
|---|---|---|---|---|---|
| `cache/cas` | blobs: outputs, downloads, graph fragments | yes | swept once no user names it | the same, and through its users below | yes, a blob once however many users name it |
| `cache/actions` | action records, pointers, read sets, suite records | yes | 30 days unused; memos 90 days or 20,000; heavy outputs (≥ 32 MiB) 12 h or 2 GiB; 4 GiB over records and their blobs | the same windows, then the limit | yes |
| `cache/go` | the go command's index (`GOCACHEPROG`, opt-in) | yes | 5 days unused | the same, then the limit | yes |
| `cache/packages` | laid-down package files | yes | 30 days unused | the same, then the limit | yes; a file that is a hard link to its blob is counted once |
| `cache/plan`, `cache/digests` | planning and digest files | yes | 30 days unwritten, 256 MiB each | the same, then the limit (`plan` tier) | yes |
| `graph` | graph states and their marked fragments | yes | 14 days not graph-active, or root gone | the same, then the limit, least recently activated first | yes |
| `toolchains` | toolchains jk installed | yes, by download | none (`GC` had no caller) | 60 days unused, then the limit, last; never one a running job holds | yes |
| `own-writes` | records of jk's own writes | yes | 14 days | the same | yes |
| `cache/packs`, `cache/env-reads`, `cache/projects`, `cache/wasm` | packs' own caches | yes | none | none: counted, not evicted (see "Departures") | yes |
| `journal` | run history | no: history | 50 runs, its age | the same | no; its size is reported |
| `out` | outputs of roots with no `jk.toml` | yes | removed when the root is gone | the same (a project's `target/`, kept in the home) | no |
| `bin`, `versions`, `packs`, `pack-payloads`, `completions`, `creds`, `config.toml`, `state`, `daemon` | jk itself, its settings and state | no | — | never touched | no |
| `test-homes`, `test-store` | written by jk's own Java tests only | — | — | — | no |

## The limit

`JK_MAX_CACHE_SIZE_GB` (read by jkd when it starts), else `[cache] max-size-gb` in
`<home>/config.toml` (fractions allowed: `max-size-gb = 2.5`), else 2% of the volume holding the
home within 4 and 16 GiB, else 4 GiB when the volume cannot be read (`statfs`;
`GetDiskFreeSpaceEx` on Windows). A setting that is not a positive number is ignored, the next source
in line wins, and `jk cache usage` warns of it (`limitProblem` in its record). A CI gets the same default as a laptop.

| Volume | Default |
|---|---|
| 100 GB | 4 GiB (the floor; 2% is 1.9 GiB) |
| 256 GB | 4.77 GiB |
| 500 GB | 9.31 GiB |
| 1 TB | 16 GiB (the ceiling; 2% is 18.6 GiB) |
| 4 TB | 16 GiB |
| unreadable | 4 GiB |

Tests: `TestReadCacheLimit` (each row above, the environment over the file, the file over the
volume, a bad value falling through, a string in the file refused, a CI changing nothing).

## When a pass runs

A pass runs at an idle boundary (10 s after the last job settles), never during a job; a job that
arrives makes it yield, and after three yields it runs through. It is due when

- a day has passed since the last pass (or there was none, or the clock went back);
- the running estimate is more than a quarter over the limit: the last pass's measured size, plus
  the bytes this daemon's store wrote since (an atomic counter in `cas.Store.place`), plus the
  bytes the go command's helpers wrote (each helper leaves a record under `cache/go/written` when it
  exits), plus the toolchains installed since;
- the volume is low (below).

`jk cache clean` runs one at once (`asked`).

## Low space

The volume holding the home is low when its free space is under max(2 GiB, min(10 GiB, 5% of the
volume)): 2 GiB under a 40 GiB disk, 5% up to 200 GiB, 10 GiB above. When it is low:

- each job reads the volume once at its start (one `statfs`, about 1 µs) and, the first time in a
  low episode, carries a `core:disk-low` **warning**: the person must act, since jk can only take
  its own cache down to half its limit, and that may not be enough. It is a warning, not a
  notice, because it asks for action, and it is given once per episode (until free space is back
  over the line) so it never nags.
- the next idle boundary prunes the cache to half its limit (`low-space`), unless the estimate is
  already under half.
- hysteresis: after a low pass no other runs for an hour unless free space fell by another GiB
  since it.
- a toolchain download is refused when it (four times its archive: the archive and its tree)
  would take the volume under the line, saying what it needs and what is free.

Blob writes do not read the volume.

| State | Due | Target |
|---|---|---|
| room, estimate under the limit, within a day | no | limit |
| room, estimate over the limit by a quarter or less | no | limit |
| room, estimate more than a quarter over | `size` | limit |
| low, estimate over half the limit | `low-space` | half |
| low, estimate under half | no | half |
| low, a low pass under an hour ago | no | half |
| low, a low pass under an hour ago, free space down by > 1 GiB since | `low-space` | half |
| low, a day since the last pass | `daily` | half |
| volume unreadable | as with room | limit |

Tests: `TestLowSpaceLine`, `TestPassDue` (each row), `TestLowSpacePrunesToHalfWithHysteresis` (a
real pipeline on a fake volume: the warning once per episode, the pass to half, the quiet, the
fall that ends it), `TestTheEstimateTriggersAPass`, `TestRoomForADownload`.

## The order

The windows run first. Then, while the cache is over its target, the limit takes, least recently
used first within each tier:

1. heavy outputs (records naming a blob of 32 MiB or more),
2. action records,
3. go command entries,
4. laid-down packages,
5. planning and digest files,
6. graphs (least recently activated),
7. toolchains.

A blob goes with the last entry that names it, and is counted once. Never evicted: anything within
the grace (an hour, `cas.MinAgeForSweep`), what a running job's live set holds, a toolchain this
daemon bound or started a pack host on, and everything not counted above. A removal that fails
(Windows: a file in use) is skipped and tried again at the next pass, never failing a build.

Tests: `TestTheLimitTakesTheTiersInOrder` (a home holding every tier; the limit lowered one entry
at a time, the victims go in this order, a held toolchain and a fresh record never),
`TestTargetEvictsTierByTierLeastRecentlyUsedFirst`, `TestABlobTwoUsersHoldIsCountedOnceAndGoesWithTheLast`,
`TestTargetSparesTheGraceAndAnEntryInUse`, `TestABlobThatCannotBeDeletedIsLeftForTheNextPass`
(`internal/action`), `TestByUseAndEvict` (`internal/toolchain`),
`TestEvictLRUTakesTheLeastRecentlyActivatedFirst` (`internal/graphsvc`).

## Links out of the home

Every removal stays inside the home after resolving links. A store whose root is a link out of the
home (`cache/packages` on another disk, say) is unmanaged: not counted, not pruned, and named in
`jk cache usage`. The walks never follow a link inside a store. The shared store itself being a
link out of the home stops the pass with an error, deleting nothing. Test:
`TestLinksOutOfTheHomeAreNeverFollowed`.

## Where to read it

`jk cache usage` (and its `cache-usage-total` record under `-O jsonl`, the `cache` field of the
`storage/usage` result, the MCP `disk` tool's `usage`): the bytes of each part, the cache's total,
the limit and where it came from, the volume and its free space, the low line, and the last pass
(when, why, what it freed, what it left, and what each tier gave up). `jk doctor` over MCP has a
`cache` row. Test: `TestStorageUsageIsTheTruth` (the figures equal an independent walk).

## The working set

Measured 2026-12-20 on a private home, main at `6e2f53f3`: jk's Java tree (46 members) built and
tested cold, again after a one-file edit, a graph question, then jk's Go tree built cold and two
packages tested. Sizes are per-file sums (a package file hard-linked to its blob counted in both,
so an upper bound); the JDK and Go were discovered, not downloaded (a downloaded JDK adds about
200-400 MB to `toolchains`).

| After | cas | actions | packages | plan + digests | graph | other cache | cache total | journal |
|---|---|---|---|---|---|---|---|---|
| Java cold build and test | 541 MiB | 3.5 | 312 | 6.0 | 0 | 0.2 | 863 MiB | 15.9 |
| one-file edit, build and test | 543 | 3.6 | 312 | 6.0 | 0 | 0.2 | 865 | 24.9 |
| a graph question | 594 | 3.6 | 312 | 6.0 | 186 | 2.7 | 1,104 | 24.9 |
| Go tree cold build | 718 | 3.7 | 312 | 6.3 | 186 | 2.7 | 1,229 | 29.1 |
| two Go packages tested | 718 | 3.7 | 312 | 6.3 | 186 | 2.7 | 1,229 | 29.2 |

Both working sets together fit the 4 GiB floor about three times over.

## Departures

- The packs' own caches (`cache/packs`, `cache/env-reads`, `cache/projects`, `cache/wasm`) are
  counted but not evicted: their formats and which file a running pack host has open are the
  pack's, and together they were 2.7 MiB.
- 2% of a 256 GB disk is 4.77 GiB, not 5 GiB: a disk's gigabytes are 10⁹ bytes.
- `JK_MAX_CACHE_SIZE_GB` is jkd's environment, read when it starts, like every other `JK_`
  setting of the daemon; the config key is the one to set for good.
