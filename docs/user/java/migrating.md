# Moving a project from the Java jk (0.60 and earlier)

The installers of JumpKick 0.70 replace the Java-only jk (0.60 and earlier) on your machine. Your
projects were written for that jk: its `jk.toml` kept Java's settings at the top level (`group`,
`java = 25`, `[dependencies]`, `[javac]`, the JVM half of `[test]`), and its `jk-lock.toml` was in
its own format (`version = 1`, `generated-by = "jk 0.53.0"`, `[[artifact]]` rows). This jk reads
neither. Every verb that would read such a project stops before doing anything and says so:

```
jk.toml:3:1: error: this jk.toml is in the format of jk 0.60 and earlier, which kept a language's
settings at the top level (`group`, `java = 25`, [dependencies]): run `jk migrate` to rewrite the
workspace for this jk (`jk migrate --dry-run` shows the plan first; the rewrite is one-way: jk 0.60
and earlier cannot build it afterwards)
```

A lock of the old format is refused the same way (`jk-lock.toml was written by jk 0.53.0 …`).

## The one command

Commit (or stash) your work first, then, anywhere in the workspace:

```
jk migrate --dry-run   # what would change; writes nothing
jk migrate             # does it
```

`jk migrate` works on the whole workspace the directory belongs to (from a group root, on each
workspace it lists). It:

1. rewrites every member's `jk.toml` into this jk's format: Java's settings move under `[java]`
   (`java = 25` becomes `[java] version = 25`, `[dependencies]` becomes `[java.dependencies]`, the
   JVM keys of `[test]`, `[publish]` and `[format]` go to `[java.test]`, `[java.publish]`,
   `[java.format]`, `[workspace] modules` becomes `members`; the whole mapping is
   [`docs/manifest.md`](../../manifest.md)). Comments, blank lines, key order and quoting stay; a
   file it cannot rewrite without changing its meaning is refused and nothing of the workspace is
   written. A front end kept beside the Java sources (`node = 24` with a `dir`) becomes a member of
   its own;
2. moves the starter guard packs `jk-guards.toml` extends (`cc.jumpkick.guards:library:0.53.0` and
   the others) to the version this release ships;
