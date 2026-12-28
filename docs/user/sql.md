# SQL schemas in the graph

jkd reads a repository's `.sql` files with no configuration and no JVM. The tables and columns they
define become graph anchors, `table:<name>` and `column:<table>.<column>`. These are the same ids the
code side will use (see [graph.md](graph.md)). PostgreSQL is parsed by PostgreSQL's own parser
(libpg_query 18.1, compiled to WebAssembly and run inside jkd), so the trees match the server's.

```
$ jk code usages column:orders.status
column:orders.status: 0 definitions, 1 use (0 declared, 1 inferred).
No longer defined: renamed or dropped by db/migration/V2__rename_status.sql:1 (now column:orders.state); a use is a place to change.
before a later migration renamed or dropped it (history):
  db/migration/V1__init.sql  db/migration/V1__init.sql:8
used:
  src/main/java/shop/OrderRepo.java  src/main/java/shop/OrderRepo.java:31 (inferred)
dropped or renamed away:
  db/migration/V2__rename_status.sql  db/migration/V2__rename_status.sql:1
```

## What is read

- Every `*.sql` file in the workspace, statement by statement. Each table and column a statement
  creates is a definition, a column `ALTER` or index changes it (`alters`), a `DROP` or `RENAME`
  removes the old name (`drops`), and a foreign key's target is a use.
- Queries: every table and column that a `SELECT`, `INSERT`, `UPDATE`, `DELETE`, `MERGE` or `COPY`, a
  view, a trigger or a policy in a `.sql` file names is a use, on its line. Aliases, `WITH` queries and
  subqueries are followed. A bare name that two tables in sight could have is an `inferred` use of
  each one that a file defines with that column. So is every name of a query in another dialect, or in
  one with a tool's parameters (`:id`), which the parser rejects. A query inside a migration is listed
  as well, but a later rename does not call it a place to change, since it ran once; an `R__`
  repeatable runs again, so its queries are uses.
- Keys, indexes and enums are `sql` symbols, declared where a migration makes them, so
  `jk code find '*_pkey'` lists them. Each has a kind word: primary key, unique
  key, foreign key, index, unique index, enum, or enum value. Ids are
  `sql . . . orders#orders_pkey.` for a key (under its table),
  `sql . . . orders_status_idx.` for an index (index names are per schema), and
  `sql . . . order_status#` and `…order_status#paid.` for an enum and its values. A schema other
  than `public` comes first (`billing/invoices#invoices_pkey.`). A foreign key uses the table
  and columns it references, so `usages` of `table:customers` lists
  `orders.orders_customer_id_fkey`. A later migration that drops or renames one is a `drops`
  reference to it.
- Migrations apply in order. A name stands only until a later migration of its series renames
  or drops it (or drops or renames its table). After that, the earlier definition is history,
  not a current definition. A file that still names the old name is reported after the next
  passing build: `column:orders.status, now orders.state: src/…/OrderRepo.java:31`, pointing
  at the migration that renamed it. A series is one directory of migrations. Flyway's `V`
  files apply by version and its `R__` files after them, golang-migrate's `.up.sql` by number,
  Prisma's directories by timestamp, and files whose names start with a number in natural
  order. A file with no number (`schema.sql`, `drop.sql`) and an undo file are in no series. What
  such a file defines always stands, and what it drops ends nothing.
- Names fold as PostgreSQL folds them. `Orders` and `orders` are one table; `"Orders"` is another.
  The `public` schema is dropped from the id (`table:orders`), and other schemas are kept
  (`table:billing.invoices`).
- Migration layouts, found by their file names: Flyway (`V1__init.sql`, `V1_1__…`, `R__…`
  repeatables after the versions, `U…` undo files), golang-migrate (`0001_x.up.sql`; `.down.sql`
  files are undo files), Prisma (`migrations/<timestamp>_<name>/migration.sql`), and plain
  directories of `.sql` files in natural order (`2_x.sql` before `10_y.sql`), such as a lone
  `schema.sql` or a pg_dump `structure.sql`. An undo file defines and drops nothing; what it names,
  it only alters.

