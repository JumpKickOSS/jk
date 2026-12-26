# Go-forward plan

Decided by the owner on 2026-11-28. This file is the order of work from here; `docs/plan.md` stays
the design and its Status section stays the truth about what exists. Where the two disagree on
direction, this file wins and `plan.md` is to be brought into line.

## Decisions

1. **The Go implementation is the product.** No new development happens in the Java-only jk. It
   stays as a reference to learn from and to bench against in the short term, then it is archived.
2. **Repositories.** `JumpKickOSS/jk` becomes `JumpKickOSS/jk-java`. A fresh `JumpKickOSS/jk`
   starts from a shallow copy of this tree: all the Go code, and the Java the Java pack needs to
   run (today that Java lives on branch `wip/pack-host` of the old repository). A clean cut: no
   history carried over. Locally `~/src/oss/jk` becomes `~/src/oss/jk-java` with its origin
   repointed.
3. **Languages, in this order** (the owner's list, 2026-11-28; it replaces the earlier order):

   | Phase | Languages |
   |---|---|
   | 1 | Java/Kotlin/Groovy, Go |
   | 2 | TypeScript/JavaScript, SQL |
   | 3 | Python |
   | 4 | Scala (if cheap), then C# |
   | 5 | Rust |
   | 6 | Swift |
   | 7 | PHP, Ruby |
   | 8 | C/C++ |
   | after 8 | other .NET languages (VB.NET, F# and the like), only if cheap |

   No long tail of rarely used languages beyond this list: breadth of that kind is why other tools
   stay shallow. **1.0.0 is cut at the end of phase 3** (confirmed by the owner).

   Languages that ride on a runtime jk already hosts are taken only because they come nearly free:
   Groovy (moved into phase 1 beside Kotlin on 2026-11-28: the work is already under way) and
   Scala (phase 4, ahead of C#, if it proves cheap) on the JVM; after phase 8,
   other .NET languages on the C# pack's host if they are cheap to add. None of them may delay the
   language whose phase they share.
4. **Releases.** A first public release with Java/Kotlin and Go. TypeScript/JavaScript, and
   possibly SQL, follow fast: most Java and Go projects have a front-end member and a database.
5. **SQL is Go-native and serves every language.** No JVM is needed to understand a schema. The
   generic agent tools from Smaq (`~/src/oss/smaq`, the owner's, Apache-2.0) are reimplemented in
   Go inside JumpKick; Smaq continues as its own product (a typed data-access toolchain for Java
   and Kotlin) with that part pruned out. JumpKick does not become an ORM replacement. A hook by
   which Smaq and other database tools extend the advice given to agents is a distant backlog item.
6. **An outline tier for files, not languages.** The file types every repository has get outlines
   and anchors: YAML, Dockerfiles and compose, shell, Markdown, protobuf, Terraform, and where they
   justify it Kubernetes manifests and Helm, CI workflows (GitHub Actions, GitLab CI) and forge
   files (CODEOWNERS, issue and PR templates). A file with no extractor is counted as unread in
   every answer.

7. **Batteries for the first release** (JK-K0AB1, 2026-12-01; reversible): **Quarkus is in**
   (branch `quarkus`: build, tests, image; `jk native` of a Quarkus application refused, no dev
   mode). **Hibernate is in** (branch `batteries2`: its enhancer as a step that replaces the
   compiled classes, which the jar and every test JVM read). **JavaFX is in** (branch
   `batteries2`: the OpenJFX modules on the module path of the test JVMs and `jk run`; `jk image`
   and `jk native` of a JavaFX application refused; the lock pins the locking machine's platform
   jar, as under jk 0.60.0). **Grails is in** (branch `batteries3`, JK-1A609: the `grails-app/`
   roots as the member's layout, Boot's executable jar with the Grails line; no dev mode, no GSP
   precompilation, as under jk 0.60.0). **IntelliJ Platform plugins are in** (branch
   `batteries3`: the platform's modules provided to the compile, the tests in a headless IDE on
   the distribution's jars, the plugin zip; no sandbox IDE, verifier or Marketplace publishing;
   since branch `provided-kotlin`, JK-CAYY1, the provided jars reach kotlinc, groovyc and KSP as
   they reach javac, so a Kotlin or Groovy IntelliJ member compiles).
   **Android is out of 0.70.0** (the owner's decision of 2026-12-01, JK-SEGFA: "Refuse Android
   loudly for 0.70.0"; planned after the first release): a member with an `[android]` table,
   `jk import` of a Gradle build that Gradle would build as Android (a project it includes
   applies the Android Gradle Plugin; `apply false`, catalog entries and a project included only
   with an SDK do not count, JK-MSNER) and `jk android` stop before any work, naming the member
   or the Android projects, saying Android is not built by this release and to build it with
   Gradle and AGP meanwhile; jk-examples' two Android scenarios count
   as refused as documented (`refused = …` in their `scenario.toml`). The bridge forms the batteries
   needed (a product of the classes the packager reads, steps that feed the test JVMs, runtime
   entries and routed repositories handed to a step, closures a plugin resolves for the lock, a
   step that replaces the classes, a plugin's JVM modules, a plugin's source and resource roots,
   a plugin's provided jars by scope, a step's jars for the test JVMs, a packager's artifact
   extension) are in place for it.

8. **A folded JDK-range profile holds the imported tests to its range** (JK-Z0707, 2026-12-01;
   decided by the orchestrator, option (a) of the ticket, reversible). The JDK stays a soft
   preference everywhere else. When `jk import` folds in a Maven profile activated by a `<jdk>`
   range (commons-text's `java-11-21`), the imported build is the one Maven reads only on JDKs of
   that range, so the import opts the member's tests into a requirement: `[java.test] jdk = {
   version = "17", through = "21", required = true }`, with a report line naming the profile and
   how to lift it (delete the line, or a `.java-version` before importing). A JDK in the range is
   downloaded when none is installed (`toolchain-download` honoured; refused, the plan names the
   range and `jk toolchain install jdk '>=17 <22'`). The compile is left soft (`--release` makes it
   the same on any newer JDK); a profile open above only raises the tests' line; profiles inactive
   on the import's JDK, and folded ones that reach nothing the tests run on (no dependency, test
   runner setting or dependency-version property: commons-parent's Checkstyle `[17,20]`, gson's
   Error Prone `[,21)`), do not narrow it. Option (b), switching `[java.features.*]` on by the tests'
   JDK as Maven activates profiles, stays open for later. Gradle imports are unchanged: a toolchain
   `languageVersion` is written as the `jdk` table's soft suggestion, and nothing like a profile fold
   exists there.

9. **Templates live beside the pack that owns them and ship with it** (JK-ZH3SG, 2026-12-03;
   decided by worker w-templates, reversible by reverting its commit). Every template `jk new`
   offers has its source in this repository: the Java pack's own in
   `packs/java/jvm/server/engine/templates/jk-g8` (a resource root of the engine module, so the
   engine jar; kept out of `src/main/resources` so every tracked path fits a Windows checkout with
   default git settings, held by `internal/release` `TestTrackedPathsFitWindows`),
   a plugin's in `packs/java/jvm/plugins/<plugin>/src/main/resources/templates` (the plugin's
   jar), so a template is versioned, released and fixed with the pack, offline from the first
   run, and `jk new` lists what the installed packs offer (the core names no language). The ten
   templates that had lived only in the Java-only jk's catalogue (`JumpKickOSS/jk-templates`,
   cloned by `git` from GitHub's head on the first `jk new` of a template the pack lacked,
   unversioned against the release, and once cloned shadowing the shipped copies) came from
   `jk-java/templates/` (identical to the catalogue's head). That clone is retired: `[templates]
   official` now defaults to none (a catalogue a user configures, and `[templates.sources]`, still
   work). One checkout stays
   canonical, so no side repository. The templates' own manifests are in jkd's format (branch
   `rewriter`, JK-KX7BZ: no rewriter step); `TestJavaNewEveryTemplate` holds every
   template in the tree to jkd's format, tests that ran, a build, the guard and an unchanged tree.

10. **Lint runs under `jk guard`, not `jk build`** (JK-42FVY, the owner, 2026-12-03; branch
   `lint-guard`). A verb does what its name says: build makes the artifact, test runs the tests,
   guard judges the code. `[java.lint]` (Checkstyle, PMD, SpotBugs, detekt) runs under `jk guard`
   and `jk test -g`, cached as any step, its findings failing the guard; `jk build`, `jk test`, `jk
   install` and `jk publish` (which run no guard lane) do not lint. `[java.lint] run-on = "build"`
   puts the steps back in every verb that builds the jar, under the same keys. `jk import` says once
   where the imported lint runs; `jk build` does not nag. The orchestrator's reading, flagged to the
   owner: the rule holds for the table whatever wrote it; the choice is made in one place
   (`PH/LintVerb.java`) so it can be narrowed to imported tables. Same reasoning as JK-15ZDQ
   (`jk build -S` compiles no tests). The Apache Commons projects run these tools only from their
   `<defaultGoal>`, so the scoreboard's build rows, measured with lint in jk's build, change at the
   next run.

## Two products, one engine

Decided by the owner, 2026-11-28. The names are working names; he may rename later.

- **JumpKick** (written **JumpKick Workbench** where it must be told apart): the workbench for
  coding agents and the people who direct them. The daemon, the code graph, MCP and LSP, the
  verify loop, and a harness for every ecosystem. It does things each ecosystem's way: `go test`
  for Go, Cargo for Rust, the package manager's scripts for JavaScript. It should need no
  `jk.toml` in a repository that has `go.mod`, `Cargo.toml` or `package.json`.
- **JumpKick Java**: the build tool for the JVM (action cache, incremental compiles, test
  selection, toolchains, packaging, publish), intimately integrated with the workbench. For Java
  it plays the part Cargo plays for Rust: the native tool the workbench's harness drives, and the
  one that gives the workbench full depth.

Split: identity, documentation, first-run experience. Not split: the repository, the daemon, the
protocol, the cache, the release train. Three rules keep the benefits of the combined product:
one daemon (the Java build and the graph share a process, a cache and a memory budget); one
contract (the Java build reaches the core only through the pack contract, no private channel);
one release train (same version, tested together).

**One binary.** `jk` serves both. The neutral verbs (build, test, run, code, agents, mcp, and the
rest of the workbench's) are always there; the Java-only verbs (dependency editing, publish,
install, native image, JDK management and the like) appear only in a JumpKick Java project, as
the harness declares them.

**Maven and Gradle projects.** The first public release drives Java only through JumpKick Java.
Driving an unmodified Maven or Gradle build at shallow depth (the old "attach mode"), with
JumpKick Java as the upgrade to full depth, is the first thing after that release.

Vocabulary: **workbench** (the agent-facing product), **harness** (the piece that knows one
ecosystem and drives its native tool; today's "pack" in the code), **native tool** (Cargo, `go`,
npm, `dotnet`, and for the JVM, JumpKick Java).

## What "deep" means, the same for every 1.0 language

A language is done when all of these hold, each with a test through the real `jk` and `jkd` and a
number where one applies:

1. Build and test run through jk with caching and test selection (at the depth the plan gives the
   language: jk's own for Java/Kotlin, intercept for Go, to be decided for TypeScript and Python).
2. Exact graph facts come from the language's own compiler or type checker, in the same run the
   build already does where that is possible. Answers state their tier and completeness.
3. Rename is proven by re-checking; other refactorings as the language allows.
4. Anchors are extracted on the code side (environment, configuration, routes, SQL).
5. The agent bench has rows for it.

### Rich languages get rich support; no lowest common denominator

Decided by the owner, 2026-11-28. The ladder is the shape every language aims at, not a bar that
caps the others.

- **Meet each ecosystem where it is.** Use its tooling and its culture. Where a language and its
  common tools cannot surface the facts a feature needs (Python, JavaScript and other dynamic
  languages will hit this), jk gives the best support it can and says what it could not know. That
  is accepted.
- **Never nerf a rich language to match a poor one.** Java, Kotlin, Go and TypeScript keep every
  feature their compilers can support, whatever Python can or cannot do.
- **One toolset, bucketed.** Like operations keep the same or a similar spelling in every language
  (the verbs, the MCP tools, the answer shapes). A pack declares what it supports; a tool that a
  language cannot back is absent or answers at a stated lower tier, never silently weaker. Some
  limits will simply be accepted.
- **Play to each language's strengths.** Dynamic runtimes offer things compiled ones do not: a
  REPL or a live process to ask, cheap start-up and cheap single-test runs, scripting to fill
  holes, runtime introspection of what a name really is. Where those give an agent a better loop
  than static facts would, the pack uses them (for example: confirm a doubtful reference by
  running the one test that covers it; ask a live interpreter for a symbol's origin), and the
  answer says the fact came from a run.

Python has no compiler; its exact tier is a type checker's, and dynamic code grades lower. The
tiers already say so.

## Order of work

### A. Phase 1 and the first public release: Java/Kotlin and Go

Acceptance is the fork ticket's list, now a release list:
- **Scoreboard** (`e2e/BENCH.md`): no row lost to the Java-only jk beyond noise, or the loss
  accepted. Graph creation as fast or faster. Open today: the wide rename's wall, jkd's memory with
  a graph loaded, and `format --check`'s second run (0.05–0.1 s, JK-GMNBG).
- **Parity** (`docs/parity.md`): no absent row a Java user meets in the templates and examples.
- **Kotlin and Groovy exact graph facts** (the Java-only jk had them; jkd compiles both but
  answers syntactically), with references bound across Java, Kotlin and Groovy.
- **Honest coverage**: files without an extractor counted as unread.
- **Runs on macOS and Windows**: the checks and the self-host build, not only `go vet`.
- **Release engineering**: LICENSE and NOTICE; CI on three platforms with the scoreboard as perf
  gates; a release pipeline (static binaries, signing, provenance, install scripts, Homebrew and
  Scoop); `jk self update` against a real release; a user-level service install; a SECURITY.md.
- **Agent surface**: a model-callable route to off-list tools; agent hosts beyond the current
  seven (Codex first); the dashboard's CDN assets vendored; user documentation.
- **Proof**: the agent bench on jkd (tiers 0 and 1), with the standard-LSP arm and the Gortex arm
  where ready.
- **Repository cutover** (decision 2), before the release.

### B. Phase 2, the fast follow: TypeScript/JavaScript and SQL, with the outline tier

- **TypeScript/JavaScript pack.** The Node pack host is the second runtime host; it proves the
  runtime-hosts design carries over (`docs/design/runtime-hosts.md`). Decided with measurements
  (proposal, `docs/design/typescript.md`): the project's own compiler's API in bulk in the Node host
  (TypeScript 7's native API, 7.0's as `unstable`; 6.x's JS API); a language server only as the
  oracle tier for languages jk hosts no compiler for.
- **SQL, Go-native.**
  - Syntactic tier: find DDL, migration and query files through the graph and read tables,
    columns, keys and indexes from syntax, per dialect.
  - Exact tier: either interpret the DDL and migrations in order (static), or connect to a local
    database or container and read the true schema. PostgreSQL first, then the engines Smaq covers.
  - Agent tools: the schema in a few hundred tokens, where a table or column is used, what a
    migration breaks; tables and columns as anchors linked to the code that names them in any
    language, reported stale after a build.
  - **PostgreSQL's own parser (libpg_query) is the gold standard**, and PostgreSQL matters enough
    that the owner will take a cgo cost for it if there is no good alternative (2026-11-28). The
    order: try a pure-Go route first (libpg_query compiled to WebAssembly and run in-process, or a
    pure-Go parser), and race it against native libpg_query on Smaq's corpus for fidelity, speed,
    memory and binary size. If the pure-Go route loses too badly, weigh the native one and
    **isolate its pain**: keep `jk` and `jkd` themselves pure Go and cross-compilable, and put the
    native parser behind a boundary, for example a small per-platform helper binary that jkd runs
    as a managed tool process, or a per-platform shared library loaded at run time; built in CI on
    each platform, optional at install, with the syntactic tier as the fallback when it is absent.
  - Other dialects: pure-Go parsers or what Smaq learned; no Python runtime (which rules out
    sqlglot itself, though not its ideas). Smaq's design and tests are the reference; its code is
    Java and is not ported line by line.
- **Outline tier** for the file types in decision 6, with a parse byte budget. Built (branch
  `tk-outline`, JK-Q28EA): hand-written scanners for every type but SQL, which `packs/sql`
  reads (`docs/spikes/outline.md` measured them against tree-sitter's grammars); images, ports,
  services, CI jobs and Helm values as anchors; a file no extractor reads, or one over a bound, is
  counted in every answer by why. Answers that rest on such a file say tier `outline`.
- **Ranked text search** over names, paths, signatures and doc comments.
- **Interoperation**: SCIP import and export; the daemon speaks LSP outward.

### C. Phase 3: Python, then 1.0

- **Python** pack to the ladder, under the rule above for dynamic languages.
- 1.0 is cut when phases 1 to 3 pass the ladder.

### D. Phases 4 to 8, after 1.0

Scala if cheap (it already compiles and tests through the Java pack; the ladder's remaining rungs are exact facts and proven refactoring), then C# (phase 4), Rust (5), Swift (6), PHP and Ruby (7), C/C++ (8), then other .NET languages if cheap. Each can get exact facts first
through a SCIP index or the language-server oracle, and a pack when its phase comes. Also after
1.0: cross-workspace linking, a graph UI, the database-tool extension hook.

## Rules that stay

- Judge by the scoreboard, old against new while the old exists, then against our own last release.
- Stay narrow where others are shallow: compiler truth, proof by rebuild, the build loop.
- Every child process in tests gets a private home; nothing under the real home is written.
- Nothing is pushed, renamed or released without the owner's go-ahead.

## State against the first-release list (after wave D, integrated, 2026-11-29)

Section A, item by item. Evidence: `e2e/BENCH.md` "After wave D, integrated", `docs/plan.md` Status,
`docs/parity.md`.

- Unmodified Maven builds (branch `native-builds`, 2026-12-09, JK-MFTXC): a `pom.xml` with no
  `jk.toml` builds and tests through `jk build`/`jk test` with its own Maven, one keyed action per
  reactor; the no-op is under 0.05 s against plain mvn's 1.35–7.1 s, cold and edit builds 0.0–0.4 s
  slower.
- Unmodified Gradle builds (branch `tk-gradle`, 2026-12-09, JK-WDCSX): a Gradle build with no
  `jk.toml` builds and tests through `jk build`/`jk test` with its wrapper or installed Gradle, one
  keyed action per invocation, build scans and Android refused, the wrapper deciding between Maven
  and Gradle files; the no-op is 0.01 s against plain Gradle's 0.40 s, cold and code edits even, a
  comment edit 0.6 s slower (JK-QRDJS) (`docs/design/native-builds.md`).
- Graph facts (branch `lazy-facts`, 2026-12-09, JK-DCG89, JK-8W9X2): a compile's graph report is a
  cache record of its own, once on disk (jk's tree 292 → 97 MiB; nothing under `target/`); the
  compile's record and a remote hit carry none; a graph is kept only for a graph-active workspace
  and deleted 14 days after its last use. No step slower (`e2e/BENCH.md`).
- **Scoreboard: partly.** On a quiet machine, two runs each, jkd wins the cold build, no-op, body
  edit, test suite, guard, install, idle restarts, every graph row but one, Kotlin, and the first
  `format --check` with the same findings (branch `format-check`: the bench had left jkd's tools
  unverified in the Maven repository). A test-suite row timed from 2026-11-30 (6aa30745) until branch `junit-launcher` timed a suite whose test JVMs died on 14 members (JK-AZ9ZS); it runs whole again (17,837 cases, one run 139.4 s at load 5, with the rewritten copy's 58 known failures) and is not re-measured against the Java-only jk; the bench now fails a run whose test JVMs die. It loses `format --check` again (0.05–0.1 s), the ABI edit in one run of two (0.7 s), idle CPU
  (4 s), the wide rename on a just-built tree against its 35 s target (2026-12-08: 38.3–40.0 s proven since
  branch `scoreboard3` builds only what the scope consumes, against the released Java-only jk 0.60.0's
  37.1–42.8 s that leaves the tree uncompilable, so level with it; the build-first is 23 s, 19 of them
  javac on `server/engine`'s tests, then a 3 s graph refresh and an 11 s check build, JK-7AGYB,
  JK-0JB87; it wins at 15.6 s once the graph's facts are fresh), the test suite's peak (6.2–6.4
  GiB against the 6.0 target), test sources exact (33.6–34.7 s after the first question on jk's
  tree with the first answer at 6.7–6.8 s since branch `tests-exact` builds a base's segments on disk
  four at a time, was 37.5–37.8 and 8.2–8.4 s in alternated pairs, against the Java-only jk's 36.4 s
  first answer after its 94 s cold build; the tree's peak held to its own budget since 2026-12-10,
  1,971–2,632 MiB against 2,303–2,592 for a cold build compiling the same tests, JK-SFS3G;
  earlier 44.9–46.5 s, was 47–48; branch `test-exact` asks for the background
  test compile during the first index and submits it once that answer is out, which stays at
  `main`'s 8.6–8.7 s: compiled beside the index it was exact at 39.5–41.6 s but cost the first answer
  2.2 s, the pack host's JIT taking the cores, JK-PG2VW; branch `jit-cpu` loads the javac plugins
  once per pooled processor loader instead of once per compile and runs the host on 4 compiler
  threads: exact 38.6–38.7 s with the first answer level at 8.6–8.9 s, the self-host cold build
  35.6–36.6 → 31.1–31.6 s at 38 % less CPU, the ABI edit 10.5 → 8.2–8.5 s (on 6 CPUs its peak is
  +113 MiB at the median while the build-end trim keeps one loader per processor path, gone at the
  25 s settle; tiered and AOT settings measured, none kept, JK-DC12K); beside the index still
  1.5–2.4 s slower on the first answer, so it stays after it (1.2–1.3 s slower for exact at 28 s on
  branch `tests-exact`, the owner's call: JK-0XHQG); the question's members compiled first, which replaced "within 10 s" on 2026-12-08, on a first question too since branch `restate`, JK-HZ4AQ), jkd idle with a graph loaded (the owner's bar of 2026-12-08, which replaced "under 200 MiB at every instant": idle under 150 MiB, a burst above 200 MiB under 15 s and under 350 MiB; held in `e2e/perf-budgets.toml` since branch `restate`: idle 122–145 MiB and flat since the lease sampler stopped making garbage (was 176–218, climbing), bursts 10–12 s over 200 MiB, the tests-exact peak 313–391 MiB with six runs of thirteen over 350; earlier against the 200 MiB bar: its own peak 192–210 MiB at the first
  question at 5 Hz on branch `warm-index` over `0f3a517b` (232 against 244 on the tip, whose segments built four at a time hold anon at 205–218), which made the code-file index read file summaries written with the snapshot
  instead of scanning the mapped base after every new graph (250–256 at 1 ms for 20 ms: the answer's own read, JK-8M03Y),
  196–240 since branch `seg-merge`, and 271–305 while the tests turn exact against 200; anon at the index's
  end 226–243 → 164–171 on branch `linker-live`; 380–410 in the tests-exact phase before mapped pages were held
  to a budget, branch `graph-mem`; 593–601 before the parse helper was accepted on JVM trees; a new base
  scanned once since branch `warm-once`, its rebuild in the idle window 217–261 → 194–208; its segments
  merged within the mapped-pages budget since branch `seg-merge`, 103–128 → 50–62 MiB of file pages, the
  rebuild window 228–245 → 182–203; left: JK-QDA3Y, JK-4ZCXW, JK-B5FPE, JK-8M03Y), and the Scala and Groovy cold
  builds with Scala's resident memory. Graph creation is faster at every step but test sources
  measured from the build's end (the Java-only jk compiles them inside its 86 s build).
  **The first build after `jk import`** (branch `build-step`, `e2e/BENCH.md`): the fresh-home
  `build -S` losses to the Java-only jk (assertj, spring-petclinic, spock-example) are the
  dependency graph's resolve, which the old import does and the Go import leaves to the first
  build; import and build together the Go jk wins all three by 2–4×, and from warm stores its
  build wins assertj (11.7–12.4 against 12.4–13.1 s) and spring-petclinic (3.0–3.4 against
  5.6–6.0 s) at well under the old's peak, and since branch `resolve-costs` spock-example too
  (0.32–0.34 against 0.58–0.60 s: the warm resolve asks the network nothing). The
  first build keeps the import's pack host, a jar the resolve fetched is not downloaded again, and
  a repository's not-found outlives the pack host process. Fresh home, `build -S` alone:
  spock-example is level (2.1–3.0 against 2.1–4.7 s), assertj still loses (19.9–23.5 against
  14.6–15.1 s on the quiet box). Since branch `tool-resolve` its Kotlin compiler's closure starts
  with the resolve, not at its member's turn, and a closure's jars come down at once: on the
  workstation its resolve went 12.6–14.5 → 11.3–11.9 s and its build 20.4–22.2 → 18.8–20.3 s (six
  alternated pairs, locks identical). Since branch `member-solves` (JK-NTYMY) up to four members'
  graphs are solved at once, answers taken in member order: resolve median 11.98 → 11.27 s, build
  19.86 → 19.14 s (five alternated pairs, locks identical; small, inside main's own spread). What is
  left is bytes: a cold assertj build fetches 172 MB (the Kotlin compiler 60 MB), about 10.8 s on
  the workstation's link; the Java-only jk fetched them in its import. Branch `early-compile`
  (JK-R6WBR) measured what the first compile waits for: assertj-core's own answer is the resolve's
  last, so starting a member when its answer is in wins about 0.15 s; compiling on its main graph
  (decided at 0.33 s) would win an estimated 6.5–7 s. Branch `early-build` built it: a member's main
  compiles run while the resolve downloads and the schedule takes them over (assertj 23.63–28.12 →
  16.31–17.89 s on four alternated pairs over Google's Central mirror, hoplite 9.4–9.6 → 0.1–3.5 s
  after the resolve, locks identical; members with declared processors, gson's Error Prone, never
  run early); its second round, three pairs against origin/main on 24 CPUs, 21.99–24.27 → 14.52–17.52
  s, and a gain of 6.3–14.0 s on 1 to 8 CPUs, so no CPU hold-back.
  **The JVM tree** (branch `jvmtree`, `e2e/BENCH.md` "The JVM tree"): the pack's planner, compiler and
  test driver are one JVM, `jk-java`, and a cold suite forks at most two test JVMs; measured against
  the Java-only jk 0.60.0 in fresh homes it is at or under the old's JVM memory on every peak and
  resting figure on jk's tree and commons-lang (commons-lang's test 2,248 against 2,734–2,762 MiB; a
  minute after jk's tree's build 843 against 774–876), gated by the `jvmtree.*` perf budgets. A
  member's tests now run on a JDK of their own line with en-US and UTC pinned, as the old's (branch
  `testparity`; branch `testjdk`: the pack asks jkd for the tests' JDK as a second request of role
  `test`, the line of the tests' level, at least 17, or of the `jdk` table's version, and jkd
  downloads it when none is installed, as the old's `SetupSteps.ensureJdk` did; offline, the
  member's JDK serves and the plan warns; the plan says which JDK ran whose tests; branch `hostjdk`
  (JK-36XDN): with no JDK 25 on the machine jkd downloads the pack host's own (Temurin 25, pinned
  per platform in the pack, verified by digest, no JVM involved; 130–134 MiB, 6–17 s on Linux,
  macOS and Windows) and `jk toolchain install jdk N` works with no JDK present; no JDK download
  through jkd had worked before, the archive's top directory was never stripped; branch `walls`:
  only a job whose plan runs the tests waits for that download, a build that skips them starts it
  in the background, and the resolved packages the store lacks (the test dependencies) are fetched
  in the background too, so jk's self-host cold build no longer pays the JDK 17 it never uses,
  `e2e/BENCH.md` "Branch `walls`"; branch `walls2`: the request is soft, the nearest installed JDK
  at or above the tests' level, as the old's `JdkResolution` level tier, and only a `jdk` table's
  version is fetched when absent, so a first `jk test` from a fresh home waits for no download;
  branch `jdkpick` (JK-TP786): a `jdk` table's version is a suggestion that raises the tests' soft
  level (guava-tests' imported `version = "24"` runs them on the nearest installed JDK at or above
  24, downloaded only when none is), `required = true` alone asks for that line exactly, and the
  tests never fall back to a JDK older than their line: unmet, the plan says what they need as an
  error;
  a suite's test JVMs are the cores over the plan's suites, as the old's `autoShare`, never below
  a quarter: commons-collections' first test on 7 CPUs 82 → 46 s, the old's 62.5 s):
  commons-lang runs the old's 85,502 cases (was 95,954 on JDK 25), its test on a cold daemon 90.5–90.8
  against 91.0–91.3 s, JVMs' peak 2,413–2,671 against 2,851–2,877 MiB. Still losing: commons-lang's
  warm test wall by 0.3–0.5 s (89.0–89.6 against 88.4–89.0 s, four runs and three), and 180 MiB of
  live heap `jk-java` keeps after a build.
- **Idle pack hosts are bounded across workspaces** (branch `idle-hosts`, JK-4FR0Y): at most two
  idle hosts of a pack per daemon, the least recently used shut down past that; status lists every
  host with its workspace and says why leases exceed the budget. Since branch `planning-host`
  (JK-FWEA7) one host per pack, directory, toolchain home and launch serves every workspace: at
  jk-examples' root one host start where there were 140, the second build 0.2 s where it was 1.6 s;
  the one host stays warm at rest (about 450 MiB against 200 MiB of two planning hosts).
- **Warm plugin loaders give way when memory is wanted** (branch `loader-pressure`, JK-97DAQ): the
  Java host's idle processor loaders (Error Prone's classes and compiled code) close at once when
  jkd's `worker/trim` says `memoryWanted` (an execution's processes short of the budget, a waiting
  lease for a busy host's room, memory pressure), else 25 s after the build. Roomy budgets unchanged;
  at 4 GiB guava's `test-again` 440–447 against 478–558 MiB, its `body-edit-test` +0.3 s. Still open
  on a roomy budget: the host 10–15 % above its rest before 0.71.0 for those 25 s (0.71.1's known gap).
- **Memory leases that learn: done for the Java pack** (branch `leaseslearn`, JK-A0T07,
  `docs/design/leases.md`). jkd reserves what a worker or an action's processes last held (the
  journal's `memory.json`, per workspace), below the ceiling the runtime is capped at; a worker or
  exec that dies of memory (the pack says how) runs again on twice the ceiling, three times at
  most, each a warning, green, and the larger ceiling is remembered. Measured (single runs): jk's
  test suite reserves 9.9–10.2 GiB at its peak where it reserved 11.4–16.7, commons-lang's 5.2
  where 10.4, walls level. The Node host (JK-7NRBK) needs only the hooks (section 5 of the note).
  Branch `ladder` (section 8): a ceiling is no longer a first run's reservation (a host or worker
  reserves one slot's declared size, a test action its JVMs' prior), a split suite's rung is
  remembered, the test runner says its own peak; `TestSelfHostJavaTree` measures the edits warm
  again (0.45 s, 9.9 s) and a body edit after the idle-out apart (1.5 s, the old jk 2.7–2.9 s).
  Branch `walls` (section 9): a host that serves pools reserves what its current phase held
  (compiling, driving tests, both), so `jk-java` no longer holds its compile peak through the
  tests: jk's taught suite reserves 6.9 GiB at most where main reserved 9.3 (1.57 times the
  resident peak, 1.98 on main; the ticket's 1.3 not reached). Branch `leasewait` (section 10,
  JK-TSJ01): the 600 s wait on assertj's rerun (S26) no longer happens on main (walls2's child
  clamp); what was left of waits that could only end at a give-up is gone (a `worker/lease` beside
  the execution's own lease, a child's ceiling beside the host's, a parent past the whole budget,
  the host asked to exit for its own child), a clamped children's lease runs narrower (fewer test
  JVMs at once, said), and a peak measured at a run's scale replaces the prediction from smaller
  runs. assertj's rerun failures (JK-MRAHG) are two classes racing on one file under the working
  directory, not memory: answered on branch `together` (section 12).
  Branch `testmem` (section 11, JK-EGXNS, JK-6P4WT): the test-step peaks over Maven were processes,
  not reservations: a failed build's lint JVMs left running (killed now on cancel), test and tool
  JVMs growing to their ceilings and keeping a spike (footprint collector settings now), the host
  keeping every case's parent id (forgotten as each container ends), the Gradle import's Kotlin
  daemon outliving it into the build (mockito's build 1,399 → 450 MiB); guava 762 → 594 s and 4,950 →
  3,393 MiB on the quiet box (Maven 474 s, 4,591 MiB), still 120 s over Maven's wall. A remembered heap for test JVMs:
  branch `heapnotes` below.
  Branch `stepcost` (section 13, JK-WH33T, JK-ZEN4B): a plugin step was two JVMs (jk's lint and
  Quarkus plugins forked a waiting `PluginMain` per tool); they run in the pack host now, the lint
  tools on the serial collector, Quarkus's forks on the serial collector and C1, a plugin step's
  processes leased by what they held, and Quarkus's lock closures read the store's mirrors instead
  of fetching 450 known files again. Branch `exactness` (JK-P02ZZ): an in-host plugin cannot end the
  host (exit and halt rewritten to throw, a guard over their sources), every thread a plugin starts
  is the step's, a real Checkstyle is cancelled through jkd end to end, the pre-tool settle is atomic
  with a compile's start. On the quiet box: build peaks commons-io 1,452 → 1,008,
  commons-lang 1,627 → 1,369, commons-text 1,143 → 764, commons-collections 1,031 → 673, Quarkus
  691 → 525 MiB; Quarkus's build 28.9-35.8 → 15.4-20.4 s (Maven 17.6-22.6, old jk 27.1 + 8.3 import).
  Still over Maven's `package`: commons-io's and commons-text's peaks (lint, which `package` does
  not run) and Quarkus's peak (the host beside the augmentation, 525 against 472).
  Branch `together` (section 12, JK-MRAHG, JK-PAVYR): a split suite's failing classes (at most
  five) run again once in one JVM with no other running; those that pass are reported passed,
  always said (`java:test-run-apart`, the success line's count, `passedOnRerun`) and kept apart in
  later splits until their classes change; `[java.test] rerun-apart = false` turns it off and
  `[test] workers` now pins a suite's JVMs. assertj green on every run measured (the race hit
  every first run: 3 of 3), at about 4 s of serial wall on later runs.
  Branch `mirrors` (JK-X8A1F): Maven Central rate-limits shared addresses (HTTP 429) and had made
  lock walls swing 6-154 s. Central files and their checksums come from Google's mirror first,
  Central only for what it lacks and for version lists; jkd keeps one ledger of registry hosts (a
  429's cooldown shared by every workspace and by package downloads, which no longer retry a
  quota refusal for minutes), each run's outcome says what it sent and waited per host, and the
  scoreboard's Maven and Gradle arms ask the mirror.
  Branch `testwall` (section 14, JK-0ZGFY, JK-9S1PZ, JK-6X2VP): a test action's passed classes
  reach jkd as they end (a live report jkd follows), a cold split counts the Java sources of every test root, a split's
  JUnit 3/4 classes are listed without a discovery, a split suite's further JVMs wait for the other
  suites', classes kept together run beside the others. guava 582.9 → 405.0 s against Maven's 472.7 s, peak 3,570 → 4,490 MiB against Maven's 4,616
  (the second quiet box); assertj unchanged
  (54.8 s, Maven 58.8): its long chain under 7-core contention is a ticket.
  Branch `sched-chain` (section 18, JK-V11NE): the scheduler admits ready steps longest remaining
  chain first by their remembered walls (the pack's `cost.weight` before any run; the Java pack now
  declares one from its sources), and a step whose chain is far longer than the rest keeps half the
  slots from them while their work still fits beside it. assertj's test step 52.0 → 46.9 s warm and
  55.5 → 46.6 s cold (three alternated pairs each, the second quiet box; Maven 58.8, the Java-only
  jk 49.9†), peaks level; the bound an ideal schedule allows is about 39.7 s. Rebased on 5e21c5f9
  (2026-12-04, seven alternated self-host pairs): the cold tree peak is level, 2,089 → 2,030 MiB
  median (2,008–2,168 against 1,946–2,265), not the ~200 MiB rise two runs against three suggested;
  the headroom lowers the most compiles in the host at once from 17 to 12–13. Loss: the self-host
  cold wall 36.3 → 36.8 s median (+0.4 to +1.7 s in six of seven pairs). assertj on the
  workstation's 7 CPUs (five pairs): 34.2 → 32.5 s.
  Branch `hostmem` (section 15, JK-R89G5, JK-DD7FJ): `jk-java`'s launch can be given diagnostic
  flags (`JK_PACK_HOST_JVM_ARGS`); its floor loses `-Xms64m` and a 32 MiB mark stack (rest after a
  small build 199–203 → 158–162 MiB), a build's compiles no longer stay live through soft
  references (10 s after jk's cold build 892–927 → 495 MiB, the settled no-op's host 770–1,070 →
  430–640). `GCTimeRatio=4` (cold peak −490 MiB) cost 0.5–1.7 s of cold wall against main and is
  out; with G1's own ratio the cold peak is 89 MiB lower than main's at main's wall, the edits level.
  Branch `heapnotes` (section 16, JK-RM596): a test JVM's heap is learned as the old jk's was
  (1.3 times the most its heap held, remembered by jkd per test action, JDK line and flags, grown
  with the suite, a climb's rung kept, a suite's own `-Xmx` untouched), and a JVM-per-class suite
  runs as many at once as its work pays for, not half the cores. Second runs: jackson-core 2.0–2.4 →
  1.9–2.0 GiB, commons-collections 1.9–2.1 → 1.8, assertj 2.35–2.48 → 2.3; commons-io 0.68–1.17 →
  0.57–0.62 GiB (Maven 0.58) for 16 s of its quiet first-run wall (189 s, Maven 317). Still over
  Maven: gson, assertj, commons-collections' second run, commons-lang (the reused split's JVM count,
  a light JVM's own 130 MiB, the host).
  Branch `oom-shape` (section 19, JK-PW64Q): a test JVM that ran out of heap without leaving the
  heap mark (CI: starved, HotSpot never ran `OnOutOfMemoryError`) climbs on its own death words;
  Metaspace, direct memory, threads and the array limit are named and never climbed.
- **Capacity under outside memory load: measured, the AIMD budget cut dropped** (branch `aimd`,
  JK-6SH00, JK-WP3BG, JK-1TG12, `docs/design/leases.md` section 20). A contention rig
  (`TestContention`: real jobs beside a holder process, all inside one memory-limited scope)
  records main's baseline: with 9 GiB held beside two jobs in a 10–12 GiB scope, walls rise 15–31%
  and the pack host, sized to free memory at launch (1.0 GiB, quiet 4.0), dies of heap and is
  rerun. A lease budget cut on PSI warn/critical never fired (PSI under 10% throughout, 0 at OOM
  kills without swap); cut at 1%/5% it gave −7% medians, under the 15% bar, with twice the memory
  holds. Left: the pressure file jkd reads in cgroup mode (ticket).
- **A host launched under its remembered need: measured, partly won** (branch `host-squeeze`,
  JK-91EC0, `docs/design/leases.md` section 21). The host was sized to free memory at launch, and
  what it needed was remembered only by the workspace that launched it, though one host serves
  every workspace's compiles. Now free memory never sizes a host or worker under its remembered
  need, and a shared one is remembered by every workspace it served. Rig, both jobs at 9 GiB held,
  five pairs: memory retries in one run of five instead of three, median 60.5 → 50.0 s (within
  noise). Left: one host serving two builds at once still outgrew a one-job figure once; a scope
  OOM kill read as a memory death doubles the ceiling (JK-NMPPS); a lease waited 10 minutes on a
  host asked to exit while busy (JK-XCSYW).
- **jkd's memory per test case: done** (branch `casemem`, JK-DJ9N1, `e2e/BENCH.md` "Branch
  `casemem`"). jkd held each case of a run three times (about 2.6 KB resident a case; guava's 1.7
  million took it to 10 GiB). A passed case is now a 16-byte entry and a spilled line; the job lets
  it go once sent; a client slower than the run slows it rather than jkd holding what it has not
  sent; jk's renderers get no frame for a passing case. 300,000 cases: 784 → 76 MiB; a million:
  89 MiB; 300,000 JUnit cases through the Java pack: 718–741 → 53–54 MiB; the walls level or
  under main's (the quiet box, alternating, three rounds).
- **Test results replay from their first run: done** (branch `testkeys`, JK-AW9NE, `e2e/BENCH.md`
  "Branch `testkeys`"). A suite's result was keyed on what earlier runs had recorded it to read, so
  the run that first found a read was never stored: `jk test` after `jk build` ran the suite again
  (petclinic three times before a replay). Now a two-level key: the worker reports what a run read,
  jkd stores under the key those reads give and keeps the read set under the planned key. The first
  `jk test` after a build replays, as the Java-only jk's did (fixture 0.03 s, old 0.16 s;
  petclinic 0.46 s, old 0.18 s); a variable the tests never read never reruns them. Read sets stay
  on the host (the remote tier gets none): a follow-up. Since branch `fastpaths` (JK-3BPTM) a
  replay beats the old's: petclinic 0.015 s (old 0.17–0.20 s), commons-collections' 17,949 cases
  0.035 s (old 0.25–0.31 s), `-O jsonl` 0.15 s (old 0.24 s); the self-host no-op 0.08–0.14 s.
  Branch `test-replay` (JK-A61NN, JK-8BWDB): the guard lane is cached by jkd over what its lanes
  read (the tree's files by content outside build output and `node_modules`, the listings), so a repeat `jk test -g` runs
  no worker: hotel-reservations 0.08–0.09 s against main's 0.27–0.31 s and the old's 0.27 s, a
  repeat `jk guard` 0.13 s against 0.28–0.30 s (old 0.27 s); and a suite that starts a program
  (IntelliJ's IDE tests) is keyed on the program's file and every variable instead of never cached,
  unless jk cannot identify the program (then one note a run). The real IntelliJ suite was not run.
- **The Java pack's own suite: green, not gated** (branch `packsuite`, JK-KEBS9). All 44 modules
  of `packs/java/jvm` under the pinned jk: 136 failures on main (files of jk-java's root, a
  private home's temp paths), none now; `scripts/ci/java-pack-tests.sh` runs it (`docs/plan.md`
  Status). The daily CI job and the merge gate run it (`scripts/ci/gate.sh packtests`, branch `ciguard`); every push runs the pinned jk's guard over the tree.
- **Templates: 26 of 26 pass, guarded** (branch `templates-home`, JK-ZH3SG, decision 9; the last two
  on branch `template-bugs`, JK-SKECW and JK-HFEDQ). All 26
  templates `jk new` offers now have their source here (the ten the Java-only jk's catalogue held
  came in) and `TestJavaNewEveryTemplate` runs in the e2e suite for every one the tree holds, no
  list: jkd's manifest format, tests that ran (none is a failure), two builds, `jk guard`, an
  unchanged tree. Offline from this machine's stores 19 pass and 7 skip as needing the network;
  with the network (CI's daily network job) all 7 pass; no expected failure is left. `java/plugin`
  failed on the published plugin SDK: jk-plugin-sdk 0.70.0's and 0.70.1's POM name jk-host at
  compile scope and again at test scope (the tree's `fixtures = true` edge), Maven and jk read the
  last, and a plugin project lost jk-host (JK-SKECW). The SDK staging now drops test-scoped edges
  and refuses a POM naming a coordinate twice or no compile edge onto jk-host, the tree's POM writer
  no longer repeats an edge, the template pins jk-host beside the SDK while the published SDKs are
  0.70.x, and the third-party plugin of the e2e test and the release rehearsal names only the SDK
  and runs a test on it. `kotlin/quarkus/hello` failed because the pack's lock never followed
  Quarkus's conditional dependencies (`quarkus-rest-kotlin` beside `quarkus-kotlin`): the Java
  jk's lock passed the plugins' rule to the solve, the pack host's did not (JK-HFEDQ); a lock an
  earlier pack wrote gains the rows on the next build. `groovy/grails/hello` had no test and now
  has one.
  The same audit of the rest of what the Java jk's lock gave its solver (JK-XX1KM) found five more
  inputs the pack's lock never passed, each confirmed against jk 0.60.0 and now passed: the
  `[java.resolve]` policies, the compiler versions (the lock's `kotlin`/`scala` and the Kotlin
  family a platform manages), a workspace root's repositories and `[java.resolve]`, and `jk
  update`'s floor; a 0.70.x lock gains or moves those rows at the next `jk lock` (a build over an
  unchanged manifest reads the lock as it is).
- **Group roots run their verbs: done, members at once** (branch `ws-root`, JK-6YBFA; branch
  `gap-sched`, JK-S1VF5). `jk build`, `test`, `guard` and the other build verbs at a `[workspaces]`
  root run one job per member, all at once on jkd's one scheduler, printed in the listed order, and
  total them; members are independent (no order between them is read). jk-examples' root builds its 46
  default workspaces in 52–85 s (174–210 s one at a time) at a 4.6–7.5 GiB peak, 0.1–0.3 s up to
  date (1.7 s on the build right after a fresh home's first, branch `shared-host`: its `AGENTS.md`
  refreshes and project/info no longer start pack hosts, JK-XHNTM). MCP's job tools refuse there, naming
  the members (JK-MS1F7). Under a 4 GiB budget (an 8 GiB machine's default) the root build stood
  still for good until branch `small-budget` (JK-VEZWM, `docs/design/leases.md` section 23); now
  153–189 s, 46 of 46.
- **Parity: partly.** 30 absent and 151 partial of 279 rows, now checked against what a Java user
  meets (`docs/parity-audit.md`, branch `audit`): all 13 templates pass new, test, build and run
  offline and from empty stores; of the 49 jk-examples scenarios, rewritten by the pack's manifest
  rewrite (139 files, none refused), 16 passed every check, 6 failed only `jk guard`
  (the guard packs), 27 are blocked. `jk guard` failed on 11 of the 13 templates and 10
  scenarios (the starter guard packs' lock rules read `jk-lock.toml` as the Java jk's): **fixed on
  branch `guardlock`**: the pack ships the starter packs, jkd's lock pins them
  (`[[pack.java.guards]]`) and the guard reads jkd's lock; 13 of 13 templates and the 10 scenarios
  pass `jk guard`, so 22 of 49 scenarios pass every check (`docs/parity-audit.md` section 6).
  `jk lock` could not replace the Java jk's lock: fixed. Node (8): built since branch
  `nodefront` (the node pack in jkd, the Java pack carrying a front end's static files under
  `static/`; npm only; run on Windows x64 and macOS arm64 by hand, Node downloaded and checked there:
  `TestNodeDownloaded`, JK-NJSY0). The Spring workspaces' no-op is at or under the old's since branch
  `testparity` (0.02–0.10 against 0.11–0.13 s: a suite that lists the environment is cached, keyed
  on the names and the values read); their front-end edit still loses (2.0–3.7 against 0.5–2.5 s:
  the app's compile and Spring tests run again), `e2e/BENCH.md`.
  Then Android, Lint, build variants, Grails/Hibernate, `jk test -g`, mvn/gradle passthrough (2 each),
  then nine rows at one each. Branch `blockedrows` (worker S8) turned `jk test -g`, `jk gradle`
  and `jk mvn` (a pack's programs, run by name), protobuf's Kotlin DSL, `kind = "tests"` in a
  rewritten workspace (netty plans again) and ArchUnit's test-class check (hotel-reservations);
  traced `jk deny` in supply-chain to the scenario (the Java-only jk fails it the same way); and
  made the rest loud: a member the pack builds nothing of (variants, Quarkus, Android, JavaFX,
  Grails, Hibernate, IntelliJ) fails the job, Lint's refusal no longer advises a plugin jkd cannot
  add (a `[java.lint]` table `jk import` leaves out, and says so), `.jk/scripts` build logic is
  warned about. Branch `exrows` (worker S19) brought jk's lint plugin into `packs/java/jvm` and
  the bridge (checks after the compile, findings as a replayed report), build variants
  (`--variant`, one lock for every value) and a module's `.jk/scripts` stems: lint/checkstyle,
  lint/all-tools, packaging/variants and build-logic/line-count pass every check, each measured
  one faster and smaller than the Java-only jk's build on the same scenario (`docs/plan.md`
  Status). Not done, each needing
  the plugin's Java brought into `packs/java/jvm` or a bridge step form: the batteries, a root's
  build-logic stems, third-party plugins and `jk trust plugin`, `jk dev` services
  (`docs/parity-audit.md` section 7). **The whole audit again on `main@6467e2d`** (branch `audit2`,
  worker S22, section 8): 13 of 13 templates, **36 of 49 scenarios pass every check**; after the
  branch **38 of 49** (java-cli's `--aot-cache`, profiles-vs-variants' `jk tree
  --no-default-features`), and netty's own check (its build without tests: 40 members, 15.9 s)
  passes since its `tar.gz` lock rows are fetched as such. Left: the seven battery scenarios
  (Grails, Quarkus, Hibernate, Android ×2, JavaFX, IntelliJ), hotel-reservations (the guard planned
  per plan round, the Node pack's missing guard lane under `-g`, its `src/e2e` suite, `jk dev`),
  and supply-chain and jk-plugin (pins in jk-examples). **Branch `rows3`** (worker S23, section
  10): **40 of 49** with a local jk-examples patch (guard pins 0.60.0, the plugin SDK, supply-chain's
  allow list; not pushed): hotel-reservations' guard sees the whole workspace (a pack's members
  planned in one call), `jk test -g` runs a Node member's tests, and its `jk run` fails as the
  Java-only jk's does (no `jk dev` sidecars); supply-chain passes. Also root `after-build`/`guard`
  stems (a script added, removed or edited replans a no-op since branch `script-replan`, JK-BXJW1), `jk import` on the client's `JAVA_HOME`, Gradle test argument providers (mockito-errorprone
  14/0), and cached `--aot-cache`/jlink startup caches (`keepTimes`). **Branch `quarkus`**:
  02-services/quarkus-rest passes build, test, `jk test -g`, guard and image (its `jk run` needs a
  database, as under the Java-only jk). **Branch `batteries2`**: 02-services/spring-boot-jpa-enhanced
  passes lock, build, test, run and guard, 04-clients/javafx-desktop lock, build, test and guard
  (its `jk run` stops at "Unable to open DISPLAY" here, as the Java-only jk's). **Branch
  `batteries3`**: 02-services/grails-app passes lock, build, test, run (`/` renders) and guard,
  05-recipes/plugins/intellij-plugin lock, build, test, guard and its zip check. Left: two battery
  scenarios (Android ×2), netty's overlay without its checkout. **Branch `devloop`**: `jk dev` with
  `[dev.sidecars]` (a session in jkd; restart on a successful build; clean stop by pid): 5 of the
  ten `dev = true` scenarios pass jk 0.60.0's dev smoke against its 6; left: Node dev servers as
  inferred sidecars (angular, the Vite front doors), hotel's Boot jar missing `postgresql`, Next.js
  refusing its pinned version (both jks).
  **Branch `pluginspi`**: third-party build plugins (`[java.plugins]`, pinned by path and sha256)
  run through the plugin bridge once `jk trust plugin sha256:<hex>` trusted their bytes, and are
  refused before anything of the plugin loads until then; 05-recipes/plugins/jk-plugin builds and
  runs with its pin moved to the jar the Go jk builds (a jk-examples patch, not pushed). **Branch `examples2`** (`e2e/BENCH.md` "Branch `examples2`"): the earlier
  counts were taken on a stale jk-examples checkout; on its upstream main (`907caf8`, pins at jk
  0.53.0, a root `jk.toml`), each scenario from a clean private home: **41 of 49 on main, 44 of 49
  after** (with `batteries3`'s Grails and IntelliJ, and jk-examples' supply-chain allow list, pushed),
  **Android ×2 refused as documented** (the owner's decision, decision 7), 3 failing: variants and
  jk-plugin on jk 0.52+'s `-SNAPSHOT` jar names (the Go jk names the declared version; a ticket),
  from-maven on Central's HTTP 429 for Maven itself. jk 0.60.0 passes 42 of 47 on the same tree. Since **branch `pins`** (JK-5JBTY, JK-G7SZB) each version move is said with its reason, the compilers and Kotlin compiler plugins are pinned in the lock, and a plugin step's repositories get their logins at run time, never through the plan (`SECURITY.md` "Repository logins"); since **branch `migrate-rest`** (JK-5JBTY) a member in jkd's format takes the root's profiles, suites, `[publish]`, image registry and env scope as under jk 0.60. **Branch `compat-purge`** (JK-8X21J) removed `jk migrate`, the old home's leftovers verb and every reading of what an earlier jk wrote (`docs/plan.md` Status). **Branch `snapnames`** (`e2e/BENCH.md` "Branch `snapnames`", JK-316MQ): every build but a release names its outputs `<version>-SNAPSHOT`, as jk 0.52+ does (jkd decides release or snapshot from the verb and the tree, `internal/releasetree`; the Java pack names); an action's key now covers where its outputs go; a plugin's jar is byte for byte jk 0.60.0's; `jk mvn` gets Maven through Google's mirror of Central first. variants, jk-plugin and from-maven pass on the Go jk; jk-examples' assembly, profiles-vs-variants and intellij-plugin now expect the snapshot names and pass on jk 0.60.0 too. Every other absent or partial row is marked "not needed for the first
  release" in `docs/parity.md`. Three Go repositories with no `jk.toml` (one module, cgo, a
  `go.work` of 18 modules) build, test, answer graph questions and wire agents; the first graph
  answer after `jk build` now has the exact facts of what was built (cobra 14 of 14 verified, was
  syntactic for 10 s; go-sqlite3 12 verified, was 0 of 213), `jk code find` takes dotted names and
  `jk agents` keeps a symlinked `CLAUDE.md` (branch `smallbugs`).
- **A job ends with its client: fixed** (branch `dev-stop2`, JK-AMXFZ). A killed `jk dev` client
  left its session (app, sidecars) running twice in CI: jkd's connection closed `Done` before it
  cancelled the request's context, and the submit's return disarmed the job's cancel. Fixed in
  `internal/rpc` (cancel first) and `internal/daemon` (a submit or a closed connection cancels
  what it leaves running), for every verb; reproduced deterministically by the new tests.
- **`jk dev` ready means the app serves: fixed** (branch `dev-ready`, JK-PJGHB). With the app's
  port held by another program, the session said `dev-ready` 0 ms after `app-started` on that
  program's answer, then the app exited on "address already in use" (CI's TestDev, JK-CM5XW).
  The session now names the holder before the start (pid and command: `/proc`, `lsof`, Windows'
  TCP table), never counts its answers, never calls an exited app ready, and quotes the exit's
  last lines; dev-ready on the fixture is unchanged (52.5 ms against 52.4 ms). Linux run; macOS
  and Windows built and vetted, not run.
- **Real projects: all eighteen build, test and guard** (`docs/scoreboard.md`, ticket JK-C6CFR).
  **The session series** (ticket JK-1MQH5, `docs/scoreboard.md` "Session series", main `28694998` plus
  the harness (`d0af4764`), every row on one tip; the second quiet box, one round, 2026-12-02): a seven-step
  working session per project, the Go jk against the project's own tool. jk's session is faster on all 10
  Maven rows (1.43× quarkus to 4.57× gson), on mockito (2.12×), spock-example (1.77×) and hoplite (1.15×),
  and ties the go command on the five Go rows (0.97× cobra to 1.01× caddy). Losses: jkd's resident memory
  in every Go step and at rest (sentry-go's `test` peak 766 against 371 MiB), go-sqlite3's own graph pass
  still compiling cgo after the last step, commons-io's CPU (imported lint in `build`, which since branch `lint-guard` runs under `jk guard` only, decision 10), test JVM peaks above
  Maven's on four rows (branch `test-heap`, JK-47RXW/JK-EGXNS: none is the learned heap; commons-io's
  `body-edit-test` was its three lint tools at once beside the tests, now one at a time where the verb
  runs tests, 1,885 → 1,308-1,323 MiB at equal wall against Maven's 1,438; gson's `test` is the host
  compiling six members' tests, which Maven's `package` had compiled; petclinic is no longer over). Since the earlier run (`23314cbb`): commons-lang's failing suite run again 155.8 →
  3.5 s (session 1.53× → 2.64×); nothing left compiling after sentry-go's last step (at rest 1,124 → 45
  MiB); guava selected by its bare package, the same 627 cases.
  **Main's clean run** (branch `board2`, worker S52, main `60b6e0ed`: all eighteen and every system
  in one traced run on the second quiet box, one run each, loads 1–8, every cell from the test): 18 build
  as imported (quarkus-getting-started with its battery; commons-text and commons-io with their
  imported `[java.lint]`); 13 test green (guava 1,723,780/0/519 and mockito-core 2213/0/74 among
  them, assertj 20504/0/45 with its 13 members); commons-lang (the 9 time-zone cases), hoplite,
  sentry-go and caddy fail as their own tool fails here; gson fails 2 (tickets 29, 44) where
  Maven's own `test` stops earlier; no row is red where its own tool is green; guard green on all
  eighteen; graph answers exact and complete on 14 (not: assertj's 291 Groovy calls, ticket 56;
  guava's two compiler-excluded guava-gwt files read as not compiled, ticket 60; spock-example's
  dynamic Groovy); since branch `graph3` none of the three is red (the Go jk's rows of guava, assertj
  and spock-example re-run on the second quiet box: exact and complete; mockito and hoplite still are;
  Groovy calls the code decides are bound, the rest named as dynamic Groovy, not complete; since branch `exactness` a call on a Groovy field that is not `final` is inferred, so spock-example is again not complete: 3 calls named as dynamic Groovy, JK-6HKDA). Losses: guava's test wall 589 against Maven's 474 s; quarkus's build 38.8
  against 24.2 s and 691 against 476 MiB (ticket 61); the Go rows 0.2–2.1 s and up to 0.55 GiB
  (helm's build) over the go command (since branch `gorows`: cold runs within noise of it, helm's
  build peak 1.3 GiB against 1.25, a no-op build 0.01 s against up to 3.7, and a test replayed
  without go, from the third unchanged run, 0.01–0.12 against 0.06–0.75; `e2e/BENCH.md`); build peaks with imported lint over Maven's `package`
  (commons-io 1,451 against 844 MiB, ticket 62; ticket 54, decided: lint leaves `jk build`, decision 10); commons-io's test peak 737 against 599
  MiB; against the Java-only jk, `build -S` walls where its import had resolved first and
  assertj's test (54.3 against 48.3† s). Worse than `96a567b8`'s run: assertj's test wall 44.8 →
  54.3 s (13 members, not 10). History: Eighteen open-source projects pinned to a tag or commit (10 Maven, 3 Gradle in Java,
  Kotlin and Groovy, 5 Go), each from a fresh home on the quiet box, against their own tool and
  the Java-only jk 0.60.0 (`TestRealProjects`, opt-in). **Build and test as their own tool does:**
  commons-text, commons-collections, spring-petclinic and jackson-core as imported (branch
  `importfix`), commons-io as imported (branch `resolvefix`: 6272/0/29 against Maven's 6274/0/26,
  173 s against 393 s, the same 0.7 GiB peak; `testrun`'s JVM per class ended its hang),
  spock-example and the five Go modules (commons-lang, sentry-go and caddy fail the same tests
  their own tool fails on this machine). **Build as imported, tests short:** gson (branch
  `resolvefix`: 7 failures left, Maven's counts member by member otherwise: 6 JPMS cases that need
  the module path, which Maven's `mvn test` cannot run either (branch `testjar`: on the module path over
  gson's jar, 1 left asserting Maven's jar path and a module version), and a test class ProGuard rewrites
  under Maven; guard and graph answer clean), hoplite (241/26 against Gradle's 263/4: tests Gradle runs on its JDK 11 toolchain need
  `--add-opens` on 17+; **263/4 as Gradle's on branch `testjdk`**: a level of 8 to 15 runs its
  tests with `java.base` opened, as that level's JDKs allowed, and jk's recorded environment view
  carries the JDK map's field `m` kotest's `withEnvironment` writes), guava (builds as imported since `resolvefix`, Error Prone in and compiled
  against the build JDK as Maven does; since branch `runnerview` its test JVMs complete at the
  project's 1.5 GiB heap, guava-testlib 859,128/0/1 and guava-tests 864,696/8/519 against
  Maven's 859,117 and 865,182 run, the 8 and the cases more being classes guava's Surefire
  excludes; since branch `excludes` (JK-FDN50) the import carries them and both members run
  1,723,779/1/519 against Maven's 1,723,780/0/519, and since branch `member-wins` (JK-W9QVV) a
  sibling member serves a published edge onto its coordinate, so `WriteReplaceOverridesTest` no longer
  sees a published Guava: 1,723,780/0/519, Maven's exactly (scoreboard fix 40); the row fails because jkd, holding all 1.7 million
  cases, is killed at 7.5–10 GiB, and its test wall is 879 s against Maven's 509 s). **Green
  since branch `runnerview`:** assertj (20511/0/95 against Maven's 20479/0/44: the Vintage
  engine's tests one class at a time, the tests on a thread with no runner frame below them, a
  class path of what the build declared; loss: the sampled peak 2.9–3.0 GiB against 2.1–2.5,
  still below Maven's 3.6; not reproduced on the workstation, branch `testjar`: the pre-`runnerview` pack 2.8–3.2 GiB
  against main's 2.8–3.1, scoreboard ticket 43; skips 36 against Maven's 44 since nested classes are left out). **Blocked:** Quarkus, mockito (resources
  Gradle tasks generate, a member's test classes; branch `testjdk`: a Gradle `Copy` of a compiled
  class into a source set's output dir imports as `[java.resources] from-classes`, which the compile
  lays down, so mockito-core's inline mock maker loads; the other modules read mockito-core's test
  fixtures, which the pack refused in a jkd workspace: built since branch `audit2`, where every
  module imports, builds and tests, 2,422/20/96, the failures mostly mockito-errorprone's
  unimported `--add-exports`; hoplite-aws-kotlin resolves and builds, and hoplite's whole workspace
  builds after a `-m` build, the scored modules 267/0/0, `docs/scoreboard.md`). Branch `importfix` (S12): a POM's Java 8 to 16
  kept with `--release`; Maven source templates as `[java.resources] source-templates`, a keyed
  generation action; no `pom.xml` without a `jk.toml` read as a module in jkd; a Boot jar's main
  found by scanning; `module-info.java` below 9, the test release and module lints; Kotlin below the
  floor at `-api-version 2.0` with its pins at 2.0.21 (branch `testjdk`: at what Gradle's graph
  resolves the library to when that is newer), kotlinc's `-jvm-target 1.8`, a compiler
  plugin's exception as a diagnostic. Branch `resolvefix` (S16): the processor path resolves a
  workspace coordinate to the published artifact; `<source>`/`<target>` POMs compile against the
  build JDK (`[javac] source-target`); the default suite leaves out a declared suite's classes;
  test protos; `[java.manifest]` in the jar; the guard's slow-file notice and the shortener's
  obscured names; jkd's output root after `jk import`; Gradle's `forkEvery`; a member planned alone
  takes the catalog's pins. Fixed on the
  branch: the `[lint]` table the import wrote and the pack refused (every commons project), a
  strict javadoc without its `<additionalDependencies>` (commons-lang), parent POM pins as
  workspace references (gson, assertj, guava), Go subtests with a slash in their name (sentry-go's
  phantom failures), jkd's slots from the cgroup's CPUs. Losses: the test heap ladder ran
  commons-text's and commons-collections' suites two or three times; branch `ladder` starts a test
  JVM where the Java-only jk did (2 GiB here): commons-collections' first test run 47–48 s against
  the old's 48 (was 73–75), commons-text's 19 s against 15 (was 27; one locale test on JDK 25
  against the old's 17, measured before branch `testjdk` ran the tests on a JDK 17, not
  measured since) and its first-run peak 3.7 GiB against 3.0–3.5. The five Go rows (branch `gowall`): tests at 0.8–1.15× `go test`'s
  wall and `jk build -S` at 1.0–1.3× `go build ./...`'s (were 0.9–2.3× and 1.05–1.8×), every
  graph answer exact and complete after 2–3 asks. Branch `gofirst`: the build compiles every
  package again (`go install` into GOBIN; `go build -o <dir>/` skipped what no main imports),
  a build lists no test-only module, and the first question after a passing build or test waits
  for the exact pass and is exact (helm: 1.9 s after `jk test`). Left: helm's test step 5.7% over
  `go test`'s (was 11%; peak no longer above it) and its cold `jk build -S` 1.13× (the cache
  program's cold puts). Branch `gorows` (JK-GHKWG): the go command keeps its own cache unless
  `JK_GO_CACHEPROG=1`, `go list` reads only the pack's fields and its answer survives body edits
  and scratch files, and a passed test step replays without go where the go command would answer
  every package `(cached)` itself (fix 58); cold walls within noise of the go command's (helm's build
  +1.1 s in one run of two), third runs won, helm's second test run lost (tickets 71–75 left).
  Branch `goafter` (JK-6NK8C): the graph refresh after a build no longer compiles nested modules
  no build compiles once the verb has returned (sentry-go: 85–91 s of CPU after `jk test`, now
  2.3–2.8 s); the first question pays that rest (4.5 s), and `jk status` lists the passes. The slots fix costs the self-host cold build on that 7-CPU box a median 4.3 s
  (71.6 against 67.3 s, three runs each, wide spread) for a 25–40% lower peak (`e2e/BENCH.md`).
- **Kotlin and Groovy exact facts: done.** References bind across Java, Kotlin and Groovy
  (`TestJavaGraphKotlinExact`, `TestJavaGraphGroovyExact`); an edited Kotlin file is compiled by
  the fresh-facts step (`TestJavaFreshFactsKotlin`). Not read: inline calls, operator conventions,
  Groovy's dynamic property access; Scala stays unread.
- **Honest coverage: done.** A text file no extractor reads counts unread in every answer, and a
  compiled-only source until its facts are for its content (`TestZeroConfigGoModuleNoHarnessWords`,
  `TestUnextractedSourceTakesReportedFacts`). `go.mod` itself counts as unread. An edited file
  whose parse stopped early keeps the declarations its last compile named (no span; the file
  partial), so the unchanged files' compiler facts still answer (JK-FZT5Y,
  `TestPartialParseKeepsOtherFilesExactUses`); so does one whose tree-sitter tree has a syntax
  error, which is partial as a Go file with one is (`TestBrokenEditKeepsOtherFilesExactUses`).
  CI's 0-site answer was reproduced as a cut parse with jkd starved, and jkd's log names one.
- **macOS and Windows: done, with losses.** On the repository as cut (branch `ports2`), on the macOS test host (an M4
  Mac) and the Windows test host (Windows 11): `checks.sh`, the e2e suite, the Java pack assembled on each host
  from `packs/java/jvm` by the pinned 0.60.0 (Windows through Git for Windows' sh and the release's
  zip, now pinned), the pack's suites and the self-host build all pass (`e2e/BENCH.md`, "Branch
  `ports2`"). The four Windows fixes made by reading are confirmed by a run; the pack host's home
  one was incomplete (the group guess still walked into the profile) and is fixed. Losses: the
  self-host build on Windows is 2.9× Linux's cold and 3–5× its no-ops; no peak RSS off Linux.
  Linux arm64 builds and passes under emulation only. Branch `platp1`: a workspace reached through
  a link is one workspace (macOS's refactor failure), Windows refuses by ACL what POSIX refuses by
  mode (trust lists, logins, the daemon directory), and a toolchain install rebinds soft requests;
  branch `jdkrange`: a folded `<jdk>`-range Maven profile holds the imported tests to its range
  (commons-text on a machine with only JDK 25 fetches a 17–21 JDK; decision 8), and the pack host
  takes the plugin trust list from jkd's check instead of reading it (one check, Windows ACLs too).
  Branch `mace2e`: the full e2e suite passes on the Mac (it failed 6: toolchain verbs and the graph's
  fresh compile ignored a JDK only `JAVA_HOME` named, and downloaded one; `jk ide`'s host idled out
  mid-sync; three test assumptions); left: the tests that read `/proc` or `jcmd` never run there.
  Branch `cired` (JK-Z41VH): GitHub's runners' daily jobs were red or ran nothing; on Windows a
  working directory in 8.3 short names (the runners' TEMP) found no file in the graph, and pruning
  a run whose record a background sync held failed; both fixed and proved on the Windows test host
  with a short-name TEMP, where the whole e2e suite passes. The macOS e2e job had run nothing and
  passed (bash 3.2). Branch `cired2`: the follow-up run's failures were test bounds and timings
  on loaded runners and a workflow that skipped the self-host gate when one java-job test failed;
  a slow Kotlin compile on CI is still unexplained. Branch `cired3`: the third run's failures were
  a nested build's go test timeouts, a PUT that left its file open until the HTTP client cancelled
  (fixed in the product), test-harness gaps (a settings boundary, a /proc watcher, an offline seed
  under the network job), and self-host budgets meant for the 24-core workstation; on a hosted
  runner the self-host gate now compares jkd with the Java-only jk on the same runner. Branch
  `cired4`: the Windows runner's slow first Go build was toolchain discovery missing the go on
  PATH behind the tool cache's junction, so every first build downloaded and installed a Go of its
  own (fixed in the product; reproduced and proved on the Windows test host, 66 s to 5.6 s); the
  network job no longer runs the slow job's repository tests a second time. Branch `cired5`: MCP's
  `run start` read an app whose first line came after 3 s as one that names no port (fixed in the
  product, shared with `jk dev`; not reproduced on the test host, the job's re-run passed). CI
  green on the tagged commit is still to be shown by a run.
- **Release engineering: partly.** Done and run here: LICENSE, NOTICE, SECURITY.md (three gaps
  closed at the integration: downgrade protection, the signing passphrase, pprof; three more on
  `safety`, whose holds on agents were removed on 2026-12-22 (`docs/plan.md`): MCP path confinement, decisions for outward jobs with an allow-list on `POST /api/jobs`,
  per-verb agent rules instead of `Bash(jk *)`; the dashboard's path-taking routes confined to the
  served workspaces and the per-verb rules checked in a real Claude Code on `dir-confine`; a job's pack sections (`build.packs`) taken over HTTP only as each pack declares (`requestKeys`) on `packs-confine`; also there: a client's `JAVA_HOME` reaches toolchain
  discovery, and test JVMs print no JFR note), generated
  third-party notices, reproducible `jk-dist` archives, signing with ed25519, install scripts
  (install.ps1 under PowerShell 7 on Linux and 5.1 on Windows 11), the user-level service (systemd,
  launchd and Task Scheduler run; Task Scheduler does not restart a crashed jkd), the perf gate
  with budgets from quiet runs. **0.70.0 prepared** (branch
  `release070`): version wired, `CHANGELOG.md`, Authenticode wired as jk-java's, the site's upload
  and hosting scripts, the runbook (`docs/design/release.md`), the whole flow run here with a
  throwaway key. **Release flow, branch `relflow` (2026-12-01; JK-APNVS, JK-AK562, JK-Y282H):** the
  Java pack's jars are their own signed archive (`jk-pack-java-<v>.tar.gz`, 107 MB, once per
  release), fetched and verified on first use into `<home>/pack-payloads`, `jk pack install
  [--from]`, `install.sh --with-java`; platform archives 25–29 MB (were 132–139); one version
  (0.70.0) for binary, pack and plugin SDK (`TestOneVersion`); the SDK staged for
  jumpkick.build/repo (`jk-dist sdk`, `upload-repo.sh`, its file list signed in the release); jk's
  own tap and bucket hold 0.70.2, and `scripts/release/channels.sh` writes their files from a
  release's (the runbook's step 14, a manual commit and push); `scripts/release/rehearse.sh`
  runs steps 8–15 against a local site (`docs/design/release.md`), and since JK-KP94F updates the
  real previous release (the published binary, verified; or built from its tag) to the candidate,
  then a project the candidate makes built, tested, guarded and locked, and a rollback and update
  (`jk lock` never drops a pin it cannot find again, JK-NRF9X);
  `release.yml`'s checks and build jobs run alone as a rehearsal (dispatch or a `v*-rehearsal*` tag),
  untested on GitHub until the first dispatch. Not done: CI has never run on
  GitHub; Sigstore, SLSA and a real Authenticode signature on a release never produced; no
  workflow updates the tap and the bucket (a manual step); the SDK not on Maven Central; `jk self update` only against a
  local site; no notarization (decided: not now); the tag and the uploads (the runbook's steps 8–15).
- **Output by audience: done for every verb** (branch `out-sweep`, JK-94Y0M; JK-KJV3Y, JK-F452E and
  JK-KW2Z1 before it). A person sees a settle line and what to act on, in 78 columns, notes as
  `  note:` hints that `-q` drops; `-O jsonl` is records only with nothing on stderr, usage errors
  and failures included. `TestFlagDiscipline` runs 37 verbs under ten flag sets, e2e
  `TestOutputFlags` 15 through the real binaries; goldens of a person's real output (ANSI, plain,
  quiet) with the agents' records asserted by field beside them, a
  quiet passing Java build with four facts for agents, and a static guard against raw writes and
  long hints (JK-J3GSP). Left: the JVM's `Picked up JAVA_TOOL_OPTIONS` line (JK-JC8XN), long
  pack-sourced `jk import`/`jk new` errors, plain lines over 80 columns that are no milestone (a
  `jk code` answer's first line, a job-level warning's line).
- **Agent surface: done, unverified in real hosts.** Off-list tools through `skill` (read-only) and
  `call` (writes); Codex and seven more hosts wired (14), `-g`, doctor, safe-edit tokens; the
  dashboard's assets vendored; 12 pages of `docs/user/`. No model or real host has been run against
  the new route or the new hosts' files.
- **Proof: partly.** Agent bench tiers 0 and 1 with Claude Code (Opus 5.5) on the Go jk, the
  Java-only jk, vanilla, the standard LSP and Gortex (`e2e/BENCH.md`, "Agent bench, tier 1"): 107 of 107
  runs green; the Go jk takes the fewest turns on every Go task and tier-0 task; it loses to the
  Java-only jk on the three Java tier-1 tasks (commons-lang's test sources did not compile on the Go
  jk, so its facts there were unverified; fixed on branch `commonslang`, with the test run's
  `OutOfMemoryError` in the pack's test driver: commons-lang builds and tests green on the Go jk at the
  Java-only jk's wall and 1.1–1.3 GiB more peak; the tier-1 rows wait for a re-run). From an empty home (branch `freshhome`) commons-lang's
  short library names resolve (the registry is fetched on demand), and its graph answers are
  complete (the two `.java` resources no build compiles no longer count). Gortex is used with its hooks and ignored without them. Not
  run: Codex and the agents without hooks, tier 2.
- **Repository cutover: partly.** The tree is cut (this repository: module `jumpkick.build/jk`,
  the pack's Java in `packs/java/jvm`, built by a pinned released jk) and proven from a clean
  clone with the old trees hidden: the checks, the e2e and pack suites, the self-host build and the
  pack host's own tests pass (`docs/design/cutover.md`, Appendix A). The house rules about what
  stayed behind are gone and the 113 older sites in code that came over are fixed; `jk guard` over
  the tree is red only on 3 `target-dir` homonyms left for the owner (§7 there). Nothing moved,
  renamed or pushed: steps 5–13 wait for the owner.

Section B, started:

- **SQL: plan steps 1–3 built for PostgreSQL, the floor a token scanner** (branch `sqlstatic`,
  JK-C1YJ5; `docs/user/sql.md`). The harness is in `packs/sql` and built into jkd through a neutral
  extractor hook. libpg_query 18.1.0 runs as WebAssembly on wazero: the module is committed (1.2 MB,
  159 KB xz), and `build/build.sh --check` rebuilds it byte for byte. Tables and columns are
  `table:`/`column:` anchors from any `.sql` file, with no configuration. Flyway, golang-migrate,
  Prisma and plain layouts are ordered, and static mode is `sqlpack.Build`. Each statement it does
  not follow is counted and named. GitLab's `structure.sql`: 15,603 statements, all parsed, the
  splitter identical to libpg_query's. Cost: jkd +2.85 MB, and no heap with no SQL. Not built:
  the tree-sitter floor (a token scanner instead), Liquibase and Alembic, the agent tools, code-side
  uses, live mode, other dialects.
- **SQL static gaps closed** (branch `sql-static`, JK-T36K4). Migrations apply in order in the
  graph, so a name a later migration renamed or dropped is no longer current. The stale report
  points at the code that still names it and at the migration. Statements not followed are kept
  and named in answers, and the files holding them are counted as partial. Keys, indexes and enums
  are `sql` symbols, and a foreign key has edges to what it references. Cost: graph 2,927 → 4,427 nodes and 4,565 → 6,065 edges, snapshot 661 → 971 KB, jkd RSS within noise (anonymous, 10 s after the index 72–74 → 74–75 MB, after the parser idled out 18.3–19.5 → 18.8–18.9 MB); `e2e/BENCH.md` "Branch `sql-static`".
  Left: a renamed table's columns under the new name, history for keys and indexes, Liquibase.
- **SQL design** (`docs/design/sql.md`, ticket JK-V56CZ). The
  PostgreSQL race is decided by measurement: libpg_query 18.1.0 compiled to WebAssembly and run on
  wazero gives native's exact tree on all 18,453 statements of Smaq's corpus plus GitLab, Mattermost,
  pagila, Sakila and Chinook, at about 7× native's per-statement time, so jk and jkd stay pure Go
  and the native route (designed as a helper process, prototyped for six platforms from one host)
  is not needed. Proposed for the owner: the dependencies, where the harness lives, live mode's
  allow rule.

Phase B, TypeScript/JavaScript (worker Q5, branch `tsdecide`, 2026-11-29): **decided on paper;
build and test built since** (branch `tk-ts-build`, 2026-12-10, JK-WJTE3: workspaces with no `jk.toml`,
npm, pnpm, Yarn and Bun, `tsc` diagnostics, Vitest, Jest and `node --test` results, related-mode
selection; not the tree's restore into a fresh worktree; `docs/design/typescript.md` section 5). Measured on ky, nest and express (`docs/design/typescript.md` section 2): bulk facts
from TypeScript 7.1's API take 1.3 s and 8.0–8.2 s (6.0's JS API 2.9 s and 11.9–12.2 s) and bind the
same declarations on every reference; position-by-position language servers and a SCIP index lose
on time, incremental cost or overloads. Open for the owner: the beta API, Node or Go as its client,
acquiring `@types` for JavaScript, caching `node_modules` (section 9 there).
