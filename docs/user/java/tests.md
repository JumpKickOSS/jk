# Tests

`jk test` (MCP `build()`) builds and runs the default suite: every tag a `[test.suites.*]` claims
is left out. Each suite runs in JVMs of its own on the member's JDK, with jk's test runner and its
sandbox (private homes under the jk home, `[test] env`, `[java.test] jvm-args` and system
properties).

A test JVM writes its standard output and error in UTF-8, which jk reads, on Windows too. The default charset
is not changed. `-Dstdout.encoding=…` in `jvm-args` (`-Dsun.stdout.encoding=…` on JDK 17) sets another.

## The test framework

A module with no test framework of its own gets JUnit Jupiter: `jk lock` adds `junit-jupiter`, at the
version the module's platforms manage or else the latest, and pins it. It stays while the test
dependencies bring no framework, so `jk add mockito-core --test` changes no test. It goes once one of
them, or anything they need, is Jupiter, TestNG or another JUnit Platform engine (Spock, Kotest,
`spring-boot-starter-test`), or `junit:junit` is declared: that framework and its version are then the
module's.

Jupiter tests need Jupiter 5.8 (JUnit Platform 1.8) or later, which Spring Boot manages from 2.6 on. With
Boot 2.5 or older, or an older Jupiter of your own, the module builds and runs, and `jk test` stops before it
compiles anything and says what to write: `junit-jupiter = "5.8.2"` in `[java.test-dependencies]`. `jk import` says it too.

JUnit 4 and TestNG have no engine of their own, so `jk lock` adds it (Vintage, `testng-engine`) from what
the test class path holds: a declared `junit:junit` or `testng`, kotlin-test's library for one
(`kotlin-test-junit`, `kotlin-test-testng`), any `junit:junit` that a library brings, as Surefire
3.6 does (guava-testlib's suites are JUnit 3's), and a TestNG that one brings where nothing brings Jupiter or
another engine. JUnit 3 classes and Spock 1 run on Vintage too. Where only a library brings JUnit 4
(Testcontainers does) and nothing else does, the module has Jupiter and Vintage both. A JUnit 4 older than
4.12 gets no engine where your main dependencies bring it (`json-simple` does) or a managed version holds it:
Vintage refuses it. Your other tests run; JUnit 4 tests, if there are any, are named (`java:junit4-unrun`).

`org.jetbrains.kotlin:kotlin-test` in the test dependencies gets the library of the module's framework
(`kotlin-test-junit5`, `-junit` or `-testng`), as the Kotlin Gradle plugin adds it.

The tests run on one JUnit release: Jupiter, Vintage, the Platform and its launcher are locked at
versions released together, since those of different releases often fail to run any test. The release
is that of the Jupiter you declare, or a BOM manages, for the tests (the engine's version, where your
`[java.managed-dependencies]` hold it at another than the BOM); with neither, the newest any test
library asks for (`archunit-junit5` asks for the Platform alone). If the main dependencies hold a newer one, or
declare one, it is that. A declared version of another release does not stay, and `jk lock` says so.

## Selecting tests

| Shell | MCP | What |
|---|---|---|
| `-S C` / `-S C#m` (repeatable, comma-separated) | `build(tests=["C"])` / `["C#m"]` | A container (package, class, file), or one case of it |
| `--case m` | | Cases of this name in every selected container |
| `-s integration` | `build(suites=["integration"])` | A named suite instead of the default |
| `-A`, `--all-suites` | | Every suite |
| `-I tag` / `-E tag` | `include_tags` / `exclude_tags` | Only, or leave out, tests with a tag |
| `-m a,b` | `members` | Only these members |
| `-X`, `--exclusive` | | Only the `-m` members' tests run; the members they need are only built |
| `--rerun` | | Run the tests again when nothing changed; builds stay cached |
| `--quarantined` | | Only the tests held in quarantine |

A container is a class or a package: a qualified name (`com.acme.FooTest`) is that class, a dotted
name that is a package (`com.acme`) is that package's own top-level test classes, not its
subpackages' (`com.acme.*` takes those too: `*` stands for any run of characters, dots included),
and a bare name (`FooTest`) is that simple name in any package. A source file is not a Java
selector.