## What it says it could not read

- Queries written in code: in a string, by a query builder, by a mapped class. Nor those in a
  routine's body, and `SELECT *` names no column. Every answer about a table or column says so, and
  one with no use says "No use found", never that nothing uses it: search the text for the name before
  you drop a column.

- A statement PostgreSQL's parser rejects (a syntax error, MySQL or T-SQL syntax) is still read
  by a token scanner for its `CREATE TABLE` name and columns. Those anchors are marked
  **inferred**, and answers flag them as matched by name.
- A file that looks like another dialect (MySQL backticks and `ENGINE=`, outside comments and strings, T-SQL `GO` and
  `[dbo]`, SQLite `AUTOINCREMENT`, Oracle `VARCHAR2`) is read only by that scanner. jkd has no
  exact parser for those dialects yet.
- The graph keeps each statement it did not follow, with its file, line, first words and why.
  A file in another dialect is kept as one entry for the whole file. Each file names up to
  100 statements and counts the rest. Such a file is not read whole. `jk code status` counts it
  among the partial files, and an answer about a table or column names what was not followed in
  the files that name it and in every migration of their series. The answer counts those files
  against its coverage, so a partial schema is never shown as whole:

  ```
  Not read whole: 1 part in 1 file defining it or its series was not followed, so what they do
  to it is unknown: db/migration/V1_1__items.sql:8 DO $$ BEGIN RAISE NOTICE 'backfill'; END $$
  (a DO block (static mode runs no procedural code)).
  ```
- Static mode (the schema built by applying a layout's files in order, `packs/sql`
  `sqlpack.Build`) counts every statement as applied, ignored (a `GRANT`, an `INSERT`) or not
  followed. Each statement it does not follow is named with its file and line: a `DO` block, a
  `CREATE RULE`, a table no earlier migration creates, a view whose `SELECT *` it cannot expand,
  a syntax error.

## Cost

- **With no `.sql` file, nothing runs.** The parser is only a path rule until a statement reaches
  it. jkd's heap is the same as without the harness; the binary is 2.8 MB larger.
- The first statement loads the parser: 0.26–0.32 s and a 115 MB peak, once per machine. Later
  loads come from the compiled cache under `<JK_HOME>/cache/wasm` in about 30 ms. After 2 minutes
  without a statement, the parser and its memory are released.
- GitLab's 2.9 MB `structure.sql` (15,603 statements, 1,487 tables) parses in 1.3 s with a 152 MB
  peak.

## What is missing

- No agent tool answers with the schema yet. `schema`, `migration_impact` and drift are the next
  step. The static catalog exists in `packs/sql`, but nothing serves it.
- Code-side uses: Go, Java and TypeScript code that names a table does not link to these anchors
  yet, so the report after a rename has only SQL files and hand-written mentions to point at.
- A renamed or moved table's columns are anchors under the old name only. The migration that
  renames the table is read alone and does not know the columns, so `column:purchases.status`
  is not in the graph after `ALTER TABLE orders RENAME TO purchases`. The old columns are
  reported as `now purchases.status`.
- Keys, indexes and enums have no history yet. One that a later migration drops is listed with
  that `drops` reference, but it is still declared. A table dropped in another migration does
  not drop its keys. A foreign key whose target columns are not written (`REFERENCES orders`)
  names the target's primary key only when that key is in the same file. Check constraints,
  sequences, domains and routines are not symbols. Files the floor reads (other dialects) give
  no symbols.
- Liquibase, Alembic, sqlc's `schema:` and `jk.toml`'s `[sql]` overrides are not read.
- Exact parsers for SQLite, MySQL, SQL Server and Oracle, and live mode (reading a running
  database's catalog), are not built.
