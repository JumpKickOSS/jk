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
| `host-jdk.json` | Eclipse Temurin 25 per platform (linux and macOS on amd64 and arm64, Windows on amd64), pinned by sha256: what jkd downloads, without a JVM, when no JDK 25 is found (`host.toolchainDownloads`). `JK_HOST_JDK_REFRESH=1 go test ./packs/java -run TestHostJDKTable` rewrites it from Adoptium's newest 25; `JK_E2E_NETWORK=1` checks it against Adoptium's published checksums. `JK_PACK_HOST_JDK_URL` replaces the base URL (a mirror) |
| `jvm/` | The Java tree the pack is built from: 43 modules at the Java-only jk's relative paths (`server/pack-host`, the engine, resolver, compilers and the plugins below), its root `jk.toml` and `jk-lock.toml`, guards and baselines; `.jk/ci/` pins the released Java jk that builds it (`ci-bootstrap-version`, `ci-bootstrap.sha256`) |
| `build-home.sh` | Makes the private build home: downloads that pinned release, checks it against the digests in `jvm/.jk/ci/ci-bootstrap.sha256`, prints the environment it runs under |
| `bootstrap-reads.sh` | Writes `jvm/.jk/ci/bootstrap-reads.txt`, the lock keys the pinned release reads (`LockfileReader` at the commit it was cut from, in a jk-java clone), which the `bootstrap-reads-lock` guard holds `jvm/jk-lock.toml` to |
| `assemble.sh` | Builds `jvm/server/pack-host` with the pinned `jk` in the build home, copies its runtime jars into `lib/`, runs the host once with `--describe` into `describe.json`; builds jk's plugin workers (`JK_PACK_PLUGINS`) and lays each with its runtime closure in `plugins/<id>/` |
| `plugins/` | jk's own build plugins (git-ignored), which the host's plugin bridge forks: a `[java.<plugin-id>]` table (`[java.antlr]`, `[java.protobuf]`, `[java.spring-boot]`, …) runs the plugin's steps as `java:plugin-step` actions and its packager as the jar (`docs/plan.md` Status, "The plugin bridge") |
| `manifest/`, `cmd/jk-manifest-rewrite` | The rewriter from the flat `jk.toml` the Java code writes to jkd's format (`docs/manifest.md`): the host's step after `jk new` and `jk import`, and the tests' way to a jkd-format copy of jk's own trees: line-preserving, idempotent, `--check`, a whole workspace at once |
| `bin/jk-manifest-rewrite` | That rewriter, built by `assemble.sh` (git-ignored): the host runs it on every `jk.toml` jk's template and import code writes (`project/new`, `project/import`; `PH/Projects.java`) |
| `java_pack_test.go` | The pack driven through jkd's pack manager: `packtest.Run`, an edit sequence (body edit, API edit, compile error, failing test), frozen and lock resolution, warnings replayed on a cache hit |
| `DESIGN.md` | Seams, actions, keys, what is deferred |

A member's settings live under `[java]` (`[java] version = 25`, `group`, `[java.dependencies]`,
`[java.test]`, …; `docs/manifest.md` has the whole table). The host reuses the Java engine's model,
which reads the flat format, and translates at its edge (`ManifestTranslation`, `Manifests` in
`server/pack-host`). To move a flat manifest or workspace over:

```
go run ./packs/java/cmd/jk-manifest-rewrite --check <dir>   # what would change
go run ./packs/java/cmd/jk-manifest-rewrite <dir>           # rewrite it
```

```
JK_PACK_BUILD_HOME=/var/tmp/<yours>/buildhome ./assemble.sh   # the way to build (JK_PACK_HOST_TREE=<other Java tree>, JK_PACK_NO_BUILD=1 to copy only)
go test ./packs/java/                 # skips without lib/ or a JDK 25+ (JAVA_HOME, ~/.jdks)
JK_PACK_JAVA_NETWORK=1 go test ./packs/java/   # let resolution reach Maven Central
go test ./e2e -run 'Java|Mixed|GoOnly'         # the real jk and jkd on Java fixtures
JK_E2E_BENCH=1 go test ./e2e -run TestBenchJava -v   # walls against the installed Java jk
JK_E2E_SELFHOST=1 JK_E2E_NETWORK=1 go test ./e2e -run TestSelfHostJavaTree -v   # jvm/, built through jkd
```

