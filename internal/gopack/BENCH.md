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
