# SQL, Go-native: parsers, catalog, static and live schema, agent tools

Ticket JK-V56CZ (epic JK-VAEGQ). A design with measurements; no product code. Every number below was
measured on this machine (Linux amd64, 24 cores, 30 GiB) between 13:30 and 17:00 on 2026-11-29, with
the load average written beside it. The prototypes are scratch modules under `/var/tmp/q4` (removed
after the run; how to rebuild them is in Appendix A).

## 1. Decisions proposed

1. **PostgreSQL's exact parser is libpg_query 18.1.0 compiled to WebAssembly and run in-process on
   wazero (pure Go).** On 18,493 statements it gives the same JSON tree as native libpg_query 18.1.0,
   byte for byte, on every one of the 18,453 it accepts, and rejects the same 40. It costs about 7×
   native per statement (p50 23 µs against 3 µs), a one-time module compile (0.78 s and a 310 MB
   transient peak, then 0.3 s and 36 MB from wazero's on-disk cache) and about +2.1 MB on a
   52.8 MB stripped jkd (§3.5). jkd stays static and cross-compiles from one host. **The native route is
   not needed**: it loses nothing on fidelity, and its only gain (speed) does not matter at the sizes
   an agent reads. Its isolation design (§4) is ready and measured, as a helper process, in case
   parse throughput ever becomes the bottleneck.
2. **The syntactic floor is the tree-sitter SQL grammar already in our dependency**
   (`gotreesitter`, grammar `m-novikov/tree-sitter-sql`): error-tolerant, used for a file mid-edit,
   a file the exact parser rejects, and every dialect without an exact parser. Answers say which
   parser produced them.
3. **Other dialects** (§5): SQLite in-process (`rqlite/sql` for syntax, +0.3 MB; the real SQLite
   engine in pure Go, `modernc.org/sqlite`, as its exact tier). MySQL/MariaDB, SQL Server and Oracle
   through Bytebase's ANTLR grammars (BSD-3, pure Go), which are too large for jkd (+37 MB for the
   three) and go in one optional pure-Go helper binary, `jk-sql`, run by jkd as a managed process:
   the same boundary §4 designs for a native parser, used here for size.
4. **JumpKick reimplements Smaq's generic agent tools; Smaq keeps typed queries** (§2).
5. **The catalog is a small Go model** whose tables, columns, keys, indexes and views become graph
   nodes keyed by the anchor ids the graph already has (`table:`, `column:`), with a database and a
   schema in the key only where a workspace has more than one (§6).

## 2. What moves from Smaq and what stays

