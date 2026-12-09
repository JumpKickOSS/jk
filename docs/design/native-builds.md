# Unmodified Maven and Gradle builds through jk

Decided 2026-12-09 (JK-MFTXC). A folder with a `pom.xml` (or a Gradle build) and no `jk.toml`
builds and tests through `jk build` and `jk test` with the project's own Maven or Gradle, unmodified:
nothing is imported and nothing is written into the project but the tool's own outputs. jk gives what
the workbench gives every language at shallow depth: one daemon, keyed actions where that is honest,
test results in jk's shapes, the syntactic graph and anchors. JumpKick Java (`jk import`) is the
upgrade to full depth. Maven is built (`packs/maven`); Gradle is designed here and has its own
ticket.

The Java-only jk had no "attach mode" by that name. It had three related paths: `jk mvn` and
`jk gradle`, which hand the terminal to a provisioned tool and journal Maven runs through an event
spy; a shadow `jk.toml` rendered from the effective POM, so jk's own engine builds a POM in place;
and source dependencies built with their own wrapper. Lessons kept from them: a wrapper's pin is the
project's; stale Surefire XML must not be read as the current run's; a decimal comma appears in
report times; `mvn.cmd` on Windows; a JVM takes `user.home` from the password database, not
`HOME`. Not kept: provisioning Maven over the project's wrapper, and handing over the terminal.

## 1. Where the harness lives

**A pack hosted in jkd, one per tool: `packs/maven`, later `packs/gradle`**, registered in
`cmd/jkd/packs.go` the way `packs/node` is. The packs are Go: they read build files and plan a
process, and no JVM code is needed for that. The Java pack is about jk's own engine at full depth;
mixing a delegate harness into it would couple the two products this note keeps apart.

The core had to learn two neutral things:

- **Native file role `build`**: another tool's build file that a delegate pack drives unmodified.
  It makes a directory with no `jk.toml` a member of its pack, as a marker does. Beside a `jk.toml`
  it makes nothing, because the project chose jk's manifest and the file is what `jk import` read
  (`internal/workspace`, `TestPrimaryPackRule`).
- **`Exec.problems`**: patterns that turn a tool's output lines into located diagnostics, where the
  tool locates them, with a problem the tool repeats in its summary made only once
  (`internal/pack`, `TestExecProblems`). Any delegate pack can use them; npm's `tsc` is next.

Also changed: on a pipe, a tool's own output now shows only when the tool failed or under `-v`, as
on a terminal (`internal/tui`). Before this, a passing npm or Maven run printed its whole log into
CI output.

The JDK is the Java harness's `jdk` toolchain kind, which the Maven pack asks for. jkd's toolchain
service serves it: discovery and the store. Without the Java pack, jkd has no JDK kind and the
build fails loudly naming the request.

## 2. Detection and precedence

| In the directory | Builds with |
|---|---|
| `jk.toml` | JumpKick Java, as today. Its `pom.xml` is only what `jk import` reads. |
| `pom.xml` only | the Maven harness |
| `settings.gradle[.kts]` or `build.gradle[.kts]` only | the Gradle harness (not built) |
| both Maven and Gradle files | The one whose wrapper is present wins (`mvnw` against `gradlew`). With both wrappers or neither, the build is refused, and the error names both files and how to choose (`pack = "maven"` in a `jk.toml`). Until the Gradle pack exists, the Maven pack takes the directory. |

**The tool.** The project's wrapper is its pinned tool and is used as it is: `mvnw` (`mvnw.cmd`
on Windows; `sh mvnw` when a checkout dropped the executable bit). The wrapper fetches its Maven
into the person's `~/.m2/wrapper`. Without a wrapper, jk uses the Maven the person's shell would
run, looking in this order: `mvn` on the client's `PATH`, `MAVEN_HOME`, `M2_HOME`, SDKMAN's
current then newest, mise, asdf, Homebrew, then `/usr/share/maven` and `/opt/maven`. The version
is read from `lib/maven-core-*.jar`, which needs no JVM. **Not built:** a `maven` toolchain kind
with a catalog from Apache's distribution index, verified against each archive's `.sha512`. Until
it exists, a machine with no Maven fails, naming every place jk looked and how to add a wrapper.

