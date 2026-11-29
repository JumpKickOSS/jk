# Spike: a pure-Go tree-sitter for the syntactic tier

## Question

Plan section 7 needs a real parser inside `jkd` that gives code-graph facts on code that may
not compile, without cgo if possible. Is `github.com/odvcencio/gotreesitter` (a pure-Go
tree-sitter runtime) usable for Java, Go, TypeScript and C#? We need to know if it is correct,
how it recovers from errors, how fast it is, what it costs in memory and binary size, whether
queries and concurrency work, and how healthy the project is. If not, what should we use
instead?

## Answer in one paragraph

**Adopt behind an interface, for Go, Java and TypeScript only, with the conditions below. Do not
use it for C#.** It builds with `CGO_ENABLED=0`. On 15 large valid Go, Java and TypeScript files
its trees match the C runtime's node for node (one Go node ended one byte off). Its declaration
lists match `go/parser`, javac and tsc exactly. TypeScript runs on the library's newer core
(`ccore`) and is fast: 18 MB/s, 2.7× faster than C through cgo, and incremental reparse is
17–46× faster than a full parse. Java and Go stay on the older engine: 2.3–2.5 MB/s (2.5–2.7×
slower than C), incremental reparse is *slower* than a full parse, and parsing broken code can
take 10–60× longer than in C (1 s for a broken 243 KB `proc.go`, 17 ms in C). C# is wrong
without reporting it. In valid files it silently drops `using` directives and `#if` nodes and
misparses generic calls, recovery loses declarations C keeps, and it parses at 0.27 MB/s. The
binary cost is high: the runtime alone adds about 14.7 MB (10 MB stripped) to a hello-world.

## What was measured

