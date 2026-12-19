# Code

One call answers a question about a symbol, from JumpKick's code graph. Facts come from a parser (always) and from the language's own type checker (when the code compiles); an answer says it is complete only when a type checker read every file that could hold a use and bound or declared every use it counts; else it says why not. Address: `Type.method` (`pkg.Type.method` when two packages declare it), `Type.field`, `Type`, `a.pkg`, a symbol id; `file:<path>` for the anchors a file names; or an anchor, for uses no compiler checks: `route:GET /x/{}`, `table:t`, `column:t.c`, `env:NAME`, `config:key`.

| | Shell | MCP |
|---|---|---|
| who calls or uses it (`transitive`: all reaching it) | `jk code usages X` | `usages(address=X)` |
| rename a method, a field with get/set, a type; move a type to `pkg.T` or `file:P` (imports fixed) | `jk code rename X new` | `rename(address=X, to=new)` |
| change parameters, before editing the body: keep `x`, add `y: T <- arg`, then use `y` | `jk code signature X p…` | `signature(address=X, params=[…])` |
| delete what nothing uses | | `call(tool="delete", args={address: X})` |
| move a static member to another type | `jk code move X T` | `call(tool="move", args={address: X, to: T})` |
| pull a member up to the class it extends | `jk code pull-up X` | `call(tool="pull_up", args={address: X})` |
| one symbol's source and its `sha` | | `skill(tool="read", args={address: X})` |
| declarations by kind and name | `jk code find X` | `skill(tool="find", args={name: X})` |
| what a file declares | `jk code outline <file>` | |
| what an edit to X could break | `jk code impact X` | |

Each edit above compiles or undoes itself, refuses if a `base_sha` file changed, and ends `new_sha` (the next edit's `base_sha`). With no refactoring engine for the language, it edits nothing and lists the uses.

`rename` edits every use the compiler bound, and uses no compiler saw when its proof or tests need them ("Edited by name only"); it lists the rest (c1, …): add those the task wants with `also=c1,c3`. Call it first, no `usages` before it; it says when the task is done. A complete answer is final: no grep or read checks it. Unread files it names, check by hand.