Smaq (`~/src/oss/smaq`, Java, the owner's) was read module by module: `core/model` (2,076 lines),
`core/ddl` (5,501), `core/sql` (2,933), `core/analyzer` (11,424), `core/catalog`, `core/migrate`,
`engines/*` (7,935), `tools/cli` (MCP and CLI), `testing/`.

| Smaq piece | What it is | JumpKick |
|---|---|---|
| `core/model` `Schema`, `Table`, `Column`, keys, `Index`, `EnumType`, `NeutralType` + verbatim engine type | catalog IR | **reimplement** (§6.1), plus what Smaq keeps only privately: sequences, routines, domains, extensions, comments |
| `core/ddl` | static DDL interpreter: PG over libpg_query JSON (~2,600 lines), T-SQL, Oracle, Db2 over token cursors | **reimplement** the PG one over the same JSON (§7.1); its supported and refused statement lists are the spec; T-SQL/Oracle/Db2 later |
| `core/sql` | hand-written lexers and statement splitter (dollar quotes, `GO`, SQL*Plus `/`, `BEGIN ATOMIC`), never throws | **reimplement** (the splitter is needed before any parser, and for the floor) |
| `core/migrate` discovery | Smaq's own layout only (`db/migrations/<yyyyMMddTHHmm>_<slug>.sql`, `db/repeatable/`) | **reimplement wider**: Flyway, Liquibase, golang-migrate, Prisma, Alembic, Smaq's (§7.2); applying migrations stays Smaq's |
| `core/catalog` `SchemaDigest` (`schema.md`), `SchemaSql` | digest and normalised DDL; no budget mechanism | **reimplement** with a byte budget (§8); drop `→ IdType` and shapes |
| `MigrationLints` L101–L110 | destructive change, table rewrite, non-concurrent index, rename, … | **reimplement** as the migration-impact tool's warnings (§8) |
| `Impact` | queries by catalog lineage, views by regex, migrations by token | **reimplement over the graph**: uses come from code in every language (§9), not from Smaq's query files |
| `where` | catalog and Smaq's generated files only; reads no application code | replaced by the graph's `usages` on a table or column anchor |
| `engines/*` introspection (pg_catalog, sys.*, information_schema, sqlite pragmas, Oracle user_*) | live schema | **reimplement** the PG and SQLite readers first (§7.3), read-only |
| `run_readonly` guard stack | local-only, read-only role, deny list, row cap, rollback, redaction | **reimplement** if and when a query tool is added (not in this plan) |
| `QueryEntry`, parameter typing, `TypeDef`, shapes, `check_sql`, `contract`, nullability analyzer, static typers, codegen, runtime, provisioning, migrator | typed data access | **stays Smaq's**. JumpKick is not an ORM replacement |

Later (not in this plan): a hook through which Smaq, given JumpKick's catalog, adds its typed-query
advice to an answer (`where` a query is generated, which method a column reaches).

## 3. The PostgreSQL parser race

### 3.1 Corpus

18,493 statements from 1,006 files, split once by native libpg_query 17 (`pg_query_split_with_parser`,
falling back to the scanner):

| Corpus | Files | Statements | What |
|---|---|---|---|
| `sqlc` | 500 | 1,019 | Smaq's corpus (`testing/corpus/postgres/sqlc`, MIT): the same 1,019 statements ADR-002 counted |
| `smaq-misc` | 17 | 120 | Smaq's own: nullability corpus, `examples/pg-saas`, runtime test project; 40 are query files with `:name` parameters PostgreSQL rejects |
| `gitlab` | 1 | 15,603 | GitLab's `db/structure.sql` (pg_dump, 2.9 MB): partitions, triggers, functions, every index kind |
| `mattermost` | 484 | 1,061 | Mattermost's PostgreSQL migrations (golang-migrate style up/down files) |
| `pagila` | 2 | 406 | pagila schema (a pg_dump, since edited by hand: it now holds a PostgreSQL 18 `VIRTUAL` generated column) |
| `sakila`, `chinook` | 2 | 284 | jOOQ's Sakila and Chinook, PostgreSQL edition |

The reference is native libpg_query. Fidelity: a statement native accepts and a candidate rejects
is a false reject; the reverse a false accept; for statements both accept, the trees are compared
twice, as the exact JSON (where the candidate emits pg_query JSON) and as the facts a catalog and a
where-used index read: statement kinds, every relation (schema.name), every column definition with
its type name, every column reference.

### 3.2 Results

Two runs each at load 0.1–4.3; a range is the two runs. Time per
statement is the minimum of three passes after a warm-up. "Whole files" parses each of the 1,006
files in one call. RSS is the harness's peak, which holds every tree (about 100 MB of it is the
harness: compare with native).

