# JumpKick Java

JumpKick Java is the build tool for the JVM: Java, Kotlin, Groovy and Scala. It compiles
incrementally, caches every action, selects tests, manages toolchains, locks dependencies, and
packages and publishes. For Java it is the native tool the workbench's harness drives, the way
Cargo is for Rust. It runs inside the same daemon as the workbench, so a Java build and the code
graph share one process, one cache and one memory budget.

In the code it is the Java *pack*: `packs/java` here (`pack.json`, `describe.json`, `lib/`), and a
JVM host with worker pools, whose Java code is in `packs/java/jvm` (`server/pack-host`). See
`packs/java/README.md` and `packs/java/DESIGN.md`.

## A project

A directory is a JumpKick Java project when its `jk.toml` writes a `[java]` table:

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

There, `jk --help` adds a "JumpKick Java commands" section: install, publish, native, docs,
assemble, image, release, audit, deny, deps, why, outdated, add, remove, update, lock, export,
repo, ide, vscode, sync, bsp (`packs/java/pack.json` `verbs`; `cmd/jk/harness.go`).

`jk new` (alias `create`) and `jk init` make a project from a template (`jk template list`). Your own
templates are found in `JK_TEMPLATES` and in the jk home, never in a `templates/` folder above the
project; one anywhere else is named by its path.
A template in a git repository is given by its URL. One with a login in it is refused: git's own credential
source supplies the login (a credential helper, `~/.netrc`, or an SSH URL and your SSH agent).

**Moving a Maven or Gradle build to jk: run `jk import`, then ask a coding agent to finish.** The
import carries over the common cases, which is most builds' most part (the aim is 80% and up). It
cannot foresee every custom build script, plugin and quirk, and it does not pretend to: its report
names what it left out, down to a setting of a plugin it knows that has no key in `jk.toml`. Hand the rest to your agent ("`jk import` has run; read its report, then make
`jk build` and `jk test` pass, with the same tests as `mvn test` ran"). `jk skill import` tells the
agent how to go about it. The old build's files stay where they are, so the two can be compared.

`jk import` writes `jk.toml` from a Maven or Gradle build. Its first line says what it runs: a
Gradle build's own scripts are evaluated to read the model (they are the project's code); a Maven
build is read from its POMs, no Maven runs. The Gradle run gets a minimal environment: `PATH`,
`HOME`, user, locale, `TZ`, temp and proxy variables, `JAVA_HOME` and Gradle's user home:
the terminal's `GRADLE_USER_HOME`, or `~/.gradle` where it is not set. What
Gradle reads itself stays reachable (a repository's login in `gradle.properties` in Gradle's user
home); a variable the build reads a login from does not pass unless you name it in your own
configuration: `[import] env = ["ARTIFACTORY_USER", "ARTIFACTORY_PASSWORD"]` in
`<home>/config.toml`, or `JK_IMPORT_ENV=ARTIFACTORY_USER,ARTIFACTORY_PASSWORD` in the shell that runs
jk. jk's own secrets never pass. An agent's `import` over MCP runs as
yours does ([../mcp.md](../mcp.md)).

An import never writes a secret of yours. A build can read a password from `gradle.properties` in Gradle's user
home, from `settings.xml` or from your environment, and use it in any value. Where the property or variable is
named as a secret is (`nexusPassword`, `CORP_TOKEN`), a repository's URL, a test's environment, an argument, a
manifest attribute or any other value that holds it is left out of `jk.toml`, and the report names the key and the
property. A repository is written without the login in its URL; `jk repo login <name>` stores one.

Every variable that jk reads for a resolve or an import is the one of the terminal you ask from, whichever
terminal started the daemon: `GRADLE_USER_HOME`, the proxies, `JK_REPO_<NAME>_*`,
`${env.X}` in `settings.xml`, `M2_HOME` and `MAVEN_HOME` (whose `conf/settings.xml` is read too).
No Maven runs, so `MAVEN_OPTS` and `MAVEN_USER_HOME` change nothing here; `jk mvn` hands them to Maven.

