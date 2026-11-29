# Lockfile

`jk-lock.toml` is law. `jk build` and `jk test` do not re-resolve while the lock matches the manifests. Commit it. One lock per workspace, at its root.

`deps` rewrites `jk.toml` and relocks; the reply is what changed, then the lock's verdict. Do not call `deps(action=lock)` before `build()` after `deps`.

`jk lock` (`deps(action=lock)`) resolves and writes the lock, building nothing, and keeps what it already holds. `jk build --update-lock` resolves again at the newest versions the manifests allow. `jk update` moves exact pins to the newest on the same major, then relocks.

A resolve failure is the verdict: fix the name, the version or the repository. `jk why name` (MCP `why`*) shows the path to a package and the rule that picked its version. Do not delete the lock to get past a conflict.
