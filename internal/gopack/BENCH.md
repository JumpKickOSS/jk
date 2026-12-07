# Go pack measurements

AMD Ryzen 9 7900X (24 threads), Linux 7.3, btrfs on NVMe, Go 1.27.3, 2026-11-26.
The tree measured is a copy of this repository at commit `dc3ebdf` (255 `.go` files, 26
packages plus test variants; dependencies already in the module cache), extracted with `git
archive` into `/var/tmp`. Every command ran with `GOTOOLCHAIN=local GOPROXY=off GOFLAGS=-mod=mod`.
Wall times in seconds, three repetitions each; the cache directories were emptied before every
repetition.

## GOCACHEPROG against the native cache

- **native cold**: empty `GOCACHE`.
- **native warm**: the same command again, same `GOCACHE` (a no-op build).
- **jk cold**: empty `GOCACHE`, `GOCACHEPROG="jk-gocacheprog -dir <empty>"`.
- **jk warm**: again, same `GOCACHE` and CAS.
- **jk, fresh GOCACHE**: a new, empty `GOCACHE` with the CAS from the cold run. This is the case
  the native cache cannot serve: a new checkout, a CI runner, `go clean -cache`, another user of
  the same CAS (and, later, the Dojo).

| Command | native cold | native warm | jk cold | jk warm | jk, fresh GOCACHE |
|---|---|---|---|---|---|
| `go build ./...` | 4.25 / 4.07 / 4.25 | 0.25 / 0.21 / 0.22 | 4.75 / 4.40 / 4.45 | 0.23 / 0.24 / 0.24 | **0.24 / 0.24 / 0.24** |
| `go vet ./...` | 4.73 / 4.66 / 4.56 | 0.09 / 0.12 / 0.10 | 4.77 / 4.92 / 4.81 | 0.12 / 0.14 / 0.12 | **0.11 / 0.13 / 0.12** |
| `go test -run '^$' ./...` | 5.34 / 5.34 / 5.53 | 0.10 / 0.10 / 0.11 | 5.72 / 5.99 / 5.98 | 0.11 / 0.11 / 0.12 | **0.12 / 0.12 / 0.12** |

Reading:

- **Cold overhead is 3–12 %** (medians: build 4.25 → 4.45 s, +5 %; vet 4.66 → 4.81 s, +3 %;
  test compile 5.34 → 5.98 s, +12 %). Each put streams the
  body through base64 on a pipe, hashes it (SHA-256, which the go command already did for the
  OutputID), stages it in the CAS and renames it into place, then writes the index entry the same
  way. The native cache does the same two writes without the pipe and the second hash.
- **Warm overhead is 10–30 ms** on a 0.1–0.25 s no-op: one get per action over the pipe, one
  index read and one `stat` (the CAS reuse refresh) per hit.
- **A fresh GOCACHE is served from the CAS in the time of a warm build** (0.24 s against 4.2 s
  cold for the build, 0.12 s against 5.4 s for the test compile). The empty `GOCACHE` stays at
  4 KiB: the go command writes only its README and trim stamp there.
- Hits and misses (from `-stats`), build: cold 502 gets, 502 misses, 1018 puts, 131 MB; warm
  from the CAS 745 gets, 742 hits, 3 misses (link-side entries of a few hundred bytes the go
  command re-puts). Test compile: 1767 of 1767 gets hit, and test results replay `(cached)`.
- The CAS holds the same bytes as the native cache (131 MB against 131 MB for the build): bodies
  are content-addressed, so a body several actions produce is stored once, and the index adds one
  ~90-byte file per ActionID.

`internal/gopack/cacheprog`'s `TestRealGoBuildServedFromCAS` asserts the same thing on a small
module on every test run (second build: hits ≥ first build's misses, ≤ 4 misses, < 1 % of the
bytes put again; second `go test`: zero misses and `(cached)`).

## Exact-tier graph extraction

`gograph.Extractor` over `./...` of the same copy (26 package units, 226 files; 6,606
declarations and 47,350 references emitted, 0 type errors), sequential type-checking:

| | wall |
|---|---|
| cold (empty `GOCACHE`: `go list -export` compiles every dependency for its export data) | 5.16 s, 5.28 s |
| warm (export data cached) | 0.47 s, 0.47 s |
| of which `go list -e -json -export -deps -test ./...`, warm | 0.08 s |

So a warm extraction of the whole repository is about 0.4 s of parsing, type-checking and
emitting; one package (`internal/cas`, 11 files, 151 declarations, 1,410 references) takes
0.08 s including its `go list`. The cold cost is the compile the build pays anyway: with
`GOCACHEPROG` pointed at jk's CAS the export data comes from the same cache the build filled.
Type-checking runs one package at a time; checking independent packages in parallel is the
obvious next step if this ever matters.

### On go/packages (2026-11-26)

The extractor now loads through `golang.org/x/tools/go/packages` (v0.53.0) instead of its own
`go list -export` + `go/importer`, so export data is read by x/tools' reader, not the one
compiled into jkd. Same machine, a `git archive` copy of commit `72fe6b5` in `/var/tmp` (511
`.go` files; 54 package units, 446 files extracted), `TestExtractRepository` (one cold run with an
empty `GOCACHE`, then one warm run in the same process), GOMAXPROCS 24:

