# Spike: graph facts apart from the compile, fetched and indexed only when a workspace asks

Measured 2026-12-08 on tip `e77d3c03` (workstation: 24 threads, 30 GiB, other workers beside it;
the one-minute load is beside every row). Helpers: `e2e/lazyfacts_bench_test.go`
(`TestLazyFactsSpike`, `TestLazyFactsRetention`) and `e2e/testdata/lazyfacts` (a Java agent that
records the javac worker's tasks, and `FactsReplay`, which runs them again). No product change.

**Owner's decision (2026-12-08), which this note plans:** facts are always produced as the
compile's by-product, stored as their own blob apart from the compile's result, fetched from a
shared cache only when a workspace is graph-active; the graph index is built only on a question
or an agent session, never as a side effect of a build; facts and graph state both expire.

**Built (branch `lazy-facts`, 2026-12-09, JK-DCG89 and JK-8W9X2):** every step of section 9,
in the order 1, 7, 2, 3, 4, 5, 6; plan Status ("Java exact facts", "Graph-active workspaces") and
`e2e/BENCH.md` ("Graph facts apart from the compile") say what exists. Sections 1 to 8 describe the
tree before it.

## 1. How facts are stored and fetched today

| Where | What |
|---|---|
| `packs/java/jvm/server/pack-host/…/MemberActions.java` | every javac compile (main, fixtures, test) declares an output `graph` (`compile-graph.jsonl`, `compile-test-graph.jsonl`, …) and a report `{output: graph, format: jk:graph}` (`GraphFacts.output`, `GraphFacts.REPORT`); `Langs.scalaCompile` removes both for a Scala member |
| `GraphFacts.Session` (`PackWorkerMain` compile op) | collects the names javac attributes through the `References` listener (`plugins/java-compiler`, attached in `ProvenanceJavac.run`), writes the report after a passing compile and copies it to the compile's state as `graph-facts.jsonl`; an incremental compile merges the kept facts of the sources it skipped, and a missing or old-version state file makes it a full compile (`covers`) |
| `LangFacts` (`layOutBeside`) | Kotlin and Groovy facts, read from the classes their compiler wrote, appended to the same report: no compiler of their own |
| key | the compile's one key (`Planner.key`): facts are one more output of `java:compile`, so they share its record |
| store | `internal/pack/outputs.go` `store` → `action.Cache.StoreFiles`/`StoreMixed`: one record, every output a blob in `<home>/cache/cas` |
| restore | `Executor.restore` lays down only stale outputs (`RestoreMapped` with `placer(stale)`), but `Cache.fetchMissing` first fetches **every** blob the record names, and `Cache.Restorable` (forecast and hit check) requires every blob local or the remote record whole: one output cannot be left unfetched today |
| remote | `Cache.Upload` (queued, `upload.go`) sends every blob the remote lacks, then the record: facts travel with every compile, up and down |
| graph | `Executor.collectReportsAs` skips `jk:graph`; `pipeline` `wsEntry.noteReports` remembers each plan's `PlannedAction.GraphReports()` paths (in memory: a restarted jkd knows them after its first plan, or from `table.json`'s `reportRec`); `graphsvc` `scanReports`/`applyReports` stat and read the report files at every refresh, so the graph reads facts only when it refreshes (a question, or `Background` after a passing build) |

## 2. Sizes after one cold `jk build -S`

| | jk's tree | guava |
|---|---|---|
| javac tasks (sources); with Error Prone; with a processor path | 48 (3,336); 47; 47 | 8 (1,210); 4; 4 (the other 4: one-source module-info probes) |
| cold build: wall, tree CPU, peak (load) | 30.4 s, 144 s, 2,345 MiB (2.9) | 27.0 s, 119 s, 1,733 MiB (2.4) |
| fact reports: count, MiB, largest | 49, 97.3, **35.9** | 3, 23.9, 18.8 |
| action-output blobs in the CAS: all / facts share | 266.6 MiB / **36.5 %** | 52.4 MiB / **45.6 %** |
| class blobs in the CAS (jars 81.9, packages 52.2 MiB beside) | 35.1 MiB | 10.4 MiB |
| output tree: reports / state `graph-facts.jsonl` / class files | 97.3 / 97.3 / 66.7 MiB | 23.9 / 23.9 / 18.7 MiB |
| whole home (CAS, records, journal) | 574 MiB on disk | 93 MiB on disk |

The facts are written three times: the CAS blob, the report in `target/`, and the state copy. On
jk's tree that is 292 MiB for an unused graph, more than all its class files (66.7 MiB), and the
largest compile's report alone (35.9 MiB) crosses the heavy-record line (section 8).

## 3. What making facts later costs on a built tree

