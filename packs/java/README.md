# packs/java: the Java language pack

The Java pack as jkd starts it: `pack.json` (how to launch the host), `describe.json` (the host's
own pack/describe answer, which jkd reads before any host runs) and `lib/` (its jars, built from the
Java tree in `jvm/`). `lib/` and `describe.json` are written by `assemble.sh` and git-ignored. The
host and the workers are Java code in `jvm/`, module `server/pack-host`, beside the 42 modules of
the Java-only jk it uses as a library and the plugins it lays down (the Java-only jk itself is
frozen as `JumpKickOSS/jk-java`); see `DESIGN.md` for what they reuse and what each action is.

| File | What |
|---|---|
| `pack.json` | The descriptor: host argv `${toolchain}/bin/java -Xmx${memoryMiB}m -cp ${pack}/lib/* cc.jumpkick.pack.PackHostMain`, run on a `jdk` toolchain satisfying `25` (`host.toolchainRequest`), downloaded by jkd from `host-jdk.json` when none is installed; `describe.json` names the `[java]` table's toolchain kind (`jdk`) and its keys |
| `host-jdk.json` | Eclipse Temurin 25 per platform (Linux, with glibc and with musl, and macOS on amd64 and arm64, Windows on amd64), pinned by sha256: what jkd downloads, without a JVM, when no JDK 25 is found (`host.toolchainDownloads`). `JK_HOST_JDK_REFRESH=1 go test ./packs/java -run TestHostJDKTable` rewrites it from Adoptium's newest 25; `JK_E2E_NETWORK=1` checks it against Adoptium's published checksums. `JK_PACK_HOST_JDK_URL` in the job's environment replaces the base URL (a mirror) |
| `jvm/` | The Java tree the pack is built from: the 45 modules of the Java-only jk the pack host reaches, at their relative paths (`server/pack-host`, the engine, resolver, compilers and the plugins below), its root `jk.toml` and `jk-lock.toml`, guards and baselines |
| `build-jk.sha256` | The released jk that builds `jvm/`: that release's `SHA256SUMS`, whose file names carry its version |
| `build-home.sh` | Makes the private build home: downloads that release's jk for this host and its Java pack, refuses either unless it hashes to its line there, prints the environment it runs under |
| `move-pin.sh` | Moves the pin to another release: its `SHA256SUMS`, verified against the release key, into `build-jk.sha256`, and `jvm/jk-lock.toml` written by that jk |
| `prove-bootstrap.sh` | Builds the pack again with the assembled pack in place of the release's own and compares the two byte for byte |
| `assemble.sh` | Builds `jvm/server/pack-host` and jk's plugin workers (`JK_PACK_PLUGINS`) with the pinned `jk` in the build home, copies the host's runtime jars from `jvm/target/server/pack-host/lib` into `lib/`, lays each plugin with its runtime closure in `plugins/<id>/` and the test runner's self-contained jar in `lib/` (`PluginBundles`, from the model `jk ide --print-model` prints), and runs the host once with `--describe` into `describe.json` |
| `plugins/` | jk's own build plugins (git-ignored), which the host's plugin bridge forks: a `[java.<plugin-id>]` table (`[java.antlr]`, `[java.protobuf]`, `[java.spring-boot]`, …) runs the plugin's steps as `java:plugin-step` actions and its packager as the jar (`docs/plan.md` Status, "The plugin bridge") |
| `java_pack_test.go` | The pack driven through jkd's pack manager: `packtest.Run`, an edit sequence (body edit, API edit, compile error, failing test), frozen and lock resolution, warnings replayed on a cache hit |
| `DESIGN.md` | Seams, actions, keys, what is deferred |

A member's settings live under `[java]` (`[java] version = 25`, `group`, `[java.dependencies]`,
`[java.test]`, …; `docs/manifest.md` has the whole table). The Java engine's model reads that format as it is
written (`JkBuildParser` and `JavaTable` in `shared/core`, `Manifests` in `server/pack-host`), and
`jk new`'s templates and `jk import` write it.