| Route | Accepts | Tree vs native 18 | p50 µs | p95 µs | 18.5k stmts | whole files | first parse | peak RSS |
|---|---|---|---|---|---|---|---|---|
| native libpg_query 18.1.0, shared library, Go without cgo (purego) | 18,453 | (reference) | 2.7–3.1 | 10.8–11.9 | 91–101 ms | 92–97 ms | 0.3–6.5 ms | 163–165 MB |
| native libpg_query 17 (pg_query_go 6.2.5, cgo) | 18,451 | = native 17; rejects the two PG 18 statements | 2.0 | 9.2–9.6 | 76–77 ms | 83–106 ms | 0.1 ms | 156–158 MB |
| native 18.1.0 in a helper process (static C, zig-built), framed pipe | 18,453 | **identical JSON, 18,453/18,453** | 9.5–9.9 | 19.1–19.2 | 231–236 ms | 113–115 ms | 0.4 ms | 139–150 MB |
| **WebAssembly of 18.1.0, our build, on wazero** | 18,453 | **identical JSON, 18,453/18,453** | 23.0–23.2 | 44–45 | 504–512 ms | 194–197 ms | 783–785 ms (cold) | 311–372 MB |
| WebAssembly of 17, go-pgquery's prebuilt | 18,451 | = native 17 but two location fields its older C omits | 13.9–16.8 | 35–43 | 354–422 ms | 195–298 ms | 762–997 ms | 315 MB |
| multigres parser (pure Go port of gram.y, PG 17) | 18,451 | facts equal once normalised (no `pg_catalog.` on built-in types, `CreateTriggerStmt` for `CreateTrigStmt`) | 2.8–3.0 | 12.8–14.0 | 95–105 ms | 381–415 ms | 0.1 ms | 206–218 MB |
| pgplex/pgparser (pure Go port of gram.y, PG 17.7) | 18,449 | 2 false rejects; drops the `USING` expression of `ALTER … TYPE` (16 statements) | 2.5–2.8 | 9.9–10.7 | 81–88 ms | 57–61 ms | <0.1 ms | 130 MB |
| cockroachdb-parser (CockroachDB's dialect) | 15,818 | 2,634 false rejects (`ATTACH PARTITION`, `ON ONLY`, `NULLS NOT DISTINCT`, …) | 6.6 | 25 | 222 ms | 29 ms | 3 ms | 204 MB |
| tree-sitter SQL (gotreesitter, m-novikov grammar) | 15,036 error-free (81.5 %) | floor: see below | 28 | 103 | 1,328 ms | not run | 61 ms | 260 MB |

What the rejects are:
- **PostgreSQL 18 syntax is already in real files.** pagila's current schema has a `VIRTUAL`
  generated column, and sqlc's corpus `RETURNING WITH (OLD AS o, NEW AS n)`. Every 17-based route rejects
  both: go-pgquery's prebuilt WebAssembly, pgplex and multigres. A route that cannot follow
  libpg_query's tags within days trails the server like the ANTLR grammar ADR-002 rejected.
- pgplex rejects `COMMENT ON EXTENSION vector IS …` and a `CREATE TABLE` with `REFERENCES t (id)
  NOT NULL`; its tree lacks `ALTER COLUMN … TYPE … USING <expr>` (14 Mattermost migrations, 2 sqlc).
- Rejected by every route (correctly): 40 Smaq query files (`:name` parameters).

Tree-sitter as the floor. On the 1,985 `CREATE TABLE` statements native accepts, reading partial
trees too: the table name right in 1,974 (99.4 %), 16,896 of 16,975 columns (99.5 %), 27 spurious
columns. Error-free trees alone: 1,794 tables exact. It has no `RETURNING`, `ATTACH PARTITION`,
`ADD COLUMN IF NOT EXISTS`, `[bracket]` quoting. Its p95 is 103 µs and its worst statement 82 ms.

### 3.3 WebAssembly: what the prototype did, and what it costs

- **Built from source here**, from libpg_query's 18.1.0 tag, with wasi-sdk 34 and binaryen 125 (the
  toolchain go-pgquery pins), target `wasm32-wasip1-threads`, setjmp/longjmp through WebAssembly
  exception handling, and go-pgquery's four patches redone for 18 (PG's `sigsetjmp` → `setjmp`, no
  `syslog`, no `EHOSTDOWN`, a stub `netdb.h` with `NI_MAXHOST`, `-lwasi-emulated-getpid`). 15 s of
  compile. Module: 2,675,814 bytes; **347,280 bytes xz-compressed** (xz is already in jk's `go.mod`).
  The Go glue is go-pgquery's (MIT), pointed at our module.
- **Start-up**: wazero compiles the module on first use: 0.78 s and a 310 MB transient peak (a
  `GOMEMLIMIT` of 64 MiB brings the peak to 235 MB and the time to 2.5 s). With wazero's compilation
  cache in a directory, every later process loads it in 0.30 s with a 36–38 MB peak (cache: 15 MB).
  So jkd compiles it once per module hash into `<JK_HOME>/cache/`, in the background the first time
  a workspace has SQL.
- **Speed**: 7–8× native per statement; GitLab's 2.9 MB schema is 0.2 s whole. The profile is half
  `wazevo.(*callEngine).cloneStack`: wazero grows a fresh Go-side stack per call (165 KB allocated
  for one `CREATE TABLE`, 674 KB on average over the corpus). Garbage, not retained; a tunable.
- **Memory held**: the linear memory keeps its high-water mark. After parsing GitLab's file whole,
  the process sits at 311 MB against native's 97 MB. The glue jkd owns therefore splits a file with
  the module's own splitter and parses statement by statement, and closes an instance (with its own
  memory, where go-pgquery shares one) after a large input and after idling.
- **Platforms**: wazero compiles on amd64 and arm64, which covers jk's six targets; elsewhere it
  interprets (slower, unmeasured). It builds for linux/riscv64 too.

### 3.4 Added size

On a minimal Go program (stripped, `-s -w`), against a 1.51 MB baseline:

| Route | Added | cgo | Linking | Licence |
|---|---|---|---|---|
| wazero alone (+ module, 0.35 MB xz) | +2.4 MB (+0.35) | no | static | Apache-2.0 (wazero), BSD-3 + PostgreSQL (libpg_query) |
| go-pgquery as published (wazero, protobuf, pg_query_go types) | +9.0 MB | no | static | MIT |
| pg_query_go (native) | +5.8 MB | **yes** | dynamic | BSD-3 |
| purego + shared library | +0.18 MB, library 2.0 MB stripped (0.39 MB xz) | no | **dynamic on Linux** | Apache-2.0 |
| helper binary (shipped beside jkd) | 0; helper 1.4–2.8 MB per platform (0.32 MB xz) | helper only | static | — |
| pgplex | +1.4 MB, no dependencies | no | static | MIT + PostgreSQL |
| multigres parser | +7.0 MB (pulls testify, yaml, net/http) | no | static | Apache-2.0 |
| cockroachdb-parser | +26.5 MB | no | static | Apache-2.0 |
| tree-sitter SQL grammar | +4.1 MB on a minimal program; jk already links the runtime, the grammar blob is 0.58 MB | no | static | MIT |