3. translates `jk-lock.toml` into this jk's lock, **keeping every version and digest the old lock
   pins**. What the old lock lacks and this one needs (a plugin's closure for this machine) is
   resolved and added, and the output lists every row that was kept, moved, added or left out, by
   member. Rows no member reaches any more are named and dropped. A version that moves is a warning
   that names it (see below for the cases seen);
4. prints every file it wrote.

Run it twice and the second run says `nothing to migrate: already in this jk's format`.

It refuses a git work tree with uncommitted changes under the workspace (untracked files do not
count): the way back from a migration is `git checkout -- .`. `--allow-dirty` migrates anyway.
Outside git there is no way back but a copy of your own.

## One-way

The migrated workspace is this jk's. jk 0.60 and earlier refuse it (`java is the language level, a
plain integer (java = 25)`), and this jk refuses the old one. A team moves together, or keeps the
migration on a branch until everyone has JumpKick 0.70.

## What is not built yet

`jk migrate` rewrites every member, but this release does not build all of them. A member it does
not build is named in the migration's output with the words a build would use, and the rest of the
workspace is still migrated: its lock holds the other members' pins, and `jk migrate` exits 1 with
"migrated with notes".

| What | This release | Meanwhile |
|---|---|---|
| Android members (`[android]`) | refused: "not built: Android is not built by this release of JumpKick" | build them with Gradle and the Android Gradle Plugin; leave them out of `[workspace] members` (or `exclude` them) to build the rest |
| `jk dev` and `[dev.sidecars]` | absent: `jk run` starts no sidecar | start the database yourself (`docker compose up`) |
| Third-party build plugins pinned by coordinate | built once trusted: `jk trust plugin <jar or group:artifact>` | — |
| `[native]`, `[image]` | built by `jk native` and `jk image` only, not by `jk build` | — |
| `[dokka]`, `[train]`, `[deny]`, `[lint]` without the lint plugin | built without them, with a warning naming each | — |

`docs/parity.md` has the whole list.

## What a migration keeps

The old lock's rows are the starting point of the new one: every version and digest it pins is
kept, the transitive ones included, even where a fresh lock would pick another (a version an old
jk resolved and every relock since kept, above what any POM now asks for). A Kotlin compiler
plugin's pin (`kotlin-serialization-compiler-plugin-embeddable`) is carried as it was; the new
lock also pins the compilers themselves (Kotlin's build tools, Groovy, Scala), which the old one
did not. What moves anyway is listed per member with its reason, as the migration says it:

```
domain/jk.toml: warning: ktor-petshop-domain: from the Java jk's lock: 11 rows kept as pinned; 1 moved:
org.jetbrains.kotlin:kotlin-stdlib:jar: 2.3.21 -> 2.4.21 (the manifest asks for this version)
```

The reason is the platform that manages the new version, else the packages that depend on it
there ("what org.example:lib 1.0 depends on; nothing kept the old version"), else the manifest
(here the Kotlin version the workspace declares, whose stdlib a Kotlin member is given).

Over the jk-examples scenarios (`e2e/BENCH.md`, branches `migrate` and `pins`), the translation
keeps every pinned version but one, which is a choice: a Kotlin member of a workspace that
declares `kotlin = "2.4.21"` at its root moves its `kotlin-stdlib` from 2.3.21 (what a dependency
asked for, under jk 0.53.0's workspace-wide solve) to 2.4.21, the stdlib of the Kotlin the member
compiles with; each member is solved against its own graph here.

Three moves earlier builds of this release made are gone (`istack-commons-runtime` 4.2.0,
`hibernate-models` 1.3.1, `jakarta.inject-api` 2.0.1.MR are kept): a relock took a dependency whose
version a platform BOM supplies (a Spring Boot or Micronaut starter) for a pin below every release,
and released everything only such dependencies reached. jk 0.54 to 0.60 do the same on their own
`jk lock`; 0.53.0 did not.

Where a coordinate had two rows in the old lock (one member on a version of its own), the row no
member reaches any more is left out and named; that is not a move.

The old lock's pins of the build plugins jk 0.60 shipped (`cc.jumpkick:jk-grails`, …) are not
carried: this release ships its own.

## Your jk home

The installer replaces the `jk` binary in `~/.jk/bin`; the rest of `~/.jk` stays.

| In `~/.jk` | What this jk does with it |
|---|---|
| `store/` (jars by digest, Maven metadata, the library registry) | read as it is: the Java harness uses the same layout, so nothing already downloaded is downloaded again |
| `config.toml` (`nerd-font`, `[config]`) | read; keys this jk does not know are ignored (`jk doctor` lists them) |
| `state/trusted-plugins.toml`, `state/trusted-sources.toml` | read: the trust lists keep their format |
| JDKs installed by `jk jdk install` (`~/.jdks`) | found by discovery |
| `cache/actions/` (the old action records) | renamed once to `cache/actions.jk-0.60`, so that this jk's cache prune never takes them for its own junk; nothing reads them |
| `lib/jk-engine`, `state/engine`, `cache/sha256`, `changes/`, `test-store/` | left as they are, unread |
| `creds/` (registry logins) | read in place: the same files and format; a login whose secret the old jk kept in the OS keychain is not read by jkd itself |

Nothing is deleted. The old engine, if it was running, keeps running until it idles out; `jk
daemon stop` stops this jk's daemon, not that one.

## What is missing

- The old engine's leftovers (`lib/jk-engine`, `cache/sha256`, `cache/actions.jk-0.60`, …) are not
  reported or offered for removal (`jk storage` does not know them).
- `jk migrate --dry-run` cannot show what the lock translation will add or move: that is known only
  once the lock is resolved.
- The old lock's JDK suggestion (`[jdk] suggested-version`) is not carried; `jk toolchain pin`
  pins one.
- The first build after a migration rewrites the JumpKick section of `AGENTS.md` and `CLAUDE.md`
  for this jk (as every build does when the section is out of date).
