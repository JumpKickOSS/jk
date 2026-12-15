## JumpKick (`jk`)

The `jk` MCP server builds this project and answers questions about its code.

- `build` builds, type-checks and runs the tests a change affects, and answers one verdict: what ran now, what passed before on identical inputs, each problem at file:line.
- usages lists every use of a symbol or anchor (`Type.member`, `env:NAME`, `file:path`) at file:line; a "Complete:" line says the list is all there is.
- find lists declarations matching a glob; read gives one symbol's source.
- rename edits every use and compiles the result; "Nothing is left:" says no use of the old name remains.
- signature changes a function's parameters at its declaration and every call, then compiles.
- Each tool's card gives its arguments.
