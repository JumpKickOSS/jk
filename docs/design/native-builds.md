# Unmodified Maven and Gradle builds through jk

Decided 2026-12-09 (JK-MFTXC). A folder with a `pom.xml` (or a Gradle build) and no `jk.toml`
builds and tests through `jk build` and `jk test` with the project's own Maven or Gradle, unmodified:
nothing is imported and nothing is written into the project but the tool's own outputs. jk gives what
the workbench gives every language at shallow depth: one daemon, keyed actions where that is honest,
test results in jk's shapes, the syntactic graph and anchors. JumpKick Java (`jk import`) is the
upgrade to full depth. Maven (`packs/maven`) and Gradle (`packs/gradle`) are built.

The Java-only jk had no "attach mode" by that name. It had three related paths: `jk mvn` and
`jk gradle`, which hand the terminal to a provisioned tool and journal Maven runs through an event
spy; a shadow `jk.toml` rendered from the effective POM, so jk's own engine builds a POM in place;
and source dependencies built with their own wrapper. Lessons kept from them: a wrapper's pin is the
project's; stale Surefire XML must not be read as the current run's; a decimal comma appears in
report times; `mvn.cmd` on Windows; a JVM takes `user.home` from the password database, not
`HOME`. Not kept: provisioning Maven over the project's wrapper, and handing over the terminal.

## 1. Where the harness lives

**A pack hosted in jkd, one per tool: `packs/maven` and `packs/gradle`**, registered in
`internal/daemoncmd/packs.go` the way `packs/node` is. The packs are Go: they read build files and plan a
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
| `settings.gradle[.kts]` or `build.gradle[.kts]` only | the Gradle harness |
| both Maven and Gradle files | The one whose wrapper is present wins (`mvnw` against `gradlew`, role `wrapper`). With both wrappers or neither, the build is refused, and the error names both files and how to choose (`pack = "maven"` in a `jk.toml`). `jk import` is never stopped by this rule, since the `jk.toml` it writes is the choice: it imports the file it is given (`jk import pom.xml`) whatever else is there; given none, the file of the tool whose wrapper is there, and with both wrappers or neither it names the files to choose from (`internal/pipeline`, `TestImportBesideSeveralBuildTools`). |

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
  is read as the current run's, and they are restored on a hit. Surefire keeps no up-to-date state
  (it runs every test it reaches), so clearing costs Maven nothing; Gradle's reports are kept in
  place instead (below).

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
- a plugin that reads what no key holds (buildnumber, git-commit-id, jgitver);
- a parent POM that a `relativePath` takes from outside the build's root: no input names it.

Not seen: what a parent or BOM from a repository declares, and a plugin that reads a file
outside the tree. Maven reads those and jk does not; that limit belongs to this depth, and
`jk test --rerun` and `jk build --force` run Maven regardless.

## 4. Homes and daemons

