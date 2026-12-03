# jk.toml

One file per project, `jk.toml`. **The top level holds what every language has; everything
language-specific lives under its pack's own table, named for the pack**: `[java]` (the JVM pack,
also for Kotlin, Groovy and Scala members), later `[dotnet]`, `[go]`, `[node]`. There is no
`jk.java.toml`. The same rule holds below the top level: a table with a neutral half and a language
half is split into a core table and `[<pack>.<table>]`, and a core table that takes a pack's
settings takes them under the pack's name (`[workspace.java]`, `[profiles.ci.java]`).

```toml
name = "app"
version = "0.1.0"

[java]
version = 25
group = "com.example"

[java.dependencies]
commons-lang3 = "3.21.0"

[java.test-dependencies]
junit-jupiter = "6.1.3"
```

## No jk.toml

`jk.toml` is optional. A directory with no `jk.toml` that holds a file a pack recognises as truth or
marker (`go.mod`) is a project of that pack. One that holds a native workspace file (a descriptor's
`nativeFiles` entry of role `workspace`: `go.work`; later a `package.json` with `workspaces`, a
`Cargo.toml` with `[workspace]`) is a workspace: jkd asks that pack's `workspace/members` for the
directories the file names (go.work's `use` directives inside its directory) and loads each as a
member, exactly as `[workspace] members` would list them. The core parses no native file itself. A
module the file does not name stands alone, as a project below a `jk.toml` workspace that does not
list it. A `jk.toml` in the same directory that is a project or workspace of its own (a pack's table,
`pack = "…"`, `[workspace]`) wins over the native file; one that holds only cross-language settings
(`[env]`, `[test]`, …) leaves the members to the native file and is the workspace's manifest. A
`jk.toml` workspace may
list members that have only native files (a Java project beside a Go module with no manifest).

Nothing is written into such a repository: its output tree (`target/` beside a `jk.toml`) is
`<jk home>/out/<directory name>-<hash of its path>` instead, results file included
(`workspace.OutputDir`). Only `jk agents` writes into it, and only the files it reports.

## The core

What `internal/workspace` reads (`doc.go` has the field-level detail):

| Key | What |
|---|---|
| `name`, `version`, `description` | identity; a member without `version` takes the root's |
| `pack = "<id>"` | the member's primary pack, when several could claim it |
| `[workspace]` | `members` (paths and globs) and `exclude`; `[workspace.<pack>]` is the pack's (the Java pack's version catalog is `[workspace.java.dependencies]`) |
| `[workspaces]` | a group root: `members`, `exclude = [{ path, reason }]`, `[profiles.<name>.workspaces] include` |
| `[uses]` | `<member> = "<output kind>"`: a typed artifact edge between members |
| `[env]` | `require`, `optional`, `vars`, `inherit`, `scope` |
| `[config]` | CLI preferences of the project |
| `[profiles.<name>]` | `inherits`, `env`; `[profiles.<name>.<pack>]` is the pack's |
| `[test]` | the neutral half of testing (below) |
| `[publish]` | the neutral half of publishing (below) |
| `[format]` | the neutral half of formatting (below) |
| `[guards]`, `[release]`, `[graph]`, `[run]`, `[dev]`, `[audit]` | lanes: core-owned tables kept whole for the subsystem that runs them |

`[workspace] modules` is refused with a message to write `members`. Any other top-level name is an
error naming the nearest valid spelling; when it is a key of an installed pack's table (each
descriptor may list them, for suggestions only) the message names that place: `[dependencies]:
not a jk.toml table; a language's settings live under its pack's table: did you mean
[java.dependencies]?`.

## A pack's table

A pack owns exactly one top-level table, named for its id, and the subtrees of that name under the
core tables that take them (`[workspace.<pack>]`, `[profiles.<name>.<pack>]`). The core hands them
to the pack in `member/read` (`tables`, keyed by dotted name: `java`, `workspace.java`,
`profiles.ci.java`, with the neutral `test` and `publish` beside them, and the root's same tables
as `rootTables` for inheritance). What a pack's table holds is the pack's to judge: an unknown key
inside `[java]` is the Java pack's error, not the core's.

The descriptor says only two things about it (`protocol.ManifestUse`):

