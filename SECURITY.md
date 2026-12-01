# Security policy

## Reporting a vulnerability

Report it privately: open a GitHub security advisory at
<https://github.com/JumpKickOSS/jk/security/advisories/new>. Do not open a public issue, pull request
or discussion. Include the version (`jk --version -v`), the platform, and how to reproduce it. We
aim to acknowledge a report within three working days and to say then when a fix can be expected.

Supported versions: the latest release only, until 1.0.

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
    first dir the session bound; `bind` cannot leave it. Links are resolved before the check. A call
    with no session may name only the declared roots. The same holds for calls the `call` tool
    makes. A `jk` that a coding agent's CLI started (told by the variables those CLIs set:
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
  - Jobs started from MCP or HTTP get the daemon's minimal environment, not a client's
    (`internal/pipeline/doc.go`); an `env` in a `POST /api/jobs` body is dropped.
  - `config set` and presets are refused, and `disk` cannot `nuke`.
  - Toolchain uninstall asks a person through the decision queue, when the agent host supports
    asking (an MCP host without elicitation is taken at its word).

  A refusal tells the agent to ask you; it does not tell it how to lift the guard.

  **Not confined:** the HTTP token is your credential, not an agent's. Whoever holds it can use
  the dashboard's routes with any directory (`GET /api/project?dir=`, `/api/history?dir=`,
  `POST /api/jobs` within the verb allow-list) and answer decisions (`POST /api/decisions/{id}`),
  as the dashboard does for you. `jk mcp` reads it for the agent and keeps it out of the agent's
  configuration; an agent that can read your files can read it too. The `[agent]` table lives in
  the home, which an agent with a shell can edit like any of your files. The builds themselves are
  not sandboxed (below).

## Decisions that grant authority

Each of these hands out capability. None is a vulnerability; each is a choice whose risk is
yours once made.

