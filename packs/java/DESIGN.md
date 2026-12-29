# Java pack: design

The Java pack is the existing JumpKick Java code (`packs/java/jvm`, module `server/pack-host`, cut
from branch `wip/pack-host` of the Java-only jk, now frozen as `~/src/oss/jk-java`) reached through the pack and worker contracts. One JVM host process speaks the
pack contract on the channel jkd gives it; JVM workers of three pools speak the worker contract. Both are the same jar
set (`packs/java/lib/*`), started with different main classes.

## Processes

| Process | Main | Launch (`pack.json` / descriptor) |
|---|---|---|
| `jk-java` (the host; `pack.json` `host.name`) | `cc.jumpkick.pack.PackHostMain` | the `javac` pool's launch (G1, heap 70 % of `${memoryBytes}`, `MALLOC_ARENA_MAX=4`), sized as that pool's worker (1 GiB + 192 MiB per slot past the first, a slot per core: `memory.perSlotBytes`); it plans, and serves the `javac` and `junit` pools on its own threads (`servedBy: "host"`), as jk's engine planned, compiled and drove tests in one JVM. `pools_test.go` holds `pack.json`'s launch to the `javac` pool's. `JK_PACK_JAVA_ONE_HOST=0` (measurement only) splits it into a planner, a `javac` worker and a `junit` driver |
| pool `javac` (served by `jk-java`) | (the host) | compiles and writes every jar, up to a compile per core; after 5 s idle jkd's `worker/trim` drops Zinc's stamps and collects; before a test run forks its JVMs with no compile in flight, the same (`PackWorkerMain.settleBeforeTestJvms`: the test run keeps the pool busy, so the idle trim would not come); when memory is wanted (`worker/trim` with `memoryWanted`), every idle processor loader closes too |
| pool `junit` (served by `jk-java`) | (the host) | drives a suite on a thread: forks the suite's own test JVMs on the member's JDK (or the compiler's, when the member's is older), never reused across suites: one JVM, or a suite split by class over several (below); heap the Java-only jk's first one each (a quarter of jkd's budget, at most 2 GiB, `-Xms64m -XX:SoftMaxHeapSize=512m`) on a first run, then 1.3 times what an earlier run's JVMs held in their heap at its fullest (jkd's `childDemandBytes`, remembered per test action, JDK line and JVM flags, grown with the suite's test sources; at least 256 MiB, at most a quarter of RAM; `TestHeaps`), unless the suite's `jvm-args` set one, which is left alone. A JVM that runs out climbs the heap ladder and the next run starts on the rung that sufficed. A suite of a fresh JVM per class runs as many at once as its work pays for (`TestJvms.perClassWidth`: one more JVM only while it saves half a second of wall per MiB it holds), not half the cores. A suite with no recorded walls forks at most two (jk's launcher's cold split); a run bound by its slowest class records no more JVMs than it ran in (`TestJvms.splitAfter`). The action declares its test JVMs (`cost.childBytes`, their ceiling: per JVM its heap and jk's overhead, the larger of 160 MiB and an eighth of the heap; `cost.childReserveBytes`, what jkd reserves until it remembers a peak: 512 MiB a JVM), which jkd leases for the execution |
| pool `langs` (warm, one compile per JVM) | `cc.jumpkick.pack.PackWorkerMain langs` | the `javac` worker's flags, 1.5 GiB (min 768 MiB), `MALLOC_ARENA_MAX=2`; Kotlin and Groovy through jk's compiler plugins in process (each closure in a child-first class loader, two kept, the plugin's loader as the thread's context loader), Scala as jk's joint Zinc compile (`Langs`); its own JVM (other compilers, other class loaders) |
| pools `javac-member`, `langs-member` | `cc.jumpkick.pack.PackWorkerMain javac` / `langs` | the two pools above in a JVM of the member's own JDK (no `toolchainRequest`), for a level newer than the host's JDK alone (`CompilePools`); none starts otherwise |

**Bootstrap.** jkd must find a JDK before the host can describe itself. `assemble.sh` runs the host
once with `--describe` and writes the answer to `describe.json`; `pack.json` names it
(`"describe"`) and says what the host runs on (`"toolchain": "jdk"`, `"toolchainRequest": "25"`).
jkd registers the `jdk` kind from that file (discovery under `JAVA_HOME`, `~/.jdks`, sdkman, …,
`PATH`; identity from the `release` file) and starts the host on the newest install of the
requested level. It never downloads for the host itself (the catalog is served by the host). A live
describe that disagrees with the file is logged ("rebuild the pack").

**Many workspaces, one host.** jkd runs one `jk-java` per pack directory, JDK home and launch for
the whole daemon (`docs/design/runtime-hosts.md` 5.1), so the host plans, compiles and drives tests
for every workspace whose plan needs it, and member ids repeat across them (`"."` is every
workspace's root member). Every request about a workspace names its root, and the host keeps what
it reads under that root (`Workspaces.Workspace`: the manifests, whose stamp and texts cover that
workspace's files only, the members read, the resolutions and early resolutions, the planner's,
deps' and exports' caches, the IDE models). What does not depend on a workspace stays the
process's: the plugin trust list, the HTTP client and jkd's `fetch/get`, the bundled plugins, the
test JVM budget, the JDK identity caches, the processor and plugin loader pools. Third-party
in-host plugins stay forked, as before. Two workspaces' requests run at once: no lock spans a
request across workspaces (only one member's plugin closure forks at a time per workspace). A `fetch/get` a request's solve
sends names the request's root (`Rpc.requestRoot`, carried onto the pool threads as the token is),
so jkd answers it with that workspace's logins. The settle that follows the compiler's trim (below)
drops the state of all but the `JK_PACK_JAVA_KEEP_WORKSPACES` (default 4) most recently used
workspaces, of those with no request in flight and none for 20 s; a dropped workspace is read
again on its next request, which jkd's plan cache mostly answers without asking.

**One compiler JVM.** A `javac` worker accepts as many slots as jkd offers, up to a compile per
core it sees, so a build normally runs every compile in one JVM, as jk's resident compiler does:
the compiles share the JIT-compiled javac and Error Prone, the file managers' jar indexes and
`ct.sym` (`ReusedJavacFileManager`), and a pool of processor class loaders per processor path and
digest (`ZincJavaCompiler.processorsFor`): each compile in flight holds a loader of its own
(processors keep static state), and up to four stay idle for the next compiles. javac's own
lookups on the processor path, its `-Xplugin` plugins (Error Prone, and through it NullAway), go
through that loader too (`SharedProcessorPath`): javac otherwise builds a loader of its own in
every task and closes it, and the JIT compiled those classes again in every compile (on jk's tree
251,000 classes loaded and 240,000 unloaded in one host's life). So Error Prone's classes load once
per loader, not once per compile, though a wide build holds up to one loader per compile at once.
A compile that hands its loader back empties the static caches of the classes that loader defined
(`PluginCaches`: every static field whose type has a public `invalidateAll()`, Caffeine's and
Guava's caches): Error Prone memoizes its dataflow and nullness inference in such caches, each
entry reaching its compile's symbol table, trees and log, so a warm loader otherwise held its last
compile (370 MiB of live heap in the host at rest after a guava session).
A build's end closes each path's idle loaders but the latest, and the 25 s settle closes that one:
between edits less than 25 s apart the host holds one loader per path with its plugins' classes and
compiled code (on jk's tree three, ~5,000 classes, ~31 MB of metaspace; the 6-CPU ABI edit's peak
+113 MiB at the median for an edit 1.3–2.4 s faster, `e2e/BENCH.md` "Branch `jit-peaks`"). What
those classes keep of their last compile beyond the emptied caches stays until then too: on guava
about 40 MiB of live heap after a build, and 210 MiB through the test run that follows its test
compile (`e2e/BENCH.md`, "Branch `host-rest`").
The loaders close at once, all of them, when memory is wanted: jkd's `worker/trim` with
`memoryWanted` (`HostSettle.giveBack`) closes every idle loader beside running compiles, drops
what the trim drops when nothing runs, and collects, the collection standing for the next test
run's settle. jkd sends it when the processes an execution is about to start are short of the
budget (a test run's JVMs whose lease waited for memory, was clamped or overbooked, or would take
the ledger past the budget at its ceiling), when the ledger asks the busy host to yield for a
waiting lease, and under memory pressure (every 30 s at most). On a roomy budget none comes and
the loaders stay warm; closing them on every trim or before every test run costs each edit its
plugins' load and JIT again (`e2e/BENCH.md`, "Branch `loader-pressure`").
The JVM runs four JIT compiler threads (`-XX:CICompilerCount=4`, as jk's engine did; HotSpot's own
12 on 24 cores spent more CPU compiling than the compiles they served). Each execution runs on its
own thread with javac's 8 MiB stack. Executions of one action
(keyed by its state directory, else its first output) run one at a time: a compile jkd cancelled
cannot be stopped alone and runs on, and the next run of that action waits for it.

## Seams into the existing Java code (reused as libraries, not forked)

| Need | Existing code |
|---|---|
| Manifest format | `docs/manifest.md`, read as written: `JavaTable` (`shared/core`) is the one place that knows where the pack's keys are (`[java]`, `[workspace.java]`, `[profiles.<n>.java]`), and messages point at the file's own line and column |
| Manifest model | `ProjectAlone` over `JkBuildParser` → `JkBuild` / `Project`: the member's own `jk.toml` as the project it declares, with the root's inherited identity from what jkd sends |
| Source layout | `SourceLayout.isSimpleLayout` (`shared/core`) |
| Workspace siblings | `WorkspaceMerge.applyToModule` over the members jkd read: a member's effective manifest with its siblings' non-optional dependencies folded in and sibling edges dropped |
| Resolution + lock | `LockOrchestrator.lock` / `lockConservative` over `RepoGroup`/`MavenRepo` (`server/resolver`, `server/io`); `LockSection` (`shared/core`), the section of `jk-lock.toml` as data; offline via `SessionContext.installConfig(JkConfig…withOffline)` |
| Classpaths per scope | `ClasspathResolver.moduleRows(lock, COMPILE_MAIN / COMPILE_TEST / TEST / PROCESSOR, …)`: lock rows, which become package files jkd fetches |
| Compile | `ZincJavaCompiler.compileJava(JavaCompileJob)` (`plugins/java-compiler`), in the `javac` worker; `ClasspathProcessors.discover` for processor discovery |
| Interface digest | `ClasspathAbi.token(classesDir)` (`server/engine`): the JVM ABI of every class |
| Tests | `plugins/test-runner` (`TestRunner`, `--scan-classpath`), in a forked test JVM; the events it writes to a file of the run's scratch (`--results`), which no test can reach through its output streams, are read as they come (`ResultsTail`) and must add up to the count it ends with |
| Jar | `JarPackager` / `JarRequest` (`server/engine`): sorted entries, pinned timestamps |
| JDK toolchain as data | `JdkVendor` (aliases, preference), the discovery roots of `shared/toolchain-jdk`'s probes |
| JDK catalog | `JdkCatalogClient` (the JetBrains feed, its cache and mirror settings), translated by `JdkCatalogs` into jkd's catalog entries (`toolchain/catalog`) |
| JSON | `MiniJson` (`shared/host`); no Jackson |

## What a member's actions reuse

Every member is read one way: its own `jk.toml`, with the root's inherited keys jkd
sends; its classpath rows from this pack's section of jkd's lock; its siblings
from the edges member/read found. The lock is jkd's.

| Need | Existing code |
|---|---|
| javac argv | `JavacDefaults.effectiveArgs` (debug, lint), one `-Xplugin:<name> <options>` per `[java.javac.plugins]` entry, then `[java.javac] args`; `[java.javac.test]` for the test compile. The `javac` worker starts with `JdkCompilerAccess.JVM_FLAGS` (ErrorProne and NullAway reach into `jdk.compiler`) |
| Resources | the layout root, `[java.resources] dirs`, `filtered` roots expanded by `ResourceFilter` with `ResourceFilter.values`, and a `jk-plugin.toml` at the module root copied to the root of the classes |
| Fat jar | `AssemblyPackager` with `PackagingKeys.assemblyAttributes` and `relocate` |
| Lib dir | the thin jar and the runtime jars, `ClassPathJar.write` |
| Test JVM | `TestEnv.forModule(...).environment()` (sandboxed homes under the jk home, `[test] env`), `[java.test] jvm-args` and system properties; the default suite excludes every tag a `[test.suites.*]` claims |

What the host derives from the manifests (each member's reading) is kept while every member's
`jk.toml` and the root's lock keep their size and mtime, so a no-op plan is cheap.
`Unsupported` names what the pack does not build: a language beside Java, a generator, a framework
battery or a build plugin leaves the member unbuilt (`java:unsupported`, no actions); an extra
artifact it does not make (the OCI image, a war, dokka, AOT training, a Node step, `[deny]`, the
minified jar, a native image outside every build) builds the member and warns. Workers run on the pack's own JDK (`toolchainRequest`
25); a member at a lower level is compiled with `--release`, one at a newer level than that JDK's
in a worker on its own (`CompilePools`, under Toolchain).

## Early resolutions (JK-R6WBR)

`java:compile` is an early step kind (`docs/design/early.md`). On a `deps/resolve` with `early`
(lock mode, online, adopting no Java-jk lock), each member's solve is given
`LockOrchestrator.withMainDecided`: when `ScopeSolves` has decided the main graph (before the test
and processor graphs, which never move main's versions), the orchestrator assembles the main
graph's rows at once on the solve thread (each jar fetched and checksummed ahead of the test
rows) and `EarlyResolutions.keep` turns them into the member's early resolution (the same `rows`
as the final answer's) and sends `pack/event` `early` with its compile classpath. Not for a member
that declares annotation processors (`[java.processor-dependencies]`: its processor path is solved
with the test graph's versions and seeded by it), build variants, build plugins (their tools are
pinned after the solve). **Processors discovered on the main
classpath do run early**: a member that declares none compiles with `discoverProcessors`, so a
jar on its compile classpath that registers `javax.annotation.processing.Processor` (Lombok as a
provided dependency, AutoService on main) runs inside the early compile, while the resolve may
still fail. Its output is keyed like any other, so the result is right or is compiled again; the
cost is that dependency code runs before the resolve has said the build may go on. The early
resolutions are cleared when the resolve answers. `java:compile` names the verbs that plan it
(`Planner.COMPILE_VERBS`), so `jk format`, `audit`, `deny` and `uninstall` ask for nothing early.

`plan/actions` with `early` plans under `Resolutions.early`: `get` answers the early resolutions
alone (never an earlier resolve's answer), and `resolveMember` throws instead of solving. Of the
plan it answers only each member's `java:compile` and, ahead of it, `java:compile-kotlin`; a member
with Groovy or Scala sources keeps its compiles for the real plan (not shown byte-equal yet), and
`java:pom` (its BOM-managed test versions come from the test graph), the test compiles, jars and
tests never run early. Only error diagnostics are answered: `CompilerPins.check` against a lock
without its compiler rows warns there, and nobody is shown that. The early plan still plans such a
member whole before it drops its compiles, so a Scala member's compiler closure is resolved there
(`Langs.scala`) while the resolve fetches the same closure; the closure is one list whether resolved
or read back from the store (`ScalaToolResolver.install`), so whichever planner fills the host's
`Langs.TOOLS` keys the compiles alike (JK-QN589: in resolution order against name order, the second
build after `jk test` compiled the Scala member again about once in 30 cold runs on a loaded machine).

Measured by the spike (branch `early-spike`): every member of assertj and hoplite planned alone
from its main-graph resolution answers its `java:compile` and `java:compile-kotlin` byte-equal to
the full plan's (inputs, key material and run spec as JSON); a sibling's compile is named by action
id, so assertj-guava's equals too.

## Actions of one member (traditional or simple layout)

| id | kind | inputs (role) | outputs | key material | run |
|---|---|---|---|---|---|
| `<m>:java:compile` | `java:compile` | main sources glob (`source`); main resources glob (`resource`); each sibling it reaches over main edges, `<s>:java:compile/classes` **by interface** (`classpath`); compile-scope packages in classpath order (`classpath`); `[java.processor-dependencies]` rows (`processorpath`) | `classes` dir, interface `reported` (the ABI token); `diagnostics` (report, format `jk-diagnostics`) | `release`, javac `args`, `code` (digest of the pack's own jars) | worker `javac`, spec `{op: compile, release, args, resourceRoot, discoverProcessors}`, **state** |
| `<m>:java:compile-kotlin`, `-groovy` (and `compile-test-kotlin`, `-groovy`) | `java:compile` | the roots' `.kt` or `.groovy` files (`source`), their `.java` files (`java-source`, read for declarations), the javac compile's classpath; a test compile's main classes (`friend`, Kotlin's `internal`) | `kotlin-classes` (or `groovy-classes`) dir; `diagnostics` report | the compiler closure's digest, JVM target, module name, the JDK (Kotlin), args, compiler plugins' digest, Java roots | worker `langs`, spec `{op: kotlinc or groovyc, closure, library, jvmTarget, javaHome, moduleName, args, plugins, javaRoots}`, **state** (Kotlin's incremental caches and classes); the javac compile reads its classes (`lang-classes`): on its classpath and copied into its own. A member with `.scala` sources has its `java:compile` run on `langs` as a joint Zinc compile (`spec.scala`), the `.scala` files among its sources, no graph report |
| `<m>:java:compile-test` | `java:compile` | test sources (`source`); test resources (`resource`); `<m>:java:compile/classes` and siblings reached over main or test edges, by interface (`classpath`); test-compile packages (`classpath`); processor rows (`processorpath`) | `test-classes` dir; `diagnostics` report | same | worker `javac`, **state** |
| `<m>:java:test` | `java:test` | `<m>:java:compile-test/test-classes` (`test-classes`), `<m>:java:compile/classes` and the siblings' classes **by content** (`classpath`), test-runtime packages incl. the injected launcher (`classpath`); one `env` input per name `[env]`/`[test] env` forwards, and `JAVA_TOOL_OPTIONS`, `_JAVA_OPTIONS`, `JDK_JAVA_OPTIONS` | `test-results` dir, a report (format `jk:jsonl`, which jkd reads itself) | `code`, excluded tags, JVM args, jk's fork (`ForkSpec.token`), the `[env]` policy, the environment jk fixes (`env`, sandbox directories as stand-ins), `network`, the report's format (`report`); readable: `envNames`; the JDK **exactly** (`toolchainExact`: the member's bound JDK, which the test JVM runs on); what a run read beyond these (variables, files, listings) through the reads it reports (above) | worker `junit`; `jobEnv`; `cost`: a run slot per test JVM and their memory; `tests.results: native`; not cached when the suite listed the environment, started a program or reached another host |
| `<m>:java:jar` | `java:jar` | `<m>:java:compile/classes` (`classes`) | `<name>-<version>.jar` | `code`, main, attributes | worker `javac`, spec `{op: jar}`: jk's `PackagedClasses.packagedClasses` tree |

| `<m>:java:compile-fixtures` | `java:compile` | `[java.test] fixtures` sources; main classes and the test compile classpath by interface; processor rows | `test-fixtures` dir, interface reported | as compile (main `[java.javac]`) | worker `javac`, **state** |
| `<m>:java:assemble` | `java:jar` | main classes; runtime packages, then siblings' jars | `<name>-<version>-all.jar` | `code`, main, attributes, relocate | worker `javac`, spec `{op: assemble}` |
| `<m>:java:lib-dir` | `java:jar` | the thin jar; runtime packages, then siblings' jars | `<name>.jar` and the lib dir | `code`, main, dir | worker `javac`, spec `{op: lib-dir}` |
| `<m>:java:launch` (verb `run`, a member with a main class) | `java:jar` | the thin jar; runtime packages, then siblings' jars | `launch/<name>.jar` and `launch/lib` | `code`, main | worker `javac`, spec `{op: lib-dir}`; **program** `${toolchain}/bin/java <[java.application] jvm-args> -jar ${output:jar}` (`jk run`) |

The fat jar and the lib dir are planned for every member with `[java.application] assembly` or
`lib-dir`; the fat jar carries no bill of materials, and the lib dir copies every runtime jar under its
file name, less what `lib-exclude` names (`lib-versions = false` is not applied yet).

What a member ships beside its jar (`Shipping` plans, `ShipOps` runs on the `javac` worker, each with
jk's own builder; kind `java:package` unless said):

| id | when | inputs | outputs | key material | run |
|---|---|---|---|---|---|
| `<m>:java:pom` | every jar | — | `<name>-<version>.pom` | `code`, the POM by digest | `{op: write}`: `InstallPlans.renderedPomBytes(JkBuild, Lockfile, siblings)` at plan time: the lock's pins, the runtime closure as managed versions, BOMs as imports (`PublishablePom`), each main sibling a dependency at its version; no `<parent>` (jk writes none) |
| `<m>:java:sources` | a library (`PackagingKeys.libraryArtifacts`: main sources, no `[java.application]`) under `package`, `install` or `publish`; every build with `sources = "always"` (jk's `build` wrote it for every library: on jk's tree that cost about 450 MiB of peak) | the main source roots (`PlannerTails.sourceJarRoots`) | `<name>-<version>-sources.jar` | `code`, the roots | `SourcesJar.write` |
| `<m>:java:javadoc` | a library with `javadoc = true`/`"strict"`, or under `jk publish` when the manifest left it to the verb | main sources, the classes, the compile classpath | `-javadoc.jar` | `code`, `JavadocTool.options`; the JDK **exactly** | `JavadocTool.run` on the member's JDK, `JavadocJar` |
| `<m>:java:lib-dir-archive` | `[java.application] lib-dir` | the lib-dir action's jar and `lib/` | `<name>-<version>.zip` | `code`, dir | `DistArchive` at jk's fixed time |
| `<m>:java:jlink`, `<m>:java:jlink-archive` | `[java.jlink]` | the thin jar, runtime packages and siblings' jars | `<name>-jri/`; `<name>-<version>-<os>-<arch>.tar.gz` (zip on Windows) | `code`, main, the `[jlink]` config; the JDK **exactly** | `JlinkImage.build` (jdeps, jlink, `app/`, `bin/start`, an AOT cache trained by starting it, `jobEnv` for those starts); `DistArchive` at the image's stamp |
| `<m>:java:native` | only `[java.native] enabled = "always"` (or `[java.application] native-image`), with a main class: never in a default build | the thin jar, runtime jars | the executable | `code`, main, `[native] args`; the JDK exactly | `NativeImageDriver.run` with the member's JDK if it is a GraalVM, else the caller's `GRAALVM_HOME`; `cost` 4 GiB, half the cores |
| `<m>:java:install` (verb `install`, tests first unless `-S`) | `kind java:install`, stage `publish`, never cached | the jar, POM, sources and javadoc jars; the member's test results (`after`: a failing suite installs nothing) | — | `code`, the repository's path | `InstallPlans.installToM2` into `M2Dirs.localRepository()` (`JK_M2_LOCAL`, settings.xml, `~/.m2/repository`): jk's slot policy (a release with other bytes or a slot another tool wrote is refused, a jk-written snapshot replaced), `.sha1`/`.md5`, `_remote.repositories` |
| `<m>:java:publish` (verb `publish`) | `kind java:publish`, never cached, `jobEnv` | as install | Maven Central: `publish/<name>-<version>-bundle.zip` | `code` | `MavenPublisher.over(url, anonymous, JkdTransport)`: each file and its `.md5/.sha1/.sha256/.sha512`, `.asc` by `GpgSigner` (`[publish] key-file`, passphrase `JK_GPG_PASSPHRASE` from the caller), the artifact's `maven-metadata.xml` merged, snapshots timestamped; every request is jkd's `fetch/get` or `fetch/put`, so jkd adds the login it holds for the realm (the `[java.repositories]` entry's name, `central`) and the worker never sees it. Central: `CentralBundle` and `CentralBudget`'s size summary, then the Portal upload (`CentralUpload` over jk's `CentralPortal` through its public `Poster` seam: the upload, status polls and the release are jkd `fetch/put` POSTs with `auth = "bearer"`, the `central` login sent as the Portal's user token); `[java.publish] hold = true` stops at VALIDATED. `--dry-run` sends nothing |

The target (`Shipping.target`, jk's `PublishTarget.resolve`): `--repository`, else `[java.publish]
repository`: `central` (the Portal, `JK_CENTRAL_PORTAL_URL` moves it), a URL, or a `[java.repositories]`
entry's `publish-url`, else its `url`. A snapshot needs `--allow-snapshot`; `[publish] skip = true`
plans nothing; Central needs `sign` and a key. The pack's lib directory leaves out jk-sigstore's
client (`lib-exclude` in `server/pack-host/jk.toml`): no keyless signing.

What jk's build plugins, build-logic scripts and variants add (`Plugins`, `BuildLogic`, `VariantPick`):

| id | when | inputs | outputs | key material | run |
|---|---|---|---|---|---|
| `<m>:java:plugin:<step>` (stage `generate`) | a carried plugin's source-generating step (protobuf, antlr, openapi, …) | the step's declared inputs (module files by content, siblings' trees, chained steps, the classpaths) | the step's output directories, which the compile reads as `generated-sources`/`generated-resources`; its diagnostics report | `code`, the plugin's jars, its spec (config and project facts), its tools (the lock's `[[tool]]` rows by digest) | worker `javac`, `{op: plugin-step}`: jk's plugin worker forked on jk's spec (`PluginFork`), `cost.childBytes` |
| `<m>:java:plugin:lint-<tool>` (stage `check`) | `[java.lint]` (jk's lint plugin): one step per tool it turns on (Checkstyle, PMD, SpotBugs, detekt) and per `[java.lint.<run>]` | as above, and the compile's `classes` by content (SpotBugs analyses them; the input orders every check after the compile) | the tool's report directory; the findings as the step's `diagnostics` report (`jk-diagnostics`: file, line, column, rule id), which jkd reads after the run and on a cache hit, so a warning below `fail-on` is said again | as above | as above; a finding at `fail-on` fails the step. A check (`Plugins.check`: reads the classes, contributes nothing) is placed by `LintVerb`: the lint plugin's where the verb runs the guard lanes and judges (`jk guard`, `jk test -g`; not `guard explain` or `freeze`), and in every verb that builds the jar only under `[java.lint] run-on = "build"` (a key left out of the step's spec, so moving it keeps the cache); any other plugin's where the verb builds the jar (`build`, `test`, `package`, `guard`, …); never for `compile` or `run`. Where the verb also runs the member's tests (`jk test -g`, or `jk test` and `jk build` under `run-on = "build"`) every check step holds the lock `java:check-beside-tests` (`cost.locks`): its tools run one at a time beside the test JVMs instead of all at once (`CheckBesideTests`, `TestJavaLintBesideTests`) |
| `<m>:java:logic:<stem>` (kind `java:build-logic`) | a module's `.jk/scripts/<stem>.groovy\|.kts` (or `[build] logic`) with a module stem (`before-compile`, `after-resources`, `after-compile`, `before-package`) | the script; the module's source and resource roots (`ModuleLayoutPlugins.fingerprintRoots`), its `jk.toml` and lock, by content (a script declares no inputs, so it is keyed on what it could read, as under jk); one `env` input per name `[env]` declares, and under `inherit` per name of the caller's but a terminal's own (`ScriptEnv`) | `out`, the script's `outDir`: a `before-compile` script's is generated sources, the others' are laid below the classes | `code`, the script's kind, the Groovy release, the values `[env]` fixes (`env`) | worker `javac`, `{op: logic-script}`, `jobEnv` (the script's environment is the caller's allow-listed variables and `[env]`'s, none of jkd's): jk's `BuildLogicGroovyHost` (a JVM per script, the Groovy jars fetched at plan time, `cost.childBytes`) or `BuildLogicKtsHost` (jk's shared Kotlin script host); a `jk: always` script is `cacheable: false`. A workspace root's `after-build` and `guard` stems are `RootLogic`'s (one action of the root's first member, after every member's). Which scripts exist, and their `jk: always` pragma, are read while planning: `pack.json`'s `planCache` names each member's and the root's `.jk/scripts` as `dirs`, and plan and resolve answers report a `[build] logic` directory or the workspace root's as `reads.dirs` (`BuildLogic.readDirs`), so a script added, removed or edited replans (JK-BXJW1) |

**Build variants** (`[java.variants]`, `jk build --variant <dim>=<value>`, `request.variants`): the
plan folds the selection into the member's model with jk's `VariantApply` (each selected value's
`extra-src`, dependencies and plugin overlays); a dimension with no default must be selected (the
member is not built, an error names the dimension and its values), except under `jk guard`, which
takes the first value as jk's guard run did. The lock solves every value's dependencies at once
(`Variants.unionDependencies`), `deps/resolve` lists every value's packages, and the classpaths
are the selected value's rows (`Resolutions.selected`), so one lock builds each variant. Each
member planned is folded with the same selection, but a member's variant dependencies do not reach
the members that depend on it (`Resolutions.effective` merges the siblings' unselected models).

`<m>` is the member id, or the member's name for the workspace root. The verb picks the actions:
`compile` the main compiles, `package` adds the jars and packaging, `build` adds the test compiles
and tests unless the request skips tests (`jk build -S`), `test` is build with tests (jars too: a
suite may fork a sibling's jar), `run` is package plus the `java:launch` of the main member nothing
else in the plan depends on, the program `jk run` starts. An `extra-src` entry outside the member
(jkd takes inputs under the member only) is compiled from the spec and keyed by a digest input per
file.

**Compile avoidance** comes from interface digests: a body-only edit re-runs `compile`, `test` and
`jar`; `compile-test`, and every sibling's compile that reads the classes by interface, keep their
keys and are cache hits. The interface holds what a dependent's compiler takes (`ClasspathAbi`,
`CopiedCode`): the ABI and constants, the `META-INF` resources, a Kotlin class's `@Metadata`, and the
bodies a compiler copies or runs. A Kotlin class that declares an inline function or accessor (read
from its metadata; metadata that cannot be read counts as one that does) is held whole, with the
classes nested in it, so any edit of that class compiles its dependents; so are Scala 3's `.tasty`
files. An edit to an ordinary Java or Kotlin body moves none.

**What processors read past the compiler** (`ProcessorFiles`): the configuration a processor looks up beside
and above each source (a row per processor: Lombok's `lombok.config`, its stop and its imports), and
the absolute paths a processor's or a compiler plugin's options name. No jar describes it and an input
may lie outside the workspace, so the plan reads the files, puts their digests in the key
(`processorFiles`, empty for a compile without such a processor, which looks for nothing) and reports them
as its reads, absent ones too. The worker drops the compile's state when they are not those it was made
with, and reads them again after the compile: when one moved meanwhile the result is not kept.

**The order of an action's inputs** is key material (`InputOrder`, item `inputOrder`): the names, per
role, of its inputs from actions, packages and provided tools, in the plan's order. Of two classpath
entries that hold one class the first wins, so swapping two dependency lines compiles, tests and
packages again. Files a glob matches, state and `after` edges have no order.

**Incremental compiles** come from `Action.state`: the compile's state directory holds Zinc's
analysis and its own copy of the classes; the declared `classes` output is a copy of that tree plus
resources. State is never keyed, so a cache hit leaves it alone and a later run picks up where the
last real compile left off; a compile that throws wipes it (the next one is full). On a 300-class
module a one-file body edit compiles 1 of 300 files (`e2e/BENCH.md`).

**What annotation processors write** is in a ledger beside that copy (`GeneratedProvenance`): each
file with the sources it came from, as the processor names them to javac's Filer. The files of a source
are taken away before javac compiles it again, since the class output is on the class path and Dagger
writes no factory it finds there, and are put back if the compile fails (`GeneratedRun`). Lombok puts a file
manager of its own over the compile's, for every processor, and the origins go astray in it;
`FilerOrigins` carries them past it. What is not known for certain compiles the member whole: a file
with no origin or several, a class that neither Zinc's analysis nor the ledger names, a ledger's file
that is gone, a compile that was killed. No class is deleted because the ledger does not name it.
`TestJavaProcessorsIncrementalAsClean` compares the outcome with a clean compile, by processor and edit.
A source whose names cannot all be read (`References`: Lombok 1.18.38 and 1.18.40 break javac 25's
doc parser) compiles, and has neither a reference index nor exact graph facts.

**What a test result is keyed on** (`TestInputs`, `TestReads` in `server/pack-host`): the rule is
that tests get the caller's environment and the result is keyed on what they read. The test JVM
starts with jk's environment probe (`EnvProbe`, the test runner's agent) and jk's JFR read
recording (`SuiteReads`), as jk's engine starts it. After the run the worker reports to jkd what
the suite read beyond the planned key (`ExecuteResult.reads`, `TestReads.reported`): the caller's
variables by name (those the module's `[env]` policy lets its JVMs see and the key does not already
hold), every file outside the classpath, the JDK, the member's outputs and the test sandboxes,
with the listing of each workspace directory they sit in (a module directory's without its
`target`), and `envNames` when it listed the environment's names. jkd keys the result over those
reads as they are now (each variable by the digest of the job's value or unset, each file by
content or absent, each listing by its names, `envNames` by the digest of the names the caller's
environment holds that the plan gives as `key.readable`) and stores it under that key, keeping
the names under the planned key (`internal/action` read sets, eight per key, newest first). A
lookup takes the planned key, then each read set valued now, and replays when one was stored: the
first run's result counts, so `jk test` after `jk build` replays the suite the build ran, and the
first environment back replays its result. The worker also keeps what the suite read where jk's
engine keeps it (`SuiteReads.save`, under the jk home's cache), for the next plan to tell whether
the suite is cached at all: a suite that reached another host, or started a program jk cannot
identify (`TestPrograms`: a path relative to where it ran; on Windows a bare name or a path with
no extension), is planned
`cacheable: false`, and a run that newly did either reports `uncacheable` with a note. A program
it can identify keys the result instead: the run reports the program's file (an absolute path as
named; a bare name as every `PATH` entry up to the first executable, absent ones as absent), which
jkd keys by content, and, since the program takes the caller's whole environment unseen, every
name of it the test JVM could see (`TestInputs.wholeNames`) by value, with `envAllNames`, a
readable digest of those names, so a variable set since reruns it. The test JVM's environment is the caller's (below, **Environment**),
the keyed variables as the caller has them, then what jk fixes (`TestEnv`: sandboxed homes, temp root,
locale, zone, terminal, literal `[env] vars` and `[test] env`), then `JAVA_HOME` naming the JDK it
runs on. It also gets jk's sandbox flags (`SandboxJvmFlags`: native access, JUnit extension
autodetection, the short `@TempDir` factory where the suite has it, the shared test caches), and stdin at
end-of-input (no `-Djk.<worker>.plugin.jar`: a suite that launches first-party workers is reported
as built without them, `build.test-plugin-jars`). The record of what a suite read lives where jk's engine keeps it; the planner, which
reads the manifests, names its file and workspace for the worker, which reads none. **Test JVMs** (`TestJvms`, `CaseRun`), as jk's launcher forks them: jk's `ForkSpec` for the default
suite (`-ea`, `-Djk.worker.aot=off`, `JK_NONINTERACTIVE`, and on a tiered project the fast tier's
walls: remote hosts refused, no engine spawned), the suite's `jvm-args`, the sandbox flags. A suite
runs in one JVM, or split by top-level class over several: a
`--list-only` JVM lists the classes, then each pull JVM (`TestRunner --pull`) takes the next class
from one queue when it is ready, the slowest recorded first, each with a temp root and state
directory of its own (and a jk home of its own for a suite that runs engines); a JVM that ends holding a class fails that class. How many: jk's
`TestWorkers.autoCount` over the class walls the last run recorded (kept beside the record of what
the suite read), a suite of under 30 s in one JVM, at most a quarter of the cores; before any record,
one JVM per 40 test sources. The action declares a run slot per JVM and the memory above, and jkd
admits it against the host's lease budget (no fixed share of the slots). jk's launcher also widens a
pool while it runs; the pack does not. A suite that ran out of heap runs again on twice the heap, as
jk's launcher retried it (`CaseRun.climb`; a JVM counts as out of heap when it left HotSpot's heap
mark or died of the heap in its own words, `TestJvmEnd`; Metaspace, direct memory, threads and the
array limit are named, never climbed: `docs/design/leases.md` sections 16 and 19).

**Environment** of a test JVM: the job's (the caller's, `jobEnv`; jkd's minimal one when the job
carried none), under the module's `[env]` policy as jk applies it (`SuiteEnvReads.Policy`: `strict`
keeps jk's allow-list and the declared names alone; `scope` keeps of the rest the names it matches),
then the keyed variables as jkd keyed them, then what jk fixes, then `JAVA_HOME`. The plan runs in the
job's environment too (`planEnv: *`, bound as jk's `RequestShell`), so `[test] env`'s `${VAR}` and
the machine's names expand from the caller's and are keyed by their values; what the suite reads of
the rest is keyed over the reads its run reports, as above.

**Annotation processors**: `[java.processor-dependencies]` rows are the processor path of both compiles;
without them the worker discovers processors on the compile classpath (`ClasspathProcessors`: any
entry registering `javax.annotation.processing.Processor` makes the whole classpath the processor
path, as javac's own discovery did before JDK 23 disabled it). The test compile does the same, so
Lombok in test sources runs (the JDK 23+ "Lombok silently skipped in test compile" bug cannot
recur; `TestJavaWorkspace` checks a Lombok class in a test source). Since a sibling found that way
runs inside its dependents' compiles, a compile's reported interface is the ABI plus the `META-INF`
resources by content (jk's `ClasspathAbi.tokenWithResources`), and for classes that register an
annotation processor, a javac plugin or an Error Prone check, every file by content: a body edit to
such a sibling recompiles its dependents (`TestJavaProcessorSiblingKeyedByContent`). What the
processor calls in other siblings counts too (`ExtensionHelpers`): the plan names each sibling's own
siblings in the compile's spec, a compile that ran such code reports the trees it can have reached
(`ExecReads.inputs`), and jkd keys the result over their content, so a helper's body edit compiles
the processor's users again and no one else (`TestJavaCompileKeyFollowsWhatItReads`). Groovy AST
transforms and Scala macros are such code as well, found by what their classes name.

**Diagnostics** (the compiler's `Diag` → neutral `{severity, message, code (javac key),
location}`) go to the compile's `diagnostics` report, one JSON object per line, not the event
stream: jkd collects it after the run (failed included) and again on a cache hit, so warnings replay
(`replayedFrom` set). Tests: the runner's `uniqueId` segments give the container path (`[class,
nested-class…]`), the method segment the case; the junit driver spools each case to a file as it
arrives (`CaseSpool`: a few dozen bytes of heap a case, so a suite's size does not size the driver)
and writes the results as a `jk:jsonl` report of neutral cases and containers, which jkd reads
itself line by line (so a cache hit replays them; `test/collect` once sent the whole report back
in one message, which a 100,000-case suite overran).

**Packages**: `deps/resolve` returns every lock row of every classpath as `maven:<group>:<artifact>`
with its jar's sha256 and where jkd can get it: a `file:` URL of the copy already on this machine
(jk's store, or `~/.m2` when its digest matches), else the repository's URL with the repository's
name as the credentials realm (none for Maven Central). jkd's package fetcher takes the file from its
CAS by digest, else fetches it (retries, 429 handling) into the CAS, and lays it down under
`<jk home>/cache/packages/<digest>/<name>`.

**Lock**: the pack's section (`LockSection`) is data, which jkd stores in the workspace's
`jk-lock.toml` as tables under `[pack.java]` without reading it:

```toml
[pack.java]
platforms = ["darwin-amd64", "darwin-arm64", "linux-amd64", "linux-arm64", "windows-amd64", "windows-arm64"]

[[pack.java.artifact]]
name = "com.diffplug.spotless:spotless-lib:jar:"
version = "4.10.4"
checksum = "sha256:efd4…"
licenses = ["Apache-2.0"]
source = "central+https://repo.maven.apache.org/maven2/"

[pack.java.artifact.members]
"plugins/formatter" = ["main"]
"server/pack-host" = ["main", "test"]

[pack.java.members."plugins/formatter"]
digest = "sha256:…"
kotlin = "2.4.21"

[[pack.java.unpublished]]
name = "org.openjfx:javafx-base:jar:${javafx.platform}"
version = "27"
platforms = ["windows-arm64"]
needed-by = ["org.openjfx:javafx-base:jar:"]
members = ["app"]
```

- `artifact`, `plugin` and `tool` rows: one per thing pinned, shared by the members that pin it
  alike. An artifact's `members` gives each member's scopes; a plugin's and a tool's is a list.
  Members whose rows differ in anything else (an edge, an exclusion, what pinned the version) have
  a row each, so a member reads back exactly what it locked.
- `platforms`: those the lock was made for (`[java.resolve] lock-platforms`); a member with a list of
  its own has it in its table. A section without it does not read.
- `unpublished` rows: an artifact that a build on `platforms` needs, for the rows in `needed-by`, and
  that no repository published when the lock was written.
- `members.<id>`: a table per locked member (one the lock does not cover has none): `kotlin`,
  `scala`, `native`, `variants`, its own `platforms`, and `digest`, over those, the platforms it is
  locked for and every row that names the member, with its scopes.
- `guards`: below.

Rows are sorted by name, version and then their own text, so two branches that each add one merge
line by line; however a merge ordered them, the section reads as the same lock (`canonical`).

Rows are shared, so a clean merge can hand a member a version its solve never chose: one branch
moves a row's version, the other adds a member to that row. `digest` catches it, and every hand edit
of a row: a member whose rows do not give the digest its table names makes the section unusable, as
a row that does not read does (`Malformed`). Either is one error naming the member or the row and
`jk lock`, in every mode, since a solve in its place would move versions nobody asked to move. `jk
lock` itself (`repair` in the request) warns and writes the section again. It keeps every row that
reads (`LockSection.held`): a member that locks as jk wrote it stays so, and a changed one, or a
holder without a table, is solved again with its rows as preferences. Only a section of which nothing
reads loses every version, and the warning then says so. A plugin's, a tool's or a compiler's
closure that a changed member holds is resolved again and never copied, at its pinned versions: one
that lost a line reads like a whole one. For the same reason no closure is written short of a jar: a
file that could not be asked for (offline and not on this machine, a transport failure) is thrown by
`RepoGroup.tryFetchArtifact`, whose empty answer is the repositories' own, or the POM's (`pom` or
`aar` packaging, a relocation). A miss in one of this machine's installs (`~/.m2`) is no such
answer: Maven leaves the POM of a version it mediated away there, without its jar. Another platform's
row, whose jar is normally not here, keeps the digest and source of the lock being replaced
(`LockfileAssembler.held`), unless that member's rows were not the ones jk wrote, or it is a snapshot
and the solve is online.

An artifact no repository publishes for a platform is an `unpublished` row, never a missing one:
`PlatformGaps` walks the solved graph once per platform from the member's roots, so a jar two
platforms share, whose own dependency one of them lacks, is a gap of that one alone, and one that no
build on the platform reaches is no gap. `FrozenCoverage` refuses from that record and from
`platforms`; it infers nothing from the rows. A resolve a plan follows (`builds`) has the same said of
the lock it just made, which it answers beside the error, so jkd writes it and every later build says
the same; a question that plans nothing gets a warning. Offline, a gap the replaced lock records for every
platform that needs it is recorded again, with a warning; any other artifact that could not be asked
for, a platform added to `lock-platforms` included, fails the lock, and so does this host's own. `jk
lock` warns of this host's own gap and of a platform's artifact the replaced lock had a row for (`jk
update` too); every other platform's gaps are one `info` diagnostic a job (`Resolutions.lacking`).
A member solved again, since its graph reaches an included one, says and records what its last solve
found alone.

What nobody publishes today may be published tomorrow. A lock's answer that lacks anything, a tool
included, is `uncacheable`, so jkd asks for it again, and a "not found" remembered from before the
resolve began (`RepoMisses`, and `JkdFetch`'s on disk) is forgotten for just the platform's artifact
or tool being asked for (`RepoGroup.forgetMiss`): once a lock for each repository it is asked of (its
checksum, then the file), whatever the members, and never for a build that reads the lock.

Another platform's tool (`ToolPins`) that no repository publishes is no row, and only a step that runs
the tool is refused there, so it is no `unpublished` one; an online lock names it in one `info`
diagnostic. A tool that could not be asked for fails the
lock, unless the replaced lock pins that version without the platform: then it is left out again with
a warning.

What an action or a guard is keyed on is the section's digest
(`LockSection.digest`), never its text. A worker's spec holds a lock in the same shape
(`Quality.lock`, `GuardLock`).

Modes: `frozen` answers from the lock alone and
refuses a member it does not cover; `lock` keeps the lock's versions as preferences
(`lockConservative`) and solves what changed; `update` solves afresh. `jk update` lists what is newer (`deps/outdated`) in `lock` mode, never
`frozen`: a lock whose builds are refused is one it must be able to move on from. jkd asks `frozen` while the
lock's recorded inputs match the manifests, `lock` otherwise, and writes the new section back. `jk
lock` always asks `lock` (JK-XQ25N): the recorded inputs cover the manifests, not the lock, so a lock
missing a row a build demands (a compiler plugin's row, a compiler closure, a step's
tool, a guard pack) is completed by the same pinners a lock-mode resolve runs (`CompilerPins`,
`ThirdPartyPlugins`, `ToolPins`, `LockClosures`, `GuardPins`, the `[native]` pin), every version and
digest it holds kept.
Members a request does not resolve keep their rows.

**Order of work** (JK-XJXJ6, JK-NTYMY): a member's solve reads the other members' manifests (their
coordinates, their pins as carried floors), never their solved locks, so the host solves up to four
members at once (`MemberSolves`, as the Java jk's workspace lock solved its members: platform
threads no more than the slots, heap admission by declared dependencies, started in the order
asked), each member's graph solved and then its tools pinned. Each answer is taken on the request
thread in the order asked as soon as it and every one before it are in, and only then are its
classpaths listed, its lock section written and its progress said, so diagnostics, sections,
packages and progress come out as a one-at-a-time pass says them. `jk update` solves one member at a
time: each of its solves first clears the process's POM memos (`withForceRevalidate`), which
another member's solve would be reading. A member's plugin fork for its lock closures
(`LockClosures`, Quarkus) runs one at a time. On assertj the gain is small (resolve median 11.98 →
11.27 s): a cold resolve there fetches 172 MB, and the link, not the order of work, is its floor
(`e2e/BENCH.md`, "Branch `member-solves`"). A Kotlin or Scala
compiler's version is known before its member's graph is solved (the lock's tool versions), so a
`lock` or `update` resolve (not offline, not adopting the Java jk's lock) starts those closures as
the request starts: one thread walks the members in order and resolves each, one at a time
(`CompilerWarm`), and the member's `CompilerPins` takes the answer, or resolves a closure the
walker has not reached itself; each closure is resolved once, by the same call, so its rows are
what the member's own resolve gives. Groovy's compiler follows the solved graph (its
`org.apache.groovy:groovy` row) and is resolved at its member's turn. Within a member, its
compilers (`CompilerPins`) and its step tools' closures, digests and URL files (`ToolPins`) are
solved and fetched at once, each closure's jars as one set (`ArtifactFanOut`), and taken in the
order asked: the rows are the same, and a failure is the one the first failing item in order met.
The limits per host are unchanged: the pack's `HostRateLimiter` (6 at once per host, 20 for
Google's Central mirror) and, behind it, jkd's (32, and 2 for a host that answered 429). Running
each member's tool pinning alone beside the next members' solves was measured in branch
`tool-resolve` (assertj, two alternated pairs) and won nothing beyond this; since branch
`member-solves` whole members, their tool pinning included, run beside each other.

**Guard pack pins**: beside `members`, the section holds `guards`, one row per rule pack a guard
root's `jk-guards.toml` extends (`[guards] extends`), written as `[[pack.java.guards]]` tables:
`root` (the guard root relative to jkd's workspace root, `.`), `pack`
(`group:artifact`), `version`, `sha256` (the jar's) and `source` (`<repository>+<url>` as `plugin`
rows say it). `lock` and `update` pin
each root of the members they resolve again (`GuardPins`); `frozen` keeps the rows. The starter
packs (`cc.jumpkick.guards:{library,spring,monorepo,quarkus,helidon,android}`, which `jk new`'s
templates extend) ship in `guards/<name>/` beside `lib/`, each
made a jar byte for byte the same from the same files, so its digest is a function of its rules.
They are published nowhere else, so no other release could honour a version or a row: `extends`
names one as `cc.jumpkick.guards:<name>`, without a version (one with a version is refused, saying
what to write), the lock has no row for it, and a project guards with the rules of the jk that runs,
whose digest is in the guard's key (`GuardPins.starter`). Any other pack is fetched as jk's lock fetches one. `lock` keeps a row whose jar the store holds without
asking a repository (as it keeps a member's pins); `update` fetches again. A pack that cannot be
pinned is an error on the resolve naming the pack, where it was looked for (each repository,
user information left out) and what to do, and its row is kept:
the resolve fails and the lock is not written, so a pin gone from its repository is never dropped
(which left the guard saying "run jk lock" for ever).

**Guard**: `jk guard` hands jk's guard engine the lock's facts as data in its spec, never the file:
the rows of every member under the root and a plugin row per pinned pack (`GuardLock`), held while
the rules run (`HeldLock`), so the lock rules (`lock-artifacts`, `depend`, the pack loader) read
jkd's lock. `lock-artifacts` names `jk-lock.toml` and no other file. The pinned jars are staged in the
store's content-addressed tree, where the loader finds them by digest.

**Toolchain**: actions name `toolchain:jdk:<identity>` (the bound one, else the JDK the host runs
on), soft, so any JDK satisfying the level builds and takes hits; compiles use `--release`. The
test action names it exactly and its test JVM runs on that JDK's home (a JDK update reruns the tests),
and `jk run` starts the program on it. The workers themselves run on the pack's JDK (25 or newer),
but for a compile above that JDK's level. The pack serves no
`toolchain/select`: jkd's toolchain service binds the member's request from the kind's data, and a
missing JDK is downloaded from the catalog the pack serves (`toolchain/catalog`, the JetBrains feed;
xz archives decode in jkd). That download path is covered by unit tests with fixtures only.

**Multi-module**: a dependency `<name>.workspace = true` whose key names a Java member of the
workspace (jkd lists the members in `member/read`) is a sibling edge (`dependsOn`); jkd adds the
sibling to the plan and builds in dependency order. A `workspace = true` key that names no member is
refused (shared `[workspace.java.dependencies]` entries are not supported yet).

## Deferred

`jk native` as a verb, the native image's reachability metadata and heap retries, Sigstore signing, `jk install --destination jk`; the
`[java.intellij]` battery and jk's other batteries; `[java.test-processor-dependencies]` and
`inherit = false`; `[workspace.java.dependencies]`; first-party worker jars handed to a module's tests;
git, path and file dependencies; jk's other test suites by name; sibling test-jar and fixtures edges; credentials for a realm (jkd
keeps no secrets yet: a realm's download goes anonymously); diagnostic end positions.
