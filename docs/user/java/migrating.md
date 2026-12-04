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
jk migrate --dry-run   # what would change, the lock included; writes nothing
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

`--dry-run` prints the same plan and the same lock report (every row kept, moved, added or left
out, and every member refused) without writing: it runs the migration on a scratch copy of the
workspace under the jk home, prints what the copy's lock became as what the workspace's would
become, and removes the copy. It exits 1 where the migration would.

Run it twice and the second run says `nothing to migrate: already in this jk's format`.

It refuses a git work tree with uncommitted changes under the workspace (untracked files do not
count): the way back from a migration is `git checkout -- .`. `--allow-dirty` migrates anyway.
Outside git there is no way back but a copy of your own.

## One-way

The migrated workspace is this jk's. jk 0.60 and earlier refuse it (`java is the language level, a
plain integer (java = 25)`), and this jk refuses the old one. A team moves together, or keeps the
migration on a branch until everyone has JumpKick 0.70.

## Lint runs under `jk guard`, not `jk build`

A change in behaviour, for projects on JumpKick 0.70.x as much as for those coming from 0.60:
Checkstyle, PMD, SpotBugs and detekt (the `[java.lint]` table, whether `jk import` wrote it or you
did) run under `jk guard` and `jk test -g`. `jk build`, `jk test`, `jk install` and `jk publish` no
longer run them, and a finding no longer fails a build: it fails `jk guard`. A verb does what its
name says: build makes the artifact, test runs the tests, guard judges the code. Maven builds that
run these tools from their `<defaultGoal>` or `verify` do not run them at `package` either.

Nothing in your manifests needs to change, and `jk build` does not warn about it. Run `jk test -g`
before you share a commit (the gate the `AGENTS.md` section jk writes already names). To lint in
every build as before, write the one key:

```toml
[java.lint]
checkstyle = "config/checkstyle.xml"
run-on = "build"   # "guard" (the default when unset): jk guard and jk test -g only
```

The steps keep their cache keys either way: moving a table between the two settings re-runs
nothing that already ran.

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
| `[dokka]`, `[train]`, `[lint]` without the lint plugin | built without them, with a warning naming each | — |
| `[deny]` | checked by `jk deny`, not by `jk build`, `jk guard` or `jk publish` (as before); unlike the earlier jk, `jk add` does not refuse a dependency whose new lock breaks it | run `jk deny` after `jk add` and in CI |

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

The old lock's `[jdk]` is not carried either, and the migration says so with the command that
pins it here. Its `suggested-version` was the JDK that jk happened to lock with, not a choice:
this jk's lock names the Java level a member asks for, and any JDK of that line builds it
(`jk toolchain pin jdk temurin-25.0.4.1` makes one a preference). A `required-version` was a
choice: `jk toolchain pin jdk <vendor>-<version> --exact` makes it one again.

## What a member takes from the workspace root

As under the old jk, a member takes from the root what it does not write itself: `version`, `[java]
group` and `version` (the Java level), the `kotlin`, `groovy` and `scala` versions, the catalog
(`[workspace.java.dependencies]`), the BOMs and managed pins, and these workspace facts, by the old
jk's rules:

| Root table | What a member gets |
|---|---|
| `[profiles.<name>]` (with `[profiles.<name>.java]`) | every profile the root declares; one the member declares too is merged (`env` and `jvm-args` add, a name both set takes the root's value; the root's `javac` wins) |
| `[test.suites.<name>]` | every suite the root declares; a member may add `env`, `jvm-args`, `system-properties` or a `timeout` to one, not change which tests it claims |
| `[publish]` with `[java.publish]` | the root's whole table when the member writes none, except `skip` |
| `[java.image]` | the registry facts (registry, base, user, env, labels, tag, platforms), never the image's name, entry point or ports |
| `[env] scope` | the root's when the member names none (`require`, `optional` and `vars` stay the root's) |

The old jk's `[env] strict` is gone with the allow-list it kept (tests get the caller's
environment, and a result is keyed on the variables it read): this jk refuses the key, and `jk
migrate` drops it from every manifest with a note.

## Your jk home

The installer replaces the `jk` binary in `~/.jk/bin`; the rest of `~/.jk` stays.

| In `~/.jk` | What this jk does with it |
|---|---|
| `store/` (jars by digest, Maven metadata, the library registry) | read as it is: the Java harness uses the same layout, so nothing already downloaded is downloaded again |
| `config.toml` (`nerd-font`, `[config]`) | read; keys this jk does not know are ignored (`jk doctor` lists them) |
| `state/trusted-plugins.toml`, `state/trusted-sources.toml` | read: the trust lists keep their format |
| JDKs installed by `jk jdk install` (`~/.jdks`) | found by discovery |
| `cache/actions/` (the old action records) | renamed once to `cache/actions.jk-0.60`, so that this jk's cache prune never takes them for its own junk; nothing reads them |
| `lib/jk-engine`, `cache/sha256` | unread; `jk storage` lists them (with `cache/actions.jk-0.60`) and their sizes, and `jk storage --remove-old` removes them |
| `state/engine`, `changes/`, `test-store/` | left as they are, unread |
| `creds/` (registry logins) | read in place: the same files and format; a login whose secret the old jk kept in the OS keychain is not read by jkd itself |

Nothing is deleted on its own. The old engine, if it was running, keeps running until it idles
out; `jk daemon stop` stops this jk's daemon, not that one. `jk storage` says when it still runs
from the home (Linux and macOS: a process whose command line names `<home>/lib/jk-engine`), and
`jk storage --remove-old` stops it (it is asked to end, then killed after ten seconds) before it
removes the leftovers. At a terminal, `jk storage` asks whether to do that now.

## What is missing

- On Windows, `jk storage` does not find an old engine still running.
- The first build after a migration rewrites the JumpKick section of `AGENTS.md` and `CLAUDE.md`
  for this jk (as every build does when the section is out of date).