| | cold | warm |
|---|---|---|
| before (`go list -export` + `go/importer`, sequential checking) | 11.47 s, 11.50 s, 11.49 s | 0.90 s, 0.89 s, 0.92 s |
| after (`go/packages`, which type-checks packages in parallel) | 10.70 s, 11.14 s, 13.66 s | 0.50 s, 0.57 s, 0.74 s |

The cold figure is the export-data compile either way. The third "after" pair ran while other
work loaded the machine. Output: the same 13,100 declarations; 104,294 references against
104,261. The difference is all fixes: go/packages shares one `types.Package` per dependency
across the run, so a type now `implements` (and its methods `override`) interfaces of other
packages of the run (journal's `Recorder` → daemon's `Recording`, 10 implements and 20 overrides
before invisible because every package had its own imported copy of `context` and so on); and a
field reached through a type defined from another (`type Descriptor protocol.ToolchainKindDecl`)
now names the struct that declares it instead of a `Descriptor#Field` no declaration carries.

Reproduce: `jk-gocacheprog` built from `./cmd/jk-gocacheprog`, the bench loop is plain shell over
`go build|vet|test` with `GOCACHE` and `GOCACHEPROG` set as above; the extraction figure is
`JK_GOGRAPH_REPO=<copy> go test ./internal/gopack/gograph -run TestExtractRepository -v`.

## What jk adds over the go command on large modules (branch `gowall`, 2026-11-30)

The workstation (Ryzen 9 7900X, 24 threads, 30 GiB), Go 1.27.3, the scoreboard's pinned caddy v2.10.2 and
helm v3.19.0 (`docs/scoreboard.md`), module cache warm, build cache emptied where it says cold.
Other workers ran beside these: the one-minute load is in brackets, single runs each. Peak is the
largest sum of the resident sets of the process tree, sampled every 100 ms
(`treepeak.py`-style sampling, as the scoreboard does).

The go command alone, helm (caddy in the second column):