A selection looks only in the suites the run is of: the default one, or those `-s`, `-A` or `-g`
choose. The call a red run gives to rerun its failed tests names that run's suites
(`jk test -s integration -S …`).

Each invocation of a parameterised, repeated or dynamic test is a case of its own, named by its display
name. Invocations with one name are numbered in their order: `same`, `same (2)`, `same (3)` (jk numbers
equal titles so in every report it reads). A selection reaches the method, never one invocation:
`-S C#m` runs them all, and the call a red run gives for a failed invocation says so. A Spock feature
is selected by its title: `-S 'C#sum of #x'`.

A selection holds for every engine, Jupiter, Vintage, TestNG, Spock and Kotest among them. A Kotest
spec's tests have no methods to select, so `-S C#m` runs the whole spec, and the call a red run gives
names the spec. An engine that runs more than the selection names is a warning that says what ran
(`java:selection-ignored`).

Note that `-S` means *select* on `jk test` and *skip tests* on `jk build`, `install` and
`publish`. With `-S` on those verbs the test sources are not compiled, so a change that breaks
test code shows at the next `jk test` or plain `jk build`.

The selection reaches the harness in the plan request. An unknown class, suite or profile is a plan
error. If a selection is set that the harness does not report applying, the job fails and says so
instead of running every test (`PlanResult.appliedTests`). A selection that matches no test fails
too: a container no member holds before anything runs (in the packs that say which they found), and
a selection under which no test case ran after the run (`-S`, `--case`, `-I`, `-s`), naming the selection, rather
than come back green with nothing tested.

## Suites, and what a plain run leaves to them

A suite is a directory of tests (`src/e2e/java`) or a table that claims some of the others by tag or
class (`[test.suites.<name>] tags`, `[java.test.suites.<name>] classes`). Plain `jk test` runs what no
suite claims.

The directories are `src/<suite>/java`, and `kotlin`, `groovy` and `scala` beside it, which compile as the default
suite's do (`<suite>/src` in the simple layout). A suite's name is letters, digits, `-` and `_`, a letter first, as
the directory is written: `src/integrationTest/java` is `jk test -s integrationTest`. `main`, `test`, `fixtures`,
`testFixtures` and `guard` are taken, in any case, and two names that differ in case alone are an error, since macOS and Windows
hold them for one folder. A folder that `jk.toml` names as sources (`extra-src`, `fixtures`, `[java.multi-release]`) is
that and no suite. Tests in a folder of `src` that is neither are a warning (`java:not-compiled`), since nothing runs them.
Gradle's `src/testFixtures` is compiled once `[java.test] fixtures = "src/testFixtures/java"` names it, and a
warning says so until then. Android's instrumented tests (`src/androidTest`, `src/androidTestDebug`) need a device or
an emulator: jk neither compiles nor runs them, and says so under `-v` and to agents.

