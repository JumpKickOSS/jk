# JumpKick Java

JumpKick Java is the build tool for the JVM: Java, Kotlin, Groovy and Scala. It compiles
incrementally, caches every action, selects tests, manages toolchains, locks dependencies, and
packages and publishes. For Java it is the native tool the workbench's harness drives, the way
Cargo is for Rust. It runs inside the same daemon as the workbench, so a Java build and the code
graph share one process, one cache and one memory budget.

In the code it is the Java *pack*: `packs/java` here (`pack.json`, `describe.json`, `lib/`), and a
JVM host with worker pools whose Java code is the old jk's own compiler, test runner and packaging,
in the old repository's module `server/pack-host` (branch `wip/pack-host`). See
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
commons-lang3 = "3.21.0"

[java.test-dependencies]
junit-jupiter = "6.1.3"
```

There, `jk --help` adds a "JumpKick Java commands" section: install, publish, native, docs,
assemble, image, release, audit, deny, deps, why, outdated, add, remove, update, lock, export,
repo, ide, vscode, sync, bsp (`packs/java/pack.json` `verbs`; `cmd/jk/harness.go`).

`jk new` (alias `create`) and `jk init` make a project from a template (`jk template list`).
`jk import` writes `jk.toml` from a Maven or Gradle build.

A Maven build is read as Maven on one JDK would read it, and the import says which ("evaluated as
JDK 21 (…)", first in its report, with the profiles that JDK, the OS or a property activated): the
runtime the project names (`.sdkmanrc`'s `java=`, `.java-version`, `.tool-versions`), else the
oldest long-term-support line at or above every compiler level and enforcer `requireJavaVersion`
its modules declare (a module a `<toolchains>` JDK compiles does not count) and 17. Never the JDK the
import itself runs on, nor what this machine has installed, so a re-import of the same tree reads
the same build. `<jdk>` profile activations, `${java.version}` and `${java.specification.version}`
see that JDK: assertj's `(,24)` integration modules are members, as under Maven on 21. To read the
build as another JDK, put a `.java-version` at its root.

## The everyday verbs

| Verb | What |
|---|---|
| `jk build` (`-S` skips tests) | Compile, test and package the workspace or `-m` members |
| `jk test` | Build and run the tests ([tests.md](tests.md)) |
| `jk run` | Build, then start `[java.application] main` on the member's JDK |
| `jk format [--check]` | Format Java and Kotlin (ktfmt) with jk's formatter; `--style` picks a style |
| `jk guard` | The house rules in `jk-guards.toml`, over the compiled classes |
| `jk audit`, `jk deny` | The locked dependencies against advisories (OSV), and against the licence and source policy in `[java.deny]` |
| `jk ide`, `jk vscode`, `jk sync`, `jk bsp` | IDE project files, a synced lock with every jar on disk, a Build Server Protocol server |
| `jk export maven\|gradle\|bom` | Write the project in another build tool's format |

Dependencies: [dependencies.md](dependencies.md). Packaging: [packaging.md](packaging.md). Build plugins and
`jk trust plugin`: [plugins.md](plugins.md). The
manifest: [manifest.md](manifest.md).

## Toolchains

The harness's JVM host runs on JDK 25 or newer, which jkd finds on the machine or in its store.
`[java] version = N` is the language level (`--release N`); the newest JDK compiles for older
levels. Tests run on a JDK of their own line, or `[java.test] jdk` ([tests.md](tests.md)). `jk toolchain list|install|ensure|home|pin|uninstall|verify`
manages installs; `jk jdk …` is the same with the kind filled in.

## Quarkus

A member with a `[java.quarkus]` table is a Quarkus application (jk 0.60.0's flat `[quarkus]`
table is the same table; `jk-manifest-rewrite` and `jk import` of a Quarkus POM write it):

```toml
[java.quarkus]
version = "3.40.1.1"   # the platform BOM: io.quarkus extensions below are versionless
# package = "uber-jar" # one runner jar instead of the fast-jar tree (untested)
```

`jk build` compiles, runs Quarkus's own augmentation (`quarkus-augment`, after the compile, cached
on the classes and the locked closure) and lays out the fast-jar tree at `target/quarkus-app/`
(`java -jar target/quarkus-app/quarkus-run.jar`). The extensions' build-time closure is Quarkus's
to decide; jk asks Quarkus's resolver for it when it locks and pins every file in the lock, so an
offline build has it. `jk test` runs `@QuarkusTest` classes in one test JVM from the application
model the `quarkus-test-model` step writes. `jk image` ships the `quarkus-app/` tree. Quarkus's
build analytics are off in every step and test JVM. Not done: `jk native` (Quarkus computes its
own native-image arguments; refused), dev mode.

## Hibernate

`[java.hibernate]` runs Hibernate's build-time bytecode enhancement (jk 0.60.0's flat `[hibernate]`
table is the same table; `jk-manifest-rewrite` writes it):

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
member, the code graph and the IDE model read the classes as javac wrote them. `jk compile` does not
enhance.

## JavaFX

`[java.javafx]` puts the OpenJFX modules on the module path of the test JVMs and of `jk run`, as
`javafx-maven-plugin` and the `org.openjfx.javafxplugin` Gradle plugin do (jk 0.60.0's flat
`[javafx]` table is the same table):

```toml
[java.javafx]
modules = ["javafx.controls", "javafx.fxml"]   # passed as --add-modules (the default)