| You do this | It grants | Note |
|---|---|---|
| Run the daemon (any jk command does) | Every process running as you can open its socket (`<home>/daemon/jkd.sock`, mode 0600 in a 0700 directory) and use every method | No peer-credential check, and no authentication beyond the socket's mode. A home whose path is too long for a socket puts it in `jk-<uid>` under `$XDG_RUNTIME_DIR` or the temp directory; the daemon and the client both refuse that directory unless you own it and nobody else can open it. On Windows (or `JK_DAEMON_TRANSPORT=tcp`) the transport is loopback TCP with an HMAC handshake over a token file only you can read |
| Leave the HTTP front on (the default) | Anything holding `<home>/daemon/jkd.http-token` can use the REST API, the dashboard and MCP at `/mcp` | It binds `127.0.0.1` only, and a non-loopback address is refused. Host checks (DNS rebinding) and Origin checks (cross-site pages) run before the token is read. No CORS headers are ever sent. A loopback port belongs to no user: on a machine other people log in to, the dashboard's origin (`http://127.0.0.1:<port>`) is only yours while jkd holds the port, so prefer `--no-http` there. Turn it off with `--no-http`, `JK_HTTP=0` or `[daemon] http = false` |
| `jk web` | Prints a URL carrying the token in its fragment; `jk web -O jsonl --with-token` prints the token | The dashboard keeps it in the browser's storage for that origin |
| `jk agents` (or `JK_AGENTS=all`) | Writes MCP and permission entries into the agent hosts' config files: `.mcp.json`, `.claude/settings.json`, Cursor, VS Code, Gemini (`"trust": true`), opencode, and AGENTS.md/CLAUDE.md | Claude Code may run jk's read, build, test and code verbs unasked (`Bash(jk build)`, `Bash(jk build *)`, … for each; the list is `agents.AllowedVerbs`). `publish`, `release`, `install`, `uninstall`, `image`, `self`, `repo`, `auth`, `decide`, `trust`, `daemon`, `tool` and `agents` go in `permissions.ask`, which wins over a broader allow rule of yours; every other verb asks as the host's default does. The every-verb `Bash(jk *)` older jk wrote is taken out. MCP's tools are allowed (`mcp__jk`): their outward jobs wait on a decision (above) |
| `jk repo login` | Stores a registry or publishing credential in `<home>/creds/` (owner-only; refused when group or others can read it) | Sent only to the origin it is bound to. The CLI writes the file, so the secret never crosses the socket |
| `JK_GPG_PASSPHRASE`, `JK_CACHE_REMOTE_TOKEN` in your environment | Publishing signatures and remote-cache writes | The passphrase goes only to the publish action, in the environment of the job that asked for it; no process jkd keeps running holds it, the daemon included. The remote-cache token stays in the daemon's environment (its remote cache reads it) and reaches no pack host, worker, job or app (`internal/minenv`: `Of`, `ForChildren`; a CLI job's environment drops it, and drops the passphrase unless the job publishes). Every other `JK_*` variable still reaches them. A publish from MCP carries no environment, so it signs nothing |
| `JK_CACHE_REMOTE` / `[cache] remote` (user settings only, never a project's) | Reads of action outputs from that service; uploads only under CI or `remote-write`, never for a pull request (told by GitHub, GitLab, CircleCI and Buildkite variables: on another CI, set `JK_CACHE_REMOTE_WRITE=0` for untrusted runs) | Keys are computed here and every blob is checked against its digest, but which outputs a key maps to is the service's word: write access to it is the power to run code on every machine that reads it |
| `JKD_PPROF=host:port` | Go profiling on loopback, including heap contents (your source) and the command line, to a request carrying the HTTP token (`Authorization: Bearer`, or `?token=`) | Opt-in diagnostics. Any local user can reach a loopback port, so the token is required |
| `JKD_HEAP_PEAKS=<dir>` | Heap profiles written to that directory, readable by others (0755 directory, default file mode) | Opt-in diagnostics |
| `JK_DAEMON_EXE`, `--packs`, `JK_PACKS`, `<home>/packs` | Which executables the client starts as the daemon, and which pack hosts the daemon starts | Whoever can write these paths runs code as you |
| `JK_RELEASES_URL`, `JK_RELEASE_KEYS`, `[release] trusted-keys` | Where `jk self update` and the installers fetch from, and which ed25519 keys they trust | The signatures are always checked, whatever the URL. A key you add is trusted as much as the built-in ones |
| `jk daemon install-service` | A user-level systemd unit, LaunchAgent or logon task that starts jkd with the environment of the shell that installed it | Remove it with `jk daemon uninstall-service` |
| `jk trust plugin sha256:<hex>` | A third-party build plugin a project declares under `[java.plugins]`, pinned by path and sha256, may run: its jar's JVM forks beside the Java pack for its declared steps (`<home>/state/trusted-plugins.toml`, the Java-only jk's file and format) | Until you trust that digest nothing of the plugin runs: the member is refused before it is planned, with the command to run, and no class of the jar is loaded (no describe, no static initialiser). Only the jar's `jk-plugin.toml` is read, as data. Trust is by the jar's bytes, never by a name or a group: a rebuilt or swapped jar is untrusted again, and the fork runs jk's store copy that was hashed, not the project's file. `jk trust remove` revokes; the next build refuses even when it is cached and started at once (the trust list and the jar are read by content when their stamps moved). A declared plugin may not take the id, table or alias of one of jk's own plugins (in any case): its member is refused as its manifest is read, before its lock is resolved, so nothing of it and nothing of jk's plugin of that name runs for it. A trusted plugin always runs in a JVM of its own, whatever its id, and the worker reads the trust list and hashes the jar again just before it forks (no cache). Only jk's own lint and Quarkus plugins run inside the Java pack's host, a closed set loaded only from the pack's own plugin folder, by real path as the host found it at start: no path, `..` or link a project writes is taken for one of them. A trusted plugin is not sandboxed: it reads and writes everything you can and may use the network. Its environment holds only `PATH`, `HOME`, user, locale, temp and `JAVA_HOME` variables: no `JK_*` variable and no token |
| Open a repository you do not trust | Its build scripts, annotation processors, compiler plugins, tests, generators and package install scripts (`npm ci`) run as you when you or an agent build or test it, and its text reaches the agent. Once a workspace was built, a graph question (`jk code`, MCP `usages`, `find`, `query`) compiles changed and never-compiled members in the background, processors included. `jk import` of a Gradle build evaluates its build scripts | This is what the boundaries above exist for, and they do not sandbox builds |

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
  - `versions/` and `bin/` (self update).
- In the workspace:
  - `target/` (build outputs, `target/jk-results.md`) and `jk-lock.toml`;
  - source edits from the refactoring tools, with undo records under the home;
  - `jk.toml` from the dependency verbs;
  - `.idea`, `.vscode` and `.bsp` from `jk ide`;
  - project files from `new`, `import` and `export`;
  - agent host files from `jk agents`.

**Masks.** Output (events, the journal, `target/jk-results.md`) masks the values a `.env` declares
and those of credential-named variables a manifest takes from the environment, six characters or
longer. Another secret in your environment that a test prints is recorded as printed. Cache keys
hold a digest of each variable a step read, never its value, and nothing of them is uploaded.

**Sends.** Nothing that is not asked for: no telemetry, no analytics, no crash reports.
- **Toolchain downloads**: go.dev for Go; the Java pack's JDK feed. Each archive is checked against
  a sha256 from the catalog, or from a checksum file with an optional ed25519 signature. Plain-HTTP
  checksums without a signature are refused, and so are plain-HTTP archives nothing vouches for.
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
- **The remote cache**, when configured.
- **Release checks**, when you run `jk self update`.
- **OSV advisory queries**, when you run `jk audit`.

`--offline` (`JK_OFFLINE`) stops jkd's own package and toolchain downloads. It is not a network
sandbox for the code a build runs.

## Releases

A release (`docs/design/release.md`) is signed three ways:
- `LATEST` and `SHA256SUMS` with the project's ed25519 release key. Mandatory: the client and both
  installers refuse anything that does not verify against a key they trust, and install nothing
  when a check fails.
- Each archive with a Sigstore keyless signature from this repository's release workflow.
- SLSA build provenance.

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