**Building the pack needs no installed jk and never touches the owner's home.** `JK_PACK_BUILD_HOME`
names a directory `build-home.sh` makes once and reuses: the released Java jk that
`jvm/.jk/ci/ci-bootstrap-version` names (0.60.0), its client for this host and its engine jar
downloaded from `https://storage.googleapis.com/jumpkick/bootstrap/<version>/` (`JK_BOOTSTRAP_URL`
overrides the base; copies of what that jk needs, not a release; the same base serves the plugin
workers that jk fetches on first use, docs/design/cutover.md section 3) and refused unless each hashes to its
line in `jvm/.jk/ci/ci-bootstrap.sha256`; an empty store and Maven repository, which the first build
fills from Maven Central and Google's Maven repository; the JDK jk finds (`JAVA_HOME`, `PATH`) or
installs into the home. `JK_PACK_SEED_M2=<a Maven repository>` and `JK_PACK_SEED_JDKS=<a directory
of JDK homes>` start it from copies instead (reflinked where the file system allows; read only): on
a shared machine use them to stay off Central's quota. Every `jk` and `java` that `assemble.sh` runs gets that home (`JK_HOME`,
`JK_STORE_DIR`, `JK_M2_LOCAL`, `JK_JDKS_DIR`, a port of its own), a private `HOME`, `user.home`
(`JAVA_TOOL_OPTIONS`), `GRADLE_USER_HOME` and `TMPDIR`, and its private engine is stopped at the end
(`build-home.sh <dir> --stop`, by the pid file, only a process whose environment names that home;
on Windows, `jk engine stop` with that home). It runs on Linux (x86_64, aarch64), macOS (aarch64)
and Windows (x86_64, under Git for Windows' `sh`: `bash packs/java/assemble.sh`; the release's
zip, paths in the `C:/…` form, `APPDATA`, `LOCALAPPDATA`, `TEMP` and `TMP` inside the home too).
Without it, `assemble.sh` still refuses to build unless `JK_HOME` is set (`JK_PACK_OWNER_HOME=1`
builds with the default home on purpose). Measured at the cutover (2026-11-29): a cold assemble
from an empty store and Maven repository, everything downloaded, 1 min 19 s (`OK build jk · 1m 15s`;
load 13.9 at the start, 12.1 at the end); `jk-pack-host.jar` and `describe.json` came out
byte-identical to the pack built from the same commit by the owner's installed 0.60.1-SNAPSHOT.

**The bootstrap chain.** The pinned release is the only jk that builds `jvm/` from nothing, so the
tree stays within what that release reads; `jk guard` holds it there. `bootstrap-pin-reads-tree`:
`ci-bootstrap-version` is one x.y.z release, not newer than the tree's own version, and the lock's
`jk-min` floor never exceeds it. `bootstrap-reads-lock`: every top-level key of `jvm/jk-lock.toml`
is one the pinned release reads, as `jvm/.jk/ci/bootstrap-reads.txt` records them
(`bootstrap-reads.sh <commit> <jk-java clone>` writes it from `LockfileReader` at the commit the
release was cut from, or at the bridge `ci-bootstrap-reader` names). A change of the manifest or
lock format the pinned release cannot read ships as two steps, reader first: a release that reads
the new form and the old is cut and hosted, the pin (and `ci-bootstrap.sha256`, and
`bootstrap-reads.txt`) moves to it; only then does the tree write the new form.

`TestSelfHostJavaTree` copies the Java tree (`JK_E2E_SELFHOST=1`: `jvm/`, or a
path), puts every manifest the workspace lists through the rewriter, seeds private stores with every package the tree's `jk-lock.toml` names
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
[--check]` plans one `java:format` action per jk workspace, run by jk's formatter on the `javac`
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