One suite is built in: `integration` claims every test tagged `integration`
(`@Tag("integration")`, or TestNG's `groups = "integration"`), with no table for it.

A run that leaves tests to a suite says how many and what runs them, on the terminal, in plain output,
in `jk-results.md`, under `-O jsonl` (`suitesLeft` of the outcome) and over MCP:

```
suite not run: integration (102 tests): jk test -s integration
```

A suite that claims whole classes is counted in classes, one whose sources the run did not compile is
named without a count. A run of suites you name (`-s`, `-A`) says nothing: you chose.

To run such tests with all others, take the suite's tag away; the suite then holds only its directory
and the classes it names:

```toml
[test.suites.integration]
tags = []
```

`jk import` writes that for each module with tests tagged `integration`, because Maven and Gradle run
them with the rest. A build that leaves the tag out itself (Surefire's `<excludedGroups>`, Gradle's
`excludeTags` or `excludeGroups`) keeps the suite, and any other tag it leaves out becomes a suite of
that name.

## Which classes are tests

By default every top-level class of the test sources an engine finds tests in runs, whatever its name; a
static nested class does not run as a class of its own (Surefire's default `**/*$*` exclude), and a warning
names it. One that says `@Nested` does run (a Kotlin `@Nested class` without `inner` is one), as under
Gradle; Surefire leaves it out, and JUnit 5.13.0 alone refuses it. TestNG runs a nested class with its outer one.
Gradle runs the static ones too, so `jk import` of a Gradle build writes `nested-classes = true` in every module
with tests. A build that says otherwise says it in `[java.test]`, which `jk import` writes
from Surefire's `<includes>`/`<excludes>` and Gradle's test task `include`/`exclude`:

| Key | What |
|---|---|
| `include-classes = ["*Test"]` | Only classes these patterns name run (no key: every class) |
| `exclude-classes = ["*PerformanceTest"]` | These classes, and their nested ones, never run |
| `nested-classes = true` | Nested classes run as classes of their own (Gradle; Surefire with `<excludes>` of the POM's own, an empty one too) |
| `on-jar = true` | The tests read the member's jar in place of its classes (Gradle with `java-test-fixtures`) |

A class pattern is the `-S` syntax (a dotted name is qualified, a bare one any package's, `*` any
run of characters) or `regex:<regex>`, a Java regex over the whole binary name
(`com.acme.Outer$1`), which is what a Surefire `%regex[...]` becomes. `include-classes` narrows
every suite: the import adds a Failsafe suite's patterns to it. What the jar leaves out
(`[java.jar] exclude`, globs over entry paths, Gradle's `jar { exclude(...) }`) is out of the tests'
view only with `on-jar`.

## An agent on the test JVM

`jvm-args = ["-javaagent:${jar:org.jmockit:jmockit}"]` in `[java.test]` starts the tests with the jar of
that package, at the version on their classpath: `${jar:group:artifact}` is its path in any `jvm-args` or
`system-properties` value of the tests. The package has to be on their runtime classpath. `jk import`
writes it for a Surefire `<argLine>` that names a dependency's jar in the local repository or as
`${group:artifact:jar}`, and `classes-per-jvm = 1` beside it when the agent is JMockit's, whose mocks
would otherwise reach the next class in the JVM. An IDE's own test run gets no argument that names a jar.

## Flaky tests

`jk flaky` lists the tests that failed and then passed with nothing changed: on the rerun in the same
step, or in a later run of the same inputs. A test that a change broke and another fixed is not
flaky.

## Fixtures

`src/fixtures/java` and `src/fixtures/resources` hold what a member's tests share with other
members' tests: a sibling reads them with `{ workspace = true, fixtures = true }`. Another root is
named by `[java.test] fixtures = "src/testFixtures/java"`; the `resources` directory beside it is
its own. `fixtures = false` turns them off. A root that is named and is not there is a warning.

## Test JVMs

A suite's classes share test JVMs (as many as the machine's cores and the recorded walls say).
`[java.test] classes-per-jvm = 1` runs each class in a fresh JVM, as Surefire's `reuseForks = false`
(which `jk import` maps to it): a suite whose `jvm-args` size the heap for one class at a time
(commons-io's `-Xmx25M`) needs it; a JVM per class costs a JVM start per class.

**Which JDK.** A member's annotation processors run inside the compiler, on the JDK it runs on (jk's
own, 25 or newer), whatever JDK `[java] jdk` names, `required` or not: each must support that JDK
(Lombok 1.18.42 supports 25, 1.18.36 does not). One that fails to start fails every build, by name.
A member's tests run on an installed JDK of their own line (their level, never below
17), else the nearest newer one. `[java] jdk = { version = "24" }` raises that line (a suggestion;
`required = true` makes it exactly that line, downloaded when absent). `[java.test] jdk = 21` names
the tests' line apart from the `jdk` table, softly: the table then speaks for the compile alone.
`jk import` writes it from Surefire's `<jdkToolchain>` where a `<toolchains>` JDK compiles the
module (guava: compiled for 24, tested on the JDK Maven runs on), and from a Gradle toolchain or a test
task's `javaLauncher` whose release is not the module's level. `[java.test] jdk = { version =
"17", through = "21", required = true }` holds the tests to lines 17 to 21 (`through` left out: 17
exactly): an installed JDK in the range, else one downloaded, never one outside it. `jk import`
writes that when it folds in a Maven profile activated by a `<jdk>` range (commons-text's
`java-11-21`), and says so in its report: outside the range Maven reads another build. A JDK older
than the line is never taken; when none at or above it (or none in the range) can be had, the plan
says so as an error naming the command that installs one.

The test JVMs of a suite share the member's directory as their working directory (a test may read
`src/test/resources` by a relative path), so two classes that write the same relative file
(`target/out.txt`) can race when two JVMs run them at once; Surefire's single fork never does. When
a suite split over several JVMs has failures, its failing classes (at most five) run once more in
one JVM, with no other running, in the same step. A class that passes then is reported passed, and
always said: a warning `java:test-run-apart` names it ("passed when run apart from the
other test JVMs of this module: they share state outside the JVM (or are flaky); kept together
from now on"), the success line counts it ("1 test container passed only on a rerun"), and
`jk history show` counts its cases "passed on a rerun". Later runs keep such classes apart from the
start (the other classes first, then those in one JVM, "kept apart …"), until their class files
change. A class that fails again is reported once, as it first failed. `[java.test] rerun-apart =
false` turns this off; `[test] workers = 1` runs the suite in one JVM, never split (`workers = N`
pins N JVMs).

A test JVM that prints nothing for `[test] idle-timeout` (default 10 minutes, stretched by the
machine's load, for a JVM that pulls classes; 30 for a suite in one JVM) is taken for hung: its
threads are dumped, each test it was running fails by name with the stack its thread stood at
(`java:test-hung`), the dump goes to the step's output, and the JVM is killed. The run fails.
The window ends with the JVM's last result: a JVM silent in its shutdown after it (a shutdown hook)
is not hung. One that has not exited a minute after its last result is ended, its results stand (a
passed run stays green), and a warning says so (`java:test-exit`), its threads in the step's output.

A test JVM that ends before its runner is done, with whatever status, is a failed run: something called
`System.exit` or `Runtime.halt`, or a signal ended it, so the test that was running did not finish and no
later one ran. The test fails by name (`java:test-exit`), and the tests that finished before it keep
their results; run what exits in a process of its own.

A test run is green only when everything that was to run says that it ended, whatever the exit status of
the test JVM: each class found, each test begun, each engine and the launcher's session. An engine that
fails (a wrong `junit-platform.properties`, a missing licence), a class that cannot be loaded, a listener or extension
that throws, and a class that its engine passes over are failures, with the engine's own reason. No such
run is cached. The same holds for Go and Node tests: a test that ends the program with status 0 is
`aborted`, though `go test` or Jest calls the run passed. Maven's and Gradle's verdict stands, and
failures they are set to ignore are a warning (`core:test-failures-ignored`). Gradle passes a test process
that a test ends with status 0: jk names the classes it left no result of (`gradle:tests-unreported`).

What tests print never touches their results, which the test JVM writes to a file of its own: a test
may print without a newline, print from many threads, close or replace `System.out`, write to
descriptor 1 from native code or start a program that inherits it. What it prints is the step's output.
A run whose results do not add up all the same (a test that started and has no end, an event that
could not be written) is failed (`java:test-results-lost`), the test's outcome `aborted`: it is never
taken for passed, passed on a re-run or flaky, and a quarantine does not excuse it.

Test classes that declare tests of which none is found (no engine on the class path runs them) fail the
run too (`java:no-tests-discovered`); the error names each framework, its classes and the `jk add` that brings
the engine. When other tests did run, JUnit 4 tests no engine ran are a warning that
names them (`java:junit4-unrun`): `jk add junit:junit --test` brings the Vintage engine in Jupiter's
version. Any other test class in which no engine finds a test is named too (`java:tests-unclaimed`). A test root with no test class in it, and one whose every test the tags
leave to another suite, are an empty run and green.

Every other test in the test sources that does not run is a warning that names it (`java:tests-refused`),
on every JUnit release, and a cached run says it again. Maven and Gradle say none of these:

| Not run | Why |
|---|---|
| A `@Test` method that returns a value (in Kotlin, `fun pays() = runBlocking { … }` whose last line is one), is private or is static | JUnit leaves it out; TestNG runs a private or static one |
| An override of a test without its own `@Test` | JUnit reads the overriding method |
| An abstract class or an interface with tests that no class of the test sources extends | Nothing makes an instance of it |
| A static nested class with tests | `nested-classes`, above |
| A private nested class, an inner class without `@Nested`, a class in a method or an anonymous one | No engine looks there |
| A JUnit 4 or 3 class that is not public; in a `TestCase`, a `@Test` method whose name does not start with `test` | JUnit 4's rules |
| A JUnit 4 or TestNG test in a Jupiter class | An engine runs the classes of its own tests |
| A TestNG test whose data provider gave no row | There is nothing to run it with |

A test that `-S`, a tag, `exclude-classes` or `@Disabled` leaves out is none of these. Nor is a test class in the
main sources or in the fixtures: as under Maven and Gradle, tests are what the test sources hold. To fail the run where JUnit
itself has a warning, set `junit.platform.discovery.issue.severity.critical = WARNING` in
`junit-platform.properties` (JUnit 5.13 or later).

A class that JUnit cannot discover is a failure, not a warning, and none of its tests run: the error names
the class and the cause. A Kotlin `suspend` test (JUnit 6) without kotlin-reflect and kotlinx-coroutines on the test
class path is one.

Tests that lie in no class (Cucumber's feature files) run as often as under Maven and Gradle: once for
each `@Suite` class that selects them, and once where the engine finds them by itself
(`cucumber.features` in `junit-platform.properties`). With neither, they do not run, and a warning says
so (`java:tests-unselected`). A class that extends `AbstractTestNGCucumberTests` or has
`@RunWith(Cucumber.class)` runs them as Maven does. A scenario that the engine found by itself has no `-S` name, so
a failure prints no rerun command for it.

## Credentials

jk keeps its own logins (`JK_REPO_<ID>_TOKEN`, `_USERNAME` and `_PASSWORD`, the forge tokens) from
tests. A suite that needs one lists it: `[test] env = ["JK_REPO_NEXUS_TOKEN"]`, or `[env] optional` (or
`require`), which gives it to the member's build scripts too. Only the listed names pass. Their values
are masked in output and in the reports jk keeps, are in no record, and another value runs the tests again. `JK_CACHE_KEY_SEED`,
`JK_CACHE_REMOTE_TOKEN` and `JK_RELEASE_SIGNING_KEY` cannot be listed.

## Caching

A green suite replays while what it read holds. Its key covers the files the tests were found to
read, by content (with the names in their directory), the names of everything under the member's
directory (each path and whether it is a file, a directory or a link; build output, `.git`, `.jk`,
IDE folders and `node_modules` left out), and the environment variables they read, by name: each
by its value, or as unset. So a file made, removed or renamed in the member reruns its tests,
however a test looked for it, and `-v` says which name appeared or went. A variable they never read
never reruns them; one they read reruns them when its value changes or it is unset. A suite that
lists the environment's names (Spring and Quarkus bind their settings so) also reruns when a
variable is set or unset. What a run read is found by running it, so the first run already counts:
`jk test` after `jk build` replays the tests the build ran.

Only the newest run answers. jk keeps, beside its cache, how the last run of each set of inputs
ended, and replays only when that run was green, its result was kept, and what it read holds
now. After a red run, a run whose result was not kept, or a run under other values, the tests run
again, and `-v` says why (`tests ran again: ...`). So alternating two environments (or two states of
a file outside the member) runs the tests each time, and a second checkout of the same sources
shares the record with the first. A selection (`jk test -S`, `--case`, a tag) answers only itself,
and only while the whole suite's last run on the same inputs is not red; a red one holds the whole
suite red on those inputs until a whole run passes. With no last run on this machine, a result from
the [remote cache](../remote-cache.md) answers when every value it was keyed on matches here;
a red run seen only in another home, or forgotten when the cache aged it out, is not known here. A red suite run again runs whole, since
a class may fail on what one before it in its JVM left (a property, a locale, a static field).

Under the build output (`target/`), a file a test reads is keyed by content, unless the run made it
(then it is the run's own). A file there that the run may have rewritten keeps that run uncached,
said under `-v` (`test results not cached: ...`): one that was there before and changed, or one
whose content before the run jk did not take. jk takes, before each run, the content of the files
there the last run read, so a fixture a test copies there and reads is kept from its second run.
A test that reads a file there and then writes it is never cached. Each run's `java.io.tmpdir` is
new and empty. A run whose recording may have lost events, or whose member holds a directory jk
cannot list (or more than a million entries), is not cached, and `-v` says why.

What the key does not cover: a file's size, times or permissions asked without reading it; a file
found missing outside the member's directory (in another member's, or in the home directory: a
file read there is keyed, one looked for and not found is not); what a program a test starts
reads; and whether a file exists under the build output when no test read it.

A suite whose tests start a program (IntelliJ's headless IDE runs `/sbin/ldconfig`) is keyed on the
program and on the whole environment, since the program gets every variable and reads them unseen.
The program counts by its file's content: a program named by an absolute path is that file, and one
named bare is the first executable of that name on the test JVM's `PATH`, together with the entries
before it (one put earlier on the path is another program). Any variable set, unset or changed (the
names that differ between two terminals of one user aside, such as `PWD` and `SHLVL`) or an edit of
the program's file reruns the suite. What the program itself reads, loads or starts is not keyed. A
program jk cannot identify (a path relative to the directory it ran in; on Windows, a bare name,
which Windows looks up in several places, or a path with no extension, which Windows completes)
leaves the suite uncached, and each run says so once: `test results not cached: its tests start
bin/tool, which jk cannot identify (...)`.

`jk test -g` and `jk guard` replay the guard lanes the same way: the judgement is keyed on the
compiled classes and their classpath, the manifests and the lock, `jk-guards.toml` and its baseline,
and every file under the root outside build output, VCS and IDE folders and `node_modules` (by
content, with the names in their directories), so a second identical `jk test -g` runs no test JVM
and no guard. A red judgement is never kept; `jk guard explain` and `jk guard freeze` always run.
The lint tools of `[java.lint]` (Checkstyle, PMD, SpotBugs, detekt) run under `jk test -g` and `jk
guard`, not plain `jk test` or `jk build`, one cached step per tool: a second identical run replays
their findings without starting a tool. Beside the test JVMs they run one at a time.

## Coverage and debugging

- `jk test -T`: run under jk's JaCoCo agent and write the report. The pack pins one JaCoCo release
  by digest, fetched from the project's repositories.
- `jk test -U [host:]port`: start the test JVM for a debugger (default `localhost:5005`, waiting;
  `,suspend=n` starts at once; `0` picks a free port).

## Slow and flaky tests

`jk slowest` ranks tests by their median recent wall (`--steps` for build steps).

A run whose tests took a second or more ranks them as well. Plain output (a pipe, a CI log,
`--no-ansi`) prints a `Slowest tests` block above the result line; a live terminal prints it only
under `-v`. Agents always have it: a `slowest-tests` line under `-O jsonl`, a section of
`jk-results.md`, and one `note: slowest tests: …` line in the MCP verdict. Tests answered from the
cache were not timed and are not ranked.

`jk flaky list|show|issue|release`. A test container that failed and then passed under the same
action key is marked `passedOnRerun`, and the run warns. With `[test] quarantine` (by default two
re-run passes in twenty runs since the last release), it is added to `.jk/test/quarantine.toml`
(not at a release tag's clean checkout, whose tree jk leaves as it is).
A test action whose failures are all in quarantined containers succeeds, is not cached, and says
`quarantined flaky test failed, not your change`. `jk flaky issue` tracks one under an issue;
`jk flaky release C` ends its quarantine. Tested end to end by `TestJavaQuarantine`.

## What is missing

- `-X` and `--rerun` are unit-tested only, not run on a fixture.
- The per-class test cache's cross-key half is not done (only the same-key half).
- Affected tests for Java from exact facts and test-read records are not done.
- Guard tests (`src/guard`) do not run; `jk guard` and `jk test -g` warn of the members that have
  some. No coverage rollup.
- Declared test suites in jkd's format for IDEs, and BSP run and debug, are not done.
- Kotest is untested.
- `JK_WORKER_MEMORY=junit=…` caps the test JVMs together; jkd's sizing is unit-tested, the cap was
  not tried on a real tree.
- On jk's own tree a whole-tree `jk test` ran 18,089 cases with 60 failures, none traced to the
  harness itself (test-environment differences); a later run had 63–64 failures, not classified
  again (`docs/plan.md`, "The Java pack").