| | helm | caddy |
|---|---|---|
| `go build ./...`, cold | 17.0 s, 1.8 GiB (18) | 11.8 s, 1.3 GiB (32) |
| `go vet ./...` after it | 5.4 s, 1.7 GiB (21) | |
| `go build ./...` and `go vet ./...` at once, cold | 28.6 s, 4.5 GiB (24) | 19.4 s, 3.3 GiB (39) |
| `go build -o <dir>/ ./...` after a build (the link alone) | 3.0 s, 1.2 GiB (17) | 1.3 s, 0.9 GiB (25) |
| one `go test -json` per package with tests, all at once, after a build (jk's plan before) | 36.2 s, 10.7 GiB (56) | 16.2 s, 9.0 GiB (57) |
| one `go test -json ./...` after a build (jk's plan now) | 28.9 s, 8.3 GiB (31) | 10.1 s, 8.3 GiB (46) |

What jk did beyond the go command, and what changed:

- **A go test per package.** Each process loads and hashes the dependency graph again, vets its
  package and starts its own compiles with every CPU: 47 compiles and 24 go processes at helm's
  peak. Now one `go test -json` per module over `./...` (or the selected packages), as
  `go test ./...` runs; results stay per package. `go test ./...` compiles and reports packages
  without tests too, so `jk test` plans no `go build` before it.
- **Links twice.** `go build ./...` links every main package and discards the executables; the
  host's link actions linked them again (helm 3 s after the build). The build now writes them.
- **Vet beside the build.** `jk build` ran `go vet ./...` beside `go build ./...`: two go
  processes compiling the same packages at once, 1.7× the build's wall and 2.5× its peak on helm.
  `go vet` is now `jk check`'s, and `jk build`'s after the build with `[go] vet = true`.
- **The exact graph pass after a build** runs beside the next command. Its other platforms'
  passes compiled the dependencies of the packages holding their files for each platform:

| exact pass after a build (host cache warm) | helm | caddy |
|---|---|---|
| other platforms with export data (before) | 3.3 s, 987 MiB (34) | 11.8 s, 1.8 GiB (40) |
| other platforms from source (now) | 0.8 s, 425 MiB (31) | 1.1 s, 651 MiB (35) |

  Same facts both ways (374 and 285 files exact, no problem). It also yields now: a pass the
  refresh after a build starts does not run beside the workspace's next build or test (graphsvc
  `yield.go`); before, it compiled the same packages as the test at the same time (go-sqlite3's
  test step held two `cc1` of the sqlite amalgamation: 957 MiB against `go test`'s 446).

## Which passes run (2026-11-30)

The exact pass reads the build constraints of the files the host pass leaves before listing
anything (`gograph/passplan.go`): a platform no file is for is not listed; cgo sources are read
by the host pass through the files cgo writes for them; tags are grouped by what each file needs,
with this platform's cgo setting. `TestMemberOnTree` (`JK_GOGRAPH_MEMBER=<tree>`), cold build
cache, main against the branch (load in brackets):

| | main | branch |
|---|---|---|
| cobra (36 files) | 11.8 s, every other platform listed (60) | 5.5 s, windows alone (49) |
| go-sqlite3 (74 files) | 39.5 s, 38 files exact, 49 problems (`undefined: VTab`: tagged tests checked with cgo off) (45) | 23.4 s, 73 files exact, 1 problem (34); then 74 of 74, none (the ignore-tagged upgrade tool never built; C's opacity no error) |

## `-o <dir>/` builds only the mains' closure; the cache program's share (branch `gofirst`, 2026-11-30)

Same machine (this worker's group capped at 10 GiB), helm v3.19.0, module cache warm, a fresh
build cache and CAS per run, `GOCACHEPROG=jk-gocacheprog -stats` for the counters, single runs
(load 10–12):

| `go build` over helm, cold | cache gets (all misses) | puts | bytes put | executables |
|---|---|---|---|---|
| `go build ./...` | 1,696 | 4,153 | 909 MB | none (linked, discarded) |
| `go build -o <dir>/ ./...` (also with jkd's environment, also with `-json`) | 1,438 | 3,379 | 739 MB | 1 |
| `GOBIN=<dir> go install ./...` | not counted: every package, as `go build ./...` (a broken unimported package fails it, `TestContract`) | | | 1 |

With a directory, `-o` builds the main packages and what they import, not every package the
pattern matches: the 258 actions it skipped on helm (packages no main imports, and their own
dependencies) were compiled by the `go test` after it, and a package no main imports could fail
to compile under a passing `jk build`. The pack's build now runs `go install` into the output
directory (`plan.go`, `TestContract`).

What the cache program adds to helm (three runs each, `docs/scoreboard.md` branch `gofirst`): to
the test step after a build ~0.4–0.8 s of 29 s (the test step's 3,352 puts, 272 MB); to the cold
build ~1.8 s of 17.5 s (4,153 puts, 909 MB: every body base64 on one pipe and hashed again, one put
at a time), more than this page's 3–12% on jk's own tree. A warm build or test is served from the
CAS (the test step after a build: 4,138 of 5,758 gets hit).

## The go command's own cache by default; what jk adds now (branch `gorows`, 2026-12-01)

The second quiet box (7 CPUs by cgroup, about 20 GiB), Go 1.27.3, helm v3.19.0, module cache warm, a
fresh build cache per arm, single runs alternating (one-minute load in brackets). The go command
alone against the same commands with `GOCACHEPROG=jk-gocacheprog`:

| helm | native cache | cache program (main) | cache program, puts hashed beside the next request (tried, reverted) |
|---|---|---|---|
| `go build ./...`, cold | 41.41, 41.82 s (3) | 41.87, 42.09 s (8) | 42.52, 42.36 s (6) |
| `go test ./...` after it | 42.32, 43.02 s | 43.53, 43.88 s | 43.56, 44.09 s |
| `go test ./...` again (go's own replay) | 1.12, 1.15 s | 1.33, 1.30 s | 1.32, 1.33 s |

The cache program's cost is the go command's side: every put's body base64 on one pipe, written
one at a time under its write lock, after it hashed the file itself; the program's own work
(decode, hash, rename, index) moved beside the next requests changed nothing measurable, so that
change is not kept. It also moved helm's build peak: the puts queued behind each other delayed the
compiles the link does not wait for (go-redis, 694 MiB) into the link's window (703 MiB), 1,682 –
1,778 MiB against `go build ./...`'s 1,223 – 1,264. With the native cache `go install ./...` and
`go build ./...` link at the end alike (peaks 1,236 / 1,264 MiB against 1,250 / 1,250, link start
37.8 / 38.1 s against 36.8 / 37.8 s, two runs each; the install 0.5–0.9 s longer: it writes the
executable). So the pack's actions run with the go command's own cache, the one a `go build` by
hand uses; `JK_GO_CACHEPROG=1` (jkd's environment, `Options.CacheThroughCAS`) puts the CAS route
back for a fresh `GOCACHE` or, later, a shared remote cache.

`go list` asked for the fields the pack reads (`-json=<fields>`): helm's `-deps -test ./...` 324 →
250 ms warm (the full `-json` computes `Stale`, which hashes every package's inputs); `-deps` alone
210 ms, without `-deps` 210 ms (not worth losing the local replaces' packages). The answer is kept
through a body edit (the head of a Go file, to its imports, and its embed lines, are what go list
reads) and through a suite's scratch files (a directory's source names): helm's second `jk test`
planned in 10 ms where it ran `go list` for 0.4 s (its tests write under `cmd/helm/testdata`,
`pkg/repo/testdata` and make scratch files in `internal/sympath` and `pkg/registry`).

The test step replays without go while its key holds: the tree by content, the job's environment
(the shell's bookkeeping left out), the flags; a flag go never caches under (`-count`, in the step's
flags or `GOFLAGS`) never replays (`plan.go`, "Replaying a passed test step"). The run kept is any
that passed, so the second unchanged `jk test` is the replay. A suite that writes into its own tree (helm) is stored under the tree it
started from and runs again, through go's own cache, on the next `jk test`.
