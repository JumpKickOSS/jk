# Changelog

One `## <version>` section per release, newest first, written before the tag is pushed. The
release build refuses a version with no section here (`scripts/release/build.sh`), and the
GitHub release's notes are that section (`scripts/release/publish.sh`).

## Unreleased

- A Java test JVM that runs out of Metaspace ends at once and the step fails saying so. Its runner could no longer define the class its own report of the error needed, died without exiting the JVM, and a thread the tests left behind kept the JVM up; and the hang watch counted the warning JFR then printed every second as a sign of life, so `[java.test] idle-timeout` never took it for hung and the build ran on until something else stopped it. HotSpot's own log lines no longer count as a test JVM's progress.
- On Windows a stopped jkd leaves nothing running in your tree: a go command the graph's background listing ran was killed at the stop without its compiles, which kept working in the Go module's directory, so deleting the checkout or a test's temporary tree right after `jk daemon stop` could fail with "being used by another process". jkd is now in a job object of its own that every process it starts joins, and a stop ends what is left in it and waits for it (JK-H4E45).
- A cancelled build no longer stops a shared worker that was offered one slot: a pool that runs several executions at once (the TypeScript host, the Java compilers and test drivers) is now sent `$/cancel` and kept warm however many slots memory let it have, where a worker offered one (on a machine with little free memory: a busy 16 GiB Mac offered the TypeScript host one of its four) was killed by the cancel and the next check started a cold host.
- On macOS a TypeScript type-check whose host ran out of heap runs again on twice the heap, as on Linux: a signal's name is now the same on every Unix (macOS called Node's heap-limit abort "abort trap", which no pack's out-of-memory rule names), so the check failed instead.
- A file's syntactic parse is limited by its own CPU time, no longer by wall time: on a loaded machine (a build running beside the graph's refresh) a small file's parse could run past its 300 ms and lose every fact of the file, so `jk code usages route:*` listed two routes of four and a route the file defines was "not found", with nothing said. A parse a limit still stops (a pathological file) is named in every answer's note (`a parse stopped at its limit in 1 file (…)`), in text, `-O jsonl` and MCP (JK-8EBQG). Delete `~/.jk/graph`: the graph's fragment format changed.
- MCP `read` and `jk code read` end a file's lines (a file, `#line=N,M`, a symbol) with the anchors named on them and where else each is named (`L12 route:GET /api/orders/{} (defined here): web/src/orders.ts:5 (inferred)`), so an agent sees the route's client or the variable's definition without asking `usages`; lines that name no anchor get nothing (JK-HDVQ9).
- A route's prefix applied in another file is read: Express, Koa and Hono mounting an imported router (`app.use("/api", orders)`), Fastify's `register(plugin, { prefix })`, Nest's `setGlobalPrefix`, modules and `RouterModule`, chi's `Mount` and `Route`, a gin, echo or chi group passed to another package's function, and the context path in a Java module's `application.properties` or `application.yml` (Spring, Micronaut, Jersey) or its `@ApplicationPath`. A route under a computed prefix keeps its own path, inferred. TypeScript, JavaScript, Go, Java, YAML and properties files are read again once.
- Go and Java clients' requests are route anchors too: net/http and resty in Go; `java.net.http`, RestTemplate, WebClient, RestClient, Feign, Spring's HTTP interfaces, Micronaut's `@Client` and MicroProfile's rest clients in Java, so `jk code usages` of a route lists a Go or Java service calling it beside the TypeScript ones. Go and Java files are read again once.
- A Java server's routes are anchors too: Spring MVC and WebFlux controllers (the class's `@RequestMapping` joined to the method's mapping), JAX-RS and Jakarta REST resources, Micronaut controllers, and Helidon SE, Javalin, Vert.x Web and Spring functional routers, so `jk code usages route:GET /api/carts/{id}` lists the Spring handler and the TypeScript calls to it, with or without the Java pack. Java files are read again once.
- `jk code`, `-O jsonl` and MCP answer TypeScript and JavaScript questions from the compiler: after a build, the workspace's TypeScript host (the one that runs its type-check) reads the project with its own TypeScript 6 or earlier, so `jk code usages total` lists the calls through a namespace import, a default import and a re-export under another name as verified, and leaves out a local that shadows it and a string key. JavaScript the compiler checks (`checkJs`, `// @ts-check`) answers as TypeScript; in other JavaScript property accesses are matched by name and the answer says so. TypeScript 7.0 has no JavaScript API: its projects stay at the syntactic tier with a warning. The graph no longer reads `node_modules` (JK-QT4XD). `jk code rename` and MCP `rename` work on TypeScript and JavaScript: the edits come from those facts, through re-exports, namespace imports and JavaScript importers, and are kept only once the host's type-check of the edited tree passes (or, with no type-check step, the compiler reports no new problem in an edited file). In every language a use the compiler did not bind (a string key, a dynamic call) is now listed for `--also`, never edited. Packs may answer their exact tier on a worker pool (`graph.worker`, `worker/extract`).
- With `JK_PHASES` set, the Java pack host traces each compile it runs (setup, facts, Zinc, copying, interface digest) on the same time line as jkd, and writes Zinc's own phases for each compile to `<JK_PHASES>.zinc`.
- Routes are anchors in code: a Go server's routes (net/http, gorilla/mux, chi, gin, echo, fiber), a TypeScript or JavaScript server's (Express, Koa, Fastify, Hono, hapi and others, Nest controllers, Next.js route files) and the requests its clients make (`fetch`, axios, ky, Angular's HttpClient) are read by syntax, so `jk code usages route:GET /api/orders/{id}` lists the Go handler and the TypeScript calls to it, and renaming the route lists the calls still on the old path after the next passing build. TypeScript and JavaScript also read `process.env["X"]`, `import.meta.env`, `Bun.env`, `Deno.env` and destructured `process.env` as environment anchors. TypeScript, JavaScript and Go files are read again once.
- A TypeScript type-check (a `typecheck` script that is `tsc --noEmit`, with or without `-p`) runs on a Node process jk keeps warm per workspace, on the project's own Node and TypeScript: after an edit only what it can affect is checked again (after an edit in ky the check takes 0.07 s, against 0.61 s for `tsc --incremental`), and its errors are located diagnostics as before (JK-7NRBK). jk starts it on the first check, trims it after each, stops it after ten minutes idle (`JK_PACK_HOST_IDLE_MS`), and runs a check whose process ran out of heap again on twice the heap, with a warning. A worker of any pack that dies of anything but memory now runs its execution again once on a fresh one, with a warning, where the step failed. TypeScript 7.0, which has no JavaScript API, runs its `tsc` per check. Regenerate a Node test seed with `packs/node/test-seed.sh` (it gains TypeScript 6).
- jkd keeps the code graphs of many workspaces under a memory budget instead of at most two: graphs stay loaded while they fit, the least recently used are unloaded to make room, and several workspaces' large refreshes take turns under it, the one asked about first, so a build across worktrees no longer stacks their refreshes past the machine. The count of two is gone. `[daemon] graph-memory` (`JK_GRAPH_MEMORY`: a size, a share such as `"25%"`, or `"off"`; default half the daemon's memory limit), `graph-ttl` (`JK_GRAPH_TTL`, default 2 minutes; a refresh that changed a graph now counts as a use) and `graph-max-loaded` (`JK_GRAPH_MAX_LOADED`, unset by default; `0` keeps none between requests) set it. `jk daemon status`, `-O jsonl` and MCP status show each loaded graph's memory, and an answer that waited for its turn says how long (JK-JGDS4).
- On Windows a batch file (`.cmd`, `.bat`: a package manager's launcher, `gradlew.bat`, `mvnw.cmd`, a person's own script) gets every argument whole, and none can run another command: jk ran it the way Go runs any program, so with the launcher under a path with spaces (a Node under `C:\Program Files`) an argument with a space never arrived (`jk test -S "the page is short"` failed), and an argument holding `&` or `|` (a test name, a file name) ran what followed as a command of its own. jk now runs a batch file as `cmd.exe /d /e:on /v:off /s /c "..."` with each argument quoted and its `%` defused by cmd.exe's rules, and refuses, naming it, an argument with a line break, which no batch file can be given. npm and corepack from the bound Node run as `node.exe` with their scripts, as on Linux and macOS, so a global npm under `%APPDATA%\npm` no longer stands in for the bound Node's (JK-F4NB0).
- A Kotlin, Groovy, KSP or Scala compile no longer fails with `ClassNotFoundException` (Scala's `xsbt.CompilerInterface`) when the compiler's jars left jk's store (the store's collector, a person's `rm`) after a daemon planned it: the Java pack's plan names the compiler's jars, and a Kotlin compiler plugin's, as read with the content it keyed the compile by, so a new daemon's plan cache plans again instead of handing a worker jars no longer there, and the pack host resolves a closure it remembers again once one of its jars is gone.
- A second checkout of an npm project jk already installed (a worktree, a fresh clone) gets `node_modules` from jk's cache instead of running `npm ci`: the tree is stored file by file with its links (the workspace packages' links, `.bin`) and, on Windows, its junctions, and laid down copied or cloned, never hard-linked, so an edit in place never reaches the cache (a TypeScript package's whole build in a fresh checkout: 0.05 s against npm's warm `npm ci` at 0.42 s; the cold build stores the tree, 0.17 s more); a tree whose `node_modules/.package-lock.json` is current is kept as it is (JK-2ZB5B). The install is keyed also on the person's `~/.npmrc` (or `npm_config_userconfig`), `npm_config_*`, `NODE_ENV` and the platform's C library. A project with an install script of its own (`preinstall`, `install`, `postinstall`, `prepare`) or a workspace package with `bin` still runs `npm ci`. A new store mode, `marked`, carries it for any pack. Node installs are keyed anew and run once.
- A comment edit in a Gradle build tested through `jk test` costs what Gradle alone does (0.39–0.40 s against 0.38–0.47 s; it took 0.94–1.00 s): jkd no longer clears `build/test-results/test` before the run, so Gradle keeps its test tasks up to date, and their results are reported as replayed from when Gradle wrote them. A report an earlier run left behind (a compile error kept the tests from running) is removed and never reported as the run's; `jk test --rerun` still runs every test. Packs get this through a report's new `kept` field (JK-QRDJS).
- On Windows the daemon has the rights of the jk that starts it: an elevated jk (an elevated terminal, an administrator's ssh login, a CI runner) starts and uses an elevated jkd, an unelevated jk an unelevated one, each with its own files in `<home>/daemon` (`jkd-elevated.*` beside `jkd.*`); neither serves the other's clients. An npm workspace now builds from an elevated ssh login (its daemon followed none of npm's junctions). `jk daemon status`, `start` and `stop` act on the caller's daemon and say when the other runs; an installed service's daemon is the unelevated one; `jk cache nuke` refuses while the other runs; the jobs of both on one workspace wait for each other. `jk selective` and MCP `affected_tests` in a repository an elevated terminal made, which git refuses to an unelevated jk's daemon, say so with the `icacls /setowner` that makes it the user's, not "no git repository" (JK-VERTY, JK-FSWRB, JK-V55ZJ). After updating, run `jk daemon stop` from an elevated terminal and from a plain one.
- jkd writes the plan cache and digest files it keeps for the next daemon a value at a time, where it built each file whole in memory first: on jk's own Java tree that garbage (three times the files' 4 MiB) came during the build and raised jkd's peak from 80–82 MiB to 96–105 MiB; it is back to 84–87 MiB. The files' sum moved to their end: the files an earlier jk kept are ignored once and written again (JK-DW8SZ).
- A daemon that starts after another (an idle-out, `jk daemon stop`, a crash) plans from the plan cache, file digests and toolchain bindings the last one kept under `<home>/cache/plan` and `<home>/cache/digests`: a no-op on a new daemon starts no pack host (a three-member Java fixture: 24 ms against 526 ms, the daemon's start included).
- jkd stops ten minutes after it last had a client, a job, an HTTP request, a pack host or worker running, or a graph in memory (three hours after its last client or job before). `--idle-timeout` still sets it and a service's daemon still never idles out.
- jk is one executable: the daemon is `jk daemon run` (what a client spawns and a service runs, in the foreground; `jkd --foreground` and its detached mode are gone, `jk daemon start` starts one) and the Go cache helper is `jk gocacheprog`. `jkd`, `jk-gocacheprog` and `JK_DAEMON_EXE` are gone. Reinstall jk (and delete `jkd` and `jk-gocacheprog` from `~/.jk/bin`); with an installed daemon service, run `jk daemon uninstall-service` then `jk daemon install-service`.
- A worker the parent stops on purpose (a Java test JVM the idle watchdog kills, a compiler whose answers nobody reads any more) is reported by its exit every time: on a busy machine the stop's close of its output could reach the reader first and the run failed with "plugin pipe closed (worker exit 137): Stream closed" instead, and a compiler frame handler's own exception could be hidden the same way.
- A `jk.toml` with a key the Java pack's tables do not take now fails to read, where a misspelt scalar under `[java]` (`gruop`, `jdk-vendor`, `catalog`) was dropped in silence: any unknown key of `[java]`, `[java.test]` or `[workspace.java]`, scalar, array or table, is an error at its line naming the table, the nearest key it takes and the keys it takes, for a person and in `-O jsonl`'s diagnostic, located (JK-D0W5C). Fix or delete such a key. `[java.jar]`, `[java.test]`, `[java.publish]` and `[java.format]` are among the keys the pack describes for jkd's suggestions.
- On Windows a jk waiting for the jkd it just started, or connecting while one starts or stops, no longer fails with "transport: Access is denied." or takes the daemon for an elevated one: a daemon file being deleted at that moment (its name stays, and refuses every open, until the last handle to it closes) is waited out, its owner is checked on the handle it is read through, and a connection the daemon resets as it closes counts as no daemon, as a plain close does. A jkd starting while a client reads its old token or endpoint no longer fails to replace them (JK-X0MA3).
- The code graph reads the files every repository has that are no code, as a tier of its own below syntactic: `outline` (JK-Q28EA, `docs/spikes/outline.md`). This covers YAML and JSON (Kubernetes manifests, compose files, Helm charts, values and templates, OpenAPI, GitHub Actions and GitLab CI workflows, forge templates), container build files, shell, Makefiles, Markdown, protobuf, Terraform/HCL, CODEOWNERS, TOML and properties. `jk code outline` and MCP `read` show a manifest's containers, images, ports and environment names, and a workflow's jobs, steps and commands. Container images, ports, services and CI jobs are anchors (`jk code usages image:ghcr.io/acme/shop`, `port:8080`, `job:build`). A Go `os.Getenv("NAME")` or `process.env.NAME` is a use of `env:NAME`, so a renamed variable's stale uses include the code that reads it. The graph now looks in `.github` and `.gitlab`. Every answer counts the text files it did not search (no extractor reads them, they are over the size bound, or only the outline tier read them for a question about uses), by why. The outline, anchors or read of such a file says it was not read. Delete `~/.jk/graph`: the graph's fragment and state formats changed.
- A jk home too long for its own daemon socket no longer breaks jk on a machine with a long temp directory and no `$XDG_RUNTIME_DIR` (a container, a CI runner): the socket goes in `jk-<uid>` under the first of `$XDG_RUNTIME_DIR`, the temp directory and `/tmp` where its path fits the OS limit (107 bytes on Linux, 103 on macOS), where jk said "connect: invalid argument". When nothing fits, or that directory is someone else's or open to others, the error names the path, the limit and the remedy (JK-XMR42).
- A toolchain install of 16 files or fewer makes its tree durable file by file (about 40 ms) rather than flushing the whole filesystem with syncfs (30 to 580 ms on a busy machine, and a flush of every process's pending writes); larger trees keep the one syncfs on Linux. A caller waiting for another's install of the same toolchain takes over the moment it is done (a blocking file lock), no longer up to 250 ms later at its next poll.
- Finding the workspace from a directory stats the few names it asks about in each ancestor instead of listing it: under `/var/tmp` (15,000 entries) that took 16 ms, now 0.04 ms. When a pack places projects by a glob, the ancestors are still listed.
- jkd's log ends the `AGENTS.md` refresh after each build job with one `AGENTS.md refresh ended` line naming the job and what it did (updated, unchanged, no section, no workspace).
- The Java pack no longer remembers keys earlier releases read: a key such as `[application] java-opts`, `[build] test-workers` or `jdk = "temurin-25"` meets the general error for an unknown key or a wrong type, which names what the table takes, and no longer the release that dropped it.
- A Java test JVM's `[test] idle-timeout` counts from when its runner starts the first test or container, not from the JVM's start: a JVM still loading JUnit is not taken for hung (it has the longer of the window and 60 s to get there), so a short window no longer cuts a slow-booting JVM on a loaded machine.
- A Maven project with no `jk.toml` builds and tests through `jk build` and `jk test` as it is, with its wrapper or the installed Maven, on the JDK it asks for (JK-MFTXC, `docs/design/native-builds.md`). One action per reactor (`mvn package`, tests included): an unchanged tree is up to date in milliseconds, Surefire's results are jk's results, `jk test -S Class#case` or `-S <module>` runs Surefire's selection, and compile errors are located. A POM that names an outside SNAPSHOT or a Git-reading plugin always runs Maven; Android, `jk run` and other verbs are refused. A passing tool's output (npm's, Maven's) no longer prints on a pipe; it stays in `-O jsonl` and the details transcript.
- A Node or TypeScript project builds and tests through its own package manager with no `jk.toml` (JK-WJTE3, `docs/design/typescript.md` section 5): a workspace (`workspaces` in `package.json`, `pnpm-workspace.yaml`) makes each package a member, installed once at the root and built in dependency order; npm, pnpm, Yarn 1, Yarn 2+ and Bun run their frozen install, found on `PATH` (or `yarnPath`, or corepack when `packageManager` pins one), and a missing one is refused with how to get it. `tsc` errors are located diagnostics, a `typecheck` script is its own step, Jest's results join Vitest's and `node --test`'s, `jk test -S` reaches the runner, and after a passing run Vitest and Jest run only the tests related to the files changed since, saying so. A no-op is 0.02 s against npm's 0.54 s. Node actions are keyed anew and run once.
- A Gradle build with no `jk.toml` builds and tests through `jk build` and `jk test` as it is, with its wrapper or the installed Gradle, on the JDK it asks for (JK-WDCSX, `docs/design/native-builds.md`): one action per invocation, always `--console=plain --no-scan`, Gradle's daemon left to Gradle; an unchanged tree is up to date in 0.01 s, the JUnit reports are jk's results, `jk test -S Class#case` or `-S <project>` runs Gradle's `--tests` selection, compile errors are located. A build that can publish a build scan is refused unless `JK_GRADLE_BUILD_SCAN=1`, Android too. A directory with both Maven and Gradle files builds with the tool whose wrapper is there; with both wrappers or neither, jk refuses and says how to choose.
- A build's `jk-results.md` is whole when `jk build` returns: its stale-anchor section is written with it, never appended a moment later (an agent reading it at once missed it; `jk clean` straight after a build met the open file on Windows). A graph-active workspace's check, which needs a refresh after the build, ends in `target/jk-anchors.md`, which the results name and `jk results` prints (JK-5R7P2).
- Output guardrails (JK-J3GSP). Goldens of real output in the three modes (`e2e/testdata/golden`: `jk build` up to date, failing and with a warning, `jk test`, `jk tasks`, `jk code usages` and `status`, `jk doctor`, `jk agents`, `jk wrapper`, `jk new`, `jk pack install` and `list`, `jk self update`, usage errors), rewritten only with `-update-output-goldens`; a passing Java build with `[java.image]`, a test JDK, a lock written and a registry's 429 prints the Build line alone while `jk-results.md` and `-O jsonl` name each fact; `cmd/jk` refuses a write to a stream past the console and measures every hint and result note. `jk selective --tests` with no affected test says so on its chip (it printed a bare line, also under `-O jsonl`); a toolchain pin's "not installed yet" hint and `jk affected`'s cut-graph note fit 78 columns; the plan phase says "1 action", not "1 actions".
- A compile's graph facts (the Java pack's `jk:graph` report) are kept in a cache record of their own beside the compile's: the compile's record, a cache hit and a remote cache's download carry none, and the copies under `target/` (the report and the compile state's `graph-facts.jsonl`) are gone. The graph reads the facts from that record, from a remote cache only to answer a question or for a workspace that already has a graph; an incremental compile gets its last run's facts from jkd. The cache's daily cleanup no longer deletes the graph's stored pieces, and a large facts record is never cleaned as "heavy" after 12 hours (JK-DCG89, JK-FC1C5). Delete `~/.jk/cache` and each project's `target/` (old records and copies are not read).
- jkd keeps a workspace's graph only while it is graph-active: a graph question (`jk code`, the graph methods and MCP tools), a refactoring or an agent's MCP session used it in the last 14 days. Only then does a passing build refresh the graph and name what an edit left stale; any other build does no graph work at all, on CI or off it (the CI rule of JK-XVXM4 and the unasked first index after a small workspace's build are gone), and its `jk-results.md` says "Stale anchors not checked" and what starts a graph. `jk code status` shows whether the workspace is active and until when. A graph unused for 14 days, or whose project directory is gone, is deleted by the next cache cleanup (JK-8W9X2). Delete `~/.jk/graph` (old graphs carry no mark and would be deleted at the next cleanup anyway).
- What packs and the pipeline emit says who it is for (JK-KW2Z1). `jk build` no longer warns "built without image" or "built without native" (`jk image` and `jk native` build those), and what only the tests miss (`node`, `build.test-plugin-jars`) is said only when tests run. A note has a `kind`: `network` for a registry's rate limit (a terminal shows it when the run failed), `result` for jk lock's "wrote"/"up to date"; every other note, a lock another verb wrote included, is operational. A lane's one-line account (audit, guards, coverage) and a guard explain are `notice` (the verb's answer); a plugin's notice is `info`; a node package with no build script is `info` unless `[node] build` names one; a member no pack claims is a `core:unclaimed` warning, no longer a note. A pack payload's download is a live progress row in a job.

- Every verb, not only builds, prints by audience (JK-94Y0M). Its notes are one `  note:` hint form within 78 columns, and `-q` drops them (no more dim lectures, numbered lists or tips on stderr); a warning stays under `-q`, and `jk import`'s issues are now warnings. Under `-O jsonl` stdout holds only JSON records and stderr nothing: a failure is an `error` record (a usage error too), a warning a `warning`, a hint a `hint`, a diagnostic a `diagnostic`, any other line a `message`. Diagnostics of `jk deps`, `jk export` and `jk ide` render as a build's do, an info one under `-v`. Copy is shorter: `jk agents` says "Wired claude, codex (10 files)" and lists the files under `-v`, as `jk import` now does; a complete `jk code` answer's "Complete: …" line shows under `-v` (an incomplete one always; agents read it in the answer); `jk tasks`, `jk stats`, `jk flaky`, `jk cache usage`, `jk clean`, `jk wrapper`, `jk decide` and `jk daemon install-service` end with one short hint; `jk test`'s settle line says "Tests passed, served from cache"; template descriptions and `jk doctor`'s details are cut or wrapped to the line; `jk selective` outside git says to name the files with `--files`, not git's usage screen. `jk self update` and `jk pack install` end with their own line, not a Download line beside it, and the Download row no longer leaves an empty line under itself while it paints. A daemon that runs and refuses this jk (an elevated jkd on Windows) is said to refuse it, not to be "not answering" (JK-H8GRH).
- Downloads outside a build (the Java pack's first use in `jk new`, a pack host's JDK, `jk pack install`, `jk self update`, `jk toolchain install`) show one progress row with a bar and the terminal's progress (OSC 9;4) that settles to `✓ Download  java pack 0.71.2 102.4 MiB took 5.2s`; plain output prints a `jk:` milestone when one starts and when it ends, no longer a line every 25 %; `-q` and agents see none, `-O jsonl` gets a `download` record. The daemon reports them as `daemon/progress`, which replaces `daemon/note`. `jk new` names the agents it wired on one line (the files under `-v`), and its notes, `jk agents`' and `jk import`'s notice fit 78 columns (the full permission list stays in `.claude/settings.json` and docs/user/agents.md); paths of installed packs show under `-v` (JK-KJV3Y).
- A person sees errors, warnings, notices and a verb's result notes; info diagnostics (the test runtime chosen, classes kept apart as an earlier run found) and operational notes (`wrote jk-lock.toml` on a build, memory waits, downloads) show only under `-v`, and an info or notice is no longer painted as a yellow Warning. A failed run still names the registry that rate-limited the machine (network notes). `-O jsonl`, the details transcript and MCP keep every one, and `jk-results.md` gains a Notes section listing them. A test class that passed only when run apart from the suite's other test JVMs is now a warning (`java:test-run-apart`): the suite shares state its author should fix (JK-F452E).
- The Java pack host closes its idle Error Prone and processor loaders as soon as memory is wanted, not only 25 s after a build: when a test run's JVMs are short of the budget, when a waiting lease needs the room the busy host holds, and under memory pressure. jkd says so with `worker/trim`'s new `memoryWanted`, which `packsdk`'s `Trim` now receives (`Trim(ctx, params)`: update out-of-tree packs). On a roomy budget nothing changes and edits keep their speed; at `JK_MEMORY_BUDGET=4g` guava's test-again peak is 440–447 MiB against 478–558 and its next edit-and-test 0.3 s slower (JK-97DAQ).
- One pack host per pack, directory, toolchain home and launch serves every workspace of the daemon: at jk-examples' root a build starts one Java host where it started 140, the build after it takes 0.2 s where it took 1.6 s, and the first build peaks lower (4.6–6.2 GiB against 5.8–6.3); the one host stays warm at rest (about 450 MiB, where two planning hosts held 200). A host that dies mid-plan is planned on again once. The pack contract is `pack/3` (every request about a workspace names its `root`): rebuild out-of-tree packs; jkd forgets the per-workspace memory it learned for hosts and workers and learns it again (JK-FWEA7).
- At a group root the build right after the first is 1.7 s, no longer 4.5 s: refreshing `AGENTS.md` after a build and `project/info` start no pack host for what the workspace and the plan cache already know (JK-XHNTM), and only the job that downloads a pack host's runtime says "downloading" (JK-71W0D).

**Fixed.**
- The Go graph's exact pass reads a file that needs both a custom build tag and another platform (`//go:build bench && !linux` on Linux): its tag pass runs on the first platform that builds it. Such a file kept only syntactic facts, so an answer over the whole module was "mixed" and never complete.
- A cancelled job says who cancelled it: its outcome carries the cause (`job/cancel`, its client going away, the daemon's forced stop), and the agent report's headline names it (`CANCELLED build app · 87ms — the daemon was stopped`). A step the cancel stopped reads `cancelled after 47ms`, no longer `failed`. A refactoring whose check build was cancelled says so and that nothing says the edits are wrong, where it said "after the edits the build failed" with no compiler message (JK-FH7K2).
- A Maven import whose parent or BOM read stops advancing for the stall window (`JK_RESOLVE_TIMEOUT_MS`) has the request it waits on cancelled, not only its thread interrupted: the import ends at the window, naming the URL, rather than when the repository or the request's timeout gives up, and an abandoned request is not asked again.
- The cache cleanup that deletes unused graphs finishes a deletion an open file interrupted (Windows) at its next run, where it left a graph's state behind for good, and keeps a graph whose project directory it cannot read for another reason than its absence, saying so in jkd's log (JK-7YMHE).
- On Windows, jkd no longer runs as Administrator when jk starts it from an elevated terminal or an administrator's OpenSSH session: it runs with your unelevated token, its files are yours, and an unelevated jk uses the same daemon. A jkd you start elevated yourself is refused to unelevated jk (stop it from an elevated terminal with `jk daemon stop`). A home where an earlier elevated jk left files owned by Administrators is refused as such: stop jkd and delete `%USERPROFILE%\.jk\daemon` (or the whole `.jk`).
- A Java test JVM that runs out of heap is run again on a larger one even when closing its command channel fails of the same heap: it died of "Self-suppression not permitted", which jk did not read as a heap death (JK-GPVYB).

## 0.71.1

**Upgrading from 0.71.0.** This release cannot be reached by `jk self update` from 0.71.0 or
earlier: its signatures are in another format (below, "Changed"), and 0.71.0 refuses them. Before
1.0 jk keeps nothing of its earlier versions (`AGENTS.md`), so:
- Run the installer again (`curl -fsSL https://jumpkick.build/install.sh | sh`, or `irm
  https://jumpkick.build/install.ps1 | iex` on Windows).
- Delete `~/.jk` first: this jk reads nothing an earlier jk left in its home.
- Run `jk lock` in each project.
- Pin the starter guard packs at 0.71.1 in each project's `jk-guards.toml`
  (`cc.jumpkick.guards:<name>:0.71.1` in `[guards] extends`), then run `jk lock`: a pin at any
  other version is refused.
- Trust each plugin again by its jar's digest: `jk trust plugin sha256:<hex>`. A trust by name or
  group trusts nothing.

**Added.**
- **Verbs at a group root.** At a `jk.toml` with `[workspaces]`, `jk build`, `test`, `format`,
  `install`, `guard`, `lock`, `update`, `clean`, `explain` and the other build verbs run in every
  member, one job each, all at once on jkd's one scheduler under its memory and CPU admission, each
  member's output printed whole in the order `members` lists them, then one total. Members
  are independent: jk reads no order between them. The excluded members are named with their reasons, `-p <root profile>` adds them back,
  `-m` picks members by path or name. `jk run`, `dev`, `watch`, `publish` and `release` are refused
  there. jk-examples' 46 workspaces: 57–86 s from a fresh home with its package caches seeded (174–210 s one at a time), 3.3–3.7 s
  up to date after it (35 s) and 0.2–1.1 s after that (2.5–2.7 s), at twice the peak memory
  (5.8–8.0 GiB: many runtimes alive at once; `JK_MEMORY_BUDGET` narrows it for wall time;
  `e2e/BENCH.md`).

**Fixed.**
- **A Next.js build ran again on the build after the first.** `next build` writes `next-env.d.ts`
  beside the sources, which the node pack counted as an input; it no longer does.
- **A step waiting on memory a busy pack host held waited for the host's ten-minute idle-out.** The
  host asked to exit while it served a request ignored the ask; it now exits as soon as its last
  request ends, and the waiting step runs then.
- **A group root's first build from an empty home never finished.** One workspace's JDK catalog ask
  waited, under the catalog's lock, for its pack host to get memory that the other workspaces'
  hosts held while they waited on that lock. A host now starts before the lock is taken, and a
  host asked to exit while it was starting exits once its first request ends.
- **A group root's build under a small memory budget stopped for good.** With `JK_MEMORY_BUDGET=4g`
  (an 8 GiB machine's default) jk-examples' first root build waited forever: a step's processes
  waited in line behind leases that waited for the host or worker that step held. A lease that a
  held host or worker waits for now goes first, and never waits for room that only the line frees.
- **`jk code query` finds code by the words a person uses again.** It matched a question's words
  only against whole symbol names and walked one hop, so it named the answer for 5 of jk-examples'
  10 agent-graph questions. It now ranks declarations by the words of their names (`WEEKEND_PERCENT`
  has weekend), doc summaries, annotations and paths, weighted by rarity, reads the project's
  `[graph.aliases]`, takes no test source as a seed unless the question is about tests, and walks
  three hops (10 of 10). `jk code read <Type>` no longer prints the type's constructor twice.
- **`jk code query` is as fast as before it learned to rank by words** (on this repository: the first
  question after a restart 2.8–3.2 s → 0.65–0.71 s, the first after an edit 1.6–1.8 s → 0.12–0.37 s,
  later ones 150–280 → 84–103 ms, against 0.62–0.91 s, 0.11–0.19 s and 83–97 ms before; jkd at
  rest 210–227 → 148–158 MiB): the word index is built once per graph, kept beside the snapshot
  (`search-*.bin`, rebuilt when missing or unreadable) and laid over per edit, scoring runs on every
  core, and the answer's walk reads the graph's indices.
- **MCP's `build`, `test` and `publish` at a `[workspaces]` group root refuse, naming the members**
  (and the excluded ones with their reasons) to call them with; they answered "FAIL build" and
  "no run record".
- **A Java build saw no `jk.toml` edit that kept the file's size and put its modification time back**
  (version 1.2.3 → 1.2.4, then `touch -r`) once the file was older than 2 s: the Java pack now stamps
  manifests and locks by change time and inode (Linux, macOS) or by content (Windows).
- **A build with tests failed to plan on Windows when the environment held a variable whose name
  has a space** (`IntelliJ IDEA`, which JetBrains' installer sets): "env ... is not a variable
  name". An action may now key and receive any variable a platform's environment holds; only `=`,
  NUL, a line break or a leading space make a name jk refuses.
- **A jkd started by a client that lost the race to another client's daemon could keep running**,
  and serve the home once the winner stopped. The client now stops and reaps a daemon it started
  that is not the one that answered.
- **A 401 or 403 named no reason when jk had refused the stored login** (other users may read the
  file): it said there was no login. It now names the file and why it was not used.
- **A Java pack JVM launched while memory was short could die of heap and start again.** It was
  sized by the memory free at launch, under what jkd remembered it needs, and a JVM shared by
  several workspaces was remembered only by the one that started it. It now starts at its
  remembered need (still within the pool's budget), and every workspace it served remembers it.
- **The Java pack host held its last compile at rest when the project uses Error Prone** (0.71.0):
  Error Prone's static caches, alive with its warm classes, kept the compile's trees and symbols
  (guava's session: host at rest 874–884 → 398–440 MiB, gson's 501–515 → 436–437 MiB; walls level).
  A compile's caches are now emptied when it hands its processor loader back.
- **A code question with `--no-fresh` right after an edit could find no sites** when the edited
  file's parse stopped early or the edit left a syntax error: the declarations the parse lost took
  the other files' compiler facts with them. They are kept until the file's facts are fresh, and
  a file with a syntax error counts as partially read.
- **A second `jk build` of a Go module with nothing changed went back through go**, and go ran
  again every package whose own check had moved (tests that read the repository root see `.git`
  change under `git status`): 52–69 s on macOS and WSL, 153 s to 8 min on Windows for this repository.
  A test step in which every package passed is now kept whether go ran the tests or answered them
  from its cache, so the second build replays it: 0.14–0.76 s on all five test systems
  (`e2e/BENCH.md`, "A second build with nothing changed").
- **A JDK the client's `JAVA_HOME` alone named could not run the action planned on it**
  ("toolchain:jdk:… is not bound to an install" for xxl-job's javadoc): an action's toolchain now
  resolves with the job's environment, and the install a pack host was started on resolves by its
  name.
- **A Java member's tests ran on a JDK that could not load their class path** (analysis-ik:
  `java = 17`, Lucene built for 21, `UnsupportedClassVersionError`): a jar on the test class path
  built for a newer Java now raises the tests' JDK to its line, and the plan names the jar.
- **The Java pack kept a Maven-repository file's digest across a same-size rewrite with its
  modification time put back**: it stamps the file by change time and inode, or by content on
  Windows.
- **On Windows the Java pack kept a `[java.plugins]` jar's hash across a same-size swap with its
  modification time put back**, the hash trust is checked against: the jar is stamped by content
  there.
- **The build after a fresh home's first asked the Java pack's hosts again** for most of a group
  root's workspaces (7.3–9.1 s at jk-examples' root): the library registry fetched partway through,
  package copies the store hard-linked and the suite records a test run writes each dropped saved
  plans that had not changed. The registry is now an input only of the reads that used it, a
  package copy is held by its digest, and a suite's plan reads only what it plans from: 3.3–3.7 s,
  four workspaces with a real change of their own asked again (`e2e/BENCH.md`).
- **A group's first build from a fresh home could refuse a member's short library name**
  ("unknown library `testng`", 1 in 19 at jk-examples' root): a member read while another
  member's host fetched the library registry found the copy fresh, fetched nothing and gave up.
  A refused read, and `jk deps add`, now look again whenever a copy is on disk.
- **A group's first build could fail a Spring Boot member at planning** with "jk-lock.toml has no
  [[tool]] row for …spring-boot-loader… run jk lock" (2 in 37 at jk-examples' root): two
  workspaces with the same lock wrote the Java pack's copy of it at once, and a plain replace
  removes the file before its rename, so the other host read no lock. It is replaced atomically.
- **A Node member's build and test scripts could run at once in its directory**, and SvelteKit's
  type sync in one deleted `.svelte-kit/types` files the other's `svelte-check` was reading
  ("Cannot find module './$types'", 1 in 37 at jk-examples' root). A member's install, build and
  test now run one at a time; members still run at once.

**Changed.**
- **The installers verify a release with `ssh-keygen`, not OpenSSL.** `LATEST.sig` and
  `SHA256SUMS.sig` are SSH signatures (ed25519, namespace `jk-release`) by the same release key.
  macOS needs nothing from Homebrew, and Windows needs no Git install when the OpenSSH Client
  feature is on. `jk` checks the same signatures itself and refuses a raw ed25519 signature, which
  is why 0.71.0 cannot update to this release.
- **`jk new` and `jk import` write jk's `jk.toml` format directly, and jk ships no manifest rewriter**
  (`packs/java/bin/jk-manifest-rewrite` is gone). A `jk.toml` still in the Java-only jk's flat form
  is refused: run `jk import` again on its `pom.xml` or `build.gradle*`, or move its keys under
  `[java]` by hand (`docs/manifest.md`).
- **The first code question on a Java tree answers sooner.** A graph built on disk builds four
  segments at a time: on jk's own Java tree the first answer 8.2–8.4 → 6.7–6.8 s and everything
  exact 37.5–37.8 → 33.6–34.7 s, jkd's peak level (`e2e/BENCH.md`, four alternated pairs). A new
  graph's warm-up no longer reads the whole mapped base: at most 106 MiB of its file pages for
  20 ms against 139–140 MiB for 170–180 ms.
- **`jk agents` leaves a `Bash(jk *)` rule in a Claude Code settings file alone**: it is the user's
  rule, not one jk removes.
- **The library catalog that ships with the Java pack wins over the fetched registry** for a
  short name both hold; the registry only adds names. A plan that met no unknown name does not
  depend on the registry.

**Removed.** Before 1.0 jk keeps no compatibility with its own earlier versions (`AGENTS.md`).
- **`jk migrate`, and every reader of the Java-only jk's manifests and locks.** Run `jk lock` where
  the lock was written by the Java-only jk.
- **`jk storage --remove-old` and the handling of an earlier jk's home.** Delete `~/.jk`.
- **Starter guard packs pinned at an earlier version are refused.** Pin them at this version in
  `jk-guards.toml`, then run `jk lock`.
- **The earlier client's words:** `jk engine` (use `jk daemon`), `jk inspect` (`jk tasks inspect`),
  `--rebuild` (`--redo`), `jk jdk del` (`jk jdk uninstall`), `jk new --no-module` (`--no-member`),
  and every hidden option alias.
- **The pack contract is `pack/2` and required.** A Java pack built before this is refused.
- **Plugin trust by name or group.** Add each plugin again with `jk trust plugin sha256:<hex>`.
- **A lock of the Java-only jk at a workspace root is no longer read by the Java pack.** With it
  went first-party worker jars for tests and the fat jar's SBOM.
- **"engine" for the daemon.** The HTTP header is `X-Jk-Daemon-Epoch` and its 409 body
  `daemon-epoch-mismatch`; the MCP `skill` tool's topic is `daemon` (no `engine`). Reload open
  dashboard tabs.

**Known gaps.**
- **At a group root the build right after a first build takes 3.3–3.7 s** at jk-examples' root,
  not the 0.2–1.1 s of the builds after it: four workspaces plan again for a change of their own
  and each starts a pack host again.
- **Over MCP a group root runs nothing**: the build, test and publish tools refuse there, naming
  the members to call them with.
- **With Error Prone, the Java pack host holds 10–15 % more at rest than before 0.71.0** for about 25 s
  after a build (guava 398–440 MiB against 340–389, gson 436–437 against 390–399; guava's test run
  after an edit peaks about 300 MiB higher): the warm plugin classes that keep edits fast, given
  back when the host's idle loaders close.

## 0.71.0

**Upgrading from 0.70.2.** `jk self update`; with Homebrew or Scoop, `brew upgrade jk` or `scoop
update jk` once the tap and the bucket have 0.71.0: a release does not push them itself, they follow
by hand after the release is verified, so they can be a little behind `jk self update`. The update
fetches the Java pack's 0.71.0 files if the home used the pack, keeping 0.70.2's for `jk self
rollback`. Projects pinned at an earlier release's starter guard packs keep their pins: `jk guard`
and `jk lock` pass with `jk-guards.toml` untouched, and `jk-lock.toml` too unless it holds rows
keyed by the jk version (a Quarkus project's two tool rows are written again by each release's
`jk lock`); this release's starter packs are 0.70.2's, byte for byte. Two things to know:
- **A Java build that resolves compiles while it downloads** (below, "Changed"). It is on by
  default; a jkd started with `JK_EARLY=0` in its environment does what 0.70.2 did. A build over an
  unchanged lock (every warm and no-op build) is unchanged.
- **Lint stays where 0.70.2 put it.** `[java.lint]`, whether written by hand or by `jk import`,
  runs under `jk guard` and `jk test -g`; `jk build`, `jk test`, `jk install` and `jk publish` do
  not lint unless the table says `run-on = "build"`. Nothing about it changed in this release.

**Fixed.**
- **A job could outlive the jk that started it.** When the client's connection closed, the job's
  cancel could be lost on a loaded machine, and the job ran on with no one watching: a `jk dev`
  session whose client was killed kept its application and sidecars running (0.70.2's known issue).
  A closed connection now cancels every job it submitted and did not detach.
- **`jk dev` said ready when another program held the port.** With the application's port already
  taken, the session reported ready on the other program's answer, and the application then exited
  on "address already in use". Before each start the port is checked; a holder is named with its
  pid and command (`port 8080 is already taken by pid 4242 (node server.js) on 127.0.0.1`) and its
  answers never make the session ready; an application that exits before it is ready is reported
  with its last lines (`docs/user/dev.md`).
- **Tests that plug into the JUnit launcher died.** A test class path that registers a launcher
  service (a `TestExecutionListener` in `META-INF/services` of the test resources, a fixture or a
  sibling jar) failed with `NoClassDefFoundError: org/junit/platform/launcher/TestExecutionListener`:
  the launcher jk adds loaded below the tests. Such tests now load the launcher with them, as
  Surefire and the Java-only jk do.
- **A test JVM's death by memory was misread.** A JVM that ran out of heap without leaving jk's
  mark failed the step instead of being given more heap; a JVM that ran out of Metaspace was given
  more heap up to four times, which cannot help. Each death is now read from HotSpot's report and
  the JVM's own last lines as well: heap is retried with more, and Metaspace, direct buffer memory,
  native threads and an oversized array are named, with what to raise, and not retried.
- **A Node install over an existing `node_modules` was refused** ("a link (or not a directory)")
  whenever the install had to run again: a new jk home, or a changed `package.json` or lock. It now
  runs over it.
- **`jk code rename` was refused** ("has no exact facts") when a Java file outside every source root
  of its member, such as a guard's source, spelled the name. Such a file is matched by name now.
  A rename right after an edit to a Kotlin file of a mixed Java and Kotlin member could also start
  from facts older than the edit; it now waits for that file's compile.
- **The daemon's housekeeping could run twice at once**, and the second pass then no longer stepped
  aside when a build started. One pass runs at a time.
- **A Scala member compiled again with nothing changed.** The Scala compiler's jars, which key every
  compile of a member with Scala sources, were listed in one order when jk resolved them and in
  another when it found them in its store, so a build that resolved them afresh (its store's copy
  gone) after one that found them, or the other way round, compiled each such member again. With
  this release's early compiles it could also happen on the build right after a project's first
  resolve. The jars are listed in one order now.

**Changed.**
- **Early compiles.** On a Java build that resolves online (no `jk-lock.toml` yet, or a `jk.toml`
  the lock no longer matches), a member's main sources compile as soon as its compile class path is
  decided, while the rest of the resolve is still downloading, and the build takes those results
  over under their own keys. A member with declared annotation processors, variants or a build
  plugin waits for the resolve as before; `jk lock`, `--offline`, `jk format` and `jk audit` start
  nothing early. assertj's first build in a fresh home, three alternated pairs: 21.99–24.27 →
  14.52–17.52 s, locks identical. The cost is memory: the Java pack's JVM peaked higher on few CPUs
  (median 663 → 698 MiB) (`e2e/BENCH.md`, "Branch `early-build`").
- **Cold resolves are faster.** Kotlin's and Scala's compilers are fetched as the resolve starts
  instead of at their member's turn, and up to four members' graphs are solved at once (answers,
  diagnostics and lock sections in member order as before). assertj from a fresh home, its
  resolve: 12.6–14.5 → 11.3–11.9 s from the first, a median 11.98 → 11.27 s from the second; locks
  byte-identical (`e2e/BENCH.md`, "Branch `tool-resolve`", "Branch `member-solves`").
- **The Java pack's compiles use less CPU.** javac's plugins (Error Prone, NullAway) load through
  the pooled processor loader instead of a new one per compile, and the pack's JVM runs four JIT
  compiler threads. On jk's own Java tree a cold build 35.6–36.6 → 31.1–31.6 s with 38 % less CPU,
  an ABI edit 10.5 → 8.2–8.5 s. The cost: on 6 CPUs that edit's peak memory rose (median 1,134 →
  1,247 MiB), released when the daemon settles (`e2e/BENCH.md`, "Branch `jit-cpu`", "Branch
  `jit-peaks`").
- **The build scheduler starts the longest chain first and leaves it room.** Among steps ready
  at once, the one with the longest chain of work still behind it (by the times jkd remembers) is
  admitted first, and while a chain far longer than the rest runs, steps off it leave it part of
  the slots. assertj's `jk test`, five alternated pairs: a median 34.99 → 32.64 s with a warm
  store and 33.99 → 32.06 s with a cold one, faster in every pair; jk's own tree, commons-text and
  the edit loops level (`e2e/BENCH.md`, "sched-validate").
- **At most two idle Java pack JVMs across workspaces.** A daemon that built many workspaces in turn
  kept one JVM per workspace until each idled out (ten minutes). It now keeps two idle ones of a
  pack, shutting down the least recently used past that (`JK_PACK_IDLE_HOSTS` in jkd's environment
  sets the number; 0 for no bound). Eight small workspaces built in turn: 8 JVMs (1,532 MiB) → 2–3
  (at most 490 MiB). A workspace whose JVM was shut down starts one again (a no-op build 554 ms
  against 19 ms). `jk daemon status` lists every running pack JVM with its workspace and resident
  memory, and says what holds leased memory past the budget.
- **jkd holds less memory with a code graph.** The graph's mapped files are held to a budget while
  it is worked on, a merge of its segments reads them in order, a new graph is scanned once instead
  of three times, and the linker keeps fewer strings and tables (`e2e/BENCH.md`, branches
  `graph-mem`, `linker-live`, `warm-once`, `seg-merge`). The background compile of test sources
  after a first index starts when the first question ends, without waiting for idle time.
- **Smaller things.** A jar confirmed from the Maven local repository keeps its checksum, so the next
  process does not read its `.sha1` again (the first `jk format --check` after a restart 0.4–1.2 s
  faster on jk's tree); `-O jsonl` with many test cases holds less (jkd's peak 86–92 → 73–74 MiB at
  200,000 cases).

## 0.70.2

**Upgrading from 0.70.1.** `jk self update`. Projects made or migrated by 0.70.0 or 0.70.1 keep
their starter guard pins (`cc.jumpkick.guards:<name>:0.70.1` in `jk-guards.toml`): this release
answers them from a checked record of what each release shipped, and `jk guard` passes with nothing
to edit. The update fetches the Java pack's 0.70.2 files if the home used the pack, keeping 0.70.1's
for `jk self rollback`. Three things to know before you start:
- **Lint moved to `jk guard`.** `jk build` and `jk test` no longer run Checkstyle, PMD, SpotBugs or
  detekt; `jk guard` and `jk test -g` do, and a finding fails the guard, not the build (below).
- **Your lock may change at the next `jk lock`** (or the next build after a `jk.toml` edit): `jk
  lock` now hands the solver what the Java-only jk's lock did (below, "Locks"). A build over an
  unchanged manifest reads the lock and does not move it.
- **If you write a jk plugin:** the plugin SDK POMs published for 0.70.0 and 0.70.1 lost their
  dependency on `cc.jumpkick:jk-host`, so a plugin naming only `jk-plugin-sdk` failed its tests
  with `NoClassDefFoundError: cc/jumpkick/host/Log`. On SDK 0.70.0 or 0.70.1, declare
  `cc.jumpkick:jk-host` at the same version yourself; SDK 0.70.2's POM carries it again.

**Fixed.**
- **Windows: a path naming a network share made jkd connect to that host.** On 0.70.0 and 0.70.1,
  on Windows only, a path argument such as `\\host\share\x` was opened before it was refused (or,
  as the first `dir` of an MCP session, was taken as the workspace), so jkd connected to that host
  over SMB, offering it the user's credentials. It could be reached through an MCP tool's `dir` or
  path arguments, the dashboard's HTTP routes (with its token), and `-C`/`-D` of a jk an agent
  started. A share, a device or a `\\?\` path is now refused before anything opens it, unless
  `[agent] roots` names a root on that same share or `[agent] confine = false`; a drive letter
  mapped to a share works as any drive. If you run agents with jk on Windows, update
  (`SECURITY.md`).
- **`jk lock` after an update broke `jk guard`.** On 0.70.1 a project pinned at an earlier release's
  starter guard pack lost the pack's row at `jk lock` ("is not in any repository the project
  reads"), and `jk guard` then refused the project, asking for `jk lock` again. `jk lock` now keeps
  a guard pin whose jar the store holds; a guard pack that cannot be pinned is an error naming it
  and where it was looked for, and the lock is left as it was. A lock that would differ only in its
  `generated-by` line is left alone, so `jk lock` after `jk self update` is no diff.
- **The plugin SDK's POM** keeps its compile dependency on `jk-host` (above); the release build
  refuses a POM without it or with a coordinate declared twice.
- **Quarkus' conditional dependencies were never locked.** `quarkus-rest-kotlin` (with
  `quarkus-rest` and `quarkus-kotlin`) and `quarkus-vertx-kotlin` were neither locked nor shipped,
  so a Kotlin Quarkus application failed to start (`ApplicationCoroutineScope`). A lock an earlier
  release wrote gains the rows at the next build.
- **What `jk lock` hands the solver.** `[java.resolve]` policies were not honoured (`platform =
  "floor"`, `unmapped = "strict"`, and `pom-repositories = "ignore"`, which let a POM's own
  repository serve a package); a workspace root's `[java.repositories]` and `[java.resolve]` did not
  reach its members; with a BOM managing the Kotlin family (Spring Boot's), `kotlin-reflect` and its
  kin took the BOM's version instead of the compiler's; a `kotlin` below the floor or given as two
  parts (`"2.4"`) was not raised to the floor; `jk update` could move a version down from the lock
  it replaced. Each now locks as the Java-only jk 0.60 did (`e2e/BENCH.md`, "What jk lock hands its
  solver").
- **A job's `build.packs` over HTTP** took any key: the Go pack's `testFlags` could write a coverage
  profile outside every workspace. A key is now taken only when its pack declares it; anything else
  is a 400 naming the key (`SECURITY.md`).
- **The dashboard's routes stay in the workspaces jkd serves.** On 0.70.1 a holder of the HTTP
  token could read another project, run a sibling's tests, have the audit write its VEX file anywhere
  and cancel every job. Every path an HTTP route takes must now lie in a workspace the daemon opened
  or keeps runs of, or in `[agent] roots`; anything else is a 403. An HTTP request's
  `build.audit.source` is dropped, like its `env` (`SECURITY.md`).
- **A member did not take the workspace root's profiles and suites.** `jk test -p ci` was refused in
  a member that declared no profile of its own. A member now takes the root's profiles, test suites,
  `[publish]`, image registry facts and `[env] scope` by the Java-only jk's rules
  (`docs/user/java/migrating.md`, "What a member takes from the workspace root").
- **Build-logic scripts added or removed did not replan.** A script added, removed, edited or made
  executable in a member's or the root's `.jk/scripts` (or a `[java.build] logic` directory) ran
  from, or failed on, a stale cached plan. Each now replans.
- **A plugin's provided jars reached javac only.** kotlinc, groovyc and KSP now compile against them
  too (an IntelliJ Platform plugin written in Kotlin or Groovy failed with unresolved references),
  and a changed provided jar compiles the Kotlin or Groovy again.
- **Three messages said what is not so.** `jk code query`'s hint named `jk graph neighbors`, which
  this jk does not have; it names `jk code usages <Type.method>` now, and a test holds every hint, MCP
  text, the guide `jk agents` writes and `docs/user` to the command table. `[java.deny]` made `jk
  build`, `jk guard` and `jk publish` warn "built without deny": the policy is checked by `jk deny`,
  as under the Java-only jk, never by a build, and the warning is gone. A Quarkus build told you to
  add `com.aayushatharva.brotli4j:native-linux-x86_64` to `[dependencies]`, which would pin a Linux
  jar on every platform; it now says the artifact is optional and platform-specific, that the
  application goes without Brotli HTTP compression, and not to add it.

**Changed.**
- **Lint runs under `jk guard`, not `jk build`.** `[java.lint]` (Checkstyle, PMD, SpotBugs, detekt)
  runs under `jk guard` and `jk test -g`, cached like any step. `jk build`, `jk test`, `jk install`
  and `jk publish` do not lint. `[java.lint] run-on = "build"` puts the tools back in every verb that
  builds the jar, under the same cache keys (`docs/user/java/migrating.md`, "Lint runs under `jk
  guard`").
- **`jk build -S` does not compile test sources.** Unchanged behaviour, now documented: a change that
  breaks test code shows at the next `jk test` or plain `jk build`.
- **Locks.** At the next `jk lock` (or build after a `jk.toml` edit), a lock written by 0.70.0 or
  0.70.1 may change: the `kotlin` or `scala` field is recorded where the language is declared; a
  Kotlin family a BOM manages moves to the compiler's version (`kotlin-reflect` 1.9.25 to 2.4.21
  under Spring Boot 3.5); a `kotlin` below the floor or in two parts moves the standard library to
  the floor (2.4.10); a member declaring `[java.resolve]` gets its policy's versions, or the conflict
  it asks for; a workspace member gains the root's repositories and `[java.resolve]`; a Quarkus
  project gains its conditional dependencies. On jk-examples' kotlin-cli, the lock `jk migrate`
  wrote gained one line per member, `kotlin = "2.4.21"`, and nothing moved.
- **An HTTP request cannot add a workspace.** Your jk (any command in the workspace) or an agent's
  session opens one; a dashboard or API request naming another directory is refused.
  `[agent] confine = false` lifts this.
- **A guard pack that cannot be pinned is an error**, naming the pack and where it was looked for,
  instead of a warning and a dropped row.
- **Templates ship in the Java pack.** Every template `jk new` offers is in the pack, versioned with
  the release and available offline. The clone of `JumpKickOSS/jk-templates` on first use is retired
  (`[templates] official` defaults to none; a configured catalogue and `[templates.sources]` still
  work), and a clone an earlier release left in the store is not listed.
- **Guard results and suites that start a program are cached.** A repeat `jk guard` or `jk test -g`
  with nothing changed runs no guard worker (on jk-examples' hotel-reservations, `jk test -g` 0.08 s
  against 0.27-0.31 s). A suite whose tests start a program is keyed on that program's file and on
  the whole environment, instead of never being cached; a program named by a relative path stays
  uncached, with a note.
- **`jk migrate --dry-run` previews the lock.** It runs the migration on a scratch copy under the jk
  home and prints the lock report (rows kept, moved, added, left out; members refused) as the real
  run would, writing nothing in the workspace. It therefore starts the daemon and may download
  packages. It also prints the rewriters' notes, and the old lock's `[jdk]` is named with the
  `jk toolchain` pin that keeps it.
- **`jk storage --remove-old`.** `jk storage` lists what jk 0.60 left in the home (`lib/jk-engine`,
  `cache/sha256`, `cache/actions.jk-0.60`) with sizes and an old engine still running from it;
  `--remove-old` stops that engine and removes them (at a terminal, `jk storage` asks).

**Known.**
- **A `jk dev` session whose client is killed can leave its processes running.** Seen once in CI:
  the application and its sidecars were alive a minute after the client went away. Not reproduced
  in 60 local tries under load; 0.70.0 and 0.70.1 very likely have it too. This release logs what
  is needed to find it. If it happens, the processes have to be ended by hand.

## 0.70.1

**Upgrading from 0.70.0.** `jk self update`. A project that jk 0.70.0 made (`jk new`) or migrated
pins its starter guard packs at 0.70.0 (`cc.jumpkick.guards:<name>:0.70.0` in `jk-guards.toml`),
which were published only inside 0.70.0's Java pack; this release ships the same rules and answers
those pins with them, digest for digest, so `jk guard` passes with nothing to edit (without that,
it refused them as "not in any repository the project reads"). The update fetches the Java pack's
0.70.1 files if the home used the pack, keeping 0.70.0's for `jk self rollback`. The first Java
build after it compiles and tests again: the Java pack's action keys name its version.

**Fixed.**
- **A Go module whose `go` line is older than 1.24 failed to build when no newer Go was installed.**
  jk downloaded the line's last patch (Go 1.23.12 for `go 1.23`) and its build step stopped with
  `flag provided but not defined: -json` (`go build -json` is new in Go 1.24). A `go` line is a
  minimum, so jk now downloads a current Go (the line's newest patch while the Go project still
  supports the line, else the newest stable release) and never binds a Go older than 1.24, the
  oldest its Go harness drives. A local Go that satisfies the line but is older than 1.24 is passed
  over for a download; offline, or with an exact `[go] version` below 1.24, jk refuses before
  running anything and says what it needs (`docs/user/workbench.md`, "Which Go builds a module").
- **`jk lock` said "up to date" over a lock missing a pin `jk build` needs, and the build sent the
  user back to `jk lock`.** A lock whose `[[plugin]]` row for a Kotlin compiler plugin (or a
  compiler's closure, a jar of it, a step's tool such as protoc, a guard pack, a third-party
  plugin, an annotation processor's row) had been deleted, or that a pre-release jk wrote without
  it, passed `jk lock` and `jk lock -F` untouched, because the lock is checked against the
  manifests only; `jk build` then failed with "not pinned by digest … run `jk lock`". `jk lock` now
  always completes the lock, keeping every version and digest it holds and adding each missing pin,
  and `jk lock -F` asks the harness again instead of a remembered answer.
- **`jk import settings.gradle.kts` (or `settings.gradle`) was refused** with "no pack imports
  settings.gradle.kts". The Java-only jk imported a multi-project Gradle build from its settings
  file; jk imports it again, the same as from the build script beside it, and a directory with
  only a settings file is found without naming it.
- **An Android project locked by jk 0.60 or earlier sent the user round after `jk migrate`**: the
  old lock was kept, so `jk build` said to run `jk migrate`, `jk migrate` said to run `jk lock`,
  and `jk lock` refused Android. When every member of a workspace is refused (Android is not built
  by this release), converting the old lock now replaces it with this jk's, which pins nothing of
  theirs (version control keeps the old one), and every verb gives the refusal. A failure to
  resolve (offline, a conflict) still keeps the old lock.
- **`jk gradle` and `jk mvn` wrote the account's `~/.gradle` and `~/.m2` under a private `HOME`**:
  a JVM takes its home from the account, not from `HOME`. They now run with
  `GRADLE_USER_HOME=$HOME/.gradle` and Maven's `user.home` set to `$HOME` (`MAVEN_OPTS`), unless
  you set `GRADLE_USER_HOME` or `MAVEN_OPTS` yourself; with an ordinary `HOME` nothing changes. The
  Gradle and Maven builds of a source dependency follow the same home.
- **A Go package added in a directory that held no Go file was missed until the engine
  restarted.** The first Go file written in an existing directory without one (a `tools/` or
  `docs/` folder, a test's output directory, at any depth) moves only that directory, which the
  engine's remembered `go list` answer did not watch: `jk test -S` of the new package answered "No
  tests to run", `jk build` did not install a new command there, and `jk run` could not start it.
  A plain `jk test` or `jk build` still ran the new package's tests, since go test lists the
  module itself. The engine now watches every directory of the module that Go looks in, and
  checks again a directory changed within the file system's timestamp step of being stamped.

## 0.70.0

The first release of the Go JumpKick: the client `jk`, the daemon `jkd` and the `GOCACHEPROG`
helper, static binaries for Linux, macOS and Windows on amd64 and arm64. It replaces the Java-only
jk (0.60 and earlier, now `JumpKickOSS/jk-java`).

```
curl -fsSL https://jumpkick.build/install.sh | sh                   # Linux, macOS
curl -fsSL https://jumpkick.build/install.sh | sh -s -- --with-java # the same, the Java pack now
irm https://jumpkick.build/install.ps1 | iex                        # Windows
```

**What it is.** A workbench for coding agents and the people who direct them: one daemon that
builds, tests and answers questions about the code, through the CLI, an MCP server, a dashboard
and an HTTP API. Languages in this release: Java, Kotlin and Groovy through JumpKick Java (jk's own
build: action cache, incremental compiles, test selection, toolchains, packaging, publish), and Go
at intercept depth (`go build` and `go test` stay the truth; jk shares their cache and reads their
results). A repository with a `go.mod` needs no `jk.toml`.

**What replaces what.**
- The installers replace the Java jk's binary in the same home: `~/.jk` is reused in place (its
  store and trust lists are read; its old action records are set aside once, nothing is deleted).
  The Java jk does not update itself into this release; run the installer.
- **Your projects need `jk migrate`, once, and it is one way.** This jk refuses a `jk.toml` or
  `jk-lock.toml` written for jk 0.60 and earlier, naming `jk migrate`. `jk migrate --dry-run` shows
  the plan; `jk migrate` rewrites the manifests (a language's settings under `[java]`), moves the
  starter guard packs to 0.70.0 and converts the lock keeping every version and digest it pins.
  jk 0.60 and earlier cannot build the result: a team moves together, or keeps the migration on a
  branch. `docs/user/java/migrating.md`.
- **The first build after upgrading is cold.** Every action key changed once in this release (an
  action's key now covers where its outputs go), so nothing cached by an earlier build is reused.
- **The Java pack is fetched on first use.** The archives carry `jk`, `jkd` and the pack's small
  stub (25–29 MB); the Java pack's jars (107 MB, the same for every platform) are their own archive,
  fetched and checked against the digest the signed release pins the first time a Java project
  needs them, into `~/.jk/pack-payloads`. A Go-only user never downloads them. `jk pack install
  java` fetches them ahead (CI images, a machine about to go offline); `jk pack install java --from
  <file>` installs a copy on a machine without the network; `jk pack list` says where each pack is.
- **No JDK needed beforehand.** The Java pack's host runs on JDK 25 or newer. When none is on
  the machine, the first Java command downloads Eclipse Temurin 25 for the platform (115–135 MiB,
  from Adoptium's GitHub releases), checks it against the digest this release pins and installs it
  into `~/.jk/toolchains/jdk/`, saying what, from where and how large. `toolchain-download = false`
  (or `JK_TOOLCHAIN_DOWNLOAD=0`) and offline runs refuse, naming `jk toolchain install jdk 25`, which
  works with no JDK present. Windows on arm64 has no pinned build: install a JDK 25 there.
- The plugin SDK (`cc.jumpkick:jk-plugin-sdk` and `cc.jumpkick:jk-host`) is published at 0.70.0 on
  `https://jumpkick.build/repo/`, the version of the binary and the pack. A plugin built against
  SDK X runs on every jk at or above X within the same major version: it forks on its own SDK, which
  the consumer's lock pins (`docs/design/release.md`, "The plugin SDK").

**What works** (each proven by a test through the real binaries; `docs/plan.md`, Status):
- Build, test, run, history, results, details, flaky and slowest, with one scheduler and one
  content-addressed cache across Java and Go in the same workspace.
- The code graph: exact facts from javac, kotlinc, groovyc and `go/packages`, references bound
  across Java, Kotlin and Groovy; outline, usages, find and impact; every answer states its tier and
  what it could not read.
- Rename, proven by re-checking the edited code; anchors for environment and configuration.
- MCP for agent hosts (`jk agents`), the dashboard with its assets in the binary.
- Dependency editing (`add`, `remove`, `lock`, `update`, `outdated`, `why`, `deps`), `install`,
  `publish` with GPG signatures, `native`, `format`, `guard`, `audit`, `deny`, SBOMs, IDE sync (BSP,
  IntelliJ, VS Code); Quarkus, JavaFX, Grails and IntelliJ Platform plugins. Many of these are partial
  against the Java-only jk's options; `docs/parity.md` says which, row by row.
- `jk self update` and `jk self rollback`, verified against the release key; a stale or replayed
  release index and a tampered archive are refused.
- A workspace is one directory however it is reached: through a link (macOS's `/var`, where its
  temporary directory is) and by its real path it is one daemon entry, one pack host and one graph,
  named by its real path in what the daemon answers.
- A JDK (any toolchain) that only the caller's shell names, by `JAVA_HOME` say, is the one `jk
  toolchain list`, `home`, `install` ("installed already"), `pin` and the shell hook see, as the
  build that ran on it did; and the jobs the daemon starts on its own (the code graph's compile
  before an answer, MCP and HTTP jobs) take the install an earlier build bound before they would
  download one, and say so in the daemon's log when they do download. Before, on a Mac whose only
  JDK was named by `JAVA_HOME`, `jk jdk` said no toolchain was found and every graph refresh
  downloaded a JDK into `~/.jk` (300 MB, 5 s).
- `jk ide` keeps the Java host running from reading the members to asking for their model: a sync
  that laid packages down for longer than the host's idle time failed with "member … was not read".
- On Windows, what POSIX refuses by mode is refused by ACL: a trust list (or its directory) another
  principal may write, a login file another principal may read, a daemon directory open to anyone
  else; the refusal names the file, the principal and the `icacls` command that fixes it. The state
  directory jk writes trust lists into is owner-only, so a home outside the profile does not inherit
  `C:\`'s `Authenticated Users: Modify`.
- The Java pack never reads the plugin trust list itself: jkd checks it (by mode, or by ACL on
  Windows, through the file it then reads) and hands the pack its entries, so one check covers
  every platform.
- `jk import` of a Maven build that folds in a profile activated by a `<jdk>` range holds the tests
  to that range (`[java.test] jdk = { version = "17", through = "21", required = true }`) and says
  which profile caused it and how to lift it: commons-text's tests on a machine with only JDK 25 run
  on a JDK 17–21 that jk downloads (`toolchain-download = false` refuses, naming the range and the
  command), not on 25, where 4 of them failed. Profiles that reach nothing the tests run on (a
  build tool's version, compiler arguments) hold them to nothing.
- A red suite run again with nothing changed runs only its failing classes, also when the suite is
  split over several test JVMs, and a narrowed run keeps the suite's split and class walls for the
  next full run. Before, the second run of commons-lang with one failing class ran all 95,955 cases
  again and replayed them on top (162.3 s); now 1 case runs and 95,954 replay (3.4 s).
- `jk test -S com.acme.util` (a dotted name without a wildcard) selects the class of that name or
  the top-level classes directly in that package, as the help says; before it matched only a
  fully qualified class, and a package selected nothing. `com.acme.*` still takes the subpackages.
- On Windows, toolchain discovery finds a Go (any toolchain) reached through a junction, as CI
  runners' tool caches are: before, it was skipped and the first Go build downloaded and installed
  another Go into the store (54 s on a runner; 10.8 s after).
- `run start` (MCP) and `jk dev` take an app that names no port as started after 3 s of quiet
  following its last line, waiting up to 15 s for a first line; before, 3 s after its start, so an
  app slow to print its first line (a loaded machine) was reported started before it listened.
- After a Go verb returns, the code graph's background pass reads the member's own module and
  leaves nested modules no build compiled (sentry-go has 17) to the first question that needs them;
  before, it compiled their dependency trees after `jk build` or `jk test` had returned (85–91 s of
  CPU on sentry-go; 1.1 GiB of go compiles still alive 5 s after the session's last step, now none).
  The member's own module is still read then: on go-sqlite3 a cgo compile (`cc1`) is still running
  5 s after the last step. `jk status` lists such passes. The cost: the first graph question
  afterwards runs the rest (sentry-go's first `jk code status --refresh` 4.5 s, was 0.03 s), or
  answers mixed within its wait and says the pass is running.
- A Java member's dependency resolve no longer fails when a POM it waits for was being read by a
  read that is then cancelled (the end of another solve cancels its read-ahead): it failed with
  `resolving <member>: java.lang.InterruptedException` (seen twice on loaded 4-CPU CI runners);
  it now reads the POM itself. A resolve jkd cancels ends as cancelled, not as a member's error.

**Refused in this release**, each stopping before any work with a message that says so:
- Android: a member with an `[android]` table, `jk import` of a Gradle build that Gradle would
  build as Android (a project it includes applies the Android Gradle Plugin or Kotlin's Android
  plugin; the refusal names those projects), and `jk android` (build it with Gradle and AGP
  meanwhile). A root's `apply false`, a version catalog entry, `pluginManagement` and a project
  included only when an Android SDK is configured are not Android: mockito imports and builds.
- Third-party build plugins by coordinate: a plugin is declared by path and pinned by its digest
  (`[java.plugins] x = { path = …, sha256 = … }`) and runs only after `jk trust plugin`.
- `jk native` of a Quarkus application and `jk native` or `jk image` of a JavaFX application.

**How it measures** (committed figures only): on the 18-project scoreboard (`docs/scoreboard.md`,
2026-12-01, one run each) every project builds as imported, guard is green on all eighteen, and no
project's tests are red where its own tool's are green (mockito, refused at import by the first
form of the Android refusal, was re-run with the narrowed one: the same 23 manifests, mockito-core
2213/0/74, guard green). The self-host build of jk's Java tree
(`e2e/BENCH.md`): cold 36.7–37.3 s, no-op 0.10–0.14 s, body edit 0.41–0.45 s, ABI edit 10.1–10.6 s.
A seven-step working session per project (`docs/scoreboard.md`, "Session series", 2026-12-02, one
run each: cold build, build again, two edits, test, test again, an edit and test): jk's session
takes less wall time than Maven's on all ten Maven rows (1.43–4.57×) and than Gradle's on its three
(1.15–2.12×), and ties the go command on the five Go rows (0.97–1.01×); jk keeps jkd and a pack host
resident on the Java rows (260–705 MiB at rest) and jkd on the Go rows (42–92 MiB, go-sqlite3 398
with its cgo pass) where Maven and go keep nothing.
Where it is slower or heavier than the Java-only jk or the project's own tool, `docs/scoreboard.md`
("What this run says") and `e2e/BENCH.md` say so, row by row.

**Known gaps.**
- Known issue, fixed in 0.70.1: with no Go 1.24 or newer installed, a module whose `go` line is
  older than 1.24 fails its build with `flag provided but not defined: -json`. Install a current Go
  (or write `[go] version = "1.24"` in its `jk.toml`) until then.
- macOS and Windows: CI's daily run checks both and runs the end-to-end suite on both without the
  Java pack; the Java pack's suites, the self-host build and the scoreboard run only on Linux, and
  the daemon as a user service is systemd only.
- The macOS binaries are not notarized (a browser download is quarantined; `curl`, the installers
  and Homebrew are not). The Windows executables are Authenticode-signed; a new signature's
  SmartScreen reputation builds with use.
- No JDK ships: the Java harness needs JDK 25 or later and installs one when none is found.
- Driving an unmodified Maven or Gradle build is the next thing after this release; Git and path
  dependencies, `jshell` and plugin-declared verbs are not built, and `jk dev` is partial (an app
  and its `[dev.sidecars]`; no class reload, no whole root as a stack) (`docs/parity.md`).
- Homebrew and Scoop: `jk.rb` and `jk.json` are in the release; the tap and the bucket are new.

**Verifying a download.** `SHA256SUMS.sig` and `latest/LATEST.sig` are ed25519 signatures by the
release key that the installers and `jk` build in; `SHA256SUMS` lists every archive, the Java pack's
archive and the plugin SDK's file list (`jk-repo-0.70.0.sha256`). Each also carries a Sigstore
bundle (`<file>.sigstore.json`, keyless, this repository's release workflow) and SLSA build
provenance (`gh attestation verify <file> --repo JumpKickOSS/jk`).
