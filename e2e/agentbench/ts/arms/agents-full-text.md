## JumpKick (`jk`)

The `jk` MCP server builds this project and answers questions about its code; `jk` on PATH answers the same in a shell.

- `build(goal=…)` builds, type-checks and runs the tests a change affects, and answers one verdict, each problem at file:line. "Passed before on identical inputs": not rerun, as its inputs match a passing run; the pass holds for the files as they are.
- `usages(address="Type.member")` (or `env:NAME`, `file:path`, or a bare name) lists every use at file:line; "Complete:" says a type checker read every file that could hold one.
- `rename(goal=…, address=…, to="new")` edits every use and compiles; "Nothing is left:" says no use of the old name remains.
- `call(tool="signature", args={address:"T.m,U.m", params:["<declaration> <- <argument>", "..."]})` adds, removes or reorders a function's parameters at its declarations, every implementation and every call, then compiles. A declaration is written as the language writes it; `"..."` keeps the rest.
- `skill(tool="find", args={name:"<glob>"})` lists declarations; `skill(topic=…)` describes the rest.
