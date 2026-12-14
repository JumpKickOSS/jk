# The Woodpecker tasks of the TypeScript agent bench

The bench's other polyglot tasks run on `fixtures/shop` and `fixtures/relay`: small invented
projects where grep finds every use, so they cannot show whether one cross-language graph pays off.
These tasks run on a real one, [Woodpecker CI](https://github.com/woodpecker-ci/woodpecker)
(Apache-2.0): a Go server, agent, CLI and Go SDK (one Go module, about 830 Go files and 136k lines
without generated code) and a Vue 3 + TypeScript web UI in `web/` (about 80 `.ts` and 107 `.vue`
files, 17k lines), built with pnpm, vue-tsc and vitest. The server's REST routes
(`server/router/api.go`, gin groups) are called by the web UI's API client
(`web/src/lib/api/index.ts`) and by the Go SDK (`woodpecker-go/woodpecker`, used by the CLI); the
server's settings reach the web UI as `window.WOODPECKER_*` (`server/web/config.go`,
`web/src/compositions/useConfig.ts`); the CLI and the web UI share the login handoff.

## Why this repository

Candidates weighed (sizes without vendored and generated code):

| repository | licence | server / client | why not chosen |
|---|---|---|---|
| **Woodpecker CI** | Apache-2.0 | Go 136k / Vue+TS 17k | chosen: string routes on both sides and a second (Go) client, `window.WOODPECKER_*` config, CLI-web handoff, a year of small end-to-end commits with tests on both sides, sqlite tests, offline-runnable |
| Apache Answer | Apache-2.0 | Go 98k / React TSX 50k | the best pure-TypeScript client (jk reads `.tsx`, not `.vue`), but few commits change both sides in a reviewable size, almost no web tests to grade by, TypeScript 4.9 |
| Memos | MIT | Go 124k / React TSX 92k | the client calls connect-rpc stubs generated from `.proto` (buf, network to regenerate): no string routes; an API change needs the code generator |
| Gitea | MIT | Go ~600k / TS+Vue | too large for the bench host's check budget; the UI is mostly server-rendered templates |
| Coder | AGPL-3.0 | Go 1.25M / TS 350k | not permissive, and far over the size |
| Mattermost | AGPL/Apache mix | millions of lines | far over the size |
| PocketBase | MIT | Go / Svelte JS | no TypeScript client in the repository (the SDK lives elsewhere) |

Woodpecker's web UI is Vue: its components are `.vue` single-file components, which no jk graph
extractor reads (`jk code` lists "106 .vue … files were not searched"). Its API client, types and
config are `.ts`, so the cross-language seams (route, JSON field, window config) are in files jk
reads, and the components that consume them are not. That is the project as it is, not a choice
made against an arm; it is reported with the results.

## Method

- **Each task is an upstream commit, re-enacted.** The task's project is the repository at the
  commit's parent (`commit`), with the web UI's dependencies installed (pnpm, frozen lockfile) and
  `web/dist/index.html` written as upstream's CI writes it (the server embeds `web/dist`). The
  prompt is the issue a maintainer would write for the change: the behaviour and the public
  contract (endpoint, JSON field, query parameter, UI text) the change has, no file hints beyond
  what an issue names.
- **Grading** (`check = "woodpecker"` in `tsbench`): over the agent's tree, the reference commit's
  own test files (`ref_tests`) are written as the commit has them, and the task's hidden tests
  (`../tasks/<task>/hidden/`, at their repository paths) are added; then `go test -tags 'test sqlite'`
  of the
  task's packages (`go_test`; the tags are upstream's Makefile's with cgo), and for a web task
  `vue-tsc --noEmit` and the whole vitest suite; `present` names text a file must hold (the docs of
  an env rename). Where the
  commit's own test pins a name the issue would not give (an internal Go method, a new module's
  path, a Go field instead of its JSON name), it is not used and a hidden test checks the same
  behaviour through the public contract instead. Every hidden test fails on the parent and passes
  on the reference commit (`tsbench selfcheck`).