### 3.5 Linked into jkd

Each variant adds one call the linker must keep (a blank reference lets it drop the code: a
first attempt measured +49 KB for wazero that way). Base: 52,805,792 bytes, statically linked.

| Added to jkd | Bytes | Linking |
|---|---|---|
| go-pgquery as published, with our 18.1.0 module (raw, 2.7 MB), protobuf and pg_query_go's types | +7,688,192 (+14.6 %) | static |
| wazero alone | +1,732,608 | static |
| **lean WebAssembly route** (wazero + the module xz-compressed + a JSON-only glue): wazero plus 347,280 bytes plus the glue | **about +2.1 MB (+4 %), estimated from the parts**; not built as one | static |
| pgplex | +1,343,488 | static |
| tree-sitter SQL grammar (the runtime is already linked) | +598,016 | static |
| pgx `pgconn` (live mode) | +1,183,744 | static |
| purego (shared-library route), library not counted | +110,695 | **dynamic** |

## 4. If native is ever needed: the isolation design

Not proposed for now (§1). Measured so the choice is ready.

**Shared library loaded at run time** (purego on Unix, `syscall.LoadDLL` on Windows). Prototype: a
four-function pointer-only C ABI (`jk_pg_abi`, `jk_pg_version_num`, `jk_pg_parse_json`, `jk_pg_free`)
compiled into `libjkpg.so` with libpg_query 18.1.0 (2.0 MB stripped; only those 4 symbols exported),
loaded by a `CGO_ENABLED=0` Go program in 1.4 ms; it cross-builds for linux/arm64, darwin/arm64 and
amd64, windows/amd64 and arm64. Against it: **purego makes the Linux binary dynamically linked**
(`ld-linux` interpreter), where `docs/design/release.md` says every binary is static Go; a crash or
a memory error in C takes jkd down with it; and a library ABI is per platform anyway.

**Helper process (recommended form).** A static C program (`helper.c`, 40 lines) over libpg_query:
it prints `jk-pg-helper <abi> <PG_VERSION_NUM>` and then answers frames (`u32` length + SQL → status
byte, `u32` length, JSON or message) on stdin/stdout. jkd runs it as a managed tool process the way
it runs workers (`internal/proc` leases): started on first need, one per N concurrent parses, idled
out, restarted on a crash (the statement that crashed it is answered by the WebAssembly route and
reported). Measured: same tree as native, p50 9.5–9.9 µs (the pipe costs about 7 µs a
statement), start-up 0.4 ms.
- **Built from one host**: `zig cc` (zig 0.16) cross-compiled libpg_query 18.1.0 and the helper for
  linux amd64/arm64 (musl, static, 1.8 MB), macOS arm64/amd64 (1.4 MB), Windows amd64/arm64 (2.7 MB,
  importing only `KERNEL32` and the UCRT `api-ms-win-crt-*` set, which passes Smaq's stock-Windows
  check). Only the linux/amd64 one was run; the others are built, not executed (no emulator here).
  CI would build each on its own runner and run the corpus there, as Smaq's lanes do.
- **Shipped** as an optional archive per platform beside `jk-dist`, listed in `SHA256SUMS`, signed
  with the release's ed25519 key, verified before first use like a toolchain download, and pinned
  by hash in jkd's build; installed on demand (`jk doctor` says whether it is present).
- **Fallback** when absent or failing: the WebAssembly route, then the tree-sitter floor; every
  answer names its parser (`parser: libpg_query 18.1 (wasm)`).

## 5. Other dialects

Statements split with a dialect-aware splitter (quotes, comments, `GO`, `/`, `DELIMITER`, routine
bodies). Corpus: Sakila and Chinook in each dialect, Mattermost v9.11's 246 MySQL migration files,
Smaq's SQLite, SQL Server and Oracle examples. "Valid" excludes Smaq's `:name` query files and its
normalised `schema.sql` (written for review, "never apply it"), which no engine accepts. DDL facts:
table and column names from `CREATE TABLE`, against the PostgreSQL edition of the same schema read
by native libpg_query (names folded). Load 3–13.

