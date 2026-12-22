# Security policy

## Reporting a vulnerability

Report it privately: open a GitHub security advisory at
<https://github.com/JumpKickOSS/jk/security/advisories/new>. Do not open a public issue, pull request
or discussion. Include the version (`jk --version -v`), the platform, and how to reproduce it. We
aim to acknowledge a report within three working days and to say then when a fix can be expected.

Supported versions: 0.74.x; the latest release only, until 1.0.

## What jk is, and the assumption of this document

`jk` is a client; `jkd` is a daemon it starts, one per jk home (`$JK_HOME`, default `~/.jk`),
running as you, on your machine. The daemon builds and tests your projects, keeps a code graph of
them, and serves the same operations to the CLI, to a browser dashboard, and to coding agents over
MCP. Language packs (the Java pack's JVM host and workers, the Go pack inside jkd) do the
language's work as child processes of the daemon.

An agent drives jk through MCP with arguments that content it read can steer (a README, a source
comment, a test fixture, a dependency's files: prompt injection). Treat the agent as potentially
adversarial. The boundaries below are what stands between such an agent and your machine; where
there is no boundary, this document says so.

## Two channels, and how much they are trusted

- The **operator channel** is you: the `jk` CLI, over the daemon's socket. It is not confined. It
  carries your full environment into the jobs it starts, and every daemon method is open to it.
- The **agent channel** is MCP (`jk mcp`, the stdio relay, or `/mcp` over HTTP), plus the HTTP API
  the dashboard uses. It is held in these places:
  - **Paths are confined.** Every `dir` argument of an MCP tool, and the arguments that name a
    file (`run`'s `log`, `workspace`'s `path`, `import`'s `source`, `export`'s `out`), must lie in
    the session's workspace or a root you declare; anything else is refused, saying so. The
    workspace is the project `jk mcp` (or the `Jk-Project` header) pinned the session to, else the
    first dir the session bound; `bind` cannot leave it. Links are resolved before the check (on
    Windows junctions too, and a short 8.3 name is its long name). On Windows a path on a share
    (`\\host\share`, `\\?\UNC\host\share`), a device (`\\.\…`) or in the `\\?\` namespace is refused
    before anything opens it, since opening it connects to that host with your Windows credentials:
    as an argument, as a session's first dir (which would become its workspace), on the HTTP
    routes and in an agent-started `jk -C`. A root you declare on that share (`[agent] roots =
    ['\\host\share\team']`) allows that share, as `[agent] confine = false` allows all; a drive
    letter you map to a share (`Z:`) is your own configuration and works as any drive.
    A call with no session may name only the declared roots. The same holds for calls the `call`
    tool makes. A `jk` that a coding agent's CLI started (told by the variables those CLIs set:
    `CLAUDECODE`, `CODEX_SANDBOX`, `GEMINI_CLI`, …) refuses a `-C`/`--dir` or `-D`/`--config-file`
    outside the working directory's workspace; an agent with a shell picks its own working
    directory, so that one holds steered arguments, not the agent. `[agent] roots = [...]` in
    `<home>/config.toml` adds roots; `[agent] confine = false` turns it all off.
  - **Outward jobs wait on a person.** `publish` with `upload`, `install`, `uninstall` and `image`
    (pushed when the project names a registry) started from MCP open a decision: a host that can
    ask shows it; from one that cannot, the call answers NEEDS-YOU and the job starts only once you
    accept in the dashboard or with `jk decide`. `[agent] confirm-outward = false` turns it off.
  - **`POST /api/jobs` takes an allow-list**: the build and check verbs (`httpapi.DefaultJobVerbs`;
    not `run`, `publish`, `install`, `uninstall`, `image`), or the list in `[agent] http-verbs`.
    Another verb is 403. An outward verb you add there waits on a decision as above.
  - MCP's `build` tool cannot start `run`, `publish` or `uninstall` jobs (`internal/front/mcp.go`).
  - MCP's `import` is refused, preview included: an import evaluates the project's own build (a
    Gradle build's scripts) to read its model, and on this channel nobody was asked. The refusal
    tells the agent to ask you to run `jk import` (running it is your consent).
    `[agent] import = true` allows it.
  - No tool argument sets a job's environment. A job an MCP call starts runs in the environment
    its client program sent in the `Jk-Env` header: `jk mcp` sends the one the agent host started
    it with, which is what a `jk build` from the agent's shell carries (the operator channel above),
    and which nothing the model reads can change after the start. It is fixed for the MCP session
    when it opens (a request with another one is refused); a refactoring's check build and test
    run, `run`, and the graph's passes for the call run in it too. `Jk-Env` is refused on a request
    that carries `Origin` (a page in a browser), and bounded (4096 variables, 256 KiB; no `=` or
    NUL in a name, no NUL in a value). Its values are not logged, not in a refusal, not in the
    journal or a job's HTTP representation; the session log keeps a digest. Without the header,
    and for jobs started over HTTP, the daemon's minimal environment (`internal/pipeline/doc.go`); an `env` in a
    `POST /api/jobs` body is dropped, and so is `build.audit.source` (the advisory database a test points the audit at; from a request it would send the lock's package list where the request says).
  - `config set` and presets are refused, and `disk` cannot `nuke`.
  - Toolchain uninstall asks a person through the decision queue, when the agent host supports
    asking (an MCP host without elicitation is taken at its word).

  A refusal tells the agent to ask you; it does not tell it how to lift the guard.

  - **The dashboard's routes stay in the workspaces jkd serves.** Every path an HTTP route takes
    (`dir` of `GET /api/project`, `/api/project/model`, `/api/history`, `POST /api/jobs` and
    `POST /api/cancel`; a job's `build.targetDir`, `build.cacheDir`, `build.audit.vex` and
    `build.image.tarball`; a history id's workspace) must be absolute (else 400) and lie, links
    resolved, in a workspace this daemon opened or keeps runs of, or in `[agent] roots`; anything
    else is a 403 naming the reason, before anything is read, built or written there. A request
    cannot add a workspace: your jk (any build or command in it) or an agent's session in its own
    opens one. `[agent] confine = false` lifts this as it does MCP's.
  - **A job's pack sections take only what each pack declares.** `build.packs` (each pack's own
    request options, opaque to the core) is checked by one rule (`pack.ConfinedRequestPaths`): a
    key is taken only when its pack's descriptor lists it in `requestKeys`, as a value (a switch
    the pack never treats as a path, program or address) or as a path (held to the workspaces as
    above); any other key, a pack that declares none, or a pack that is not loaded is a 400 naming
    the key. The Go pack declares `race` and `short`; its `testFlags` (go test's own flags, which
    write where `-coverprofile` or `-outputdir` say and run what `-exec` names) is refused here;
    the Java and Node packs read nothing from it and declare nothing. MCP's tools cannot send
    pack sections at all, and the CLI sends none. `[agent] confine = false` lifts this too.

  **Not confined:** the HTTP token is your credential, not an agent's. Whoever holds it can use
  the dashboard's routes in every workspace jkd serves (`POST /api/jobs` within the verb
  allow-list) and answer decisions (`POST /api/decisions/{id}`), as the dashboard does for you. `jk mcp` reads it for the agent and keeps it out of the agent's
  configuration; an agent that can read your files can read it too. The `[agent]` table lives in
  the home, which an agent with a shell can edit like any of your files. The builds themselves are
  not sandboxed (below).

## Decisions that grant authority

Each of these hands out capability. None is a vulnerability; each is a choice whose risk is
yours once made.

| You do this | It grants | Note |
|---|---|---|
| Run the daemon (any jk command does) | Every process running as you can open its socket (`<home>/daemon/jkd.sock`, mode 0600 in a 0700 directory) and use every method | No peer-credential check, and no authentication beyond the socket's mode. A home whose path is too long for a socket puts it in `jk-<uid>` under the first of `$XDG_RUNTIME_DIR`, the temp directory and `/tmp` where the path fits; the daemon and the client both refuse that directory unless you own it and nobody else can open it. On Windows (or `JK_DAEMON_TRANSPORT=tcp`) the transport is loopback TCP with an HMAC handshake over a token file only you can read. On Windows the daemon has the elevation of the jk that starts it: an elevated jk (an elevated terminal, an administrator's ssh login, a CI runner) starts and uses an elevated jkd, whose builds, tests and tools run as Administrator as anything else that terminal starts does, and an unelevated jk an unelevated one; each has its own daemon files (`jkd-elevated.*` beside `jkd.*`). The elevated jkd labels its token files High integrity with no read-up, so only elevated processes can drive it, an elevated client never uses the unelevated one, and the elevated jkd serves no Unix socket |
| Leave the HTTP front on (the default) | Anything holding `<home>/daemon/jkd.http-token` can use the REST API, the dashboard and MCP at `/mcp` | It binds `127.0.0.1` only, and a non-loopback address is refused. Host checks (DNS rebinding) and Origin checks (cross-site pages) run before the token is read. No CORS headers are ever sent. A loopback port belongs to no user: on a machine other people log in to, the dashboard's origin (`http://127.0.0.1:<port>`) is only yours while jkd holds the port, so prefer `--no-http` there. Turn it off with `--no-http`, `JK_HTTP=0` or `[daemon] http = false` |
| `jk web` | Prints a URL carrying the token in its fragment; `jk web -O jsonl --with-token` prints the token | The dashboard keeps it in the browser's storage for that origin |
| `jk agents` (or `JK_AGENTS=all`) | Writes MCP and permission entries into the agent hosts' config files: `.mcp.json`, `.claude/settings.json`, Cursor, VS Code, Gemini (`"trust": true`), opencode, and AGENTS.md/CLAUDE.md | Claude Code may run jk's read, build, test and code verbs unasked (`Bash(jk build)`, `Bash(jk build *)`, … for each; the list is `agents.AllowedVerbs`). `publish`, `release`, `install`, `uninstall`, `image`, `self`, `repo`, `auth`, `decide`, `trust`, `daemon`, `tool` and `agents` go in `permissions.ask`, which wins over a broader allow rule of yours; every other verb asks as the host's default does. The every-verb `Bash(jk *)` older jk wrote is taken out. MCP's tools are allowed (`mcp__jk`): their outward jobs wait on a decision (above). Checked in Claude Code 2.1.335: a rule matches only the verb itself (not `jk builds`), and a command chained, piped, substituted, redirected or prefixed with a variable is asked about; Claude Code reads a project's allow rules only once you trust the folder. A rule cannot judge arguments: `jk build -C /elsewhere` matches, and the agent-started jk's own `-C` check (above) is what holds it |
| `jk repo login` | Stores a registry or publishing credential in `<home>/creds/` (owner-only; refused when group or others can read it, on Windows when its ACL lets another principal read it or someone other than you, the Administrators or SYSTEM owns it) | Sent only to the origin it is bound to. The CLI writes the file, so the secret never crosses the socket |
| jk's own secrets in your environment: `JK_REPO_<ID>_TOKEN` (and `_USERNAME`, `_PASSWORD`, `_SECRET_KEY`, …, each with `_FILE`), `JK_GITHUB_TOKEN` and the other forge tokens, `JK_GPG_PASSPHRASE`, `JK_CACHE_REMOTE_TOKEN`, `JK_CACHE_KEY_SEED`, `JK_RELEASE_SIGNING_KEY` | Repository logins, publishing signatures, remote-cache writes | One definition (`internal/secrets` `OwnPattern`; the Java pack's `ChildEnv` carries the same expression, held to it by a test). No process a build starts gets one: not an exec action (`go test`, `npm`), a worker execution's job environment, a compile worker, a test JVM, a lint tool, a plugin fork (jk's or a trusted third-party one), a Quarkus fork, the background compile, `jk run`'s program, an app `run start` starts, nor `jk import`'s Gradle run. The exceptions: the passphrase reaches only the step that signs (it declares it), and only in a job that publishes; a repository's login stays readable by the pack host, which looks it up for jkd's own fetches (that lookup, a job's or a command's such as `jk deps`, `jk ide` or `jk new`, never carries the passphrase, the remote-cache token or seed, or the release key), and reaches jk's own plugin step that resolves through that repository by the channel under "Repository logins" below, never its environment; a variable a manifest forwards by name is the manifest's choice, but never the remote-cache token, seed or release key. The remote-cache token stays in the daemon's environment (its remote cache reads it). Tests keep the rest of your environment by design (a test may read `GITHUB_TOKEN` or the AWS chain if your shell holds them): keep such secrets out of the shell you build untrusted code from. A publish from MCP carries no environment, so it signs nothing |
| `JK_CACHE_REMOTE` / `[cache] remote` (user settings only, never a project's) | Reads of action outputs from that service; uploads, decided per build from the asking `jk` command's environment alone (never a build jkd starts by itself), only under `JK_CACHE_REMOTE_WRITE` / `remote-write` or on a CI jk knows by its runner's own variable and its pull-request signal (GitHub Actions, GitLab CI, Buildkite, Travis CI, Bitbucket Pipelines, Drone, AppVeyor, Azure Pipelines, AWS CodeBuild: `docs/user/remote-cache.md`; never `CI` alone, which a coding agent sets on a laptop; Jenkins, TeamCity and CircleCI need the explicit setting), and never for a pull or merge request of any of those or of CircleCI, whatever the settings. That rule guards against accidents, not malice: a pull request's own script can drop the variables or reach jkd's socket, so untrusted jobs must never hold the write credential, and a jk home must not be shared between pull-request and trusted jobs (a shared local cache lets a pull request's result flow into a trusted job's uploads) | Keys are computed here and every blob is checked against its digest, but which outputs a key maps to is the service's word: write access to it is the power to run code on every machine that reads it. What a restore lays down stays in the output it restores, on every platform: no link that leads out of the tree (absolute, or climbing above it once the tree's own links are followed), nothing written through a link, no two entries that are one path on a case- or normalization-insensitive file system, no hard link or special file; an entry that breaks one of these is not restored and the step runs instead. A test result keyed on what its suite read travels with its read set: names only (variables, workspace-relative files), and a key over a variable's value only under the team's key seed (`JK_CACHE_KEY_SEED`, `[cache] key-seed-file`, else the seed the service issues), an HMAC a reader of the service cannot test guesses against; without a seed, and for a credential-named or `.env` variable or a file outside the workspace always, the result stays on the machine. A read set from the service is checked like a record: one naming a path outside the workspace or a credential's variable is refused, and the result's key is always made here from the set and this machine's values (`docs/user/remote-cache.md`) |
| `[build] output-links-into = ["/fast/disk"]` in `<home>/config.toml` (or `JK_OUTPUT_LINKS_INTO`; never a project's) | Outputs written and cleared through a link on the way from the workspace root to them (a `target` linked to a faster disk) when the link leads into one of these directories | Without it, a link (or a Windows junction) anywhere between the workspace root and an output, the results file or a step's state is refused before anything is cleared or written, naming the link: a repository that commits its output directory as a link cannot make a build write or delete outside the workspace |
| `JKD_PPROF=host:port` | Go profiling on loopback, including heap contents (your source) and the command line, to a request carrying the HTTP token (`Authorization: Bearer`, or `?token=`) | Opt-in diagnostics. Any local user can reach a loopback port, so the token is required |
| `JKD_HEAP_PEAKS=<dir>` | Heap profiles written to that directory, readable by others (0755 directory, default file mode) | Opt-in diagnostics |
| `jk` itself, `--packs`, `JK_PACKS`, `<home>/packs` | The daemon is the client's own executable (`jk daemon run`), and which pack hosts the daemon starts | Whoever can write these paths runs code as you |
| `JK_RELEASES_URL`, `JK_RELEASE_KEYS`, `[release] site` and `trusted-keys` in `<home>/config.toml` | Where `jk self update` and the installers fetch from, and which ed25519 keys they trust; the background update reads only the home's config and what the binary was built with | The signatures are always checked, whatever the URL. A key you add is trusted as much as the built-in ones. No environment variable and nothing in a workspace moves the background update to another site or key; `jk self update` says in one line when a site or key that is not built in is in force |
| `jk daemon install-service` | A user-level systemd unit, LaunchAgent or logon task that starts jkd with the environment of the shell that installed it | Remove it with `jk daemon uninstall-service` |
| `jk dev` | Runs the commands the repository's `[dev.sidecars]` names (a `docker compose up`, a dev server) beside the program `jk run` would start, inside jkd, until the session ends: running it is your consent to them, as `jk run` is to the program. They and the program get your shell's environment and the `.env` files, less jk's own secrets (`internal/secrets`) | Nothing a sidecar or the program binds is confined by jk: a port is open to whom the process opens it (a compose file's `5432:5432` binds every interface); jk dev itself binds nothing and probes only the URLs the manifest names. Every process of the session, with its tree, is stopped when the session ends: Ctrl-C, the client gone, jkd stopping; a container engine stops its containers on the sidecar's soft signal (15 s of grace) and keeps what it keeps (a stopped container, a volume). On the agent channel a session cannot be started (the MCP `build` tool lists build verbs only; `POST /api/jobs`'s allow-list leaves `dev` out; one added through `[agent] http-verbs` gets jkd's minimal environment) |
| `jk trust plugin sha256:<hex>` | A third-party build plugin a project declares under `[java.plugins]`, pinned by path and sha256, may run: its jar's JVM forks beside the Java pack for its declared steps (`<home>/state/trusted-plugins.toml`, the Java-only jk's file and format) | Until you trust that digest nothing of the plugin runs: the member is refused before it is planned, with the command to run, and no class of the jar is loaded (no describe, no static initialiser). Only the jar's `jk-plugin.toml` is read, as data. Trust is by the jar's bytes, never by a name or a group: a rebuilt or swapped jar is untrusted again, and the fork runs jk's store copy that was hashed, not the project's file. `jk trust plugin` takes only a `sha256:`, and a trust list (plugins or URL prefixes) that is a link, belongs to another user or that its group or others may write trusts nothing; on Windows jk refuses a list, or a directory holding one, that someone other than you, the Administrators or SYSTEM owns or whose ACL grants another principal a write right (`Everyone: Modify`, or the `Authenticated Users: Modify` a home outside the profile inherits from `C:\`), naming the file and the principal, and makes the state directory it writes the lists into owner-only (a protected DACL). The Java pack never opens the plugin list itself: it asks jkd (`trust/plugins`), which makes that check on every platform (owner and mode on POSIX, owner and ACL on Windows, read through the open file's own handle, so the file checked is the file read) and hands the pack the entries it read from those bytes; a list jkd refuses trusts nothing, and the build's refusal names the file, the principal and the fix. `jk trust remove` revokes; the next build refuses even when it is cached and started at once (the trust list and the jar are read by content when their stamps moved). A declared plugin may not take the id, table or alias of one of jk's own plugins (in any case): its member is refused as its manifest is read, before its lock is resolved, so nothing of it and nothing of jk's plugin of that name runs for it. A trusted plugin always runs in a JVM of its own, whatever its id, and the worker asks jkd for the trust list and hashes the jar again just before it forks (no cache). Only jk's own lint and Quarkus plugins run inside the Java pack's host, a closed set loaded only from the pack's own plugin folder, by real path as the host found it at start: no path, `..` or link a project writes is taken for one of them. Neither of them can end the host's JVM: each call to `System.exit`, `Runtime.exit` or `Runtime.halt` in a class their loader defines is rewritten as it is defined to throw instead (the step fails; the host and the compiles in it go on), and the `in-host-plugins-never-exit` guard keeps such calls out of their sources but for their fork entry points, which run in JVMs of their own (a call made by reflection is not caught). Every process their code starts, on any thread it starts, belongs to the step and is killed when the step is cancelled. A trusted plugin is not sandboxed: it reads and writes everything you can and may use the network. Its environment holds only `PATH`, `HOME`, user, locale, temp and `JAVA_HOME` variables: no `JK_*` variable and no token |
| Open a repository you do not trust | Its build scripts, annotation processors, compiler plugins, tests, generators and package install scripts (`npm ci`) run as you when you or an agent build or test it, and its text reaches the agent. Once a workspace was built, a graph question (`jk code`, MCP `usages`, `find`, `query`) compiles changed and never-compiled members in the background, processors included. `jk import` of a Gradle build evaluates its build scripts (it says so first), with a minimal environment: `PATH`, `HOME`, user, locale, `TZ`, temp, proxy and `JAVA_HOME` variables and Gradle's user home, plus the names you list in `[import] env` or `JK_IMPORT_ENV`, never jk's own secrets; files its tools read themselves (`gradle.properties` in Gradle's user home, `settings.xml`) stay readable. A Maven import reads the POMs and runs no Maven. A Gradle or Maven wrapper's `distributionUrl` is used only as the official distribution of its version (the publisher's checksum on the official host; a wrapper pin that disagrees with the install jk verified is refused); any other URL is installed by its host and sha256 apart from jk's own installs and reused only by a wrapper that names the same digest | This is what the boundaries above exist for, and they do not sandbox builds |

## What the daemon reads, writes and sends

**Reads.**
- Your workspace: `jk.toml`, `jk-lock.toml`, `.env`, sources, and what the packs plan from (for
  the Java pack: `pom.xml`, Git's `HEAD` and refs).
- `<home>/config.toml` and `<home>/creds/`.
- JDKs and other toolchains where they are usually installed (`$JAVA_HOME`, `~/.jdks`,
  `/usr/lib/jvm`, …).
- Through the Java pack: the Maven local repository and `settings.xml`.

**Writes.**
- Under the home:
  - `cache/` (the content-addressed store, action records, packages);
  - `toolchains/`, `journal/`, `graph/`, `anchors/`, `packs/`, `creds/`;
  - `daemon/` (socket, tokens, log, all owner-only);
  - `versions/` and `bin/` (self update), `pack-payloads/` (a pack's files fetched on first use).
- In the workspace:
  - `target/` (build outputs, `target/jk-results.md`) and `jk-lock.toml`, each path judged as the
    kernel walks it from the workspace root first: a link on the way is refused (above);
  - source edits from the refactoring tools, with undo records under the home;
  - `jk.toml` from the dependency verbs;
  - `.idea`, `.vscode` and `.bsp` from `jk ide`;
  - project files from `new`, `import` and `export`;
  - agent host files from `jk agents`.

**Masks.** Output (events, the journal, `target/jk-results.md`) masks the values a `.env` declares
and those of credential-named variables a manifest takes from the environment, six characters or
longer. Another secret in your environment that a test prints is recorded as printed. Cache keys
hold a digest of each variable a step read, never its value. A record uploaded to the remote cache
names the variables and holds no digest of them; its key holds them only as an HMAC under the
team's key seed (above).

**Repository logins.** A repository's login (jkd's store, `<home>/creds`, then what the Java pack
looks up: the user configuration's inline credential, `JK_REPO_<ID>_*` from the shell that ran
`jk`, jk's login store, `settings.xml`, the forge's token) goes to that repository's origin with
jkd's own requests, and to one other place: a plugin step of jk's own whose resolver opens the
repository itself (Quarkus's augmentation; its lock closure). The plan names such a step's
repositories (realm and URL), never a login, since plans are cached, logged and shown. While the
step runs, its worker asks jkd for those logins (`worker/logins` on the worker's private pipe);
jkd answers only for a repository that step's action declared, only while it runs, and keeps the
answer out of every key, event, run record and cache record. The worker hands the logins to the
plugin in its own memory (an in-host plugin: lint, Quarkus) or on the forked plugin's standard
input, never in an argument, a variable, the spec file or the step's outputs. A third-party
plugin's step is never handed one, trusted or not: its action withholds them, jkd says only that a
login exists, and the step is refused naming the repository. Quarkus writes the routes, logins
included, to an owner-only file outside the step's scratch for the resolver it forks, and deletes
it when that fork returns.

**Sends.** Nothing that is not asked for: no telemetry, no analytics, no crash reports.
- **Toolchain downloads**: go.dev for Go; the Java pack's JDK feed. Each archive is checked against
  a sha256 from the catalog, or from a checksum file with an optional ed25519 signature. Plain-HTTP
  checksums without a signature are refused, and so are plain-HTTP archives nothing vouches for.
  The Java pack's build tools (Maven, Gradle, Kotlin, Node and its package managers) come from the
  origin your settings name, checked against the publisher's checksum or the registry's integrity,
  and are installed by version; one whose URL a repository chose (a wrapper's) is installed by its
  host and digest instead, never as that version. The archive's digest (the pin, the one accepted
  earlier, or the publisher's) is checked after the download, whichever host served the bytes:
  Maven Central's mirror below changes where a file comes from, never what it must hash to.
- **Package downloads** from Maven Central and the repositories a project names. They are checked
  against the digests the resolution recorded. sha1 is accepted where that is all a repository
  publishes. A lock is trusted on first use. For Maven Central the Java harness asks Google's
  mirror of it (`maven-central.storage-download.googleapis.com`) first, for release files and the
  `.sha1` that checks an unpinned one, and Central for version lists and what the mirror lacks.
  So on the first lock of an artifact (before a lock digest exists) the mirror vouches for its own
  bytes: a mirror that served wrong bytes with a matching wrong `.sha1` would not be caught, and
  the lock would then pin the wrong digest. That is weaker than before, when bytes from the mirror
  were checked against Central's `.sha1`, so two parties had to agree; https to both hosts and
  "trust on first use" are unchanged, and once a lock digest exists the mirror's answer no longer
  matters. `JK_CENTRAL_MIRROR=bytes` restores the former check (Central's `.sha1` for every
  unpinned file, at one Central request per file, which is what meets Central's rate limit; while
  Central refuses this host the mirror's checksum stands in, as it did before, and the run says
  so). `off` asks Central alone; a mirror you configure replaces both. A redirect from https to
  plain http is refused. These requests carry no credential for Central and the default client
  headers only (Go's `User-Agent`, nothing naming the user, host or project).
- **Publishing**, when you publish: Maven Central's Portal or the repository you name, with your
  stored credential.
- **The remote cache**, when configured: the records and blobs of shareable results, and the read
  sets of test results (names, never values); with no seed set, one request for the seed the
  service issues, at most once an hour.
- **Release checks**, when you run `jk self update`.
- **A pack's files**, the first time a project needs a pack whose files the release did not put in
  its archive (the Java pack's jars: `<release site>/<version>/jk-pack-java-<version>.tar.gz`, once
  per version), or when you run `jk pack install`. `--offline` refuses it.
- **OSV advisory queries**, when you run `jk audit`.

`--offline` (`JK_OFFLINE`) stops jkd's own package and toolchain downloads. It is not a network
sandbox for the code a build runs.

## Releases

A release (`docs/design/release.md`) is signed three ways:
- `LATEST` and `SHA256SUMS` with the project's ed25519 release key, as SSH signatures (namespace
  `jk-release`). Mandatory: the client and both installers refuse anything that does not verify
  against a key they trust, and install nothing when a check fails. The installers ask `ssh-keygen`
  (OpenSSH, already on macOS and Windows); `jk` checks the same signature itself.
  Its public half, the key 0.70.0 and later are signed with, is `BUILTIN_KEYS` in `install.sh`
  (the same in `install.ps1`'s `$BuiltinKeys`), built into the binaries from there.
- Each file `SHA256SUMS` lists with a Sigstore keyless signature from this repository's release
  workflow.
- SLSA build provenance.

`SHA256SUMS` lists the platform archives, the Java pack's archive (fetched on first use) and the
plugin SDK's file list (`jk-repo-<version>.sha256`, every file published on jumpkick.build/repo with
its digest). A platform archive's pack stub pins its pack archive's SHA-256 and size; the fetched
file is checked against that pin before anything is unpacked, by the extractor the self-update uses
(entries confined to the directory, regular files only, a size cap), so a mirror or a copy is as
good as the site and needs no key at fetch time. A redirect from https to http is refused.

The Windows executables are Authenticode-signed (Azure Artifact Signing) when the release
workflow's `artifact-signing` environment holds its identity; a release made without it says so in
its notes. The release key's private half signs only in the publish job, which needs a person's
approval (the `release` environment).

Every action in the workflows is pinned by commit. The release binaries are built without cgo, and
reproducibly: two builds of a commit from two paths are compared byte for byte before anything is
signed.

Downgrade protection: resolving the latest release refuses a signed `LATEST` that names a version
older than the installed one, or that was issued before the newest `LATEST` this home accepted
(`<home>/versions/latest-issued`), so a stale mirror or a replayed index cannot install an older
jk. Both installers refuse a `LATEST` issued before the one the home accepted too. A version asked
for by name (`jk self update 0.9.0`) may be older: that is your choice.

The release index (`latest/INDEX`, signed as `LATEST` is) is refused when it was issued before the
copy the home kept, or names no release line for the running jk's own version (an index older
than the release running cannot list it; development builds excepted). The kept copy is stored
with its signature and verified again at every read.

In CI (`CI` set), a project whose committed form the installed jk does not read runs the newest
signed release that reads it, beside the installed one (`docs/design/project-form.md`, "In CI the
project chooses the jk"). A repository thereby chooses a form, never a version, site or key: but
it can make a CI run the newest release of any form not yet marked defunct in the signed index.
Nothing time-based bounds that on the client; marking a form defunct is a deliberate signed step,
taken by policy two weeks after the form is superseded, and withdrawing a release is the control
for a flawed one (a withdrawn release is never chosen). A repository can also force jk not to
fetch, through its own offline setting: jk then goes by the withdrawals the home last verified, so a
repository can keep CI on what the home last knew (a release withdrawn since still runs), and each
such run says when withdrawals were last checked. Caching a jk home in CI caches its trust (the keys and
site in `config.toml`, `versions/`, the kept index): cache the whole home, `bin` included, or none
of it.

The home an update changes is the running binary's, never the environment's: the real path of the
executable must be `<H>/bin/jk`, and `H` is the home updated, its site and keys read only from
`H/config.toml` and the binary. When the real path of `JK_HOME` is not `H`, nothing is updated,
staged or swapped (`jk self status` says why), and `jk self update`, `rollback` and `activate`
refuse. Such a jk also recovers nothing in that home, reads no trial there and runs none of its
binaries: one entry point (`release.Own`) decides, and only what it returns can change what a home
runs (`bin`, `packs`, `versions`) or have the updater delete or fetch there (`pack-payloads`). A
build's own pack payloads are a cache: they are fetched into whatever home `JK_HOME` names. Every
change refuses unless the home is still the binary's and `bin`, `versions`, `packs` and
`pack-payloads` are real directories inside the real path of `H`, checked again once the lock is
held, and writes only through the home's real directory opened once, so a directory swapped for a
link afterwards cannot redirect a write. Every placement, a recovery's included, verifies the
version under the lock and checks each file as it copies it. A version is made current only when
its files match its `INSTALLED` record, the record's archive digest is in the release's
`SHA256SUMS` kept beside it, and that file's signature verifies with the binary's or the home's
keys: a directory laid out by hand is never made current. Version names are one strict syntax everywhere, never a path.

**Not done:**
- macOS notarization of the executables;
- reading credentials from the OS keychain.

## Hardening checklist

- Run jk as an account that owns only what it should build.
- Keep `<home>` (`~/.jk`) private; it holds the tokens and the credentials.
- `--no-http` if you use neither the dashboard nor MCP over HTTP (`jk mcp` over stdio needs the
  HTTP front today).
- Keep the agent host's jk rules as `jk agents` writes them; do not add `Bash(jk *)`, and do not let an agent answer its own decisions (`jk decide` asks).
- Leave `[agent] confine` and `[agent] confirm-outward` on; name extra roots instead of turning confinement off.
- Do not set `JKD_PPROF` or `JKD_HEAP_PEAKS` outside a debugging session.
- Keep `JK_GPG_PASSPHRASE` and `JK_CACHE_REMOTE_TOKEN` out of the shell an agent's jk inherits; set
  them for the one command that needs them.
- Treat a repository you did not write as code you are about to run, because building it does run
  it.
