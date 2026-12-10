# Spike: scanners or tree-sitter grammars for the outline tier

## Question

The outline tier (plan Status, *Outline tier*) reads the files every repository has that are no
code: YAML and JSON, container build files, shell scripts, Makefiles, Markdown, protobuf,
Terraform/HCL, CI workflows, CODEOWNERS, TOML and properties. It records their declarations and
structure with line ranges, and the anchors they name. `gotreesitter` v0.58.0, already in
`go.mod`, vendors a grammar for each of these formats except CODEOWNERS. Should a format be read
by its grammar or by a hand-written line scanner? What does each choice cost in time, heap,
binary size and correctness, and what budget bounds a file?

## Answer in one paragraph

**Every format gets a hand-written scanner** (`internal/graph/extract/outline`, one file per
format behind one `format` interface). The scanners read the same corpus at 29–149 MB/s. That
time includes building the fragment, which the grammar numbers below leave out. Most grammars
parse at 1–6 MB/s. The faster ones (JSON, Dockerfile, make, protobuf, TOML, at 25–56 MB/s) put
errors into 5–11% of the valid files they read. The scanners record no errors on valid files.
The only gaps they record on the corpus are those of the declaration budget below (20 files:
word lists, changelogs, test messages). The grammars hold a whole tree: up to 90 MB of heap for the YAML corpus, and 47–52 MB for
Markdown and bash. The scanners hold only the facts they keep, and the most any one file
allocated is 8.4 MB (a 1 MB minified JSON file). The cost of reading a format is zero in a
repository that has none of its files. Linking a grammar costs 8–156 KB of stripped binary per
format, and loading one costs up to 2.2 MB of heap. A scanner costs neither. Each file is bounded
by a parse budget of `MaxBytes` (1 MiB). Past it, the rest of the file is one gap, so answers
over that file say they did not read it whole. There are also two declaration budgets: 2,000 per
file and 200 at one level. Past those the rest is a gap too, so a lock file's thousand
entries do not bury its structure. SQL is not this tier's: the SQL harness (`packs/sql`)
registers the `*.sql` extractor in jkd.

## What was measured

The corpus is real files of each format, taken from the Go module cache and from this repository
on the measuring machine, with no network. It is 28 MB in total, one directory per format. Each
file is named `<n>-<base name>` and is read as its base name:

| Format | Files | Size |
|---|---|---|
| yaml | 878 | 5.2 MB |
| json | 1,230 | 6.9 MB |
| bash | 793 | 4.0 MB |
| markdown | 350 | 3.8 MB |
| proto | 533 | 3.2 MB |
| toml | 304 | 1.9 MB |
| make | 365 | 1.7 MB |
| properties | 138 | 588 KB |
| dockerfile | 124 | 540 KB |
| codeowners | 19 | 76 KB |
| hcl | 15 | 64 KB |

The grammars were measured with `spikes/outline` (`go run . <corpus> <format>`), one format per
process so the peak heap is clean, and `go run . load` for the cost of the first `Language()`.
Binary size was measured with `spikes/outline/size/<format>`: a stripped binary that links one
grammar, over a base that already links the four the syntactic tier uses (Java, JavaScript, TSX,
TypeScript; the base is 5,382,304 bytes).

The scanners were measured with `BenchmarkOutline`
(`JK_OUTLINE_CORPUS=<corpus> go test -run '^$' -bench Outline -benchtime 10x
./internal/graph/extract/outline`). It runs the extractor, from bytes to a finished
`graph.Fragment`, on every file of a format.

Both were measured on an AMD Ryzen 9 7900X (12 cores) under Fedora, on 2026-12-10. The load
average was 0.6 during the grammar runs and 2.9 during the scanner runs.

### Tree-sitter grammars (gotreesitter v0.58.0)

| Format | MB/s | Peak heap | Valid files with an error node | Binary (stripped) | First load |
|---|---|---|---|---|---|
| yaml | 5.6 | 89.9 MB | 0 / 878 | +131,072 B | 0.2–2 ms |
| json | 28.3 | 26.7 MB | 0 / 1,230 | +8,192 B | |
| bash | 4.2 | 51.8 MB | 19 / 793 | +155,648 B | 8.5 ms, 2.23 MB |
| dockerfile | 24.9 | 4.1 MB | 16 / 124 | +16,384 B | |
| make | 39.3 | 5.6 MB | 40 / 365 | +28,672 B | |
| markdown | 2.2 | 46.9 MB | 1 / 350 | +77,824 B | |
| proto | 56.1 | 8.0 MB | 20 / 533 | +12,288 B | |
| hcl | 2.3 | 13.1 MB | 2 / 15 | +24,576 B | |
| toml | 31.7 | 5.7 MB | 16 / 304 | +8,192 B | |
| properties | 1.2 | 14.6 MB | 0 / 138 | +16,384 B | |

