# Syntactic tier: measurements

Measured 2026-11-26 on the code in this directory.

| | |
|---|---|
| CPU | AMD Ryzen 9 7900X 12-Core Processor (24 threads) |
| RAM | 30.4 GiB |
| OS | Fedora Linux 45, kernel 7.3.4-300.fc45.x86_64 |
| Go | go1.27.3 linux/amd64 |
| Parser | `github.com/odvcencio/gotreesitter v0.58.0`, grammar packages imported one by one |

## Corpora

- **Go**: every `.go` file of this repository (`jkd`), skipping `testdata`, `vendor` and hidden
  directories: 362 files, 2,859,986 bytes. The tree was being edited by other agents during the
  runs, so node and edge counts move by a few between runs.
- **Java**: every `.java` file under `~/src/oss/jk/shared/code-graph` (read-only; that checkout is now `~/src/oss/jk-java`, the default since the repository cutover), skipping
  `build`: 70 files, 600,972 bytes. The benchmark skips when the directory is absent;
  `SYNTACTIC_JAVA_CORPUS` points it elsewhere.

## Extraction throughput

`go test -run '^$' -bench 'Extract|Link' -benchtime 5x -count 3 ./internal/graph/extract/syntactic/`

Each op extracts the whole corpus (parse with the default 300 ms deadline, walk, build the
fragment). `parallel` uses GOMAXPROCS (24) workers pulling files from a shared index.

| Corpus | Mode | Time per corpus | MB/s | files/s | Partial files |
|---|---|---|---|---|---|
| Go (jkd) | serial | 3.53–3.55 s | 0.80–0.81 | 102 | 0 |
| Go (jkd) | parallel, 24 | 0.48–0.52 s | 5.4–5.9 | 692–749 | 2 |
| Java (code-graph) | serial | 0.28–0.33 s | 1.8–2.2 | 214–251 | 0 |
| Java (code-graph) | parallel, 24 | 0.09–0.11 s | 5.4–6.5 | 632–755 | 0 |

- The parse is 93% of the CPU time (`-cpuprofile`); the walk and fragment building are about 3%.
  44% of the time is the parser's own error-recovery retry ladder
  (`retryFullParseWithDFA`), entered even on files that end up error-free.
- **Go speed depends on the code's shape, about tenfold.** GOROOT's `net/http/server.go` parses
  at 3.0–3.6 MB/s; this repository averages 0.8 MB/s, and `tsjs.go` (52 KB) 0.24 MB/s. Parsing
  successive prefixes of `tsjs.go` shows the time jump from 15 ms to 83 ms when one function is
  added; inside it, deleting the single line
  `g.qualified("", m+"."+strings.Trim(g.text(name), "'\""), graph.RelImport, name)` (inside two
  nested `for` loops) halves that function's parse time. Concatenation and calls inside nested
  loops appear to make the GLR engine fork. This is the library's old (non-`ccore`) engine;
  nothing in our walker changes it.
- **Parsing per top-level declaration instead of per file** (cut before each column-1 `func`,
  `type`, `var`, `const` and the comment lines above it) takes the jkd corpus from 3.42 s to
  2.02 s (0.83 → 1.41 MB/s), because a pathological construct then only slows its own
  declaration. Not implemented: it needs position offsets per chunk, a first pass across chunks,
  and doc comments across cuts. It is the cheapest known 1.7× if Go throughput matters.
- **The 300 ms default deadline is tight for slow Go files under load.** Serial, no file is
  partial (the slowest, `tsjs.go`, takes 250 ms). With 24 parallel workers on 12 cores, 2 files
  pass the deadline and are marked partial. Their declarations are still complete through the
  line recovery (see the package doc), but references after the stop point are lost.
  **Fixed (2026-11-26):** the default deadline now grows with the file (300 ms + 10 ms per KiB,
  at most 3 s; `tsjs.go` gets 0.82 s) and parses take one of GOMAXPROCS process-wide slots, the
  wait not counted against the deadline. Same benchmark, corpus grown to 486 files: parallel
  0.71–0.72 s per corpus (5.5–5.6 MB/s), serial 5.0–5.2 s, **0 partial files** in either mode
  (Java: parallel 0.10–0.11 s, serial 0.31–0.33 s, 0 partial).
  **Since 2026-12-11** the limit counts the parse's own CPU time (JK-8EBQG): on a starved daemon
  (two cores, forty busy loops) the wall-time limit cut a 596-byte Java controller's parse at
  400–550 ms, losing all its routes, in 15 of 40 first indexes.

## Linking

Each op: `graph.NewLinker`, `Put` every fragment of the corpus, `Graph()`. Fragments are
extracted once, outside the timer.

| Corpus | Time | Nodes | Edges |
|---|---|---|---|
| Go (jkd, 362 files) | 281–316 ms | 34,267–34,273 | 155,756–155,781 |
| Java (code-graph, 70 files) | 29–38 ms | 4,657 | 22,872 |

