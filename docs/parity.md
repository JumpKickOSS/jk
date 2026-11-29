# Feature parity: the Java jk against jkd + the Java pack

2026-11-27; the Packaging and Publish rows, and `native`, `install`, `publish` and `jk run`, updated
2026-11-28 on branch `ship` (each cites the code and the test that ran it). The `test`, `format`, `guard`,
`deny`, `audit` and `publish` verbs and the Test, Format/guard/lint/audit and SBOM rows updated 2026-11-28
on branch `quality` (each names the e2e test that ran it; the summary counts below were not recounted). Old: the Java-only jk, frozen as `~/src/oss/jk-java` (`JumpKickOSS/jk-java`), at `main@27b3219738`. New: the Go tree at
`03d46bc` (plus the Java pack host, then on branch `wip/pack-host`, now `packs/java/jvm/server/pack-host` here). Everything
below was read from source. Nothing was built or run, and no row was checked against a running
system. A row is "present" only where the code does the work, not where a type or flag exists.

Path shorthands:
- **OLD** = `~/src/oss/jk-java/` (the frozen Java-only jk)
- **CLI** = `OLD/clients/cli/src/main/java/cc/jumpkick/`
- **CD:n** = `CLI/cli/CommandDispatch.java` line n (the old verb registry)
- **ENG** = `OLD/server/engine/src/main/java/cc/jumpkick/`
- **MCPO** = `ENG/engine/http/mcp/tools/`
- **PH** = `packs/java/jvm/server/pack-host/src/main/java/cc/jumpkick/pack/`
- New paths are relative to this repository.

Status words:
- **same**: the new system does what the old one did.
- **better**: it does more, or does it better.
- **partial**: some of it is there; the row says what is missing.
- **absent**: not there at all.
- **dropped**: removed on purpose, with the place the plan says so.

Sizes are what the Java pack, or the Go core, would need. **S** is days, **M** a week or two, **L**
more. "Reuse" names old classes the pack host could call as a library, as it already does for
parsing, resolution, compilation, packaging and the test runner (it imports about 70 of them).

## Summary

| Section | same | better | partial | absent | dropped | rows |
|---|---|---|---|---|---|---|
| 1. CLI verbs and flags | 12 | 3 | 51 | 13 | 1 | 80 |
| 2. Build features for Java | 44 | 4 | 52 | 11 | 1 | 112 |
| 3a. MCP tools | 12 | 5 | 25 | 1 | 1 | 44 |
| 3b–e. Graph, anchors, refactoring, agent wiring | 9 | 5 | 15 | 6 | 0 | 35 |

Recounted from every row's status cell after wave C was merged (branch `integ`, worker I4,
2026-11-28): 31 absent and 143 partial of 269 (C4 had counted 43 and 136, C5 54 and 127, each on
its own branch). Earlier notes follow.

Recounted after wave D was merged (branch `integ`, worker I5, 2026-11-28), by the status cells:
**28 absent and 148 partial of 276** (77 same, 20 better, 3 dropped). From wave C's 31/143 of 269:
D5's `tool`/`jkx`, `trust` and `auth` left absent for partial, D4 and D2 added better rows, D6 the
macOS and Windows rows (partial).

Recounted on branch `zero` (worker D5, 2026-11-28) by the status cells, the same way: 28 absent,
146 partial of 270. `tool`/`jkx`, `trust` and `auth` moved from absent to partial; the new row is a
repository with no `jk.toml` (better). Git and path dependencies, affected tests and the per-class
cache's cross-key half did not move.

Branch `surface` (worker D4, 2026-11-28): two rows added to 3a, both better (new): every tool
reachable from any host through `skill(tool=…)`, and safe-edit tokens; the agent-wiring row in 3e
moves from same to better (14 hosts, machine-wide mode, doctor runs the hooks, re-applied after an
update, `-R` proven to leave nothing). 31 absent and 143 partial of 271; no row lost.

Recounted on branch `rest` (worker C5, 2026-11-28) by the status cells after its rows moved:
quarantine and the per-class cache (section 2), flaky, web, the code verbs and test's flags
(section 1), flaky, move and pull_up (3a), move and pull up (3d).

Recounted by status cell after branches `ide`, `ide-rel`, `ide-ship` and `ide-imp` (worker C4,
2026-11-28): 43 absent and 136 partial of 269, from 62 and 122. Before that, counted from the rows after wave B was merged (branch `integ`, worker I3, 2026-11-28): every row of
sections 1, 2 and 3 by its status cell (wave B's workers had recounted only the rows they moved;
two rows with a bare `|` in code had broken their table and are escaped; nine verb rows of section 1 (add, remove, lock, update, outdated, why, tree, skill,
agents) still said absent though the verbs exist since wave A: now partial, their flags not
re-audited).

In section 2, "same" includes three rows where neither system has the feature: composite builds,
jpackage and network denial.

The core loop is at parity or better: `jk build`, `jk test` (default suite), `jk run`, the
incremental compiler, Error Prone and NullAway, the jars, the journal, ETA, and crash and memory
robustness. Much around that loop is still absent: the forecast half of
explain; IDE sync (`jk ide`, `sync`, BSP, the IntelliJ model, the VS Code route) and the release
verbs are partial (branches `ide`, `ide-rel`, `ide-ship`). Watch, self-update, the remote cache, toolchain management and the
housekeeping verbs are partial (branch `verbs`); templates, `jk new` and a Maven import are partial
(branch `lifecycle`); guard is partial and audit and deny the same (branch `quality`).

The agent surface is behind where it matters most:
- Java has exact graph facts from the compile (report `jk:graph`, branch `java-facts`). Under
  `build -S` the tests are compiled in the background after the first graph question (branch
  `refactor`): about 35 s later on jk's tree they are exact.
- Four of the five refactorings exist: rename and safe delete (branch `refactor`), a static move
  and pull up (branch `rest`); extract interface does not, nor an instance move, a type move or a
  package rename.
