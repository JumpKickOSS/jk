# Changelog

One `## <version>` section per release, newest first, written before the tag is pushed. The
release build refuses a version with no section here (`scripts/release/build.sh`), and the
GitHub release's notes are that section (`scripts/release/publish.sh`).

## 0.70.0

The first release of the Go JumpKick: the client `jk`, the daemon `jkd` and the `GOCACHEPROG`
helper, static binaries for Linux, macOS and Windows on amd64 and arm64, with the Java harness
(JumpKick Java) in every archive. It replaces the Java-only jk (0.60 and earlier, now
`JumpKickOSS/jk-java`), whose clients do not update into it: install it fresh.

```
curl -fsSL https://jumpkick.build/install.sh | sh          # Linux, macOS
irm https://jumpkick.build/install.ps1 | iex               # Windows
```

**What it is.** A workbench for coding agents and the people who direct them: one daemon that
builds, tests and answers questions about the code, through the CLI, an MCP server, a dashboard
and an HTTP API. Languages in this release: Java, Kotlin and Groovy through JumpKick Java (jk's own
build: action cache, incremental compiles, test selection, toolchains, packaging, publish), and Go
at intercept depth (`go build` and `go test` stay the truth; jk shares their cache and reads their
results). A repository with a `go.mod` needs no `jk.toml`.

**What works** (each proven by a test through the real binaries; `docs/plan.md`, Status):
- Build, test, run, history, results, details, flaky and slowest, with one scheduler and one
  content-addressed cache across Java and Go in the same workspace.
- The code graph: exact facts from javac, kotlinc, groovyc and `go/packages`, references bound
  across Java, Kotlin and Groovy; outline, usages, find and impact; every answer states its tier and
  what it could not read (a file no extractor reads counts as unread).
- Rename, proven by re-checking the edited code; anchors for environment and
  configuration; stale anchors reported after a build.
- MCP for agent hosts (fourteen wired by `jk agents`), the off-list tools through `skill` and
  `call`, safe-edit tokens; the dashboard with its assets in the binary.
- Dependency editing (`add`, `remove`, `lock`, `update`, `outdated`, `why`, `deps`), `install`,
  `publish` to Maven repositories with GPG signatures, `native`, `format`, `guard`, `audit`, `deny`,
  SBOMs, IDE sync (BSP, IntelliJ, VS Code). Many of these are partial against the Java-only jk's
  flags and options; `docs/parity.md` says which, row by row.
- `jk self update` and `jk self rollback`, verified against the release key; a stale or replayed
  release index and a tampered archive are refused. The daemon as a user service on Linux
  (systemd).

**Measured against the Java-only jk** on its own source tree (`e2e/BENCH.md`): faster on the cold
build, no-op, body edit, test suite, guard, install, restarts and graph creation; the compiler's
memory is a fifth of the old one's. Slower on `format --check`, the wide rename on a just-built
tree, idle CPU and the test suite's peak memory; jkd's memory with a graph loaded is over its
target.

**What does not work yet** (`docs/parity.md`: 28 absent and 148 partial of 276 rows):
- Git and path dependencies, precise affected-test selection, multi-release jars, Quarkus,
  Android, JavaFX; `dev`, `jshell`, `compile`, the `node`/`npm` and `mvn`/`gradle` passthroughs,
  plugin-declared verbs.
- Driving an unmodified Maven or Gradle build (the next thing after this release).
- macOS and Windows: the checks and the end-to-end suite passed on both, but the self-host build
  has run on neither; the user service is systemd only (no launchd or Task Scheduler).
- No JDK ships: the Java harness needs JDK 25 or later and installs one when none is found.
- The macOS binaries are not notarized (a browser download is quarantined; `curl` and the
  installers are not). The Windows executables are Authenticode-signed when the release's
  signing identity is configured; the release page says when they are not.
- Homebrew and Scoop manifests (`jk.rb`, `jk.json`) are in the release; no tap or bucket
  publishes them yet.

**Verifying a download.** `SHA256SUMS.sig` and `latest/LATEST.sig` are ed25519 signatures by the
release key that the installers and `jk` build in; each archive and `SHA256SUMS` also carries a
Sigstore bundle (`<file>.sigstore.json`, keyless, this repository's release workflow) and SLSA
build provenance (`gh attestation verify <file> --repo JumpKickOSS/jk`).
