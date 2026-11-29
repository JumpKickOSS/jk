# Dependencies

Declare dependencies in the member's `jk.toml`; the lock follows. The Java harness resolves with
the old jk's own resolver and lock code, run in its host; every remote request goes through jkd
(`fetch/get`), which adds the login it holds, so the harness never sees a secret.

```toml
[java.dependencies]
commons-lang3 = "3.21.0"

[java.test-dependencies]
junit-jupiter = "6.1.3"
```

A package is `group:artifact` (`org.slf4j:slf4j-api`), or the artifact alone when that is unique;
`maven:group:artifact` is the same. A version in `[java.dependencies]` is an exact pin; a
platform's BOM can manage it. Scopes: `main`, `test` (`[java.test-dependencies]`), `runtime`,
`provided`, `processor`. A workspace's shared versions live in `[workspace.java.dependencies]`.

## Editing

| Shell | MCP | What |
|---|---|---|
| `jk add <pkg>[@version]` (`--scope`, `--test`, `-m`, `--dry-run`) | `deps(action=add, packages=["pkg"])` | Declare, then relock. With no version, jk writes the newest release |
| `jk remove <pkg>` (`-m`, `--dry-run`) | `deps(action=remove, …)` | Remove, then relock |
| | `deps(action=pin, packages=["pkg@1.2.3"])` | Rewrite that entry's version |
| `jk update [pkg…]` (`--major`, `--dry-run`) | `update()`\*, `apply=true` writes | Move exact pins to the newest on the same major (`--major` past it), then relock |

Edits keep the file's comments and land in the right `[java.*-dependencies]` table. `deps` replies
with what the manifest now declares, then the lock's verdict; no separate lock step is needed
before `build()`.

## The lock

`jk-lock.toml`, one per workspace at its root. Commit it. `jk build` and `jk test` do not resolve
again while the lock matches the manifests.

- `jk lock` (`deps(action=lock)`): resolve and write the lock, building nothing; keep what it
  already holds.
- `jk build --update-lock`: resolve again at the newest versions the manifests allow.
- `jk sync` (`-s` also fetches sources): freshen the lock and put every jar on this machine, for an
  IDE.

A resolve failure is the verdict: fix the name, the version or the repository. Do not delete the
lock to get past a conflict.

## Questions

| Shell | MCP | What |
|---|---|---|
| `jk deps` | `graph()`\* (`transitive=true`) | The resolved tree per member |
| `jk why <pkg>` | `why(package=…)`\* | Every path to a package and the rule that picked its version |
| `jk outdated` | `outdated()`\* | Dependencies with newer versions |
| `jk audit` (`--severity`, `--vex <file>`) | | Locked rows against OSV advisories; `[audit] ignore` with expiry. Refused offline |
| `jk deny` | | Locked rows against `[java.deny]` (licence and source policy) |

\* off the default MCP list; `skill(tool=…)` is its card and says how to run it.

## Repositories and logins

The resolver uses jk's repository group: repositories declared in `[java.repositories]` and in
user configuration, `mirror-of`, and `settings.xml` mirrors. `--offline` reaches the resolve.

`jk repo login <id>` stores a login in jkd's credential store, owner-only, with the secret read on
stdin. `jk repo logout`, `jk repo list` (never prints a secret).

## What is missing

- `jk update` is not tested end to end: the offline fixtures have no newer version, so the
  manifest-pin and update-list paths are untested (`docs/plan.md`, "The Java pack's reach").
- No git or path dependencies.
- `jk repo login <id>` needs `--url` unless the id is a host. No `jk auth` (forge tokens), no
  `repo search` or `repo refresh`.
- An import's pins are not raised against a solve.
- Library and `dep:` addresses are not graph addresses yet.