| Dialect | Candidate | Accepts | Valid input missed | Chinook DDL | p50 / p95 | Added size | Licence |
|---|---|---|---|---|---|---|---|
| MySQL (1,976) | Bytebase ANTLR `mysql` | 1,976 | 0 | 11/11 tables, 64/64 columns | 6.2 µs / 572 µs | +9.0 MB | BSD-3 |
| | TiDB parser | 1,946 | 30 stored routines (TiDB has none) | 11/11, 64/64 | 0.7 µs / 9.3 µs | +16.8 MB, 245 packages | Apache-2.0 |
| | Vitess `sqlparser` (strict DDL) | 1,953 | 9 `NVARCHAR` tables, 14 routines; lenient by default (logs and succeeds) | 2/11 | 0.6 µs / 5.4 µs | +10.9 MB | Apache-2.0 |
| | tree-sitter | 121 | most | 11/11, 64/64 (partial trees) | 41 µs / 1.3 ms | (in jkd) | MIT |
| SQLite (161) | `rqlite/sql` | 155 | 0 | 11/11, 64/64 | 2.3 µs / 245 µs | +0.3 MB | MIT |
| | `modernc.org/sqlite` (the engine, executing) | 141 | 0 (20 are unbound `:params` and Smaq's review schema) | 11/11, 64/64 from `pragma_table_info` | 24 µs / 1.2 ms | +4.7 MB | BSD-3 |
| SQL Server (181) | Bytebase ANTLR `tsql` | 153 | 0 (2 were my splitter's, a `BEGIN … END` batch) | 11/11, 64/64 | 58 µs / 2.9 ms | +12.2 MB | BSD-3 |
| Oracle (149) | Bytebase ANTLR `plsql` | 124 | 24 multi-row `INSERT … VALUES (..),(..)` (Oracle 23ai): the grammar lags | 11/11, 64/64 | 528 µs / 72 ms | +17.5 MB | BSD-3 |

All pure Go (no package with cgo files). The three ANTLR grammars together add 37.4 MB (4.8 MB xz):
too much for every jkd, right for an optional helper. Recommended:
- **SQLite**: `rqlite/sql` in jkd for the syntactic and static tiers; the exact tier executes the
  migrations in an in-memory `modernc.org/sqlite` (the real engine, no file, no network) and reads
  its catalog: static mode for SQLite *is* the engine. In the helper (4.7 MB) unless the owner wants
  it in jkd.
- **MySQL/MariaDB, SQL Server, Oracle**: the Bytebase grammars in the `jk-sql` helper (pure Go,
  cross-compiled with the release, same frames as §4 but a generic tree of facts in JSON). TiDB's
  parser is the faster MySQL choice if routines do not matter; it is larger.
- Their static interpreters are later steps (Smaq's `TsqlDdl`, `OracleDdl` are the spec); until
  then these dialects get the syntactic tier only, and live mode.

## 6. The catalog and the graph

### 6.1 The model (Go, in the SQL harness)

```go
type Catalog struct {
	Dialect  string    // "postgres", "sqlite", ...: a value, not a branch in the core
	Version  string    // the grammar or engine that built it: "libpg_query 18.1 (wasm)", "PostgreSQL 18.1"
	Source   Source    // static (files, in order) or live (a connection, read-only)
	Inputs   string    // sha256 over the inputs, for staleness
	Databases []Database
	Problems []Problem // what could not be followed, with file:line ("a DO block", "an extension's type?")
}
type Database struct{ Name string; Schemas []Schema }
type Schema struct {
	Name      string
	Tables    []Table   // tables, views, materialised and foreign tables (Kind)
	Enums     []Enum
	Sequences []Sequence
	Domains   []Domain
	Routines  []Routine // name and signature only
}
type Table struct {
	Name, Kind, Comment string
	Columns     []Column
	PrimaryKey  *Key
	Uniques     []Key
	ForeignKeys []ForeignKey // name, columns, target schema.table, target columns, on delete/update
	Indexes     []Index      // name, unique, method, columns or expressions, predicate
	Checks      []Check      // name and expression text
	View        string       // a view's definition, deparsed
	Partition   string       // "of <parent>" or "by range (...)"
	Span        Span         // where it is defined (file, line) in static mode
}
type Column struct {
	Name     string
	Type     Type   // neutral kind + the engine's spelling ("timestamp with time zone")
	Nullable bool
	Default  string // expression text
	Generated string // "identity always", "stored <expr>", "virtual <expr>"
	Comment  string
	Span     Span
}
```

`Type` follows Smaq's `NeutralType` (`int64`, `decimal(10,2)`, `array<int32>`, `enum<s.t>`, …) with the
engine spelling kept verbatim. Smaq's IR has no database level and keeps sequences, routines and
comments private; JumpKick needs all three for answers.

### 6.2 Graph mapping

The graph already has neutral `table` and `column` anchor kinds (`internal/graph/anchor.go`): keys
fold unquoted names to lower case, keep quoted ones, drop a `public`/`dbo` schema; a bare column a
query cannot place is linked `ambiguous` to every table that has it (`linker_test.go`:
`column:orders.status ambiguous`). The SQL harness adds:

| Node | Id | Edges |
|---|---|---|
| table, view | `table:<key>` (anchor) with a declaration span in the defining migration | `defines` from the file that creates it (declared), `alters`/`drops` from later migrations, `references` from a foreign key |
| column | `column:<table>.<column>` (anchor) | `defines` at its definition or `ADD COLUMN`, `renames` from a `RENAME COLUMN` |
| key, index, check | `sql:<table>#<name>` (a local symbol under the table) | `covers` → its columns |
| enum, sequence, domain, routine | `sql:<schema>.<name>` | `uses` from columns of that type, from `nextval('…')` defaults |

**Database and schema in the id.** A key carries the schema when it is not the default
(`table:billing.invoices`), as today. A database appears only when the workspace declares more than
one (`[sql.databases.<name>]`): `table:<db>/<schema>.<table>`, `/` being a character no folded SQL
name holds unquoted. Code rarely names a database, so a mention without one is linked to the one
candidate, or `ambiguous` to all, by the linker's existing rule.

**Tiers and grades.** A table read by tree-sitter is `inferred` and its file `Partial`; read by an
exact parser from a migration it is `declared`; confirmed by a live database it is `declared`
with `source: live`. Every answer says its source ("from 31 migrations, libpg_query 18.1 (wasm);
2 statements not followed: …").

**Stale after a rename** comes for free: `internal/anchors` already reports anchors a changed file
no longer names; a migration that renames `orders.status` leaves `column:orders.status` stale in
every Go, Java and TypeScript file that still names it, after the next passing build.

## 7. Static and live mode

### 7.1 Static: apply the migrations in order

The interpreter folds each statement's tree into the catalog, following Smaq's `DdlInterpreter`
statement list (create/alter/drop/rename of tables, columns, constraints, indexes, views, enums,
domains, sequences, schemas, `SET search_path`, `CREATE EXTENSION` noted) and naming unnamed
constraints as PostgreSQL does (`users_pkey`, `_fkey`). What it cannot follow it says, with the
file and line (`DO` blocks, rules, dynamic SQL, an extension's types), and keeps going.

### 7.2 Migration layouts recognised

Found through the graph's file walk, no configuration; `[sql]` in `jk.toml` overrides.

| Tool | Recognised by | Order | Notes |
|---|---|---|---|
| Flyway | `db/migration/V<ver>__<desc>.sql`, `R__` repeatables, `flyway.conf`/`flyway.toml` locations | version (dotted numeric), repeatables after by name | `U` undo files ignored |
| Liquibase | `db.changelog-master.{xml,yaml,yml,json,sql}` and its `include`/`includeAll` | changelog order | SQL-format changesets parsed; XML/YAML change types (`createTable`, `addColumn`, `renameColumn`, …) mapped directly; `sqlFile` followed |
| golang-migrate | `<n>_<name>.up.sql` / `.down.sql` in one directory | numeric version | `.down` files ignored for the catalog, read for impact |
| Prisma | `prisma/migrations/<ts>_<name>/migration.sql`, `schema.prisma` | timestamp directory | `schema.prisma` models give `@@map`/`@map` names to the code side |
| Alembic | `alembic.ini`, `versions/*.py` | the `down_revision` chain | Python: only `op.create_table`, `op.add_column`, `op.alter_column`, `op.drop_*`, `op.rename_table` read syntactically, `op.execute("…")` as SQL; anything else noted as not followed |
| Smaq, sqlc, plain | `db/migrations/<yyyyMMddTHHmm>_*.sql`; `sqlc.yaml` `schema:`; a lone `schema.sql`/`structure.sql` | as Smaq and sqlc order them | |

### 7.3 Live: read the true schema

- Pure-Go drivers, read-only introspection queries (Smaq's per-engine sets: `pg_catalog` with
  `pg_depend deptype='e'` excluded, `sqlite_schema` + pragmas first). Measured added size on a
  minimal program: `pgx` `pgconn` +4.9 MB (MIT; `stdlib` +7.7; +1.2 MB inside jkd, §3.5), `go-sql-driver/mysql` +3.3 MB
  (**MPL-2.0**), `go-mssqldb` +4.9 MB (BSD-3), `go-ora` +16.8 MB (MIT). Much of each is TLS that jkd
  already links (measured inside jkd for `pgconn` only).
- Session read-only (`SET default_transaction_read_only = on`, a read-only transaction, statement
  timeout, rolled back); only catalog queries, never user tables.
- **Never production by default**: a target is allowed when its host is loopback, a container jkd
  or the project started (compose, Testcontainers), or a Unix socket; anything else needs the
  owner's `[sql.live] allow = ["db.staging.example"]` in the machine config, not the repository.
- Credentials through jkd's store (`internal/creds`, a new `db/<name>` record kind), named in
  `jk.toml` only by name; a URL with a password in it is refused with the command that stores it.
  Nothing reaches a log, an event, an answer or an action key (as `creds` does today).
- The exact tier answers the same from files and from a live database, and says which it used; a
  difference between the two is itself an answer ("drift: `orders.note` exists live, no migration
  creates it").

## 8. Agent tools and their budgets

Neutral tools in `internal/mcp/tools` with SQL-specific rendering in the harness; budgets in tokens
as the graph's (3 bytes per token, `internal/graph/budget.go`), cut answers say what they left out.

| Tool | Input | Answer | Default / max budget |
|---|---|---|---|
| `schema` | `tables?`, `db?` | Smaq's digest format without its generated types: one line per column (`id int64 PK identity`), enums, views on one line, FKs inline; source and parser on the header line. Larger schemas: tables by relevance to the goal, then "+N tables: …" names only | 1,500 / 8,000 |
| `usages` (existing) on `table:`/`column:` | anchor | the code that names it in every language, graded (bound, declared, inferred, ambiguous), the migrations that define and alter it | the graph's |
| `migration_impact` | a migration file, or draft SQL | what it changes (columns added, renamed, dropped, retyped), the code each change reaches, Smaq's L101–L108 warnings (table rewrite, NOT NULL without default, non-concurrent index, rename) | 2,000 / 8,000 |
| `schema_diff` | two sources (files, live, a commit) | drift | 1,000 / 4,000 |

Smaq's own `pg-saas` digest is 2,973 bytes for 5 tables and 2 enums (about 1,000 tokens): its
stated "a few hundred tokens" holds only for small schemas; GitLab's 1,148 tables (and 324
partitions, which the digest folds into their parents) need the relevance cut.

## 9. Code-side extraction of table and column uses

Each harness reads its own language; the SQL harness parses what they hand it. A query-shaped
string literal (it starts with `SELECT`, `INSERT`, `UPDATE`, `DELETE`, `WITH`, `MERGE`) is parsed by
the workspace's dialect parser after placeholders (`?`, `$1`, `:name`, `@p1`, `#{x}`) are replaced;
its relations and columns become mentions (inferred; ambiguous when a bare column fits several
tables), at the literal's span. What a parser cannot read falls back to Smaq's and jk-java's token
rules (`Sql.uses`).

| Harness | Declared (by mapping) | Inferred (query strings) |
|---|---|---|
| Java/Kotlin (exact facts, compiled classes) | JPA `@Table`/`@Column`/`@JoinColumn`, default naming (snake case); jOOQ generated `TableImpl`/`TableField` as bound uses (jk-java's `JvmSql`, 231 lines, is the reference) | `@Query(nativeQuery)`, MyBatis annotations and mapper XML, `JdbcTemplate` and `createNativeQuery` strings |
| Go (`go/types`) | sqlc's generated query constants and models; GORM tags (`gorm:"column:x"`, `TableName()`), `db:"x"` tags with sqlx; ent schema | literals reaching `database/sql`, `pgx`, `sqlx`, `squirrel` calls |
| TypeScript/JavaScript | Prisma models (`@@map`, `@map`), TypeORM `@Entity`/`@Column`, Drizzle `pgTable("x", {…})`, Sequelize `define` | literals and tagged templates (`sql\`…\``) reaching `pg`, `knex.raw`, Kysely `sql` |
| Python (later) | SQLAlchemy `__tablename__`/`Column`, Django `db_table` | literals reaching DB-API `execute` |

## 10. Implementation plan

Each step ends green (`scripts/ci/checks.sh`, the e2e suite) and with a number in `e2e/BENCH.md`.

**Built (branch `sqlstatic`, 2026-11-29).**
- Steps 1–3 for PostgreSQL, except step 1's tree-sitter floor: a token scanner reads `CREATE`/`ALTER`/`DROP TABLE` and `CREATE VIEW`, inferred. Its facts were not scored against native facts.
- Keys, indexes, enums, sequences, domains and routines are in the catalog, not in the graph (no `sql:` symbols). The other node kinds of §6.2 are anchors only. *Since branch `sql-static` (JK-T36K4): primary, unique and foreign keys (`sql . . . <table>#<name>.`), indexes (`sql . . . <name>.`, per schema) and enums with their values are symbols; a foreign key uses its target table and columns; checks, sequences, domains and routines are still catalog-only, and `covers` edges are not emitted.*
- *Since branch `sql-static`: the graph applies migrations in order (`graph.File.Order`, `graph.AnchorHistory`), so §6.2's "stale after a rename comes for free" now holds for a rename in a later migration; statements not followed are kept per file (`graph.File.Gaps`) and named in answers.*
- Step 3's layouts: Flyway, golang-migrate, Prisma and plain. Smaq's layout is covered by plain's natural order.
- Not checked: GitLab's rebuilt schema against a live `pg_catalog`.
- The measurements are in `e2e/BENCH.md` (branch `sqlstatic`).

1. **The SQL harness skeleton and the floor.** `packs/sql` (Go, built into jkd like the Go pack),
   splitter, tree-sitter extractor for `.sql` files: tables, columns, keys as anchors, `inferred`.
   Measure: the §3 corpus as a graph fixture (tables/columns found against native facts), graph
   build time on GitLab's schema. *Ticket JK-C1YJ5.*
2. **libpg_query in WebAssembly.** The pinned build script (wasi-sdk, binaryen, patches) in
   `packs/sql/pgwasm/`, the module committed xz-compressed with its SHA-256, our glue (statement by
   statement, an instance per concurrent caller, closed when idle, wazero's compilation cache under
   `JK_HOME`), the corpus test: identical trees to a native build in CI on Linux. Measure: jkd size,
   first parse cold and cached, RSS after GitLab's schema. *New dependency: wazero (Apache-2.0).*
3. **Static mode for PostgreSQL.** The interpreter over the tree, the layouts of §7.2 (Flyway,
   golang-migrate, Prisma, Smaq, plain first; Liquibase and Alembic next), problems with spans.
   Measure: Smaq's `StaticCorpusTest` cases and GitLab's schema rebuilt from `structure.sql` against
   a live PostgreSQL's `pg_catalog` (same tables, columns, types, keys). *JK-C1YJ5.*
4. **Agent tools.** `schema`, `migration_impact`, `usages` on anchors, with budgets and fixtures.
   Measure: digest bytes per table on pg-saas and GitLab; an agent-bench task. *JK-Z7WS9.*
5. **Code side.** Go literals and GORM/sqlc first (in jkd), then Java (port `JvmSql`), then
   TypeScript when its harness lands; the epic's fixture (PostgreSQL migrations, Java, Go and
   TypeScript code, a column rename reported stale). *JK-Z7WS9.*
6. **Live mode for PostgreSQL**, read-only, credentials in the store, the allow rule; then the
   drift answer. *New dependency: pgx's `pgconn` (MIT). JK-TJCTW.*
7. **SQLite**: `rqlite/sql` syntax, `modernc.org/sqlite` exact. *New dependencies (MIT, BSD-3).*
8. **The `jk-sql` helper** with the Bytebase grammars (MySQL, T-SQL, PL/SQL), as a managed process,
   shipped optional and signed; static interpreters for T-SQL and Oracle after it.

## 11. Questions for the owner

1. WebAssembly as PostgreSQL's only exact parser, the native helper kept on the shelf: agreed?
2. New dependencies, each for its step: wazero (Apache-2.0, +1.7 MB in jkd); later pgx `pgconn` (MIT),
   `rqlite/sql` (MIT), `modernc.org/sqlite` (BSD-3, +4.7 MB), and in the optional helper Bytebase's
   parsers with the ANTLR runtime (BSD-3, +37 MB) and maybe `go-sql-driver/mysql` (**MPL-2.0**:
   acceptable, or speak the protocol ourselves?).
3. The SQL harness in `packs/sql` (the rule "the core names no language") or beside the other
   syntactic extractors in `internal/graph/extract/`, which already name Java and TypeScript?
4. The committed WebAssembly module (2.7 MB, 0.35 MB xz) built by a script the release can re-run
   and compare, or built only in CI?
5. Live mode's allow rule (loopback, containers the project starts, an explicit machine-level allow
   list): strict enough, or never non-local at all?

## Appendix A. Reproducing

Scratch module layout (all under `/var/tmp/<you>` with a private `HOME`, `GOPATH`, `GOCACHE`):
- `race/`: `main.go` (split, run, compare), `cands.go` (each route). `race split pg.list
  stmts.jsonl` splits with native 17; `race run <route> stmts.jsonl out.jsonl <files…>` per route in
  its own process under `/usr/bin/time -f %M`; `race compare ref.jsonl cand.jsonl…`.
- native 18: `git clone --branch 18.1.0 https://github.com/pganalyze/libpg_query`, `make build`, then
  `gcc -O2 -fPIC -shared jkpg.c libpg_query.a -Wl,--exclude-libs,ALL`.
- WebAssembly 18: wasi-sdk 34, binaryen version_125 (SHA-256 `7c3bc165…`), the patches in §3.3,
  compile flags and exports of go-pgquery's `buildtools/wasm/Dockerfile`, `wasm-opt
  --translate-to-exnref -O3`; the 32-page shared memory module from `wasm-as`.
- helper: `zig cc -target <t> -O2` over libpg_query's sources and `helper.c`, six targets.
- dialects: `drace run <cand> <dialect> <list>`; scoring against the PostgreSQL editions' facts.

Data (downloaded, read as data only): GitLab `db/structure.sql` (master, 2026-11-29), Mattermost
`server/channels/db/migrations` (master; v9.11.0 for MySQL), pagila, jOOQ's sakila, chinook.
