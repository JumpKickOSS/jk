# `jk --version` and binary size

## 2026-11-26, second wave (client filled in)

Measured on the Fedora desktop (24 cores, Linux 7.3, Go 1.27.3), load average 1.1–1.4. The same
method as below: a Go loop runs each binary 1,050 times with `os/exec`, drops the first 50, and
reports the wall of each fork + exec + wait. Three interleaved rounds; the medians agreed within
0.07 ms.

| Binary | p50 | min | p90 | Size |
|---|---|---|---|---|
| Java native image (the bar) | 3.9 ms | | | 40.2 MB |
| `jk`, `-ldflags='-s -w'` | **1.93 ms** | 1.67 ms | 2.14 ms | **8.79 MB** |
| `jk`, unstripped | 1.92 ms | 1.69 ms | 2.10 ms | 12.9 MB |
| Go hello world, stripped (floor) | 1.02 ms | 0.83 ms | 1.14 ms | |
| `/usr/bin/true` (fork + exec floor) | 0.31 ms | 0.29 ms | 0.42 ms | |

`--version` now beats the 4 ms bar by half. `protocol`'s init is no longer a cost: the schema
validator moved out of the package (0.011 ms init, 83 allocations, in `GODEBUG=inittrace=1`). The
largest init left is `internal/term`'s width tables (0.26 ms, 4,112 allocations); the next is
`cmd/jk/internal/nerdfont` (0.05 ms). Everything else is under 0.03 ms.

The `--version` and `--help` paths read no file and dial nothing: the configuration files are
read when a command runs (`configFor`), and the front door's output decision for help painters
skips Nerd Font detection (help paints no private-use glyph), so the installed-fonts scan never
runs there either. A test holds both (`TestConfigFeedsTheDecision`).

Size grew 3.0 MB over the first slice (5.76 MB). Most of it is `net/http`, `crypto/tls`,
`crypto/x509` and HTTP/2, which `jk mcp`'s relay to the daemon's HTTP `/mcp` endpoint links;
`github.com/pelletier/go-toml/v2` (the `[config]` reader) is most of the rest. Still 4.6x under
the bar. If size matters more than the relay's generality, a loopback-only HTTP/1.1 client over
`net.Conn` would drop the TLS and HTTP/2 code.

## 2026-11-26, first slice

Measured on the same desktop with seven other agents building in the same tree (load average
4–13). hyperfine is not installed; the numbers come from the loop above. Three interleaved rounds;
the medians agreed within 0.4 ms.

| Binary | p50 | min | p90 | Size |
|---|---|---|---|---|
| Java native image (the bar) | 3.9 ms | | | 40.2 MB |
| `jk`, `-ldflags='-s -w'`, as committed | **4.24 ms** | 3.90 ms | 4.46 ms | **5.76 MB** |
| `jk`, unstripped | 5.44 ms | 4.40 ms | 6.82 ms | 8.55 MB |
| `jk`, stripped, protocol without its schema validator (experiment, not committed) | **1.87 ms** | 1.69 ms | 2.01 ms | 4.96 MB |
| Go hello world, stripped (floor) | 1.02 ms | 0.85 ms | 1.12 ms | |
| `/usr/bin/true` (fork + exec floor) | 0.32 ms | 0.29 ms | 0.41 ms | |

At the time `protocol/schema.go` imported the JSON Schema library for `Validator`, whose init
cost 3.3 ms (22,322 allocations) in every importer of `protocol`; moving it to a subpackage was the
fix, and the second wave's numbers above are after it.

## Reproduce

```
go build -ldflags='-s -w' -o /var/tmp/jk ./cmd/jk
GODEBUG=inittrace=1 /var/tmp/jk --version
hyperfine -N --warmup 50 '/var/tmp/jk --version'
```