**The JDK.** jk asks for the version a version manager's file pins (`.java-version`, `.sdkmanrc`,
`.tool-versions`). Without one, it asks for the Java level the POMs compile for: the highest of
`maven.compiler.release`, `target` and `source`, Spring Boot's `java.version`, and the compiler
plugin's `<release>`, `<target>` and `<source>`. That request is a floor served by the `jdk`
kind, the soft request the project states. The bound JDK is keyed by exact identity. Maven's own
toolchains (`~/.m2/toolchains.xml` with `maven-toolchains-plugin`) still choose per plugin inside
the run; the file is keyed.

## 3. Granularity of actions (measured)

**Decision: (b) one action per Maven invocation for the whole reactor, kept by digest.** Maven
keeps its own incrementality. jk skips an invocation whose inputs and outputs are unchanged, and
replays its test results.

The action's inputs are every file of the reactor except `**/target/**`, version control and IDE
state. Beyond the tree, the key also holds the bound JDK, the Maven version (or the wrapper, whose
properties file is a keyed source), `MAVEN_OPTS`, `MAVEN_ARGS`, and the digests of the user's
`settings.xml` and `toolchains.xml` and of the installed Maven's `conf/settings.xml`.

Outputs per module:

- `target/classes`, `target/test-classes` and the artifact the POM names plainly
  (`<finalName>`, or artifactId-version with the packaging's extension): store `digest`. A hit
  needs them on disk as the pass left them, and jkd never clears them, so Maven updates them in
  place.
- `target/surefire-reports`: store `files`. They are cleared before each run, so no stale report
  is read as the current run's, and they are restored on a hit.

Measured on two projects, offline, warm local repository, JDK temurin-25.0.4.1, Maven 3.9.15,
three alternated pairs each:

| | cold (no `target`, new jk home) | no-op | one-module edit (upstream module) |
|---|---|---|---|
| fixture (2 modules, 3 tests), plain `mvn package` | 1.65–1.67 s | 1.35 s | 1.66–1.68 s |
| fixture, `jk build` | 1.69–1.72 s | under 0.01 s | 1.67–1.68 s |
| xxl-job (6 modules, 168 Java files, Spring Boot fat jars), plain `mvn package` | 6.93–7.05 s | 6.99–7.11 s | 7.02–7.11 s |
| xxl-job, `jk build` | 7.24–7.37 s | 0.01–0.04 s | 7.16–7.28 s |

The fixture ran at load 0.8–1.0 and xxl-job at load 2.6–3.6.

- **Option (a), one action per module and phase:** rejected. A module's own invocation costs a JVM
  start and the reactor's model. On xxl-job, `mvn -pl xxl-job-core package` alone took 3.0 s against
  7.7 s for the whole reactor. An edit to an upstream module re-runs it and every module downstream
  (5 invocations, at least 15 s, against 7 s for one). A module also cannot build alone without
  `-am`, which redoes upstream work, or `install`, which writes the person's `~/.m2`.
- **Option (c), cache nothing:** loses the no-op, which is where jk wins (7 s to 0.01–0.04 s).
- **A deleted `target` reruns Maven; it is not restored.** Restoring would need store `files` on
  every output. That store clears the outputs before each run, which ends Maven's incremental
  compile, and it copies them into jk's cache on every miss: xxl-job's `target` trees are 200 MiB
  in 972 files. A `mvn clean` is rare and costs one Maven run.
- **Losses:** a cold build costs 0.03–0.06 s more on the fixture and 0.3–0.4 s more on xxl-job (the
  daemon's start, the tree's digest, storing the reports). An edit costs about 0.0–0.2 s more.
- **mvnd:** not measured; it is not installed here. A project or person with `mvnd` gets it only as
  their wrapper or `PATH` gives it.

**A pass must never be wrong.** A pass is not kept, and each build runs Maven with an info diagnostic
saying why, when the POMs show any of these:

- a dependency, extension, plugin or parent on a SNAPSHOT or version range that the reactor does not
  build itself: the local repository's copy can change under the same key;
- a plugin that reads what no key holds (buildnumber, git-commit-id, jgitver).

Not seen: what a parent or BOM from outside the reactor declares, and a plugin that reads a file
outside the tree. Maven reads those and jk does not; that limit belongs to this depth, and
`jk test --rerun` and `jk build --force` run Maven regardless.

## 4. Homes and daemons

The tool's own repository is the person's. Maven runs in the client's environment, so it uses
`~/.m2` as `mvn` would, and jk copies nothing into its store. Tests give every home a private
directory under the test's temporary root, and `user.home` too, through `JAVA_TOOL_OPTIONS`.
Maven has no daemon, and jk starts none. Gradle's daemon is Gradle's own: jk starts builds through
the wrapper and never manages the daemon. Orchestrating Gradle's internals is an anti-goal.

## 5. Tests

- **Running them:** `jk build` and `jk test` plan the same action, `mvn package` with Surefire's
  tests in it, so either verb after the other is a no-op. A build without tests is
  `package -DskipTests`, under its own key.
- **Results:** Surefire's `TEST-*.xml` files become jk's results, one container per class under the
  module's artifactId. A failure is located at the test class's own stack frame. A test that passed
  on Surefire's rerun counts as a pass on a later attempt.
- **Selection** (`jk test -S`) runs `mvn test` with Surefire's own flags:
  - a class or pattern goes to `-Dtest=` as written;
  - `<class>#<case>` and `--case` become `-Dtest=<class>#<case>`;
  - a module directory becomes `-pl <module> -am`, with that module's test classes as `-Dtest`, so
    the modules `-am` adds are built but not tested;
  - a test source path becomes its class.
- **Refused loudly:** suites, tags and the guard; Maven has no such selection.
- **Not built:** Failsafe (`verify`, an `integration` suite), and the Gradle side: XML reports from
  `build/test-results`, selection through `--tests`.
- **`jk test <path>` inside a module directory:** that directory is a project of its own (its
  `pom.xml`) and builds the way `cd module && mvn` does. **Not built:** climbing to the reactor that
  lists the module, so jk runs `-pl <module> -am` from the reactor root instead. It needs the core
  to let a pack name an enclosing native root, the way Cargo and Gradle find theirs.

## 6. Graph

The syntactic tier from tree-sitter covers the reactor's Java and Kotlin sources today, as for any
member, with `target` skipped. Answers state their tier. An exact tier would take the compiler's own
facts from the run Maven already does: a javac plugin added through `-Dmaven.compiler...` flags or a
Maven extension (`-Dmaven.ext.class.path`) writing the `jk:graph` report. Not now.

## 7. Output

A passing build prints the settle line alone in all three modes, and Maven's log goes to the details
transcript and `-O jsonl` (`TestMavenReactor`). An info diagnostic names the Maven and JDK that ran,
visible to agents, and to a person under `-v`. On failure:

- **Compile errors** are located where javac and kotlinc locate them, through `Exec.problems`: a
  person sees `core/src/main/java/…/Broken.java:3:24: error: …`, once.
- **Test failures** show as jk's test failure blocks.
- **Not built:** locating other mojo failures (enforcer, a plugin's own error). Such a failure says
  "exited with code 1: last output: …", which ends in Maven's help links. A Maven event spy, as the
  Java-only jk had, would name the failed mojo and module.

## 8. Refused loudly

- **Android** (packaging `apk`, `aar`, `aab`, or `android-maven-plugin`), as decided for 0.70.0.
- **`jk run`** until a main is evident: `exec:java` and `spring-boot:run` are plugin-specific.
- **Every verb but build, test and compile**, each naming `jk import` for JumpKick Java.

## Gradle (designed, not built)

`packs/gradle`, built by the Gradle wrapper (`gradlew`, `gradlew.bat`), else `gradle` on `PATH`,
SDKMAN or mise.

- **Actions:** one action per invocation:
  - `build` runs `gradlew build`;
  - selected tests run `gradlew test --tests <pattern>`, with `:<project>:test` for a project
    directory.
- **Always passed:** `--console=plain` and `--no-scan`. Running a project's Gradle can publish a
  build scan (Develocity), so the pack also reads `settings.gradle*` for the Develocity plugin and
  refuses to start a build that would publish one, unless the person's environment opts in.
- **Outputs:** `build/` kept by digest and `build/test-results/test` by files. Gradle's own
  up-to-date checks and build cache stay Gradle's.
- **Inputs:** the tree minus `build/` and `.gradle/`, the wrapper's properties, `gradle.properties`
  (project and the person's `~/.gradle`), and `GRADLE_OPTS`.
- **Uncacheable:** dynamic versions (`+`, `latest.release`) and SNAPSHOTs from outside the build,
  read syntactically from the build scripts and the version catalog.
- **Daemon:** Gradle's own, as Gradle runs it.