The tool's own repository is the person's. Maven runs in the client's environment, so it uses
`~/.m2` as `mvn` would, and jk copies nothing into its store. One thing differs: when the client's
`HOME` is not the account's home, the tool's JVM is told it (`MAVEN_OPTS=-Duser.home=…` unless the
client sets `MAVEN_OPTS`; `-Duser.home=…` on Gradle's command line), so `~/.m2` is one directory for
the build's key, the tool and `mavenLocal()`. Tests give every home a private directory under the
test's temporary root.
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
- **Not built:** Failsafe (`verify`, an `integration` suite). Gradle's side is in "Gradle (built)".
- **A verb inside a module directory** builds the reactor the module belongs to: an aggregator
  POM (one with `<modules>`) is a native workspace file (role `workspace`, `Contains: <modules>`)
  whose one member is the reactor at its root, so the climb from `core/` finds the nearest
  aggregator above it and the pass is the root's own (a no-op after a build at the root). A module
  is never built against a stale copy of its siblings in the local repository, as `cd module &&
  mvn` would. **Not built:** narrowing that run to `-pl <module> -am` (the module's own tests),
  which needs the plan to learn the directory the verb ran in; and a nested aggregator's outer
  reactor (the nearest aggregator wins).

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

## Gradle (built)

Built 2026-12-09 (JK-WDCSX): `packs/gradle`, hosted in jkd beside `packs/maven`. The two share
what both need, moved out of the Maven pack rather than copied: `packsdk/junit` reads JUnit XML (the
node pack uses it too), and `packs/jvmtool` finds a JVM tool (wrapper, `PATH`, its home variables,
SDKMAN, mise, asdf, Homebrew, the distribution's directories), reads the JDK a version manager pins
and locates a failure at a test class's own stack frame.

**Detection.** `settings.gradle[.kts]` and `build.gradle[.kts]` have the role `build`. A directory
whose only build file is a project's `build.gradle` inside a build is a project of its own, as
`cd app && gradle build` would make it; jk reads the settings script it climbs to for the project
list, and the pass is not kept, since the build's other projects are not keyed (Maven's reactor
root is found from a module directory; Gradle's build root is not). The core gained one neutral role,
**`wrapper`** (`gradlew`, `gradlew.bat`, `mvnw`, `mvnw.cmd`): it makes nothing by itself, and
decides between build files of several tools in one directory. The pack with a wrapper there wins;
with both wrappers, or neither, the build is refused naming the files and the remedy whole:

    build files of several tools and no wrapper of any: settings.gradle (gradle), pom.xml (maven);
    add a jk.toml with pack = "gradle" (or "maven") to choose the one that builds it, or add that
    tool's wrapper

A `jk.toml` with `pack = "gradle"` and no `name` is enough to choose (`internal/workspace`,
`TestPrimaryPackRule`, `TestBuildToolsRefused`).

**The tool.** `gradlew` (`gradlew.bat` on Windows; `sh gradlew` when the executable bit is gone),
else `gradle` on `PATH`, `GRADLE_HOME`, SDKMAN, mise, asdf, Homebrew, `/usr/share/gradle`,
`/opt/gradle`; an installed Gradle's version is read from `lib/gradle-launcher-*.jar`. The wrapper
fetches its Gradle into the person's `GRADLE_USER_HOME` as it always does. **The JDK** is the pin
of `.java-version`, `.sdkmanrc` or `.tool-versions`, else the highest level the scripts compile for
(`options.release`, `sourceCompatibility`/`targetCompatibility`, `JavaVersion.VERSION_n`,
`JavaLanguageVersion.of(n)`, `jvmToolchain(n)`), at least 17 when the wrapper's Gradle is 9 or later
(Gradle 9 needs it to run). Gradle's own Java toolchains still choose per task inside the run.

**One action per invocation**, kept by digest, as for Maven:

- `jk build` and `jk test` run `gradle build`; `jk build --skip-tests` runs `build -x test`;
  `jk compile` runs `classes`. Always `--console=plain --no-scan --continue`, and `--offline` under
  `jk build --offline` (not keyed).
- **Selection** runs only test tasks, with Gradle's own filters: a class, pattern or
  `<class>#<case>` goes to `--tests` on the test task of the project whose test sources hold the
  class (Gradle fails a test task whose filter matches nothing), or to every project's `test` when
  none is found; a project directory is `:<project>:test`; a test source path is its class. Suites,
  tags and the guard are refused.
- **Inputs:** the tree but every project's `build/`, `.gradle/`, `.kotlin/`, version control and
  IDE state; `GRADLE_OPTS`; the tool's identity (the wrapper's properties are in the tree); the
  person's `gradle.properties`, `init.gradle[.kts]` and `init.d`, and the installed Gradle's
  `init.d`, by content.
- **Outputs** per project, all optional: `build/classes`, `build/resources`, `build/libs` and
  `build/distributions` kept by digest, which jkd never clears, so Gradle's own up-to-date checks
  and build cache work as they would; not the whole `build/`, whose `tmp/` and reports change on
  every run and would make every pass look tampered with. `build/test-results/test` holds the
  reports, store `files`, kept in place (`Report.kept`, JK-QRDJS): jkd does not clear them before
  a run, so Gradle keeps a test task whose inputs did not move up to date, as it does alone. After
  the run jkd keeps what the run wrote, or all of a project's reports when Gradle printed `> Task
  :<project>:test UP-TO-DATE` (or `FROM-CACHE`); those results are reported as replayed from when
  Gradle wrote them. Every other report there is removed before it is read or stored, so a report
  of an earlier run is never this one's (a compile error leaves the test task unrun and its old
  reports in place). `jk test --rerun` and `jk build --force` clear them, so Gradle runs the tests.
- **Uncacheable** (each build runs Gradle, with an info diagnostic saying why): a dynamic version
  (`+`, `latest.*`, a range, a SNAPSHOT) in a script or in `gradle/libs.versions.toml`, a plugin
  that reads the Git repository (`com.palantir.git-version`, grgit, reckon, axion-release,
  gradle-git-properties, git-versioning, `net.nemerosa.versioning`), and a project directory below
  the build's root.
- **Daemon:** Gradle's own. jk starts Gradle; the daemon Gradle starts detaches from the action's
  process group, outlives it and serves the next build (measured below: warm Gradle under 1 s).
  `org.gradle.daemon=false` in the project is honoured, as Gradle honours it.
- **Results:** JUnit XML from `build/test-results/test`, one container per class under the
  project's name, a case named as written (`greetsByName`, not Gradle's `greetsByName()`), a
  failure located at the test class's frame (Gradle's `app//` class-loader prefix read past).
- **Compile errors** are located through `Exec.problems` in javac's, kotlinc's and groovyc's words:
  `core/src/main/java/com/acme/core/Broken.java:3: error: illegal start of expression`.

**Refused loudly,** each before Gradle starts, naming the file:

- **A build that can publish a build scan:** a settings or build script that applies
  `com.gradle.develocity`, `com.gradle.enterprise`, `com.gradle.build-scan` or the common custom
  user data plugin. `JK_GRADLE_BUILD_SCAN=1` in the person's environment lets the build publish as
  it is configured (and drops `--no-scan`).
- **Android:** the Android Gradle Plugin's ids (`com.android.application`, `library`, `test`,
  `dynamic-feature`, `asset-pack`, `kotlin.multiplatform.library`) or its artifact on a script's
  class path.
- **`jk run`** and every verb but build, test and compile, naming `jk import`.

**Measured** on `e2e/testdata/gradlebuild` (2 projects, `core` and `app`, 3 tests; the e2e
fixture), offline, JDK temurin-25.0.4.1, Gradle 9.7.1 through the wrapper, every home private, five
alternated pairs (jk, Gradle, jk, Gradle …), each run's success read before its time was kept,
under `flock /var/tmp/jkd-heavy.lock` at load 0.7–2.4 (`uptime` 0.68 before):

| | cold (no `build/` or `.gradle/`, a new jk home, Gradle's daemon stopped) | no-op | comment edit in `core` | code edit in `core` |
|---|---|---|---|---|
| `./gradlew --offline --console=plain build` | 3.61–3.76 s | 0.40–0.44 s | 0.40–0.41 s | 0.98–0.99 s |
| `jk build --offline` | 3.64–3.77 s | 0.01 s | 1.00–1.02 s | 0.99–1.01 s |

With the reports kept in place (2026-12-10, JK-QRDJS; `./gradlew --offline --console=plain test`
against `jk test --offline`, five alternated triples with the branch's base, load 1.8–2.0, `e2e/BENCH.md`):

| | no-op | comment edit in `core` | body edit in `core` |
|---|---|---|---|
| `./gradlew … test` | 0.35–0.36 s | 0.38–0.47 s | 0.93–0.97 s |
| `jk test --offline`, before | 0.01 s | 0.94–1.00 s | 0.95–1.03 s |
| `jk test --offline`, kept reports | 0.01 s | 0.39–0.40 s | 0.94–0.97 s |

- **No-op:** jk wins, 0.01 s against Gradle's 0.40 s: Gradle's daemon is warm in both arms, and
  Gradle still configures the build and checks every task.
- **Cold** and a **code edit** are even (within 0.05 s).
- **A comment edit is even** (0.39–0.40 s against Gradle's 0.38–0.47 s; it was a loss of 0.6 s).
  The source changed, so jk runs Gradle; Gradle recompiles `core`, finds its class files unchanged
  and keeps every test task up to date, and jk reads the reports Gradle kept. Before, jk cleared
  the reports before the run, so Gradle ran both projects' tests again. An edit that changes a
  class runs the tests in both arms.

**Not built:** a `gradle` toolchain kind (a machine with neither wrapper nor Gradle fails naming
where jk looked and `gradle wrapper`); climbing from a project directory to the build's root
(JK-X2YXF); Gradle Java toolchain provisioning offline (a build whose toolchain JDK is missing asks
the network as Gradle does); composite builds (`includeBuild`) beyond reading
the files of the ones in the tree as tree inputs; `jk run`; the exact graph tier.

**Outside the build's root** nothing is keyed, so a pass of a build that reads there is not kept
(`gradle:uncacheable` names the script and the path): an included build, a script applied `from`, a
`projectDir`, `includeFlat`, or any `../` path in a script that leads out, a URL applied from, and one of
the first three whose path the script computes. A variable the scripts read themselves
(`System.getenv`) is not seen.
