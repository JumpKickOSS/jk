# Parity audit: what a Java, Kotlin or Groovy user meets on day one

2026-11-29, branch `audit` (worker Q3, ticket JK-3T36X-parity-audit), on `main@c55d7c3` plus this
branch. The pack was assembled from this tree (`packs/java/assemble.sh`, a private build home).
Every jk, jkd and JVM ran on a private home under `/var/tmp`. Every run below took
`/var/tmp/jkd-heavy.lock`, one heavy run on the machine at a time; the 1-minute load is given
beside each. Each cell is one run, not a series.

How to run it again:

- Templates: `JK_E2E_TEMPLATES=1 JK_E2E_TEMPLATES_SEED=all go test ./e2e -run 'TestJavaNewEveryTemplate$'`
  (offline: copies of this machine's stores, every child's HTTP through a proxy that refuses and
  records), or `JK_E2E_TEMPLATES_SEED=none JK_E2E_NETWORK=1` (empty stores, Maven Central).
- jk-examples: `JK_E2E_EXAMPLES=<checkout> JK_E2E_NETWORK=1 go test ./e2e -run 'TestJavaDayOneExamples$'`
  (`JK_E2E_EXAMPLES_ONLY=<dir,…>`, `JK_E2E_DAYONE_OUT=<dir>` keeps every command's output). Each
  scenario is copied (at the time of this audit its manifests were then rewritten by the pack's
  rewriter, gone since branch `rewriter`), then
  `jk lock`, `jk build`, `jk test`, `jk run` (servers on port 0, interrupted after 60 s; a server
  that printed its start line passes) and the `check` commands of its `scenario.toml`.

## 1. Templates (`jk new`)

13 templates are listed. Each was made with `jk new -t <id> -U com.acme`, then `jk test`,
`jk build` and `jk run`.

| template | offline, seeded (load 19.8 → 0.9) | online, empty stores (load 5.5 → 1.3) |
|---|---|---|
| groovy/app | pass: 1 case 1.8 s; runs | pass: 1 case 3.3 s; runs |
| java/app | pass: 1 case 1.7 s; runs | pass: 1 case 3.4 s; runs |
| java/library | pass: 1 case; no program (as it should) | pass: 1 case 1.1 s; no program |
| java/micronaut/hello | pass: 2 cases 2.8 s; serves | pass: 2 cases 16.0 s; serves |
| java/spring-boot/hello | pass: 1 case 1.6 s; serves (started in 0.8 s) | pass: 1 case 14.4 s; serves |
| java/spring-boot/webmvc | pass: 4 cases 5.4 s; serves | pass: 4 cases 11.8 s; serves |
| kotlin/app | pass: 1 case 3.7 s; runs | pass: 1 case 5.3 s; runs |
| kotlin/library | pass: 1 case; no program | pass: 1 case 1.4 s; no program |
| kotlin/micronaut/hello | pass: 1 case 7.1 s; serves | pass: 1 case 9.9 s; serves |
| kotlin/spring-boot/hello | pass: 1 case 2.5 s; serves | pass: 1 case 3.3 s; serves |
| kotlin/spring-boot/webmvc | pass: 4 cases 7.0 s; serves | pass: 4 cases 9.0 s; serves |
| scala/app | pass: 1 case 2.7 s; runs | pass: 1 case 4.8 s; runs |
| scala/library | pass: 1 case; no program | pass: 1 case 1.9 s; no program |

**13 of 13 pass both ways**; offline, the recording proxy saw no request. **`jk guard` failed
on 11 of 13** (a second online run, 18:20–18:28, load 35.7 → 2.0, which adds `jk guard` to each
row; fixed on branch `guardlock`, where 13 of 13 pass it, section 6): every template but the two Micronaut ones extends a starter guard pack
(`cc.jumpkick.guards:library:0.61.0-SNAPSHOT` and the like), whose lock rule (the
`lock-artifacts` extractor, `server/guard` `Extractors.lockArtifacts`) parses `jk-lock.toml` with
the Java jk's `LockfileReader`, and jkd's lock fails it: "worker java/javac: worker/execute: …
IllegalArgumentException: jk-lock.toml is missing required key `version`". The template test
recorded guard and did not fail on it; it now does. The online walls share
one store: the first template of each framework pays its fetch (spring-boot/hello's 14.4 s), the
next reuse it. Seen on the way, none a failure:

- Every Java test run printed the test JVM's JFR banner into `jk build` and `jk test` output
  in these runs; fixed on main since (branch `safety`): test JVMs record with
  `-Xlog:jfr+startup=error` (`TestJavaNew`).
- `jk run` of both Micronaut templates logs at DEBUG (about 990 lines before "Startup completed")
  and prints Netty's `sun.misc.Unsafe unavailable` and "Native access … not enabled" traces: the
  templates ship no logback configuration, and the launch passes no
  `--sun-misc-unsafe-memory-access=allow` / `--enable-native-access=ALL-UNNAMED`. It serves.
- `jk build` of `java/app` warns "built without image" on every build: `[java.image]` is in the
  template, the image is `jk image`'s.

## 2. jk-examples

`~/src/oss/jk-examples@8e647d8`, 49 scenarios (the two `bench/` harnesses left out), copied each,
one jkd for all of them, stores copied from this machine's and Central allowed. 953 s in all
(load 13 → 2). "lock" is `jk lock` after the rewrite; "guard: lock" is `jk guard` stopped by the
missing lock (below).

### The manifest rewrite

`jk-manifest-rewrite .` rewrote **every manifest of every scenario (139 files) and refused none**:
the rewritten projects build wherever the pack has the feature. What it does not do:

1. **The lock.** It leaves `jk-lock.toml` as the Java jk wrote it. jkd does not read that format,
   builds unlocked with a warning ("run jk lock") and, until this branch, `jk lock` refused to
   replace it the same way, so a migrated project could never get a lock. Pinned guard packs
   (`[[pack]]` in `jk-guards.toml`) then fail: "pack cc.jumpkick.guards:library:0.50.2 is pinned
   without a checksum; run jk lock". Fixed here: `jk lock` and `jk update` write over another
   version's lock (`internal/pipeline/lock.go`, `TestLockStateLeavesForeignLockAlone`); a build
   still never does. The rerun of those 10 scenarios with the fix (18:03, load 20.8) shows the lock
   written and builds, tests and runs unchanged, and **`jk guard` still failing**, now on the guard
   packs themselves: the 3 single projects on the `lock-artifacts` rule above, the 7 workspaces on
   "pinned without a checksum" (jkd's lock does not record guard pack pins). So the guard
   rows below block them, not the lock.
2. **Discovery.** Nothing tells a user it exists: `jk build` on a flat manifest stops at the first
   key (`group`: not a jk.toml key … did you mean `group` under [java]?) and names no rewriter,
   and there is no `jk` verb for it (it shipped as `packs/java/bin/jk-manifest-rewrite`; since
   branch `rewriter` jk ships no rewriter: a flat manifest is re-imported or edited by hand).
3. Scenario scripts and checks still spell the Java jk's flags (`--aot-cache`, `-g`, `--variant`,
   `--skip-tests`, `jk trust plugin`, `jk gradle`, `jk mvn`); the rewrite touches manifests only.

### Results

| scenario | lock | build | test | run | other checks | blocked by |
|---|---|---|---|---|---|---|
| 01-start/groovy-cli | pass | pass | 7 cases | runs (prints its usage: needs arguments) | guard pass | — |
| 01-start/java-cli | pass | pass | no tests | runs | `jk build --aot-cache`: unknown option | `train` / AOT cache |
| 01-start/java-library | pass | pass | 10 cases | library | `publish -S -U` pass; guard: lock (passes on branch `guardlock`) | lock, guard (fixed) |
| 01-start/java-scala-mixed | pass | pass | 4 cases | runs | guard pass | — |
| 01-start/java-workspace | pass | pass | 12 cases | runs (usage) | `test -s integration` 1 case; guard pass | — |
| 01-start/kotlin-cli | pass | pass | no tests | runs | guard pass | — |
| 01-start/kotlin-library | pass | pass (no Dokka, warned) | 1 case | library | guard: lock (passes on branch `guardlock`) | lock, guard (fixed) |
| 02-services/grails-app | — | not built: `[grails]` | | | | Grails |
| 02-services/ktor-petshop | pass | pass | 1 case | serves | guard: lock (passes on branch `guardlock`) | lock, guard (fixed) |
| 02-services/micronaut-http | pass | pass (micronaut-aot not run, warned) | 1 case | serves | guard pass | — |
| 02-services/netty-echo | pass | pass | 1 case | serves | guard pass | — |
| 02-services/quarkus-rest | — | not built: `[quarkus]` | | | `test -g`: unknown option | Quarkus |
| 02-services/spring-boot-jpa-enhanced | — | not built: `[hibernate]` | | | | Hibernate |
| 02-services/spring-boot-kitchen-sink | pass | pass (spring-aot not run, warned) | no tests | serves | guard: lock (passes on branch `guardlock`) | lock, guard (fixed) |
| 02-services/spring-boot-petshop | pass | pass | 3 cases | serves | guard: lock (passes on branch `guardlock`) | lock, guard (fixed) |
| 03-fullstack/angular | pass | exit 0, nothing built ("built without node") | — | no program | guard pass | Node |
| 03-fullstack/next-standalone | pass | exit 0, nothing built | — | no program | guard pass | Node |
| 03-fullstack/sveltekit-node | pass | exit 0, nothing built | — | no program | guard pass | Node |
| 03-fullstack/spring-boot-spa | pass | backend pass, front end not built | 2 cases | serves (no UI) | guard: lock (passes on branch `guardlock`) | Node, lock, guard (fixed) |
| 03-fullstack/two-frontends | pass | backend pass, front ends not built | 2 cases | serves (no UI) | guard: lock (passes on branch `guardlock`) | Node, lock, guard (fixed) |
| 03-fullstack/vite-react | pass | backend pass, front end not built | 2 cases | serves (no UI) | guard: lock (passes on branch `guardlock`) | Node, lock, guard (fixed) |
| 03-fullstack/vite-sidecar | pass | backend pass, front end not built | 1 case | serves | guard pass | Node |
| 04-clients/hello-compose | — | not built: `[android]` | | | | Android |
| 04-clients/javafx-desktop | — | not built: `[javafx]` | | | | JavaFX |
| 04-clients/nowinandroid (after `setup.sh`) | — | not built: `[android]` | | | `run.sh`: unknown option | Android |
| 05-recipes/build-logic/line-count | pass | pass, **silently without its `.jk/scripts` build logic** | fails: "line-count.txt is not on the classpath" | fails | guard pass | build logic (new row) |
| 05-recipes/codegen/antlr, avro, graphql, jaxb, jooq | pass | pass | 1–3 cases each | runs | guard pass | — |
| 05-recipes/codegen/openapi | pass | pass | 1 case | serves | guard: lock (passes on branch `guardlock`) | lock, guard (fixed) |
| 05-recipes/codegen/protobuf | pass | Kotlin compile fails: `Unresolved reference 'event'` (the Kotlin protobuf DSL is not generated) | | | | protobuf `kotlin = true` |
| 05-recipes/lint/all-tools, checkstyle | — | refused: "[lint]: no installed plugin reads this table; add the plugin under [plugins]" | | | | Lint |
| 05-recipes/migrate/from-gradle, from-maven | pass | pass | 1 case each | runs | `jk gradle -q build`, `jk mvn -q verify`: unknown | mvn/gradle passthrough |
| 05-recipes/packaging/assembly | pass | pass | 2 cases | runs | guard; `java -jar …-all.jar` pass | — |
| 05-recipes/packaging/native-cli | pass | pass | 3 cases | runs | guard; `jk native` 24.1 s; the binary runs | — |
| 05-recipes/packaging/profiles-vs-variants | pass | exit 0, "not built: build variants are not built by the Java pack yet" | — | no program | `run.sh`: no fat jar | build variants (new row) |
| 05-recipes/packaging/variants | pass | exit 0, the same | — | no program | `run.sh`: `--variant` unknown | build variants |
| 05-recipes/packaging/shrink | pass | pass | no tests | runs | guard pass | — |
| 05-recipes/plugins/intellij-plugin | — | not built: `[intellij]` | | | the plugin zip missing | IntelliJ plugin battery |
| 05-recipes/plugins/jk-plugin | — | hello-plugin: `jk-plugin-sdk 0.50.2` is not on Central (0.51.1 and later are): the scenario's pin | | consumer: no program | `jk trust plugin …`: no such subcommand | Plugin SPI, trust; a stale pin in jk-examples |
| 05-recipes/supply-chain | pass | pass | 2 cases | runs | guard, audit, `publish -S -U` pass; **`jk deny` fails**: the `[nullness]` closure's `dataflow-errorprone` and `dataflow-nullaway` (GPL-2.0-with-classpath-exception) | Deny |
| 05-recipes/test/migrations | pass | pass | 3 cases | runs | `test -s integration` (Testcontainers Postgres) pass; guard pass | — |
| 05-recipes/test/testng | pass | pass | 6 cases | runs | guard pass | — |
| 06-production/hotel-reservations | pass | pass (front end not built, spring-aot not run) | fails: the Playwright journeys (no front end) and ArchUnit's `no_field_injection` (test classes counted as main: `ImportOption.DoNotIncludeTests`) | fails: no Postgres on :5432 (`compose.yaml` not started) | `test -g` unknown; `test -s e2e` fails; guard: lock (passes on branch `guardlock`) | Node, `dev`, lock, guard (fixed); ArchUnit (to file) |
| ports/netty (after `setup.sh`) | pass | **planning fails**: `codec:java:compile-test` input `transport:java:compile-test` "is not planned" (a `kind = "tests"` member dependency) | | | `run.sh` fails the same | to file (new row) |

### After branch `nodefront` (worker S7, 2026-11-29): the eight Node scenarios

Rewritten by this branch's `jk-manifest-rewrite` (a front-end module gets `pack = "node"` and
`[node] version`; vite-sidecar's `[node] dir = "web"` becomes a member of its own), relocked, built
and tested on the second quiet box, `jk run` checked by hand; numbers beside the Java-only jk in
`e2e/BENCH.md` ("Node front ends in Java builds").

| scenario | build | test | run | left |
|---|---|---|---|---|
| angular | `npm ci`, `ng build` → `dist/angular/browser` | 2 Vitest cases (`ng test` on Angular's Vitest builder, JUnit) | refused: static files, no server (the Java-only jk refused too) | `[java.image] kind = "static"` is unread (ticket) |
| next-standalone | `next build` → `.next` | `vitest run` | serves (staged standalone server, chunks 200; the day-one test now knows Next's "Ready in" line) | — |
| sveltekit-node | `vite build`, adapter-node → `build/` | `npm run check` (svelte-check, exit status) | serves | — |
| spring-boot-spa | web's bundle in app's jar under `static/` | app 2 cases + web's Vitest cases | serves the UI | guard (the guard row) |
| two-frontends | admin's bundle in app's jar; storefront a Next server | app + both front ends' Vitest cases | `-m app` serves the admin UI, `-m storefront` the storefront; plain `jk run` at the root asks which of the two | guard |
| vite-react | web's bundle in app's jar under `static/` | app 2 cases + web's Vitest case | serves the UI and `/api/hello` | guard |
| vite-sidecar | `web/` split off as a member; its bundle in the jar under `static/` | 1 case | the API serves (the UI is Vite's, under `jk dev`) | `jk dev` |
| hotel-reservations | frontend's Angular bundle in `rest`'s jar (95 `static/` entries) | see below | needs Postgres (`compose.yaml`) | `dev`, `test -g`, guard; ArchUnit |

hotel-reservations on the workstation (Docker through podman for Testcontainers' Postgres, Chromium's
libraries; load 1.1–2.8): `jk build` and `jk test` run all five members' suites, and **both Playwright
journeys pass** (`GuestJourneyE2eTest`: a guest books, finds and cancels a room; the front desk signs
in and checks a guest in), served the Angular UI from `rest`'s classpath. Left, none of it Node's:
ArchUnit's `no_field_injection` fails on two test classes (ticket 12 below), `jk test -s e2e` is "unknown
test suite e2e" (the suite is not declared in the rewritten manifests; the `test` row), `jk guard` stops on
the guard packs' pins (the guard row), `jk run` needs `compose.yaml`'s Postgres (`dev`).

Counted: of 49 scenarios, **16 build, test and run with every check green** as rewritten; 6 more
fail only `jk guard` (the guard packs, section 4; all 6 pass on branch `guardlock`, section 6); 27 are blocked by a missing feature, 3 of them
(java-cli, from-gradle, from-maven) only in a check. Where a program "runs (usage)" it ran and asked for its
arguments, as it does under the Java jk.

## 3. Go repositories with no `jk.toml`

Three public repositories, shallow clones, a private module cache and `GOPROXY` on; plain `go`
first (cold build cache), then jk (load 2–5, 33–36 for the last three sentry-go jk rows).

| | spf13/cobra (one module) | mattn/go-sqlite3 (cgo) | getsentry/sentry-go (`go.work`, 18 modules) |
|---|---|---|---|
| `go build`, `go test` (all modules) | 2.5 s, 1.5 s | 25.8 s, 34.8 s | 7.5 s, 3.7 s |
| `jk build` cold / again | 5.3 s / 0.5 s (tests run in it) | 56.3 s / 0.2 s | 32.7 s / 1.3 s, "Built 18 members" |
| `jk test` | pass, 0.5 s (cached) | pass, 0.1 s (cached) | pass, 1.2 s, 18 members |
| first `jk code usages` after the build | `Command.Execute`: 15 sites, 13 verified, syntactic tier | `SQLiteConn.Exec`: 213 sites, **0 verified**, syntactic | `Client.CaptureException`: 23 sites, 3 verified, syntactic |
| asked again | exact: 14 sites, all verified, "Complete" | — | exact 10 s later: 17 sites, 6 verified, 11 matched by name only |
| `jk agents` | wires Claude, Copilot | the same | Claude, Copilot, Cursor; **replaced the repository's `CLAUDE.md` symlink (to `AGENTS.md`) with a file** |

All pass. What a user meets: the first graph answer after `jk build` is syntactic (the exact pass
starts only at the first question, "ask again shortly"); `jk code find 'Command.Execute'` finds
nothing where `find 'Execute*'` does (a dotted name is not a glob it matches); and `jk agents`
turns a committed `CLAUDE.md → AGENTS.md` symlink into a regular file with jk's section, a change
git shows as a type change.

## 4. The blocking rows, ranked

By scenarios blocked (a template blocks nothing: all 13 pass). The row is the `docs/parity.md` row.

| rank | row | blocks | scenarios |
|---|---|---|---|
| 1 | Guard (guard packs: their `lock-artifacts` rule reads the Java jk's lock format; their pins are not in jkd's lock). **0 after branch `guardlock`** (section 6) | **21** before it: 11 templates' and 10 scenarios' `jk guard` (build, test and run pass) | groovy/app, java/app, java/library, both java/spring-boot, kotlin/app, kotlin/library, both kotlin/spring-boot, scala/app, scala/library; java-library, kotlin-library, ktor-petshop, kitchen-sink, petshop, spring-boot-spa, two-frontends, vite-react, openapi, hotel-reservations |
| 1a | `lock` (replacing the Java jk's `jk-lock.toml`) | 0 after this branch (was the same 10 scenarios) | — |
| 2 | Node (and `node / nvm`, `npx / npm`) | 8, **0 after branch `nodefront`** (their front ends build; what is left of each is another row's) | angular, next-standalone, sveltekit-node, spring-boot-spa, two-frontends, vite-react, vite-sidecar, hotel-reservations |
| 3 | Android | 2 | hello-compose, nowinandroid |
| 3 | Lint (PMD, SpotBugs) | 2 | lint/all-tools, lint/checkstyle |
| 3 | Build variants (new row) | 2 | variants, profiles-vs-variants |
| 3 | Grails, Hibernate, Jenkins test | 2 | grails-app, spring-boot-jpa-enhanced |
| 3 | mvn / gradle passthrough | 2 (a check each; build, test and run pass) | migrate/from-gradle, from-maven |
| 3 | test (`-g`, both tiers) | 2 (a check each) | quarkus-rest, hotel-reservations |
| 9 | Quarkus | 1 | quarkus-rest |
| 9 | JavaFX | 1 | javafx-desktop |
| 9 | IntelliJ plugin battery | 1 | intellij-plugin |
| 9 | Build logic in `.jk/scripts` (new row; silent) | 1 | build-logic/line-count |
| 9 | protobuf (`kotlin = true`) | 1 | codegen/protobuf |
| 9 | Plugin SPI / trust (`jk trust plugin`) | 1 | plugins/jk-plugin |
| 9 | Deny (licences) | 1 | supply-chain |
| 9 | train / AOT cache (`build --aot-cache`) | 1 (a check) | java-cli |
| 9 | Test dependencies on a member's tests (new row) | 1 | ports/netty |
| 9 | dev (services for `jk run`) | 1 | hotel-reservations |

## 5. Tickets to file, most blocking first

0. **Done on branch `guardlock` (JK-T2TA1, section 6).** **`jk guard` fails on 11 of 13 templates and 10 scenarios**: the starter guard packs'
   `lock-artifacts` rule reads `jk-lock.toml` as the Java jk's lock, and jkd's lock records no
   guard pack pin. Give the guard run the pack's locked packages and pins (the pack's lock
   section) instead of the file. **S–M**, the first to fix: a new user's first `jk guard` fails.
1. **Node in the Java pack's builds** (8 scenarios): `node = N` and a front-end member are warned
   and skipped; the build exits 0 having built nothing of them. Node row, **L**. **Done on branch
   `nodefront`**: the node pack (`packs/node`) builds them and the Java pack carries their static
   files; npm only (pnpm, yarn, bun fail loudly).
2. **`jk migrate`** (every migrating user): built on branch `migrate`, removed on branch
   `compat-purge` (2026-12-06): before 1.0 jk has no upgrade path between its versions.
3. **Android** battery (2), **L**. 4. **Lint** (PMD, SpotBugs, Checkstyle; 2), **M**; meanwhile
   the refusal's advice ("add the plugin under [plugins]") is wrong for jkd.
5. **Build variants** (`[variants]`, `--variant`; 2): a warning and exit 0 today, **M**.
6. **Grails and Hibernate enhance** batteries (2), **S–M** each.
7. **`jk test -g`** (both tiers; 2): a flag, **S**. 8. **`jk mvn` / `jk gradle`** passthrough (2), **S**.
9. **`.jk/scripts` build logic is ignored without a word** (1): at least warn (the rule "nothing is
   silently weaker"), then run it. **S** to warn.
10. **`kind = "tests"` member dependency fails planning** on the netty port (1). **S–M**, unread.
11. **`jk deny` judges the `[nullness]` tool closure** (supply-chain; the scenario passes under
    the Java jk): compare with the Java jk's deny scope. **S**.
12. **ArchUnit `DoNotIncludeTests` counts test classes as main** in hotel-reservations' `backend/rest`
    under jkd. Not the location: a probe test in `java/app` loads its classes from
    `target/test-classes/`, which ArchUnit's pattern matches; a workspace member's case is unread. **S**.
13. Quarkus (1), **M**; JavaFX (1), **S–M**; IntelliJ plugin battery (1), **M**; protobuf's Kotlin
    DSL (1), **S**; `jk trust plugin` and the plugin SDK pin (1; the pin is jk-examples' to move);
    `--aot-cache` (1), **S**; `jk dev` starting `compose.yaml` services (1), **M**.
14. Small, seen on every run: `jk agents` replacing a `CLAUDE.md` symlink (**S**); Micronaut
    `jk run` noise (**S**).
15. jk-examples (not this repository): `05-recipes/plugins/jk-plugin` pins `jk-plugin-sdk 0.50.2`,
    which Central does not have; the scenarios' scripts use the Java jk's flags.

## 6. After branch `guardlock` (JK-T2TA1, 2026-11-29)

`jk guard` reads jkd's lock (`packs/java/DESIGN.md`, "Guard pack pins" and "Guard"): the Java
pack ships the six starter packs (`packs/java/guards`) and the templates extend them at the
pack's version; `deps/resolve` pins each pack a guard root extends in the Java section
(`[[pack.java.guards]]`); the guard engine is handed the lock's facts as jk's `jk-lock.toml` (each
member's rows, partitioned where members differ, and a `[[plugin]]` row per pin) over the lock's
path; `jk-guards.toml` is a lock input; the guard root's `jk.toml` is read as a workspace's, so the
model rules walk a jkd workspace (they had failed on `[workspace] members` once past the lock);
`jk-manifest-rewrite` moves a migrated project's starter pins (`0.50.2`, `0.20.0`) to
the pack's version.

Templates (`TestJavaNewEveryTemplate`, `JK_E2E_TEMPLATES_SEED=all`, offline, now failing on a
guard failure and on a lock that pins no guard pack): **13 of 13 pass new, test, build, run and
`jk guard`**, no request reached the proxy (20:15–20:23, load 11 → 25). The 11 that extend a
starter pack ran its rules: library 5 rules, spring 7, spring and monorepo 14 over 3 members, all
clean; the Micronaut two extend none.

The 10 jk-examples scenarios that failed on guard (`TestJavaDayOneExamples`, offline but
`openapi`): **10 of 10 pass `jk guard`**: java-library and kotlin-library 5 rules, kitchen-sink 7,
ktor-petshop 5 over 2 members, petshop 17 over 3, spring-boot-spa and vite-react 11 over 2,
two-frontends 11 over 3, hotel-reservations 32 over 5 (each guard 0.1–0.9 s). The 6 that failed only
on guard pass every check. `openapi` passes with Central allowed, as section 2 ran it; offline it
stops before the guard, at its resolve (`openapi-generator-cli` `latest` needs a version listing
no seeded store holds). Offline, `jk guard`'s format-first step fails (the formatters' jars are not
seeded) with an error diagnostic, yet the guard's verdict and exit stand (to file).

## 7. The blocked rows worked (branch `blockedrows`, worker S8, 2026-11-29)

On `main@e9ca266` plus this branch; the pack assembled from this tree in a private build home;
every run under `/var/tmp/jkd-heavy.lock`, through `TestJavaDayOneExamples` on copies of the
scenarios (`JK_E2E_EXAMPLES_ONLY`), private homes, Central allowed. "Before" is section 2's cell.

| scenario | before | after | what changed |
|---|---|---|---|
| ports/netty (after `setup.sh`, as a scenario) | planning fails: `codec:java:compile-test` input `transport:java:compile-test` "is not planned" | plans (41 manifests rewritten, `jk lock` passes); `jk build` stops in `common:java:compile` fetching `svm-hosted-native-darwin-amd64` 19.3.6, Central answering this machine HTTP 429 (two runs, 00:27 and 01:43): past the fetch unverified | `kind = "tests"` (below) |
| 05-recipes/supply-chain | `jk deny` fails | the same, and so does the Java-only jk's own `jk deny` on the same copy (exit 1, the same two rows); `jk guard` failed too on `e9ca266`, on the guard packs' lock reading (`jk-lock.toml is missing required key version`, the guard row, JK-T2TA1), since the relock; branch `guardlock` fixed that reading (section 6) | traced; jk-examples' policy |
| 06-production/hotel-reservations | ArchUnit's `no_field_injection` fails; `jk test -g` unknown | all six ArchUnit rules pass; `jk test -g` plans `java:test`, `java:test-integration` and the guard lane, and on `e9ca266` stopped at the guard packs' pins ("pinned without a checksum", JK-T2TA1), which branch `guardlock` pins in jkd's lock (section 6; `-g` past them not rerun since the rebase); the Playwright journeys (Node) and `jk run` (no Postgres: `jk dev`) fail as before | ArchUnit done, `-g` done |
| 05-recipes/codegen/protobuf | Kotlin compile fails: `Unresolved reference 'event'` | build, run and guard pass (no tests in the scenario) | done |
| 05-recipes/migrate/from-gradle | `jk gradle -q build`: unknown | pass (Gradle 9.8.0 provisioned through jkd, run with the user's terminal) | done |
| 05-recipes/migrate/from-maven | `jk mvn -q verify`: unknown | pass (Maven 3.9.16 provisioned through jkd; the first two tries met Central's HTTP 429 on its zip, the third passed) | done |
| 02-services/quarkus-rest | "not built: `[quarkus]`", exit 0 | exit 6 at build, test, run and every check: "not built: the [quarkus] battery (jk's quarkus plugin) is not supported by the Java pack yet" | loud; Quarkus not done |
| 05-recipes/packaging/variants | exit 0, nothing built | exit 1: "variants-cli: not built: build variants are not built by the Java pack yet"; `run.sh` still stops on `--variant` (unknown, exit 64) | loud; variants not done |
| 05-recipes/lint/checkstyle | refused: "add the plugin under [plugins]" | exit 6: "not built: the [lint] checks (Checkstyle, PMD, SpotBugs, detekt) are not run by the Java pack yet" | loud and true; Lint not done |
| 05-recipes/build-logic/line-count | build passes silently without its script; the test fails | the build warns "built without build logic: … .jk/scripts/after-resources.groovy did not run, and what it adds (generated sources, resources, classes) is not in this build"; the test fails as before, and says why ("build logic under .jk/ did not run"); guard passes | loud; running scripts not done |
| 01-start/java-cli | `jk build --aot-cache`: unknown option | the same (exit 64) | not done |
| 05-recipes/plugins/jk-plugin, 04-clients/*, grails-app, spring-boot-jpa-enhanced, intellij-plugin, all-tools, profiles-vs-variants | as section 2 | not run here; the same refusals now fail the job (`TestJavaSaysWhatItDoesNotBuild`: javafx, quarkus, helidon, multi-release, lint) | loud; not done |
| petclinic (the agent bench's, JK-6MCJ6) | "Spring Boot table refused" | `jk import` (jkd, from the POM) writes `[java.lint]` from the POM's Checkstyle plugin, and that table, not `[spring-boot]`, is what jk's model refused ("add the plugin under [plugins]"); now "not built: the [lint] checks … are not run by the Java pack yet", exit 6. With `[java.lint]` removed, the Spring Boot table plans and the build stops on "plugin spring-boot packager: no main class for the Boot jar; set [application] main": the import writes no main | traced; blocked by Lint, then by the import's missing `[application] main` |

What the three unexplained failures were:

- **netty, `kind = "tests"`.** Two gaps. In a workspace jkd reads member by member (any rewritten
  one) the pack dropped a workspace dependency's `kind = "tests"`: the member's test compile never
  saw the sibling's test classes ("cannot find symbol"). And an edge to a sibling's
  `java:compile-test` was drawn whatever that sibling held, so one without tests (never planned)
  failed planning ("is not planned"). Now the sibling's test classes are an input of the test
  compile and run, and an edge to a member with no tests to compile is left out
  (`MemberActions.withCompiledTests`; `e2e` `TestJavaTestsKindSibling`).
- **`jk deny` in supply-chain.** Not jkd's: the Java-only jk 0.60.1's own `jk deny`, run on the
  same copy from a private home, exits 1 on the same two rows (`dataflow-errorprone`,
  `dataflow-nullaway`: GPL-2.0-with-classpath-exception, the `[nullness]` tools, scope
  `processor`). Both judge every locked row with the same `PolicyChecker`. The scenario's allow
  list stopped holding when `[nullness]` was added (jk-examples).
- **ArchUnit in hotel-reservations.** ArchUnit's `DoNotIncludeTests` knows test code by its path,
  `.*/target/test-classes/.*`; jkd writes a workspace member's test classes to
  `target/<member>/test-classes`, which only the root member's matches. The test JVM now sees them
  at `<scratch>/target/test-classes`, the same files hard-linked (copied where a link fails; a
  directory link would not do, the JDK's class loader resolves it), and a failure to do so is a
  warning (`PH/CaseRun.testClassesSeen`).

## 8. The whole audit again, on main (branch `audit2`, worker S22, 2026-11-30)

On `main@6467e2d` (lint, build variants, `.jk/scripts`, Node front ends, guard packs, `jk test -g`,
`jk mvn`/`jk gradle`), the pack assembled from that tree in a private build home, every run under
`/var/tmp/jkd-heavy.lock`, private homes, Central allowed. Templates:
`JK_E2E_TEMPLATES=1 JK_E2E_TEMPLATES_SEED=all JK_E2E_NETWORK=1 go test ./e2e -run 'TestJavaNewEveryTemplate$'`
(456 s, load 4.4 → 0.8). Scenarios: `JK_E2E_EXAMPLES=~/src/oss/jk-examples JK_E2E_NETWORK=1
go test ./e2e -run 'TestJavaDayOneExamples$'`, all 49 in one run (16.5 min, load 0.8 → 2.8); the
two `setup.sh` scenarios (netty, nowinandroid) were set up first in a scratch copy, jk off `PATH`,
and the harness found their `overlay/`. Each cell is one run.

**Templates: 13 of 13** pass `jk new`, test, build, run and `jk guard` (as section 6).

**Scenarios on main: 36 of 49 pass every check** (22 after section 6). "Pass" counts a program that
asks for its arguments (groovy-cli, java-workspace, from-gradle, native-cli) or throws on none
(from-maven's `Ledger.main` reads `args[0]`, as under the Java jk), two-frontends' plain `jk run`
asking which of its two programs, and packaging/variants' plain `jk build` failing as its manifest
says it must (`run.sh`, its check, passes). from-gradle and from-maven's `reimport-check.sh` lives
outside the scenario and was not run.

| scenario | on main | cause | after this branch |
|---|---|---|---|
| 01-start/java-cli | `jk build --aot-cache`: exit 64 (unknown option) | train / AOT cache | **pass**: `--aot-cache` trains `target/aot-cache` (0.5 s) |
| 05-recipes/packaging/profiles-vs-variants | `run.sh` stops at `jk tree --no-default-features` (unknown option) | features in `deps/tree` | **pass**: `run.sh` and guard |
| ports/netty | lock passes; `common:java:compile` fails fetching `svm-hosted-native-darwin-amd64-19.3.6.jar`: HTTP 404 | a `tar.gz` lock row fetched as `.jar` | **`run.sh`'s build passes**: `jk build --skip-tests`, 40 members, 15.9 s (by hand on the checkout, load ≈ 8); its suites are hours long and were not run |
| 06-production/hotel-reservations | build and 31 test cases pass; `jk guard`: `module-layers` blind ("layer(s) with no member: frontend, rest"); `jk test -g`: "pack node does not apply the test selection's guard"; `jk test -s e2e`: unknown suite; `jk run`: no Postgres | the guard planned once per plan round (below); the Node pack has no guard lane; the `src/e2e` suite is not offered; `jk dev` | the same (tickets) |
| 05-recipes/supply-chain | `jk deny`: `dataflow-errorprone` GPL-2.0-with-classpath-exception | jk-examples' allow list (the Java-only jk's `jk deny` fails the same, section 7) | the same |
| 05-recipes/plugins/jk-plugin | hello-plugin: `jk-plugin-sdk 0.50.2` not on Central; consumer: "third-party build plugins are not run by the Java pack yet" | a stale pin in jk-examples; the plugin SPI | the same |
| 02-services/grails-app, quarkus-rest, spring-boot-jpa-enhanced; 04-clients/hello-compose, javafx-desktop, nowinandroid; 05-recipes/plugins/intellij-plugin | exit 6 "not built: the [grails] / [quarkus] / [hibernate] / [android] / [javafx] / [intellij] battery … is not supported by the Java pack yet" at build, test, run and every check | the batteries | the same |

Passing on main (36): groovy-cli, java-library, java-scala-mixed, java-workspace, kotlin-cli,
kotlin-library; ktor-petshop, micronaut-http, netty-echo, spring-boot-kitchen-sink,
spring-boot-petshop; angular, next-standalone, spring-boot-spa, sveltekit-node, two-frontends,
vite-react, vite-sidecar; build-logic/line-count; codegen antlr, avro, graphql, jaxb, jooq, openapi,
protobuf; lint all-tools and checkstyle; migrate from-gradle and from-maven; packaging assembly,
native-cli, shrink, variants; test/migrations, test/testng.

**After this branch: 38 of 49 pass every check, and netty's own check (`run.sh`, a build without
tests) passes too** (java-cli and profiles-vs-variants rerun through the harness with line-count,
11:05, load 10.2; the three pass every check). Left: hotel-reservations (four rows), supply-chain
and jk-plugin (jk-examples' pins), and the seven battery scenarios.

What the failures were, in one line each:

- **java-cli.** `jk build` had no `--aot-cache`. Now `-T/--aot-cache` sends `startupCache` (a
  neutral request field); the pack plans `java:aot-cache` after the jar (`PH/AotCaches.java`): the
  Java jk's plain layout under `target/aot-cache` (the thin jar with a `Class-Path` onto `lib/`),
  trained by `AotTraining.trainAotCache` as the jlink image trains its own (record, create, a run
  that must map it; a CDS archive before JDK 25), `aot-cache.toml` and `run.sh` pinning the JVM. On
  JDK 25 the cache survives its directory moving (relative paths) and is refused when a jar's time
  moves ("timestamp has changed"); jkd lays a restored output down with new times, so the action is
  never cached and trains on each `--aot-cache` build, as the Java jk did, and the worker writes it
  where the user runs it (`TestJavaAotCache`: `run.sh` under `-XX:AOTMode=on`, twice).
- **profiles-vs-variants.** `jk deps`/`jk tree` and `jk why` take `-e/--features` and
  `-n/--no-default-features` (the Java jk's), carried in `DepsParams` to the pack, which reads the
  tree under jk's `FeatureSelection` (`LockGraph.of(…, selection)`); `TestJavaDepsFeatures`.
- **netty.** `Resolutions.pkgs` named every lock row's file `.jar` but `aar`, `zip` and `war`; a
  `tar.gz` row (GraalVM's `svm-hosted-native-*`, scope provided) was asked for as a jar. Now a
  jar-packaged Maven type is `.jar` and any other type its own extension, as jk's locator names it
  (`ResolutionsTest`).
- **hotel-reservations' guard.** jkd plans in rounds (a pack plans the members whose other-pack
  dependencies are planned: contract, core and service, then the Node front end, then rest), and
  `PH/Quality.guard` plans one guard action per round over the members it was given, so the
  `layers` rule sees part of the workspace each time (26 rules over 3 members, then rest alone);
  section 6's 32 rules over 5 counted the front end as a Java member, before branch `nodefront`.
  The front end is no member of the guard's model either. Reproduce: copy the scenario, rewrite,
  `jk lock`, `jk guard` (ticket).

## 9. The pack beyond the test runner (branch `audit2`, worker S22, 2026-11-30)

- **A sibling's test fixtures (JK-WY3W8).** `fixtures = true` on a workspace test dependency in a
  workspace jkd reads member by member was an error ("is not built by this pack outside a jk
  workspace"). It now puts the sibling's `java:compile-fixtures` classes on the member's test
  compile and test run, a direct edge only, as jk's `WorkspaceClasspath` does; an edge to a sibling
  with no fixtures holds nothing (`MemberActions.withCompiledTests`); `TestJavaFixturesSibling`.
- **Gradle `requires` versions (JK-3H99T).** In jkd's workspace each member is solved on its own
  manifest with its siblings' dependencies folded in (`WorkspaceMerge`), and a sibling's exact pin
  was the member's own: hoplite-core's `kotlinx-coroutines-core 1.6.4` and `kotlin-stdlib 2.0.21`
  bound hoplite-aws-kotlin, whose AWS SDK needs newer. jk's workspace lock reads a pin a member
  holds only through a sibling (`WorkspaceMerge.Applied.carried`) as a floor; the pack's solve now
  does too (`LockOrchestrator.withCarriedFloors`, `PinFloorsLockTest`), which is what Gradle's
  per-consumer resolution and a published sibling's POM edge both give. A member's own pins stay
  exact; the import already raises them to what Gradle resolved for that project.
- **Variants in a workspace; root scripts; features (JK-B0JVF).** A member's variant dependencies
  already reach its dependents: `TestJavaVariantsInWorkspace` (lib's `prod` value brings
  commons-lang3; `jk run -m app --variant prod` prints it, `demo` needs none). Features: above.
  Root `after-build` and `guard` stems still warn, not run (ticket).
- **The script host (JK-0KZEK).** The Groovy host's seven jars were fetched while planning, through
  the pack's own repositories, outside jkd's fetch, so the first plan offline failed. They are now
  packages of the member's resolution (the digests `BuildLogicGroovyHost.PINNED_JARS` pins, from
  jk's store or `~/.m2` when either holds those bytes, else Central) and package inputs of the
  script's action: jkd fetches them once into its store, under its fetch and offline rules, and the
  worker runs the host on the paths it is given. `.kts` stems run (`TestJavaBuildLogicKts`), but
  the Kotlin script host still provisions its Kotlin inside the worker (ticket).

## 10. The scenarios that still failed (branch `rows3`, worker S23, 2026-11-30)

On `rows3@a302627` (main `c7ae8ff` plus this branch), the pack assembled from that tree in a
private build home, all 49 scenarios in one run of `TestJavaDayOneExamples` (17 min, load 12.4 →
3.3) against a **local clone of jk-examples with one patch** (below, not pushed), and the templates
(`TestJavaNewEveryTemplate`, seed all, 450 s, load 3.3 → 1.2): **13 of 13 templates; 40 of 49
scenarios pass every check** (38 on main), counted as section 8 counts and hotel-reservations'
`jk run` counted as the Java-only jk's (it fails the same there); 39 in the one run, 40 with
from-maven's rerun. from-maven's `jk mvn -q
verify` hit Maven Central's HTTP 429 fetching Maven itself in that run (rerun alone: passes; see
the end of this section).

| scenario | on main (section 8) | after this branch | how |
|---|---|---|---|
| 06-production/hotel-reservations | `jk guard` blind, `jk test -g` refused, `jk test -s e2e` unknown, `jk run` no Postgres | build, test (31 cases), `jk test -g`, `jk test -s e2e` (2 cases) and `jk guard` (32 rules over 5 members) pass; `jk run` fails for want of the database `[dev.sidecars]` starts, **as under the Java-only jk** (its `ExecPlans` resolves sidecars for `jk dev` only) | the guard planned once (below); the node pack applies `-g`; the e2e suite passed once the guard was whole (its cause in section 8 was not reproduced) |
| 05-recipes/supply-chain | `jk deny`: GPL-2.0-with-classpath-exception | pass | the scenario's allow list (patch) |
| 05-recipes/plugins/jk-plugin | hello-plugin: SDK 0.50.2 unresolved; consumer: plugins not run | hello-plugin: lock, build, test, guard pass; consumer: "third-party build plugins are not run by the Java pack yet", and no `jk trust plugin` | SDK pin and import (patch); the plugin SPI is a gap (ticket) |
| the seven battery scenarios, ports/netty (overlay without its checkout) | as section 8 | the same | not this branch's |

What changed, one line each (tests through the real binaries):

- **The guard over the whole workspace (JK-RM3D1).** jkd planned a pack's members in rounds
  (those whose other-pack dependencies were planned), so the guard was planned once per round.
  `internal/pack.planRounds` now plans a pack's members in one call whenever the other packs'
  members they need can be planned first; only an interleave (A here, B there on A, C here on B)
  splits them, and then `PlanParams.later` names the members still to come and the guard warns.
  The workspace's front-end members are modules of the guard's model (manifest and edges, no
  classes), as under jk's engine. `TestPlanRounds`, `TestJavaGuardWholeWorkspace`.
- **`jk test -g` with a Node member (JK-VV62Q).** The Java-only jk ran a front end's tests on every
  test run and had no guard of its own for it; the node pack now applies the guard part of a
  selection (its tests are the default tier's, run when `[test] guard-suites` holds it) and says it
  has no guard lane. `TestPlanGuard`; `jk test -g` in `TestJavaGuardWholeWorkspace`.
- **Root `after-build` and `guard` stems (JK-XZR95)** run as jk's engine runs them
  (`PH/RootLogic`): after-build once per build or test of a sourceless workspace root, after every
  member; guard under `jk test -g`; a misplaced stem is refused. `TestJavaBuildLogicRoot`. No
  scenario uses them.
- **`jk import` and the client's `JAVA_HOME` (JK-Y4SZB):** `project/import` now carries the
  client's environment, read for toolchain hints only. `TestJavaImportClientJavaHome` (fails
  without the change).
- **A Gradle test task's argument providers (JK-H8AW4):** imported as `[java.test] jvm-args`, one
  naming a path on the machine reported and left out (the Java-only jk read neither).
  mockito-errorprone, imported and tested from a private home: **14 run, 0 failed** (was 14 of 14
  failed); `TestJavaImportGradleBuild`.
- **Restored startup caches (JK-01Z3N):** `OutputDecl.keepTimes` (store packed) restores files with
  their recorded times; the `--aot-cache` directory and the jlink image use it, and `--aot-cache` is
  a cached action. `TestJavaAotCache` (a deleted directory is restored and maps under
  `-XX:AOTMode=on`), `TestJavaAppOutputs` (a restored image starts with its cache required).

**The jk-examples patch** (clone `/var/tmp/s23/jk-examples`, branch `go-jk-pins`, one commit; not
pushed, `0001-Pins-the-Go-jk-and-jk-0.60.0-both-resolve-…patch`): every starter guard pack pin
(`cc.jumpkick.guards:*:0.50.2` and `0.20.0`, in 16 `jk-guards.toml` and their locks' `[[plugin]]`
rows) to 0.60.0, which JumpKick's repository serves (the Java-only jk 0.60.0's `jk guard` passes
on java-library with it); hello-plugin on jk-plugin-sdk 0.60.0 (`ProtocolWriter` moved to
`cc.jumpkick.plugin`; the Java-only jk builds it); supply-chain allows
GPL-2.0-with-classpath-exception (the `[nullness]` dataflow jars; the Java-only jk's `jk deny`
fails the unpatched list the same). The consumer's sha256 pin and lock still name the 0.50.2
build; they move when the plugin SPI lands (the Java-only jk names the jar `-SNAPSHOT`, the Go jk
does not, so the pin differs between them).

**Wall and peak memory** of the moved checks, each warm (a first build in the same home), two
runs, same box; peak = every process naming the private home and their descendants (the Go jk's
jkd, pack host and workers; the Java-only jk's engine and forks), sampled every 250 ms:

| check | Go jk wall | Go jk peak | Java-only jk wall | Java-only jk peak | load |
|---|---|---|---|---|---|
| hotel `jk guard` | 1.70, 0.55 s | 677, 598 MiB | 1.39, 0.27 s | 1,236, 1,162 MiB | 2.1–3.3 |
| hotel `jk test -g` | 10.9, 10.3 s | 1,493, 1,043 MiB | 16.9, 0.27 s | 2,608, 968 MiB | 4.8–5.8 |
| supply-chain `jk deny` | 0.28, 0.27 s | 341, 329 MiB | 0.27, 0.27 s | 1,024, 1,023 MiB | 4.8 |
| hello-plugin `jk build` | 1.10, 0.27 s | 312, 301 MiB | 0.28, 0.27 s | 987, 996 MiB | 4.6 |

**Losses:** `jk guard`'s first run is 0.3 s slower and its repeat 0.3 s slower (the Java-only jk
answers a repeat from its lane verdicts in-process); `jk test -g`'s repeat **reruns hotel's tests
(10.3 s) where the Java-only jk replays them (0.27 s)**: the integration suite's container tests
and the guard lane are not cached by jkd (ticket). hello-plugin's Go row 1 is its first build (the warm step, `jk lock`, builds nothing under the Go jk; the Java-only jk's `jk lock` built it), so only row 2 compares: level.
Every peak but the repeated `test -g` (1,043 against 968 MiB, a loss of 75 MiB) is lower.

from-maven alone after the 429: every check passes (`jk mvn -q verify` included), the 40th. The gate on this branch (under the heavy lock): `scripts/ci/checks.sh`
passes; `go test ./e2e ./packs/java/...` passes but for `TestJavaBuildLogicRoot`, fixed after
(a root lock jkd writes during the first plan), rerun green; the self-host build passes, one run at
load 10.5 → 6.8: cold 37.8 s (BENCH's last: 43.3, 44.0 s), no-op 0.336 s, body edit 0.470 s, ABI
edit **10.46 s against 9.9–10.3 s, a loss of 0.2–0.5 s in one noisy run**. `jk guard` over
`packs/java/jvm` is green and two builds leave the tree unchanged.