[java.dependencies]
javafx-controls = { group = "org.openjfx", version = "27.0.1" }
javafx-fxml     = { group = "org.openjfx", version = "27.0.1" }
```

The OpenJFX jars are ordinary dependencies. OpenJFX publishes a native jar per platform, and the
lock pins the jar of the machine that locked (`linux`, `linux-aarch64`, `mac`, `mac-aarch64` or
`win`). A lock is therefore per platform, as under jk 0.60.0; keep it out of version control. Every
runtime jar that declares a `javafx.*` module joins the module path. `jk run` starts the program
with the launch layout's `target/launch/modules/` as its module path. Tests that touch the UI need
a display or a headless toolkit of the project's own. Refused: `jk image` and `jk native` of a
JavaFX application, which would start it without the module path.

## How it performs

On the old jk's own Java tree (65 members, about 6,000 sources), `jk build -S` compiles and packages
64 members; the next run is a no-op in 0.6–1.6 s (`e2e/BENCH.md`; `TestSelfHostJavaTree`). One
shared `javac` JVM holds about 2–2.7 GiB where a JVM per compile held 10–15 GiB. Kotlin, Scala and
Groovy members beat the Java-only jk on cold builds and edits in `TestBenchLangs*`, except Scala's
resident memory.

## What is missing

- **Not installable yet.** The harness is built by `packs/java/assemble.sh` from the old repository
  and does not ship in any release.
- The member `clients/intellij` of jk's tree does not build: `[java.intellij]` is not supported.
- Quarkus builds, tests and ships its image (below); `jk native` of a Quarkus application is refused
  and there is no dev mode.
- Hibernate's enhancement and JavaFX's module path are carried (above); `jk image` and `jk native` of
  a JavaFX application are refused.
- Not carried by the plugin bridge (refused or warned): Helidon, Grails, Android, IntelliJ, lint,
  schema-registry, third-party `[plugins]` and plugin commands. Carried but untested here: avro, openapi, jooq, jaxb, json-schema, asyncapi and
  others. Tested: antlr, protobuf, Spring Boot.
- No KSP or kapt (so `kotlin/micronaut/hello` fails its test), no Dokka, scaladoc or groovydoc,
  no Kotlin and Groovy in one member. Spock, Kotest and scalafmt are untested.
- No exact graph facts for Kotlin, Groovy or Scala.
- Lint (PMD, SpotBugs), guard `src/guard` suites and the output lane, and a coverage rollup are not
  done. `jk dev` is absent.
- `format --check` offline fails with a raw worker error when the formatter's jars are not in the
  store.
- No `jkx` / `jk tool`, `jk trust`, `jk auth`, `jshell`, `mvn`/`gradle` passthrough, git or path
  dependencies.
- Driving an unmodified Maven or Gradle build (the old "attach mode") is not done.