`FactsReplay` runs the 48 recorded javac tasks again in a JVM of its own (12 threads; each task
reads its siblings' classes from the built tree, so the tasks have no order), with the worker's
`References` + `GraphFacts` listeners. **The facts of every mode are byte-identical to the
build's reports** (3,329 of 3,329 fragments, `bare` and `full`, both runs). Alternated runs,
heavy and self-host locks held:

| jk's tree | wall | CPU | peak RSS | load |
|---|---|---|---|---|
| rebuild: `jk build -S --force` (facts as by-product) | 32.1 / 31.6 s | 150 / 150 s | 1,957 / 1,915 MiB | 5.5 / 8.1 |
| replay `full`: the compiles as they ran | 18.5 / 18.3 s | 175 / 171 s | 3,334 / 3,485 MiB | 4.1 / 6.7 |
| replay `analyze`: parse, processors, attribute, flow; plugins kept | 17.3 / 16.7 s | 165 / 157 s | 3,496 / 3,857 MiB | 5.3 / 7.2 |
| replay `bare`: `analyze` without `-Xplugin` (Error Prone, NullAway) | **9.9 / 10.2 s** | **85 / 89 s** | 2,741 / 2,732 MiB | 3.5 / 7.3 |

| guava (javadoc 32–33 s of the rebuild's CPU) | wall | CPU | peak RSS | load |
|---|---|---|---|---|
| rebuild: `jk build -S --force` | 26.3 / 26.6 s | 117 / 123 s | 1,511 / 1,573 MiB | 3.2 / 4.7 |
| replay `full` | 12.2 / 12.2 s | 64 / 63 s | 1,235 / 1,327 MiB | 3.0 / 3.9 |
| replay `analyze` | 11.4 / 11.4 s | 59 / 58 s | 1,272 / 1,244 MiB | 3.7 / 4.2 |
| replay `bare` | **4.5 / 3.8 s** | **26 / 22 s** | 1,064 / 1,174 MiB | 2.6 / 4.2 |

guava's four real compiles (1,206 sources) replay; jk's four one-source module-info probes, made
through its own file manager, do not run standalone (`module not found`) and are left out. Their
facts match the build's too: 905 of 905 fragments.

Reading. Code generation is 5–8 % of a compile's CPU (`analyze` against `full`: 161 against
173 s on jk's tree, 58 against 63 s on guava); Error Prone and NullAway are most of the rest
(`bare` 87 s on jk's tree, 24 s on guava). A facts-only pass is therefore `bare`: 40–50 % of a
compile's CPU, its wall bounded by the largest member rather than the DAG (10 s against a 32 s
rebuild on jk's tree, 4 s against 26 s on guava). Annotation processors must still run where
sources use what they generate (the replay keeps every processor path); Kotlin and Groovy need
no compiler (`LangFacts` reads classes); Scala has no facts. The by-product costs 1–7 % wall and
~5 % CPU (BENCH.md, JK-XVXM4): with production always on, a facts-only pass is needed only to repair facts lost while the classes stayed (section 8).
The replay's own figures are not jk's: one fresh JVM per run, no pooled file manager; compare
modes with each other, and `rebuild` with today's cold build.

## 4. What reads facts or a graph without a question

| Feature | Needs | Today | Under the decision |
|---|---|---|---|
| anchors after a build (`internal/front/anchors.go`, verdict and `jk-results.md`) | a graph (env/config/route anchors come from the syntactic `envconfig` extractors, not from facts) | refresh when indexed; else a first index unasked when the workspace has ≤ 2,000 files (`graphsvc.Background`, `DefaultBackgroundFiles`), none under CI (the job's CI reading, now `ci.Detect`, JK-XVXM4) | only when graph-active; no first index after a build |
| overlaps across MCP sessions (`anchors.Overlaps`) | a graph | same as anchors | same; an agent session activates, so agents keep them |
| AGENTS.md refresh (`front/agents.go`) | neither | after every build | unchanged |
| `jk code status` (`graphsvc.Status`) | table on disk | never indexes | unchanged; says "not graph-active" |
| freshener (`front/fresh.go`), test compiles (`front/testcompile.go`) | facts of what changed | started by a question | unchanged (a question activates first) |
| refactor verbs (`internal/refactor`: rename/delete/move prove by rebuild) | exact facts, settled | build first when not indexed (`freshView`) | activate, then build or fetch facts |
| dashboard graph views, `/api/graph*`, MCP graph tools | a graph | index on demand | each call activates |
| Go exact tier (`gograph`, in process) | `go/packages` pass | on a question, and after a build through `Background` on small workspaces | only when graph-active |
| test selection, packaging, anything else in the build path | — | nothing reads facts | — |

## 5. Graph-active: where it lives, what sets it

Today's rule, `graphsvc.Service.Indexed` ("a table in memory or on disk"), already survives
restarts and is per workspace (`<home>/graph/<hash of root>/table.json`). Make it the flag, with
two additions in `table.json`: `askedAt` (the last activating event) and the root, so an expiry
needs no other file. Activating events: any graph question (`jk code *`, `graph/*`, MCP graph
tools, HTTP graph routes), refactor verbs, and an MCP session's first call that names the
workspace (owner's proposal; one line in `internal/mcp` session setup). A build never activates.
A setting is no longer needed for production (always on); see the choices at the end.

## 6. Other packs

Go: facts are already on demand (`graph/extract` through `gograph.Member`, typed in process),
never part of a compile output and never in the cache; the only unasked work is `Background`'s
first index and pass after a build, which the decision deletes. Node and SQL emit no `jk:graph`.
Kotlin/Groovy facts ride in the Java compile's report and move with it. Scala: none.

## 7. Three options, per user (jk's tree / guava)

| | build-once user | active agent user | CI |
|---|---|---|---|
| lazy (no facts until asked) | 0 CPU, 0 bytes | first question pays a `bare` pass (10 s, 87 CPU-s / 4 s, 24 CPU-s) or a rebuild; shared cache never has facts | 0 |
| always, as today | +5 % CPU; 292 MiB / 72 MiB on disk for 30 days (the heavy record 12 h); every remote compile hit downloads the facts (97 MiB / 24 MiB) | facts at hand | +5 % CPU, uploads facts with every record |
| **middle (chosen)** | +5 % CPU; one facts blob per compile in the CAS (97 MiB / 24 MiB) until the action windows take it; a remote hit downloads none | first question fetches the facts records (or finds them local), no compile | +5 % CPU, uploads facts records |

## 8. Retention

Today (`TestLazyFactsRetention`; every file under `<home>/cache` and `<home>/graph` aged, then
`jk cache clean`, which runs `pipeline.Maintain` forced):

| jk's tree | records (compiles) | action blobs MiB (facts) | CAS MiB | graph state MiB (fragment blobs marked / present) | `target/` MiB (reports, state facts) |
|---|---|---|---|---|---|
| built, nothing asked | 197 (49) | 266.6 (97.3) | 570 | 0 | 472 (97.3, 97.3) |
| + 13 h unused, retention | 195 (48) | 169.7 (61.4) | 457 | 0 | 472 (97.3, 97.3) |
| + 31 days unused, retention | 0 | 0 | 0 | 0 | 472 (97.3, 97.3) |
| built, then one question | 213 (65) | 307.0 (126.8) | 699 | 283 (6,851 / 6,851) | 570 (126.8, 126.8) |
| + 13 h unused, retention | 211 (64) | 210.1 (90.9) | 500 | 283 (6,851 / **0**) | 690 |
| + 31 days unused, retention | 0 | 0 | 0 | **283** (6,851 / 0) | 690 |

| guava | records (compiles) | action blobs MiB (facts) | CAS MiB | graph state MiB (marked / present) | `target/` MiB (reports, state facts) |
|---|---|---|---|---|---|
| built, nothing asked | 14 (3) | 52.4 (23.9) | 92 | 0 | 105 (23.9, 23.9) |
| + 13 h / + 31 days unused, retention | 14 (3) / 0 | 52.4 / 0 | 76 / 0 | 0 | 105 (23.9, 23.9) |
| built, then one question | 21 (6) | 54.6 (25.0) | 210 | 141.8 (3,249 / 3,249) | 112 (25.0, 25.0) |
| + 13 h unused, retention | 21 (6) | 54.6 (25.0) | 158 | 141.8 (3,249 / **0**) | 112 |
| + 31 days unused, then root deleted, retention | 0 | 0 | 0 | **141.8** (3,249 / 0) | 0 |

In the asked arms the question started jkd's test compiles (`front/testcompile.go`), so the
compile count and `target/` grow after it; jk's tree had no "root deleted" step (guava's shows it).

Findings:
- Fact reports follow `action.DefaultPolicy` (`internal/action/prune.go`) with their compile:
  30 days unused, then least recently used to the cache limit (`pipeline.ReadCacheLimit`,
  `docs/design/cache-limit.md`), run at an idle boundary (`Pipeline.Maintain`: daily, past the
  limit by a quarter, or on a low disk) or by `jk cache clean`. Confirmed.
- **The heavy rule takes compiles early.** A record naming a blob of 32 MiB or more is heavy (12 h,
  2 GiB, `HeavyPolicy`): jk's largest compile report is 35.9 MiB, so that compile's record (its
  classes) goes after 12 h unused, because of its facts. Seen: 49 → 48 compiles at 13 h.
- **The graph's fragments are swept by the action cache's retention.** `graphsvc` stores fragment
  blobs in the shared CAS (`casBlobs`, `pl.Store()`), but `Pipeline.prune` names only the
  gocacheprog index and the packages as live sets, so its sweep ("blobs no record names") deletes
  every fragment older than the 1 h grace: 6,851 marked, 0 left after one pass. The graph still
  answers from its snapshot; a relink from the fragment cache re-extracts. A defect today.
- **Graph state never expires.** `graphsvc.Sweep` (every 6 h) deletes keys and blobs no table
  names; no code deletes a `table.json`, snapshot or delta: 283 MiB of jk's tree stay after
  31 days, and after the root is deleted (guava: 141.8 MiB left after the root was deleted).
- The output tree's reports and state copies live as long as `target/` (`jk clean`, or the
  user deleting the project); `workspace.OrphanOutputDirs` removes only `<home>/out` trees whose
  root is gone (manifest-less roots).

## 9. Build plan for the decision (each step mergeable, measured, with its test)

1. **Fix: graph fragments are a live set of the cache's retention.** `Pipeline.prune` adds
   `graphsvc`'s marked blobs (the `owned` index) to `pol.Live`; test: the retention arm above keeps
   6,851 / 6,851. Deletes nothing.
2. **Detached outputs in the pack contract.** An output may declare `"detached": "graph"`
   (neutral word: the subsystem that wants it): jkd stores it in a record of its own under a
   derived key (`H("detached", compileKey, name)`), kind of the action, and the action's record
   no longer names it. `Restorable`/`fetchMissing` ignore detached records; `Upload` sends both.
   Test (`internal/action`, `internal/pack` toy pack): a compile record is byte-identical with and
   without the detached output; a hit restores the classes and fetches no facts. Bench: remote
   hit of jk's tree downloads 97 MiB less. Deletes `PlannedAction.GraphReports`' path reading.
3. **The graph reads facts from detached records, not from `target/`.** `graphsvc.Report` names the
   action's derived key; `scanReports` stats the record, `applyReports` reads the blob
   (`Cache.OpenBlob`, fetched from the remote tier only here). The Java pack stops laying the
   report into `target/`. Deletes the report files (97 MiB on jk's tree) and the stat-a-path code.
4. **The incremental compile reads its previous facts from jkd.** jkd hands the worker the last
   facts blob of the task as an input; `GraphFacts.write` merges from it. Deletes the state copy
   `graph-facts.jsonl` (97 MiB) and `GraphFacts.covers`' forced full compile on a missing file
   (a missing blob gives a full compile once, as now).
5. **Graph-active, and nothing graph after a build otherwise.** `askedAt` in `table.json`, set by
   the activating events (section 5). `anchors.compute` and `observe` do nothing for an inactive
   workspace. Deletes the job's CI reading's use in `internal/front` (`noteCI`, `ciJob`, the CI test
   `front/ci_test.go`), the unasked after-build first index (`compute`'s "first" branch,
   `Background`'s small-workspace first index and `DefaultBackgroundFiles`). Test: front tests for
   active/inactive; e2e: a build-once of jk's tree leaves no `<home>/graph`.
6. **Expiry of graph state.** `graphsvc.Sweep` deletes a workspace's directory when its root is
   gone or `askedAt` is older than the window; its fragments go with step 1's live set. Test with a
   fake clock; e2e retention row "root deleted" shows 0.
7. **Facts out of the heavy pass.** A detached record is never heavy and is evicted on its own
   (they may go first under the budget: losing them costs a fetch, not a compile). Test in
   `prune_test.go`. Then the repair path: an active workspace whose facts record is gone while the
   compile hits runs that compile again (`bare` pass later, only if measured worth it).
8. Docs: plan Status, `docs/manifest.md` (no key), BENCH row for a remote hit and a first question.

Risks: the first question on a workspace built from a remote cache fetches every facts record at
once (97 MiB on jk's tree): stream them and answer from the syntactic tier meanwhile (the tier
note exists); a shared cache written by an older CI holds compile records without facts records
(step 7's repair recompiles them, the first time only); detached records double the record count
in the cache's sweep and the remote's lookups (one more key per compile: look them up in the
same batch); an agent session that only builds now activates and pays an index (8 s on jk's
tree) on its first call.

## Choices for the owner, with a recommendation

| Choice | Options | Recommended |
|---|---|---|
| activating events | questions and refactor verbs only; + any MCP session's first call naming the workspace; + `jk web` graph views | all three: an agent at work is the audience of anchors and overlaps |
| where the flag lives | `table.json` (`askedAt`) beside the graph; a file of its own; the journal | `table.json`: one directory to expire, survives restarts already |
| graph index window | 7, 14, 30 days since the last activating event | 14 days: an agent's project stays warm across a holiday week; root gone: next sweep |
| a setting at all | none; `[config] graph = "always"` (index after every build, for anchors without a session) | none now; add the key when someone asks for anchors in plain CLI use |
| heavy rule | exempt detached records; raise the 32 MiB line | exempt detached records (step 7) |
