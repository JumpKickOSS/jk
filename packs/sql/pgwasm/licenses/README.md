# Licences of the WebAssembly module

`../pg_query.wasm.xz` (built by `../build.sh`) holds compiled code from the components below. Each
directory is `<name>-<version>/` with the component's licence texts; the table names its licence.

| name | version | licence (SPDX) | source |
|---|---|---|---|
| libpg_query | 18.1.0 | BSD-3-Clause AND PostgreSQL AND BSD-2-Clause AND MIT | https://github.com/pganalyze/libpg_query/archive/refs/tags/18.1.0.tar.gz |
| wasi-libc | 34 | MIT | https://github.com/WebAssembly/wasi-sdk/releases/tag/wasi-sdk-34 |

Notes:

- `libpg_query-18.1.0/` is libpg_query's `LICENSE` (BSD-3-Clause) with, in `LICENSES/`, the
  PostgreSQL sources' `COPYRIGHT` (PostgreSQL licence), xxHash's header licence (BSD-2-Clause) and
  the vendored upb (BSD-3-Clause) and utf8_range (MIT) licences.
- `wasi-libc-34/` is the C library wasi-sdk 34 links (wasi-libc, offered as Apache-2.0 WITH
  LLVM-exception, Apache-2.0 or MIT; taken as MIT), with musl's `COPYRIGHT` (MIT) as
  `LICENSE-musl`.
