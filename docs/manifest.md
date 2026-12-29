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
commons-lang3 = "3.22.0"

[java.test-dependencies]
junit-jupiter = "6.1.3"
```

## No jk.toml

`jk.toml` is optional. A directory with no `jk.toml` that holds a file a pack recognises as truth or
marker (`go.mod`) is a project of that pack. One that holds a native workspace file (a descriptor's
`nativeFiles` entry of role `workspace`: `go.work`, `pnpm-workspace.yaml`, a `package.json` that
holds `"workspaces"`; later a `Cargo.toml` with `[workspace]`) is a workspace: jkd asks that pack's
`workspace/members` for the directories the file names (go.work's `use` directives inside its
directory) and loads each as a member, exactly as `[workspace] members` would list them. The core
parses no native file itself; an entry's `contains` is text the file must hold to count, which jkd
checks before asking. A
module the file does not name stands alone, as a project below a `jk.toml` workspace that does not
list it. A `jk.toml` in the same directory that holds settings only, of any language (`[env]`, `[test]`, …)
or of the native file's own pack (`[node]` beside a `package.json` with `"workspaces"`, `[go]` beside a
`go.work`, `pack = "…"` naming it), leaves the members to that file and is the workspace's manifest: a
setting never changes who the members are. One with a `[workspace]` lists them itself, and one that
claims a pack with no workspace file there (`[java]` beside a `go.work`) is a project of its own; both
win over the native file. A `jk.toml` workspace may list members that have only native files (a Java project beside a Go module with no manifest).

A project another pack recognises below a member and that no member lists is not built, and jk does
not add it on its own: building it means running its installs. Where the member's code embeds a
directory that project's build writes (a Go program's `//go:embed` of a web project's `dist`;
`protocol.RoleEmbed` and `member/read`'s `builds` say so to the core), the build warns
(`core:embed-unbuilt`) when what is there is no build's (only a `.gitkeep`) or is older than the
project's sources, and prints the `[workspace]` lines that make it a member, which jk then builds
first. A directory whose files git does not ignore is committed on purpose and is never called old;
`[workspace] exclude` naming the project says it is built some other way, and silences both.

