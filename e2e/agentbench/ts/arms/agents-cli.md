## JumpKick (`jk`)

`jk` on PATH builds this project and answers questions about its code.

- `jk test` builds, type-checks and runs the tests a change affects, and prints one verdict, each problem at file:line. "Passed before on identical inputs": not rerun, as its inputs match a passing run; the pass holds for the files as they are.
- `jk code usages <Type.member | env:NAME | file:path>` lists every use at file:line; "Complete:" says a type checker read every file that could hold one.
- `jk code find <glob>` lists declarations; `jk code read <Type.member>` prints one symbol's source.
- `jk code rename <address> <new>` edits every use and compiles; "Nothing is left:" says no use of the old name remains.
- `jk code signature <address> <param>...` changes a function's parameters at its declaration and every call, then compiles.
- `jk skill` and `jk <verb> --help` describe the rest.
