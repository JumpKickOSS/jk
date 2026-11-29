# Code

One call answers a question about a symbol, from JumpKick's code graph. Facts come from a parser (always) and from the language's own type checker (when the code compiles); an answer says it is complete only when a type checker read every file that could hold a use and bound or declared every use it counts; else it says why not. Address: `Type.method` (`pkg.Type.method` when two packages declare it), `Type.field`, `Type`, `a.pkg`, a symbol id; `file:<path>` for the anchors a file names; or an anchor, for uses no compiler checks: `route:GET /x/{}`, `table:t`, `column:t.c`, `env:NAME`, `config:key`.

| | Shell | MCP |
|---|---|---|
| who calls or uses it (`transitive`: all that reach it) | `jk code usages X` | `usages(address=X)` |
| rename a method, a field with get/set, a type | | `rename(address=X, to=new)` |
| delete what nothing uses | | `delete(address=X)`* |
| move a static method or field to another type | `jk code move X T` | `move(address=X, to=T)`* |
| pull a member up to the class it extends | `jk code pull-up X` | `pull_up(address=X)`* |
| one symbol's source, not the file, and its `sha` | | `read`* |
| declarations by kind and name | `jk code find X` | `find`* |
| what a file declares | `jk code outline <file>` | |
| what an edit to X could break | `jk code impact X` | |

\* off the default tool list: `skill(tool=name)` shows how to run it. Each edit above compiles or undoes itself, refuses if a `base_sha` file changed, and ends `new_sha` (the next edit's `base_sha`). With no refactoring engine for the language, it edits nothing and lists the uses.

`rename` edits every use the compiler bound and lists the uses no compiler saw with ids (c1, c2, …). Apply those the task wants with `also=c1,c3` on the next call; leave the rest. It runs the edited members' tests and says when the task is done. A complete answer is final: do not grep or open files to check it. Files an answer names as not read, check by hand.