## Agreement with `go/parser`

`TestGoMatchesGoParser` compares every package-level function, method, type, const and var
(kind, name and line) with `go/parser`. The default run samples 80 GOROOT files of at most
64 KiB (15 under `-short` or `-race`). Run once over all of GOROOT:

`SYNTACTIC_ORACLE_ALL=1 go test -run TestGoMatchesGoParser -v ./internal/graph/extract/syntactic/`

Result: 5,877 files, 201,664 declarations, equal (64 s). Before the fixes this run drove, it
found two classes of mismatch, in 6 files:

1. The comma tokens of `const a, b = …` carry the `name` field: fixed by taking named children
   only.
2. gotreesitter misparses valid code with deeply nested function literals
   (`debug/buildinfo/buildinfo_test.go`, `net/http/httputil/reverseproxy_test.go`): error
   recovery hoisted a function-local `type` to package level and swallowed a trailing
   `const (…)` group. Fixed by treating indented declarations in a broken tree as statements and
   by the column-1 line recovery, which also reads `const`/`var` groups.

## Binary size

Built in `/var/tmp/jkd-syntactic-size` (a module `jumpkick.build/jk/sizeprobe` with
`replace jumpkick.build/jk => <this repo>`, so it may import `internal/`), with
`CGO_ENABLED=0 GOFLAGS=-mod=mod GOPROXY=off`:

```sh
go build -o out-$p ./$p
go build -ldflags='-s -w' -o out-$p-stripped ./$p
```

| Program | Default | `-s -w` | text |
|---|---|---|---|
| `hello`: `fmt.Println` | 2,346,617 | 1,515,680 | 1,467,606 |
| `graphonly`: a `graph.Registry` | 3,339,319 | 2,224,288 | 2,083,615 |
| `syntactic`: `Register` + extract one file | 20,884,785 | 14,471,328 | 13,148,149 |

The syntactic tier (runtime plus the Go, Java, TypeScript, TSX and JavaScript grammars and this
package) costs **+17.5 MB unstripped, +12.2 MB stripped** over a binary that already links
`internal/graph`, in line with the spike's +17.7 / +12.4 MB for four grammars.

## Tests

`go test -race ./internal/graph/extract/syntactic/...` runs in about 5 s; without `-race` about
1 s.

## Memory of a bulk index (2026-11-27)

Indexing this repository (639 files) with 24 parses at once peaked at 1.7–1.9 GB RSS: a parse
holds arenas and GLR scratch of about a thousand times its source (internal/graph/extract/syntactic/tsjs.go,
52 KB: 87 MB allocated; 933 MB for all files parsed one by one), and gotreesitter keeps every
released arena under 128 MB in a process-wide free list the collector cannot reclaim (live heap
after the parses: 1.25 GB). Parses now take a share of `ParseBytes` (128 KiB of source in flight
across the process, a larger file alone), and the arena pools are drained every MiB of parsed
source (`ReleaseMemory`). Peak with graphsvc's bulk-read GOGC 50: 0.74–0.82 GB; the index takes
1.6–1.95 s instead of 1.0–1.4 s. See internal/graphsvc/BENCH.md §4 for the other bounds tried.

## gotreesitter v0.59.0 (2026-12-26)

v0.59.0 parses Java, TypeScript, TSX and JavaScript on its port of tree-sitter's C core (`ccore`),
where v0.58.0 used an engine of its own. `TestParsePeak` on `bocabox-1` (10 CPUs of the Ryzen 9 7900X,
Go 1.27.5, other work running), each arm twice, alternated:

| Corpus | v0.58.0 | v0.59.0 |
|---|---|---|
| Java: `packs/java/jvm`, 3,091 files, 21.5 MB | 2.0–2.4 s, heap peak 531–547 MiB | 0.55–0.81 s, 27–32 MiB |
| JavaScript: `web`, 159 files, 21.4 MB (Monaco's bundles) | 21–24 s, 1,201–1,207 MiB | 5.3–6.6 s, 794–796 MiB |

The facts of 10,125 files (this repository's Java and JavaScript, jline3, GitNexus; files under 400 KB,
no deadline) are the same but for 22. Five valid files are no longer partial (two Java, three Monaco
bundles), a Java method reference and a lambda's `name::startsWith` read as expressions and not
types, and a JavaScript declaration's comment is whole where its first lines were dropped after an
earlier comment. The other two of the 22 are Giter8 templates, which are not Java. A stripped `jk` is
0.4 MB smaller.

A parse a limit stopped has an empty tree in both versions. After a parse v0.59.0 keeps up to 128 MiB
of record pages for the next one (131 MiB live after Monaco's bundles, 8 MiB after the Java tree),
which `ReleaseMemory` does not reach; its own timer drops them after 30 seconds unused.
