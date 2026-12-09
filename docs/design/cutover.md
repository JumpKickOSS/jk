# Repository cutover: `JumpKickOSS/jk` becomes `jk-java`, a fresh `jk` starts from this tree

Ticket JK-2Z9G4. Roadmap decision 2 (`docs/roadmap.md`): the old repository becomes
`JumpKickOSS/jk-java` and `~/src/oss/jk` becomes `~/src/oss/jk-java`. A fresh `JumpKickOSS/jk`
starts from a history-free copy of the Go tree plus the Java that the Java pack needs.

**State (2026-11-29).** This tree is the cut: the Go tree of `jkd` at `main` (`853283b`) and 43 Java
modules of `wip/pack-host` at `3bdf502438` in `packs/java/jvm`, with the changes of section 7. It
builds and tests from a clean clone with every old tree and the owner's homes hidden (Appendix A).
Nothing has been moved, renamed, pushed or created: steps 6 to 13 wait for the owner.

## 1. The Java the new repository needs

### 1.1 Module closure

Computed by `cutover/closure.py` from each member's `jk.toml`: `[dependencies]`,
`[provided-dependencies]`, `[processor-dependencies]`, `[runtime-dependencies]` and
`[api-dependencies]` entries marked `workspace = true`, closed transitively, from `server/pack-host`
and the 17 plugins `assemble.sh` lays down. Recomputed at the cut against the tip `3bdf502438`: the
same 43 modules as at `03bfc09a32` (`cutover/modules.txt`); `[test-dependencies]` add none.

- **Pack host closure: 26 modules.** `server/pack-host` and `shared/host`, `shared/plugin-sdk`,
  `shared/jk-api`, `shared/core`, `shared/client-io`, `shared/dynamic-surface`, `shared/guard-api`,
  `shared/sigstore`, `shared/toolchain-jdk`, `shared/wire`, `shared/ide`, `server/io`,
  `server/resolver`, `server/toolchain`, `server/guard`, `server/test-orchestrator`, `server/engine`,
  `clients/cli`, `clients/cli-terminal`, `clients/web`, `plugins/test-runner`,
  `plugins/java-compiler`, `plugins/formatter`, `plugins/publisher`, `plugins/auditor`.
- **Plugins: 17 modules.** `protobuf`, `antlr`, `avro`, `openapi`, `jooq`, `jaxb`, `json-schema`,
  `asyncapi`, `generator`, `localizer`, `taglib`, `spring-boot`, `micronaut`, `minified`,
  `image-builder`, `kotlin-compiler`, `groovy-compiler`. They add nothing outside the set.
- Not carried: `clients/intellij`, `clients/vscode`, `clients/maven-spy`, `e2e/cli`, `e2e/engine`,
  `shared/code-graph`, the rule packs under `server/guard/packs/*`, the other plugins (their
  `jk-plugin.toml` manifests only came along, section 7), and the old repository's `docs/`,
  `hosting/`, `scripts/`, `bench/`, `.github/`, `templates/` and `install.*`.

Two heavy edges are worth cutting later: `server/pack-host` depends on `clients/cli` (89.5k main
lines) only for `cc.jumpkick.cli.bsp.BspAnswers`, and `server/engine` on `clients/web` (22k lines of
dashboard assets). Cut on 2026-12-09: the BSP answers moved into `server/pack-host`
(`cc.jumpkick.pack.BspAnswers`) and `clients/cli` and `clients/cli-terminal` were deleted. Then `clients/web`
and every main class the pack host cannot reach went: the old resident engine (`EngineMain`, its
server, HTTP and MCP fronts, verbs, jobs, journal and workspace pipeline), 737 classes.

### 1.2 Size

Counts of the cut's tracked files (`cutover/sizes.py` over the proof clone; table in
`cutover/sizes.txt`). "main" is `src/main`; "test" is `src/test`, `src/e2e`, `src/integration`.

| Set | main files | main lines | main bytes | of which .java (files/lines) | test files | test lines | test bytes |
|---|---|---|---|---|---|---|---|
| Pack host closure (26) | 3,305 | 594,114 | 26.7 MB | 3,147 / 564,576 | 3,033 | 469,819 | 21.4 MB |
| Plugins (17) | 156 | 11,597 | 0.52 MB | 83 / 10,532 | 80 | 10,327 | 0.46 MB |
| **All 43** | **3,461** | **605,711** | **27.2 MB** | **3,230 / 575,108** | **3,113** | **480,146** | **21.8 MB** |

