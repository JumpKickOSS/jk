# The workbench

JumpKick the workbench is four things around one daemon.

## The daemon

`jkd` runs in the background, one per jk home (`$JK_HOME`, default `~/.jk`). The first `jk`
command starts it. It holds the jobs, the build journal, a content-addressed cache with an action
cache, the toolchain store and the code graph. Every `jk` verb is a request to it.

- `jk status` (or `jk daemon status`): the daemon, its jobs, memory and endpoints, and its
  background work ("Background": the code graph's type-checked passes running or queued; one no
  question asked for yields to builds and reads only what they compiled).
- `jk daemon stop` waits for jobs; `--now` cancels them. `jk daemon restart`.
- The log is `<home>/daemon/jkd.log`. `jk doctor` checks the install.
- `JK_OFFLINE`, `JK_TOOLCHAIN_DOWNLOAD`, the remote cache's variables (`JK_CACHE_REMOTE`…), the
  proxies (`HTTPS_PROXY`, `HTTP_PROXY`, `NO_PROXY`) and the other variables that set how a command runs
  count for the command that has them, never for a later one, whichever command started the daemon.
  A password in a proxy's URL is masked in what jk prints and keeps ([Secrets](#secrets)). For every
  command, write the setting in `[config]` of `<home>/config.toml` (`[cache] remote` for the cache). A daemon given one on purpose (a
  line you add to its service, or the shell you run `jk daemon run` in) follows it only in work no
  command asked for, such as a build from the dashboard.
- `JK_HTTP` and `JK_PACKS` are the daemon's own, read once when it starts. Set for a command while a
  daemon runs, they change nothing: run `jk daemon restart` in the shell that has them. An installed
  service keeps the ones it was installed with (run `jk daemon install-service` again); on Windows it
  has those of your account's environment at logon.
- A private `JK_HOME` gives a sandbox its own daemon, cache and store.
- A Linux container that shares your home directory (Toolbox, Distrobox, a mounted home) gets a
  daemon of its own, so its builds run with its programs and within its limits. The cache and the
  build history stay shared. Its files, the log among them, are in
  `<home>/daemon/container-<id>`; `jk status` names the container, the log and the home's other
  daemons. This relies on file locks that both sides see. Docker Desktop's file sharing may not
  provide them: give the container a `JK_HOME` of its own there.
- The user's home is what `HOME` names (`USERPROFILE` on Windows), for jk, the daemon and every
  harness, never the home the system records for the account. Where it is not set, `JK_HOME` alone
  is enough: the user's home (`~/.m2`, `~/.gradle`, caches) is then `$JK_HOME/user` for jk and all
  it starts, your tests included. With neither set, jk says so and does nothing.
