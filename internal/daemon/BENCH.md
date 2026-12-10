# jkd: start, idle footprint, round trip

Measured 2026-11-26 by `JKD_MEASURE=1 go test -run TestMeasure -v ./cmd/jkd/` (the test builds
`jkd` without `-race`, spawns it through `transport.Dial` the way `jk` will, and reads
`/proc/<pid>/status`). Linux 7.3 (Fedora 45), AMD Ryzen 9 7900X (24 threads), 30 GiB, Go 1.27.3,
Unix socket transport, homes on `/var/tmp`. The test is now `./internal/daemoncmd/`, building `jk`
(whose `daemon run` the spawn starts).

| What | n | min | p50 | p90 | p99 | max |
|---|---|---|---|---|---|---|
| Cold start: `Dial{Spawn}` with no daemon → first `ping` answered | 20 | 6.9 ms | 7.0 ms | 7.3 ms | 7.5 ms | 7.9 ms |
| `ping` round trip on a connected client | 10 000 | 13 µs | 18 µs | 22 µs | 29 µs | 332 µs |
| `job/submit` of a 3-step `selftest` job → outcome (8 events streamed) | 200 | 50 µs | 65 µs | 77 µs | 110 µs | 293 µs |

Idle resident set of `jkd` (0.5 s after the first ping, one client connected, no jobs): min 10.4 MiB,
median 10.8 MiB, max 10.8 MiB over 20 daemons.

For the plan: the Java client today takes about 1.1 s for a no-op build that has to start the
engine. Starting `jkd` and getting an answer costs about 7 ms, so a cold first command is
dominated by whatever the build itself does, not by the daemon. The cold figure includes
fork/exec, Go runtime start, the election lock, bind, and the client's poll (1 ms first interval,
growing by half each try), so a few hundred microseconds of it are poll granularity.

Not measured here: the TCP transport (adds the HMAC handshake, two extra lines), macOS and
Windows, and a daemon with pack hosts or a journal loaded (this is the skeleton's floor).
