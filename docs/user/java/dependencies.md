# Dependencies

Declare dependencies in the member's `jk.toml`; the lock follows. The Java harness resolves with
the old jk's own resolver and lock code, run in its host; every remote request goes through jkd
(`fetch/get`), which adds the login it holds, so the harness never sees a secret.

```toml
[java.dependencies]
commons-lang3 = "3.22.0"

[java.test-dependencies]
junit-jupiter = "6.1.3"
```

A package is `group:artifact` (`org.slf4j:slf4j-api`), or the artifact alone when that is unique;
`maven:group:artifact` is the same. A version in `[java.dependencies]` is an exact pin; a
platform's BOM can manage it. Scopes: `main`, `test` (`[java.test-dependencies]`), `runtime`,
`provided`, `processor`, `dev` (`[java.dev-dependencies]`, `[java.test-dev-dependencies]`): beside
the program `jk run` and `jk dev` start, and in no jar, `lib/` or image. `provided` is for what the
place the program runs in brings: on the class paths that compile and test the module, in nothing it
ships, and not passed on to what depends on it. `runtime` is where the program and the tests run and in
what ships, and is not compiled against. A scope means the same for a workspace member
(`name.workspace = true` in its table) as for a package. A workspace member may be a processor
(`[java.processor-dependencies]`, `name.workspace = true`). A workspace's shared versions live in `[workspace.java.dependencies]`.

**Exclusions of a workspace member.** `lib = { workspace = true, exclude = ["org.eclipse.jetty:*"] }` leaves
those packages out of all that comes through `lib`, its own members' packages too. A pattern that names a
workspace member (`com.example:core`) leaves that member out as well. An exclusion holds for the path it is
on: what another dependency brings without excluding it stays. That goes for a package your own table declares with
an `exclude` too, where a member brings the same package without it.

**Which exclusions leave a library out.** A library is out of the program when every dependency that
brings it excludes it, as with Gradle, whichever pattern each does it by. `spring-boot-starter-web`
without `spring-boot-starter-logging`, beside a second starter that does not exclude it, still has
Logback: exclude it there too. What the program's exclusions leave out is also out of the tests,
though a test dependency brings it (`spring-boot-starter-test`); declare it in
`[java.test-dependencies]` to have it there. Maven and Gradle do not agree with each other here, and
an imported project gets what its own build gave, but for what is said below:

| | Maven | Gradle | jk |
|---|---|---|---|
| One dependency excludes a library, another brings it | the one nearest the project decides, at the same depth the first declared | the library is there | the library is there |
| The program excludes it, a test dependency brings it | not in the tests, unless the test dependency is nearer or first; then in the program too | in the tests | not in the tests |

`jk import` of a POM writes the `exclude` on each dependency that would bring what Maven leaves out, and of a Gradle build
it writes to `[java.test-dependencies]` what its tests have again. The report names each. Where Maven
has a library because of the order of the declarations, the import does not add it, and says so. A version that
only a test dependency asks for never moves the program's, and the tests run on the program's: Maven may ship the tests'
version, and Gradle gives the tests their own.

**What a workspace member passes on.** What depends on it gets its main and export tables, and to run, its
runtime table. An `optional` entry, a member or a package, is its own and is not passed on. A version that
comes from a member is a floor, whether the member writes it on the dependency, in `[java.managed-dependencies]` or by
a BOM: of what the members and the libraries ask for, the highest is used. What your own module says
comes before all of them: a version in any of its tables, its `[java.managed-dependencies]`, then the
workspace root's, then the BOMs of either. So a module with Spring Boot's BOM has Boot's versions of what its members bring,
newer or older than the members wrote.

**What is provided ships in nothing**, whatever else brings it: a package or member your module declares in
`[java.provided-dependencies]` and in no other main table is out of the jar, war, `lib/` and image with what
it alone brings, as in Maven. What it brings that a dependency that ships brings too is in them: `web` with `api`
provided and a library that needs `jackson-databind` ships `jackson-databind`, though `api` depends on it. An `exclude` on
a provided dependency holds for the compiler, and one on a dependency that ships for the program. Gradle's `compileOnly` does not do that, so `jk import` writes a `compileOnly`
dependency that is on the project's `runtimeClasspath` as a plain one.

Who brings it when jk itself starts the program is the framework's to say:

