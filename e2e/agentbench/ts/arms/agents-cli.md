## JumpKick (`jk`)

`jk` on PATH builds this project and answers questions about its code.

- `jk test` builds, type-checks and runs the tests a change affects, and prints one verdict: what ran now, what passed before on identical inputs, each problem at file:line. `jk build -S` compiles without tests.
- `jk code usages <Type.member | env:NAME | file:path>` lists every use at file:line; a "Complete:" line says the list is all there is.
- `jk code find <glob>` lists declarations; `jk code read <Type.member>` prints one symbol's source.
- `jk code rename <address> <new>` edits every use and compiles the result; "Nothing is left:" says no use of the old name remains.
- `jk code signature <address> <param>...` changes a function's parameters at its declaration and every call, then compiles.
- `jk skill` and `jk <verb> --help` describe the rest.