The Gradle a wrapper names is used only when its `distributionUrl` is the official distribution of
that version (services.gradle.org, or the Gradle mirror in your `[mirrors]`), shared with jk's
own install of the version and held to the checksum jk verified it with; any other URL (and a
Maven wrapper's likewise) is installed apart, by its host and `distributionSha256Sum`, and reused
only by a wrapper that names the same digest.

A version that the build sets over its parent's or BOM's (`<tomcat.version>` under `spring-boot-starter-parent`,
`ext['tomcat.version']`, a profile's property, `dependencyManagement` in Gradle) is written where a class path has
the library: a BOM the project moves up in `[java.platform-dependencies]`, anything else in
`[java.managed-dependencies]`, which beats every BOM. The report names them. A dependency or an annotation processor
with no version in the POM, its parents or its BOMs is left out, and the report asks for its version.

A Maven build is read as Maven on one JDK would read it, and the import says which ("evaluated as
JDK 21 (…)", first in its report, with the profiles that JDK, the OS or a property activated): the
runtime the project names (`.sdkmanrc`'s `java=`, `.java-version`, `.tool-versions`), else the
oldest long-term-support line at or above every compiler level and enforcer `requireJavaVersion`
its modules declare (a module a `<toolchains>` JDK compiles does not count) and 17. Never the JDK the
import itself runs on, nor what this machine has installed, so a re-import of the same tree reads
the same build. `<jdk>` profile activations, `${java.version}` and `${java.specification.version}`
see that JDK: assertj's `(,24)` integration modules are members, as under Maven on 21. To read the
build as another JDK, put a `.java-version` at its root. A profile active there by a `<jdk>` range
holds the module's tests to that range (`[java.test] jdk = { version = "17", through = "21",
required = true }` for commons-text's `[11,22)` read as 17), and the report names the profile:
on a JDK outside it Maven would read another build. Delete the line to lift it.

## The everyday verbs

| Verb | What |
|---|---|
| `jk build` (`-S` skips tests) | Compile, test and package the workspace or `-m` members (no lint); with `-S` the test sources are not compiled, so a change that breaks test code shows at the next `jk test` or plain `jk build` |
| `jk test` | Build and run the tests ([tests.md](tests.md)); `-g` then runs the guard lanes, lint among them |
| `jk run` | Build, then start `[java.application] main` on the member's JDK |
| `jk format [--check]` | Format Java and Kotlin (ktfmt) with jk's formatter; `--style` picks a style. A file keeps its line endings, LF or CRLF, and they are never a finding; one that mixes them gets the ending most of its lines have |
| `jk guard` | The house rules in `jk-guards.toml`, over the compiled classes, and the lint tools of `[java.lint]` (Checkstyle, PMD, SpotBugs, detekt); `run-on = "build"` in that table lints in every build too ([below](#lint-runs-under-jk-guard-not-jk-build)) |
| `jk audit`, `jk deny` | The locked dependencies against advisories (OSV), and against the licence and source policy in `[java.deny]` |
| `jk ide`, `jk vscode`, `jk sync`, `jk bsp` | IDE project files, a synced lock with every jar on disk, a Build Server Protocol server |
| `jk export maven\|gradle\|bom` | Write the project in another build tool's format. The Maven and Gradle builds run the tests `jk test` runs (the default suite), at the lock's versions; each table or key they leave out is a warning that names it. They run the annotation processors jk runs, those it finds on the class path too, on every JDK (a KSP processor not under Maven, which has no plugin for it). A framework table's compiler options are in them (`-parameters`, Kotlin's `plugin.spring`); its other build steps are not. A repository's login is never written: give it to the tool itself |

Dependencies: [dependencies.md](dependencies.md). Packaging: [packaging.md](packaging.md). Build plugins and
`jk trust plugin`: [plugins.md](plugins.md). The
manifest: [manifest.md](manifest.md).

## Lint runs under `jk guard`, not `jk build`

Checkstyle, PMD, SpotBugs and detekt (the `[java.lint]` table, whether `jk import` wrote it or you
did) run under `jk guard` and `jk test -g`. `jk build`, `jk test`, `jk install` and `jk publish` do
not run them, and a finding does not fail a build: it fails `jk guard`. A verb does what its
name says: build makes the artifact, test runs the tests, guard judges the code. Maven builds that
run these tools from their `<defaultGoal>` or `verify` do not run them at `package` either.

Run `jk test -g` before you share a commit (the gate the `AGENTS.md` section jk writes already
names). To lint in every build, write the one key:

```toml
[java.lint]
checkstyle = "config/checkstyle.xml"
run-on = "build"   # "guard" (the default when unset): jk guard and jk test -g only
```

The steps keep their cache keys either way: moving a table between the two settings re-runs
nothing that already ran.

A run that could not read what it was asked to judge fails or says so: SpotBugs over a class file it
cannot read is an error, a class its analysis misses on the compile classpath a warning. A tool runs
again when a file in the directory of its Checkstyle or PMD rule set changes; keep the files a rule
set names beside it. Checkstyle reads the Java sources under its roots; for a rule set over other
files, name them:

```toml
[java.lint.nohttp]
checkstyle = "config/nohttp-checkstyle.xml"
sources = ["."]
checkstyle-includes = ["**"]   # every file but .git, .jk and target
```

## What `jk guard` does not judge

A rule of kind `commit`, and one that reads test classes, is not judged yet: `jk guard` warns of each on
every run. The kinds `output`, `tiers` and `test`, and a metric over a jar's size, coverage or a lint
report, do not exist: a rule that names one is refused. `jk guard` warns too of a `signatures` entry whose type no module,
dependency or JDK class has, which bans nothing. A rule that fires nowhere needs evidence that it
can: an `owner`, or a `fixture`, a directory whose `Bad` files must break the rule and whose `Ok`
files must not, which `jk guard` compiles and judges. `jk guard freeze` of a rule that examined
nothing is an error.

## What is not built yet

A member this release does not build is named by every verb that reaches it, with the reason.

| What | This release | Meanwhile |
|---|---|---|
| Android members (`[android]`) | refused: "not built: Android is not built by this release of JumpKick" | build them with Gradle and the Android Gradle Plugin; leave them out of `[workspace] members` (or `exclude` them) to build the rest |
| Third-party build plugins pinned by coordinate | built once trusted: `jk trust plugin <jar or group:artifact>` | — |
| `[native]`, `[image]` | built by `jk native` and `jk image` only, for every program, table or not; `jk build` says nothing of them | — |
| `[dokka]`, `[lint]` without the lint plugin | built without them, with a warning naming each | — |
| `[deny]` | checked by `jk deny`, not by `jk build`, `jk guard` or `jk publish`; `jk add` does not refuse a dependency whose new lock breaks it | run `jk deny` after `jk add` and in CI |

`docs/parity.md` has the whole list.

## Toolchains

The harness's JVM host runs on JDK 25 or newer, which jkd finds on the machine or in its store.
With none, the first Java command downloads one: Eclipse Temurin 25 for the platform (about
115–135 MiB, from Adoptium's GitHub releases), verified against the digest the release pins, into
`~/.jk/toolchains/jdk/`, where `jk toolchain install jdk 25` would put it; the run says what it
downloads, from where and how large, with a progress bar on a terminal. Nothing is downloaded
offline (`--offline`, `JK_OFFLINE`) or with `toolchain-download = false` (`[config]` in
`~/.jk/config.toml` or a `jk.toml`, or `JK_TOOLCHAIN_DOWNLOAD=0`): jk then says so and names the
command to run. `jk toolchain install jdk <N>` works with no JDK present: 25 straight from the
pinned list, another line after the host's own JDK. It installs what the request names, whatever
newer JDK is there; `ensure` and `home` take any JDK that satisfies it, as a build does.

A member whose `[java] version` is newer than the host's JDK (26 or 27 beside a JDK 25) compiles in a
second JVM on its own JDK, found or downloaded as its tests' is; a project the host's JDK knows
starts none. With a JDK 27 alone everything runs on it and nothing is downloaded; with no JDK at all a
Java 27 project downloads two, 25 for the host and 27. A version no JDK has fails with one line that
names it.

`JK_PACK_HOST_JDK_URL`, in the shell that runs jk, points the download at a mirror holding the same
files. Alpine and other musl systems get Temurin's musl build. Windows on arm64 has no pinned build
(Temurin ships none): install a JDK 25 and set `JAVA_HOME`. A `JAVA_HOME` without `javac` (a runtime, not a
JDK) is passed over for another install: `jk doctor` and `jk toolchain list` name it and what it
lacks, as does a build under `-v`. `JK_TOOLCHAIN_DISCOVER=off` makes jkd see only
the toolchains in its store, none of the machine's (a CI that wants only what jk installed).
`[java] version = N` is the language level (`--release N`); the newest JDK compiles for older
levels. Tests run on a JDK of their own line, or `[java.test] jdk` ([tests.md](tests.md)). `jk toolchain list|install|ensure|home|pin|uninstall|verify`
manages installs; `jk jdk …` is the same with the kind filled in.

## Quarkus

A member with a `[java.quarkus]` table is a Quarkus application (`jk import` of a Quarkus Maven or
Gradle build writes it, with the platform version the build resolves). Quarkus 4 and later are
supported: an older `version` is refused as the manifest is read, and `jk import` of a build on one
writes no table and says so.

```toml
[java.quarkus]
version = "4.0.2.1"    # the platform BOM: io.quarkus extensions below are versionless
# package = "uber-jar" # one runner jar instead of the fast-jar tree
```

`jk build` compiles, runs Quarkus's own augmentation (`quarkus-augment`, after the compile, cached
on the classes and the locked closure) and lays out the fast-jar tree at `target/quarkus-app/`
(`java -jar target/quarkus-app/quarkus-run.jar`). The extensions' build-time closure is Quarkus's
to decide; jk asks Quarkus's resolver for it when it locks and pins every file in the lock, so an
offline build has it. `jk test` runs `@QuarkusTest` classes in one test JVM from the application
model the `quarkus-test-model` step writes. `jk image` ships the `quarkus-app/` tree. Quarkus's
build analytics are off in every step and test JVM. Not done: `jk native` (Quarkus computes its
own native-image arguments; refused), and Quarkus's own dev mode (`jk dev` builds the application
and restarts it on a change).

Other members of the workspace are dependencies like any other: their jars are in `quarkus-app/lib/main`,
the uber jar and the image, and an edit in one reaches the application's next build and `jk dev`. As
under Maven and Gradle, Quarkus finds the CDI beans of a library only when the library is indexed: it holds
a `META-INF/beans.xml` (an empty one will do) or a `META-INF/jandex.idx` in its resources, or the
application names it under `quarkus.index-dependency`. When an injection fails for the lack of it, the
error names the member. jk does not write a Jandex index itself.

Quarkus's tests bind port 8081 unless `quarkus.http.test-port` says otherwise. The tests of two
Quarkus members therefore never run at once, whatever port they configure; everything else does.

## Hibernate

`[java.hibernate]` runs Hibernate's build-time bytecode enhancement:

```toml
[java.hibernate]
enhance                = true
lazy-initialization    = true    # default true: @Basic(fetch = LAZY) is honoured
dirty-tracking         = true    # default true: the entity records its own changes
association-management = false   # default false: one side of a bidirectional association sets the other
extended-enhancement   = false   # default false: field access from outside goes through the accessors
```

The `hibernate-enhance` step runs the enhancer of the project's own `hibernate-core` (from its
runtime classpath) over the compiled classes, after the compile. It is cached on the classes, that
classpath and the switches. From then on the enhanced classes are the member's classes for
everything that runs or ships them: the jar (or Spring Boot's boot jar), the member's tests, the
tests of the members that depend on it, `jk run`, the fat jar and the war. Compiles against the
member, the code graph and the IDE model read the classes as javac wrote them.

## JavaFX

`[java.javafx]` puts the OpenJFX modules on the module path of the test JVMs and of `jk run`, as
`javafx-maven-plugin` and the `org.openjfx.javafxplugin` Gradle plugin do:

```toml
[java.javafx]
modules = ["javafx.controls", "javafx.fxml"]   # passed as --add-modules (the default)

[java.dependencies]
javafx-controls = { group = "org.openjfx", version = "27.0.1" }
javafx-fxml     = { group = "org.openjfx", version = "27.0.1" }
```

The OpenJFX jars are ordinary dependencies. OpenJFX publishes a native jar per platform, and the
lock pins the jar of the machine that locked (`linux`, `linux-aarch64`, `mac`, `mac-aarch64` or
`win`). A lock is therefore per platform; keep it out of version control. Every
runtime jar that declares a `javafx.*` module joins the module path. `jk run` starts the program
with the launch layout's `target/launch/modules/` as its module path. Tests that touch the UI need
a display or a headless toolkit of the project's own. Refused: `jk image` and `jk native` of a
JavaFX application, which would start it without the module path.

## Grails

`[java.grails]` builds a Grails 8 application (Apache Grails on Spring Boot 4):

```toml
[java]
groovy = "5.1.4"

[java.application]
main = "com.example.Application"

[java.grails]
version = "8.1.1"   # the Apache grails-bom release: org.apache.grails dependencies are versionless; jk update moves it

[java.dependencies]
grails-core     = { group = "org.apache.grails", name = "grails-core" }
grails-web-boot = { group = "org.apache.grails", name = "grails-web-boot" }
```

The `grails-app/` tree is the module's: `domain/`, `controllers/`, `services/`, `taglib/`, `init/`
and `jobs/` are main source roots (their Groovy compiled with Grails' transforms, Java beside it
compiled by javac), `conf/`, `i18n/` and `views/` are resource roots copied into the classes. Groovy
and javac compile with parameter names kept (`--parameters`, `-parameters`), which Grails' data
binding reads. `jk build` writes Spring Boot's executable jar (`target/<name>-<version>.jar`,
`java -jar` starts it) with `Grails-Version` in its manifest; `jk run` starts that jar with
`-Dgrails.project.target.dir=target`, as Grails' Gradle plugin does. Views are packaged as written
(GSP files, compiled by Grails when first rendered); Grails' Gradle-time GSP
precompilation is not done. No dev mode.

## IntelliJ Platform plugins

`[java.intellij]` builds a plugin for IntelliJ IDEA and the IDEs on its platform:

```toml
[java.intellij]
version   = "262.11879.100"        # the platform build: IntelliJ IDEA's About dialog shows IC- and this
libraries = ["platform:ide-impl"]   # required: the platform modules the code compiles against
# plugins  = ["java"]               # bundled plugins whose jars join the classpaths
# requires = ["platform-todo-plugin"] # other bundled plugins the named ones need at run time
# product = "ideaIC"                # or ideaIU; since-build, until-build for plugin.xml

[java.repositories.jetbrains]
url    = "https://www.jetbrains.com/intellij-repository/releases"
groups = ["com.jetbrains.intellij.*"]

[java.repositories.ij-deps]
url    = "https://packages.jetbrains.team/maven/p/ij/intellij-dependencies"
groups = ["org.jetbrains.intellij.deps.fastutil"]

[java.test-dependencies]
junit = "junit:junit:4.13.2"        # the platform's test bases are JUnit 3 TestCases (Vintage runs them)
```

- **Compiling.** The code compiles against the platform modules `libraries` names, with their
  transitive closure from JetBrains' repository, provided: on the compile classpaths, never on the
  runtime classpath or in the zip.
- **The distribution.** `com.jetbrains.intellij.idea:<product>:<version>` (about 1 GiB) is pinned
  by the lock like any plugin tool (so `jk lock` downloads it once), and unpacked in part (`lib/`,
  `modules/`, `bin/` and the named bundled plugins) when the tests first run. A build that runs no
  test does not unpack it.
- **Tests.** The test JVMs run on the distribution's own jars plus the platform test framework,
  with the distribution's launcher flags from its `product-info.json`, configuration and
  system directories of the run's own (new for each run), logs under
  `target/intellij-sandbox/<version>/`, the module's `plugin.xml` read from the classpath and the
  jars of every bundled plugin the named ones need (the `intellij-test-env` step, cached on the
  table). All of a module's tests run in one JVM, as one IDE. The IDE under test collects and sends
  no usage statistics. The JUnit Platform launcher loads with the tests (the test framework plugs a
  listener into it).
- **The zip.** `target/<name>-<version>.zip` holds `<name>/lib/`: the module's classes as
  `<name>-<version>.jar`, its `META-INF/plugin.xml` stamped with the version and
  `<idea-version since-build … until-build …>`, and the module's runtime dependencies.

Not done: running a sandbox IDE, the plugin verifier, Marketplace publishing.
Kotlin and Groovy sources compile against the provided platform jars as Java does. The bundled
plugins `plugins` names join the test JVMs, not the compile: code that uses a bundled plugin's
classes names that plugin's modules in `libraries` too.

## How it performs

On the old jk's own Java tree (65 members, about 6,000 sources), `jk build -S` compiles and packages
64 members; the next run is a no-op in 0.6–1.6 s (`e2e/BENCH.md`; `TestSelfHostJavaTree`). One
shared `javac` JVM holds about 2–2.7 GiB where a JVM per compile held 10–15 GiB. Kotlin, Scala and
Groovy members beat the Java-only jk on cold builds and edits (`e2e/BENCH.md`), except Scala's
resident memory.

## What is missing

- **Windows: a folder named with letters the system's encoding lacks** (`日本` on a Windows set to
  English). `java` reads its command line and its argument files in that encoding, so jk refuses to run
  tests or start a program from such a folder, or with its home in one, and names the path. Letters the
  encoding has (`Jörg`) work. Use another folder (`JK_HOME` moves jk's), or turn on "Use Unicode UTF-8
  for worldwide language support" in Windows' region settings.
- The member `clients/intellij` of jk's tree (the old jk's own IntelliJ client, a Gradle build)
  does not build.
- Quarkus builds, tests and ships its image (below); `jk native` of a Quarkus or
  Grails application is refused, and there is no dev mode.
- Hibernate's enhancement and JavaFX's module path are carried (above); `jk image` and `jk native` of
  a JavaFX application are refused. Grails and IntelliJ Platform plugins are carried (above): no
  Grails dev mode or GSP precompilation; no sandbox IDE, plugin verifier or Marketplace publishing.
- **Android is not built by this release.** A member with an `[android]` table, `jk import` of a
  Gradle build in which a project Gradle includes applies the Android Gradle Plugin (the refusal
  names the projects; a root's `apply false`, a version catalog entry or a project included only
  when an Android SDK is configured do not count), and `jk android` stop before doing anything
  and say so: build Android modules with Gradle and the Android Gradle Plugin meanwhile. Android is
  planned after the first release.
- Not carried by the plugin bridge (refused or warned): Helidon,
  schema-registry, plugin commands, and what a declared plugin may not do yet
  ([plugins](plugins.md#what-is-missing)). Carried but untested here: avro, openapi, jooq, jaxb, json-schema, asyncapi and
  others. Tested: antlr, protobuf, Spring Boot.
- No kapt (KSP runs), no Dokka, scaladoc or groovydoc, no Kotlin and Groovy in one member. Kotest and
  scalafmt are untested.
- No exact graph facts for Scala.
- Guard tests (`src/guard`) do not run: `jk guard` warns of the members that have some. No guard
  rule reads a jar, a POM, or a coverage or lint report. A coverage rollup is not done.
- `format --check` offline fails with a raw worker error when the formatter's jars are not in the
  store.
- No `jshell`.
- Driving an unmodified Maven or Gradle build (the old "attach mode") is not done.