- Correctness on valid code. We counted ERROR and MISSING nodes, compared declarations with an
  independent parser (`go/parser`, javac's parse-only API, the TypeScript 5.9.3 compiler API, and
  a rough regex for C#), and diffed every named node (type, start byte, end byte) against the C
  runtime through cgo, with grammars pinned to the same commits.
- Error recovery under three kinds of damage: deleting a `{`, inserting garbage, and truncating
  in the middle of a method. We report the declarations kept before and after the damage, with
  the same experiment run on the C runtime.
- Parse speed, allocations, retained heap, and grammar load time.
- Incremental reparse after a one-byte insertion, compared with a full parse.
- Binary size for the runtime alone, 1 grammar, the 4 grammars and all 206, and whether unused
  grammars are dead-code-eliminated.
- Queries: one S-expression declaration query per language, and the time it takes.
- Concurrency: 8 goroutines, each with its own parser, sharing a `Language` and a `Query`, under
  `-race`.
- Project health, from the module's own files.

## Machine and versions

| | |
|---|---|
| CPU | AMD Ryzen 9 7900X 12-Core Processor (24 threads) |
| RAM | 30.4 GiB |
| OS | Fedora Linux 45, kernel 7.3.4-300.fc45.x86_64 |
| Go | go1.27.3 linux/amd64 |
| C compiler (cgo reference only) | gcc 16.2.1, cgo default `-O2 -g` (checked with `go build -x`) |
| Library under test | `github.com/odvcencio/gotreesitter v0.58.0` (proxy time 2026-11-20T15:55:48Z) |
| Grammar commits (from its `grammars/languages.lock`) | tree-sitter-java `e10607b4`, tree-sitter-go `2346a3ab`, tree-sitter-typescript `75b3874e`, tree-sitter-c-sharp `9150f7d5` |
| cgo reference | `github.com/tree-sitter/go-tree-sitter v0.25.0`, with the four grammar modules pinned to the same commits above |
| Oracles | javac from temurin-25.0.4.1, TypeScript 5.9.3 on Node 24.22.0, Go's `go/parser` |

## Corpus

Twenty real files, 5 per language, 1.70 MB in total:

- Java: the 5 largest non-build `.java` files in `~/src/oss/jk` (63–90 KB each; that checkout is now
  `~/src/oss/jk-java`).
- Go: GOROOT `runtime/proc.go` (243 KB), `net/http/server.go`, `net/http/transport.go`,
  `go/types/expr.go`, `go/types/decl.go`.
- TypeScript: maplibre-gl `map.ts`, `style.ts`, `placement.ts`; yaml-ast-parser `loader.ts`; zod
  `v3/types.ts` (51–168 KB).
- C#: flatbuffers' `ByteBuffer.cs`, `FlatBufferBuilder.cs`, `FlatBufferVerify.cs`,
  `FlatBuffersExampleTests.cs`, and the generated `Monster.cs` (33–98 KB), taken from the Go
  module cache. `ByteBuffer.cs` has 91 preprocessor lines.

## 1. Build and correctness on valid code

`CGO_ENABLED=0 go build` succeeds. The module requires Go 1.22 and pulls in only
`golang.org/x/sync` and `gopkg.in/yaml.v3`.

| Language | Files clean (no ERROR/MISSING) | Declarations vs oracle | Named-node diff vs C runtime |
|---|---|---|---|
| Java | 5/5, with both the DFA lexer and the hand-written Java token source | **5/5 exact** vs javac (376 declarations) | **5/5 identical** (42,190 nodes) |
| Go | 5/5 | **5/5 exact** vs `go/parser` top-level decls (662) | 4/5 identical. `server.go`: one `statement_list` ends 1 byte earlier (125659 vs 125660) |
| TypeScript | 5/5 | **5/5 exact** vs tsc (731) | **5/5 identical** (62,485 nodes) |
| C# | 4/5. `ByteBuffer.cs` has 12 ERROR and 3 MISSING (C has 178 ERROR and 2 MISSING on the same file) | no real oracle. The regex differences are constructors and delegates, except in `ByteBuffer.cs` (below) | **1/5 identical**. Silent differences in 3 valid, error-free files (below) |

C# findings (none of these trees has an ERROR node, so nothing reports the problem):

- **Dropped nodes.** In `Monster.cs` the four `using global::System...;` directives inside the
  namespace (bytes 141–239) are missing from the tree, and so are all 24 `preproc_if` and
  `preproc_else` nodes. A query for `(using_directive)` matches 0 times. The C runtime has all of
  them. A 6-line snippet with the same `using` lines parses correctly, so the loss depends on the
  input.
- **Misparsed generic call.** In `FlatBufferBuilder.cs`, `_bb.Put<T>(_space, ptr, sizeInBytes)`
  parses as `binary_expression(binary_expression(_bb.Put < T) > (...))`. C parses it as an
  `invocation_expression`.
- **Casts parse differently.** In `FlatBufferVerify.cs`, `(uint)(x.Position) + K` parses as
  `binary_expression(cast, K)`. C parses it as `cast(prefix_unary(+K))`. The pure-Go tree is the
  correct C#, but it is not the reference tree.
- **Missing name fields in a file with errors.** In `ByteBuffer.cs` the three
  `class_declaration` nodes have no `name` field, even the two subtrees with no errors. Field
  queries then miss every class and capture a `modifier` (`public`, `protected`) as a method
  name.

## 2. Error recovery

Each file is damaged in the middle (the first `{\n` after the halfway byte). "Before" is the
number of valid-file declarations that start before the damage and are still found by the
declaration query. "After" is the same count for declarations after the damage. Truncation has
no "after". Figures are summed over the 5 files per language, pure Go vs C:

| Language | Damage | Before, pure Go | Before, C | After, pure Go | After, C |
|---|---|---|---|---|---|
| Java | delete `{` | 233/233 | 232/233 | 143/143 | 122/143 |
| Java | insert garbage | 233/233 | 232/233 | 128/143 | 99/143 |
| Java | truncate | 222/233 | 226/233 | – | – |
| Go | all three | identical to C: 293/293 before, 369/369 after for delete and garbage | | | |
| TypeScript | all three | identical to C on every file (delete `{` loses 300 of 346 after-damage declarations in **both**) | | | |
| C# | delete `{` | 372/438 (`ByteBuffer.cs` 0/50) | 441/441 | 23/101 | 48/64 |
| C# | insert garbage | 436/438 | 441/441 | 20/101 | 64/64 |

The C# denominators differ because each runtime's own valid-file parse is the baseline, and
`ByteBuffer.cs` already differs on valid input.

What this shows:

- Go and TypeScript recover exactly as C does.
- Java recovers as well as C or better on these cases. Pure Go keeps 21 and 29 more after-damage
  declarations, and loses 4 more of the enclosing class plus the truncated method on truncation.
  In every runtime, truncation loses the unterminated method and its enclosing class: the class
  node becomes ERROR, so `class_declaration name:` no longer matches.
- C# loses most declarations after the damage, where C keeps nearly all of them.

**Parsing broken code is slow.** Pure Go took 128–1074 ms per damaged Go file (`proc.go`: 990 ms
and 1074 ms; C: 17 ms and 21 ms). Java took 21–117 ms (C: 3–15 ms) and C# up to 954 ms (C:
17 ms). TypeScript is the same as C (2–22 ms).

## 3. Parse speed, allocations, memory