A native file of role `build` is another tool's build file that a delegate pack drives unmodified
(`pom.xml`, the maven pack's; `settings.gradle[.kts]` and `build.gradle[.kts]`, the gradle pack's:
`docs/design/native-builds.md`). With no `jk.toml` in its directory it makes a member of that pack,
as a marker does. Beside any `jk.toml` it makes nothing: the project chose jk's manifest, and the
file is what `jk import` read; a `jk.toml` that says `pack = "<id>"` of a build file's pack needs no
`name`. A native file of role `wrapper` is the project's own launcher of a build tool (`mvnw`,
`gradlew`, and their `.cmd` and `.bat`). It makes nothing a member. Where build files of several
packs share a directory, the one pack whose wrapper is there takes it and the others take no part;
with every tool's wrapper or none, loading fails naming the files and the `pack = "<id>"` that
chooses.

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
| `[workspaces]` | a group root: `members`, `exclude = [{ path, reason }]`, `[profiles.<name>.workspaces] include`. A verb run there (`build`, `test`, `format`, `install`, `guard`, `lock`, `clean`, `explain`, …) runs in each member as `jk -C <member> <verb>` does, one job each in the listed order (the core reads no language's dependencies between members), then totals them; `-m` picks members, `-p <root profile>` adds excluded ones back; `run`, `dev`, `watch`, `publish` and `release` are refused (`cmd/jk/group.go`, `workspace/group`) |
| `[uses]` | `<member> = "<output kind>"`: a typed artifact edge between members |
| `[env]` | `require`, `optional`, `vars`, `inherit`, `scope` |
| `[config]` | CLI preferences of the project |
| `[profiles.<name>]` | `inherits`, `env`; `[profiles.<name>.<pack>]` is the pack's |
| `[test]` | the neutral half of testing (below) |
| `[publish]` | the neutral half of publishing (below) |
| `[format]` | the neutral half of formatting (below) |
| `[image]` | container images, for every language (below) |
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
inside `[java]` is the Java pack's error, not the core's. The Java pack refuses a key `[java]`,
`[java.test]` or `[workspace.java]` does not take, scalar, array or table, at its line, naming the
table, the nearest key it takes and all of them (``[java] unknown key `gruop` (did you mean
`group`?) — expected one of: …``); a table under `[java]` that may be a declared third-party
plugin's is left to the plugin check.

The descriptor says only two things about it (`protocol.ManifestUse`):

- `toolchain`: the toolchain kind `[<pack>] version` requests (`jdk` for `[java]`, `go` for
  `[go]`). The core reads that one key as the member's toolchain request; a member that writes
  none inherits the workspace root's; `version = { workspace = true }` says the same explicitly.
  The short scalar `java = 25` is refused: ``java = 25`: the java pack's settings are its table;
  write [java] with version = 25``.
- `keys`: the keys of the pack's table, for did-you-mean only. They claim nothing.

A member is a pack's when its `jk.toml` writes the pack's table (or one of its subtrees), when it
holds a native file of role truth or marker (`go.mod`), or of role build with no `jk.toml` beside
it (`pom.xml`), or when it says `pack = "<id>"`; failing
those, a member with a `jk.toml` takes the workspace root's pack. The core holds no list of a
pack's top-level names, and names no language: `java` reaches it only as a pack id from a
descriptor.

A root's tables are inherited by its members. From `rootTables` the Java pack gives a
member that sets none the root's `[java]` `group`, `version` and `kotlin`/`groovy`/`scala` versions,
and folds the root's catalog, BOMs and managed pins into its solve; from the root's
`jk.toml` it merges, by `WorkspaceLoader`'s rules (`packs/java/.../RootInheritance`),
the root's profiles (`[profiles.<n>]` with `[profiles.<n>.java]`; same-named ones merge), its
`[test.suites.<n>]` (a member adds settings, never claims), its `[publish]` with `[java.publish]`
(for a member that writes none; `skip` excepted), its `[image]` with `[java.image]` and its `[env]
scope` (for a member that names none).

## The Java table

Everything a JVM member sets that is not core sits under `[java]`: a key of the table, or a
sub-table `[java.<name>]` (`[java.javac]`, `[java.javac.plugins.ErrorProne]`).

| In the Java table | What |
|---|---|
| `[java] version` | the Java level, the member's toolchain request (`version = { workspace = true }` inherits the root's) |
| `[java] group`, `jdk`, `layout`, `sources`, `javadoc`, `kotlin`, `groovy`, `scala`, `multi-release`, `node` | keys of `[java]` |
| every `[java.*-dependencies]` table, `[java.managed-dependencies]`, `[java.repositories]` | the dependency tables; an entry is a version, a table, `{ workspace = true }`, `{ path = "../lib" }` or `{ git = "<url>", tag = "v1" }` (below) |
| `[java.javac]`, `[java.kotlinc]`, `[java.application]`, `[java.install]`, `[java.native]`, `[java.build]`, `[java.build-info]`, `[java.resources]`, `[java.jar]`, `[java.jvm]`, `[java.jlink]`, `[java.image]`, `[java.nullness]`, `[java.manifest]`, `[java.war]`, `[java.plugins]`, `[java.variants]`, `[java.features]`, `[java.resolve]`, `[java.deny]`, `[java.cache]`, `[java.m2]`, `[java.forge]`, `[java.dokka]`, `[java.kotlin-plugins]`, `[java.includes]` | sub-tables (`includes`: below) |
| `[java.<plugin-id>]` | each JVM build plugin's table: `[java.intellij]`, `[java.protobuf]`, `[java.spring-boot]`, `[java.quarkus]`, … |
| `[workspace.java.dependencies]` | the workspace's version catalog |
| `[profiles.<name>.java]` | a profile's `javac`, `kotlinc` and `jvm-args` |
| `[java.test]`, `[java.publish]`, `[java.format]` | the pack's halves of the split tables, below |

### The GraalVM of a native executable

`[java.native] graal` says which GraalVM `jk native` links with; the member still compiles, tests and
runs on its own JDK. It is a table with the keys of `[java] jdk`'s:

```toml
[java.native]
graal = { vendor = "graalvm-ce", version = "25", required = true }
```

`version` is a major, an exact build or, when required, a floor within one major (`">=25.0.2"`).
Without `required` it is a suggestion and another GraalVM at hand serves. With no table jk takes one
it finds and else downloads GraalVM Community; Oracle's (`graalvm`) is downloaded only where the
table names it. A string, or an unknown key, is an error. More: `docs/user/java/packaging.md`.

### Dependencies built from source

A dependency may be another jk project's source instead of a published artifact:

```toml
[java.dependencies]
lib = { path = "../lib" }   # a jk project (or workspace) outside this workspace
json = { git = "https://example.com/json.git", tag = "v1.2.0", path = "core" }
```

The path is relative to the `jk.toml` that writes it and names a directory holding a `jk.toml`.
The pack never builds it itself: member/read names it in `includes`, and jkd includes it in the
workspace (`protocol.Include`, `workspace.Include`): the project's root becomes the member
`@lib` (an included workspace's members `@lib/<id>`), outside every default selection, its
outputs under this workspace's output tree (`target/@lib/`; nothing is written into its own),
read with its own root's tables and none of this workspace's. The member reading it again finds it
in `workspace` (`included = true`) and depends on it as on a sibling: its classes and jar come
from actions keyed on its sources like any member's, its non-optional dependencies join the
member's solve (by the rules of a sibling's: a version only it declares is a floor the member's
graph may raise; two exact pins that disagree are the solver's error), its `group:artifact` is
served by it wherever a published POM asks for it, and it is a member of its own in the
workspace's `jk-lock.toml` (`[pack.java.members."@lib"]`). A plan keeps of it only what the workspace's own
members consume: its tests never run. A path that names a member of the workspace is refused
(write `workspace = true`), as are a directory that is absent and one with no `jk.toml`, before
anything resolves, so a frozen build with the project gone fails naming the path. Projects built
from source that depend on each other (an included project on another, or on the member that
includes it, which its path then names as an edge) are a cycle: jkd refuses it after the reads,
naming its members (`. → @lib → .`).

A git dependency names a repository and one of `tag`, `branch` or `rev` (a commit), and
optionally `path`, the project's directory in the repository. The pack answers it as an include
with `git`, `ref` (`tag:v1.2.0`, `branch:main`, `rev:<commit>`) and `path` and no directory; jkd
fetches the repository with the system git into a bare mirror under its cache
(`<home>/cache/git/db/<hash of the URL>`), lays the commit's tree down once
(`<home>/cache/git/co/<hash>/<commit>`), and includes that directory as it would a path, under
the dependency's name. The tree is written from git's objects (`ls-tree`, `cat-file`), so it is
the tree as committed: no attribute of the repository applies (`export-ignore`, `export-subst`,
`eol`), and no hook, filter or worktree runs. Every fetch checks the objects it brings
(`fetch.fsckObjects`), and the tree is refused, before anything is written, when an entry's path
is absolute, climbs (`..`), holds a backslash, names `.git` in any spelling, is longer than 255
bytes an element or deeper than 128 folders, or equals another's under case folding, or when one
entry is a file or link that another is below. A name some supported file system would not hold
as written, or would hold as another, is refused too: a control character, `:` (a drive, or an
NTFS alternate data stream), `<>"|?*`, a trailing dot or space, a Windows device name (`CON`,
`aux.java`, `COM1`), a short name's form (`PROGRA~1`), a combining mark (a decomposed name, which
macOS takes for its composed twin) or a character macOS ignores. A tree of more than 1,000,000
entries or 16 GiB is refused as git lists it, before anything is written. Files are written new, under folders made while no link exists; the links last,
each followed to prove it stays inside (an absolute link, or one that leaves by its text or when
followed, is refused). On Windows a link is a file holding its target, as git writes it there
without the privilege to make links. The tree laid down is recorded (each file's blob id and
stamp) and checked on every use: one walk of the tree, every file's stamp (size, modification and
change time, identity) compared with the one recorded, and a file whose stamp moved hashed and
compared with its blob id; once a full check finds every stamp vouched for, jkd keeps it, and a
later use stats the folders and files only (an entry added, removed or renamed moves its folder's
stamp), checking in full again when any moved. A file edited, added or removed there fails the
build naming the commit, and a deleted tree is laid down again. Where a stamp cannot vouch for content (a file
system whose timestamps are coarser than a second, as FAT's and exFAT's, or that keeps no change
time apart from the modification time), no stamp is recorded and every file is hashed on every
use. A `rev` no branch or tag reaches is fetched by its
full id where the server allows it. git runs with the system and global configuration files off
(so no credential helper), no prompt and none of the caller's `GIT_*` variables; jk hands it no
credential, and what git's transports find by themselves still applies: ssh's `~/.ssh` and the
agent at `SSH_AUTH_SOCK`, and `~/.netrc` for HTTP. The URL is one with a scheme
(`https://`, `ssh://`, an absolute `file:///…`) or an scp-like `user@host:path`; a path is refused
(a relative one would be read against jkd's own directory: a project beside this one is a `path`
dependency, a local repository an absolute `file://` URL). A URL that carries a password, an HTTP
URL with any user (a token), and one with a query or fragment are refused before anything is
fetched, and never repeated in an error, the lock or an output. Mirrors are keyed on the URL in
canonical form (scheme and host in lower case, no trailing slash, a file URL's path cleaned). A `path` is cleaned with either separator and must stay inside the
repository (through its links too). The lock pins each repository the build used:

```toml
[[source]]
name = "json"
git = "https://example.com/json.git"
ref = "tag:v1.2.0"
path = "core"
commit = "4f1c…"   # the full commit id
tree = "9ab0…"     # git's id of that commit's tree: a repository that answers another fails
```

A build uses the pinned commit whatever the reference names now; with no pin (a new dependency,
or the reference changed in `jk.toml`) it resolves the reference and pins it. `jk update` (and
`jk update json`) resolves the reference again and moves the pin. `jk lock` writes the pins the
workspace's members use and no others. Offline, a pinned commit already fetched builds; one not
fetched, or no pin, fails saying to run once online. `verify-signed = true` is refused: jk checks
no signature (pin a `rev` you trust).

An included project's own `jk-lock.toml` (path, git or composite) is ignored, by design: its
dependencies resolve inside the consumer's solve, one graph with the consumer's (a conflict between
the two is the solver's error, never two versions on one classpath), and are pinned in the
consumer's lock under its own section (`"@lib"`), so the consumer's lock alone makes the build
reproducible.

A changed file of an included project on disk maps to its included member and that member's
dependants wherever jkd maps a change to members (`build/affected`: `jk selective`, the agents'
affected tests), named by `--files` or found by git in the project's own directory; a daemon that
has planned nothing yet reads the members (through the plan cache) to learn their includes. The
consumer's code graph holds its own files only: an included project's files are its own
workspace's graph, and its symbols are reached in the consumer's by name.

A composite build includes whole workspaces, so their members stand in for their published
coordinates:

```toml
[java.includes]
platform = "../platform"   # a jk workspace (or project), relative to this jk.toml

[java.dependencies]
lib = "com.example:lib:1.1.0"   # built from ../platform's member lib, not fetched
```

A member reads its own `[java.includes]` and its root's (a path relative to the manifest that
writes it). The pack asks for each directory as an include under its key's name; once included,
every dependency of the member whose `group:artifact` an included member publishes (its
`[java] group`, or its root's, and its `name`) becomes a workspace edge onto that member
(`@platform/lib`). A version written that differs from the member's (its `version`, or its
root's) is a warning naming both, and the source's wins; two included members of one coordinate
are an error. The substitution covers the whole resolved graph: the member's solve takes every
coordinate an included member publishes from the include, and when the solved graph reaches one
through a published artifact (`x`'s POM asks for `lib`), the member takes that included member as
a sibling (its classes on the classpath, its dependencies in the solve) and resolves again, frozen
builds alike (the lock's rows name the edge). So no lock row pins a published artifact an include
stands in for, whichever member names it and in whatever order. An include stands in for its
coordinates everywhere in the build, inside another include's members too: with `platform` and
`yplat` both included, `@platform/lib`'s `com.example.y:y` is `@yplat/y`'s source. Two includes
that need each other are a cycle, refused naming it (`@platform/lib → @yplat/y → @platform/lib`).
`[java.includes]` is the pack
host's: jk's own model never sees it.

### The platforms a lock covers

A dependency whose classifier a POM spells with a platform property (OpenJFX's
`${javafx.platform}`, os-maven-plugin's `${os.detected.classifier}`, as netty-tcnative's users
write it) has one artifact per operating system and architecture. `jk-lock.toml` holds a row for
each platform the lock covers, marked with the platforms that take it (`platforms =
["darwin-arm64"]`), so a lock made on Linux builds frozen on macOS and Windows with no `jk lock`
there: a build takes its own platform's rows and passes over the others. A lock covers every
platform jk releases for (`linux`, `darwin`, `windows` × `amd64`, `arm64`) unless
`[java.resolve] lock-platforms` narrows it:

```toml
[java.resolve]
lock-platforms = ["linux-amd64", "darwin-arm64"]
```

In a workspace the root's value is every member's unless the member writes its own. The lock records
the platforms it was made for, and as `[[pack.java.unpublished]]` each artifact a build on some of
them needs and no repository publishes (OpenJFX has none for `windows-arm64`). A build on such a
platform fails, naming the artifact, what depends on it, and the `exclude` that leaves it out; so
does one on a platform the lock was not made for, where anything in it is published per platform,
naming `lock-platforms`. The build that makes the lock is refused as the next one is, and leaves the
lock written. So is every other verb that plans actions, `jk audit` and `jk deny` among them, though
they build nothing. `jk tree`, `jk why`, `jk outdated`, `jk export` and `jk ide` answer, warning of what
this machine lacks; `jk lock`, `jk add` and `jk update` write the lock. An online `jk lock` asks again
for each artifact the lock lacks, and warns when the platform it runs on lacks one. A platform
added to the list is resolved like a new dependency, so `jk lock --offline` fails when it cannot ask
for that platform's artifacts. Another platform's row pins the SHA-256 its repository publishes beside the artifact
(`.sha256`) without downloading it, and downloads it to digest it when there is none. A project
with no such dependency asks for nothing more. Tools a plugin pins (`[[pack.java.tool]]` rows: protoc) are
pinned for every platform whatever the key says.

## The splits

**`[test]`** keeps what any language's tests have: suites and their selection, tiers, timing and
reruns, the test processes' environment.

| Core `[test]` | `[java.test]` |
|---|---|
| `suites`, `guard-suites`, `fast-method-budget`, `cache`, `idle-timeout`, `network`, `quarantine`, `failures`, `env`, `workers`, `serial-tags`, `tools`, `locale`, `timezone`, `coverage` | `jvm-args`, `system-properties`, `classes-per-jvm`, `rerun-apart`, `assertions` (`-ea`), `exclude-dependencies` (group:artifact), `fixtures`, `extra-src`, `include-src`, `exclude-src`, `exclude-classes`, `include-classes`, `nested-classes`, `on-jar`, `jdk` (the tests' Java line, or a required range: `{ version = "17", through = "21", required = true }`), `failure-snapshot` |
| `[test.suites.<name>]`: `tags` (`[]` for none: the built-in `integration` suite then claims no tag), `exclude-tags`, `env`, `timeout`, `explicit` | `[java.test.suites.<name>]`: `classes`, `exclude-classes`, `jvm-args`, `system-properties` |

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

**`[image]`** keeps what any program's container image has; what only a JVM has is the JVM pack's.

| Core `[image]` | `[java.image]` |
|---|---|
| `base`, `name`, `registry`, `tag`, `user`, `ports`, `env`, `labels`, `platforms`, `engine`, `referrers`, `files` (below) | `main` (the class to start), `aot-cache` and `training-env`, `docker-file`, `sigstore` |

A core key written under `[java.image]` is refused with the place to write it.

The core checks the keys of each split table: a key outside its half is an error that names the
pack halves it can go in (``[test] holds what every language has (…); `jvm-args` is a language's
setting: write it under [java.test]``). Other lanes are opaque to the core.

## Images

`jk image` makes a container image of every program, and of every front end that ships in no other
program (`docs/design/images.md` has the reasons and the default bases). `[image]` is optional: each
language has a base and a way to start.

```toml
[image]
registry  = "ghcr.io/acme"                  # where it is pushed; none: loaded into the local engine
platforms = ["linux/amd64", "linux/arm64"]

[image.env]
LOG_LEVEL = "info"

[image.files]
"web"            = "/srv/web"               # what the member web builds
"conf/app.conf"  = "/etc/app/app.conf"      # a file or directory of this member's own
```

| Key | What | Unwritten |
|---|---|---|
| `base` | the image it is built on. `{…}` stands for what the pack answers: `{java-major-version}`, `{node-major-version}` | the pack's |
| `name` | the image's name, below the registry | the program's name when the member has several, else the member's |
| `registry` | host and path: `ghcr.io/acme`, `docker.io/acme` | not pushed |
| `tag` | | the version for a release, its snapshot otherwise, `latest` with no version |
| `user` | who it runs as, a name or `uid[:gid]` | the pack's, never root |
| `ports` | the ports it listens on, for whoever runs it (a declaration, not a setting of the server) | the pack's |
| `env`, `labels` | tables of strings | |
| `platforms` | `os/architecture`; several make one image of many platforms | `["linux/amd64"]` |
| `engine` | the engine it is loaded into: `docker`, `podman`, `nerdctl`, or a program's path | the first on `PATH` |
| `files` | more files: a workspace member (its build output) or a path below this directory, and where each goes | |

A member takes the root's `registry`, `tag`, `platforms`, `engine`, `env` and `labels` (the last two
name by name, its own winning). The root's `base` and `user` reach the members of the root's own
language; where the root has none, every member when all are of one language, and otherwise they are an
error, since no base runs two. `name`, `ports` and `files` are never inherited.

The command line's `--registry`, `--tag`, `--main` and `--engine` win over the table; `--tarball`
writes a file in place of a push or a load. A Go member with several programs names those that get
an image in `[go.image] programs`.

## Judgement calls

Each is a place the rule needed a decision; the owner may move any of them.

- `[format]` is split like `[test]` and `[publish]` (the owner's default listed it as core): its
  style keys name Java and Kotlin.
- `[graph]` (code-graph aliases, which `jk code query` reads: `workspace.GraphAliases`; anchor tail), `[run]` (the running application's log file),
  `[dev]` (`jk dev` sidecars and readiness) and `[audit]` (advisories to ignore) are core lanes: their
  keys are language-neutral. jk's Java descriptor listed them as its own. `[dev]` keeps the Java-only
  jk's shape whole (`ready`, `ready-pattern`, `ready-timeout`, `[dev.sidecars.<name>]` with
  `command`, `cwd`, `env`, the three probe keys, `front-door`, `run-before`, `restart`); `jk dev`
  reads it (`internal/devloop`, `docs/user/dev.md`) and
  refuses any other key by name. No other verb reads it, and it is never part of a key.
- `[image]` was split when a second pack made images. `aot-cache` is the
  JVM pack's, and `sigstore` until the core signs images.
- `[deny]` (license and source policy over Maven coordinates) is Java's whole.
- `[publish] url`, `licenses`, `developers`, `scm` are project metadata any registry could use; they
  sit in `[java.publish]` because today they are POM fields (the owner's call).
- `[test] coverage`, `locale`, `timezone`, `workers` and `serial-tags` are core: the Java pack
  implements them with JVM flags, but what they ask for is neutral.
- `[java] node = 24` (a Node build inside a JVM module) stays the JVM pack's key, as in jk; a
  future Node pack's own table would be top-level `[node]`.
- The Go pack's override of the go.mod toolchain is `[go] version` (it was `[go] toolchain`), the
  key the core reads as the request.
- A profile's pack settings are `[profiles.<name>.java]`, as `jk import` writes them; dotted keys
  in `[profiles.<name>]` (`java.javac = […]`) are the same thing.

## What writes it

`jk new` and `jk import` write this format in one step. The Java pack's templates are written in
it (`[java]`, `[java.dependencies]`, `[workspace] members`; a front end of the template's says
`pack = "node"` and `[node] version`), and jk's importer renders it from what it read of the POM or
the Gradle build (`JkBuildRenderer` in `server/toolchain`): the identity at the top level, the JVM
settings under `[java]`, the split tables in their two halves. A module the import finds to be a
front end (a node build, a `package.json` and no JVM sources) is written for the node pack (`pack =
"node"`, `[node]`, no `[java]` table); a JVM root that builds a front end beside its sources (`[java.node] dir`) gets
that front end as a member of its own (its `jk.toml` with `pack = "node"`, and the root's
`[workspace] members = [".", "<dir>"]`). A template made as a member of a workspace drops what the
member inherits from the root (`version`, `[java] group` and `version`, the root's suites and
`[format]`). Nothing translates a manifest after it is written, and nothing reads an earlier
format.

## The lock's form

`jk-lock.toml` opens with `form = <N>`, the shape of what the jk that wrote it writes into
projects. Every root with a `jk.toml` holds a lock (a Go-only or node workspace's holds the form
alone), and so does any root where a pack locked something. A newer jk regenerates a lock of an
older form at its next job (one whose layout it reads is written back as it is, with the form line;
an older layout is not read, and the members are resolved anew); an older jk meeting a newer form updates itself first; on CI neither
writes, and no job there writes any other part of the lock by itself (it warns, naming `jk lock`). The record, the check and the errors: `docs/design/project-form.md`.

## The Java pack's reader

The pack's model reads a `jk.toml` as it is written: `JkBuildParser` and the `Manifest*` readers
beside it (`packs/java/jvm/shared/core`, `cc.jumpkick.config`). `JavaTable` is the one place that
knows where the pack's keys are: `[java]`, `[workspace.java]` and `[profiles.<name>.java]`, the keys
of each, and the path a message names them by. A table with a neutral half (`[test]`, `[publish]`,
`[format]`, `[profiles.<name>]`) is read half by half, each with its own keys: a key in the wrong
half is refused naming the right one (``[test] unknown key `jvm-args`; write it under
[java.test]``), so no key can be in both. A message names a key as the user wrote it, at the file's
own line and column.

The host reads each member on its own, as the project its `jk.toml` declares, with the root's tables
folded in from the `rootTables` jkd sends and the root's file (`ProjectAlone`, `Members`,
`RootInheritance`); which members a workspace has is jkd's answer, not the pack's.