- `toolchain`: the toolchain kind `[<pack>] version` requests (`jdk` for `[java]`, `go` for
  `[go]`). The core reads that one key as the member's toolchain request; a member that writes
  none inherits the workspace root's; `version = { workspace = true }` says the same explicitly.
  The short scalar `java = 25` is refused: ``java = 25`: the java pack's settings are its table;
  write [java] with version = 25``.
- `keys`: the keys of the pack's table, for did-you-mean only. They claim nothing.

A member is a pack's when its `jk.toml` writes the pack's table (or one of its subtrees), when it
holds a native file of role truth or marker (`go.mod`), or when it says `pack = "<id>"`; failing
those, a member with a `jk.toml` takes the workspace root's pack. The core holds no list of a
pack's top-level names, and names no language: `java` reaches it only as a pack id from a
descriptor.

A root's tables are inherited by its members as the flat ones were (or, for a workspace jk's
engine reads as its own, by jk's own inheritance). From `rootTables` the Java pack writes the
root's `[java]` `group`, `version` and `kotlin`/`groovy`/`scala` versions in front of a member that
sets none, and folds the root's catalog, BOMs and managed pins into its solve; from the root's
`jk.toml` it merges, by the Java jk's rules (`WorkspaceLoader`, `packs/java/.../RootInheritance`),
the root's profiles (`[profiles.<n>]` with `[profiles.<n>.java]`; same-named ones merge), its
`[test.suites.<n>]` (a member adds settings, never claims), its `[publish]` with `[java.publish]`
(for a member that writes none; `skip` excepted), its `[java.image]` registry facts and its `[env]
scope` (for a member that names none). The Java jk's `[env] strict` has no place here (tests get
the caller's environment); the rewriter drops it with a note.

## The Java table

Every top-level name of the Java implementation's flat format that is not core moves under `[java]`
with its shape: a key stays a key (`group = "g"` → `[java] group = "g"`), a table becomes a sub-table
(`[javac]` → `[java.javac]`, `[javac.plugins.ErrorProne]` → `[java.javac.plugins.ErrorProne]`).

| Flat format | jkd's format |
|---|---|
| `java = 25` | `[java] version = 25` |
| `java = { workspace = true }` | `[java] version = { workspace = true }` |
| `group`, `jdk`, `layout`, `sources`, `javadoc`, `kotlin`, `groovy`, `scala`, `multi-release`, `node` | the same key under `[java]` |
| every `*-dependencies` table, `[managed-dependencies]`, `[repositories]` | `[java.<name>]` |
| `[javac]`, `[application]`, `[install]`, `[native]`, `[build]`, `[build-info]`, `[resources]`, `[jar]`, `[jvm]`, `[jlink]`, `[image]`, `[train]`, `[nullness]`, `[manifest]`, `[war]`, `[plugins]`, `[variants]`, `[features]`, `[resolve]`, `[deny]`, `[cache]`, `[m2]`, `[forge]`, `[dokka]`, `[kotlin-plugins]` | `[java.<name>]` |
| each JVM build plugin's table: `[intellij]`, `[protobuf]`, `[spring-boot]`, `[quarkus]`, … | `[java.<plugin-id>]` |
| `[workspace] modules` | `[workspace] members` |
| `[workspace.dependencies]` | `[workspace.java.dependencies]` |
| `[profiles.<name>] javac = […]` | `[profiles.<name>] java.javac = […]` (that is, `[profiles.<name>.java] javac`) |
| `[test]`, `[publish]`, `[format]` | split, below |
| `[env] strict` | dropped, with a note: tests get the caller's environment, so there is no allow-list to keep them to |

## The splits

**`[test]`** keeps what any language's tests have: suites and their selection, tiers, timing and
reruns, the test processes' environment.

| Core `[test]` | `[java.test]` |
|---|---|
| `suites`, `guard-suites`, `fast-method-budget`, `cache`, `idle-timeout`, `network`, `quarantine`, `failures`, `env`, `workers`, `serial-tags`, `tools`, `locale`, `timezone`, `coverage` | `jvm-args`, `system-properties`, `classes-per-jvm`, `rerun-apart`, `assertions` (`-ea`), `exclude-dependencies` (group:artifact), `fixtures`, `extra-src`, `include-src`, `exclude-src`, `exclude-classes`, `include-classes`, `nested-classes`, `on-jar`, `jdk` (the tests' Java line, or a required range: `{ version = "17", through = "21", required = true }`), `failure-snapshot` |
| `[test.suites.<name>]`: `tags`, `exclude-tags`, `env`, `timeout`, `explicit` | `[java.test.suites.<name>]`: `classes`, `exclude-classes`, `jvm-args`, `system-properties` |

Why: a suite is a tag-routed tier in any language, and jk's tier partition (the G23 check) is over
tags alone, so it stays whole in the core; JVM flags, `-D` properties, class-name patterns,
Maven coordinates and source roots are the JVM pack's.

**`[publish]`** keeps signing and attestation; the POM and Maven Central are the JVM pack's.

| Core `[publish]` | `[java.publish]` |
|---|---|
| `sign`, `key-file`, `sbom`, `provenance`, `skip` | `name`, `url`, `licenses`, `developers`, `scm` (POM metadata), `repository` (a `[java.repositories]` entry or `central`), `hold` (the Central Portal) |

**`[format]`** keeps whether and where formatting is enforced; the style of each JVM language is the
JVM pack's.

| Core `[format]` | `[java.format]` |
|---|---|
| `style` (the cross-language preset), `enforce`, `ratchet-from`, `exclude` | `java`, `kotlin` (each language's style), `optimize-imports`, `import-order`, `remove-unused-imports` |

The core checks the keys of each split table: a key outside its half is an error that names the
pack halves it can go in (``[test] holds what every language has (…); `jvm-args` is a language's
setting: write it under [java.test]``). Other lanes are opaque to the core.

## Judgement calls

Each is a place the rule needed a decision; the owner may move any of them.

- `[format]` is split like `[test]` and `[publish]` (the owner's default listed it as core): its
  style keys name Java and Kotlin.
- `[graph]` (code-graph aliases, anchor tail), `[run]` (the running application's log file),
  `[dev]` (`jk dev` sidecars and readiness) and `[audit]` (advisories to ignore) are core lanes: their
  keys are language-neutral. jk's Java descriptor listed them as its own. `[dev]` keeps the Java-only
  jk's shape whole (`ready`, `ready-pattern`, `ready-timeout`, `[dev.sidecars.<name>]` with
  `command`, `cwd`, `env`, the three probe keys, `front-door`, `run-before`, `restart`), so `jk
  migrate` leaves it as written; `jk dev` reads it (`internal/devloop`, `docs/user/dev.md`) and
  refuses any other key by name. No other verb reads it, and it is never part of a key.
- `[image]` is Java's whole (base JRE image, main class, JVM AOT cache, `JAVA_OPTS`), though its
  registry, tag, ports and platforms are neutral: a candidate to split when a second pack builds
  images. The same holds for `[deny]` (license and source policy over Maven coordinates).
- `[publish] url`, `licenses`, `developers`, `scm` are project metadata any registry could use; they
  sit in `[java.publish]` because today they are POM fields (the owner's call).
- `[test] coverage`, `locale`, `timezone`, `workers` and `serial-tags` are core: the Java pack
  implements them with JVM flags, but what they ask for is neutral.
- `[java] node = 24` (a Node build inside a JVM module) stays the JVM pack's key, as in jk; a
  future Node pack's own table would be top-level `[node]`.
- The Go pack's override of the go.mod toolchain is `[go] version` (it was `[go] toolchain`), the
  key the core reads as the request.
- A profile's pack settings are written in place as dotted keys (`java.javac = […]`) by the
  rewriter; `[profiles.<name>.java]` as a table is the same thing.

## The format before 0.70, and jk migrate

A manifest of jk 0.60 and earlier is recognised by its shape, never half-read
(`internal/workspace/legacy.go`): when a manifest fails to parse, writes no pack's table and holds a
top-level key of an installed pack's table (`group`, `[dependencies]`), a pack id written as a
scalar or as `{ workspace = true }` (`java = 25`), `[workspace] modules` or a pack key under
`[workspace]` or a profile, or a language's key in a split core table (`[test] jvm-args`), the one
error is that this jk.toml is in the format of jk 0.60 and earlier, naming what gave it away and
`jk migrate`. A file that already writes a pack's table keeps the parse error's own did-you-mean (a
slip, not a migration). A current manifest pays nothing: the shape is looked at only after a parse
failed. A `jk-lock.toml` whose top level says `generated-by = "jk …"` is that jk's lock
(`workspace.LegacyLockError`): every job stops on it before any work, naming `jk migrate`, except
`jk lock`, which converts it. `JK_LEGACY_LOCK=read`, in jkd's own environment (the daemon's, not
a job's), lets a job read it as before; it exists for jk's tree, whose copies jk's tests rewrite
while the tree itself stays buildable by the pinned Java jk. A user has no use for it: an old lock
beside migrated manifests is a half-done migration (the old jk refuses those manifests, so no tree
serves both jks), and `jk lock` or `jk migrate` finishes it.

`jk migrate` (`cmd/jk/migrate.go`) runs each installed pack's rewriter (`pack.json` `"migrate"`:
the Java pack's is `bin/jk-manifest-rewrite`, this section's tool, so the rules have one
implementation) over the workspace, then `jk lock`, which hands the old lock's text to each
resolving pack (`{"adopt": "<text>"}` in place of its section, lock mode; `protocol.ResolveParams`)
with the old file set aside while the packs read the workspace. The Java pack takes each member's
rows of it as the prior of its solve, so every version and digest stays, and reports what was kept,
moved, added and left out. Members a pack refuses are named and the others' pins written. Write by
default, `--dry-run` (the same report, the lock's included, from the migration of a scratch copy
under the jk home, removed after), `--allow-dirty` (a dirty git tree is refused):
`docs/user/java/migrating.md`.

## The rewriter

`packs/java/cmd/jk-manifest-rewrite` (library `packs/java/manifest`) rewrites flat manifests: it
carries the Java vocabulary, so it lives with the Java pack, never in the core. `jk migrate` runs
it; by hand:

```
go run ./packs/java/cmd/jk-manifest-rewrite [--check] [path ...]
```

A path is a `jk.toml` or a directory: the directory's `jk.toml` and every member its `[workspace]`
lists (`members` or `modules`; literal paths and globs). `--check` writes nothing, lists what would
change and exits 1 when anything would. Files are written atomically with their mode kept; a
workspace is rewritten in memory first, so a refused member leaves every file untouched.

It edits lines, not a re-encoded tree. Comments, blank lines, key order, quoting, alignment and
value formatting stay (a renamed key keeps its `=` column: `java     = 25` becomes `version  = 25`); a statement that moves takes the comment lines above it; a table whose keys
all move keeps its place and comment and only its header changes (`[test]` of JVM keys becomes
`[java.test]`); a split table's JVM keys go to a new `[java.<table>]` right after it; the root's JVM
keys open a `[java]` table before the first header. Every result is checked against the same
mapping applied to the parsed document (`manifest.Transform`), so a rewrite that would change the
file's meaning is refused, never written. Running it on a file already in the new format changes
nothing (the mapping is the identity there).

What it does not preserve:

- A table header's comment stays with the header: when a split table keeps some keys, a comment
  above `[publish]` that describes the POM keys stays above `[publish]`, not the new
  `[java.publish]`.
- An inline table whose keys go to different places (`test = { guard-suites = …, jvm-args = … }`) is
  split into one dotted key per entry; comments inside it are lost.
- Blank lines between keys that move to a new table are kept as written; the new table gets one
  blank line before its header.
- Arrays of tables (`[[plugins]]`) move whole; their contents are never split.
- A layout the line editor cannot express (a table both opened by a header and extended through
  dotted keys elsewhere, so the rewrite would define it twice) is refused with the path where the
  meaning would change: rewrite that file by hand.

Given a directory, it also moves the starter guard packs its `jk-guards.toml` extends
(`cc.jumpkick.guards:library`, `spring`, `monorepo`, `quarkus`, `helidon`, `android`) to the Java
pack's version (`manifest.PackVersion`, the jk release the pack ships in). The Java jk published
those packs with each of its releases and removed old ones; the Java pack ships its own at its
version (`packs/java/guards`), so a pin to a Java jk release (`0.50.2`) names a pack nobody serves.
Any other pack and the rest of the file are left as written; `jk lock` then pins the packs in jkd's
lock (`[[pack.java.guards]]`, `packs/java/DESIGN.md`).

The Java pack runs it too, on every `jk.toml` that jk's template and import code writes (`jk new`,
`jk import`). `e2e/selfhost_test.go` runs it over a copy of jk's own tree (every listed member) before building
it, so jk's real manifests go through the new format end to end.

## The Java pack's edge

The pack host reuses the Java engine's model (`JkBuildParser`, `TomlScan` and everything above
them), which reads the flat format; the Java tree's own `jk.toml` files stay flat so the installed
Java jk keeps building it. The host translates at its edge: `ManifestTranslation` (module
`server/pack-host`) turns jkd's format into flat text (the inverse mapping: `[java] version` →
`java`, `java.<key>` → `<key>` so `[java.test]` merges back into `[test]`, `[workspace.java]` →
`[workspace]`, `[profiles.<n>.java]` → `[profiles.<n>]`, and `members` → `modules` for a workspace
jk's engine reads as its own), and `Manifests` binds jk's `ManifestOverlay` around every request
with the flat text of each manifest of the workspace, so the engine never reads the new format. A
key written in both halves of a split table is an error there. Positions in a message from jk's
model refer to the translated text, not the file.