- Besides its socket, jkd serves HTTP on loopback: a dashboard, a REST API and MCP at
  `/mcp`. `jk web` opens the dashboard with an address that signs one page in, once, within two
  minutes. `[daemon] http = false` in `<home>/config.toml`, `jk daemon run --no-http` or `JK_HTTP=0` turn it
  off. `http-port` there fixes its port. Leave it out when a home has more than one daemon (a
  container's, or an elevated one on Windows): only one can have the port, and the others then
  serve no HTTP, as `jk status` says.
- Code graphs of several workspaces share a memory budget. The graphs stay loaded while they fit;
  the least recently used are unloaded to make room, and come back from disk in milliseconds when
  asked about. Large refreshes in several workspaces at once take turns under the budget: the
  workspace asked about goes first. `jk daemon status` ("Graphs") shows each loaded graph's share.
  Set these in the `[daemon]` table of `<home>/config.toml`, or with the variable, which wins:

  | Setting | Variable | Default | Values |
  |---|---|---|---|
  | `graph-memory` | `JK_GRAPH_MEMORY` | half the daemon's memory limit | a size (`"800MiB"`, bytes), a share of the limit (`"25%"`), or `"off"` |
  | `graph-ttl` | `JK_GRAPH_TTL` | `"2m"` | how long an unused graph stays loaded (`"30s"`, `"off"`); a question, a refresh that changed it or an exact pass counts as a use |
  | `graph-max-loaded` | `JK_GRAPH_MAX_LOADED` | no limit | at most this many loaded; `0` loads one per request and unloads it when answered |

  The daemon's memory limit is `--memory-limit`, `GOMEMLIMIT`, else a sixteenth of the machine's
  memory within 768 MiB..2 GiB.


## Secrets

What a build prints may hold a password. jk writes `***` in its place, on the terminal and in every file
it keeps, before the file is written.

Masked are the values your project declares:

- those of the names a `.env` file in the workspace's root or a member declares, where the name or the value
  looks like a secret; when your shell has the name too, its value counts and not the file's;
- those of the variables `[env] require` and `optional` list, where the name reads as a credential, and what a
  setting with such a name takes from your shell (`[test] env = [{ API_TOKEN = "${CI_VALUE}" }]`);
- the password in a proxy's URL (`HTTPS_PROXY`, `HTTP_PROXY`), and that URL;
- a login written in a URL of a `jk.toml`, or in one you give `jk publish --repository` or `jk audit --advisories`,
  and one in an image's name, which has no `https://` (`bob:password@registry.example/app`): in `[image]`, or given to
  `jk image --registry` or `--tag`.

A value of several lines, such as a PEM key, is masked whole and by each of its lines, wherever your project declares
it. A `.env` file holds one in quotes, as [dev.md](dev.md#environment) says. Its `-----BEGIN …-----` and `-----END …-----`
lines, and lines without a letter or a digit, are masked only with the rest: by themselves they are no secret, and
other keys and certificates have the same ones.

They are masked in:

- the history, `jk details` and `jk-results.md`;
- the output jk captures of a step, and the report files of the test runners it starts (Go, Java, Node, Maven's
  surefire), in `target`, in the cache, and on a remote cache;
- jkd's log, from the command on that brought the value.

A value is found as it is, as JSON, XML, Java, Go, a shell or a URL writes it, in one of these inside another
(JSON in a JSON string), and when a program printed a line in parts. jk shortens a long text after it has
masked it; where a test runner had to shorten one first, `...[cut]` stands there, and the part of a value
beside it is masked too. These files are readable by you alone, on Windows too wherever the project
and the jk home lie (there, the Administrators and the system can read those in your profile as well). A cached result whose
report holds what is a secret now is not used: the step runs again.

A login written in a URL (`https://user:password@…`, a token in its place, `?token=…`) is no way to log in to
anything through jk. jk leaves it out of each URL it says, keeps or writes, and where one was needed says what
stores it: `jk repo login` for repositories, `docker login` for image registries, git's own credential source for
templates and git dependencies, which are refused with a login in the URL. The arguments you give a program after
`jk run --` are not kept in the history.

Not masked, so keep secrets out of them:

- an argument of a program that prints it, or that another user of the machine reads in the process list while
  the program runs;
- a value of fewer than 6 characters, one a program changed (base64, a hash, one letter a line), and what is
  left of one that a program shortened by itself;
- what a program writes in another encoding than UTF-8, where the value has letters outside ASCII. The JVMs
  jk starts write UTF-8; one that a test starts itself, or one your `jvm-args`, `MAVEN_OPTS` or `GRADLE_OPTS` set
  otherwise, does not;
- any other variable of your shell, such as one no file of the project names;
- what a program writes to a file of its own: an archive, a generated source, a log, a crash report
  (`hs_err_pid*.log`, a core dump). A step's outputs are cached and shared as they are;
- a test runner's report while the run still goes on: Node's, Java's and Maven's runners write it, and jk masks
  it when they end;
- Gradle's reports in `build/`. Gradle compares them with those it wrote to tell whether its tests are up to
  date, and would run every test again after a change. A result that holds a secret in one is not cached;
- the reports of a Maven or Gradle you run yourself;
- other tools' caches and logs: go's build cache (in jk's under `JK_GO_CACHEPROG=1`), where `go test`
  keeps what a passing test printed, `~/.npm/_logs`,
  Maven's and Gradle's homes.

## The verify loop

`jk build` and `jk test` (MCP `build()`) plan the workspace through its harnesses, run every action
through one scheduler and the cache, and answer with a verdict. An action whose inputs did not
change is restored, not run again. `-F` / `-r` redo every action. `jk explain` says why each step
of a run ran. `jk verify` rebuilds a scratch copy from scratch and compares the packaged outputs by
digest. See [agent-loop.md](agent-loop.md).

Outputs go to `target/` in a workspace with a `jk.toml`, else to a directory of the workspace's own
under `<home>/out`. `target/` holds a `.gitignore` of `*`, so git, ripgrep and an agent's search
tools skip it with no line in the project's own `.gitignore`; a `target/.gitignore` already there
is kept. jk writes and clears them only inside the workspace: a link (or a Windows
junction) anywhere between the workspace root and an output is refused before anything is touched,
naming the link (a repository could otherwise commit `target` as a link elsewhere). To keep outputs
on another disk through a link on purpose, name that disk in your own configuration, never the
project's: `[build] output-links-into = ["/mnt/fast"]` in `<home>/config.toml`, or
`JK_OUTPUT_LINKS_INTO=/mnt/fast` (a path list) in the daemon's environment; a link that leads into
one of those directories is followed.

No process a build starts gets jk's own secrets (`JK_REPO_<ID>_TOKEN` and the other repository
logins, the forge tokens, `JK_GPG_PASSPHRASE`, `JK_CACHE_REMOTE_TOKEN`): only the step that signs a
publish reads the passphrase. The one exception is a login a Java member lists by name, which its
tests and build scripts get ([java/tests.md](java/tests.md#credentials)). Tests otherwise get your
environment, as you run them: Go tests see no Go setting jk worked out (`CGO_ENABLED`, `CC`, `GOARCH`)
but `[go] cgo`'s, and a Node test script has `CI` only when you do, so a new test's snapshots are written.
A run that wrote some is not cached; the next one is. No run starts a watch mode.

`GOOS` and `GOARCH`, in the terminal or from `go env -w`, choose what jk builds, as for `go build`. Tests,
benchmarks and `jk run` are then refused, with the reason, where this machine does not run the program: one for
another system, or for another architecture. It does run 386 on amd64, amd64 on an ARM Mac (Rosetta) and on ARM
Windows, and on Linux what `/proc/sys/fs/binfmt_misc` has an interpreter for (QEMU); `go test` then starts the
tests and says what the system answers (macOS without Rosetta installed: "bad CPU type in executable"). A
program of your own that runs them (`-exec`, `go_linux_arm64_exec` on `PATH`) is used, as `go test` does.

A Node build, type-check or test script runs again when any variable of your environment differs
from its last run: jk cannot see which ones a script reads. The variables that only say which
terminal, login or agent session you are in do not count: `_`, `PWD`, `OLDPWD`, `SHLVL`, `COLUMNS`,
`LINES`, `WINDOWID`, `WINDOW`, `TERM_SESSION_ID`, `ITERM_SESSION_ID`, `WT_SESSION`, `WT_PROFILE_ID`,
`TMUX`, `TMUX_PANE`, `STY`, `ZELLIJ*`, `KITTY_*`, `WEZTERM_*`, `ALACRITTY_*`, `KONSOLE_DBUS_*`,
`GNOME_TERMINAL_*`, `VSCODE_*`, `STARSHIP_SESSION_KEY`, `MOTD_SHOWN`, `__JK_*`,
`FNM_MULTISHELL_PATH`, `SSH_*`, `GPG_TTY`, `XDG_SESSION_ID`, `XDG_VTNR`, `XDG_ACTIVATION_TOKEN`,
`DESKTOP_STARTUP_ID`, `SESSION_MANAGER`, `DBUS_SESSION_BUS_ADDRESS`, `SECURITYSESSIONID`, `XPC_*`,
`INVOCATION_ID`, `JOURNAL_STREAM`, `SYSTEMD_EXEC_PID`, `MANAGERPID`, `WSL_INTEROP`, `SESSIONNAME`,
`CLIENTNAME`, `CLAUDE_CODE_*`, `CLAUDE_PID` (`*` stands for any ending), and jk's own secrets, which
no script gets. A result that depends on one of them is replayed all the same. `JK_AGENT`, `JK_CACHE_REMOTE` and
`JK_CACHE_REMOTE_WRITE` do not count either: every script gets them empty. A script's `PWD` is
its package's directory. A type-check that jk answers itself runs no script and depends on no
variable.

The tests of a Node package are its `test` script. A package without one whose `test:unit` script runs
Vitest, Jest, Mocha, `node --test` or `ng test` (create-vue writes `"test:unit": "vitest"`) has that run instead, since
it can be nothing else. The tests run once and end, whatever the script says: jk tells Vitest, Jest,
Mocha, `node --test` and `ng test` not to watch, and does not set `CI`, so new snapshots are written as when you run the
script. `bun --watch` and a plain `node --watch` take no such word, and `jk test` refuses them. While tests run and
write nothing, plain output says every minute which run is still going; jk never ends it. For any
other name, say it in the package's `jk.toml`, or in the workspace root's for every package that has the script:

```toml
[node]
test = "test:ci"   # the package.json script jk test and jk build run; "test" when not set
```

Where no script runs, `jk test` warns with the scripts that look like tests and this setting, and so does
`jk build` when one of them starts a runner named above. jk never picks a browser's tests (`test:e2e`) itself: they
often want a server.

`jk test` in a Node workspace runs the `build` script of the packages whose tests run and of those they
use. A package with no tests that none of them uses is not built; `jk build` builds it.

The workspace root's own `build` script runs when the root's `jk.toml` names it (`[node] build =
"build"`), as for a `tsc -b` that builds every package. It runs again after any change in the
workspace, and when the output of a package it builds is missing or was edited. jk takes that output
from the package's files: `main`, `exports` or `types` in `package.json`, or `outDir` in
`tsconfig.json`. If some packages have a `build` script of their own, the root's runs every time,
since jk cannot tell what it adds to theirs; a plain `tsc -b` that writes nowhere in them does not.
The tests of the packages come after it.

`jk test --coverage` (`-T`) measures what the tests cover. For Java see
[java/tests.md](java/tests.md#coverage-and-debugging). For Go it is `go test -coverprofile`: each
package's statements as its own tests run them, the percentage in the answer beside the profile's path,
which `go tool cover -html=<path>` shows line by line. A package without test files has 0% and is no fault. For Node, and for a Maven or Gradle build jk runs
through its own tool, it does nothing: the tests run without, and a warning says so. Have the test
script measure it (`vitest run --coverage`).

## The code graph

The daemon keeps a graph of declarations, references and anchors (names such as environment
variables that code and config share). Every answer states its tier and whether it is complete.
See [graph.md](graph.md).

## MCP

The daemon serves the build, the graph and refactorings as MCP tools. `jk mcp` relays an agent's
stdio to it. `jk agents` writes each agent's configuration. See [mcp.md](mcp.md) and
[agents.md](agents.md).

## Harnesses

A harness knows one ecosystem. Those of the table come with jk. One of your own, or somebody
else's, goes into `<home>/local-packs/<name>/`, a directory with a `pack.json` (then `jk daemon
restart`). No install, update or rollback of jk changes that directory; `<home>/packs` is the
release's, and each of them replaces it. `jk pack list` and `jk doctor` say when a pack is not loaded
and why: one built for another version of jk's pack contract has to be rebuilt by its author, and of
two packs with one name neither is loaded. While you develop a pack, `$JK_PACKS` or `jk daemon run
--packs <dir>` name directories whose packs stand before every other of the same name.
[writing-a-pack.md](../writing-a-pack.md) says how to write one.

| Harness | Native tool | Depth today |
|---|---|---|
| Go (`internal/gopack`, built in) | `go` | Builds and tests through `go`, which keeps its own cache; exact graph facts from `go/packages`. A directory with only `go.mod` needs no `jk.toml` (`e2e/build_test.go`, `TestTinyBuild`) |
| Java (`packs/java`) | JumpKick Java | Full depth: jk's own compiler, test runner and packaging in a JVM host. See [java/README.md](java/README.md) |

A Go-only workspace never starts a JVM (`TestGoOnlyStartsNoJVM`). Java and Go members build in one
action graph.

### Go: which Go builds a module

A `go.mod`'s `go` line is a minimum (its `toolchain` line a suggested minimum, the higher of the
two counts), as the go command itself reads it: any newer Go builds the module, at the language
version the `go` line names. jk binds one Go per module, in this order:

1. an installed Go that satisfies the line and is **Go 1.24 or newer**, the oldest such: on `PATH`,
   `GOROOT`, `~/sdk/go*`, the go command's own toolchain downloads, the usual system directories,
   or one jk installed earlier;
2. otherwise, unless the run is `--offline`, a download from go.dev (verified by its SHA-256, into
   jk's store): the newest patch of the line's minor version while the Go project still supports
   that line (one of the two newest), else the newest stable release. A module that says `go 1.21`
   gets a current Go, not 1.21's last patch. Once installed it is found as in 1, so later builds
   do not download again.

`[go] version` in `jk.toml` overrides the request: `"1.26"` (at least) or `"=1.26.2"` (exactly that
one, downloaded if absent). Go runs with `GOTOOLCHAIN=local`, so the go command never switches to
another toolchain behind jk's back.

**Why 1.24.** jk's build step runs `go build -json` / `go install -json`, which Go 1.24 introduced,
and reads `go test -json`'s build-failure events, also new in 1.24; the `GOCACHEPROG` helper
(`JK_GO_CACHEPROG=1`) needs 1.24 too. An older Go that satisfies the line is passed over (a newer
one is downloaded); offline, or for an exact `[go] version` below 1.24, jk refuses before running
anything and says what it needs. jk 0.70.0 instead downloaded the line's last patch (1.23.12 for
`go 1.23`) and failed with `flag provided but not defined: -json`. This is a choice, reversible:
the alternative, running old toolchains without `-json` and parsing their plain output, was not
taken because nothing a supported Go lacks needs it.

**What the cache keys.** Every action names the toolchain it actually ran with
(`toolchain:go:<version>-<os>-<arch>`), not the `go` line: two machines that bind different Go
releases share the build and vet steps (their keys admit any Go, since the go command's own cache
keys the exact compiler) but not links, tests or installed binaries, whose keys hold the exact
version.

**Paths in a program.** Go writes where a program's sources lie into it (`runtime.Caller`, panics and
debuggers name them), and where Go itself does. So a build that makes executables, and a link, are keyed on
those directories: another checkout, or a machine where they differ, builds its own. `[go] trimpath = true`
makes the program without them, and then checkouts and machines share it, over a
[remote cache](remote-cache.md) too. A package whose `#cgo` line writes its own directory into the program
(`-Wl,-rpath,${SRCDIR}/lib`) stays keyed on it. Steps that keep no program (vet, tests, a library's build)
are shared either way.

**Version control stamps.** jk builds executables with `-buildvcs=false`: go's stamp
(`vcs.revision`, `vcs.modified`, the main module's version from its tag) changes with every commit
though nothing the program is built from did, so a binary answered from the cache named an older
commit. To have the stamp, set `GOFLAGS=-buildvcs=true`: jk then links the executables on every
build and keeps none of them, so what they say is true. A version passed with `-ldflags=-X` in
`GOFLAGS` is keyed like any other flag.

### Go: when `jk test` answers without starting `go`

`jk test` (and the test step of `jk build`) runs `go test -json`. The go command's own test cache
answers the packages whose tests and inputs did not change. jk replays a passed test step itself,
without starting `go`, only when all of these hold:

- the last run of the step passed, and in it the go command answered **every** package from its
  own cache (`(cached)`) or the package has no test files;
- since that run, no variable of the environment changed, appeared or went away (all of them
  count, a shell's own such as `COLUMNS` or `SHLVL` too, except `PWD`, jk's own secrets, and
  `JK_AGENT`, `JK_CACHE_REMOTE` and `JK_CACHE_REMOTE_WRITE`, which jk does not pass to the tests);
- no `go.work`, `go.mod` or `go.sum` that takes part in choosing versions changed: those of the
  workspace's other modules and of a module replaced by a local directory count too;
- no file, directory or symbolic link under the module's directory (the one with `go.mod`,
  nested modules included) changed: path, mode, size or content. A file written again with the
  same bytes did not change (go looks at its modification time instead; a test that asserts on one
  is what jk checks less than go). A symbolic link counts with what it leads to. jk's own output
  tree (`target/` beside a `jk.toml`) and `.git` do not count. This is where the go command checks
  what a test read;
- the flags are the same, and none of them is `-count`, `-coverprofile`, `-coverpkg`,
  `-outputdir`, a benchmark, fuzzing or profile flag, `-exec` or `-args`.

So after an edit, the first `jk test` runs the tests through `go`. The second gets go's
`(cached)` answers and keeps them. The third and later replay without `go` until something above
changes. A run in which go ran any package itself (because of `GOFLAGS=-count=1`, a file the
tests read changed less than 2 s before, or a failure) is never replayed by jk.

What neither jk nor go checks: a file outside the module that a test reads directly (elsewhere
in the workspace, under `$HOME` or a temporary directory), the network, the clock, and anything a
process the test starts reads. The go command answers `(cached)` when only those changed, and jk
does the same (`TestGoTestReplayAgreesWithGo`). jk also checks less than go for a test that opens a
file under `.git` or jk's `target/`. To run the tests whatever the caches hold, use
`jk test --rerun` or `-F`: `go test` then runs with `-count=1`, so go's cache answers
nothing either (`TestGoRerunRunsTheTests`). Such a run is the plain step's, under its key:
a pass is kept for a replay, and a failure holds the key red, so the next `jk test` runs the tests
the same way rather than answering from either cache, until they pass
(`TestGoRedRerunHoldsTheKeyRed`). After a plain `jk test` that failed, the next one runs the
failed packages again and go's cache answers the ones that passed, as `go test` does.

So a Go test's verdict is keyed on its test binary (what its packages compile and embed), the
environment, and what the test process itself opens or stats inside the module. A test that
builds and starts a program in a child (`go build`), or leaves its reading to one, depends on
files neither cache sees: have the test process stat them. jk's own e2e tests stat the sources
`go list -deps` gives for the binaries they build (`e2e/productinputs_test.go`), so a product
change runs them again and an edit to another package's tests does not.

By default the go command keeps its own build and test cache (`GOCACHE`), the one a `go build` by
hand uses too. `JK_GO_CACHEPROG=1` (in jkd's environment) routes it through jk's content store
with `GOCACHEPROG`. That cost helm's cold build 0.3–0.5 s and its test step 0.9–1.2 s. What it
would buy is go's compile and test entries shared through a remote cache, and the cache program
has no remote side yet: jk's remote tier (`JK_CACHE_REMOTE`) holds jk's step results either way.
Without it, go's cache lives in `GOCACHE` rather than in jk's home, so `jk storage` and
`jk cache nuke` do not count or remove it. This default is to be revisited when a remote cache for
go's own entries exists.

## Around the build

`jk watch build|test|run` reruns on change. `jk run` builds and starts the program with the
terminal attached. `jk dev` runs it with its `[dev.sidecars]` inside jkd and rebuilds and restarts
it on every change ([dev.md](dev.md)). `jk history`, `results`, `details`, `slowest`, `stats` and `flaky` read the
journal. `jk clean`, `cache`, `storage`, `jobs`, `cancel`, `selective`, `tasks`, `toolchain` and
`wrapper` handle the rest. Run `jk <verb> --help` for flags.

A few facts their short notes leave out:

- A verb runs the steps of its stages: `jk build` compile through package, its tests too (`jk build -S` skips
  them), `jk test` the tests and what they need. `jk tasks` lists a run's steps; `jk tasks inspect <step>` says why one ran.
- `jk clean` removes the outputs and keeps the caches, so the next build restores what is still
  current. Everything in the home jk can rebuild or download again (the store, action records,
  packages, git sources, graphs, toolchains) is held under one limit: 2% of the disk holding the home, within
  4 and 16 GiB; `JK_MAX_CACHE_SIZE_GB`, or else `[cache] max-size-gb` in `<home>/config.toml`,
  sets another. When that disk runs low jk warns once and keeps the cache under half its limit.
  A toolchain jk installed that nothing used for 60 days is removed and fetched again when next
  needed (an offline build then fails, saying it needs a download); one a running jk uses is
  never removed. A git dependency's repository and sources go after 30 days unused, and are
  fetched again the same way. `jk cache usage`
  shows each part, the limit and where it came from, the disk's free space and the last pass;
  `jk cache clean` prunes now, `jk cache nuke` empties it ([design](../design/cache-limit.md)).
- `jk stats` prices a step served from the cache at the median wall of the same step's runs that
  did the work; a cached step that never ran uncached in the period is not priced.
- `jk wrapper` writes `./jk` and `./jk.bat` to commit: they run jk, installing it first where
  there is none.

Output follows `AGENTS.md`'s three audiences: `-q` keeps a verb's answer, its warnings and errors
and drops its notes; `-v` adds the operational detail; `-O jsonl` prints only JSON records on
stdout (`error`, `warning`, `hint`, `diagnostic`, `message` beside each verb's own) and nothing on
stderr.

## What is missing

- Go, the JVM's languages and TypeScript/JavaScript have harnesses; Python is planned
  (`docs/roadmap.md`).
- The IntelliJ and VS Code clients are not served by jkd (`docs/plan.md`, Phase 1).
- `jk explain` covers past runs only; the forecast (what would run) is not done.
- `-M` is accepted and ignored.
- `--offline` does not turn the remote cache tier off. Lock pins from `jk toolchain pin` do not
  reach Go members.
- The core does not read the `[release]` or `[run]` lanes of `jk.toml` yet (`[dev]` is `jk dev`'s);
  of `[graph]` it reads `aliases`: a term and the outside words that mean it, which `jk code query`
  adds to a question that says one (`[graph.aliases] PricingPolicy = ["tariff", "nightly rate"]`).
- Latency targets were measured only on a small Go module, not a large tree. jkd's memory with a
  graph loaded misses its 200 MiB target in most windows (`e2e/BENCH.md`, "Not met").