`go test -bench 'BenchmarkParse$' -benchmem -count 3 -benchtime 2s` parses every file of a
language once per op with one reused parser, and reports MB/s over source bytes. The C column
is the sum, over the files, of each file's best-of-5 parse time through cgo.

| Language (corpus bytes) | Pure Go MB/s (3 runs) | ns per op | B per op | allocs per op | C via cgo, MB/s | Pure Go vs C |
|---|---|---|---|---|---|---|
| Java (356,878) | 2.27 / 2.32 / 2.29 | 153–157 ms | 1.8–10.1 MB | 903–1004 | 6.1 | 2.7× slower |
| Go (560,566) | 2.54 / 2.54 / 2.56 | 219–221 ms | 1.8–4.4 MB | 246–286 | 6.4 | 2.5× slower |
| TypeScript (519,993) | 18.05 / 18.18 / 18.15 | 28.6–28.8 ms | 0.56–0.63 MB | 115–175 | 6.8 | **2.7× faster** |
| C# (260,207) | 0.26 / 0.27 / 0.27 | 960–994 ms | 279–299 MB | 193,400–193,745 | 1.8 | 6.7× slower |

- The speed split follows the engine. TypeScript is one of the 34 grammars certified onto
  `ccore` in v0.58.0 (listed in `testdata/ccore_certificates.json`). Java, Go and C# are not, and
  `SetAdmissionCandidateRoute(true)` does not move them (Java 2.2 MB/s, Go 3.0 MB/s, C# 0.3 MB/s).
- A new parser per file (`BenchmarkParseNewParser`) costs the same. A distinct input every
  iteration (`BenchmarkParseUnique`) also gives the same Java and TypeScript figures, so no cache
  inflates them.
- Time per file is uneven. Java files take 6–80 ms warm. `Monster.cs` takes 592 ms and
  `ByteBuffer.cs` 337 ms (C: 58 ms and 37 ms).
- The parse is single-threaded: `/usr/bin/time` shows 104% CPU.

Grammar load (the first `Language()` call, which decompresses the blob), and the heap retained
by 5 live trees per language (`go run . load`, `go run . mem`):

| Language | First `Language()` | Heap retained by the grammar | First tiny parse | Retained per source byte | Retained per node |
|---|---|---|---|---|---|
| Java | 3.9 ms | 0.9 MB | 12.8 ms | 222 B (79 MB for 357 KB) | 1,069 B |
| Go | 8.1 ms | 2.2 MB | 1.9 ms | 88 B (49 MB for 561 KB) | 425 B |
| TypeScript | 6.8 ms | 2.0 MB | 19.4 ms | 19 B (10 MB for 520 KB) | 92 B |
| C# | 24.2 ms | 7.2 MB | 13.0 ms | 367 B (95 MB for 260 KB) | 1,427 B |

Trees on the old engine are expensive to keep, so the daemon should extract facts and release
each tree at once. Memory of a retained C tree was not measured *(unverified)*.

## 4. Incremental reparse

Insert one byte into an identifier in the middle of the file, then call `Tree.Edit` and
`ParseIncremental` with the old tree. The old tree is built off the clock. Results are from
`BenchmarkIncremental` on the largest file of each language, `-count 2 -benchtime 10x`:

| Language (file) | Incremental | Full | Incremental allocs and bytes |
|---|---|---|---|
| Java (`ParityRules.java`, 90 KB) | 58–62 ms | 18.3 ms | 515 allocs, 16.8 MB |
| Go (`proc.go`, 243 KB) | 283–286 ms | 95–96 ms | 1,130 allocs, 79–83 MB |
| TypeScript (`map.ts`, 168 KB) | **0.33 ms** | 5.5 ms | 39 allocs, 0.19 MB |
| C# (`Monster.cs`, 98 KB) | 240–242 ms | 575–579 ms | 27,290 allocs, 41 MB |

`go run . incr` shows the same pattern on all 20 files:

- TypeScript: 17–46× speedup, except `loader.ts` (1.0×).
- Java: 0.3–0.7×, so incremental is slower than a full parse.
- Go: 0.3–0.9×.
- C#: 1.0×, except `Monster.cs` (2.4×).

The incremental tree equalled the full-parse tree (S-expression compare) in every case.

## 5. Binary size

Tiny programs in `spikes/treesitter/size/`, built with `CGO_ENABLED=0`:

| Program | Default flags | `-ldflags='-s -w'` | text segment |
|---|---|---|---|
| hello world (`fmt` only) | 2,346,793 | 1,515,680 | 1.47 MB |
| runtime, no grammar | 17,037,983 | 11,554,976 | 11.25 MB |
| runtime + Java | 19,555,435 | 13,451,424 | 12.47 MB |
| runtime + Java, Go, TypeScript, C# | 20,083,783 | 13,963,424 | 12.50 MB |
| runtime + all 206 grammars (`grammars` catalog) | 38,354,508 | 31,445,152 | 30.50 MB |
| *cgo reference* (`cgoref`: go-tree-sitter + the 4 C grammars + the spike's own code) | 13,151,984 | 11,642,848 | – |

How grammars are packaged:

- Each grammar is a gzip-compressed parse-table blob, embedded with `//go:embed` in one package,
  `grammars/grammar_blobs` (17 MB on disk). For example, `java.bin` is 46,587 bytes, or 420,120
  uncompressed; `c_sharp.bin` is 313,902.
- Each grammar also has a standalone package (`grammars/java` and so on) that registers its blob
  with `grammars/runtime`. That package holds the hand-written external scanners and lexers for
  every language: 695 files, about 0.9 MB of symbols.
- **Unused blobs are dead-code-eliminated.** The Java-only binary contains only Java's 46,587-byte
  blob. The four-grammar binary contains the four blobs and no others (checked with
  `go tool nm`).
- The cost is mostly the runtime: about 4.3 MB of `gotreesitter` symbols plus metadata, and
  language-specific code in the root package (`parser_result_<lang>.go`) that is always linked.
  For example, 157 Rust symbols are present in the Java-only binary.
- Importing the `grammars` catalog links all 206 blobs (+18 MB). It also links four copyleft
  grammars (caddy, disassembly and jq under GPL-3.0, nim under MPL-2.0) unless you build with
  `-tags gotreesitter_no_copyleft`.

## 6. Queries

`ts.NewQuery` compiled one declaration query per language (alternations of patterns with field
constraints and `@type`/`@method` captures, in `langs.go`). On valid files the matches equal the
oracles exactly (section 1). The same query text, unchanged, compiled and ran on the C runtime
too.

`BenchmarkQuery` runs the query over pre-parsed trees, per corpus pass:

| Language | Time | MB/s | allocs per op |
|---|---|---|---|
| Java | 2.15–2.17 ms | 164–166 | 6,437 |
| Go | 5.80–5.97 ms | 94–97 | 10,160 |
| TypeScript | 23.4–23.7 ms | 22 | 12,474–12,489 |
| C# | 1.86–1.91 ms | 136–140 | 9,299 |

The TypeScript query costs almost as much as the TypeScript parse, possibly because of the
`name: (_)` wildcards *(cause unverified)*. The library also ships a `FactProgram` extractor and
tags queries; neither was measured *(unverified)*.

## 7. Concurrency

- `TestConcurrentParsers` passes under `go test -race`: 8 goroutines, each with its own `Parser`,
  sharing one `Language` and one `Query` per language, parse all 20 files. Every tree fingerprint
  and declaration count equals the sequential run (52.6 s under race).
- One `Parser` shared by 4 goroutines (`TS_SPIKE_SHARED=1`) reports `DATA RACE`, as expected:
  parsers are per goroutine. The library ships a `ParserPool`.
- The docs warn that `ParseIncremental` rewrites parent links in the old tree, so the old tree
  must not be read concurrently during an incremental parse *(read in docs, not tested)*.

## 8. Project health (from the module's files)

- **Version and churn.** v0.58.0, MIT, copyright 2026 by a single author. The proxy lists 112
  tagged versions. The changelog shows 0.52.0 (2026-09-05) through 0.58.0 (2026-11-20): 7 minor
  releases in 11 weeks. Pull requests are numbered past #1700.
- **Trees change between releases.** The v0.58.0 upgrade notes say trees for the certified
  grammars change, now matching C. A pinned version and a differential test are therefore
  required.
- **Size.** 63 MB module, about 820k lines of Go, 1,379 `_test.go` files.
- **Coverage claims (self-reported).** "206 grammars, all producing error-free trees on smoke
  samples". `ccore` "equals pinned C 0.27.1 on 1,197 of 1,198 decision traces … On real files,
  178 of 202 grammars are fully equal". A required CI job, `ccore-equality-cgo`, compares with C.
  No coverage percentage is given.
- **Not checked.** Open issues, bus factor and the test-coverage percentage *(unverified, web not
  consulted)*.

## Recommendation

**Adopt `gotreesitter` behind a `jkd` syntax interface for Go, Java and TypeScript. Do not use
it for C#.** The interface should be "parse a file and return declaration and reference facts
with spans", not tree-sitter types, so the implementation can be swapped per language. The
conditions:

1. **Pin the version** and gate upgrades on a differential corpus test against the C runtime.
   The `cgoref` tool here is that test: it is cgo, but only as a test tool, never in `jkd`.
2. **Import the per-grammar packages only**, never the `grammars` catalog. The catalog adds
   18 MB and GPL grammars.
3. **Bound every parse.** Use `SetTimeoutMicros` or `SetParseWorkLimits` and a memory budget,
   because broken Java and Go can take 10–60× longer than valid code. A stopped parse returns a
   partial tree with a stop reason; grade its facts lower.
4. **Use one parser per goroutine** (or `ParserPool`). Extract facts and release the tree at
   once: retained trees cost 88–222 B per source byte on the old engine.
5. **Do a full reparse per changed file for Java and Go.** Incremental reparse only pays on
   `ccore` grammars, TypeScript today. At 2.3–2.5 MB/s per core, a 50 MB Java repository is about
   20 s of CPU, about 2 s on 12 cores *(extrapolated, not run)*. A single-file save costs
   6–100 ms.
6. **For C#,** get syntactic facts from the .NET pack (Roslyn's syntax API also works on broken
   code), or revisit when `c_sharp` is certified onto `ccore`.
7. **Accept the binary cost** of about +17.7 MB unstripped (+12.4 MB stripped) for the runtime
   and four grammars, or measure trimming it before phase 1.

**Alternatives considered:**

- **cgo** (`tree-sitter/go-tree-sitter`, measured here; `smacker/go-tree-sitter` not measured).
  It is the reference for correctness, and 2.5–7× faster for Java, Go and C#, and far faster on
  broken code. But it breaks AGENTS.md's no-cgo rule and turns trivial cross-compilation to
  Windows and macOS into a C cross-toolchain per target. Keep it as the test oracle only.
- **wasm grammars under wazero.** No cgo, and the C runtime's exact behaviour. Speed, binary size,
  start-up and the availability of a WASI build of the runtime were not measured
  *(unverified)*. It is the fallback if the old engine's error-path latency or C# correctness
  proves unacceptable for a language we need.

## Risks

- **Young, fast-moving, single-maintainer project.** Releases change trees, so pinning and the
  differential test are mandatory.
- **Two engines.** Only grammars certified onto `ccore` get C-equal trees, C-like speed and useful
  incremental reparse. Others run on an engine that silently produced wrong C# trees here, and
  may for other grammars we add later. Every new language needs its own named-node diff against
  C before it is trusted.
- **Error-path latency on Java and Go.** A broken file is the normal case for a syntactic tier.
  We saw 1 s on a broken 243 KB Go file, so parses need deadlines.
- **Memory.** Old-engine trees retain 88–367 B per source byte, and the C# corpus pass allocates
  280 MB. A daemon that keeps trees for many files would need a cache bound.
- **Binary size.** The runtime adds about 10 MB stripped before any grammar.
- **Licensing.** The library is MIT, but the catalog bundles GPL grammars. Per-grammar imports
  avoid them, and each grammar's own license is listed in the module's `licenses/` directory.

## How to re-run

```sh
cd spikes/treesitter
./corpus.sh                                   # copies the 20 files to /var/tmp/jkd-ts-spike/corpus
TS_LIB=$HOME/src/gyggly/web/node_modules/typescript go run . check   # ERROR/MISSING + oracles (needs JAVA_HOME, node)
go run . recover                              # damage experiment (TS_SPIKE_VERBOSE=1 lists lost decls)
go run . incr                                 # incremental vs full, all files
go run . load && go run . mem                 # grammar load time, retained heap
go test -run '^$' -bench 'BenchmarkParse$|BenchmarkParseNewParser|BenchmarkParseUnique|BenchmarkQuery' -benchmem -count 3 -benchtime 2s .
go test -run '^$' -bench BenchmarkIncremental -benchmem -count 2 -benchtime 10x .
go test -race -run TestConcurrentParsers -count 1 .
for p in runtime one four all; do CGO_ENABLED=0 go build -o /var/tmp/jkd-ts-spike/size-$p ./size/$p; done
mkdir -p /var/tmp/jkd-ts-spike/dump && go run . dump /var/tmp/jkd-ts-spike/dump
cd cgoref && go run . && go run . recover && go run . dump /var/tmp/jkd-ts-spike/dump   # needs gcc
```

Then diff each `/var/tmp/jkd-ts-spike/dump/<file>.c.txt` against `<file>.go.txt`. Set
`TS_SPIKE_CORPUS` to use another corpus directory. `spikes/treesitter` and `spikes/treesitter/cgoref`
are separate modules, so the root `go.mod` is untouched and `go vet ./...` at the root skips them.
