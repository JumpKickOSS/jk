## JumpKick (`jk`)

The `jk` MCP server builds this project and answers questions about its code.

- `build` builds, type-checks and runs the tests a change affects, and answers one verdict, each problem at file:line. "Passed before on identical inputs": not rerun, as its inputs match a passing run; the pass holds for the files as they are.
- usages lists every use of a symbol or anchor (`Type.member`, `env:NAME`, `file:path`) at file:line; "Complete:" says a type checker read every file that could hold one.
- find lists declarations matching a glob; read gives one symbol's source.
- rename edits every use and compiles; "Nothing is left:" says no use of the old name remains.
- signature changes a function's parameters at its declaration and every call, then compiles.
- Each tool's card gives its arguments.