| Module | `jk run`, `jk dev`, jar, image | War |
|---|---|---|
| Plain, Quarkus, Micronaut, Ktor | not there. A program that then fails is followed by a note naming what is provided and not on its class path | in no war: the servlet container brings it |
| `[java.spring-boot]`, `[java.grails]` | there, since the program is its own container (`spring-boot-starter-tomcat` declared provided) | in `WEB-INF/lib-provided`, which `java -jar app.war` reads and a servlet container does not |

**What is optional** is on the module's own class paths, and in what a plain module ships, except its war,
as with Maven's war plugin. With Spring Boot it is in `jk run`, and in the jar, war and image up to Boot 3.5;
from 4.0 it ships in none of them, as with Boot's own Maven plugin. A dependency that is both provided and
`optional = true` is the compiler's and the tests' alone, whatever the framework (Gradle's `compileOnly`:
Lombok). `TestJavaSpringBootServesWithWhatIsProvided` starts each and asks it over HTTP.

<a id="managed-dependencies"></a>**What holds wherever a library comes from** is written in `[java.managed-dependencies]`, in the program and in
the tests: its version, what it is to come without, or both. Without a version, the library has the one it would
have anyway.

```toml
[java.managed-dependencies]
commons-io = "commons-io:commons-io:2.20.0"
spring-boot-starter = { group = "org.springframework.boot", exclude = ["org.springframework.boot:spring-boot-starter-logging"] }
```

The workspace root's table holds for every member. `jk import` writes the exclusions of a POM's `<dependencyManagement>`, its
parents' too, and those of Gradle's `dependencyManagement { }` there; those of `configurations.all { exclude }` go on each
dependency that brings the library.

**A library whose jar only its Gradle module file names.** Where a library has no `name-version.jar` but a `.module` file
that names another (`name-version-plain.jar`), jk takes that one, and the lock's row has it as `path`. If the file names
several, the first is taken and `jk lock` says which. `jk export maven` writes it with its classifier.

**Exclusions of a BOM.** What a `[java.platform-dependencies]` BOM excludes under a package it manages
is out of the graph wherever that package comes in through another one, beside what the POM that asks for
it excludes, as in Maven. Where your own table declares the package, its `exclude` list takes the place of
the BOM's. The lock names the BOM on the row (`excluded-by`). Of two BOMs that manage a package, the one
whose version is used excludes.

**Two BOMs that manage the same package.** The higher version is used. There is no `enforcedPlatform`: to hold a family of
libraries below another BOM's versions, write them in `[java.managed-dependencies]`. `jk import` does that for each
library that Gradle runs at another version than the highest of the build's platforms.

## Another project's source

A dependency can be another jk project on disk, outside the workspace, built from its source:

```toml
[java.dependencies]
lib = { path = "../lib" }
```

jk includes that project in the build as `@lib`: it compiles and jars it as it does a member,
through the same cache (an edit to its source rebuilds it; nothing changed, nothing runs), never
runs its tests, and writes nothing into its directory (its outputs are under `target/@lib/`).
Its dependencies join yours as a workspace sibling's do: a version only it asks for is a floor your
graph may raise, and two exact pins that disagree fail the resolve naming both. A published
dependency that asks for the project's `group:artifact` gets the source build instead. The lock
holds a section for `@lib`, so a frozen build resolves nothing; edit its `jk.toml` and the next
build relocks. The project's own `jk-lock.toml` is ignored: its dependencies are solved with
yours, as one graph, and your lock alone pins them, so your build reproduces without it.
A change to the project's files selects `@lib` and the members that depend on it in `jk selective`
(by `--files`, or what git reports in the project's directory; `--since` there too when it shares
your repository), and in the agents' affected tests; its own tests are never among them.

| Failure | What to do |
|---|---|
| `lib = { path = "../lib" }: /abs/lib is no directory` | put the project there or correct the path (a frozen build with the project gone says the same) |
| `… holds no jk.toml` | the path names a jk project: `jk import` there makes one of a Maven or Gradle build |
| `… names member core of this workspace: write core.workspace = true` | a member is a workspace edge, not a path |
| `two projects are included as lib: …` | two path dependencies of one name name two directories: rename one key |
| `projects built from source depend on each other in a cycle: . → @lib → .` | a project built from source cannot depend on one that builds it: break one edge (publish one of them, or merge them into one workspace) |