The process reading the YAML corpus peaked at 136 MB RSS. YAML allocated 3.7 bytes per byte
read, JSON 2.1, bash 55.5. A grammar's first load cost 0.2–2 ms and 0.01–0.8 MB of retained heap,
except for bash (above) and SQL, which cost 34 ms and 9.9 MB. Every grammar parses only. The
numbers include no walk of the tree into facts and no fragment.

### Scanners (this package)

| Format | MB/s | Bytes allocated per byte read | Most one file allocated | Files with a gap |
|---|---|---|---|---|
| yaml | 148.7 | 6.9 | 0.84 MB | 2 (more than 200 entries at one level) |
| bash | 112.7 | 2.4 | 0.17 MB | 0 |
| json | 93.4 | 8.3 | 8.36 MB | 6 (more than 200 entries at one level: word lists) |
| markdown | 93.1 | 7.3 | 1.18 MB | 8 (more than 200 entries at one level: changelogs) |
| properties | 79.7 | 4.7 | 0.05 MB | 0 |
| codeowners | 74.9 | 3.4 | 0.06 MB | 0 |
| dockerfile | 73.5 | 6.7 | 0.15 MB | 0 |
| toml | 44.2 | 14.0 | 1.21 MB | 0 |
| proto | 42.1 | 14.4 | 1.22 MB | 4 (more than 200 entries at one level: test messages) |
| make | 37.4 | 13.2 | 0.58 MB | 0 |
| hcl | 28.9 | 23.4 | 0.19 MB | 0 |

These numbers are for the whole extractor: the scan, the declarations, the symbols, the anchors
and the finished, canonical fragment. The allocation is mostly the fragment's strings: symbols,
signatures and spans. Nothing outlives the fragment, which the cache stores and the linker
compacts. HCL's corpus is 15 small files, so its fixed cost per file dominates.

The first version of the scanners was slower than these numbers. JSON ran at 1.2 MB/s, because
each value's column was found by searching its line, which is quadratic on a minified file.
Bash, make and protobuf were dominated by regular expressions run on every line. The fixes were
to record a value's column during the parse, to test cheaply which expression a line can match
before trying it, and to replace the path expression with a tokenizer. Those fixes brought the
scanners to the numbers in the table.

## Choice per format

| Format | Choice | Why |
|---|---|---|
| YAML (Kubernetes, compose, Helm, OpenAPI, workflows, forge templates) | scanner | The grammar runs at 5.6 MB/s with a 90 MB heap. An outline needs keys, items and their lines, not a full tree. Flow collections are kept as text, anchors and aliases are not followed, and Helm `{{ }}` lines are skipped, which the grammar would read as errors. |
| JSON | scanner | The grammar is fast but holds a 27 MB heap. The scanner reads comments (tsconfig, devcontainer), and a syntax error ends its reading as a gap. |
| Dockerfile | scanner | The grammar errs on 13% of valid files. Instructions are lines. |
| shell | scanner | The grammar runs at 4.2 MB/s, allocates 55 bytes per byte read, and errs on 2.4% of valid files. Functions are found by their header and brace depth. |
| Makefile | scanner | The grammar errs on 11% of valid files. |
| Markdown | scanner | The grammar runs at 2.2 MB/s with a 47 MB heap. Headings and fences are lines. |
| protobuf | scanner | The grammar errs on 3.8% of valid files. Declarations are found by keyword and brace depth. |
| Terraform/HCL | scanner | The grammar runs at 2.3 MB/s. |
| TOML | scanner | The grammar errs on 5.3% of valid files. |
| properties | scanner | The grammar runs at 1.2 MB/s. |
| CODEOWNERS | scanner | No grammar exists. |
| SQL | none here | `packs/sql` reads it: PostgreSQL's parser exactly, and other dialects at a token floor. This tier does not duplicate it. |

No grammar is linked for the outline tier, so no per-grammar opt-in is needed. If a grammar is
adopted later, register it lazily as the syntactic tier does (`syntactic.Discover`): a format
none of a repository's files have then costs no load and no heap.

## Bounds

- `MaxBytes` (1 MiB) is the most of a file a scanner reads. The rest is one gap,
  "past the outline tier's 1024 KiB budget". The walk's own bound (`MaxFileBytes`) still applies
  first: a file over it is counted as unsearched, by why.
- There is a budget of 2,000 declarations per file and 200 at one level (under one parent, or at
  the top). Past either, the
  rest is a gap, and the answer says the file was not read whole.
- A Helm values file defines at most 1,000 configuration keys.
- A script records at most 50 command lines.