- **Selfcheck's solution is the commit itself**: `git diff <parent> <reference>` applied to the
  parent.
- **The arms stay as they are.** The jk arms get `jk.toml` (this directory) in their baseline, the
  one file a jk user writes for this project: the web UI as a member beside the Go module, and the
  Go build tags `test` and `sqlite`. Plain and lsp arms build with the project's own commands
  (`go test -tags 'test sqlite'` or the Makefile, `pnpm typecheck`, `pnpm test`).
- **Offline at run time.** `tsbench setup --project woodpecker` fetches the repository into
  `<base>/src/woodpecker.git` (anonymous clone), and for each parent installs pnpm's packages and
  Go's modules and compiles every test binary once (the shared Go cache holds go-sqlite3's cgo
  build). pnpm is the bench's own (`pnpm@12.28.0`, under `<base>/tools/pnpm`), with
  `manage-package-manager-versions` off, its store, cache and state under the base, offline.

## Tasks

| task | kind | upstream commit | prompt in one line | reference files (go / ts / vue / md) | graded by |
|---|---|---|---|---|---|
| `wp-cron-enabled` | cross-language bug | [901adc49f](https://github.com/woodpecker-ci/woodpecker/commit/901adc49f5c0e6acc951a2e395ac902008ec413e) | a cron created without `enabled` must be enabled, and the web UI must send the box's state | 2 / 0 / 1 / 0 | commit's `cron_test.go`; hidden vitest mounting `Crons.vue` (the new cron is sent with `enabled: true`) |
| `wp-cli-auth` | cross-language (Go CLI and web page share a URL contract) | [7417011c1](https://github.com/woodpecker-ci/woodpecker/commit/7417011c129294cd6e4be42904b71f040950b7fc) | the CLI listens before it opens `/cli/auth?ip=127.0.0.1&port=N`; the page posts the token to loopback `ip` only | 1 / 1 / 1 / 1 | commit's `Auth.test.ts`; hidden Go test driving `receiveTokenFromUI` with a fake `xdg-open` and posting the token at once |
| `wp-admin-revoke` | cross-language bug, API field end to end | [74c3df504](https://github.com/woodpecker-ci/woodpecker/commit/74c3df504c74869998a8d9add5159673c128e133) | a revoke of a `WOODPECKER_ADMIN` user lasts until restart; `admin_revoked` in the API; one badge per user in the UI | 6 / 2 / 1 / 1 | hidden Go test through `PatchUser`/`GetUsers` JSON and `IsAdmin`; hidden vitest of the badge texts (the commit's tests pin `Revoke`/`IsRevoked`, a Go field and hover texts the issue leaves open) |
| `wp-forge-name` | cross-language, API field end to end | [6a9f9e228](https://github.com/woodpecker-ci/woodpecker/commit/6a9f9e22841cf07cda777ff32b964fb401719df6) | an optional forge `name`: API, database, public list, form, login page and user list | 3 / 3 / 4 / 0 | hidden Go tests (POST, PATCH, public list, datastore) through JSON; hidden vitest of the login page and the user list (the commit's tests pin a Go field and a new module's path) |
| `wp-logstore-ctx` | signature change (Go, 23 files) | [340442460](https://github.com/woodpecker-ci/woodpecker/commit/34044246087006b1aeb94bd418df8e84c59966ee) | `ctx` first in the four log store methods of the log service and the store, passed on, calls cancellable | 23 / 0 / 0 / 0 | the commit's 11 changed test files (signatures, the addon's cancel cause, the datastore's held connection); `go test` of `server/...`, `agent/rpc`, `e2e/...` |
| `wp-prerelease-env` | env rename (Go and docs) | [6fe8d0bfb](https://github.com/woodpecker-ci/woodpecker/commit/6fe8d0bfb574bee719320248c078fc08ad789d2c) | `CI_COMMIT_PRERELEASE` to `CI_PIPELINE_RELEASE_PRE`, the old name a deprecated alias (metadata, linter, `cli exec`, docs) | 5 / 0 / 0 / 2 | commit's `environment_test.go` and `linter_test.go`; hidden Go test of `cli exec`'s flag sources; the docs name the new variable |
| `wp-workflow-order` | web feature on a Go API field | [f847f94a1](https://github.com/woodpecker-ci/woodpecker/commit/f847f94a1d5c9fb3b73c2878d226935b521628a0) | list a pipeline's workflows in execution order (dependencies, start time, pid) | 0 / 2 / 1 / 0 | commit's `PipelineStepList.test.ts` (it uses the API's `depends_on`, which the Go model has and the TypeScript type lacks) |

Four of the seven are cross-language in the reference (cron, CLI login, admin revoke, forge name);
the workflow order is a web change whose input is a field only the Go model names. The reference's
file counts leave out the generated `cmd/server/openapi/docs.go` and the locale file
`web/src/assets/locales/en.json`.

## Choices made

- **The window.** Every parent but one is from October to December 2026, where the web UI uses
  TypeScript 6.0.3, vitest 5 and pnpm 12, which the bench's pnpm installs from the lockfile as is.
  The env rename's parent is July 2026 (pnpm 11.8's lockfile, which pnpm 12 installs). A Go rename
  of a store method from February 2026 (`GetPipelineLast` to `GetPipelineLastByBranch`, 7c6d879cc)
  was dropped: its parent's `package.json` still has `pnpm.overrides`, which pnpm 12 no longer reads,
  so `pnpm install --frozen-lockfile` fails there (and jk's `node:install` with it). There is no
  other symbol rename of more than two files in the window; the env rename takes its place, and the
  bench's TypeScript renames stay on typeorm.
- **Picked for a small, reviewable reference with tests**, not for what jk or any arm is good at.
  Left out: features of 20 files or more on both sides (agent information in the web UI, org-only
  agents, repo visibility sync), where a single run would take most of the 25 minutes; and
  web-only polish (dark theme, layout).
- **The prompts state the public contract** a maintainer's issue would (endpoint, JSON field,
  query parameter, badge text, the environment variable's names, the methods of the signature
  change), because the hidden tests check it; they name no file beyond what an issue names
  (`server/services/log`, `server/store`, the `WOODPECKER_ADMIN` docs).
- **wp-cron-enabled**: at the parent the form shows the box ticked but sends nothing for it, so the
  server fix alone already makes a new cron enabled; the prompt asks for both halves (as the commit
  did) and the hidden test checks the request the web UI sends.
- **wp-admin-revoke**: "revokes may run while other users sign in" is in the prompt (the commit
  adds a lock and a concurrency test) but not graded: the commit's test needs its method names, and
  no race detector runs in the check.
- **wp-cli-auth**: the hidden Go test calls the unexported `receiveTokenFromUI(ctx, serverURL)`, as
  the CLI's own code does; an agent that renames it fails that test.
- **wp-logstore-ctx** is graded by the commit's own tests whole, which fixes the methods' new
  parameter lists (context first, as the prompt says) and two behaviours the prompt states (the
  addon client returns `context.Cause`, the datastore stops on a done context). The mocks are
  mockery's; mockery is not installed, so an agent edits them by hand (any arm).

## Cold costs

Measured on one project (the `wp-logstore-ctx` parent, December 2026) on a shared 16-thread
workstation with `GOMAXPROCS=4`, under other load (load average 4 to 60 across the runs: read
them as orders of magnitude, not as figures to compare closely). Dependencies come from the
seeded base (Go modules, pnpm store and metadata cache); "cold" is an empty Go build cache and an
empty jk home.

| without jk | wall | peak RSS |
|---|---|---|
| `go build -tags 'test sqlite' ./...`, empty Go cache | 143 s | 1.4 GB |
| `go test -tags 'test sqlite' -count=1 ./...` after it | 93 s | 1.2 GB |
| the same again (build cache warm) | 43 s | 1.2 GB |
| `pnpm typecheck` (vue-tsc) | 8 s | 0.66 GB |
| `pnpm exec vitest run` | 7 s | 0.45 GB |
| `pnpm build` (vite) | 6 s | 0.70 GB |

| with jk (`jk.toml` of this directory) | wall |
|---|---|
| `jk build`, empty jk home and Go cache (go:build, go:test, node:install, node:check, node:build, node:test) | 102 s |
| `jk code status --refresh` after it (graph from the build's cache: 1422 files, 61k nodes, 243k edges) | 5 to 7 s |
| `jk build` again, nothing changed | 4 s |
| `jk build` after a one-line Go edit | 3.5 s |
| first `jk code usages Service.LogFind`, empty home, no build: syntactic answer (1 site) | 1.3 s |
| the same question until the exact pass lands (11 sites in 4 files) | 54 s |

The daemon's peak resident memory was 0.75 to 0.79 GB in both cases. A cold `jk build` with a
pnpm metadata cache that is not the base's fails offline (`ERR_PNPM_NO_OFFLINE_META`): the bench
gives every arm the base's pnpm cache.

What jk sees of this repository (worth knowing before reading results):

- `.vue` files are not read by any graph extractor (106 of them hold most of the web UI's logic),
  so usages, impact and route anchors stop at the `.ts` files; the web member's exact pass reports
  63 problems, all `Cannot find module './X.vue'`.
- The Go exact pass ignores `[go] tags`: it reports "build constraints exclude all Go files" for
  the tagged packages (`e2e/scenarios`), and facts in `test`-tagged files are syntactic only.
- Routes: `server/router/api.go` shadows a group variable (`repo := repoBase.Group("")` inside
  `repo := apiBase.Group("/repos")`), and jk's route anchors come out without the `{}` segment
  (`/api/repos/cron/{}`). No route has a client use: the web client calls through a two-level
  wrapper (`this._patch(path)` to `_request(method, path)` to `fetch`) and the Go SDK builds paths
  with `fmt.Sprintf` constants (`"%s/api/users"`), neither of which jk links.
- Configuration reaches the web UI as `window.WOODPECKER_*` globals written by
  `server/web/config.go`; jk records env anchors for the server's flags (`WOODPECKER_ADMIN`:
  defined in the compose example, 12 inferred uses in docs and `cmd/server/flags.go`) but not the
  globals.

## What the bench host needs

- **gcc** (cgo): `server/store/datastore` and every package that imports it link
  `mattn/go-sqlite3`; without a C compiler the `sqlite` tag's tests do not build.
- **Go** 1.27 or newer (the newest parent's `go.mod` says `go 1.27.0`; measured with 1.27.3) and
  **Node** 24 or newer (`web/package.json`'s `engines`; measured with 24.15) with **npm**, which
  installs the bench's pnpm once.
- **Network** for `tsbench setup` only: an anonymous clone of the public repository, pnpm packages
  and Go modules. Runs and checks are offline.
- **Disk**: the mirror 135 MB; each of the seven projects 360 MB (318 MB of it `node_modules`),
  2.5 GB in all; Go modules 1.8 GB; the shared Go build cache 7.9 GB after setup compiled every
  test binary of seven commits (about 2 GB for one commit); pnpm store and metadata 0.2 GB; per
  run, a copy of the project, its check copy and a jk home of 70 to 370 MB. Plan on 15 GB.
- **Memory and time**: a check takes 3 to 45 s per task with a warm Go cache, 140 s for a cold
  web check (`wp-workflow-order`'s first vitest and vite run); the whole selfcheck of the seven
  tasks (14 checks) took 590 s wall with a peak of 2.7 GB summed over its processes. `go test`
  of `server/...` peaks near 1.2 GB, vue-tsc near 0.7 GB, jk's daemon near 0.8 GB. An agent run
  of one arm stays well under 8 GB.
- `pwsh` must not be on `PATH` (`pipeline/backend/local`'s `TestPowerShellRun` then fails; no
  task's check runs that package).