A dependency can also be a jk project in a git repository:

```toml
[java.dependencies]
lib = { git = "https://example.com/lib.git", tag = "v1.0.0" }   # or branch = "main", rev = "<commit>"
json = { git = "https://example.com/mono.git", branch = "main", path = "json" }   # a directory in it
```

jk fetches it with your system `git` and builds it as a path dependency. jk uses none of your git
configuration, so no credential helper runs, and passes no credential of its own: a private
repository is reached the way git's transports reach it by themselves, through your SSH agent and
`~/.ssh`, or `~/.netrc` for HTTPS. A URL with a password or token in it (`https://user:…@`) is
refused: keep the credential in one of those places. What is built is the commit's tree as
committed (no `.gitattributes` export or end-of-line rule applies). The lock pins the commit the
tag or branch named and its tree:

```toml
[[source]]
name = "lib"
git = "https://example.com/lib.git"
ref = "tag:v1.0.0"
commit = "4f1c2e…"
tree = "9ab07d…"
```

Every build uses that commit, even after the branch moves or the tag is rewritten; `jk update`
(or `jk update lib`) moves it to what the reference names now. A commit fetched once builds
offline and with the repository gone.

| Failure | What to do |
|---|---|
| `git dependency lib (… tag:v9): git …: tag:v9 names no commit there` | correct the tag, branch or rev |
| `… the lock pins no commit for it and the job is offline: run jk lock once online` | run once online |
| `… commit … is not on this machine, and the job is offline` | run once online |
| `… no commit … there (a history rewritten under the lock?)` | `jk update lib` pins what the reference names now |
| `… the repository is not the one locked; jk update lib …` | the commit's tree differs from the lock's: check the URL, then `jk update lib` |
| `lib: verify-signed is not built` | drop it and pin a `rev` you trust |
| `… the git URL carries a credential …` | remove it from the URL; let your SSH agent, `~/.ssh` or `~/.netrc` supply it |
| `… the git URL has a query or fragment …` | write the repository's URL alone; a token goes where the line above says |
| `… the git URL is a path, not a URL …` | a project beside yours is `{ path = "../lib" }`; a local repository is `file:///abs/path` |
| `… commit …, laid down at …, was changed there: …` | a file under jk's cache was edited: delete the folder named, and the next build lays it down again |
| `"ab:c": a ':' in a name …; jk lays down no such name` (or a device name, a trailing dot, a short name's form, a combining mark) | the repository holds a name Windows or macOS would not keep as written: rename it there |
| `a tree of more than … entries` (or bytes) | the repository is past jk's bounds for a source tree (1,000,000 entries, 16 GiB): depend on a smaller one |
| `… path "…" is not a directory inside the repository` | `path` names a folder of the repository, relative to its root |
| `… a link to … leaves the tree` (and the other checks of a fetched tree) | jk does not lay down that commit: pin another |

To work on a library and its consumer together, include the library's workspace instead of
editing each dependency (a composite build):

```toml
[java.includes]
platform = "../platform"

[java.dependencies]
lib = "com.example:lib:1.1.0"   # built from ../platform's source while the include is there
```

Every dependency whose `group:artifact` a member of the included workspace publishes is built from
its source (`@platform/lib`), its tests never run, whether you name it or a published library you
use depends on it. When the version you wrote differs from the
source's, a warning names both; the source's is used. Remove the include to go back to the
published artifact.

## Using another project's install

`jk install` puts a project's jar and POM into this machine's Maven local repository as
`<version>-SNAPSHOT`, unless the tree is a release. Another project asks for that version by name:
`jk add com.acme:lib@0.3.0-SNAPSHOT`. It is never offered for `0.3.0`, nor for a dependency added
with no version.

The lock pins the bytes of the install it saw. After another `jk install` (or `mvn install`) of the
library under the same version, the project still builds with the locked ones, and each `jk build`,
`jk test` and `jk run` warns, naming the library: run `jk lock` to take the new install. To see every
edit of the library at once, name its source instead ([above](#another-projects-source)).

On another machine, publish the library to a repository, or name its source
([above](#another-projects-source)).

## Editing

| Shell | MCP | What |
|---|---|---|
| `jk add <pkg>[@version]` (`--scope`, `--test`, `-m`, `--dry-run`) | `deps(action=add, packages=["pkg"])` | Declare, then relock. With no version, jk writes the newest release |
| `jk remove <pkg>` (`-m`, `--dry-run`) | `deps(action=remove, …)` | Remove, then relock |
| | `deps(action=pin, packages=["pkg@1.2.3"])` | Rewrite that entry's version |
| `jk update [pkg…]` (`--major`, `--dry-run`) | `update()`\*, `apply=true` writes | Move exact pins to the newest on the same major (`--major` past it), then relock |

`-m <member>` edits that member from any directory of the workspace, and locks it with the members
that use it; a lock that was up to date is so for every member after it. `jk update` in one member,
or with `-m`, moves the versions of that member and of those it depends on; the others keep theirs.
One of them that uses a member moved can then run a library older than that member now compiles
against: `jk update` warns, naming the member, the library, both versions and the `jk update -m`
that moves it too, or the selector, managed version or BOM that holds it.

`jk update` changes a version where it is written: in the member's own table, in the root's
`[workspace.java.dependencies]` or platform tables (for every member that uses it, each locked with
it), or as the `version` of a plugin's table that brings a platform (`[java.grails]`,
`[java.quarkus]`, `[java.micronaut]`, `[java.helidon]`, `[java.spring-boot]` with `platform = true`);
`jk update grails` names that one. A range or `latest` keeps its text and moves on the relock.
`jk add` over a shared version is refused: change it in the root's `jk.toml`. When the relock after
`jk add`, `jk remove` or `jk update` fails, `jk.toml` is put back as it was, unless something else
changed it meanwhile. A member of the workspace is declared by hand, as `core.workspace = true`.

Edits keep the file's comments and land in the right `[java.*-dependencies]` table. `deps` replies
with what the manifest now declares, then the lock's verdict; no separate lock step is needed
before `build()`.

## The lock

`jk-lock.toml`, one per workspace at its root. Commit it. `jk build` and `jk test` do not resolve
again while the lock matches the manifests; when it does not, they resolve and write it. On a CI
(`CI`, or a CI's own variable) they write nothing: the build goes on with what it resolved and
warns until you run `jk lock` and commit the file. A release is made only from the lock its
commit holds, on a CI or not: at the release tag's checkout `jk build`, `jk image`, `jk publish` and
the like, and `jk release` before it tags, fail while the lock is missing, out of date or not in git,
`--update-lock` or not (commit the lock and move the tag to that commit); `jk test` and `jk guard`
still run, as a snapshot, and warn with the version. An image pushed from any
other commit on a CI needs a current lock or `--update-lock`.

Each artifact is one `[[pack.java.artifact]]` table, its `members` naming the workspace members that
use it and in which scopes. Two branches that each change dependencies always conflict in the lock:
each rewrote the digest line under `[inputs]`, and only rows that lie apart merge by themselves. Merge
the `jk.toml` files first, keep either side of the lock's conflicts, and run `jk lock`: it resolves
the merged manifests, keeps the versions the file holds and writes the line anew. A side you dropped
may have held a new member's table: `jk lock` names that member, and keeps the versions the rows
still hold for it.

Each member's table (`[pack.java.members.<id>]`) holds a digest over the member's rows and scopes. When a merge
without a conflict or an edit by hand leaves a member rows that jk did not resolve for it, every verb
fails and names the member. `jk lock` (without `-m` or `--update-lock`) resolves it again and says so. Only `jk lock`
does: `jk add`, `jk remove` and `jk update` refuse such a lock before they change `jk.toml`.

- `jk lock` (`deps(action=lock)`): resolve and write the lock, building nothing; keep what it
  already holds, and add every pin a build needs that it lacks (a compiler plugin's, a tool's, a
  guard pack's), even when the manifests did not change. `jk lock -F` also believes no
  version list jk kept from before, and asks the harness again instead of reusing a remembered
  answer. A pin it cannot find again (a jar gone from its
  repository, a guard pack this machine's store lacks) stays in the lock, and `jk lock` fails
  naming it and where it looked: add the repository that serves it, restore the jar, or move the
  pin (the manifest's version, `[guards] extends`).
- `jk build --update-lock`: resolve again at the newest versions the manifests allow.
- `jk sync` (`-s` also fetches sources): freshen the lock and put every jar on this machine, for an
  IDE.

A resolve failure is the verdict: fix the name, the version or the repository. Do not delete the
lock to get past a conflict.

## Questions

| Shell | MCP | What |
|---|---|---|
| `jk deps` | `graph()`\* (`transitive=true`) | The resolved tree per member. A package the annotation processors have at a version of their own is there for each, with its scope |
| `jk why <pkg>` | `why(package=…)`\* | Every path to a package and the rule that picked its version, on the class path and on the processors' path |
| `jk outdated` | `outdated()`\* | Dependencies with newer versions, judged by the version the class path has; one declared for the annotation processors at another version has a line of its own, and `jk update` moves each where it is declared. A repository that could not be asked is named: an error (exit 1) when a package's versions could not be listed at all, else a warning. A repository declared `optional = true`, or one jk adds and asks last, is only warned about. One that answers 401 or 403 where it means "not found" counts as not asked, so it is named too. `jk update` stops at such an error before it changes `jk.toml`; name the packages to update to leave the others |
| `jk audit` (`--severity`, `--vex <file>`) | | Locked rows against OSV advisories; `[audit] ignore` with expiry. Refused offline |
| `jk deny` | | Locked rows against `[java.deny]` (licence and source policy) |

\* off the default MCP list; `skill(tool=…)` is its card and says how to run it.

## Repositories and logins

The resolver uses jk's repository group: repositories declared in `[java.repositories]` and in
user configuration, `mirror-of`, and `settings.xml` mirrors. `--offline` reaches the resolve:
what is not on this machine fails it, named, and a floating version it has to choose is the newest on
this machine, which a warning says; `jk update` online looks again.

**The workspace root's repositories are every member's.** Whatever is fetched for a member is asked
of the root's `[java.repositories]`, then the member's own, then the other members', then the user
configuration's, then the ones jk adds: dependencies, rule packs, compilers and KSP, processors,
build plugins and their tools, the formatter, coverage, the native image's metadata, R8, the sources
an IDE shows, the versions a template looks up for a new member. The root's logins and mirrors apply
as a member's do. `jk publish` looks its repository up in the member's own table, then the root's.

**`groups` keeps a group to a repository.** With

```toml
[java.repositories.corp]
url = "https://maven.corp.example/releases"
groups = ["com.corp", "com.corp.*"]
```

`com.corp` and what is under it are asked of `corp` alone: no other repository sees the name, so
none can answer for it. `com.corp` is that group, `com.corp.*` the groups under it, `*` every
group; anything else (`com.corp*`, `com.corp.**`, `com.corp:lib`) is an error that says what to
write. The rules, wherever the repositories are declared:

- The strongest claim on a group wins: the root's and your configuration's
  (`~/.jk/config.toml`), then that of the root of a project built from source, then a member's,
  then jk's own on what JumpKick publishes: a `*` of yours takes that too, so its repository must
  carry it. A weaker claim on the same group is not asked at all; a package then found nowhere names
  the repository that was passed over.
- Two repositories that claim a group at the same strength are both asked, in order.
- One name at two URLs is an error that names both places; use one URL or two names.
- One name at one URL is one repository, your configuration's declaration included. The `groups` of
  each count, `blocked = true` in one blocks it, and `releases = false` or `snapshots = false` in one
  holds. A login or object-store setting written in a table is the first one's that has it, in the
  order above.
- `allow-insecure`, `allow-unverified` and `optional` hold when one table grants them and none says
  `false`; a table that does not mention them withholds nothing. One exception: when the workspace's
  root declares the repository, a member's grant counts only if the root grants it too. A second name
  for the URL would not give the member as much: that repository is not asked for what the root's
  claims, and leaves the root's as strict as it was. The refusal of a file without a checksum names
  the file that decides.
- A file whose repository publishes no checksum for it is refused; the next repository's file of the
  same name is not taken instead. `allow-unverified = true` accepts the first one's.
- `central`, `google` and `jumpkick` can be given another URL, in one place. A table that spells the
  name's own address out gives way to it, and its `groups`, `blocked` and every `false` go with the
  name. It gives way only to a place at least as strong (your configuration, then the root, an
  included project's root, a member): a project cannot move `central` away from what your
  configuration claims for it, which is the error above. A table that protects nothing (no `groups`,
  no `blocked`, no key set to `false`) gives way to any. The own address is exact: `http`, another
  port or another path is another URL. This machine's own proxy is a `mirror-of` table, not another
  URL.
- A login is for a server, whatever the path. A `[repositories.<name>]` table of
  `~/.jk/config.toml` that protects nothing gives way to a project's URL for that name on the same
  server, and your login for the name goes to the project's path, wherever you keep it: in the
  table, from `jk repo login`, in `JK_REPO_<NAME>_*` or in `settings.xml`. What the table permits
  (`allow-insecure`) is not the project's. A table that claims or blocks, or a project's URL on
  another server, is the error above. In a project that does not declare the name, the table is a
  repository, asked after the project's; `credential-only = true` keeps it from being one.
- A claim holds over the lock: a row that another repository served before the claim is asked of the
  claimant, and other bytes than the row pins are refused. A rule pack pinned from elsewhere is a
  warning until `jk update`; so are a plugin's own files (Quarkus's) while `jk lock` is offline. `blocked = true` on the claimant leaves the group with no one to ask.
- It holds over the store too: Quarkus's build-time files, and a compiler the lock does not pin, are
  not taken from what another repository served before.
- A `[repositories.<name>]` table of `~/.jk/config.toml` that cannot be read is an error naming the
  file, since its claim would be lost with it.
- A mirror declared for the claimant is asked in its place.
- A plugin step with a resolver of its own (Quarkus) is held to the same claims. A third-party
  plugin gets them with its repositories (`RepositoryRoute.claims()`, and `blocked()` for the
  groups nobody may be asked for), and keeps them itself.

What has no project in hand (`jk tool`, a script, `jk import`, a template for a project of its own)
asks your configuration's repositories and the public ones; put a claim that must always hold in
`~/.jk/config.toml`. `jk import` asks the repositories a POM declares before yours, but never for a
group you claim.

`jk repo login <id>` stores a login in jkd's credential store, owner-only, with the secret read on
stdin. `jk repo logout`, `jk repo list` (never prints a secret).

Where a login comes from: jkd's store (`jk repo login`, `<jk home>/creds`), then what the harness
finds as the Java-only jk did: the repository's inline credential in your user configuration,
`JK_REPO_<ID>_USERNAME`/`_PASSWORD`/`_TOKEN` (each with `_FILE`) in the shell that ran `jk`,
`settings.xml`'s `<server>`, the forge's token (over https only). A name-keyed login is sent only when
something the project does not control binds the id to the repository's address.
A login written into a repository's URL (`https://user:password@…`) is sent nowhere: `jk lock` and `jk publish`
ignore it and say so, and no lock, record, report or exported build has it. A login found and not sent is named, with what sends it, when the repository refuses.

A login goes to the scheme, host and port it was given for: a redirect elsewhere is followed without
it. The files a login comes from (`settings.xml`, `config.toml`, a `_FILE`, `jk.toml`) are read again as soon as they
change, so the next command has what you edited, added or removed. What a helper command or a forge's own
command prints is asked for again after a minute at most, and at once when a repository refuses it.
A stored login that cannot be used (its file open to other users, say) is an error naming the
file and the fix; no other login is sent in its place.

**Snapshots.** A repository manager keeps each deploy of a `-SNAPSHOT` under a name of its own, which
the version's `maven-metadata.xml` lists. `jk lock` reads that list and pins the file it names (the
row's `path`), so a later deploy does not change what a lock fetches; `jk lock` again takes the newest.

A build plugin step that resolves for itself (Quarkus's augmentation and its lock closure) gets
the logins of the repositories it is routed to as it runs, the same logins jk's own downloads use.
The plan names the repositories, never a login; the worker asks jkd for those logins while the
step runs and hands them to jk's own plugin in memory, or on a forked plugin's standard input: not
in an argument, a variable, the plan, the cache, an event or the run's record. A third-party
plugin's step is never handed one: if its repository has a login, the step stops, saying
`plugin hello's step gen needs the login for corp; third-party plugins are not given logins`
(see [plugins.md](plugins.md)).

## Mirrors and Maven Central's rate limit

Maven Central limits requests per network address and answers HTTP 429 above it; on a shared
address (an office, a CI fleet) that comes quickly. So for Central the harness asks Google's copy
of it first, `https://maven-central.storage-download.googleapis.com/maven2/`:

- **Release POMs, jars and their `.sha1`** come from the mirror; Central is asked only for what
  the mirror does not have (a release too fresh for it, a checksum it lacks). Bytes Central serves,
  Central's checksum verifies. A pinned file is checked against the lock's sha256 whoever served
  it. On a file's first lock the mirror vouches for its own bytes; `JK_CENTRAL_MIRROR=bytes` has
  Central's `.sha1` check them instead (`SECURITY.md`).
- **Version lists** (`maven-metadata.xml`) stay on Central, kept a day: the mirror can lag, and a
  lagging list would hide a release. While Central refuses, they come from the mirror, a list
  Central answered earlier that day included (it can name a release the mirror lacks); the
  mirror's lists are kept apart, so Central's are read again once it answers.
- **A floating tool version** (a plugin's `^…` or `latest` tool coordinate) lands on the newest
  release a repository serves. A release Central lists hours before the mirror carries it, while
  Central refuses, is passed over for the one before it. For a tool fetched as its runtime closure
  (Quarkus's bootstrap) the whole closure must be served, every POM and jar: Central can answer
  the root's POM and refuse a jar the closure needs, so the closure is fetched while it is locked,
  and a release short of a file is passed over by every coordinate floating with the root (its
  `with` and `managed-by`), so they land on one release together, never a mix. `jk lock` warns once
  for the family:
  `` `io.quarkus:quarkus-bootstrap-core`, `io.quarkus:quarkus-bootstrap-maven-resolver`, `io.quarkus:quarkus-bootstrap-bom` `^4.0.1`: 4.0.2.1 is listed but no repository serves it yet; pinned 4.0.2 ``.
  The lock keeps that version until the tool is locked afresh. An exact version is never
  replaced; after three releases in a row that no repository serves whole, the lock fails naming
  the file.
- **The lock and the store record Central** (`source = "central+https://repo.maven.apache.org/maven2/"`),
  never the mirror: a lock is the same whichever host served the bytes.

When Central answers 429 anyway, jkd leaves it alone until the time it named (an hour at most; 5
minutes when it names none), sends nothing more to it meanwhile, and the run says once, as a
network note:
`repo.maven.apache.org is rate-limiting this network (HTTP 429: 3 refusals, 12 requests not sent); jkd sends it nothing until 09:41:35, and a pack with a mirror asks that`.
`jk-results.md`, `-O jsonl` and MCP always carry it; a terminal shows it when the run failed (a
build the mirror served stays quiet), and under `-v`.
A short `Retry-After` (30 s or less) is waited out. A build waits on no multi-minute pause: what
the mirror has, it gets; only a file neither has fails. `jk status` lists each registry
host's requests, 429s and cooldown since jkd started; a job's outcome (`-O jsonl`, `job-finished`)
carries the same for the job (`network`), so a measurement can tell product time from waiting.

| Setting | Effect |
|---|---|
| (default) | the mirror first for release files and checksums; Central for version lists and what the mirror lacks |
| `JK_CENTRAL_MIRROR=bytes` | the mirror carries the bytes, Central vouches: every unpinned file's `.sha1` is asked of Central (one request per file a cold lock pins) |
| `JK_CENTRAL_MIRROR=off` | Central only, refusals included |
| a `mirror-of` table in `~/.jk/config.toml`, or a `<mirror>` in `~/.m2/settings.xml` | your mirror (a corporate Nexus or Artifactory) answers every request for the repositories it stands in for; Google's is not asked. The lock still records the repository, not your mirror |

`JK_CENTRAL_MIRROR` is read from jkd's environment. Do not add Google's mirror as a repository in
`[java.repositories]` or `~/.jk/config.toml`'s `[repositories]`: a repository is part of the
resolution, and its id would land in every lock row's `source`.

## What is missing

- A path or git dependency is a jk project; a Maven or Gradle build is not built from source
  (`jk import` it first). Git submodules are not fetched (a warning names
  each when the commit is pinned), signatures not verified (`verify-signed = true` is refused).
- `jk repo login <id>` needs `--url` unless the id is a host. No `repo search` or `repo refresh`.
- Library and `dep:` addresses are not graph addresses yet.
