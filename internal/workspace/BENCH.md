# internal/workspace benchmarks

2026-11-27. AMD Ryzen 9 7900X (12 cores, 24 threads), Linux 7.3, Go 1.27.3, page cache warm (no
cold-cache run: dropping caches needs root). `JKD_BENCH_REPO=<tree> go test -run '^$' -bench
RealRepo -benchtime 3s -count 3 ./internal/workspace/`.

Tree: a copy of the Java implementation's tree (the `wip/pack-host` worktree, without `.git`,
`target` and `node_modules`) put through `packs/java/cmd/jk-manifest-rewrite`, so every manifest is
in the current format: 65 members listed literally in the root's `[workspace] members`, 133 files
and directories fingerprinted. Claims: a JVM pack (`[java]`, toolchain kind `jdk`, `pom.xml` as an
import file) and a Node pack (`[node]`, `package.json` marker), with one extra lane
(`javaLikeClaims` in `bench_test.go`).

| Benchmark | What | Time per op (3 runs) | Allocations |
|---|---|---|---|
| `LoadRealRepo` | parse the root and 65 member manifests, expand members, list each member directory for native files, decide packs, resolve `[uses]`, build the graph, stamp the fingerprint | 3.34 / 3.27 / 3.34 ms | 3.94 MB, 51.7k |
| `OpenRealRepoFromMember` | the same from `shared/core/src`: climb to `/`, classify each ancestor's `jk.toml`, then load | 7.66 / 7.48 / 7.51 ms | 6.01 MB, 73.1k |
| `FingerprintChangedRealRepo` | is the cached workspace still current? one stat per stamped entry, no reads | 149 / 149 / 149 µs | 34 KB, 266 |
| `LockInputsRealRepo` | per-pack digests of the manifest inputs for lock freshness | 252 / 253 / 254 µs | 284 KB, 661 |

The 2026-11-26 run (the flat format read through an in-memory `modules` → `members` rewrite, and a
mimic JVM pack claiming 49 top-level tables) measured 4.2–4.9 ms, 3.8–5.3 ms, 161–288 µs and
1.3–1.5 ms. Lock inputs are cheaper now that each member's pack tables are one `java` subtree to
canonicalise; `OpenRealRepoFromMember` was not investigated (the tree now sits under `/var/tmp`,
with more ancestors to classify).

Reading: a daemon that keeps the parsed workspace pays ~0.2 ms per request to confirm it is still
current and ~4.5 ms to reload it after a manifest edit. Member manifests are read on up to
max(4, GOMAXPROCS) goroutines; each manifest is parsed twice (go-toml's decoder for the values, its
`unstable` parser for key positions), which is most of the allocation count and the first thing to
fuse if load time ever matters. `LockInputs` is dominated by `encoding/json` canonicalising each
member's pack tables.

Members by primary pack: all 65 `java`. `clients/web` and `e2e/cli` write a Node build inside a JVM
module as `[java] node = 24` (the JVM pack's key, as in jk), so they carry the `[java]` table and no
`[node]` table; under the old claims they were the Node pack's.
