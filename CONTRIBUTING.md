# Contributing to JumpKick

Read `AGENTS.md` (the repository's rules and layout) and `docs/plan.md` (the design; its Status
section is the truth about what exists) before changing anything. `docs/roadmap.md` is the order
of work.

## Toolchain

- Go, at the version `go.mod`'s `go` line names. CI sets `GOTOOLCHAIN=local`. There is no cgo
  anywhere: every binary cross-compiles from one host.
- For the Java pack's suites:
  - a JDK 25 or later with its `bin` on `PATH` (jkd runs with a minimal environment and finds the
    JDK through `javac` on `PATH`; `JAVA_HOME` alone does not reach it);
  - the pack assembled into `packs/java` from `packs/java/jvm`
    (`JK_PACK_BUILD_HOME=/var/tmp/<dir> packs/java/assemble.sh`, which downloads the pinned
    released jk; `packs/java/README.md`; `scripts/ci/java-pack.sh` is CI's route).
  - Without the pack, the Java tests skip and say why.
- Optional, used when present: `shellcheck`, `pwsh` (PowerShell 7, which runs `install.ps1`'s
  tests), `actionlint`, `bwrap` (bubblewrap: the merge gate runs the Go suites in a runner-shaped
  sandbox with it; without it they run in your session with the sandbox's environment only).

## Build and run

jk builds jk: the repository's root is a jk workspace of the Go module and the dashboard (`web/`),
which that module embeds. Any released jk builds it, with the Node that `web/jk.toml` names, fetched
when it is missing. The commands beside them need Go alone, and leave the dashboard out.

| To | With jk | With Go alone |
|---|---|---|
| build it all, tests left out | `jk build -S` (the programs are in `target/go/bin/<platform>/`) | `go build ./...`, `go build -o bin/jk ./cmd/jk` |
| test one Go package | `jk test -m internal/cas` | `go test ./internal/cas` |
| test the dashboard: type check, ESLint, Vitest | `jk test -m web` | |
| run one of its test files | `jk test -S web/src/core/routes.spec.ts` | |
| run the jk of this tree | `jk run -m cmd/jk -- status` | `go run ./cmd/jk status` |
| rename in Go or TypeScript | `jk code rename <address> <to>` | |

`jk run` and `jk build -m` of the Go module take the dashboard as the last whole build left it: after
an edit under `web/`, `jk build -S` first. A jk of this tree uses your own `~/.jk` unless `JK_HOME`
names another home.

To work on the dashboard, `jk build -S` once, then:

```
jk dev -m cmd/jk -- daemon run --home target/dev --http-addr 127.0.0.1:8945 --idle-timeout 0
```

It runs a jkd of this tree with a home of its own and, beside it, Vite, which shows an edit on the
page at once. Open the address it prints, which signs one page in, once, as `jk web`'s does; a page
opened again prints another. Give that jkd something to show with
`JK_HOME=$PWD/target/dev target/go/bin/<platform>/jk build -C <a project>`.

## The checks

```
scripts/ci/checks.sh     # gofmt, vet (also GOOS=windows and darwin), go test -race -short of every
                         # package but e2e, the third-party notices, the installers' syntax
scripts/ci/units.sh      # every package but e2e without -short and without the race detector
scripts/ci/web.sh --test # the dashboard, by the released jk that CI and the release use
scripts/ci/browser.sh    # the dashboard in a real browser over a real jkd; after web.sh
scripts/ci/gate.sh       # the merge gate: the Java pack, its guard and suites, checks.sh, the e2e
                         # suite, the Windows unit lane, the self-host build's correctness legs;
                         # only those the change reaches (scripts/ci/affected.sh), --all for all
scripts/ci/gate.sh --tier batch  # once per batch of merges, on a quiet machine: also units.sh, the
                         # slow tests, the Windows e2e lane, the pack's suite with --rerun,
                         # starved.sh, and selfhost-perf.sh in place of the self-host stage
scripts/ci/sandbox.sh <dir> <command>  # a command in the runner-shaped sandbox the gate runs the
                         # Go suites in (bwrap: host name runner-x1, empty HOME, read-only binds)
scripts/ci/starved.sh    # the unit packages under GOMAXPROCS=2 beside a busy loop per CPU, -count=3
scripts/ci/remote-windows.sh [units] [e2e]  # cross-built tests run on a Windows machine over ssh
                         # (JK_REMOTE_WINDOWS=<ssh destination>, JK_REMOTE_WINDOWS_SSH=<options>);
                         # unset, the gate's windows stage is skipped and says so
scripts/ci/selfhost-perf.sh  # the self-host build's walls and memory held to
                         # e2e/perf-budgets.toml, naming the commits it covers
scripts/ci/e2e.sh        # the end-to-end suite and the pack suites, then the performance gate
scripts/ci/e2e.sh --slow # also the slow tests (go test -tags slow ./e2e)
```

CI runs `scripts/ci/checks.sh` on Linux on every push and pull request, and the rest (macOS, Windows, the unit tests without -short, the end-to-end and pack suites, the slow jobs) once a day and on request (`.github/workflows/ci.yml`).

- **Scratch** goes to `/var/tmp` or the project folder, never `/tmp`: it is RAM on most Linux
  machines. Use `TMPDIR=/var/tmp/<dir> go test ./e2e`.
- **Every jk, jkd or pack process a test starts** gets a private jk home and a private `HOME`; the
  e2e harness refuses a child environment that names your real ones. Do not weaken that check.
- **The e2e suite runs its tests in parallel**, in two bounded pools: a general one (a quarter of
  the CPUs) and one for tests that start JVMs (a slot per 3 GiB of free memory). `JK_E2E_PARALLEL`
  and `JK_E2E_JAVA_PARALLEL` size them, and `JK_E2E_SERIAL=1` runs one test at a time. A test
  calls `newEnv` (or `javaEnv`, `parallel`) first: work before it runs alone and holds back the
  whole package, and a test that does more than a second of it fails. A measurement whose
  subtests make envs one at a time on purpose (the session series, the scoreboard) calls
  `alone(t)` at its top; without it, or `parallel`, they fail. The tests share one Go
  build cache; one that needs a cold one calls `coldGoCache`. The budgeted walls of the small
  builds (`e2e/walls_test.go`) are measured only with `JK_E2E_PERF=1`, which runs every test
  alone; `scripts/ci/e2e.sh` runs them so before the parallel suite.
- **The Java pack's own tests** (`packs/java`) run side by side too, `JK_PACK_JAVA_PARALLEL` at
  once (default 6, fewer on a smaller machine), and those that measure memory or judge a timeout
  one at a time beside them.
- **A test that takes minutes** calls `slowTest(t)`; CI runs those on a schedule.
- **A measurement no gate runs** (a bench, the scoreboard, the session series) sits in an e2e
  file behind `//go:build bench` and skips unless its `JK_E2E_*` variable is set: run it with
  `go test -tags bench ./e2e -run <name>`. A helper an ordinary test also calls lives in an
  untagged file. `scripts/ci/checks.sh` vets the tagged files on Linux.
- **A test that measures something** the scoreboard tracks records it with
  `metric(t, name, value, unit)`. A budget for it goes in `e2e/perf-budgets.toml`, with its
  dated reason (`set`), in a commit of its own (`AGENTS.md`, "Performance budgets"). A budgeted wall is measured where nothing runs beside it: a
  wall taken inside the parallel suite is the load's (`e2e/walls_test.go`).

## Rules that reviews hold you to

- **No language words in the core.** Nothing under `internal/` or `cmd/` names Java, the JVM, Maven,
  a classpath or a JDK. A pack's knowledge lives in the pack.
- **Dependencies.** Standard library first. Adding a module to `go.mod` needs the maintainers'
  agreement in the pull request. Then regenerate the notices:
  `go run ./internal/release/cmd/jk-dist notices` (CI fails while they are stale). A jar the Java
  pack adds needs a licence `jk-pack-notices` can read, or an entry in `packs/java/licenses.toml`
  checked against its POM.
- **The dashboard** (`web/`) is a member of the root jk workspace: `jk build` builds it and then the
  executable that embeds it. `go build ./...` works without Node; jkd then says its dashboard was
  not built. It loads nothing from another origin. `web/AGENTS.md` has its rules, among them how an
  npm package is added (the notices are regenerated there too).
- **The Java pack's source** (`packs/java/jvm`) is a jk workspace, built by the released jk that
  `packs/java/build-jk.sha256` pins, never by a jk built from this tree. Its own rules
  hold there: Error Prone and NullAway per module, `jk-guards.toml` and its baselines, the lock
  (`jk-lock.toml`, relocked by that release). A change to it is built with `packs/java/assemble.sh`
  and tested with its module's suite under a private build home (`packs/java/README.md`).
- **Platforms.** Platform code goes in `_unix.go`, `_linux.go`, `_darwin.go` and `_windows.go`
  files behind one interface.
- **Tests.** Every package has table-driven tests. A fix comes with a test that fails without it.
- **Line endings.** LF everywhere (`.gitattributes`). Batch files are committed with CRLF and never
  converted: jk embeds `cmd/jk/wrapper/jk.bat`, and a release must not depend on a checkout's
  settings. On Windows set `git config --global core.autocrlf false`.
- **Path lengths.** The repository checks out on Windows with default git settings into a
  directory of up to 26 characters (`C:\Users\name\src\jk\`; CI's is `D:\a\jk\jk\`): no tracked
  path is longer than 233 characters, no directory longer than 221 (Windows' 259 and 247 less
  26), and `internal/release` `TestTrackedPathsFitWindows` fails one that is. Giter8 templates are
  the long ones: the Java pack's own live in `packs/java/jvm/server/engine/templates/jk-g8`, not
  under `src/main/resources`. Cloning deeper on Windows needs
  `git config --global core.longpaths true`.
- **Measurements.** Measure before and after, give the load average beside every timing, and treat
  one run on a busy machine as no evidence. Report a loss as a loss.

## Commits

- Commits read as ordinary human contributions: your own name and email as author.
- No tool or model co-author trailers, no "generated by" lines, and no third-party AI product names
  in messages, comments or user-facing docs.
- Stage explicit paths (no `git add -A`).
- Keep commits small, each with its test.

## Security

Report vulnerabilities privately (`SECURITY.md`), never in a public issue.

## Licence

JumpKick is Apache-2.0 (`LICENSE`, `NOTICE`). Contributions are made under the same licence.
