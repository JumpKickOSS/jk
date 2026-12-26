# The cache limit

One number bounds everything in the jk home that jk can rebuild or download again, so "jk keeps
at most X of cache" is true. The code is `internal/pipeline/cachelimit.go` (the limit, the low-space
rule, when a pass is due) and `internal/pipeline/maintain.go` (the pass); the eviction inside the
shared store is `action.Prune` (`internal/action/prune.go`).

## What counts

| Store | What | Rebuildable | Bound before | Bound now | Counted |
|---|---|---|---|---|---|
| `cache/cas` | blobs: outputs, downloads, graph fragments | yes | swept once no user names it | the same, and through its users below | yes, a blob once however many users name it |
| `cache/actions` | action records, pointers, read sets, suite records | yes | 30 days unused; memos 90 days or 20,000; another jk version's records 3 days unused; heavy outputs (≥ 32 MiB) 12 h or 2 GiB; 4 GiB over records and their blobs | the same windows, then the limit | yes |
| `cache/go` | the go command's index (`GOCACHEPROG`, opt-in) | yes | 5 days unused | the same, then the limit | yes |
| `cache/packages` | laid-down package files | yes | 30 days unused | the same, then the limit | yes; a file that is a hard link to its blob is counted once |
| `cache/plan`, `cache/digests` | planning and digest files | yes | 30 days unwritten, 256 MiB each | the same, then the limit (`plan` tier) | yes |
| `cache/git` | git dependencies: a mirror per repository, a tree per commit | yes, by fetch | none | 30 days unused, then the limit (`git` tier); never one used within a day | yes |
| `graph` | graph states and their marked fragments | yes | 14 days not graph-active, or root gone | the same, then the limit, least recently activated first | yes |
| `toolchains` | toolchains jk installed | yes, by download | none (`GC` had no caller) | 60 days unused, then the limit, last; never one a running jkd holds (below) | yes |
| `own-writes` | records of jk's own writes | yes | 14 days | the same | yes |
| `cache/packs`, `cache/env-reads`, `cache/projects`, `cache/wasm` | packs' own caches | yes | none | none: counted, not evicted (see "Departures") | yes |
| `journal` | run history | no: history | 50 runs, its age | the same | no; its size is reported |
| `out` | outputs of roots with no `jk.toml` | yes | removed when the root is gone | the same (a project's `target/`, kept in the home) | no |
| `bin`, `versions`, `packs`, `pack-payloads`, `completions`, `creds`, `config.toml`, `state`, `daemon` | jk itself, its settings and state | no | — | never touched | no |
| `test-homes`, `test-store` | written by jk's own Java tests only | — | — | — | no |

## The limit

The environment wins over the config key: `JK_MAX_CACHE_SIZE_GB` (read by jkd when it starts),
else `[cache] max-size-gb` in `<home>/config.toml` (fractions allowed: `max-size-gb = 2.5`), else
2% of the volume holding the home within 4 and 16 GiB, else 4 GiB when the volume cannot be read
(`statfs`, in fragment units on Linux; `GetDiskFreeSpaceEx` on Windows). A setting that is not a
number of GiB from 0.1 to 2^20, or a `config.toml` that is not TOML, is ignored, the next source in
line wins, and `jk cache usage` warns of it (`limitProblem` in its record). A CI gets the same
default as a laptop.

The limit bounds the files' sizes (apparent sizes, what `du --apparent-size` adds up), which is
what eviction can count as it goes. The space they take on the volume is reported beside it
(`diskBytes`, allocated blocks on unix; the size on Windows): many small records and blobs take
whole blocks, so it is the larger figure.

| Volume | Default |
|---|---|
| 100 GB | 4 GiB (the floor; 2% is 1.9 GiB) |
| 256 GB | 4.77 GiB |
| 500 GB | 9.31 GiB |
| 1 TB | 16 GiB (the ceiling; 2% is 18.6 GiB) |
| 4 TB | 16 GiB |
| unreadable | 4 GiB |

Tests: `TestReadCacheLimit` (each row above, the environment over the file, the file over the
volume, a bad value falling through, a string in the file refused, the bounds, `1e-9`, NaN and
infinity refused, a file that is not TOML said, a CI changing nothing).

## When a pass runs

A pass runs at an idle boundary (10 s after the last job settles), never during a job; a job that
arrives makes it yield, and after three yields it runs through. It is due when

- a day has passed since the last pass (or there was none, or the clock went back);
- the cache grew by more than a quarter of the limit since the last pass. Growth, not size: a pass
  that could not take the cache under its limit (everything in the grace after a cold build,
  toolchains held, the packs' own caches) does not make every idle boundary run another. The
  running estimate is the last pass's measured size plus the bytes this daemon's store wrote since
  (an atomic counter in `cas.Store.place`), the bytes the go command's helpers wrote (each leaves a
  record under `cache/go/written` when it exits) and the toolchains jobs installed. Package files
  laid down as copies (where hard links fail), graph state, planning files and toolchains
  installed by `jk toolchain install` are not in it: the daily pass and the low-space rule catch
  them;
- the volume is low (below).

A pass that leaves the cache over its target says why in its record (`unmet`), and `jk cache
usage` warns of it.

`jk cache clean` runs one at once (`asked`).

## Low space

The volume holding the home is low when its free space is under max(2 GiB, min(10 GiB, 5% of the
volume)): 2 GiB under a 40 GiB disk, 5% up to 200 GiB, 10 GiB above. When it is low:

- each job reads the volume once at its start (one `statfs`, about 1 µs) and, the first time in a
  low episode, carries a `core:disk-low` **warning**: the person must act, since jk can only take
  its own cache down to half its limit, and that may not be enough. It is a warning, not a
  notice, because it asks for action, and it is given once per episode so it never nags. The
  episode is kept on disk (`<home>/cache/.disk-low`: when it began, the free space at the last
  warning), so a jkd that starts inside it (jkd exits after ten idle minutes) does not warn again.
  It warns again when free space falls a further GiB under the last warning, or when a new
  episode begins after the volume had room.
- the next idle boundary prunes the cache to half its limit (`low-space`), unless the estimate is
  already under half.
- hysteresis: after a low pass no other runs for an hour unless free space fell by another GiB
  since it.
- a toolchain download is refused only when it does not fit: free space under four times its
  archive (the archive and its tree) and 256 MiB. A download that fits proceeds on a low volume
  (the warning already asks for room; failing the build would make none). The refusal says what it
  needs, what is free and the remedy (free space; `jk cache clean`).

Blob writes do not read the volume.

| State | Due | Target |
|---|---|---|
| room, within a day, grown by a quarter of the limit or less | no | limit |
| room, grown by more than a quarter of the limit | `size` | limit |
| room, left over the limit by the last pass, not grown since | no | limit |
| low, estimate over half the limit | `low-space` | half |
| low, estimate under half | no | half |
| low, a low pass under an hour ago | no | half |
| low, a low pass under an hour ago, free space down by > 1 GiB since | `low-space` | half |
| low, a day since the last pass | `daily` | half |
| volume unreadable | as with room | limit |

Tests: `TestLowSpaceLine`, `TestPassDue` (each row), `TestLowSpacePrunesToHalfWithHysteresis` (a
real pipeline on a fake volume: the pass to half, the quiet, the fall that ends it, `jk cache
clean` to half on a low disk), `TestTheLowSpaceWarningOncePerEpisode` (a jkd restarted inside the
episode does not warn; a further GiB down and a new episode do), `TestTheEstimateTriggersAPass`,
`TestAPassThatCannotMeetTheLimitSaysWhyAndIsNotRepeated`, `TestRoomForADownload`.

## The order

The windows run first. Then, while the cache is over its target, the limit takes, least recently
used first within each tier:

1. heavy outputs (records naming a blob of 32 MiB or more),
2. action records,
3. go command entries,
4. laid-down packages,
5. planning and digest files,
6. git dependencies' repositories and trees,
7. graphs (least recently activated),
8. toolchains.

The store (action records and their blobs, go entries, packages) is never asked to go under a
quarter of the target because the other tiers are large: they go instead, and what none can give
up is said (`unmet`).

A blob goes with the last entry that names it, and is counted once. A graph that goes drops its
marks on the fragments it named, and the store's sweep deletes those no action record names, so a
digest a record shares with a graph stays (`graphsvc.Config.StoreSwept`). That sweep is a second
walk of the store: the graphs' tier comes after the store's by the order above, so their marks
cannot go before the first walk. It runs no window and takes nothing for the target, keeps the
grace, and the go entries and packages it spares are the ones the first walk listed, so nothing is
listed, trimmed or counted twice.

Never evicted: anything within the grace (an hour, `cas.MinAgeForSweep`), what a running job's
live set holds, a toolchain a running jkd holds, a toolchain whose use stamp is within a day and
the grace (the stamp is written at most once a day, so a stamp that old may stand for a use a
moment ago; what such toolchains keep over the limit is said, `unmet`), a git repository or tree
used within a day (its stamp, `<path>.used`, is written at most once an hour; a job of another jkd
on the home may still read a tree it was handed), one a fetch or a checkout of this jkd holds, a
package a job of this jkd checked within the
grace (looked at again just before its removal, as go entries and toolchains are), and everything
not counted above. A removal that fails (Windows: a file in use) is skipped and tried again at the
next pass, never failing a build.

## Toolchains in use

Every path that hands a store-installed toolchain's home on (to a job, a binding, a pack host or a
worker) goes through one place first, `Pipeline.handOut`: it stamps the install as used (its
`<id>.used`, at most once a day: a build pays a map lookup, the first use in a daemon a stat) and
holds it on disk for the daemon's life: a shared lock on `toolchains/.locks/<kind>/<id>.hold`
(`flock`; `LockFileEx` without the exclusive flag on Windows). Removal, by the limit, the age rule
or `jk toolchain uninstall`, takes that lock exclusive without waiting and skips the install when
it cannot, so no jkd on the home (another version's included) removes what another runs from. A
jkd stamps what it holds at each pass and when it exits.

The order is the invariant: a resolved home is recorded under the pipeline's lock, the hold is
taken after that lock is let go (it may wait up to two seconds for another jk's removal deciding on
the install), and every path that returns a home, a recorded one included, holds it first; a
reader that finds a home another job is still holding waits for that hold's answer. So no job gets
a home before its hold is known good.

- A hold another jk's removal keeps from being taken in time is not remembered: the install was
  there, the job runs on it, and the next use takes the hold.
- An install found gone (removed after it was chosen) is never handed out: every memo of its home
  is dropped, the resolve fails saying so, and the next use chooses (and installs) it anew.
- A use stamp in the future (a clock set back) counts as a use now.
- `jk toolchain uninstall` removes an install its own daemon's jobs used (that daemon lets go of
  its hold first) and refuses one another running jk holds, saying so; it stays until that jk lets
  go (it exits, or its daemon stops).