Besides: the `src/fixtures` and `src/guard` source sets, 108 files and 14,025 lines; 316 files at
module roots (the 43 `jk.toml` files and test data). The Java part is about 7,000 files and 64 MB.

### 1.3 Old classes opened up on `wip/pack-host`

As recorded at `03bfc09a32`; not recomputed for the 13 commits up to `3bdf502438`.

The source is `git diff main...wip/pack-host -- ':!server/pack-host'`. It touches 61 files: 48
main classes, 11 tests, the root `jk.toml` (the pack host added to the modules list) and
`jk-lock.toml` (the pack host's module and the `httpclient` 4.5.14 row it alone uses). 36 main
classes gained public API. Unless a row says otherwise, the change exists only for
`cc.jumpkick.pack`.

| Module | Class | Change |
|---|---|---|
| clients/cli | `cli.bsp.BspAnswers` | new public class: every BSP answer at once, for jkd's BSP server |
| clients/cli | `cli.bsp.BspServer` | `outputPathsItem` private → package-private |
| clients/cli → shared/client-io | `AuditVex` | moved from `command.project` to `compile`; class, `CONTEXT`, `write`, `present` → public |
| plugins/java-compiler | `JavaCompileJob` | new record component `producerRoots`, a public 10-argument compatibility constructor, public `withProducerAnalyses` |
| plugins/java-compiler | `References` | class → public; public `Names`, `NamesFactory`, `readNamesWith`; opt-in: a names reader also hears locals and `this(…)`/`super(…)` |
| plugins/java-compiler | `ZincJavaCompiler` | public `compileResident`, `compileResidentMixed`, `trimResident` (process-wide producer-analysis cache) |
| plugins/java-compiler | `ClasspathAnalyses`, `ProvenanceJavac` | opt-in: relocated-copy analyses; names passed through |
| plugins/publisher | `CentralPortal` | public `Poster`, `Answer`, constructor `(URI, Poster)`; opt-in poster path |
| plugins/publisher | `MavenPublisher` | `over(URI, RepoCredential, RepoTransport)` → public |
| server/engine | `GroovycSpec`, `KotlincSpec`, `ProjectModelJson`, `PackagedClasses`, `CoverageTools`, `ToolPins`, `SandboxJvmFlags`, `SuiteHeapRun`, `FormatSources` | class and members → public; overloads added: `PackagedClasses.workerCodecClassDirs`, `CoverageTools.resolve(RepoGroup)`, `ToolPins.pin(…, BiFunction…)`, `SandboxJvmFlags.forClasspath`, `FormatSources.javaSources` (unused) |
| server/engine | `InstallPlans` | public `installToM2`, overload `renderedPomBytes(JkBuild, Lockfile, Set)`; the existing one → public |
| server/engine | `LockPipeline` | public static `withNativePin` (extracted) |
| server/engine | `PlannerTails.sourceJarRoots`, `TestStampInputs.testStampWorkerJars`, `ImagePlans.buildConfig` | → public |
| server/engine | `PluginBuild` | overloads of `fetchPackagerDependencies` and `StepTools.fetch` taking a `RepoGroup` |
| server/engine | `RepoGroupBuilder` | public `TransportOver`, `buildWithoutCredentials` (anonymous, routed transports) |
| server/engine | `ScalaCompile` | overload `prepare(JkBuild, Lockfile, Cas, RepoGroup)` |
| server/engine | `FormatPlans` | public `formatSpec`, `formattable`, `javaFormatSpec` (unused); **for every build**: google-java-format 1.28.0 → 1.34.1 (Spotless refuses older versions on JDK 25) |
| server/engine | `GenerateOps` | public `Locks` (`ON_DISK`), overload `generate(…, Locks)` |
| server/engine | `IdeOps` | public `Sources`, `ideModel(…, Sources, …)`; the cache sync runs up front per module |
| server/engine | `ForkSpec` | public `runnerArgs(SuiteFilter, List)` |
| server/engine | `SuiteReads` | `discoveredFile`, `workspaceOf` → public; overloads `load(Path, Path)`, `save(Path, Path, Discovered)` |
| server/engine | `MemberScaffold` | reads the root manifest through a bound `ManifestOverlay` |
| server/engine | `KeyContract` | `SUITE` and `ARTIFACT` fingerprints moved (re-keys stamps; follows the edits above) |
| server/guard | `guard.eval.Freezer` | public `Contexts`, overload `freeze(…, Contexts)`, `contexts` → public |
| server/io | `repo.MavenRepo`, `repo.RepoMirrors` | overload `mirroredThrough(Mirror, UnaryOperator)`, public `applyWithoutCredentials` |
| server/toolchain | `compat.ToolProvisioning`, `gradle.GradleModelQuery` | public `Fetcher` (`DIRECT`), overload `provision(…, Fetcher)`, public `provisioning(…, Fetcher, gradleUserHome)` (`--gradle-user-home`) |
| shared/client-io | `http.Http` | public static `over(HttpClient)` (no retry ladder) |
| shared/core | `config.JkBuildEditor` | overloads `addDependency` and `removeDependency` with a table path (`java.dependencies`) |
| shared/core | `config.JkBuildParser`, `RequestScope`, `TomlScan`, `WorkspaceScan`, `ManifestOverlay` | behaviour under a bound overlay only: memos keyed by overlay text; a scope per overlay (up to 4) instead of none; line scans and `modulesListed` read the overlay; `ManifestOverlay.bound()` package-private |
| shared/plugin-sdk | `plugin.build.TaskExec` (`ToolRun.command`) | **for every build**: each `java` fork gets `-Duser.home=<this JVM's>` unless its arguments set one |

What this means for the cut:
- The new tree carries these classes as they are on `wip/pack-host`. Nothing needs to merge back
  into `jk-java`.
- If `jk-java` should ever build the pack again, three changes are general fixes that also belong
  on its `main`: `FormatPlans` (google-java-format 1.34.1 on JDK 25), `TaskExec` (`user.home` on
  forks) and `KeyContract` (stamps re-keyed by those edits).
- `jk-lock.toml` goes backwards on the branch. It says `generated-by jk 0.60.1-SNAPSHOT` where
  `main` says 0.61.0-SNAPSHOT. The cut relocks it anyway (§4).

## 2. Layout

```
/                       Go module jumpkick.build/jk (go.mod), cmd/ internal/ packsdk/ protocol/ e2e/ docs/ web/ spikes/ scripts/
LICENSE NOTICE THIRD_PARTY_NOTICES.md SECURITY.md CONTRIBUTING.md README.md AGENTS.md install.sh install.ps1
packs/java/             the Java pack: pack.json, assemble.sh, build-home.sh, test-seed.sh, cmd/, manifest/,
                        javatest/, *_test.go; lib/ plugins/ bin/ describe.json THIRD_PARTY_NOTICES.md written
                        by assemble.sh (git-ignored)
packs/java/jvm/         the Java workspace the pack is built from:
  jk.toml               the old root manifest, modules trimmed to the 43, [release] dropped
  jk-lock.toml          relocked for the 43 by the pinned release (3,180 lines, was 7,721)
  .gitignore            target/
  .jk/ci/               ci-bootstrap-version (0.60.0) and ci-bootstrap.sha256 (the pinned digests)
  lombok.config .editorconfig .gitattributes jk-guards.toml jk-guards-baseline.toml
  fqcn-baseline.txt cycle-baseline.txt package-owners.txt jar-size-baseline.toml
  shared/… server/… clients/… plugins/…   the 43 modules at their old relative paths
```

Old relative paths one level down, so the lock's member keys, `fixtures = true` references, guard
baselines and `package-owners.txt` stay valid; everything of the Java pack in one directory; no
`.go` file in `jvm/`. The pack's plan-cache identity names the paths its launch reads
(`pack.json` `identity`), so the 7,000 source files in `jvm/` do not make it unbounded.

## 3. Building the pack from a clean clone

**Option A, done: a pinned released Java jk in a private home.**
- `packs/java/jvm/.jk/ci/ci-bootstrap-version` names 0.60.0; `ci-bootstrap.sha256` pins the engine
  jar and the Linux x86_64, Linux aarch64 and macOS aarch64 clients. The digests were copied from
  the release's `SHA256SUMS` after its `SHA256SUMS.sig` verified (`openssl dgst -sha256 -verify`)
  against the release key `install.sh` carries, the same key as in the old repository's committed
  `install.sh`.
- `packs/java/build-home.sh <dir>` downloads the client for the host and the engine jar from
  `https://storage.googleapis.com/jumpkick/bootstrap/0.60.0/` (`JK_BOOTSTRAP_URL` overrides the
  base), refuses either unless it hashes to its pinned line (nothing the location says at build
  time is trusted), unpacks the client into `<dir>/jkhome/bin`,
  materializes the engine (`jk self materialize`) and prints the private environment. The store and
  Maven repository start empty; jk installs the JDK it needs into `<dir>/jdks`.
  jumpkick.build no longer offers any Java-era release, so neither `releases/0.60.0/` nor
  `repo/cc/jumpkick/*/0.60.0/` is read. The bootstrap location (`gs://jumpkick/bootstrap/`) is
  not a release and offers nothing to install: byte-identical copies of what the pinned jk needs
  to build this tree. `0.60.0/` holds the five pinned files (engine jar; Linux x86_64 and
  aarch64, macOS aarch64, Windows x86_64 clients) and the release's `SHA256SUMS`,
  `SHA256SUMS.sig` and `jk-repo-0.60.0.sha256`; `repo/` holds the 0.60.0 first-party jars and
  POMs `jk-repo-0.60.0.sha256` lists. The pinned jk fetches its plugin workers (the Java, Kotlin
  and Groovy compilers, the test runner, the formatter, ...) on first use from `repo/` because
  `build-home.sh` prints `JK_OFFICIAL_REPO_URL=<base>/repo/` and `JK_RELEASES_URL=<base>`; it
  checks each against `jk-repo-0.60.0.sha256`, that against `SHA256SUMS`, and `SHA256SUMS`
  against its signature by the release key built into the client, whose own digest the tree
  pins. So the digests in the tree remain the trust root; nothing else at the location is
  believed.
  `JK_PACK_SEED_M2` and `JK_PACK_SEED_JDKS` optionally start them from reflinked copies.
- `packs/java/assemble.sh` builds `$here/jvm` by default (`JK_PACK_HOST_TREE` still names another
  tree) and takes `JAVA_HOME` from the build home's JDK when it is unset.
- Nothing reads `~/src/oss/jk`, `~/src/oss/jk-wt`, an installed jk, `~/.jdks`, `~/.m2` or `~/.jk`.

Option B (a plain `javac`/`jar` bootstrap) stays rejected: it would re-implement resolution of the
lock, the processor paths, resources and the lib-dir layout. **Option C** (the Go jk with the Java
pack builds the pack, pinned to the previous pack release) stays the target after the first
release, with A kept until C has held twice.

## 4. What else came over

- `LICENSE`, `NOTICE`, `THIRD_PARTY_NOTICES.md`, `SECURITY.md`, `CONTRIBUTING.md` were already in
  this tree. `NOTICE` now names the third-party code inside `packs/java/jvm` (Maven's
  `ComparableVersion`, the CVSS v4.0 calculator, and the dashboard's vendored Vue 3.5.39, marked
  15.0.12 and DOMPurify 3.2.5 in `clients/web`), and `packs/java/licenses.toml` lists the last
  three, so the pack's generated notices carry them too. `THIRD_PARTY_NOTICES.md` regenerated
  unchanged.
- The Java build configuration listed in section 2. Error Prone and NullAway come with each module.
- The lock, relocked for the 43 modules by the pinned 0.60.0 (`generated-by = "jk 0.60.0"`). One
  resolution moved: the image-builder plugin's closure now takes `commons-io` 2.21.0 where the
  379-row lock had 2.22.0.
- Templates: those `project/new` lists ship inside `server/engine` and came along; the root
  `templates/` (the `jk-templates` catalogue's source) stays with `jk-java`.
- `README.md` and `AGENTS.md` rewritten for the new repository; the Go module renamed
  `jumpkick.build/jkd` → `jumpkick.build/jk` everywhere (the daemon binary stays `jkd`).

## 5. What breaks locally when `~/src/oss/jk` moves

- **Linked worktrees of `~/src/oss/jk`.** `~/src/oss/jk-wt/pack-host` and seven fleet worktrees
  `~/src/wt/<box>/jk`. After `mv`, run `git -C ~/src/oss/jk-java worktree repair` in the main
  worktree; check with `git worktree list` and `git -C <wt> status`. Rename the fleet worktrees
  `…/jk-java` (then `git worktree repair <new paths>`) or retire them.
- **This tree's own worktrees** (`~/src/oss/jkd-wt/*`, `~/src/oss/jkd`) stay on the local `jkd`
  repository, the archive of the Go history. Where the new clone lives locally is the owner's call.
- **Paths in this tree: done.** `assemble.sh` defaults to `$here/jvm`; the self-host tests
  (`selfhost_test.go`, `selfhost_plan_test.go`, `selfhost_verbs_test.go`, `runtimehosts_bench_test.go`)
  default to `packs/java/jvm` (`selfHostTree`, `e2e/harness_test.go`); the agent bench, the graph
  retrieval bench, the syntactic bench and `spikes/treesitter/corpus.sh` default to
  `~/src/oss/jk-java`; `e2e/ide_test.go` reads the IntelliJ plugin from `~/src/oss/jk-java` and
  skips, saying why, when it is absent; `AGENTS.md`, `packs/java/README.md`, `DESIGN.md`,
  `docs/parity.md`, `docs/design/runtime-hosts.md`, `refactoring.md`, `release.md`, the user docs
  and the syntactic `BENCH.md` name `packs/java/jvm` or `~/src/oss/jk-java`. CI checks out no
  second repository. `docs/review-2026-11-27.md` and older `e2e/BENCH.md` entries are historical.
- **The fleet skill, the briefs and the orchestration handoff** name `~/src/oss/jk` and
  `jk-wt/pack-host` and must say that `jk` is the Go product and `jk-java` the frozen one.
- **Agent session and memory directories are keyed by path** (`~/.claude*/projects/<path key>`).
  After the move, sessions in `~/src/oss/jk-java` start with no memory: copy the memory directory
  to the new key. If the new clone lands at `~/src/oss/jk`, it inherits the Java product's memory:
  curate that directory first. Codex state (`~/.codex`) was not inspected.
- **Other hosts** have their own clones: `origin` repointed, then a new clone.

**Outward links** (checked from the old repository on 2026-11-28):
- Installs are safe: the installers fetch from `https://jumpkick.build/releases` (GCS), not GitHub.
  `jk-templates` and `jk-libraries` are separate repositories.
- These name `JumpKickOSS/jk`: `hosting/public/index.html` (nav and footer links, which break when
  the new `jk` takes the name and GitHub's redirect ends); `scripts/release-publish.sh:30`
  (`REPO_NAME`) and its compare links; `.github/workflows/release.yml:36`, the OIDC subject
  `repo:JumpKickOSS/jk:environment:artifact-signing`, whose cloud trust policy must be updated for
  `jk-java` or a `jk-java` release cannot sign.
- GitHub release pages move with the rename; outside links to them were not checked.

## 6. Steps

1. **Done.** The plan-cache identity (`pack.json` `identity`); `assemble.sh` and the self-host
   tests default to `packs/java/jvm` (§5).
2. **Done.** The Java input: `wip/pack-host` at `3bdf502438`, its tip on 2026-11-29, taken by
   `git archive` (no working tree, no `.git`). The Go input: `jkd` `main` at `853283b`.
3. **Done**, in `~/src/oss/jk-new` (a plain directory, no `.git`): cut as `cutover/cut-tree.sh`
   does, then the changes of §7.
4. **Done.** From a clean clone with the old paths hidden: Appendix A.
5. `git init` the tree as the new repository's first commit (local only; the orchestrator).
6. **Owner's go-ahead required:** stop agents working in `~/src/oss/jk` and its worktrees; then
   `mv ~/src/oss/jk ~/src/oss/jk-java` and `git -C ~/src/oss/jk-java worktree repair`. Rename or
   retire the fleet worktrees `~/src/wt/*/jk`. Copy and curate the agent memory directories (§5).
7. Update the tooling that names the old path: the fleet skill, the briefs, the handoff file and
   the `jk-java` docs' self-references.
8. **Owner's go-ahead required:** check the outward links first (§5: the site's GitHub links, the
   release OIDC trust policy, `release-publish.sh`). Then rename `JumpKickOSS/jk` → `jk-java` on
   GitHub.
9. **Owner's go-ahead required:** `git -C ~/src/oss/jk-java remote set-url origin
   git@github.com:JumpKickOSS/jk-java.git`, and the same on the other hosts' clones.
10. **Owner's go-ahead required:** create the new `JumpKickOSS/jk`. This ends GitHub's redirect
    from the old name.
11. **Owner's go-ahead required:** push the new repository's first commit.
12. **Owner's go-ahead required:** repoint the site's links (`hosting/public/index.html` lives in
    `jk-java`; deploying it is outward), and mark `jk-java`'s README frozen with a pointer to
    `jk`, then push that.
13. Clone the new `jk` locally. Retarget the worktrees of in-flight Go work. Run the Appendix A
    checks from the fresh clone.

## 7. Changes beyond a straight copy

Java tree (`packs/java/jvm`):
- `jk.toml`: modules = the 43, `[release]` dropped (its files are not here); `[publish] scm`
  already named `https://github.com/JumpKickOSS/jk`. `jk-lock.toml` relocked (§4).
- `clients/cli/jk.toml`: `[native] enabled = "always"` removed, so `jk build` no longer links the
  old Java CLI's native image (it needed a GraalVM a clean machine lacks; the product's client is
  the Go `jk`); `jk native` still builds it. Its `[test] extra-src` (three files of
  `clients/intellij`) and `JkWireModelParseTest`, the plugin's own parse test, removed: the plugin
  stays with `jk-java`.
- `server/engine/jk.toml`: `graph` dropped from `[build] test-plugin-jars` (`plugins/graph` is not
  here); the engine tests that fork it (`GraphCompilesTest` and the like) need it back.
- `plugins/{android,grails,helidon,hibernate,intellij,javafx,jenkins-test,lint,quarkus,schema-registry}/jk-plugin.toml`:
  the manifests alone (798 lines), because a test JVM's `PluginTableRegistry` reads all 24
  first-party manifests from the workspace and fails closed on a partial set.
- `.gitignore` (`target/`) and `.jk/ci/ci-bootstrap.sha256`.
- The house rules (after the proof, the owner's decision of 2026-11-29: rules about what stayed
  behind go, rules about what came over stay). Removed with their fixtures and baseline sections
  (`jk guard freeze -Z`): `ide-client-wiring`, `cli-e2e-fast-starts-nothing`; in `ParityRules`
  the docs, workflow, scoreboard, registry and `shellcheck` rules (`test-tier-docs`,
  `engine-config-docs`, `guard-kinds-doc`, `guard-schemas-doc`, `node-pin-parity`, `ci-cadence`,
  `workflow-tee-pipefail`, `security-docs`, `speed-claims-are-generated`,
  `public-copy-names-no-host`, `curated-integration`, `stage-docs`, `doc-links-resolve`,
  `guard-letters-registry`, `charter-parity`, `shellcheck`); `WorkflowRules`; in `jk-guards.toml`
  `guard-registry-doc`, `published-installer-sh`/`-ps1`, `ship-layout-installer-jk`,
  `script-walks-never-follow-links`. Trimmed to the code that is here: `cli-test-isolated-state`
  and `cli-test-shared-store-trees` scan `clients/cli` only, `spike-cache-temp-dir` scans
  `server/engine` without its `e2e/engine` exemption, `TestEnvRules.COMPUTED` and
  `repository-locks.txt` lose their absent entries, `ci-cadence`'s checks of the bootstrap pin
  moved into `bootstrap-pin-reads-tree`; allow entries, scopes and globs naming absent paths
  pruned; `wire-prefix-pairs` allows the ten sites whose other end stayed behind (the
  manifest-only plugins, `GraphRunner`'s `##JKGRAPH:`). `.jk/ci/bootstrap-reads.txt` (the keys
  0.60.0 reads, which `bootstrap-reads-lock` holds the lock to) carried over. The 113 sites of
  18 rules then still red, all in code that came over (110 in `server/pack-host`,
  `ZincJavaCompiler` over the file cap, pack-host's third copies of `##JKIM:` and `##JKT:`), are
  fixed in the code, none frozen or baselined: names through their owners (`ManifestNames`,
  `RepositorySpec`, `CacheTree`, `OutputDirs`, `TaskNames`, `Exit`, …), JSON through `JsonFields`,
  the long methods and the five files over the cap split (`Planner` into `MemberActions`,
  `PackageActions`, `CaseLaunches`, `SiblingGraph`, `CheckVerbs`; `LangFacts`, `GraphFacts`,
  `Langs`; `ZincJavaCompiler`'s processor loaders into `ProcessorLoaders`), one definition per
  wire prefix. Plans and keys of the self-host build are unchanged but for the pack's `code`
  digest and pack-host's own POM (a test dependency). `jk guard` is red on 3 sites of one rule,
  left for the owner: `target-dir` at `Langs` (the Kotlin and KSP compile keys' `target` field,
  the JVM target) and `Projects` (`project/new`'s `target` parameter, jkd's protocol), homonyms the
  rule's own comment says take an `allow` entry with its reason, which this pass was not to add.
  `packs/java/bootstrap-reads.sh` came over for `bootstrap-reads-lock`; the guards no longer
  point at jk-java's docs or scripts. Builds leave the tree clean: four pack-host sources were
  committed unformatted, and the lock's `manifests-sha256` was not this tree's manifests' digest.
- Privacy: the owner's user name, name and employer domain in test data replaced by neutral ones
  (`/home/dev`, `C:\Users\dev`, `Ada Lovelace`, `ada@example.com`, `widgetco.com`, `TODO(ada)` in
  `KindSchemas` and its tests); `KeyContract`'s `ARTIFACT` digest re-recorded for that edit
  (`24c7f962e14e`), as its guard asks.

Go tree:
- Module `jumpkick.build/jk`; `README.md`, `AGENTS.md`, `NOTICE`, `CONTRIBUTING.md`, docs (§4, §5).
- `packs/java/build-home.sh` (the pinned release), `assemble.sh` (`$here/jvm`), `test-seed.sh`
  (new: the fixtures' packages into a build home's store), `packs/java/.gitignore` anchored (its
  unanchored `plugins/` would have dropped `jvm/plugins/` from the first commit), `licenses.toml`
  (Vue, marked, DOMPurify inside `jk-web`).
- CI (`ci.yml`, `release.yml`, `scripts/ci/java-pack.sh`): no second checkout, no installer URL; the
  pack is built from `packs/java/jvm` and the test fixtures primed into the same build home.
- `javatest.Seed` also reads the store's `repos/*/` (jk 0.60.0 writes no Maven repository) and,
  under `JK_E2E_NETWORK=1`, lets jkd fetch what is missing instead of skipping: on a fresh machine
  every Java test skipped before, CI's included.
- `internal/pipeline/ops_toolchains.go`: `jk jdk pin` writes no `[[toolchain.download]]` row without
  a URL (a found, not downloaded, JDK whose identity the catalogue lists got rows jkd then refused
  to read, so the pin was never written; `TestJavaToolchainVerbs` failed on a clean machine).
- Tests that assumed the owner's machine: `TestSelfHostJavaTree` counts the workspace's members (it
  wanted 60) and expects the IntelliJ member only when the workspace lists it;
  `TestJavaIdeMatchesOldModel` reads a later update of the recorded JDK as the same;
  `TestJavaOfflineEveryVerb` skips, saying so, when its seed build needs packages the machine does
  not hold.

## Appendix A: The clean-clone proof (2026-11-29)

**Arrangement.** `~/src/oss/jk-new` copied to `/var/tmp/k1/clone`, `git init` and one commit, then
`git clone` to `/var/tmp/k1/proof`; everything below ran in the clone. Every build and test ran
under `bwrap` (`cutover/hidden.sh`): empty tmpfs over `~/src/oss/jk`, `~/src/oss/jk-wt`,
`~/src/oss/jkd`, `~/src/oss/jkd-wt`, `~/src/wt`, `~/src/oss/jk-new`, `~/.jk`, `~/.m2`, `~/.gradle`,
`~/.jdks`, `~/.config/gh`, `~/go` and `~/.cache/go-build`, `/dev/null` over `~/.gitconfig`; a private
`HOME`, `TMPDIR`, `GOCACHE` and `GOMODCACHE` (Go modules from the proxy); `PATH` only Go, Node,
shellcheck, pwsh and the system. A write to a hidden path lands in memory. The system's Java is a
JRE, so the pinned jk installed its own JDK (Temurin 25.0.5.1); the JDK was put on `PATH` for the
tests, as `setup-java` does on CI, because jkd does not read the client's `JAVA_HOME` (plan
Status). The tests seeded their private stores from the build home (`JK_HOME`, `JK_STORE_DIR`,
`JK_M2_LOCAL` naming it, after `test-seed.sh`). Full-tree runs under
`flock -o /var/tmp/jkd-selfhost.lock`. Load average (1 min) beside each.

The last pass, from a fresh clone of the tree as it stands (2026-11-29, 02:35–02:50; an earlier
pass and the runs that found the failures section 7 fixed came before it):

| # | Step | Result | Wall | Load |
|---|---|---|---|---|
| 1 | copy, `git init`, one commit, `git clone` | 8,481 files tracked, 8,481 on disk: nothing ignored that should be tracked | 4 s | 2.5 |
| 2 | `JK_PACK_BUILD_HOME=<empty dir> packs/java/assemble.sh` | pass: 0.60.0 downloaded and verified, Temurin 25.0.5.1 installed by it, every package from Central, `Built 28 modules - took 52.0s`, plugins 2.0 s, 96 jars, 17 plugin bundles; `jk-pack-host.jar` and `describe.json` byte-identical to jkd's pack built from the same commit by the owner's installed 0.60.1-SNAPSHOT | 1 min 16 s | 2.7 → 5.0 |
| 3 | `packs/java/test-seed.sh` | pass: the fixtures' packages and the Kotlin closure into the build home's store | 9 s | 5.0 |
| 4 | `scripts/ci/checks.sh` (gofmt; vet for linux, windows, darwin; `go test -race -short ./...`; notices; shellcheck; `install.ps1` parse) | pass | 4 min 15 s | 4.7 → 19.8 |
| 5 | `go test -count=1 -v -timeout 40m ./e2e ./packs/java/...`, offline | pass: 202 passed (with subtests), 47 skipped | 3 min | 19.8 → 19.5 |
| 6 | the same with `JK_E2E_NETWORK=1 JK_PACK_JAVA_NETWORK=1` | pass: 210 passed, 39 skipped (opt-in benches, slow tests, the IntelliJ IDEA test, native image, PowerShell's .NET shim, protobuf's and Spring Boot's packages, two JDK-version subtests, `TestJavaOfflineEveryVerb`) | 3 min 18 s | 19.5 → 17.3 |
| 7 | `TestSelfHostJavaTree` on `packs/java/jvm` | pass: cold 35.0 s, tree peak 2,024 MiB (javac 1,795, host 225, jkd 72); no-op 0.35 s; after the host's idle-out 0.17 s; body edit 0.39 s; ABI edit (42 compiles) 10.4 s; jkd 62–76 MiB throughout | 62 s | 17.3 → 8.2 |
| 8 | `jk test -m server/pack-host -X --redo` with the pinned 0.60.0 | the pack host: 81 tests in 16 classes pass, with its guards. The run fails on the guards of `jk-cli` (`ide-client-wiring`, `cli-test-isolated-state`, `cli-test-shared-store-trees`, `cli-e2e-fast-starts-nothing`) and `jk-engine` (`spike-cache-temp-dir`; three `jk-guards.toml` entries naming files under `clients/intellij`, `e2e/cli`, `e2e/engine`), which scan parts of the old repository and count against its baselines. Since fixed (§7, the house rules): the same command passes, guards clean | 59 s | 8.2 → 7.7 |
| 9 | a Go module with no `jk.toml`; a `jk new -t library` project | pass: Go build 3.4 s, test 0.05 s, `jk code usages Hello` exact, no JVM started; Java build 5.1 s, test from the cache, `jk code usages Greeter` exact | 10 s | 7.7 → 6.8 |

The previous pass (02:20–02:34) differed only in step 5, which failed on four Kotlin tests offline
before `test-seed.sh` primed the Kotlin closure; its self-host build was cold 35.1 s, tree
2,056 MiB, jkd at most 70 MiB, at load 16 → 8. `main`'s last self-host runs were cold 37–39 s with
jkd 60–90 MiB, on the full 65-member tree less the IntelliJ member; one run each here, on a shared
machine, so no evidence of a gain.

Network hosts a clean clone contacts, from the build home's store and journal: `jumpkick.build`
(the pinned release and, in the store's `jumpkick` repository, the 0.60.0 engine's published
workers), `repo.maven.apache.org` and `repo1.maven.org` (Maven Central; Google's and Eclipse's
repositories are configured but their store directories stayed empty), the JDK vendor's download when no JDK 25 is on
the machine (its host is not recorded; not checked), `proxy.golang.org` (Go modules), and for the
network-gated tests whatever their fixtures resolve.

Notes:
- The old scratch proof (2026-11-28, `/var/tmp/d5-cut`, cut at `03bfc09a32`) built the same tree
  with the owner's installed jk and with 0.60.0, but had the owner's GraalVM on `PATH` (which hid
  the native-image step) and ran neither the e2e suite, the self-host build nor the Java modules'
  tests.
- Not run: Windows and macOS; a GitHub runner; `go test -tags slow`; the engine's own suite.

## Appendix B: The scripts

In `docs/design/cutover/`: `cut-tree.sh <out> <go repo> <go rev> <jk repo> <jk rev>` (commits only,
no `.git`); `trim-root.py` (modules, `[release]`); `closure.py` and `modules.txt` (§1.1);
`sizes.py` and `sizes.txt` (§1.2); `hidden.sh` (Appendix A, `K=<scratch> hidden.sh <command>`).
The old `rel-env.sh` is gone: `packs/java/build-home.sh` makes the pinned release's home.