```
JK_PACK_BUILD_HOME=/var/tmp/<yours>/buildhome ./assemble.sh   # the way to build (JK_PACK_HOST_TREE=<other Java tree>, JK_PACK_NO_BUILD=1 to copy only)
go test ./packs/java/                 # skips without lib/ or a JDK 25+ (JAVA_HOME, ~/.jdks); JK_PACK_JAVA_PARALLEL tests at once
JK_PACK_JAVA_NETWORK=1 go test ./packs/java/   # let resolution reach Maven Central
go test ./e2e -run 'Java|Mixed|GoOnly'         # the real jk and jkd on Java fixtures
JK_E2E_BENCH=1 go test -tags bench ./e2e -run TestBenchJava -v   # walls of a generated module
JK_E2E_SELFHOST=1 JK_E2E_NETWORK=1 go test ./e2e -run TestSelfHostJavaTree -v   # jvm/, built through jkd
```

**Building the pack needs no installed jk and never touches the owner's home.** `JK_PACK_BUILD_HOME`
names a directory `build-home.sh` makes once and reuses: the released jk that `build-jk.sha256`
pins, for this host, and that release's Java pack, downloaded from
`https://jumpkick.build/releases/<version>/` (`JK_BOOTSTRAP_URL` replaces the base, for a mirror)
and refused unless each hashes to its line there; an empty Maven repository, which the first build
fills from Maven Central and Google's Maven repository; the JDK of `JAVA_HOME`, else one jk
installs into the home. `JK_PACK_SEED_M2=<a Maven repository>` starts it from a copy instead
(reflinked where the file system allows; read only): on a shared machine use it to stay off
Central's quota. Every `jk` and `java` that `assemble.sh` runs gets that home (`JK_HOME`,
`JK_STORE_DIR`, `JK_M2_LOCAL`), a private `HOME`, `user.home` (`JAVA_TOOL_OPTIONS`), XDG
directories, `GRADLE_USER_HOME` and `TMPDIR`, no update checks and no agent wiring, and its daemon
is stopped at the end (`build-home.sh <dir> --stop`: `jk daemon stop` with that home, so no other
daemon). It runs on Linux, macOS and Windows (under Git for Windows' `sh`: `bash
packs/java/assemble.sh`; paths in the `C:/…` form, `APPDATA`, `LOCALAPPDATA`, `TEMP` and `TMP`
inside the home too), on amd64 and arm64.

**The bootstrap chain.** The pinned release is the only jk that builds `jvm/` from nothing, so the
tree stays within what that release reads: its manifests, its `jk-lock.toml` (which that release
writes, never a jk built from this tree) and its guard baselines. A change of the manifest or the
lock that the pinned release cannot read ships as two steps, reader first: a release that reads the
new form is published and the pin moves to it (`JK_PACK_BUILD_HOME=/var/tmp/<yours>/buildhome
packs/java/move-pin.sh <version>`); only then does the tree write the new form. `prove-bootstrap.sh`
proves the other direction, that this tree's pack can build itself, so the next pin will: CI's daily
self-host job runs it. The committed lock's Java section may be in the layout the pinned release
writes and this tree's pack does not read; the proof then locks its own copy of the tree with this
pack, online, and goes on only when that lock pins the same files. Which jars each plugin is laid
down with is the released pack's answer in both stages, as 0.74.0 does not send this pack all it needs
for `ide/model`: that request is outside the proof until the pin moves. Every other use of this tree's
jk over `jvm/` (the self-host and performance tests) locks a private copy the same way.

`TestSelfHostJavaTree` copies the Java tree (`JK_E2E_SELFHOST=1`: `jvm/`, or a
path), locks it with this tree's jk, seeds private stores with every package the tree's `jk-lock.toml` names
(`javatest.SeedLock`: from `~/.m2`, else the jk store's blobs by checksum), and runs `jk build -S`,
a no-op and a body edit in `shared/host`. `JK_E2E_NETWORK=1` lets jkd fetch the rows neither store
holds; without it the test skips naming them.

How jkd finds it: `jkd --packs <dir>`, `JK_PACKS=<dir>` (a path list; how a development tree reaches
a jkd that `jk` spawned), then `<jk home>/packs`, each holding `<pack>/pack.json`. The e2e tests point
`JK_PACKS` at this repository's `packs/`. A Go-only workspace never starts the JVM: the host starts
on a Java member's first use (asserted by `TestGoOnlyStartsNoJVM`).

Without `JK_PACK_JAVA_NETWORK=1` (the pack tests) or `JK_E2E_NETWORK=1` (e2e) the host resolves
offline (`JK_PACK_JAVA_OFFLINE=1`). The tests never hand the host the owner's store: `javatest.Seed`
makes a private jk home, store and Maven repository under the test's temporary directory, copying
(never linking) only the fixtures' packages (commons-lang3 3.21.0, JUnit Jupiter 6.1.3 and its
launcher, Lombok 1.18.48, and their parents and BOMs) from `~/.m2` and the store's records, and
skips naming what is missing. Every child process's environment is checked: it must set `JK_HOME`
and may not name the real jk home, store or Maven repository (PATH entries inside them are dropped).

The workers are three pools the host's descriptor declares. `langs` (warm, one compile per JVM, a
JVM per compile at once, 1.5 GiB each) compiles Kotlin and Groovy with jk's own compiler plugins
(`plugins/jk-kotlin-compiler`, `plugins/jk-groovy-compiler`, laid down by `assemble.sh`, loaded in a
class loader per compiler closure) ahead of the member's javac compile, and a member with Scala
sources as jk's joint Zinc compile (`PH/Langs.java`), and KSP (`java:ksp`) ahead of a Kotlin
compile that declares processors; a language the pack cannot compile is an error. A langs worker
drops its Scala compilers 25 s after its trim and, holding no Kotlin or Groovy compiler, asks jkd to
retire it (`WorkerReport.Retire`). The member's javac compile reports the Kotlin and Groovy sources'
graph facts, read from their classes (`PH/LangFacts.java`). The other two: `javac` (warm; compiles with jk's Zinc
compiler, incrementally across runs in the action's state directory, and writes jars) and `junit`
(warm, many suites at once on threads of one small driver; runs jk's test runner in the suite's own JVMs on the member's own JDK,
one, or a suite split by class over several as jk's launcher splits it, each on the Java-only
jk's first heap (a quarter of jkd's budget, at most 2 GiB) unless the suite sets one; the test action declares them as `cost.childBytes`, which jkd leases
for the execution apart from the driver). `JK_PACK_JAVA_ONE_TOOLS=1` drives the suites in the
`javac` worker's process instead (`WorkerLaunch.process`; measured, not the default). `jk format
[--check]` plans one `java:format` action per workspace, run by jk's formatter on the `javac`
worker (Java files; the formatter's jars resolve through jk's `ToolResolver`, network unless the
store holds them). `JK_WORKER_MEMORY=junit=6g` (in jkd's environment) is the pool budget that would cap what
the test JVMs hold together; jkd's sizing is unit-tested, the cap was not tried on the tree.
A test result is keyed on what the tests were
found to read (the caller's variables by name, files by content: `DESIGN.md`), so it caches from a
suite's second run on. `jk run` starts a member's `[java.application] main` on its JDK.
One `javac` JVM runs as many compiles at once as jkd offers it, up to one per core: on jk's own
tree, a single worker of 24 slots peaks at about 2–2.7 GiB resident, where a JVM per compile held
10–15 GiB (`e2e/BENCH.md`). `JK_WORKER_MEMORY=javac=3g` (in jkd's environment) caps the pool, and
jkd then offers fewer slots.

**Looking inside the host (`jk-java`).** `JK_PACK_HOST_JVM_ARGS` in jkd's environment (set it on the
command that starts jkd, or on any `jk` command when no jkd runs yet: jkd keeps the `JK_` variables of
the client that started it) adds JVM flags to the host's launch, space-separated, after its own flags
and before its class path (`pack.json`'s `host.argsEnv`); a flag given there wins over the pack's.
It is a diagnostic: it keys nothing (no action, plan or lease reads it) and is honoured only when
set; the next host start takes it (`jk daemon stop`, or the host's idle-out). For example, Native
Memory Tracking and a GC log:

```
JK_PACK_HOST_JVM_ARGS='-XX:NativeMemoryTracking=summary -Xlog:gc*:file=/var/tmp/host-gc-%p.log:uptime,tags' jk build
jcmd <the host's pid, from jk status> VM.native_memory summary
```

`TestJavaHostMemory` (`JK_E2E_HOSTMEM=1`) and the self-host test with `JK_E2E_HOSTMEM_OUT=<dir>`
(and `JK_E2E_HOSTMEM_SNAP=1`) use it to write the host's memory at rest and at its peak
(`docs/design/leases.md` section 15).