What is not done, by choice:

- A hold lasts the daemon's life. A jkd a client started exits after ten idle minutes, letting go;
  a jkd run as a service never does, so a toolchain it used once is kept from both rules until it
  is restarted (`jk daemon stop`). Letting go at the idle boundary would need the pack hosts and
  workers to say which homes they still run from; the stamps it writes at each pass keep such a
  toolchain as recently used as its jobs made it, no more.
- A shell's activation stamps the homes it hands on (at most once a day, a stat otherwise) but
  cannot hold them: a shell holds no lock for its life. The limit spares a toolchain stamped
  within a day and the grace (above), so one used today is never taken for size; the age rule's
  60 days are far past a day.

A toolchain jk installed that nothing used for 60 days is removed, and fetched again when next
needed; a build that is offline then fails with the error that says it needs a download.

Tests: `TestAToolchainInUseIsNotAgedOut` (each path: a binding, a token resolved to the store, a
shell's activation; unused, it goes), `TestAToolchainAnotherDaemonHoldsIsNeverRemoved` (two
pipelines on one home: held, never removed however old its stamp; the holder's exit stamps it;
let go and unused, it goes; one used within the grace is not taken),
`TestAHoldNotTakenIsTakenAtTheNextUse`, `TestAGoneInstallIsResolvedAnew`,
`TestAHomeIsHandedOutOnlyOnceHeld` (under `-race`), `TestTheLimitSparesAToolchainUsedToday`,
`TestUninstallRefusesAnotherJksHold`, `TestAHeldInstallIsRemovedByNoOtherProcess`,
`TestHoldWaitsForARemoval`, `TestAStampInTheFutureIsNow`, `TestUseStamps`,
`TestGCSparesWhatKeepSpares` (`internal/toolchain`).

Tests: `TestTheLimitTakesTheTiersInOrder` (a home holding every tier; the limit lowered one entry
at a time, the victims go in this order, a held toolchain and a fresh record never),
`TestTargetEvictsTierByTierLeastRecentlyUsedFirst`, `TestABlobTwoUsersHoldIsCountedOnceAndGoesWithTheLast`,
`TestTargetSparesTheGraceAndAnEntryInUse`, `TestABlobThatCannotBeDeletedIsLeftForTheNextPass`
(`internal/action`), `TestByUseAndEvict` (`internal/toolchain`),
`TestEvictLRUTakesTheLeastRecentlyActivatedFirst`, `TestSweep` (`internal/graphsvc`),
`TestThePlanningTierSparesTheGrace`, `TestAPackageInUseIsNotTaken`,
`TestTheStoreKeepsItsShareWhenOtherTiersAreLarge`, `TestAGraphsEvictionSparesABlobARecordNames`,
`TestTheSweepAfterAGraphKeepsTheGrace`.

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
(when, why, what it freed, what it left, what each tier gave up, and why it missed the target if
it did), and the space the cache takes on disk. `jk doctor` over MCP has a `cache` row. Test: `TestStorageUsageIsTheTruth` (the figures equal an independent walk).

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