- Only env and config anchors are extracted.
- Agents are wired (`jk agents`, branch `agents`); 3 of the 11 skill topics are not ported.
- The agent bench's tier 0 (scripted) and the graph-retrieval questions run on both systems; tiers 0
  and 1 with a model ran on 2026-11-29 (`e2e/BENCH.md`, "Agent bench, tier 1"): the Go jk is behind the
  Java-only jk on the three Java tier-1 tasks (commons-lang's test sources do not compile on jkd: the
  JMH annotation processor; petclinic's Spring Boot table is refused, so it was not run).

(Sections 3a–3e and the summary rows for them were updated on branch `agents`, 2026-11-28; the
rest of this file is as of the date above.)

---

## 1. CLI verbs and flags

The old registry is `CLI/cli/CommandDispatch.java:140-220`. The new command tree is
`cmd/jk/daemon.go:97-138`, plus `journalCommands`, `webCommands`, `codeCommand` and
`toolCommands`. For every absent verb I searched the new `Name:` entries, the alias map
(`cmd/jk/client.go:131-134`), and the client methods jkd answers (`internal/daemon/session.go:110-175`,
`protocol/methods.go`) for the verb name and its old aliases.

The plan drops no verb on purpose. Section 6 moves JDK and tool installs, auth and login behind jkd
(`docs/plan.md:183-185`), but no client method or verb for any of them exists yet.

Bugs found while checking:
- `jkx` was broken (it said it was not available); since branch `zero` it runs a tool by coordinate
  through `tool/resolve` (row 147).
- `-r/--redo` and `-M/--no-timeline` are parsed and never read (`cmd/jk/client.go:85,91`).
- `BuildRequest.Profile` has no flag that sets it.
- The CLI never sets `BuildRequest.Tests`.

| Verb (notable flags) | Old | New | Status |
|---|---|---|---|
| global options (-F -r -O -a -q -v -x -M -u -B -Y -z -k -D -H -C -j -o -y; JVM -K -J -G -Q) | `CLI/cli/api/GlobalOptions.java:284-312` | `cmd/jk/client.go:82-116` | partial: -r redoes as -F does (jkd verifies fetched packages by digest, so there is no "without re-fetching"); -M is accepted, hidden and ignored (jkd writes no timeline profile); the JVM flags are gone (moved to pack sections, comment client.go:79-81); `-O json` is refused (plan Status, Phase 1) |
| build (-S -p -m -T -c -N -d --verify-cache -f/-e affected -R -i, test flags) | `BuildVerbCommand.build()` CD:202 | `cmd/jk/job.go:26-39` → `job/submit` → `internal/pipeline/run.go:55` | partial: only -m, --continue, -S and -j are sent; no profile, affected, variant, cache-dir or verify |
| test (-S class#method, -s suite, -A, -I/-E tags, -T coverage, -U debug, --rerun, -X, --quarantined, -f affected) | `CLI/command/pipeline/TestVerb.java:95-105` CD:208 | `cmd/jk/job.go` (`testSelectionOpts`: -S, --case, -s, -A, -I, -E, -T, -U, --quarantined, -X, --rerun; `debugAddress`) | partial: -S/--case/-s/-A/-I/-E/-T/-U and -p work for Java end to end (`TestJavaTestSelection`, `TestJavaCoverage`, `TestJavaDebugTestJVM`); --quarantined runs the quarantine's containers (`TestJavaQuarantine`); -X sends the -m members as `tests.onlyMembers` (refused without -m) and --rerun as `BuildRequest.rerunTests` (every test action runs, the rest stays cached; unit-tested in `internal/pack`, neither run end to end on a fixture); no -f affected |
| run [args] (-T main, -w with; runs a coordinate, script, git repo or URL) | `CLI/command/toolchain/ToolRunCommand.java:69-81` CD:196 | `cmd/jk/run.go:21-53`, `internal/pipeline/program.go` | partial: the workspace program only |
| compile | `CompileVerb.java:37` CD:199 | — | absent |
| watch {compile,test,build,run} | `CLI/command/pipeline/WatchCommand.java:45-68` CD:201 | `cmd/jk/watch.go` (branch `verbs`; `TestWatchBuild`, `TestWatchLoopCancelsAndReruns`) | partial: build (tests skipped, as jk did), test and run; a polling watcher (no file-event dependency), `--debounce-ms` (150), a change cancels the job in flight (jk let it finish); `watch run` stops and restarts the program. No `compile` subverb, no Spring DevTools restart, no `--no-sidecars`, no re-exec on a newer client |
| dev | `DevCommand.java:27` CD:200 | — | absent |
| native | `NativeVerb.java:57` CD:210 | `cmd/jk/daemon.go` (`jk native`) → `java:native` (`PH/Shipping.java`, `NativeImageDriver` in `PH/ShipOps.java`), reachability metadata (`PH/Reachability.java`, branch `ide-ship`) | partial: links the member's main with its GraalVM or `GRAALVM_HOME`, the lock's `[native] metadata-repository` pin and its matched directories ahead of `[native] args` (`TestJavaNativeReachability`; native-image itself not run with them); no `--main`/`--graal` flags, heap retries or shared libraries; `jk build` never links one, even with `enabled = "always"` (the owner: opt-in) |
| image (--registry --tag --tarball --sigstore) | `ImageVerb.java:43,64-70` CD:212 | `jk image` → `java:image` (`PH/Images.java`: the old image-builder plugin over Jib, settings from `ImagePlans.buildConfig`, made public; branch `ide-ship`) | partial: `--registry --tag --tarball --main --docker-executable`; `TestJavaImage` against an in-memory loopback registry (tarball layers and a pushed manifest). Refused loudly: `--sigstore`, Dockerfile images, a base whose Java is too old. Not done: AOT cache, the lib-dir layout, the base digest pin, jkd-held registry logins (Jib reads the old credential store); never run in a container engine; an image for every member with a main, where the old one took one module |
| train | `TrainVerb.java:41` CD:211 | — | absent |
| assemble (--fat --minified) | `AssemblyCommand.java:39-62` CD:203 | `jk assemble` (alias `assembly`) → `BuildRequest.assemble`, the override applied as the old one did (`JkBuildParser.withArtifactOverride`; `PH/Bundles.java`, branch `ide-ship`) | partial: `--fat` and `--minified` (the old minified plugin, R8, forked as the packager), a refusal naming `--fat` when nothing bundles, offline `--minified` fails loudly; `TestJavaAssemble`, opt-in `TestJavaMinified` (R8 from Google's Maven). No `--write-config` |
| javadoc | `JavadocCommand.java:23` CD:204 | `jk docs`, and `jk javadoc` through the pack's `verbAliases` (describe.json; the client reads them as it reads toolchain kinds, `cmd/jk/packverbs.go`) → `java:javadoc` for every library, no tests (branch `ide-ship`) | same: `TestJavaDocsVerb` |
| install | `ToolInstallCommand.java:69` CD:197 | `cmd/jk/daemon.go` (`jk install`) → `java:install` (`PH/Shipping.java`, `InstallPlans.installToM2` in `PH/ShipOps.java`) | partial: a project's jar, POM and sources/javadoc jars into the Maven local repository under jk's slot policy; no `--destination jk`, `--m2-dir`, launcher shims (`--bin`), coordinates or tool installs |
| publish (-R --allow-snapshot --dry-run) | `PublishCommand.java:51-73` CD:194 | `cmd/jk/job.go` (`-R`, `-s/--allow-snapshot`, `-U/--dry-run` → `BuildRequest.publish`) → `java:publish` | partial: Maven repositories as jk does, with the CycloneDX and SPDX SBOMs and the DSSE-signed SLSA provenance beside the jar (`PH/ShipEvidence.java`, `TestJavaShip`); Central gets the bundle but no Portal upload; no Sigstore; the non-release-tree and path-dependency refusals are not made |
| release (--major/--minor/--patch --publish --undo) | `ReleaseCommand.java:66-110` CD:198 | `cmd/jk/release.go` (branch `ide-rel`): `[release]` read by the core, the install, lock and publish jobs, `--undo` through the new `uninstall` job (`PH/Uninstall.java`, `InstalledRelease.withdraw`) | partial: tag, version moved in `jk.toml`, siblings and `[release] files`, relock, commit, push, the tag published from a detached checkout (`--publish ci\|local\|none`, `--no-push`, `--dry-run`); `TestJavaRelease` (the old `ReleaseCommandTest` cases in a throwaway repo, a bare remote and a loopback repository). Not done: `local` is never inferred (the core cannot read `[java.publish] repository`), no credential check before tagging, no remote-claim check, no `--destination`, no group-root tag prefix |
| selective (--since --plan) | `SelectiveCommand.java:71-85` CD:207 | `cmd/jk/ops.go` `selective resolve\|run` → `build/affected`, `internal/pipeline/affected.go` (`TestHousekeepingVerbs`) | partial: `--since` (git diff from the merge base, plus uncommitted and untracked: jk took only the committed range) or `--files`; members widened over the manifests' uses and the edges packs report (go.mod replaces); `resolve --tests` and `run test --tests` add the test containers the code graph links to the change. No `prepare` / `--plan` file with content hashes |
| clean | `CLI/command/system/CleanCommand.java:51` CD:140 | `cmd/jk/ops.go` → `workspace/clean`, `internal/pipeline/ops.go` `Clean` (`TestHousekeepingVerbs`) | partial: the output tree, or `-m` members' parts and their action state; `--dry-run`; refused while a job holds the workspace; the caches are kept, so the next build restores. No `-A/--keep-artifacts`, no test-sandbox homes (jkd keeps none), no `node_modules` under `--force` |
| format (--check --style) | `FormatCommand.java:51-71` CD:209 | `cmd/jk/job.go` (`--check`, `--style` → `BuildRequest.format`) → `java:format` (`PH/Planner.java` `format`, `formatStyles`) | partial: `--style` takes a preset or a Java/Kotlin style name (`TestJavaFormatStyles`, network); no `--java-style`/`--kotlin-style`/import flags (language words: the one neutral `--style` sorts them); Java, Kotlin (ktfmt), Groovy and Scala since branch `langs` (`FormatPlans.formatSpec`, a new public overload over jk's own source walk; `TestJavaFormatKotlin`; scalafmt untested); 1.5 s slower on jk's tree (`e2e/BENCH.md`). Findings: the Java-only jk on the same tree reports the same 37 unformatted files and the same `MiniJsonTest.java` parse error (its summary counts only the error); offline without the formatters' jars jkd says so in words (`TestJavaFormatOfflineSaysWhy`, branch `jvmfacts`) |
| guard (--reason --retire --accept-scope --schema) | `GuardCommand.java:51,92-96` CD:178 | `cmd/jk/job.go` (`guard [explain [<rule>] \| freeze <rule>]`, `-W`, `-Z`, `--accept-scope`, `--schema` → `BuildRequest.guard`) → `java:guard` (`PH/Quality.java`, `PH/GuardRun.java`) | partial: every rule, explain, schema, freeze/retire/accept-scope, SARIF; format first under `[format] enforce` (`internal/pipeline/formatfirst.go`); no `test`, `commit-msg`, `docs` or `hooks` subcommands (`TestJavaGuard`); green lanes replay over the same inputs as jk's lane verdicts (branch `solid`, `TestJavaGuard`): the second run on jk's tree 1.9 s, 17 CPU-s against the Java-only jk's 4.7 s, 21 |
| sync | `SyncVerb.java:35` CD:169 | `cmd/jk/ide.go` `jk sync [-s]` → `deps/sync` (`internal/pipeline/ide.go`): the lock as a build keeps it, every resolved package file laid down under its own name, `-s` the sources through the packs' `ide/model` | partial: `Synced: N fetched, M up to date`, `--offline` says what is missing and fails; `TestJavaIde`. Plugins, tools and JDKs the lock pins are not fetched (the old sync put those on disk too) |
| jshell / repl | `JshellCommand.java:41-59` CD:161 | — | absent |
| new / create (-l -t …) | `CLI/command/project/NewCommand.java:60-70` CD:217 | `cmd/jk/project.go` (`-W -U -l -t -p -L -e -P -N --dry-run`) → `project/new` (`internal/pipeline/project.go`) → `PH/Projects.java` (`NewProjectOps.create`, then the pack's rewriter, `packs/java/bin/jk-manifest-rewrite`); a member is listed in the root's `[workspace] members` by jkd (`workspace.AddMember`); a project of its own is wired for agents (`agents/setup`); `TestJavaNew`, `TestJavaNewEveryTemplate` | partial: no interactive form on a terminal (the flags and the template's defaults answer it, as the old one did without a terminal), no `--frontend`, no `-l node`, no first code graph, no workspace-group join offer; warm 0.25–0.29 s against the old 0.44 s (load 8, one series each). Every Java template `jk new` lists (`java/app`, `java/library`, `java/spring-boot/hello`, `java/spring-boot/webmvc`) builds and passes its tests offline from a seeded store with every request routed to a recording proxy that saw none (branch `solid`, `TestJavaNewEveryTemplate`, which now fails on any non-pass and on any request); Spring Boot hello's first `jk test` online from an empty store 7.1 / 8.3 s against the Java-only jk's 8.5 / 7.8 s (load 13–14, two each). After wave C's integration (worker I4, the same test, offline from copies of this machine's stores, every request to a recording proxy): 10 of the 13 templates `jk new` lists pass (`groovy/app`, `java/app`, `java/library`, `java/micronaut/hello`, both `java/spring-boot`, `kotlin/app`, `kotlin/library`, both `kotlin/spring-boot`); `kotlin/micronaut/hello` fails its test (Micronaut's beans come from kapt or KSP, which the pack does not run: the plan now warns); `scala/app` and `scala/library` cannot resolve Scala 3.10.0 offline (its resolve lists `scala3-interfaces`' versions, a listing no store here holds; they had passed by reaching Central past the offline gate, 489 requests, now none). Branch `jvmfacts` (same test and seed, load 20–50): **13 of 13** pass offline with no request sent: `kotlin/micronaut/hello` through KSP, and the Kotlin, KSP and Scala closures planned under an offline session when the pack is offline (they had asked for version listings the gate refused). Templates jk ships outside the picker (`java/cli`, `java/plugin`, `spring-boot/mcp`, …) were not run |
| init | `InitCommand.java:22` CD:218 | `cmd/jk/project.go` (`jk init` = `jk new .`); `TestJavaNew` does not run it, run by hand | partial: as `new`; no `init` of a Node project |
| template lint | `TemplateCommand.java:13-23` CD:219 | `cmd/jk/project.go` (`jk template lint`, `jk template list`, new) → `project/lint` → `TemplateLint.run` (`PH/Projects.java`); `TestJavaNew` | same (plus `template list`) |
| add (scopes, --ver) | `AddCommand.java:69` CD:170 | `cmd/jk/deps.go` `jk add` → `deps/edit` | partial: the verb exists (wave A); this row was left absent and its flags were not re-audited against the old ones in the wave B integration |
| remove | `RemoveCommand.java:44` CD:171 | `cmd/jk/deps.go` `jk remove` → `deps/edit` | partial: the verb exists (wave A); this row was left absent and its flags were not re-audited against the old ones in the wave B integration |
| lock | `LockCommand.java:75` CD:168 | `cmd/jk/deps.go` `jk lock` (a lock job, building nothing) | partial: the verb exists (wave A); this row was left absent and its flags were not re-audited against the old ones in the wave B integration |
| update (--dep --major --git) | `UpdateCommand.java:71` CD:172 | `cmd/jk/deps.go` `jk update` | partial: the verb exists (wave A); this row was left absent and its flags were not re-audited against the old ones in the wave B integration |
| outdated | `OutdatedCommand.java:66` CD:173 | `cmd/jk/deps.go` `jk outdated` → `deps/outdated` | partial: the verb exists (wave A); this row was left absent and its flags were not re-audited against the old ones in the wave B integration |
| why | `WhyCommand.java:38` CD:154 | `cmd/jk/deps.go` `jk why` → `deps/why` | partial: the verb exists (wave A); this row was left absent and its flags were not re-audited against the old ones in the wave B integration |
| tree | `TreeCommand.java:62` CD:153 | `cmd/jk/deps.go` (`jk deps`) → `deps/tree` | partial: the verb exists (wave A); this row was left absent and its flags were not re-audited against the old ones in the wave B integration |
| deny | `DenyCommand.java:38` CD:175 | `cmd/jk/daemon.go` (`jk deny`) → `java:deny` (`PH/Quality.java`, `PH/QualityOps.java`: jk's `PolicyChecker`) | same: sources and licence allow/deny lists over the member's lock rows (`TestJavaAuditDeny`) |
| audit (--severity --vex) | `AuditCommand.java:54` CD:177 | `cmd/jk/job.go` (`--severity`, `--vex`; hidden `--advisories`, `--as-of`) → `java:audit` (`PH/QualityOps.java`: jk's `OsvAuditor`, `AuditVex` moved to client-io) | same: OSV batch and details, `[audit] ignore` with expiry and aliases, severity threshold, OpenVEX, refused offline (`TestJavaAuditDeny`, a loopback OSV); OSV's queries go through jkd's `fetch/get` (POST for the batch, `PH/JkdHttp.java` under jk's `Http`), so jkd's proxies and offline setting apply (branch `solid`; `TestJavaAuditDeny` passes, the POST path itself is unit-tested in `TestRegistryFetchPost`) |
| verify (rebuild and diff) | `VerifyBuildCommand.java:64` CD:176 | `cmd/jk/verify.go` over `build/explain` outputs (branch `ide-rel`) | partial: the newest run's package outputs against a scratch copy rebuilt with every action redone, by member, step and name; exit 0, 1, 66; `TestJavaVerify`. Outputs compared by record digest, not unpacked; the rebuild uses the same action keys, so it may refresh the user's cache records (the old one kept them apart); a `jk test` that packaged nothing as the newest run answers 66 |
| explain (--run --graph) | `ExplainCommand.java:76` CD:157 | `cmd/jk/ops.go` → `build/explain`, `internal/pipeline/explain.go` (`TestHousekeepingVerbs`) | partial, and a different question: why each step of a run ran, each compared with its newest earlier run (first run; same key, its record failed, was pruned or never stored; or the keyed inputs, environment, toolchain or producer that moved, by name). jk's was a forecast (what a build would do, the plan table, ETA, `--graph`); there is no forecast |
| graph build / path / neighbors | `GraphCommand.java:24-60` CD:155 | — | absent (`code status --refresh` covers part of build) |
| code usages (-t transitive, -L max-hops, -b, -g scope, -S source-set) | `CLI/command/project/CodeCommand.java:39-48` | `cmd/jk/code.go` → `graph/usages`; with -t or -L the MCP `usages` tool (`callTool`, `TestJavaCodeVerbs`) | partial: --budget, -t, -L; no -b, -g scope or -S source-set |
| code find (-t kind, -p visibility, -E -I -A annotated -l library) | `CodeCommand.java:87-99` | `cmd/jk/code.go` → `graph/find`; with -p, -E, -I or -A the MCP `find` tool (`TestJavaCodeVerbs`) | partial: -t/--kind, -p, -E, -I, -A, --budget; no -l library |
| code read / query / rules | `CodeCommand.java:67-85,146` | `cmd/jk/code.go` `jk code read [--view]`, `jk code query` → the MCP `read` and `query` tools (`TestJavaCodeVerbs` runs read) | partial: read and query; no rules |
| code rename / delete / move / pull-up / extract-interface | `CodeCommand.java:50-65,110-140` | `cmd/jk/code.go` → the MCP tools of the same names (`internal/refactor`), the same answers (`TestJavaCodeVerbs`, `TestJavaMove`, `TestJavaPullUp`) | partial: rename, delete, move (static members), pull-up; extract-interface is not served and fails saying so |
| code outline / impact / status | — | `cmd/jk/code.go:36-53` → `graph/outline`, `graph/impact`, `graph/status` | better (new) |
| jdk (list install ensure update pin default graal home uninstall verify) | `CLI/command/toolchain/JdkCommand.java:13-40` CD:182 | `cmd/jk/toolchain.go` `jk toolchain …` → `toolchains/*`, `internal/pipeline/ops_toolchains.go`; any kind a pack declares is a verb, so `jk jdk …` works (`TestJavaToolchainVerbs`) | partial: list, install, ensure, home, pin (a `[[toolchain]]` row in jk-lock.toml, soft or `--exact`, per member: it binds Java builds), uninstall (jk's installs only), verify (each install still reports its version; the pins name installs). No update, default, graal or update-shell; `install` of a JDK the machine lacks was not run (the catalog needs the network) |
| node / nvm | `NodeCommand.java:13-40` CD:183 | — | absent (Phase 5 not started) |
| npx / npm | `NodePassthroughCommand.java:37` CD:184-185 | — | absent |
| tool install/list/uninstall/run/dir (+ jkx) | `ToolCommand.java:13-29` CD:186 | `cmd/jk/tool.go` → `tool/resolve` (client and pack method) → `internal/pipeline/tools.go` asks each pack that serves it; `PH/Tools.java` resolves a Maven coordinate with jk's own `ToolResolver` and `ToolCoordSpec` (POM walk, jars into jk's store through jkd's fetch, Main-Class or `--main`, a published native binary first) to `java -cp … Main` on the host's JDK; install writes `<home>/tools/<name>/tool.json` and a launcher `<home>/bin/<name>` (`.cmd` on Windows) (branch `zero`, `TestJavaToolRun`: jkx, install, list, the launcher, dir, uninstall; run with `JK_E2E_NETWORK=1`) | partial: coordinates only (`g:a:v`, `g:a@sel`, `g:a` = latest); no URL jars or scripts (the trust gate is there, then "not built" loudly), no JBang catalog names, workspace-module or git targets, no `--with` run end to end (sent, unit-free), the tool runs on the pack host's JDK, not a requested one. Measured warm `jkx google-java-format --version`: 0.30 s (load 72) | — |
| trust | `TrustCommand.java:37-47` CD:187 | `cmd/jk/tool.go` (`jk trust add\|remove\|list`), `internal/trust` (the Java engine's `TrustedSources` rules and file, `<home>/state/trusted-sources.toml`; its test cases ported); `jk tool run <url>` refuses an untrusted URL with exit 2 and the prefix to add (`TestJavaToolRun`) | partial: source prefixes only; no `trust plugin` (nothing in jkd loads a third-party plugin by id yet), no `trust import` (JBang); a trusted URL still cannot run (above) | — |
| shell | `ShellCommand.java:35` CD:163 | `cmd/jk/shellenv.go` `jk shell` | same: `$SHELL` with the project's toolchains active (any kind, not only the JDK); no `--jdks-dir` |
| activate / deactivate / hook-env | `ActivateCommand.java:59` CD:215,162,164 | `cmd/jk/shellenv.go`, `toolchains/list` with `activate` (`TestShellHook`, `TestHookLinesRoundTrip`) | partial: `activate <shell>` prints the hook (bash, zsh, fish, pwsh; prompt and cd), `hook-env` undoes the last project's changes (`__JK_DIFF`) and applies this one's, never starting a daemon. `activate` with no shell prints the line to add instead of writing the rc block; only bash was run |
| wrapper | `WrapperCommand.java:29` CD:143 | `cmd/jk/wrapper.go`, `cmd/jk/wrapper/jk.sh`, `jk.bat` (`TestSelfUpdate`) | partial: the user's jk, else one on PATH, else install.sh from `JK_INSTALL_URL`; no `jk-min` floor from the lock; `jk.bat` never run |
| import (Maven, Gradle) | `CLI/command/interop/ImportCommand.java:53` CD:193 | `cmd/jk/project.go` (`-t -R -P -e -U`) → `project/import` (the pack whose descriptor gives the file the role `import`) → `ProjectImport.run` (`PH/Projects.java`; POM parents and BOMs through jkd's fetch), then the rewriter; agents wired after; Gradle's distribution and checksum through jkd's `fetch/get` (`PH/ToolDownloads.java` over a new public `ToolProvisioning.Fetcher`), Gradle under the host's `--gradle-user-home` (`GradleModelQuery.provisioning` overload; branch `ide-imp`) | partial: Maven and Gradle run end to end (`TestJavaImport`, `TestJavaImportGradleScript`: jk's script scanner, no Gradle run, the same `jk.toml` as the old import's; `TestJavaImportGradleBuild`: a multi-project build evaluated by a real Gradle served on loopback, then `jk build`); the old importer's 98 tests pass in a private home. Gradle's own dependency fetches during evaluation and a JDK it lacks still go straight to the network; the pins are not raised against a solve (`PinRaise.NONE`) |
| mvn / gradle passthrough | `MvnCommand.java:46`, `GradleCommand.java:32` CD:213-214 | — | absent |
| export gradle / maven / bom / idea | `ExportCommand.java:15-27` CD:192 | `cmd/jk/export.go` `jk export <format> [-e] [--dry-run] [-S scope] [-t out] [--option k=v]` → `project/export` (`protocol/export.go`, `internal/pipeline/export.go`: jkd writes the files, inside the workspace, all or none) → `PH/Exports.java` (jk's `GenerateOps.generate` with a new `Locks` overload; branch `ide-imp`) | partial: maven (`pom`), gradle and bom byte-identical to the Java-only jk's on the old test's fixtures (9 files), `TestJavaExport` (the old `ExportCommandTest` cases); `idea` refused, pointing to `jk ide --idea`; a missing `jk.toml` exits 2, not 66; `export bom` at a root that is no member refuses (not tested) |
| ide / vscode (--print-model) | `IdeCommand.java:47`, `VscodeCommand.java:24` CD:190-191 | `cmd/jk/ide.go` `jk ide [-p] [-i] [-s]`, `jk vscode`, `jk idea` → `ide/model` (`protocol/ide.go`, `internal/pipeline/ide.go`: sync, toolchains bound, then the packs) → `PH/IdeModels.java`: jk's `IdeOps.ideModel` through a new public overload (`IdeOps.Sources`: locks, jars, JDK homes and siblings handed in) and jk's `IdeGenerators` (branch `ide`) | partial: `--print-model` prints jk's `IdeWireModel`; on `javatrio` 38 of 38 fields match the Java-only jk's, `libEntries` as a subset (the old one's workspace lock gives lombok to modules that do not declare it), `TestJavaIdeMatchesOldModel`; the IntelliJ plugin's own `JkProjectGraph` builds the same project from both but those two rows, `TestJavaIdeIntellijGraph` (opt-in, an IntelliJ distribution); jars are jkd's named package files, sources fetched through jkd into the pack's cache, SDK pointers in the pack's directory, never `~/.jdks`; `.idea`, `*.iml`, `.vscode`, Eclipse metadata and `.bsp/jk.json` written (`TestJavaIde`). Not done: a battery's provided jars (`ProvidedJars.NONE`: Android, IntelliJ batteries are refused anyway), Scala closures, `kind = "tests"` sibling upgrades, `[java.test.suites]` declared suites (jk's `IdeSourceRoots.suites` reads the flat format) |
| bsp | `BspCommand.java:40`, `CLI/cli/bsp/*` CD:205 | `cmd/jk/bsp.go` `jk bsp [serve\|install]`, `internal/bsp` (a neutral server: the packs' answers relayed, compile and test as jkd jobs, diagnostics published and cleared); the answers from jk's own builders (`BspAnswers`, a new public facade in `CLI/cli/bsp`, made by `PH/IdeModels.java`) | partial: initialize, buildTargets, sources, resources, dependencySources, dependencyModules, outputPaths, javacOptions, scalacOptions, jvmRun/TestEnvironment, inverseSources, compile, test (suite targets), reload, cancel; `TestJavaIde/bsp` (a BSP client over stdio against real jkd), `internal/bsp` unit tests. `buildTarget/run` and debug sessions refused (runProvider not advertised); no test-case data or debug data kind; test `arguments` not passed on |
| mcp | `McpCommand.java:39`, `CLI/cli/mcp/McpBridge.java` CD:206 | `cmd/jk/tools.go:54,595`, `cmd/jk/internal/mcpbridge` | same |
| skill | `SkillCommand.java:29` CD:149 | `cmd/jk/agents.go` `jk skill` | partial: the verb exists (wave A); this row was left absent and its flags were not re-audited against the old ones in the wave B integration |
| agents / agent-hook | `AgentsCommand.java:29`, `AgentHookCommand.java:23` CD:165-166 | `cmd/jk/agents.go` `jk agents`, `jk agent-hook` | partial: the verb exists (wave A); this row was left absent and its flags were not re-audited against the old ones in the wave B integration |
| doctor (--fix --engine --verify-linked) | `DoctorCommand.java:74` CD:174 | `cmd/jk/tools.go:47,327` | partial: no flags, no --fix |
| cache dir/usage/clean/nuke/search | `CacheCommand.java:71-87` CD:180 | `cmd/jk/ops.go` → `storage/usage`, `storage/clean` (`TestHousekeepingVerbs`) | partial: dir, usage (each cache's size, the budget, the last prune), clean (the retention pass now; `-t/--older-than`, `-U/--dry-run`), nuke (stops the daemon, then deletes the caches; `-y`). No `--m2` clean, no `-s` hit-rate figures, no search |
| storage | `StorageCommand.java:54-68` CD:181 | `cmd/jk/ops.go` `jk storage` | partial: every part of the jk home with its size; jkd has one home, not a separate store, so no dir/clean/nuke of its own |
| repo search/refresh/login/logout | `RepoCommand.java:34-45` CD:189 | `cmd/jk/repo.go` (`login [-s user] [--url …]`, `logout`, `list`) into `internal/creds` (the Java engine's record, owner-only, the secret on stdin); `TestRepoLogin`, `TestJavaShip` (publishes with the login `jk repo login` stored) | partial: login and logout (and a new `list`); no search or refresh; `login <id>` needs `--url` unless the id is a host (the core reads no pack's repository table); no keychain |
| auth login/logout/status/token | `AuthCommand.java:24-35` CD:179 | `cmd/jk/auth.go`, `internal/creds/forge.go`: tokens by host in `<home>/creds/forge/<host>` (the Java `TokenStore` layout, owner-only); found as jk did: `JK_<KIND>_TOKEN`, the forge's variables, its CLI (`gh`, `glab`; off with `JK_FORGE_CLI=0`, which the e2e harness sets), the store (`TestForgeAuth`, made-up tokens in a private home) | partial: `--with-token` only (the device flow says it is not built), no keychain (a keychain record is refused with a message), and nothing in jkd consumes a forge token yet (no git dependencies, no template clones through jkd) | device flow: `DeviceFlow`. **S** |
| library | `LibraryCommand.java:13-28` CD:188 | — | absent |
| env (--all --export) | `EnvCommand.java:40` CD:167 | `cmd/jk/tools.go:39-45,138` | same |
| jobs / activity | `ActivityCommand.java:46-52` CD:147 | `cmd/jk/ops.go` `jk jobs` (aliases activity, builds) | same: the live and queued jobs, then the recent runs (`-n`) |
| cancel | `CancelCommand.java:38-43` CD:150 | `cmd/jk/ops.go` `jk cancel [jid]` (alias kill) → `job/cancel` | same: one job, or every job of the workspace |
| results (--all --details) | `ResultsCommand.java:39` CD:148 | `cmd/jk/journal.go:119-125` → `history/last` | same |
| engine start/stop/status/rotate-token | `EngineCommand.java:13-28` CD:141 | `cmd/jk/daemon.go:102-124` (`daemon`, alias `engine`) | partial: no rotate-token, no stop --all/--pid; adds restart |
| daemon install-service / uninstall-service | none (the old jk had no service install) | `cmd/jk/service.go`, `internal/service` (systemd `--user` unit, launchd LaunchAgent, Task Scheduler logon task, each with crash restart); `start`, `stop`, `restart`, `status` and the client's auto-start go through the unit when one owns the home (`docs/design/daemon-service.md`) | better: unit text and manager commands table-tested for all three platforms on any host, `TestDaemonService` (e2e, dry-run hook); a real `systemctl --user` install, `kill -9` restart, stop, uninstall run once on Linux (branch `release`); launchd the same on macOS, `kill -9` restarted in 2 s (branch `ports2`); Task Scheduler installs, runs and uninstalls on Windows 11 but does not restart a killed jkd (`RestartOnFailure` is for a failed start) |
| status (-g; project and cache) | `StatusCommand.java:59-64` CD:152 | `cmd/jk/daemon.go:119,143` → `daemon/status` | partial: daemon only |
| web (--no-open --with-token) | `WebCommand.java:47` CD:220 | `cmd/jk/web.go` (`TestHTTPSurface`) | same: prints the signed address and opens it at a terminal (`$BROWSER`, else open/xdg-open/rundll32; `JK_NO_BROWSER=1` never); `-n/--no-open`; `-O jsonl` opens nothing and carries the token only with `-T/--with-token`. The browser opening was not run (the e2e output is a pipe) |
| the dashboard offline | the old dashboard is served by the engine | `web/static/vendor` (ECharts, Monaco, mermaid, viz-js, Asciidoctor, marked, DOMPurify, Vue, the JetBrains Mono webfont; each with its licence, `web/static/vendor/README.md`), CSP with no other origin (`internal/httpapi/static`) | same: a headless browser against jkd made 103 requests, all to 127.0.0.1 (branch `release`); `TestPolicyNamesNoOtherOrigin` and the vendor checks in `web/embed_test.go`. jkd grows by 21.7 MB. The file viewer pane itself was not opened (the Go daemon does not serve the files API) |
| decide (list; --decline) | `DecideCommand.java:47-57` CD:151 | `cmd/jk/web.go` (`TestHTTPSurface`) | partial: no id lists the waiting decisions (`GET /api/decisions`); `--accept`, `-d/--decline`; no answering of a decision's form fields |
| history list/show/rm | `HistoryCommand.java:46-56` CD:144 | `cmd/jk/journal.go:104-118` | partial: no rm; adds --failed |
| flaky list/show/issue/release | `FlakyCommand.java:37-47` CD:145 | `cmd/jk/flaky.go` → `tests/flaky`, `tests/quarantine` (`TestJournalVerbs`, `TestJavaQuarantine`) | same: list (flaky and quarantined, the state, re-run passes in the window, the issue), show (state, reason, issue, history with `\|` releases), issue (an id, a URL or both), release (the entries go, the history is marked) |
| stats | `StatsCommand.java:53-72` CD:146 | `cmd/jk/stats.go` (`TestHousekeepingVerbs`) | partial: steps from the cache, build time avoided (each cached step at the median wall of its own runs), runs up to date, tests run, by project, over `--since`. No tokens saved, code questions, refactorings, edits or guard stops: the journal does not record agent actions |
| tasks / show / inspect | `TasksCommand.java:58` CD:158-160 | `cmd/jk/tasks.go` (`jk tasks list\|inspect`, `jk inspect`) | partial: the steps of the newest run per member; inspect adds the last status and explain's reason. No `show` (a task's output path), no build-logic rows, nothing before a first run |
| self update/rollback/setup-* | `SelfCommand.java:87-110` CD:142 | `cmd/jk/self.go`, `internal/release`, `internal/release/dist` and `cmd/jk-dist` (`docs/design/release.md`; `TestSelfUpdate`, `TestReleasePipeline`, `TestReleaseShipsJavaPack` against a local site) | partial: update (`--check`, a version), rollback, status for jk, jkd and the packs, signed (ed25519) and checksummed; the daemon is restarted; refuses a jk a package manager installed (`--into-home` overrides). The release that feeds it is built, signed, verified and installed here (`install.sh`, and `install.ps1` under PowerShell 7 on Linux, both archive kinds), reproducibly (two builds, two paths, the same bytes); no release is published and no key is built in (an update needs `JK_RELEASE_KEYS`); no setup-terminal, setup-wsl, setup-windows, desktop or nuke |
| completion | `CompletionCommand.java:32` CD:216 | `cmd/jk/tools.go:48-53,530` | better (adds --print) |
| plugin-declared verbs | `CLI/cli/PluginCommandDispatch.java`, CD:262-265 | — | absent |
| snapshot | `CLI/cli/RetiredCommands.java:34` | — | dropped (retired in the old client) |
| new: details, slowest (cases and steps), ping, config, version | — (old slowest was a block in test output, `CLI/cli/run/SlowestTestsBlock.java`) | `cmd/jk/journal.go:127-154`, `cmd/jk/daemon.go:110-131`, `cmd/jk/tools.go:34-38` | better (new) |

---

## 2. Build features for Java

### Resolution

| Feature | Old | New | Status | Reuse / size |
|---|---|---|---|---|
| Maven Central | `OLD/server/io` `MavenRepo`, `RepoGroup`, `shared/client-io` `CentralMirror`, `HostCooldown`, `MavenMetadataCache` | `PH/Resolutions.java` (`repositories()`); `PH/JkdFetch.java`: version lists kept a day in jk's `<store>/metadata` with the stale copy on a refusal, Central's mirror for a 429 (jk's `CentralMirror` window), and every Central-bound package file names the mirror (`PackageFile.mirrors`, asked first by jkd, the digest vouching); jkd waits out a short `Retry-After` and otherwise cools the host down 5 min (`internal/pipeline/packfetch.go`) | same: `TestJavaNew` and `TestJavaCoverage` with the network pass while Central rate-limits this machine (branch `solid`; they failed on HTTP 429 after wave B). jkd's cooldown is in memory (jk's is on disk, surviving an engine restart) | — |
| Declared `[repositories]` (corporate) in the solve | `ENG/runtime/RepoGroupBuilder.build` :238-311 | the solve uses Central and local installs only (`PH/Resolutions.java:246`); declared repos only give download URLs for rows already locked (:380-397) | partial: a dependency only a private repo has cannot be solved in a jkd-format workspace | `RepoGroupBuilder.buildFor(JkBuild)`. **S** |
| BOMs, managed and platform deps | `server/resolver` `PlatformConstraints`, `LockOrchestrator.withPlatformPolicy` | same `LockOrchestrator` (`PH/Resolutions.java:247-259`) | same (Central only, above) | — |
| Version solving (PubGrub) | `server/resolver` `ScopeSolves` → `PubGrubResolver` | same library | same | — |
| One version across workspace members | `ENG/runtime/workspace/WorkspaceLock`, `MemberPartitions` (one root solve) | each member solved alone (`PH/Resolutions.resolve`) | partial: two leaf members can lock different versions | one root `LockOrchestrator` solve. **S–M** |
| Lock modes frozen / lock / update | `shared/core` `lock/Lockfile*` | `internal/pipeline/lock.go:44-56` (frozen or lock); PH has all three modes (:121, :249-259) | partial: `update` is unreachable (no client sets `FreshenLock`, `protocol/client.go:207`); PH ignores `ResolveParams.Update` | **S** |
| Lock in jk's `jk-lock.toml` format | `LockfileWriter` | read, never written; jkd's lock is per member under `[pack.java.members]` | dropped (`packs/java/DESIGN.md`, "Deferred") | — |
| git dependencies | `ENG/runtime/GitSourceMaterializer`, `git/GitFetcher` | warned and skipped (`PH/Members.java:255`) | absent | `GitSourceMaterializer`. **M** |
| path dependencies | `ENG/runtime/PathSourceResolution` | warned and skipped (`PH/Members.java:255`) | absent | `PathSourceResolution`. **S–M** |
| Composite builds | none (`OLD/docs/user/comparison.md:164`) | none | same (neither) | — |
| Credentials | `shared/client-io` `RepoCredentialStore`, `RepoCredentialResolver` (env, store, settings.xml, keychain) | `internal/creds` first (the old record format), then the pack's `creds/lookup` (`internal/pipeline/credsask.go`; `PH/Resolutions.java` `credsLookup` runs jk's `RepoCredentialResolver` in the caller's shell: inline, `JK_REPO_<ID>_*`, jk's login store and its keychain records, settings.xml `<server>`, the forge token, under jk's origin binding) for both the solve's `fetch/get` and the package files | partial: `TestJavaLoginsAsJkReadsThem` (settings.xml `<server>` bound by a profile, `JK_REPO_CORP_*` bound by `JK_REPO_CORP_HOST`, an unbound `<server>` not sent, no login failing on the realm; made-up logins, never in output or jkd's log). Not run: a keychain record (jk's `SecretVault` on this host's Secret Service), the forge-token bridge. netrc: the old jk reads none, so neither does jkd | — |
| `jk login` | `AuthLoginCommand`, `ClientKeychain` | `jk repo login` (`cmd/jk/repo.go`, `creds.Record`): the same record format, read back by `creds.Lookup`; forge logins are `jk auth login` (row in section 1) | partial: repository and forge logins; no keychain | — |
| settings.xml | `shared/client-io` `MavenSettings` | `PH/Resolutions.java` (mirrors and active-profile repositories through `RepoGroupBuilder`; `<server>` logins through `creds/lookup`) | same for mirrors, profile repositories and server logins (`TestJavaLoginsAsJkReadsThem`); not run: an encrypted `settings-security.xml` password | — |
| Mirrors | `server/io` `RepoMirrors.apply` | `PH/Resolutions.java` `repositories()` → `RepoGroupBuilder.buildWithoutCredentials` (user-config `mirror-of`, settings.xml mirrors) | same (this row said "never called": stale since branch `java-reach`); a mirror is a plan-cache input in `packs/java/plancache_test.go`, no test downloads through one | — |
| Proxies | `shared/client-io` `ProxyEnvironment.ambient` (config, settings.xml, env) | `minenv` keeps the `*_PROXY` variables (`internal/minenv/minenv.go`), jkd's `fetch/get` and package downloads use `http.ProxyFromEnvironment`, and the pack's own HTTP (OSV, the JDK feed, Gradle provisioning, the format lane's tool jars) goes through jkd (branch `solid`) | partial: environment proxies apply everywhere (`TestJavaNewEveryTemplate` routes every child through a recording proxy); settings.xml `<proxy>` and jk's config proxies reach only what the pack still sends itself, which is now nothing over HTTP | — |
| Offline | `JkConfig.withOffline` | `-o` reaches the package fetcher, the toolchain binder, every planning request and every execution (`RunOptions.Offline`); jkd refuses the `fetch/get` of an offline request (by its token or execution id, `internal/pack/offline.go`); the pack binds each request's own session offline (`PH/Rpc.java` `scoped`; it installed offline on the process for good before), its `JkdFetch` and `JkdHttp` throw jk's `OfflineException` so jk's own fallbacks answer (a held version list, the store's versions) | same: every Java template builds and tests with no network namespace and with a recording proxy that saw nothing (branch `solid`); `TestOfflineAndFetchReachTheResolvingPack` | — |
| Outdated / update | `ENG/runtime/workspace/OutdatedPlans`, `UpdateCommand` | none | absent | `OutdatedPlans` and a contract method. **M** |

### Compile

| Feature | Old | New | Status | Reuse / size |
|---|---|---|---|---|
| Incremental compile | `plugins/java-compiler` `ZincJavaCompiler` | `PH/PackWorkerMain.java:209-211` (same compiler, `Action.state`) | same | — |
| ABI compile avoidance | `ENG/task/ClasspathAbi` | `ClasspathAbi.token` as the reported interface (`packs/java/DESIGN.md`) | better (shared cache keys) | — |
| One javac JVM for every compile | one JVM per compile | one shared worker, 24 slots (`e2e/BENCH.md`, "one shared worker"): 39 s cold against 57 s, compiler JVMs 1.9–2.7 GiB against 11–13.5 | better | — |
| Annotation processors | `ClasspathProcessors` | `PH/PackWorkerMain.java:177-178` | partial: test processors and `inherit=false` only inside a jk workspace (DESIGN, "Deferred") | **S** |
| Error Prone, NullAway, javac plugins | `JkBuild.javac()`, `JdkCompilerAccess` | `PH/Planner.java:395-399,1046` | same (60 members of jk's tree) | — |
| `--release` | `JavacDefaults` | `PH/Members.java:57`, `Planner.java:400-401` | same | — |
| JPMS | `ENG/runtime/ModularCompile`, `JvmModulePath` | main compile through the shared compiler; nothing for test or run | partial: no modular test compile or runtime | `ModularCompile` (make public), `JvmModulePath`. **S** |
| Multi-release | `ENG/runtime/PlannerVersions` | key accepted (`PH/PackHostMain.java:74`), never built | absent (silent) | `PlannerVersions`. **S–M** |
| Kotlin | `ENG/compile/KotlincSpec`, `plugins/kotlin-compiler` | jk's `KotlinCompiler` plugin in process on the `langs` worker pool (`PH/Langs.java`; a JVM per compile at once, its Build Tools API closure in a class loader of its own, `KotlinBtaResolver`), `KotlincSpec.write` (made public), a `java:compile-kotlin` action ahead of javac with the Java roots' declarations (`-Xjava-source-roots`) and its classes on javac's classpath and in the member's classes; incremental in the action's state (BTA IC, classpath ABI snapshots); the test compile is the main compile's friend (`internal`); compiler plugins (a carried plugin's all-open/no-arg, `[[kotlin-plugins]]`); located errors; `jk run` of `MainKt`; branch `langs`, `TestJavaKotlinMixed`, `TestJavaOtherLanguagesNeverFalseGreen` | partial: KSP since branch `jvmfacts` (a `java:ksp` action ahead of the Kotlin compile, jk's round through `PlannerKsp.command`, a new public overload; `kotlin/micronaut/hello` passes offline, `TestJavaNewEveryTemplate`); no kapt (as jk: javac's processors see the Java sources, and the round warns); no Dokka; exact graph facts from the classes since branch `jvmfacts` (Exact tier row); `-jdk-home` is the JDK the tests run on (the member's unless older than the pack's); a Java body edit reruns kotlinc (keyed by content, jk keys declarations); a plugin jar not pinned by a `[[plugin]]` lock row is fetched and keyed by digest | kapt (jk had none either); KSP `[ksp] options` are not passed (untested). **S** |
| Scala | `ENG/runtime/ScalaCompile`, `ScalaBridge` | the member's compile becomes jk's joint Zinc compile with a real Scala 3 compiler and the sbt bridge (`ZincJavaCompiler.compileResidentMixed`, a new public overload; `ScalaCompile.prepare`), on the `langs` pool, incremental in its state; branch `langs`, `TestJavaGroovyAndScalaMixed` | partial: no scaladoc, no graph facts for the joint compile, scalafmt untested | — |
| Groovy | `ENG/compile/GroovycSpec`, `plugins/groovy-compiler` | jk's `GroovyCompiler` plugin in process on the `langs` pool (`GroovycSpec.write`, made public): a `java:compile-groovy` action ahead of javac in joint mode over the Java roots, a full compile as jk's, its joint sweep running the member's processors (Lombok on the classpath); branch `langs`, `TestJavaGroovyAndScalaMixed` | partial: Spock untested, no groovydoc; exact graph facts from the classes since branch `jvmfacts`, dynamic calls graded inferred (Exact tier row); Kotlin and Groovy in one member is refused | — |
| Warnings replayed on a hit | yes | yes (plan Status, the Java pack) | same | — |

### Resources and generators

| Feature | Old | New | Status | Reuse / size |
|---|---|---|---|---|
| Resource filtering | `layout/ResourceFilter` | `PH/Resources.java:57` | same | — |
| antlr | `plugins/antlr` via the generator plugin's step | the plugin bridge: jk's own worker forked per `java:plugin-step` (`PH/Plugins.java`, `PH/PluginFork.java`), the ANTLR tool closure pinned in the lock; `TestJavaPluginAntlr` (cached; a grammar edit reruns the step) | same | — |
| protobuf | `plugins/protobuf` | the plugin bridge; protoc pinned per platform; `TestJavaPluginProtobuf` | same (`[protobuf.<id>]` protoc plugins and `kotlin = true` untested; sibling proto roots keyed, untested) | — |
| avro | `plugins/avro` | the plugin bridge | partial: carried, untested end to end (its tools were not seeded) | an e2e fixture. **S** |
| openapi | `plugins/openapi` | the plugin bridge (its schema checked: `generator` is required, as in jk) | partial: carried, untested end to end | an e2e fixture. **S** |
| jooq | `plugins/jooq` | the plugin bridge | partial: carried, untested end to end | an e2e fixture. **S** |
| jaxb | `plugins/jaxb` | the plugin bridge | partial: carried, untested end to end | an e2e fixture. **S** |
| json-schema | `plugins/json-schema` | the plugin bridge | partial: carried, untested end to end | an e2e fixture. **S** |
| asyncapi | `plugins/asyncapi` | the plugin bridge | partial: carried, untested end to end | an e2e fixture. **S** |
| generator, localizer, taglib, schema-registry | `plugins/generator`, `localizer`, `taglib`, `schema-registry` | generator, localizer, taglib: the plugin bridge; schema-registry: not carried | partial: generator, localizer, taglib carried, untested end to end; schema-registry absent (it hands protobuf and avro their subjects as extras, which the bridge does not fetch) | fixtures; schema-registry's extras. **S** |

`PH/Unsupported.java` leaves a member with another language, a battery the plugin bridge does not
carry (`PH/Plugins.java` `CARRIED`: the generators above, Spring Boot and Micronaut) or a third-party build
plugin unbuilt with a warning, and warns that an artifact it does not make (`image`, `war`, `dokka`,
`train`, `node`, `deny`, `lint`, `minified`, `native` outside `jk native`) is missing (updated by
branch `ship`: `jlink`, `javadoc` and `sources` are built now). Since branch `langs` a language the pack does
not compile is an error, not a warning (no green run over code no compiler saw); Kotlin, Scala and
Groovy are compiled.

### Packaging

| Feature | Old | New | Status | Reuse / size |
|---|---|---|---|---|
| Jar | `compile/JarPackager` | `PH/PackWorkerMain.java`, `PackagedClasses` :368 | same | — |
| Fat jar (relocate, SBOM) | `compile/AssemblyPackager` | `PH/PackWorkerMain.java:396`, `Planner.java`, now for every member | same (the SBOM only in a jk workspace, read off its lock) | — |
| Lib dir and launcher | `host/ClassPathJar` | `PH/PackWorkerMain.java:428`, now for every member | partial: `lib-exclude` applied (`Shipping.libDirDeps`); `lib-versions = false` names are not | `LibDirLayout.fileName` in the op. **S** |
| Minified jar | `plugins/minified` | the old plugin (R8) forked as `jk assemble --minified`'s packager (`PH/Bundles.java`, branch `ide-ship`); `[java.application] minified = true` now built (it was silently ignored) | partial: R8 is fetched with the old code's transport, not jkd's `fetch/get`; a one-off `--minified` re-pins at every plan; `TestJavaMinified` (opt-in, network) | — |
| Native image | `ENG/runtime/PlannerNative`, `toolchain-jdk` `NativeImageDriver`, `GraalPin` | `java:native` under `jk native` only (`PH/Shipping.java`, `PH/ShipOps.java` `nativeImage`), with reachability metadata (below); `TestJavaNativeImage` (opt-in) | partial: no learned heaps or OOM retry, shared libraries, Graal pin or download; never in `jk build` | **S–M** for the rest |
| Reachability metadata | `shared/dynamic-surface` | the lock's `[native] metadata-repository` pin (`LockPipeline.withNativePin`, a public static overload), `ReachabilityMetadata`'s matched directories as `-H:ConfigurationFileDirectories`, keyed by content (`PH/Reachability.java`, branch `ide-ship`) | partial: `TestJavaNativeReachability` (offline warns; network: commons-lang3's matched); native-image not run with the flags; no `jk train` metadata | — |
| OCI image (push, sigstore) | `plugins/image-builder`, `ENG/runtime/workspace/ImagePlans` | `jk image` (section 1 row): the old image-builder plugin (Jib) forked on the old spec (`PH/Images.java`); a loopback base or registry read over plain HTTP | partial: tarball and push to a test registry (`TestJavaImage`); no Sigstore (its client is left out of the pack), Dockerfile, AOT cache, lib-dir layout, provenance SBOM or base digest pin; registry logins are the old store's, not jkd's. The image builder adds 44 MB to `plugins/` | — |
| jlink | `ENG/compile/JlinkImage` | `java:jlink` and `java:jlink-archive` (`PH/Shipping.java`; `JlinkImage.build`, `DistArchive` in `PH/ShipOps.java`), JDK keyed exactly; `TestJavaAppOutputs` starts the image | same | — |
| jpackage | none | none | same (neither) | — |
| Sources and javadoc jars | `ENG/compile/JavadocTool`, `PlannerJavadoc` | `java:sources` (`SourcesJar`) for a library in every build, as jk's (`sources = "always"` for an application too), `java:javadoc` (`JavadocTool`, `JavadocJar`) when `javadoc = true` or under `jk publish` (`PH/Shipping.java`, `PH/ShipOps.java`) | partial: the Java pair as jk's (the sources jars cost the self-host cold build 27 MiB at the median of three A/B runs, `e2e/BENCH.md` "After wave A, integrated"); Dokka and scaladoc absent with Kotlin and Scala | — |
| POM | `ENG/runtime/InstallPlans.renderedPomBytes` | jk-workspace members as before; others `java:pom` (`InstallPlans.renderedPomBytes(JkBuild, Lockfile, Set)`, a new public overload, plus main siblings as dependencies: `Shipping.pom`) | same (BOM imports and the locked closure as jk writes them; jk writes no `<parent>` either) | — |
| Distribution archives | `ENG/compile/DistArchive` | `java:lib-dir-archive`, `java:jlink-archive` (`DistArchive` in `PH/ShipOps.java`) | same (named `<name>-<version>` as the jar, where jk's layout qualifies a development version) | — |
| war | key in `JkBuild` | the old `WarPackager` in every build (`PH/BundleOps.java`, branch `ide-ship`): the war beside the jar, runtime jars under their own names | partial: `TestJavaWar` (`index.html`, `WEB-INF/classes`, `WEB-INF/lib`); no Node web content | — |
| Spring Boot | `plugins/spring-boot` | the plugin bridge: its BOM (`[[contribute.platform-dependency]]`, read by jk's parser), `-parameters` (`PluginContributions.javacArgs`), the boot jar by jk's packager as the `java:jar` action, `jk run` with `java -jar` (`TestJavaPluginSpringBoot`) | partial: no AOT step (`aot = true` warns), no devtools or `jk dev`, no layered image; Kotlin with all-open since branch `langs` (`kotlin/spring-boot/hello` passes, 4 min 42 s, nearly all resolving Boot's BOM) | the AOT step needs post-compile steps in the bridge. **M** |
| Quarkus | `plugins/quarkus` | none | absent | **M** |
| Micronaut, Helidon | `plugins/micronaut`, `helidon` | Micronaut: the plugin bridge (its BOM, `-parameters`; branch `langs`); Helidon: none | partial: Micronaut carried but untested end to end (both `micronaut/hello` templates stop on Central's HTTP 429 for a version listing asked under the offline setting), its AOT step (`aot`, on with `[native]`) said and not run; Helidon absent (it needs JDK 27) | Helidon's binding step. **S–M** |
| Android | `plugins/android` | none | absent | **L** |
| JavaFX | `plugins/javafx` | none | absent | **S–M** |
| Grails, Hibernate, Jenkins test | `plugins/grails`, `hibernate`, `jenkins-test` | none | absent | **S–M** each |
| IntelliJ plugin battery | `plugins/intellij` | `PH/Unsupported.java:20-23`: warned, no actions | absent (flagged) | **M** |

### Publish

| Feature | Old | New | Status | Reuse / size |
|---|---|---|---|---|
| Maven Central portal bundle | `plugins/publisher` `CentralPortal`, `ENG/runtime/base/PublishPlans` | `CentralBundle` and `PH/CentralUpload.java` (branch `ide-rel`) over `CentralPortal.Poster` (a new public seam): upload, poll until validated, release, poll until published, every request jkd's `fetch/put` POST (bearer auth from jkd's login) or `fetch/get`; `[java.publish] hold = true` stops at VALIDATED | same against a fake Portal (`TestJavaCentralPortal`: refused without a login, published, held, a failed deployment's errors); a real Portal never contacted; the 15-minute timeout cannot be set | — |
| Bundle size against Central's limits | `CentralBudget` | `CentralBudget.summary`, `warnings` on the publish step | same | — |
| GPG and sigstore signing | `GpgSigner`, `shared/sigstore` `SigstoreSigner` | `GpgSigner` over `[publish] key-file`, passphrase from the caller's `JK_GPG_PASSPHRASE` (`PH/ShipOps.java`); `TestJavaShip` verifies with gpg | partial: GPG same; Sigstore absent (its client is left out of the pack's lib dir) | **S** |
| Release flow | `ReleaseCommand`, `ENG/runtime/ReleaseSession` | `cmd/jk/release.go` (section 1 row) | partial (see the release row) | — |
| publish-url | `RepositoriesScan`, `PublishPlans` | `Shipping.target` over `[java.repositories]` (`RepositorySpec.publishTarget`) | same | — |
| Publish to a Maven repository | `plugins/publisher` `MavenPublisher` | `MavenPublisher.over(…, JkdTransport)` (a new public factory): every request is jkd's `fetch/get` or `fetch/put` (`internal/pipeline/packfetch.go` `put`) under the login jkd holds for the realm; checksums, `.asc`, `maven-metadata.xml`, timestamped snapshots; `TestJavaShip`, `TestRegistryPut` | same | — |
| `jk install` into the Maven local repository | `InstallPlans.cacheInstallArtifact` | `InstallPlans.installToM2` (the M2 half split out, public) on the `java:install` step; `ShippingTest`, `TestJavaShip` | same (`--destination jk` absent, row in section 1) | — |
| SBOM and provenance files on publish | `Publisher` (`Sbom`, SLSA `.intoto.jsonl`) | `PH/ShipEvidence.java`: jk's `Sbom` over `CycloneDxSbom.closure`, `SlsaProvenance`, `GpgSigner.dsse` | same: on by default, `[publish] sbom`/`provenance` turn them off; signed and checksummed like every file (`TestJavaShip`) | — |

### Test

| Feature | Old | New | Status | Reuse / size |
|---|---|---|---|---|
| Default suite, jk's test environment and sandbox flags | `test-orchestrator`, `SandboxJvmFlags`, `TestHomes` | `PH/Planner.java:1057-1063`, `CaseRun` (18,089 cases of jk's tree, `e2e/BENCH.md`) | same | — |
| Select by class, method or pattern | `TestVerb` -S, `plugins/test-runner` `MethodSelection`, `TestClassMatch` | `cmd/jk/job.go` `testSelection` → `PH/TestPick.java` | same for Java (`TestJavaTestSelection`: class#method, a class no test matches is refused) |
| Suites by name | `SuiteChoice` | default suite only | partial | `SuiteChoice`, `DeclaredSuite`. **S–M** |
| Tags -I/-E | `TagFilters` | `PH/TestPick.java` (jk's `TestSelection` tags) | same (`TestJavaTestSelection`) |
| Profiles -p | `profileChoice` | `-p` → `BuildRequest.Profile` → `PH/TestPick.profileOf` | same: a declared profile's env reaches the test JVM, an undeclared one is refused (`TestJavaTestSelection`) |
| Flaky detection | `TestQuarantine` | `internal/journal/history.go:216` | same | — |
| Quarantine (issue, release, --quarantined, notices) | `FlakyCommand`, `TestQuarantine`, `QuarantineNotice` | `internal/quarantine` (`.jk/test/quarantine.toml`, `[[test]]` with `container`, `member`, `reason`, `since`, `issue`, `issue-url`; the core's spelling of jk's `[[class]]`, `name`, `module`), `internal/pack/testledger.go` (a container that failed and passes under the same action key passed on a re-run: `passedOnRerun`, warning `core:test-passed-on-rerun`), `internal/pipeline/quarantine.go` (`[test] quarantine` policy, default 2 re-run passes in 20 runs since the last release; quarantined with warning `core:test-quarantined`; a test action whose only failures are in quarantined containers succeeds, is not cached, and says `quarantined flaky test failed, not your change: …` in the headline, the agent verdict and the results file), `tests/quarantine`, `jk flaky list\|show\|issue\|release`, `jk test --quarantined`, MCP `flaky` issue and release; `TestJavaQuarantine` (branch `rest`) | partial: no desktop notification on quarantine (the warning only); jk's `[[class]]` files are not read (no rewrite in `jk-manifest-rewrite`); a quarantined container is held by its outermost name (a Java top-level class), as jk did | — |
| Slowest | `SlowestTests` | `internal/journal/history.go:305,539` (cases and steps) | better | — |
| Split a suite over JVMs by class walls | `PullWorkerPool` | `PH/TestJvms.java:19,118`, `CaseRun.runSplit` | partial: no -w or --serial-tests, no widening while running | **S** |
| Heap and OOM retries | `test-orchestrator` `RetryLoop`, `RetryPolicy`; `ENG/test/SuiteRetry`, `SuiteHeapRun`, `ENG/engine/plugin/HeapLadder` | `PH/CaseRun.climb` with jk's `SuiteHeapRun` marks and `HeapLadder.next`; the larger JVM's memory leased through jkd's `worker/lease` (`internal/pack/exec.go` `grower`); branch `lean2`, `packs/java/heapladder_test.go` | partial: the heap ladder (planned heap only, doubled up to three times, at most a quarter of RAM) is there; no learned heaps (`LearnedHeaps`: the next run starts at 384 MiB again), no retry of a memory kill (cgroup OOM) or of other `RetryPolicy` failures | `LearnedHeaps` per suite in the pack's cache. **S** |
| Coverage | `ENG/runtime/CoverageTools`, `journal/CoverageRollup` | `jk test -T` → `PH/Coverage.java`: jk's `CoverageAgent` on the test JVMs, `CoverageTools` (now public) for the report, counters as a `coverage` finding | partial: per member, `target/site/jacoco` XML and HTML, lines and branches (`TestJavaCoverage`, network); no workspace rollup, no delta against the last run, no results-file section, no dashboard route | `CoverageRollup`. **S** |
| Debug test JVM | `DebugAttach`, `DebugJvm` | `jk test -U` → `PH/Coverage.java` (`DebugJvm.agentArg`, one JVM) | same: `[[host:]port][,suspend=n]`, 0 picks a port, the notice on stderr (`TestJavaDebugTestJVM`: a JDWP handshake) | — |
| Affected tests | `orchestrator/ClassCones` | none | absent | `ClassCones`. **M** |
| JFR read discovery | `test/SuiteReads`, `SuiteEnvReads` | `PH/TestReads.java:48-125` | same | — |
| Suite-level test cache | suite stamp and reads | the key covers the variables, files and exact JDK a suite read (`PH/TestReads.java:95-122`) | same | — |
| Per-class test cache | `ClassKeys`, `TestClassRecords`, `ClassReads` | the same-key half (jk's `TestClassLedger`): a red test action run again under its key leaves out the outermost containers that passed (`worker/execute` `settled`, the worker answers `leftOut`; `PH/CaseRun.java` `withoutClasses` in the runner's class filter, or the split's queue) and jkd replays what they reported, warning `core:tests-not-rerun`; a green result stored without them replays them from the ledger on a hit; `--rerun` runs all (`internal/pack/testledger_test.go`, `TestJavaQuarantine`) | partial: no cross-key half (jk's `TestClassRecording.unmoved`: a class whose own inputs did not move since it passed under another key); a selection naming methods leaves nothing out | `ClassKeys`, `TestClassRecording`. **M** |

### Format, guard, lint, audit

| Feature | Old | New | Status | Reuse / size |
|---|---|---|---|---|
| Format (palantir, google-java-format, ktfmt) | `plugins/formatter` `CodeFormatter` | `java:format` on the javac worker (`PH/PackWorkerMain.java` `format`) | partial: palantir and google (`TestJavaFormatStyles`; google-java-format moved to 1.34.1, which Spotless accepts on JDK 25); ktfmt since branch `langs` (`TestJavaFormatKotlin`); scalafmt untested | — |
| Guard | `OLD/server/guard` (`Evaluators`, `Baselines`, `GuardPacks`) | `PH/GuardRun.java` over jk's `GuardRules`, `LaneRun`, `FactsIndexing`, `Freezer` (a `Contexts` overload), `SarifWriter` | partial: model, module, workspace and tree lanes; on jk's tree every declared rule red at the same sites as the Java-only jk (`e2e/BENCH.md`); no output lane, no `src/guard` suites (jk's tree: 2 rules, 3 sites missed), no baseline tightening, no engine validations, no verdict cache | `GuardSuiteRunner`. **M** |
| Lint (PMD, SpotBugs) | `plugins/lint` `LintStep` | `lint` plans compiles only (`PH/Planner.java:75`) | partial: javac-time checks only | `LintStep`. **M** |
| Audit (CVE, VEX) | `plugins/auditor` `OsvAuditor` | `PH/QualityOps.java` `audit` | same (row 1, audit) | — |
| Deny (licences) | `engine/verbs/DenyCheckVerb`, `SpdxLicenses` | `PH/QualityOps.java` `deny` (`PolicyChecker`) | same | — |

### Run, dev, toolchains

| Feature | Old | New | Status | Reuse / size |
|---|---|---|---|---|
| `jk run` with args | `ENG/runtime/workspace/ExecPlans.java:440-491` | `PH/Planner.java` (`java:launch`, `launchArgv`), `internal/pipeline/program.go` | partial: `[java.application] jvm-args` passed (`TestJavaAppOutputs`); no `.env`/`[run]` env, `--debug-jvm`, main-class scan or module path | **S** |
| watch, dev, Spring devtools | `CLI/cli/watch/AppWatchLoop`, `SourceWatch`; `ExecPlans.java:457-466` | `cmd/jk/watch.go` (the neutral loop); `[dev]`, `[run]` unread | partial: watch build/test/run (section 1); no `dev`, no DevTools restart, no sidecars | dev is the pack's. **M** |
| JDK discovery | `shared/toolchain-jdk` probes | `internal/toolchain/discover.go` | same | — |
| JDK download | `JdkInstaller`, `JdkCatalogClient` | `PH/JdkCatalogs.catalog` → `internal/pipeline/toolchains.go` → install | partial: fixtures only, never run end to end (DESIGN) | **S** |
| JDK pin | `lock/JdkPin` | `binder.pinFor` (`internal/pipeline/toolchains.go`) reads the lock's `[[toolchain]]` rows; `jk toolchain pin` / `jk jdk pin` writes them (`internal/pipeline/ops_toolchains.go`) | same, in another file: an exact pin binds, a soft one is kept while it satisfies (`TestJavaToolchainVerbs`: a pin to a missing JDK fails the build). jk wrote `.jdk-version`; jkd neither reads nor writes it. The Go pack does not bind its toolchain through the binder, so pins do not reach Go members | — |
| Node | `toolchain-jdk` `node/*`, `ENG/runtime/Node*` | none (Phase 5) | absent | **L** |

### Around the build

| Feature | Old | New | Status | Reuse / size |
|---|---|---|---|---|
| A repository with no `jk.toml` | none: every verb needs a `jk.toml` (a Maven or Gradle project is imported first) | `internal/workspace` (`locate.go`, `workspace.go`): a `go.mod` is a project, a `go.work` a workspace of its `use` modules through the pack method `workspace/members` (the core parses no native file), a `jk.toml` workspace may list members with only native files; the output tree of a root with no `jk.toml` is `<home>/out/<name>-<hash>`, so build, test, run, results, the code verbs and MCP write nothing into the tree and `jk agents` only what it reports (branch `zero`, `TestZeroConfigGoModule`, `TestZeroConfigGoWork`, `TestMixedWorkspace`) | better: Go only so far (a `package.json` or `Cargo.toml` needs its pack); a Java project still needs its `jk.toml` | — |
| Templates, `jk new` | `ENG/giter8`, `TemplateClone`, `OLD/templates/*.g8` | `PH/Projects.java`: jk's `NewProjectOps` (Giter8, the shipped, catalogue and local templates, jk's finishing: `.gitignore`, a member's inherited keys dropped through the overlay: `MemberScaffold.rootIdentity` now reads `ManifestOverlay`) and every written `jk.toml` through the pack's rewriter, so the templates stay jk's and land in jkd's format; `TestJavaNew` | partial: the web wizard still answers 501; templates are rewritten when rendered, not in their sources (a jk template from a URL works the same) |
| Import from Maven, Gradle | `OLD/server/toolchain` mvn, gradle | `ProjectImport.run` in `PH/Projects.java` (row in section 1) | partial: both run end to end; the scanner's output matches the old import's; no pin raise | — |
| Export | `ExportMavenCommand`, … | `project/export` (row in section 1) | same for maven, gradle and bom (inside a jk workspace or not); idea is `jk ide` | — |
| IntelliJ plugin | `OLD/clients/intellij` (`JkProjectResolver.java:29` runs `jk ide --print-model`) | `jk ide --print-model` prints jk's own `IdeWireModel` (section 1 row) | partial: the plugin's sync works unchanged (its `JkWireModel.parse` and `JkProjectGraph.build` run on jkd's model, `TestJavaIdeIntellijGraph`). Its run and test actions need changing (`JkCommandLines.args`): `jk run <module>` is `jk run -m <module>` (the Go `jk run` takes positionals as the program's arguments), `--class <C>` is `-S <C>`; `--debug-jvm=<addr>` is the same. Not run inside an IDE | — |
| BSP | `CLI/cli/bsp/BspServer` | `internal/bsp`, `jk bsp` (section 1 row) | partial (see the bsp row) | — |
| VS Code | `OLD/clients/vscode` (`/api/build`, `/api/project/model`) | `GET /api/project/model?dir=&view=jdt` → `ide/model` with the pack's `jdt` view: jk's `ProjectModelJson` (made public) over the same model (`TestJavaIde`) | partial: the model route serves the old body; the extension must add `view=jdt` and move `POST /api/build {dir, kind}` to `POST /api/jobs` (`SubmitParams`) and its event parsing to jkd's stream; not run in VS Code | — |
| Self-update | `SelfCommand`, `ClientUpdate` | `internal/release`, `cmd/jk/self.go` | partial: see section 1; tested against a local site only (`scripts/release/dry-run.sh`, 0.69.9 to 0.70.0 and back, 2026-11-29), with release archives jk-dist builds (the Java pack inside, the packs found beside the binary for a Homebrew or Scoop layout); refuses a stale or replayed `LATEST` (older than the installed version, or issued before the newest seen; `TestResolveRefusesADowngrade`, integration of wave D); no client re-exec of long-lived commands on a newer install (ClientUpdate) | **S** for a first release |
| Install scripts | `OLD/install.sh`, `install.ps1` | `install.sh`, `install.ps1` | partial: install.sh verifies LATEST and SHA256SUMS (ed25519, an OpenSSL 3 it probes for: macOS's own `/usr/bin/openssl` is LibreSSL, which cannot, so it falls back to Homebrew's) and the archive, installs into `$JK_HOME` (`TestSelfUpdate`, run on Linux and macOS arm64); install.ps1 runs under PowerShell 7 and is tested on Linux (`TestReleasePipeline`, both archive kinds); it probes every openssl on PATH, then Git's `usr\bin` and `mingw64\bin` beside `git.exe` and under the program folders, for one that verifies ed25519, and `TestSelfUpdate` passes on Windows 11 under PowerShell 5.1 with Git's openssl off PATH (branch `ports2`; a signature that does not verify had ended the install there with openssl's stderr); no rc-file block, no `--rc`, no JVM client | — |
| macOS (arm64) | the Java jk ran there | `go build`, `go vet`, `go test -short ./...`, `go test ./e2e`, the Java pack and its e2e tests on an M4 Mac (`scripts/remote-check.sh`, branch `ports`; `e2e/BENCH.md` "Branch `ports`") | partial: green on the repository as cut, with `checks.sh`, the pack assembled on the host from `packs/java/jvm` and the self-host build (cold 39 s; branch `ports2`, `e2e/BENCH.md`), but `TestJavaOfflineEveryVerb` (offline, it needs packages the seed sent to the host does not hold); jkd's own RSS in `jk status` is the Go runtime's figure (no `proc_pid_rusage` without cgo); the self-host test reads no peak RSS there | — |
| Windows (amd64) | the Java jk ran there | the same on Windows 11 (native, not WSL), loopback TCP with a token, job objects | partial: green on the repository as cut (branch `ports2`): `checks.sh` (no C compiler: no race tests), the e2e suite, the Java pack assembled there (`bash packs/java/assemble.sh`, the release's Windows zip pinned), the pack's suites and the self-host build; the four fixes made by reading confirmed by a run (`TestSelfUpdate`, `TestJavaNew` and `TestJavaLoginsAsJkReadsThem`, `TestExtractUsesGraphCacheProg` and `TestCacheProgStarts`, `TestCodeGraphOnRepository` without the cgo spike). Losses: the self-host build 2.9× Linux's cold, 3–5× its no-ops; no peak RSS read; Task Scheduler does not restart a crashed jkd | a restart for the Windows service. **S** |
| ETA and progress | `journal/EtaModels`, `BuildEta` | `internal/sched/progress.go:115` | same | — |
| Explain, forecast | `ExplainVerb`, `ForecastVerb` | `internal/pipeline/explain.go` (why a run's steps ran) | partial: no forecast (dirty members, hits, ETA before a build) | forecast: a dry run of the scheduler. **M** |
| history, results, details | `journal/*` | `internal/journal/{history,results}.go` | same | — |
| Web UI | `ENG/engine/http/*` | `web/` (Console, Activity, bell, files and wizard answer 501; cache, metrics, flaky, graph and coverage screens removed; `ROUTES.md`) | partial | **M** |
| Remote cache | `HttpCacheBackend`, `RemoteCaches` | `internal/action/httpcache` (protocol 0), `action.WithUploads`, `internal/pipeline/remote.go` | partial: reads and background uploads as jk's (`JK_CACHE_REMOTE`, `[cache] remote`, writes under CI or `remote-write`, never for a pull request; the host's credential or `JK_CACHE_REMOTE_TOKEN`); `TestRemoteCache`: a second home builds from the first's uploads. Not done: `--offline` does not turn the tier off, no key seed, no read-list lookups (`by_reads`), no directory backend; never run against jk's own service | — |
| Containment, leases, crash recovery | `WorkerContainment` | `internal/proc/contain.go`; children killed after jkd dies (plan Status, "robustness") | better | — |
| Secrets masked in events | engine masking | `internal/secrets` | same | — |
| Network denial | none (detection only) | none (detection only, `PH/TestReads.java:103`) | same (neither) | — |
| Notifications | `CLI/cli/tui/BuildNotify` | `cmd/jk/job.go:250`, `internal/tui/osc.go` | same | — |
| Plugin SPI | `OLD/shared/plugin-sdk`, ~33 plugins | jk's first-party plugins run again through the Java pack's bridge (`PH/Plugins.java`): their own jars and protocol (`describe`, `run-step`, `package`), a fork per step (`docs/plan.md` Status, "The plugin bridge") | partial: source-generating steps and main-artifact packagers; no post-compile or test-time steps, commands, lock closures or third-party `[plugins]` | **M** for the rest |

---

## 3. The agent surface

### 3a. MCP tools

Old registry: `MCPO/McpTools.java:136-191`, default list `LOOP` (:49). New registry:
`internal/mcp/tools/set.go:57-84`, the same default list (:17). A tool without a backend is
neither listed nor callable (`set.go:22-37`). `internal/front/mcp.go:22-34` wires `Deps=nil`,
`Apps=nil` and `internal/refactor` for rename and delete (branch `refactor`). So the default list
an agent sees from jkd is **build, diagnostics, usages, rename, skill**: `deps`, one of the six
tools jk chose for every turn, is missing.

**Update, branch `agents` (2026-11-28).** `internal/front/deps.go` wires the dependency backend over
the pipeline's deps/* family, so the default list is now **build, diagnostics, deps, usages, skill**
(rename still waits for the refactoring engine). Measured on the wire (`TestAgentBenchTier0`, a Java
fixture): the Java-only jk's default `tools/list` is 6 tools in 3,167 bytes and its extended list 41
tools in 19,671; jkd's are 5 tools in 2,390 bytes and 23 tools in 8,852. The card ceilings of the
earlier server's tests hold (default listing 3,600; build 664, deps 565, rename 760, update 953;
loop descriptions 160; instructions 1,000; `internal/mcp/tools/tools_test.go` TestBudgets); the
cards jkd adds: update 653, slowest 502, graph 317, why 255, outdated 339 bytes, and flaky shrank
from 676 to 450 by no longer advertising quarantine. A usages answer on the fixture: 861 bytes from
the Java-only jk, 423 from jkd, both naming the same three callers.

**Update, wave D's integration (2026-11-28).** The default list is **build, diagnostics, usages,
rename, skill, call**: 2,984 bytes as jkd wires it (was 3,286 after branch `surface`). `call` runs
an off-list tool that writes, so `skill` is read-only again; `deps` moved off the list (a Go module
was shown it on every turn) and is reached as `call(tool="deps", …)`, which the Java pack's
AGENTS.md section names. The whole list under AllTools: 14,856 bytes.

Graph-tool budgets: `token_budget` default 2000 (100–32,000), `max_hops` 8 (1–50). These are the
same on both sides (`MCPO/CodeGraphTool.java:36,309,312`; `internal/mcp/tools/code.go:21-34,107`,
`internal/graph/query/query.go:29`).

| Tool | What it answers | Budget | Old | New | Status |
|---|---|---|---|---|---|
| build | runs a build or test; verdict plus stale anchors | wait ≤ 3600 s | `MCPO/BuildTool.java:28-60` | `internal/mcp/tools/build.go:19,52`, `internal/front/deps.go` `testSelection` | partial: tests (`C`, `C#m`), suites and tags reach the job as `jk test -S` sends them; `kind=format` with `check=true`; `affected` refused (no backend); `gate` kind refused (review D1) |
| diagnostics | every problem with source lines | 20, max 200 | `MCPO/DiagnosticsTool.java:19,47` | `internal/mcp/tools/journal.go:27,53` | same |
| details | tail of a run's transcript | 80 events, 24,000 chars | `McpDetails.java:36-40` | `journal.go:17-19,66-89` | same |
| history | recent runs | 10, max 200 | `HistoryTool.java:44` | `journal.go:130,144` | same |
| flaky | flaky and quarantined tests | — | `FlakyTool.java:30` | `journal.go` `flakyTool`, `internal/front/mcp.go` `Flaky` over `daemon.JournalHistory` | same: list, show, issue, release (`quarantined`, `tracked`, `released` rows; the policy's `flakes` and `runs`) |
| skill | the skill page and topics | — | `SkillTool.java:18,45`; 11 topics in `OLD/shared/core/src/main/resources/cc/jumpkick/docs/skill/` | `internal/mcp/tools/skill/*.md`, `packs/java/agents/skill/*.md`; `jk skill` | partial: 8 topics (code, dependencies, tests, workspaces, lockfile, engine; the Java pack's layout, jdk and a dependencies part); imports, plugins and guards not ported (the features are absent); a page drops lines naming unserved tools |
| status | daemon vitals | — | `StatusTool.java:15` | `build.go:444` | same |
| cancel | cancel a job | — | `CancelTool.java:18` | `build.go:405` | same |
| bind | default directory | — | `BindTool.java:24` | `project.go:12` | same, held to the session's workspace (its pin or first bind) and `[agent] roots`, as every `dir` is (`internal/mcp/confine.go`, `TestConfine*`); the Java engine took any directory |
| project | project card | — | `ProjectTool.java:17` | `project.go:37` | same |
| workspace | add or remove members | — | `WorkspaceTool.java:20` | `project.go:97` | same |
| config | machine config | — | `ConfigTool.java:17` | `project.go:138` | partial: read only (`doc.go:63`) |
| jdk, node | list, install, uninstall | — | `JdkTool.java:17`, `NodeTool.java:47` | `toolchain` (`project.go:187`), `internal/front/mcp.go` `Do` over `toolchains/*` | partial: list, which, install, uninstall (confirm), pin; no node pack |
| run | start the app, wait for its port, logs | 60 lines, 16,000 chars | `RunTool.java:22`, `McpAppLog.java:31-37` | `build.go:498`, `internal/front/apps.go` (`TestMCPHousekeepingTools`) | partial: start (a run job, then the program under jkd; READY when the port asked for, or the one it logs, answers), logs (text or /regex/, a log file), stop; stopped with jkd. No `[dev] ready`, `[run] log` or env from the manifest |
| deps | add, remove or pin deps, relock | — | `DepsTool.java:26` | `internal/mcp/tools/deps.go` `depsTool`, `internal/front/deps.go` `Edit` | same (names as the pack spells them, `coords` accepted; the relock is a lock job whose verdict ends the answer; over MCP unit-tested on fakes, the pack's edit e2e through the CLI, `TestJavaDependencyVerbs`) |
| why | dependency path and the rule that picked a version | 5 lines | `WhyTool.java:18` | `deps.go` `whyTool` (capped at 5 lines), `front/deps.go` `Why` | same (e2e over MCP, `TestAgentsWiring`) |
| outdated | available updates | — | `OutdatedTool.java:20` | `deps.go` `outdatedTool`, `front/deps.go` `Outdated` | partial: rows only, no report file |
| update | pins to newest on the same major | — | `UpdateTool.java:24` | `deps.go` `updateTool` (`deps`, `major`, `apply`), `front/deps.go` `Update` | partial: the preview names the rewrites, not the newer majors beyond them; unit-tested, not run against a repository with a newer version |
| explain | forecast: dirty modules, hits, ETA | — | `ExplainTool.java:21` | `internal/mcp/tools/ops.go` `explainTool`, `internal/front/ops.go` | partial: why the last run's steps ran (the keyed tokens that moved); no forecast or ETA |
| affected_tests | ranked affected tests | 20 rows | `AffectedTestsTool.java:19-23` | `ops.go` `affectedTestsTool` over `build/affected` (`TestMCPHousekeepingTools`) | partial: nearest first from the code graph, `since=`; no tag or suite filters, no `target/jk-tests-affected.md`, no breadth refusal |
| manifest | set the Java version | — | `ManifestTool.java:20` | — | dropped (a Java-only tool; plan §6 "one tool list, language-neutral names") |
| disk | cache and store usage, clean | — | `DiskTool.java:32` | `ops.go` `diskTool` | partial: usage, clean (a preview unless confirm=true); nuke is refused (it stops the daemon: `jk cache nuke`); no m2-clean |
| new | scaffold a project and wire agents | — | `NewTool.java:31` | `internal/mcp/tools/lifecycle.go` `newTool` (create, `action=templates`, `preview`), `internal/front/lifecycle.go`; `TestJavaNew` | partial: no `action=form` and no elicitation of a template's questions |
| publish | job kind | — | `McpTools.java:162-175` | `build.go` `publishTool` (a dry run unless `upload=true`), `internal/front/mcp.go` (build never starts one) | partial: `upload` sends to the project's repository under jkd's login, and to Central through the Portal (branch `ide-rel`); `upload=true` (and `build(kind=install|image)`) waits on a person's decision, also from a host that cannot ask (`TestOutwardJobs*`) |
| import | job kind | — | `McpTools.java:162-175` | `lifecycle.go` `importTool` (a tool, not a build kind), `front/lifecycle.go`; `TestJavaImport` (preview) | partial: as `jk import` |
| install | local snapshot install | — | `InstallTool.java:21` | `build(kind=install)` (`internal/front/mcp.go` `mcpVerbs`) | partial: into the Maven local repository, as `jk install`; no `repos/jk-local` `-SNAPSHOT` destination, no `action=list` of installed tools |
| export | Maven, Gradle, BOM files | — | `ExportTool.java:17` | `internal/mcp/tools/export.go`, `internal/front/export.go` over `project/export`; `TestJavaExport` | better: writes the files (preview, overwrite), where the old tool returned paths it never wrote |
| ide | IDE files | — | `IdeTool.java:30` | `internal/mcp/tools/ide.go` `ideTool` (`kind`, `preview`), `internal/front/ide.go` over `ide/model`; `TestJavaIde` | same: the same generators and `.bsp/jk.json`; preview lists the files and writes nothing |
| graph | module and dependency graph | 200 nodes, 600 edges | `GraphTool.java:16`, `McpReads.java:105-107` | `deps.go` `graphTool` (200 lines), `front/deps.go` `Tree` | partial: each member's resolved dependencies (transitive=true: what each brings); no member-to-member edges, no `scopes` (e2e over MCP, `TestAgentsWiring`) |
| doctor | health rows | — | `DoctorTool.java:43` | `ops.go` `doctorTool`, `front/ops.go` `Doctor` | partial: daemon, home, packs, toolchains, cache, the project's lock; no fix |
| machine | WSL distros | — | `MachineTool.java:24` | `ops.go` `machineTool` | partial: the host and, on Windows, `wsl.exe -l -q` (never run on Windows); no install or remove |
| usages | every use of a symbol, `@Annotation`, `file:`, anchor, `dep:g:a@v`; transitive | 2000 tokens | `MCPO/CodeGraphTool.java:53-76`, `DependencyUsages.java` | `code.go:85-118` | partial: `@Annotation`, one overload by signature and library symbols now; sites and holders split main/tests (`internal/graph/query/query.go` `UsagesResult.Text`, `TestPath`); transitive follows calls for a method (`query.Callers`), the same holders as the old answer (`e2e/BENCH.md`, parity re-run); sites counted verified (bound or declared) beside unverified (matched by name only) (branch `fresh`); fresh on ask: what an edit left stale in the question's scope is compiled first within 2 s, `fresh=false` skips it (`internal/front/fresh.go`, `TestJavaFreshFactsOnAsk`); no `dep:` |
| query | a question in a budget; `library=` | 2000 | `CodeGraphTool.java:216` | `code.go:547` | partial: no `library`, `scope`, `source_set` |
| read | a symbol's source or outline; library sources | 2000 | `CodeGraphTool.java:235`, `LibraryApi.read` | `code.go:322`, structure view `code.go` `structure` (source order, nested, line numbers, as `SymbolReader.structure`) | partial: no library or source-jar reads |
| find | declarations by kind, visibility, extends, implements, annotation, library | 2000 | `CodeGraphTool.java:251-272` | `code.go:213-224` | partial: `annotated` (what stands on the declaration: `query.Annotated`; 67 = 67 on jk's tree); no `library` |
| rename | rename or move; proven by recompile; runs edited tests and guard | — | `CodeGraphTool.java:84`, `McpRenameCheck.java` | card at `code.go:695`, backend `internal/refactor/rename.go` (`Engine.rename`): build with tests compiled, plan from exact facts, undo record, rebuild, proof (`Plan.prove`), `check` runs the edited members' tests | partial: method (with its override family), field (with accessors, a record's accessor), type (constructors and file); Java and Go. No package rename, no move by a qualified `to`, no string, config or prose candidates (`RenameText`, `RenameMentions`), no guard run |
| delete | safe delete | — | `CodeGraphTool.java:113` | `code.go:723`, backend `internal/refactor/delete.go` (`Engine.safeDelete`) | partial: refuses with every use, an override either way, an entry name, a non-inert annotation from outside the workspace; cuts the declaration and its comment lines, or the file of a type that is all it declares. No reflection-string search |
| move | move a member | — | `CodeGraphTool.java:137` | `code.go` `moveTool`, `internal/refactor/move.go` (`planMove`) | partial: a static method (every overload) or static field to another class, enum or record: qualifiers, unqualified uses, member imports and documentation links requalified, imports added and dropped, the moved text requalified; refused with every hazard (an instance member, an override, a private or package member the other side would not see, a use qualified by something else, a name the target has); proven by a rebuild (each member under its new owner with the uses it had) or undone (`TestJavaMove`, `internal/refactor/move_test.go`). No instance move (`via`) |
| pull_up | member to superclass | — | `CodeGraphTool.java:164` | `code.go` `pullUpTool`, `internal/refactor/pullup.go` | partial: an instance method (every overload) or field to the class its class extends; uses stay as written; refused when it uses its class's own members, is static or private and used, or another class below declares it (jk added `@Override` there instead) (`TestJavaPullUp`) |
| extract_interface | extract and switch uses | — | `CodeGraphTool.java:192` | `code.go:783`, not listed | absent |
| (new) honest completeness on every graph answer | — | — | — | `tier`, `passes`, `askAgainMs` (plan Status Phase 4); every walked text file no extractor reads counted (`coverage.unextracted`) and named by kind in each answer's completeness line (branch `fresh`, `TestUnextractedFilesAreCounted`) | better |
| (new) slowest tests or steps | — (a duration in a held job's line, `McpHolds.java`) | — | — | `journal.go` `slowestTool`, `front/deps.go` `Slowest` | better (new) |
| (new) every tool reachable from any host | — (the old server's extended list, which no host's model can ask for) | — | `tools/list extended=true` | `skill(tool=X)` answers X's card and says how to run it; `skill(tool=X, args={…})` calls a read-only X, and `call(tool=X, args={…})` one that writes, on the same session (`internal/mcp/tools/skill.go` `reach`, `callTool`; `internal/mcp/call.go` `Delegate`). `skill` is read-only and `call` is not, so a host that asks before a tool that writes asks only there (wave D's integration; `deps` left the default list for `call`, which is on it). Tests: `TestSkillReachesOffListTools`, e2e `TestMCPReachesOffListTools` over `jk mcp` | better (new); not tried inside a real host (Claude Code, Cursor) with a model |
| (new) safe-edit tokens | — | — | — | `read` ends `sha path@<12 hex>` per file; rename, delete, move, pull_up and extract_interface take `base_sha` (a changed file refuses the edit, nothing written) and end with `new_sha` for the files written (`internal/mcp/tools/sha.go`, `internal/refactor` `undoRec.written`). Tests: `TestSafeEditTokens`, `TestWrittenFiles`, e2e `TestGoRefactorSHAChain` | better (new): no idempotency key; the check is before the engine's lock, and the engine's own old-text check at each span covers the window |

`impact` and `outline` are `jk code` subcommands and `graph/*` methods only, not MCP tools.

### 3b. The code graph

| Aspect | Old (`OLD/shared/code-graph`, `OLD/plugins/graph`, a `jk-graph` worker) | New (`internal/graph*` inside jkd) | Status |
|---|---|---|---|
| Process | a JVM worker; 4.6–6.9 s to index (`OLD/bench/graph-retrieval/results/2026-11-01/index.jsonl`) | in jkd; first answer on this repository 1.15–1.23 s; jk's Java tree 11.3–11.4 s at about 1 GiB peak (plan Status, "The graph's memory") | partial: faster on Go; slower on jk's Java tree, measured in process only |
| Ids | path-derived, case-folded; overloads share a node, JVM descriptors in `attributes.signatures` | SCIP-shaped symbols (`internal/graph/symbol.go:36-73`); Java overloads by arity in source order (`internal/graph/extract/syntactic/doc.go`) | better shape; Java overloads weaker (below) |
| Positions | a line; javac's refs give the exact name start | spans with line and column (`internal/graph/span.go:26,51`) | better |
| Declaration kinds | `Decl` kind, vis, ann, doc, ext, impl (`Decl.java:28-37`) | open `DeclKind` plus `Subkind` (`internal/graph/model.go:204-236`) | same |
| Edge kinds | contains, method, inherits, implements, imports, re_exports, calls, overrides, references (with context), uses, defines, drops, binds, rationale_for, configures, depends_on (`Relations.java`) | contains, reference, call, read, write, import, type, inherits, implements, overrides, exports, defines, uses, drops (`internal/graph/model.go:249-263`) | partial: no binds, configures, rationale_for, depends_on; read and write split is better |
| Grades | bound, declared, inferred, ambiguous (`Confidence.java`) | the same four (`internal/graph/model.go:10-22`), plus a tier on every answer | better |
| Exact tier, Java | javac TaskListener refs and ASM class facts (Java, Kotlin, Groovy) | javac's attributed trees through the same listener (`References.Names` → `PH/GraphFacts.java`), emitted by the compile as report `jk:graph` and read by `internal/graphsvc/reports.go`. Overloads by erased types, transitive overrides, annotations, constructors, Javadoc, locals, library artifacts (`e2e/BENCH.md`, "Java exact graph facts"). Kotlin and Groovy since branch `jvmfacts`: the member's javac compile reads the classes their compile wrote, as the old graph's `JvmFacts` did, with `GraphFacts`' ids (`PH/LangFacts.java`): calls, field and property uses, types, imports, supertypes, overrides, annotations, spans at the name's token on the instruction's line; Groovy's dynamic calls inferred (ambiguous over overloads) or a name mention | partial: uses bind Java↔Kotlin↔Groovy in every direction and answers are complete (`TestJavaGraphKotlinExact`, `TestJavaGraphGroovyExact`: usages, overrides through a Java interface, a Kotlin property read from Java, renames of a Kotlin method, a Kotlin property with its accessors, a Java method Kotlin calls and a Groovy method Java calls, each proven by rebuild; safe delete refused); a Kotlin or Groovy file counts as unread until a build reported it as it is (no syntactic tier: an edit is unread until the next build). Not read: inline-function calls, operator conventions, delegated properties, Groovy's dynamic property access and pre-indy call sites; local variables. Scala: no facts, counted unread; under `build -S` tests are exact once the background compile a question starts has run (`internal/front/testcompile.go`) |
| Exact tier, other | none | Go (`internal/gopack/gograph`) | better |
| Syntactic tier | regex scanners: JVM sources, JS/TS (oxc), md, json, yaml, properties, toml, xml, html, css, sql, sh, Dockerfile, Makefile, `.env`, services (`Extractors.java:15-85`) | Go (`go/parser`), Java, TS, TSX, JS (tree-sitter), env and config files (`internal/graph/extract/envconfig`) | partial: a real parser where it exists; no Kotlin, Groovy (their compile's exact facts only, unread while edited and not built), Vue, SQL (designed and measured: `docs/design/sql.md`), markdown, HTML, XML |
| Queries | query, path, neighbors, usages (transitive, impact folded in), read, find, rules (`GraphService.java:39-52,273-298`) | usages, find, outline, anchors, impact, resolve (`internal/graph/query/query.go:335-998`), read, query | partial: no path, neighbors, rules, transitive usages, library |
| Libraries | public API and sources of locked jars (`LibraryApi`) | none | absent |
| Refresh | stat walk, fragments keyed by content and extractor version | stat walk, fragments keyed the same; an edit persists as a delta over a mapped base snapshot, bases built and merged on disk, a bulk read parsed in a helper process (`internal/graphsvc`, `internal/graph/delta.go`, `union.go`; `TestAnswersEqualOnTree`); exact pass per member in the background (`internal/graphsvc/exact.go`) | same |
| Bench | graph-retrieval recall 0.98–1.00, precision 0.78–1.00, 32–190 tokens per question (`OLD/bench/graph-retrieval/results/2026-11-01/TABLE.md`) | never run (plan Status Phase 4); Go recall of syntactic against exact 94.7% (`internal/graphsvc/BENCH.md:64`) | absent |

**What the old graph knows about Java that the new one does not.** This is the central gap.

From javac (`OLD/plugins/java-compiler/src/main/java/cc/jumpkick/java/compiler/References.java`,
read by `OLD/plugins/graph` `ReferenceIndex`). The listener runs after ANALYZE and before lowering,
for every compile that passed. It records the exact start of every name javac resolved, with a kind:
- `d`: the declaration's own name (a constructor's name records its class).
- `r`: a reference in code, imports included.
- `w`: a write (`=`, compound assignment, `++`, `--`).
- `j`: a Javadoc `{@link}` or `@see`.

Symbols are `T <binary name>`, `M <owner>#<name><erased descriptor>` and `F <owner>#<name>`.
That covers:
- every overload apart, by descriptor;
- method references and references inside lambdas, at their positions;
- implicit members (enum `values()`, default constructors) placed at the class name.

From class files through ASM (`OLD/server/guard` `FactsExtractor` → `JvmFacts`):
- bound calls, lambda bodies included;
- field reads and writes;
- type references inside generic signatures;
- retained annotations (`@Annotation` usages, `find annotated`);
- supertypes, so inherits, implements and overrides edges are compiler truth;
- the string facts behind env, config, route, SQL and bean anchors.

Locked jars, through `LibraryApi`.

The new Java tier is tree-sitter only (`internal/graph/extract/syntactic/doc.go`, Java section):
- types resolved by imports, enclosing types and guesses;
- an unresolved receiver is a name mention, linked as inferred or ambiguous;
- overloads matched by arity, and only for calls on a type in the same file;
- no overrides edges, so usages through an interface miss for Java;
- no implicit members, no anonymous-class members;
- annotations only as tags, so there is no annotation usages query;
- no generic attribution, no Javadoc references, no Kotlin or Groovy.

Every Java answer says `tier: syntactic` and is never complete. That is honest, but it is weaker
than the old graph on every Java question that needs a type.

Route back: the facts files still exist in the old compiler. The pack host already runs
`ZincJavaCompiler`. Turning the `References` listener on in the shared worker, reading
`classes-refs` and `JvmFacts` in a `graph/extract` handler, and emitting fragments in the new id
scheme is **M**. Overload disambiguators and override edges come from the descriptors.

### 3c. Anchors

| Aspect | Old | New | Status |
|---|---|---|---|
| Kinds | config, env, route, table, column, port, json, bean (`Anchors.java:30-44`) | the same vocabulary (`internal/graph/anchor.go:21-29`) | same |
| env and config extractors | regex over files plus class-file reads (`System.getenv`, `@Value`, `@ConfigurationProperties`) | files only (`internal/graph/extract/envconfig`); no code-side reads in Java or Go | partial |
| route, table, column, port, json, bean extractors | `JvmRoutes`, `Sql`, `Liquibase`, `JvmSql`, `JsonDtos`, `ViewAnchors`, `Requests` | OpenAPI routes only (`envconfig/config.go:186`); the rest not ported (`envconfig/envvars.go:8-10`, plan Status Phase 4); tables and columns designed with a parser per dialect, measured (`docs/design/sql.md`) | absent |
| Push after a passing build | lines appended to the MCP verdict, cap 5 files (`AnchorsLeft.java:39`, `McpJobRuns.java:110,134`), MCP only, `[graph] anchor-tail` | same rules, ported (`internal/anchors/anchors.go:1-30`), also written to the results file (`internal/front/anchors.go:25-107`); skipped on trees over 2,000 files whose linker is not in memory (plan Status); `build(jid=N)` and `build(id=…)` carry them too (`Journal.Verdict`) | better for small trees, partial for large ones (jk's Java tree is over the bound) |
| A file's usages lead with what its last edit left stale (the call the verdict's `+N more` line names) | `FileAnchors.java:57-120` | CLI `graphapi.go`; MCP since branch `agents` (`GraphView.Stale`, `code.go` usages) | same |
| A field's or type's anchors before its uses | `GraphUses.java:433-438` (`fieldImpact`, `typeImpact`, from binds edges) | none: the graph has no binds edges (§3b) | absent |
| Read, grep or edit results carrying anchors | none: the old `read` tool and the hook attach none (`SymbolReader`, `AgentHook.java`) | none | same (neither) |
| Another session editing the same anchors (`W … is also editing …` on a verdict) | `Overlaps.java:131-152`, `McpJobRuns.overlap` | `internal/anchors/overlap.go` (`Overlaps`: the old rules, each told once, 78 columns), fed by the graph refresh hook and claimed by the session whose passing build comes next; `internal/front/anchors.go` appends it to the MCP verdict and the results file (`TestOverlaps`, e2e `TestOverlapsAcrossSessions`) | partial: MCP sessions only (a CLI build's record carries no session); the edited files are those a refresh saw change, given to the next session that builds, not each session's own diff |

### 3d. Refactorings

| Refactoring | Old | New | Status |
|---|---|---|---|
| rename (method, field with accessors, type, package) | `SymbolRename`, `PackageMove`, `RenameAlso` at javac spans | `internal/refactor/plan.go` (`planRename`) from the graph's exact facts (Java's `jk:graph` reports, Go's `gograph`), the language's rules as descriptor data (`protocol.RefactorRules`: Java `PH/PackHostMain.refactorRules`, Go `internal/gopack/pack.go` `RefactorRules`); name matches no compiler saw are candidates `c1…` applied with `also`; with the rules' `usesSpellName` (Java's) both builds cover only the members whose files spell the old or new name (`internal/refactor/scope.go`, `TestScopeForSpelledNames`) | partial: no package rename or type move; no text candidates; the wide rename on jk's tree 50.0 s on branch `graph-disk2` (its scoped build starts while the graph indexes; 72.7 s on main in the same session) against the Java-only jk's 36.6–37.0 s; on branch `fresh` it builds nothing first when its scope's facts are fresh: 31.8 s at load 46, proven (one run; the check build is 29.1 s of it); on branch `graphlean` it builds first only the members whose test sources spell the names (16 of 21 on jk's tree): 47.0 s against main's 48.6 s, quiet pair, proven |
| safe delete | `SafeDelete` | `internal/refactor/delete.go` (`planDelete`) | partial: no reflection or config strings |
| move member (static, instance) | `MoveMember`, `InstanceMove`, `MoveHazards` | `internal/refactor/move.go` from exact facts; Java's spelling (qualifier, `#` in Javadoc, imports, `static`, `java.lang`) as `RefactorRules.moves` from `PH/PackHostMain.refactorRules` | partial: static members only (`TestJavaMove`); no instance move through a field or parameter; strings naming the member are not searched |
| pull up | `MoveMember` | `internal/refactor/pullup.go` | partial: refuses where jk would add `@Override` to another subclass (`TestJavaPullUp`) |
| extract interface | `ExtractInterface`, `InterfaceSwitch` | none (`jk code extract-interface` and the MCP card exist; jkd does not serve it and says so) | absent |
| Verification | `RenameStore` undo files; recompile touched modules; `RenameProof` (the new name has exactly the old one's references); undo on failure; MCP runs edited tests and guard (`McpRenameCheck`) | `internal/refactor/apply.go` (undo record before the first write), a build of the workspace with the test stage skipped (tests compiled, `skipKinds`), `Plan.prove` on the settled graph (every renamed id's sites as planned, the old id gone, a renamed type's members' use counts); a failed build or proof restores every file (`TestJavaRefactor`) | partial: no guard run |

Plan §7 puts Java on rung three of the refactoring ladder. The new system has rename and safe
delete at the compiler's spans with verify-by-recompile, in Go over the graph's exact facts, for
Java and Go (branch `refactor`). Move, pull up and extract interface are **M** each: they need a
body's extent, its imports and requalified uses, which the facts give, and the old engine's
`MoveMember`/`ExtractInterface` text rules, which could be reused through the pack host.

### 3e. Agent wiring and benches

| Feature | Old | New | Status |
|---|---|---|---|
| `AGENTS.md` section, `.mcp.json`, Claude settings and hook, Cursor, VS Code, Gemini, opencode, agy, Codex | `AgentsCommand`, `OLD/shared/core` `AgentSetup.java:30-84`, `AgentsGuide` | `jk agents [-A] [-R] [-g]` → agents/setup (`cmd/jk/agents.go`, `internal/front/agents.go`, `internal/agents`): the same files and merges, plus Codex (`.codex/config.toml` by a comment-keeping TOML merge, `.codex/hooks.json`), Copilot CLI (`.github/hooks/jk.json`, denials only), Windsurf, Zed, Cline, Kilo Code, Continue and Kiro (MCP entry and an always-on rule or steering file), a machine-wide mode (`-g`: each host's user-level MCP entry, no hook), `jk doctor` running each installed hook on a sample call, re-applied by `jk self update` from `<JK_HOME>/agents.json`; `-R` leaves the project and the home byte for byte as they were (`TestRemoveRestoresTheTree`, e2e `TestAgentsRemoveLeavesNothing`); the neutral texts name no harness verb, each pack's part from its `agents` directory (`packs/java/agents`); e2e `TestAgentsWiring` | better: 14 hosts against 7; the new hosts' paths and formats are from Gortex's adapters and vendor docs, not checked against the hosts themselves; Claude Code's machine-wide entry is a note (`claude mcp add --scope user`) |
| Refreshed by a build | `BuildVerbCommand.java:217-226` | after every build-shaped job, where AGENTS.md has the section (`front.go` `observe`) | same |
| `jk new` wires agents | `NewProjectAgents.wire` | no `jk new` | absent |
| Pre-tool-use hook | `jk agent-hook` (deny mvn/gradle, nudge a symbol grep) | `jk agent-hook --deny <the packs' programs>` (`internal/agents/hook.go`); no daemon needed | same |
| Skill topics | 11 | 8 (imports, plugins, guards: features absent); `jk skill [-l] [topic]` | partial |
| Graph-retrieval bench | `OLD/bench/graph-retrieval` (compiler truth, `Truth.java`) | `TestGraphRetrievalBench` asks its questions over each system's MCP; on 2026-11-28 the Java-only arm answered commons-cli, jkd could not build the corpus (Central answered 429; gs-multi-module needs `[spring-boot]`) (`e2e/BENCH.md`, "Agent benches") | partial |
| Agent-loop bench | `OLD/bench/agent-loop` (scenarios, harness, many result sets) | tier 0 scripted on both systems (`TestAgentBenchTier0`); tiers 1 and 2 through `e2e/agentbench/run` (not run: model calls) | partial |
| MCP resources and prompts | `jk://skill`, prompts | the same (`internal/mcp/tools/set.go:140-200`) | same |

---

## 4. The short list

Ordered by what a Java user and an agent lose today. Sizes are for the shortest route.

1. **Java exact graph facts** (`graph/extract` in the pack host). Without them, every Java answer is
   syntactic: overloads by arity, no override edges, no annotation queries, never complete. Reuse
   the javac `References` listener and ASM `JvmFacts`, which already run beside the shared
   compiler. **M**.
2. **The refactoring engine, rename first.** Rename is one of the six default tools and the main
   reason an agent picks jk over grep. It needs 1, then a Go engine that edits at spans, asks the
   pack to recompile, proves and undoes. **M** for rename, **L** for all five.
3. **Test selection end to end.** `jk test -S/-I/-E/-s` do not exist, and an MCP `build` with
   tests is silently ignored for Java. Add CLI flags and read `request.tests` in
   `PH/Planner.forkSpec` and `CaseRun`. **S**.
4. **Dependency editing** (`deps`, `why`, `outdated`, `update`, `lock`, `add`, `remove`). It
   removes the second default MCP tool and every CLI verb a user adds a library with. Reuse
   `LockOrchestrator`, `OutdatedPlans` and the old `WhyLines` behind a pack method. **M**.
5. **Corporate repositories in the solve.** These cover declared repos, credentials, mirrors,
   settings.xml, proxies and `--offline`. Today a private repository works only for rows old jk
   already locked. `RepoGroupBuilder.buildFor` in the pack host, proxies in minenv, and
   `pack.Config.Offline`. **S**.
6. **Agent wiring**: done on branch `agents` (`jk agents`, `jk agent-hook`, `jk skill`, 8 topics).
   Left: imports, plugins and guards topics (their features first), `jk new`.
7. **The agent bench and the graph-retrieval bench on Java.** Runnable on both systems (branch
   `agents`, `e2e/BENCH.md` "Agent benches"); tier 0 scripted ran; tiers 0 and 1 with a model ran
   (branch `bench070`, "Agent bench, tier 1"). Left: tier 2, and a jkd build of the whole corpus
   (commons-lang's JMH test compile, `[spring-boot]` for petclinic).
8. **Publish, signing and release.** Branch `ship`: `jk install`, `jk publish` to a Maven
   repository through jkd's credentials with GPG signatures, the Central bundle, the sources and
   javadoc jars, the jlink image, archives and `jk native`. Left: the Portal upload, Sigstore, SBOM
   and provenance files, the release flow, the OCI image. **S–M**.
9. **Generators and framework batteries** (protobuf, openapi, jooq, Spring Boot, Quarkus, …), and
   Kotlin (compiled since branch `langs`, with Scala and Groovy). They are silently built as plain Java. First make `Unsupported` name every table it
   ignores (**S**). Then build a plugin-step bridge over `PluginLaunch` (**M**), and add each
   battery (**S–M**).
10. **IDE sync** (IntelliJ model, BSP, VS Code routes) and **format/guard**. IntelliJ users lose
    project import, and teams lose their gates. IDE **M–L**; format **M**; guard **M–L**.

Next after these: dev, coverage, quarantine, native and OCI images, `jk new`, import from
Maven/Gradle, `jkx`, the explain forecast, a first signed release.

**What the new system does that the old one cannot:**
- **Memory.** One shared javac JVM: cold build 39 s against 57 s, compiler memory 1.9–2.7 GiB
  against 11–13.5 GiB on jk's tree. jkd itself takes 64–92 MiB over a build.
- **Robustness.** Containment, leases and admission are on. Children are killed after jkd dies
  (0 of 55 left). A successor daemon recovers a predecessor's runs. The cache is pruned on its own.
- **Cache keys.** Same-size edits and environments are caught. Test results are keyed on what the
  suite actually read. Results are refused when an input moved during the run.
- **Other languages.** Go is built at intercept depth with exact graph facts, and Java and Go build
  in one DAG. A neutral pack contract (`pack/1`) has a delegate-depth proof.
- **Honest graph answers.** Every answer carries its tier, the passes still running and when to
  ask again. Graph positions are spans, and ids are SCIP-shaped.
- **New views.** `jk code outline` and `impact`, `jk slowest` over steps, and `jk details`.
- **Anchors in results.** Stale anchors are written to the results file too.
- **Client.** It is 13 MB against 40 MB, and `--version` takes 2.1 ms.

## 5. Where the plan's Status and the code disagree

1. **Lock modes.** Status says frozen/lock/update are done. Nothing can trigger `update`
   (`FreshenLock` is never set), and the pack host ignores the `Update` list.
2. **Soft toolchains.** Status says "the Java pack marks nothing soft". `PH/Planner.java:160-168`
   (`soften`) marks every action not flagged exact as `toolchainSoft`.
3. **C2.** Status says test files read outside the classpath are not keyed. `PH/TestReads.java:95-122`
   keys them and refuses to store a run that read files its key lacked.
4. **`jk run` for Java.** Next item 1 still lists "a program in the host's `run` plan". It is done
   (`PH/Planner.java:589`, `internal/pipeline/program.go`), as the Java pack paragraph says.
5. **Flaky.** Status lists flaky as done. It is detection only; the old verb was mostly quarantine.
6. **Unsupported tables.** `packs/java/DESIGN.md` says `Unsupported` names what the pack does not
   build. It names one table out of about fifteen.
7. **Offline and proxies.** `--offline` never reaches the Java solve, and a spawned jkd drops
   `*_PROXY`. Neither document says so.
8. **IDE clients.** Plan §10.3 moves IntelliJ and VS Code to the client contract in phase 1. The
   Phase 1 status does not mention them, and both are broken against jkd.

## Not determined

- Nothing was run, so every row is about code paths, not observed behaviour. That includes the JDK
  download, settings.xml reading and the 2,000-file anchor bound on a real tree.
- Whether a jk-checkout member using a plugin table such as `[protobuf]` plans with no warning is
  inferred from `Unsupported.TABLES`, not observed.
- How much javac-fact work in the shared worker would cost in compile time.
- The graph bench numbers for the new system on Java: there are none to compare.
