# Dependencies

Declare dependencies in `jk.toml`, in the table of the member's language; the lock follows. Name a package as its language does (the harness adds how to this topic). Never guess a version: without one, jk writes the newest release.

`deps` edits and relocks in one call; the reply is what the manifest now declares, then the lock's verdict.

- add: `call(tool="deps", args={action: "add", packages: ["name"]})` (`deps` is off the default list), or `packages=["name@1.2.3"]`
- remove: `action=remove` with the name
- pin: `action=pin` with `name@version` rewrites that entry
- `scope`: the role, `main` by default (`test`, and the language's own words)
- `preview=true` shows the edit, writing nothing
- edits go to the member the `dir` you pass is in

Questions, read-only: `why(package=name)`* (every path to it and the rule that picked its version), `outdated()`* (what has a newer version), `graph()`* (each member's resolved dependencies; `transitive=true` for what each brings). `update()`* moves exact pins to the newest on their major (`major=true` past it): it previews, `apply=true` writes and relocks.

CLI: `jk add`, `jk remove`, `jk why`, `jk outdated`, `jk deps`, `jk update`, `jk lock`. `build()` needs no lock step after `deps`.
