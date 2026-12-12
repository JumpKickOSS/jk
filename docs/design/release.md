# Releases of the Go jk: build, sign, publish, install, update

Status (2026-12-06): 0.71.0 is released and is the latest; 0.70.2 is still served; 0.70.0 and 0.70.1 were
released and then withdrawn (`docs/plan.md` Status). Each went through the same runbook, steps 8–15. Steps 1–7 of the runbook
are done (the key, the GitHub environments and secrets, the public key in the installers and the
binaries, Authenticode rehearsed on GitHub). `scripts/release/rehearse.sh` runs steps 8–15 here
against a local file server standing in for jumpkick.build, with a throwaway key, and updates the
real previous release (its published binary, verified) to the candidate (results in the runbook
below). The release workflow's build job can be rehearsed on GitHub without publishing
("Rehearsing the release workflow"). The Java pack's jars are their own archive, fetched on first use; the plugin SDK
is published with the release into jumpkick.build/repo; the Homebrew formula and the Scoop manifest
are generated from the signed `SHA256SUMS` and committed by hand into jk's own tap and bucket
(`JumpKickOSS/homebrew-tap`, `JumpKickOSS/scoop-bucket`; they hold 0.70.2 until the operator commits
0.71.0's files), from the release's
files by `scripts/release/channels.sh` ("Homebrew tap and Scoop bucket").

## The site

```
<base>/latest/LATEST                       version <v>\nissued <unix-seconds>\n   (exactly two LF lines)
<base>/latest/LATEST.sig                   SSH signature over LATEST (ed25519, namespace jk-release)
<base>/<v>/SHA256SUMS                      "<64 lowercase hex>  <name>\n" per archive, sorted, no duplicates
<base>/<v>/SHA256SUMS.sig                  SSH signature over SHA256SUMS (ed25519, namespace jk-release)
<base>/<v>/jk-<v>-<os>-<arch>.tar.gz       linux, darwin × amd64, arm64
<base>/<v>/jk-<v>-windows-<arch>.zip       windows × amd64, arm64
<base>/<v>/jk-pack-java-<v>.tar.gz         the Java pack's jars, plugin bundles and guard packs (every platform)
<base>/<v>/jk-repo-<v>.sha256              "<64 hex>  <path>" of every file of the plugin SDK under <repo>
<base>/<v>/<file>.sigstore.json            Sigstore bundle (cosign keyless) for each file SHA256SUMS lists, and SHA256SUMS
<base>/<v>/jk.rb, jk.json                  the Homebrew formula and the Scoop manifest of the version

<repo>/cc/jumpkick/<artifact>/<v>/<artifact>-<v>.jar, -sources.jar, .pom   (+ .sha1, .md5, .sha256)
<repo>/cc/jumpkick/<artifact>/maven-metadata.xml                            every version published
```

`<repo>` is `https://jumpkick.build/repo`, JumpKick's Maven repository (below, "The plugin SDK").

`<base>` is `https://jumpkick.build/releases` unless `JK_RELEASES_URL` says otherwise. A version
directory never changes once published (`publish.sh` refuses to overwrite one with other bytes).
`LATEST` is the one pointer that moves, and it is uploaded last. The GitHub release for tag
`v<v>` carries the same files. The SLSA build provenance is a GitHub artifact attestation
(`gh attestation verify <file> --repo <owner/name>`).

### What an archive holds

```
bin/jk                                      (.exe on Windows): the client, the daemon and the Go cache helper
LICENSE, NOTICE, THIRD_PARTY_NOTICES.md
packs/java/pack.json, describe.json, agents/, THIRD_PARTY_NOTICES.md, payload.json
```

and the Java pack's own archive, the same bytes for every platform:

```
jk-pack-java-<v>.tar.gz: lib/*.jar, plugins/**, guards/**, THIRD_PARTY_NOTICES.md
```

What a pack ships is the pack's own `dist.toml` (globs, its notices file, and `payload`: which of those files are fetched on first use). A glob that
matches nothing fails the build, so a release never ships half a pack.

Measured on 0.70.0 (2026-12-01, `jk-dist build` of all six platforms here):

| | before (pack in every archive) | after (pack fetched on first use) |
|---|---|---|
| linux amd64 / arm64 | 134.3 / 132.4 MB | 27.0 / 25.1 MB |
| darwin amd64 / arm64 | 134.6 / 133.3 MB | 27.3 / 25.9 MB |
| windows amd64 / arm64 | 138.9 / 136.6 MB | 28.7 / 26.4 MB |
| the Java pack | in each of the six | `jk-pack-java-0.70.0.tar.gz`, 107.4 MB, once |
| one release on the site | 810 MB | 268 MB |

A Go-only user downloads 25–29 MB instead of 132–139 MB. A Java user downloads the same total as
before, in two parts. A shipped pack must describe itself as the release's version
(`dist.CheckPackVersion`: the Java pack's `PackHostMain.VERSION`), or the build fails. The
dashboard's vendored assets add 21.7 MB to `jk` (the daemon's part of it).

**What the Java pack's jars need.** They are platform-independent (no native file in `lib/`,
`plugins/` or `guards/`) and are built once, by the pack host's Java build (`packs/java/assemble.sh`
from `server/pack-host`), then packed once; nothing in the pack is per platform. A pack built
anywhere but a clean checkout of the tag names
jk's own jars `<artifact>-<v>-SNAPSHOT.jar` and reports that version inside; `build.sh` refuses
such a pack (`JK_RELEASE_SNAPSHOT_PACK=1` lets a rehearsal through, loudly).

Two things about the jars are not covered:
- **Jar reproducibility is not checked.** `build.sh` compares two packings of the same jars, not two
  builds of the jars.
- **No JDK ships.** At run time the pack host needs a JDK 25 or later (`toolchainRequest: 25` in
  `pack.json`). jkd finds one, or downloads the platform's Eclipse Temurin 25 that
  `packs/java/host-jdk.json` pins by sha256 (`host.toolchainDownloads`; in the stub, so it is read
  before the payload). Before a tag, `JK_E2E_NETWORK=1 go test ./packs/java -run TestHostJDKTable`
  holds the pins to Adoptium's checksums (refresh with `JK_HOST_JDK_REFRESH=1` when a security
  update of 25 is out).

**How a pack is found.** `jkd` looks for packs in this order:
1. `--packs` and `$JK_PACKS`;
2. the `packs/` beside the `bin/` its own executable is in, through symlinks;
3. `<home>/packs`.

The second is how a package manager's install, which owns its files, reaches its pack:
- Homebrew keeps the archive in `libexec/` and links `bin/` into the prefix.
- Scoop shims `bin\*.exe` and keeps `packs\` beside it.

`jkd` reads these directories once, when it starts. A table named for a pack it did not load is
refused at its line, saying why when it knows:
- The pack is in one of the directories now: it came after this daemon started, and `jk daemon
  restart` loads it. `jk pack install <pack>` stops (draining) a running daemon that lacks the pack,
  so the next command starts one that has it.
- The pack is one this release ships: the release build stamps the names of the packs its archives
  carry into the binary (`release.Packs`, as it stamps `BuiltinKeys`). A home without it was not
  installed from this release (a `JK_HOME` at a fresh directory, the binary run from elsewhere);
  the message says the pack is not installed and that `jk self update <this version>` installs the
  release, its packs with it. `jk pack install <pack>` says the same.
- Otherwise the name is not jk.toml's (a development build records no packs).

### The Java pack on first use

A pack directory with a `payload.json` is a stub (`internal/release/packpayload.go`). Its host runs
from `<home>/pack-payloads/<pack>/<v>/`: the payload archive unpacked there with a copy of the stub
beside it, and `.payload` (the archive's digest) written last. A pack without `payload.json` (a
checkout's assembled pack, anything `JK_PACKS` names) runs where it is, as before: the self-host
build, the e2e suites and a developer's tree never fetch.

- **When.** The first time the pack's host starts (`pack.Config.PackDir`, called from the host's
  start, so every path that starts a host fetches: a build, a graph question, MCP). In a job the
  download is a live progress row, and two operational notes (`jk-results.md`, `-O jsonl`, MCP, a
  terminal under `-v`) say `first use of the java pack 0.70.0: fetching jk-pack-java-0.70.0.tar.gz
  (102 MiB) from <url>, once for this version` and where it is installed. A request that is not a
  job (`jk new`) reports it as `daemon/progress`: on a terminal one row with a bar that settles to
  `✓ Download  java pack 0.70.0 102.4 MiB took 5.2s`; on plain output `jk: * Download > java pack
  0.70.0: 102.4 MiB from <host>` and `jk: + Download > java pack 0.70.0 102.4 MiB - took 5.2s`; on
  `-O jsonl` a `download` record with the URL and the directory. A Go-only workspace never starts
  the Java host and never fetches.
- **Ahead of time.** `jk pack install java` (CI images, a machine about to go offline);
  `jk pack install java --from <file>` (an air-gapped machine given a copy of the archive);
  `install.sh --with-java` (or `JK_INSTALL_WITH=java`) and `install.ps1` with `JK_INSTALL_WITH=java`,
  which check the archive against the signed `SHA256SUMS` and then run `jk pack install --from`.
  `jk pack list` says, per pack, whether it is complete, installed, or fetched on first use.
- **Trust.** The stub pins the archive's SHA-256 and size; the stub came from a platform archive
  verified against the signed `SHA256SUMS`, which lists the pack archive too. The fetched file is
  checked against the pin before a byte of it is unpacked, by the extractor the self-update uses
  (every entry inside the directory, regular files only, 4 GiB in all). A redirect from https to
  http is refused. No key is needed at fetch time, so a mirror or a copy serves as well as the site;
  `jk-dist verify` checks that every stub's pin is what `SHA256SUMS` lists.
- **Where from.** `<site>/<v>/jk-pack-java-<v>.tar.gz`, the site being the job's `JK_RELEASES_URL`,
  else jkd's, else `https://jumpkick.build/releases`. A mirror of the release site serves a company
  network; `JK_PACKS=<dir>` names an unpacked pack directory (a developer's assembled pack).
- **Failures.** No network: the build stops with `the java pack 0.70.0 is not on this machine and
  could not be fetched from <url>: <why>; fetch it with jk pack install java while online; on a
  machine without the network, copy jk-pack-java-0.70.0.tar.gz from the release site and run jk pack
  install java --from <file>; JK_RELEASES_URL names a mirror of the release site, and JK_PACKS a
  directory holding an unpacked java pack`. An offline build (`--offline`) refuses without trying.
  A digest that differs: refused, the download deleted, nothing unpacked. An interrupted download:
  the partial file stays beside the destination and the next attempt resumes it with a range
  request (or restarts on a server that ignores ranges); a pack directory appears only by a rename
  once complete. Two daemons (or a daemon and `jk pack install`) at once: a file lock per pack and
  version; the second finds the first's install. Each is a test in
  `internal/release/packpayload_test.go` (`TestPackPayloadFirstUse`, `…NoNetwork`,
  `…DigestMismatch`, `…Interrupted`, `…Race`); `TestReleaseShipsJavaPack` (slow) builds and tests a
  Java project through a first-use fetch from a served release, after a refused offline first use,
  and again from a package manager's layout.
- **Upgrades.** A binary loads only the payload its own stub names. `jk self update` installs the
  new version and, when the home holds a payload of another version of a pack (it uses that pack),
  fetches the new version's at once (a failure only says the first build will); it then removes the
  payloads of versions that are neither current nor the rollback target. `jk self rollback` finds
  the previous version's payload still there.
- **Package managers.** The formula and the manifest install the platform archive; the payload goes
  to the user's `~/.jk/pack-payloads` on first use, as for an installer's home (their caveats say
  so). They own every file they install; the payload is jk's, like the store.

`TestReleaseShipsJavaPack` builds from both layouts with no home packs.

## Building: `jk-dist` and `scripts/release`

`go run ./internal/release/cmd/jk-dist` has nine subcommands:
- `build`: cross-compiles and packs (a pack's payload into its own archive; `-extra` files published
  as they are and listed in `SHA256SUMS`).
- `sign`: writes the ed25519 files.
- `verify`: checks a site as a client does, plus every archive and every platform.
- `manifests`: writes the Homebrew formula and the Scoop manifest.
- `notices`: regenerates `THIRD_PARTY_NOTICES.md` (`-check` in CI).
- `keygen`: makes a key pair (`-out` the private file, `-pub` the public one; then nothing is printed).
- `windows-exes` and `swap-signed`: the Windows executables out of the archives for Authenticode, and
  the signed ones back in (below).
- `sdk`: the plugin SDK the Java tree built, laid out for the Maven repository, and its file list
  `jk-repo-<v>.sha256` (below, "The plugin SDK").

The release workflow runs the scripts in `scripts/release`:
- `build.sh VERSION SITE`
- `sign.sh VERSION SITE --latest`
- `publish.sh VERSION SITE`
- `verify.sh [VERSION]`
- `notes.sh VERSION` (the `CHANGELOG.md` section), and for the orchestrator `upload-site.sh VERSION DIR`,
  `upload-repo.sh VERSION REPO_DIR`, `hosting.sh STAGE JAVA_REPO [--deploy]`,
  `channels.sh VERSION DIR OUT` (the tap's and the bucket's files, below) and
  `rehearse.sh SCRATCH [JAVA_REPO]` (the whole flow against a local site, before the tag)

**Reproducible from the commit.** A build:
- refuses a dirty tree;
- builds with `CGO_ENABLED=0 -trimpath -ldflags "-s -w -buildid= -X main.version=<v>"`, plus
  `GOAMD64=v1` and `GOARM64=v8.0`;
- writes archives with entries sorted, every time set to the commit's (`SOURCE_DATE_EPOCH`), and no
  owners.

`build.sh` then builds again from a fresh clone at another path and fails unless both `SHA256SUMS`
are identical. Its first run here caught `cmd/jk/wrapper/jk.bat`, an embedded file, changing with
the checkout's line-ending conversion. Batch files are now `-text` and committed with CRLF.

`TestBuildIsReproducible` (`JK_TEST_REPRODUCIBLE=1`) does the same for one platform. The Go
toolchain version is part of the input: `go.mod`'s `go` line and `GOTOOLCHAIN=local` in CI.

**No cgo.** Every binary is static Go. One host builds all six platforms; here, all six built twice
took 1 min 53 s at load 34.

## Signing

1. **ed25519, mandatory.** The clients and both installers check `LATEST.sig` and `SHA256SUMS.sig`
   before they use anything those files name, and an update with no trusted key is refused. Each
   file is an SSH signature (PROTOCOL.sshsig): namespace `jk-release`, hash sha512, the ed25519
   release key. The installers check it with `ssh-keygen -Y verify` (OpenSSH 8.0 or later, which
   macOS and Windows already ship; Linux installs `openssh-client`). `jk` checks the same bytes
   with `crypto/ed25519` and does not run `ssh-keygen`. A raw ed25519 signature is refused.
   The trusted keys are the union of:
   - `JK_RELEASE_KEYS`;
   - `[release] trusted-keys` in `<home>/config.toml`;
   - the keys built in.

   The built-in keys are stamped into the binaries at build time. `jk-dist build -keys`, defaulting
   to `$JK_RELEASE_KEYS`, sets `release.BuiltinKeys` with `-X`. The build fails unless `install.sh`'s
   `BUILTIN_KEYS` and `install.ps1`'s `$BuiltinKeys` name the same keys, so the installers and the
   binaries can never trust different keys. `build.sh` takes the keys from `install.sh`'s
   `BUILTIN_KEYS` unless `JK_RELEASE_KEYS` is set, and refuses to build with none. `sign.sh` refuses
   to run without `JK_RELEASE_SIGNING_KEY` (the `release` environment's secret, readable only by the
   approved publish job) or `JK_RELEASE_SIGNING_KEY_FILE`, and fails when the key's public half is
   not one the installers build in. Signing is idempotent: a valid signature is kept. The key is
   made by `jk-dist keygen -out FILE -pub FILE`, which prints nothing.

   A signed `LATEST` can still be an old one. The client and both installers record the newest
   `issued` they accepted (`<home>/versions/latest-issued`) and refuse an earlier one; the client
   also refuses a `LATEST` naming a version older than the installed one. A version asked for by
   name is the user's choice.
2. **Sigstore keyless, as evidence.** `cosign sign-blob --bundle` signs each archive and
   `SHA256SUMS` with the release workflow's OIDC identity, so a third party can check where a file
   came from without trusting the release key. This is mandatory on CI (`CI=true`) and skipped
   locally when cosign is absent. `verify.sh` pins the certificate identity to
   `https://github.com/<repo>/.github/workflows/release.yml@refs/tags/v…` and the issuer to GitHub's.
3. **SLSA provenance.** `actions/attest-build-provenance` produces SLSA v1 provenance, signed
   through Sigstore, for the archives and `SHA256SUMS`. It is checked with
   `gh attestation verify --signer-workflow`.

`.github/workflows/verify-release.yml` re-verifies all three daily and on request (runbook step 13),
for `LATEST` and every GitHub release; it is enabled and has passed for 0.70.0 and 0.70.1.

## CI

`.github/workflows/ci.yml`. Every push and pull request runs two Linux jobs side by side, so a push
is never held up by slow runners:
- `checks`: `scripts/ci/checks.sh`: `go test -race -short` of every package but e2e (whose jk is
  not race-built, so the detector would check only the test binary) with
  `GORACE=atexit_sleep_ms=0` (a race-built helper otherwise sleeps a second at exit), and beside it
  gofmt, vet (all three GOOS on Linux), the notices check, shellcheck, an `install.ps1` parse and
  the dashboard's node suites (`web/test`).
- `guard`: `scripts/ci/gate.sh guard`: the pinned Java jk's `jk guard` over `packs/java/jvm` (house
  rules, `KeyContract` tokens, size caps; with `CI` set an unformatted file fails it).

Once a day and on request it runs everything else:
- the checks on macOS and Windows;
- `scripts/ci/units.sh`: every package but e2e without `-short` and without the race detector (the
  whole-tree graph tests, the syntactic tier's recall on this repository, the long overlay and
  mapped-base runs);
- `scripts/ci/e2e.sh`: the budgeted walls of the small builds in a step of their own, every test
  alone (`JK_E2E_PERF=1`, `e2e/walls_test.go`), then the e2e suite in parallel on all three, then
  `e2e/perfgate` over the metrics both recorded;
- the Java job: assembles the pack (`scripts/ci/java-pack.sh`), runs the e2e and pack Go suites with
  it, and passes the pack on as an artifact;
- the pack's own Java suite (`scripts/ci/gate.sh packtests`, `scripts/ci/java-pack-tests.sh`) under
  `JK_WORKER_BUDGET_MB`, the pinned jk's lease budget for its workers and test JVMs, so it fits a
  hosted runner's 16 GiB;
- the plugin batteries (`JK_E2E_NETWORK=1`, the e2e tests named `TestJavaQuarkus`,
  `TestJavaHibernate`, `TestJavaJavaFX`, `TestJavaLint`, `TestJavaThirdPartyPlugin`,
  `TestJavaGrails` and `TestJavaPlugin*`, chosen by that pattern);
- the slow tests (`-tags slow`) and the other network-gated tests;
- the self-host build of jk's tree with the performance gate (`scripts/ci/selfhost-perf.sh`, given
  the commit the newest earlier daily run whose self-host job passed measured, found in the
  workflow's own run history, so the run names the commits it covers). Its budgets are in
  `e2e/perf-budgets.toml`, each with its dated reason (`set`), set from a series on the 24-thread
  workstation: there (`scripts/ci/selfhost-perf.sh`, or any quiet box) every row is judged by its
  absolute `max`. A 4-vCPU hosted runner cannot hold the workstation's seconds: the job first
  builds the same tree with the Java-only jk 0.60.0 the build home pins (`TestSelfHostJavaOnly`),
  and the cold, ABI-edit and after-idle walls are judged by `ratio` (1.0, 1.0, 0.5) × that arm's figure on
  the same runner (`against`), printed beside ours; `max` is not consulted for a row whose arm was
  measured. On CI the gate proves jkd is no slower than the Java-only jk on that machine. The first
  Go build in the e2e jobs is held the same way to 1.5 × go alone on the runner, measured right
  after it while nothing else runs. `JK_PERF_SCALE` scales the other wall budgets and
  `JK_PERF_RUNNER` names a quieter runner. perfgate names the limit each row was judged by, marks
  a row at 90% of its limit or more NEAR (not a failure) and counts those in its summary line.

The jk that builds `packs/java/jvm` is the released Java jk that `packs/java/jvm/.jk/ci/` pins by
version and SHA-256, downloaded into a private build home by `packs/java/build-home.sh`; no job
needs a repository variable or an installed jk. That build home (the jk, its store with every
package the tree and the test fixtures resolved, its action cache) is kept with `actions/cache`,
keyed on the pin and `packs/java/jvm/jk-lock.toml`: the daily Java suite saves it, every other job
restores it, and the push-time guard saves one only when there was none. The Go suites in CI copy
the fixtures' packages from that store (`packs/java/test-seed.sh`); what is not there jkd fetches.

A push or pull request cancels the run it supersedes on its ref; a daily or on-request run is in a
group of its own and is never cancelled by a push. Every job has a timeout, the workflow's token
reads contents only, no job of `ci.yml` reads a secret, and every action is pinned by commit.

### The merge gate

`scripts/ci/gate.sh [--tier merge|batch] [--all] [stage...]` is what a branch passes before it
lands on `main` (the merge tier, the default); CI runs single stages of it. The merge tier runs
only the stages the change reaches: `scripts/ci/affected.sh` maps the files that differ from the
merge base with `JK_GATE_BASE` (default `origin/main`), committed or not, to stages by path
(documents → `checks`, whose unit tests replay from Go's test cache but for those that read the
changed file; `web/` → `checks` and `windows`; the Java tree → everything but `windows`; Go code
under `internal/`, `cmd/`, `protocol/` and the hosted packs → everything but `guard` and
`packtests`; `e2e/` → everything but those and `windows`; a path the map does not name, `go.mod`,
or the gate itself → everything; a stage that runs against the pack brings `assemble`). Product
code on the self-host build's hot path (`cmd/jk`, `internal/daemoncmd`, the daemon, pipeline, workspace, pack,
scheduler, process, action, store, file-stamp, journal, rpc and transport packages, the Java pack
host and the modules it compiles with, and the tree's `jk.toml` and lock; not their tests; the list
and why in `affected.sh`) also brings `perf`, which runs in place of `selfhost`. The gate
prints what it chose and for which file, and lists every stage it skipped with its reason at the
end; `--all` runs every stage. `scripts/ci/affected-test.sh` (a step of `checks.sh`) holds the
map to a table of the last twenty merges and a few made-up changes, and checks that each choice
includes every stage whose tests reach one of the change's files (`go list -deps -test`: the
files compiled or embedded, and the tested packages' `testdata`). This is the one place the gate
trades proof for time; the batch tier runs every stage, always, and a passing batch run of the
whole tier records its tip in `JK_GATE_STATE` (`last-batch`); every merge-tier run then says how
many merges (runs of commits landed within a minute of each other) reached `JK_GATE_BASE` since,
and warns past five. It refuses a tree in the middle of a rebase, merge or cherry-pick or holding a
conflict marker. Each stage's exit status, wall time and log (`JK_GATE_LOGS`, default
`target/gate/logs`) are reported as it ends, the failing tests are listed, and the gate fails when
any stage or the working tree changed; a selected stage that could not run is listed with its
reason at the end, as not proven by that run. `assemble` (`packs/java/assemble.sh`) runs first; then
five lanes side by side: `guard` (the build home's engine stopped first; `build-home.sh --stop` returns
once it has exited); `checks`; `suites`
(`go test ./e2e ./packs/java/...`); `longtmp` (the tests about temp-path length, `cmd/jk`,
`internal/tui` and the e2e output goldens, under a long `TMPDIR` as on a
hosted runner); `windows` (below). After the lanes, each alone: `packtests`, in the guard's engine (its tests carry their
own time limits); then `selfhost` (`TestSelfHostJavaTree`'s correctness legs, network on, under
`flock $JK_GATE_SELFHOST_LOCK` when set: the cold build, a no-op from the plan cache, a body edit
compiling one member, an ABI edit compiling its dependents). Those stages judge no timing: run
beside other work, a wall says nothing. The self-host walls and memory peaks are
`scripts/ci/selfhost-perf.sh`'s (the `perf` stage, last and alone: for a merge on the hot path, and
once per batch of merges and before a release, on a quiet machine): `TestSelfHostJavaTree` with `JK_E2E_SELFHOST_PERF=1` (also the settled no-op and the no-op
and body edit after the host idled out), `e2e/perfgate` over its metrics; it names the commits it
covers (from the last passing run's tip, kept in `JK_SELFHOST_PERF_DIR`, or the commit given), so
a regression is among a short list, and the recorded tip moves only on a pass; perfgate prints the
measured rows and the failing ones (`-measured`). A limit moves only in a commit of its own
(`AGENTS.md`, "Performance budgets"); `perfgate -moves`, a step of `checks.sh`, fails a moved
`max`, `ratio` or `against` whose reason did not change, and a commit that moves one and touches
any file but the budgets file and `e2e/BENCH.md`. `gate.sh --tier batch` is the batch run: `units`
(`scripts/ci/units.sh`) after `checks` in its lane, `suites` with `-tags slow`, `packtests` with
`--rerun`, and `perf` (`selfhost-perf.sh`) alone at the end in place of `selfhost`. The `windows`
lane (`scripts/ci/remote-windows.sh`) runs Windows' tests before a merge rather than in the daily
run: everything is cross-built here (`go test -c` for the packages with Windows code or path
handling, and every pack's; `jk.exe` and `e2e.test.exe`, which `JK_E2E_BIN` points at
so the harness builds nothing and needs no Go), packed with the working tree's tracked files (the
Java tree aside, but its templates), copied over ssh to a directory of the run's own under the
remote user's temp directory, run there in one session with every home, user directory and temp
directory inside it, and removed at the end, also on failure; what outlived the run is stopped by
PID (a process whose executable is inside that directory). The machine is `JK_REMOTE_WINDOWS` (an
ssh destination; more ssh options in `JK_REMOTE_WINDOWS_SSH`); unset, the stage is skipped and the
gate's summary lists it among the stages not proven. The merge tier runs its unit lane (33
packages, the packs' among them, about a minute, a dozen seconds of this machine's cores); the batch tier also its
end-to-end lane (every test: the Java tests skip, no pack is copied; about four and a half
minutes). On an ssh login to a Windows administrator the session is elevated: four tests whose
daemon (started de-elevated) works in what the elevated test wrote are left out and named
(`TestHousekeepingVerbs`, `TestMCPHousekeepingTools`, `TestNodeModulesAfterNewHome`,
`TestNodeWorkspace`), and the
end-to-end lane runs three tests at a time with `GOFLAGS=-p=4`: the session's processes share one
small desktop heap, past which a process fails to start with `0xC0000142`. When a class of
the pack's Java suite failed and passed on a re-run often enough, the pinned jk writes
`packs/java/jvm/.jk/test/quarantine.toml`; `java-pack-tests.sh` names its classes and removes it
(and one left before its run), and the tree check leaves that path to it. `suites`
and `longtmp` run in a sandbox shaped like a CI runner (`scripts/ci/sandbox.sh`, bubblewrap), one
run, not a second pass: the host name `runner-x1`, an empty `HOME`, an empty private
`XDG_RUNTIME_DIR`, the system's `/usr` and `/etc`, and of the owner's directories only those the
run needs, bound where they are and read-only (the checkout and its git directory, Go and its
module cache, the one JDK on `PATH` as `JAVA_HOME`, Node, the Maven the Maven tests drive and its
seeded repository, the build home), the Go build cache and the gate's temp directory writable;
process and IPC namespaces of its own, so whatever a test leaves running ends with it; `PATH` only
the Go and JDK directories, Node's `node`, `npm` and `npx`, and `/usr/bin:/bin`; an environment of
a dozen named variables (no coding agent's, no `JK_AGENT`); the network is the machine's. Without
bwrap, or with `JK_SANDBOX=0`, the same environment runs in the caller's session. The tests run
with `-v`, and their skips are printed at the end of the gate and held to
`scripts/ci/expected-skips.txt` (`<tier> <stage> <package> <test>`): a skip not in the list fails
the gate, a listed test that ran is said so the list follows (`JK_GATE_UPDATE_SKIPS=1` rewrites
the lines of the stages that ran). That list is the answer to what a gate did not prove: here the
tests needing a second JDK under `~/.jdks` skip as on CI instead of passing on this desktop alone.
The batch tier's `starved` stage (`scripts/ci/starved.sh`) runs the unit packages under
`GOMAXPROCS=2` beside one busy loop per CPU, `-count=3 -shuffle=on -short`, alone. The pinned jk runs only in the private
build home (`JK_PACK_BUILD_HOME`, default `$RUNNER_TEMP/jk-pack-build`, else
`/var/tmp/jk-pack-build`), never from PATH (`~/.jk/bin` is taken out of it). That home must be short
and outside any git checkout: the pack's own tests put Unix sockets under its private `HOME`
(`<home>/user/.jk-test-tmp/<pid>/…`, 102 bytes at most, which leaves about 24 characters for the
home) and some assert that their temp directory is in no repository; the gate refuses a home inside
the checkout, and CI uses `$HOME/jkb`. The Go suites copy the fixtures' packages from the build
home's store (`packs/java/test-seed.sh --templates`, run once before the lanes), as on a fresh
runner: the sandbox's `HOME` holds no store.

On a 24-core workstation (2026-12-01, load 5–16, one run each): the guard with the store warm and
nothing compiled 69 s and an engine peak of 5,722 MiB; with everything compiled 3–9 s and
532–1,738 MiB. The pack's suite with every test rerun (`--rerun`, all
17,660 tests in 46 modules passing): uncapped 78 s and 6,804 MiB; as CI runs it
(`JK_WORKER_BUDGET_MB=6144`, and `JK_JOBS=4` for a 4-vCPU runner) 126 s and 3,565 MiB. The whole
gate: assemble 7 s, guard 23 s (20 of them the wait), checks 201 s, suites 262 s, selfhost 73 s.

## Installing

- `install.sh` needs POSIX sh, curl or wget, ssh-keygen (OpenSSH 8.0 or later), tar, and sha256sum
  or shasum. `JK_INSTALL_PLATFORM=<os>/<arch>` installs another platform's build.
- `install.ps1` runs on Windows PowerShell 5.1 (TLS 1.2 forced) and on PowerShell 7 on any OS. It
  uses `ssh-keygen` from the Windows OpenSSH Client, else on PATH, else Git for Windows' copy. It
  unpacks a `.zip` with `Expand-Archive` and a `.tar.gz` with `tar`. On Windows `ssh-keygen -Y
  verify` runs under `cmd.exe`, the signed file its stdin by `<` (a file handle) and its stderr
  `NUL`, as `install.sh` sends it to `/dev/null`. The OpenSSH Client's copy
  (OpenSSH_for_Windows_9.5p2, Windows 11 build 26300) never finishes reading a piped stdin, even
  for a good signature; and once it has logged an error to a stderr that is a pipe (a changed
  byte in the file or the signature, a wrong namespace, a missing signature file, a usage error)
  it never prints its next line or exits (measured past 90 s). A signature by a key the allowed
  signers do not hold logs nothing and returned at once. With stderr `NUL` every refusal takes
  0.04 s and a good signature 0.1 s, under Windows PowerShell 5.1 and PowerShell 7, with
  System32's and Git for Windows' `ssh-keygen` (a refused `LATEST` 0.5–0.9 s end to end, from 40 s
  before). A path holding `%` takes the pipe instead, where the OpenSSH Client's copy times out
  after 20 s and the next candidate is tried.
- **Homebrew and Scoop.** The release's `jk.rb` and `jk.json` pin each archive's digest from the
  verified `SHA256SUMS`. Scoop's `autoupdate` reads the next version's `SHA256SUMS`.
- `jk self update` refuses to run from a package manager's install and names that manager's update
  command (`--into-home` overrides).

Under the jk home:

```
<home>/versions/<v>/            each installed version, unpacked
<home>/versions/current         the version <home>/bin holds
<home>/versions/previous        the one jk self rollback returns to
<home>/bin/jk                   a copy of current's executable
<home>/bin/jkx                  jk under the name that runs jk tool run (a symlink; a hard link on Windows)
<home>/packs/                   current's packs
<home>/activation/              the shell hook's cached activation, a file per workspace, rebuilt when stale
```

Executables are copied in, and the running one is renamed aside first (`jk.old`). A jk in use keeps
its file, which Windows also allows.

`jk self update [version] [--check] [--into-home]` takes these steps:
1. resolves and verifies `LATEST`;
2. verifies `SHA256SUMS` and the archive;
3. unpacks to `versions/<v>` and activates it;
4. stops this home's daemon (its jobs finish).

A client refuses a daemon of another version, and the next command starts the new one.
`jk self rollback` activates `previous`, and `jk self status` names both.

The daemon can also run as a user service (`jk daemon install-service`,
`docs/design/daemon-service.md`).

## Authenticode (Windows)

The way JumpKickOSS/jk-java signed `jk.exe`, carried over: Azure Artifact Signing (account
`jumpkick`, certificate profile `public-trust`, endpoint `https://wus2.codesigning.azure.net/`),
SHA-256, timestamped by `http://timestamp.acs.microsoft.com`, so a signature outlives the three-day
certificate. The identity is reachable only from GitHub Actions: GitHub OIDC to the Entra app
`jk-artifact-signing` (no client secret), whose federated credential's subject is
`repo:JumpKickOSS/jk:environment:artifact-signing` and whose service principal holds Artifact Signing
Certificate Profile Signer on `public-trust` (jk-java's `docs/contributors/releases.md`).

`release.yml`'s `authenticode` job runs on `windows-2022` in the `artifact-signing` environment with
`id-token: write`, and checks out nothing: it signs the executables the build job took out
of the Windows archives (`jk-dist windows-exes`: `jk.exe` for amd64 and arm64, and any a pack
ships), reads each back with
`Get-AuthenticodeSignature` (Valid, signer CN Bryan Sant, a timestamp; anything else fails the
release) and runs the signed `jk.exe --version`. The publish job puts them back with
`jk-dist swap-signed`, which rebuilds each zip with every other entry as it was and refuses a signed
file that differs from the build's anywhere but the PE CheckSum and the Certificate Table entry,
with the signature appended: the signed executables are the reproducible build plus a signature.
Then `SHA256SUMS` is rewritten and the manifests regenerated, before the ed25519 signature.

Without `AZURE_CLIENT_ID`, `AZURE_TENANT_ID` and `AZURE_SUBSCRIPTION_ID` in that environment, the job
emits a warning and a summary line and the release ships the executables unsigned, with a line in
its notes that says so. With them and a failing signature, the release stops.

**The trust policy does not need to change** for this repository: the subject names
`JumpKickOSS/jk`, which after the rename is this repository, and GitHub's OIDC `sub` claim is
`repo:<owner>/<name>:environment:<env>` by default. The old repository, now `jk-java`, presents
`repo:JumpKickOSS/jk-java:…` and can no longer sign. Two things are unverified from here: that the
organization has not switched to the ID-based subject template, and that the credential's subject is
exactly that string (checked in step 6 of the runbook).

Tested here: `TestSignedFrom` and `TestSwapSigned` (synthetic PE files signed as signtool lays a
signature out), and `scripts/release/rehearse.sh` over the real Go-built Windows executables with a
stand-in signature. A real Artifact Signing run has not happened.

## The site at jumpkick.build

`jumpkick.build` is Firebase Hosting (project `jkbuild`). Its `firebase.json` (in jk-java) redirects
`/releases` and `/releases/:path*` with a 302 to `https://storage.googleapis.com/jumpkick/releases/…`,
so the release site is the bucket `gs://jumpkick`, folder `releases/`, and Hosting serves only the
home page and the two installers. The clients, `install.sh` (curl `-L`) and `install.ps1` follow the
redirect; the signatures make the bucket's host irrelevant to trust.

What goes where for 0.70.0:

| Object | From | Cache-Control |
|---|---|---|
| `gs://jumpkick/releases/0.70.0/` (6 archives, `SHA256SUMS`, `.sig`, `*.sigstore.json`, `jk.rb`, `jk.json`) | the GitHub release | `public, max-age=31536000, immutable`, never overwritten (`cp -n`) |
| `gs://jumpkick/releases/latest/LATEST.sig`, then `LATEST` | the GitHub release | `no-cache, max-age=0` |
| Hosting `/install.sh`, `/install.ps1` | this repository at the tag | `no-cache` (firebase.json's headers) |

`scripts/release/upload-site.sh` writes the bucket (as `CLOUDSDK_CORE_ACCOUNT`, the owner's account),
and moves the pointer only after `jk-dist verify` over HTTPS finds every file of the version served as
signed. `scripts/release/hosting.sh` stages jk-java's `hosting/public` and `firebase.json` (by
`git archive`, writing nothing there) with this repository's installers, and with `--deploy` runs
`firebase-tools@15.30.2 deploy --only hosting --project jkbuild` once the served `LATEST` verifies
with the built-in key. A Firebase deploy replaces the whole site, so the home page is deployed again
as jk-java has it.

**What the old layout leaves behind** (nothing is deleted):
- `releases/latest/LATEST` is replaced: it held the Java jk's pointer with an RSA signature inside
  it. Old Java clients now read a pointer they cannot verify and stop updating (accepted by the owner).
  `releases/latest/VERSION`, which only the old clients wrote, stays and is read by nothing.
- `releases/0.x/` of the Java jk are no longer offered (owner's decision, December 2026), 0.60.0
  included, nor the 0.60.0 first-party artifacts under `repo/`. `packs/java/build-home.sh`
  downloads the pinned 0.60.0 jk, and that jk its plugin workers, from `gs://jumpkick/bootstrap/`
  (`0.60.0/`: the five pinned files, `SHA256SUMS`, `SHA256SUMS.sig`, `jk-repo-0.60.0.sha256`;
  `repo/`: the jars and POMs `jk-repo-0.60.0.sha256` lists), byte-identical copies that are not a
  release, served only as `https://storage.googleapis.com/jumpkick/bootstrap/` (the site redirects
  `/releases` and `/repo`, not `/bootstrap`); docs/design/cutover.md section 3. The Go `jk self update 0.60.0` is refused (its
  `SHA256SUMS.sig` is RSA).
- `repo/`, `updates/` and the Hosting redirects to them (`/repo`, `/updates.json`, `/prices.toml`,
  `/rates.json`, `/libraries.toml`, `/jdks.json`) stay for the old clients and whatever reads them.

## Which download carries the Java pack

Decided for 0.70.0 (2026-12-01): the Java pack's jars are their own archive, fetched on first use
(above, "The Java pack on first use"). Every platform archive carried 106 MB of jars a Go-only user
never loads, and the site stored six copies of them per release. The cost moves to the first Java
build: one 107 MB download from the same site, checked against the digest the signed release pins;
measured here from a local server, the first build with the fetch took the time in the rehearsal's
log below. What it loses: an offline install from the installer alone (`--with-java` or
`jk pack install java --from` restores it), and a Homebrew or Scoop install no longer holds every
file jk runs (the payload is in `~/.jk`, as jk's store is).

## The plugin SDK

What a plugin author compiles against: `cc.jumpkick:jk-plugin-sdk` (the plugin SPI) and
`cc.jumpkick:jk-host` (the codec and host primitives it depends on), the modules `shared/plugin-sdk`
and `shared/host` of `packs/java/jvm`, Java release 17 (workers load on the user's JDK). A plugin's
POM or `jk.toml` needs to name only jk-plugin-sdk, whose POM depends on jk-host; nothing else of
jk's. (The 0.70.0 and 0.70.1 SDK POMs lost that edge, JK-SKECW: a plugin on them names jk-host too.)

- **Version.** The release's: one version for the binary, the Java pack and the SDK. It is
  `packs/java/jvm/jk.toml`'s `version`; `TestOneVersion` (`packs/java/version_test.go`) holds it
  equal to `PackHostMain.VERSION` (also the starter guard packs' version), the newest
  `CHANGELOG.md` section and the plugin fixture's SDK. A clean checkout of the tag `v<v>` builds
  the jars unsuffixed; anything else builds `<v>-SNAPSHOT`, which `jk-dist sdk` refuses (a
  rehearsal passes `-allow-snapshot`).
- **Where.** JumpKick's Maven repository, `https://jumpkick.build/repo/` (a Hosting redirect to
  `gs://jumpkick/repo/`, beside `releases/`). The Java pack resolves the `cc.jumpkick` group from
  that repository and from no other (`RepositorySpec.JUMPKICK`, exclusive; `JK_OFFICIAL_REPO_URL`
  in jkd's environment names a mirror), which is where the Java-only jk published the SDK and its plugins too, and where
  jk-examples resolve it from. Maven Central (`cc.jumpkick`, through the Central Portal, signed
  with the release GPG key) served Maven and Gradle authors in the Java era; it is not in this
  release (a follow-up: it needs that key and the Portal token, which only the owner holds).
- **What is published.** For each artifact: the jar, the sources jar and the POM (the tree's build
  writes all three; the POM carries the name, description, URL, licence, developer and SCM that
  Central asks for; `jk-dist sdk` drops its test-scoped dependencies, which no consumer reads, and
  refuses a POM that declares a coordinate twice or in which jk-plugin-sdk has no compile edge onto
  jk-host at the release's version), each with `.sha1`, `.md5` and `.sha256`, and `maven-metadata.xml` listing every
  version the repository serves (the published one read first and merged; an unreadable one stops
  the release rather than shortening the list). No javadoc jar: jumpkick.build does not ask for one.
  `jk-repo-<v>.sha256` lists every file with its digest and is a release file (in `SHA256SUMS`, so
  signed with the release key); `upload-repo.sh` refuses a file it does not list or that differs.
- **The starter guard packs** (`cc.jumpkick.guards:<name>:<v>`, `packs/java/guards/*`) are not
  published: they ship inside the Java pack (`guards/` beside `lib/`, in `jk-pack-java-<v>.tar.gz`)
  and the pack host resolves them from there (`GuardPins`) at the pack's version only.
- **Compatibility policy.** A plugin built against SDK X declares `sdk = "X"` in its
  `jk-plugin.toml` (and may declare `jk-compat = ">=Y"`). The consumer's lock pins
  `jk-plugin-sdk` and `jk-host` at X from the repository, with their digests, and the plugin always
  forks on that SDK floor, not on the running jk's classes. So a plugin built against SDK X runs
  on every jk at or above X within the same major version (every 0.y ≥ X before 1.0): the fork's
  protocol and the SPI only grow within a major; removing or changing an SPI method, or a protocol
  message, is a new major. The host checks `jk-compat`: a jk below Y refuses the plugin when its
  manifest is read, with `plugin <id> requires JumpKick <Y> or newer but this JumpKick is <v> —
  upgrade with jk self update`. A floor no declared repository serves is refused at the fork with
  `<plugin> needs cc.jumpkick:jk-plugin-sdk:X, which no repository serves; add one to [repositories]
  and run jk lock`. Not checked today: a plugin whose `sdk` is newer than the running jk and that
  declares no `jk-compat` (a follow-up). Third-party plugins are declared by path and pinned by
  digest (`[java.plugins] x = { path = …, sha256 = … }`) and run only after `jk trust plugin`;
  a plugin by coordinate is refused in this release.

## Homebrew tap and Scoop bucket

`jk-dist manifests` writes `jk.rb` (a formula: macOS and Linux, arm and intel, each archive's URL
under the release site and its SHA-256 from the verified `SHA256SUMS`; the archive kept in
`libexec`, the executables linked into the prefix; `brew test` runs `jk --version`) and `jk.json`
(a Scoop manifest: amd64 and arm64, hashes pinned, `checkver` reading `LATEST`, `autoupdate` reading
the next version's `SHA256SUMS`). `build.sh` makes them; the publish job makes them again after the
Authenticode swap, before the signature, so they pin the signed Windows archives. They are release
files, published with the version, and committed into the tap and the bucket below.

Both repositories are jk's own and public since 2026-12-04 (the names first redirected to
KanArtist's tap and bucket, which hold `ka`; jk's files were moved out of those): the tap
`JumpKickOSS/homebrew-tap` holds `Formula/jk.rb` and a README, the bucket
`JumpKickOSS/scoop-bucket` holds `jk.json` at its root and a README, each from one commit
"jk 0.70.2", written by hand:
- the tap: `Formula/jk.rb`; users run
  `brew install jumpkickoss/tap/jk`. Homebrew 7 refuses a third-party tap until it is trusted, and
  naming the formula in full trusts it; a bare `brew install jk` after `brew tap` was not tested
  and may need `brew trust`;
- the bucket: `jk.json` at the bucket's root. Not `bucket/jk.json`: with a `bucket/` directory
  Scoop reads only that, and a manifest at the root disappears (tested with KanArtist's bucket: its
  root `ka.json` (`scoop search ka`
  finds nothing from the bucket; `scoop info <bucket>/ka` says "Could not find manifest for 'ka' in
  local buckets"). Users run `scoop bucket add jumpkick https://github.com/JumpKickOSS/scoop-bucket`
  then `scoop install jumpkick/jk`.

Each release's commit into them is the release operator's, by hand, after the release is verified
(runbook step 14); no workflow holds a token for them or pushes across repositories.
`scripts/release/channels.sh VERSION DIR OUT` writes the two files from the release's own files
(DIR, from `gh release download`): it checks `SHA256SUMS`'s signature against the installers' keys
and every file it lists against its digest (`jk-dist verify`; a missing archive or another digest
is refused), writes `OUT/homebrew-tap/Formula/jk.rb` and `OUT/scoop-bucket/jk.json` from that
`SHA256SUMS` (`jk-dist manifests`), and refuses unless they are byte-identical to the release's own
`jk.rb` and `jk.json` when DIR holds them (run it from the tag: a generator changed since is said,
not shipped). It pushes nothing and needs no credential. For 0.70.2 its output is byte-identical to
both repositories' files. `scripts/release/channels-test.sh` (in `scripts/ci/checks.sh`) runs it on
a fixture release signed with a throwaway key, with the refusals. Checked here: `TestManifests` (contents), `TestHomebrewFormulaStructure` (blocks, strings,
one URL per platform: no Ruby on this machine), and the rehearsal, which checks every URL and digest
in both files against the signed `SHA256SUMS`.

Tested on 2026-12-03 with 0.70.1's published `jk.rb` and `jk.json`, in throwaway local copies of
the two repositories (nothing pushed); neither generated file needed a change:
- **Scoop** (Windows x86-64, the root layout): the install checked the hash, the three executables'
  Authenticode status is Valid, `packs\java` sits beside `bin\`, and `jk --version` says 0.70.1
  through the shim; Scoop's `checkver` printed 0.70.1 and its autoupdate found both hashes in the
  release's `SHA256SUMS`.
- **Homebrew** 7.0.18 (macOS arm64, a private prefix): `brew audit --strict --online --new`,
  `brew audit --tap` and `brew style` clean; install, `brew test` and `jk --version` passed, the
  layout as intended; the cask in `Casks/` still resolves beside `Formula/`.
- `brew livecheck jk` fails: the formula has no `livecheck` block, and adding one trips one of two
  style rules that conflict. The formula stays as it is.
- Not tested: the live repositories, an Intel Mac, Homebrew on Linux, Windows on arm64, an upgrade
  from one version to the next.

## Releasing a version (the runbook; first run for 0.70.0)

**Where the release key is.** Releases are signed with an ed25519 key whose public half is built
into both installers and the binaries. The private key is made and kept offline by the maintainer,
with backups the maintainer holds; it is in no repository and on no shared machine. CI signs only
through the protected GitHub environment `release`, whose secret is readable by the publish job
alone, after the maintainer approves the deployment.

In order. **O** is the orchestrator, **owner** the maintainer. Nothing in this list prints a private
key: every key moves file to file, by redirection or a file copy, and copies are compared by hash
without being read.

1. **O**: merge this branch to `main`; CI (`ci.yml`) green on the merge.
2. **O**: the rehearsal, `flock /var/tmp/jkd-heavy.lock env JK_PACK_BUILD_HOME=/var/tmp/<dir>
   scripts/release/rehearse.sh /var/tmp/release-rehearsal <jk-java checkout>` (prints
   `REHEARSAL PASSED`; removes nothing outside its scratch), and the release workflow's build job
   rehearsed on the commit ("Rehearsing the release workflow"). When the tree already says the
   release's version (the version commit), the candidate is the tree's and the rehearsal takes the
   pack's built files from the checkout: assemble the pack there first (`JK_PACK_BUILD_HOME=…
   packs/java/assemble.sh`), which also rewrites `packs/java/jvm/jk-lock.toml`'s
   `manifests-sha256` for the new version; that line belongs in the version commit. Only a tree
   still at the previous release's version gets the next patch set in the rehearsal's clone; a
   minor or major version is set in the tree (or `JK_REHEARSE_VERSION`).
3. **O**, on the signing host, the key, unseen, into a private directory (mode 700):
   ```
   umask 077; mkdir -p "$KEYDIR"
   go run ./internal/release/cmd/jk-dist keygen -out "$KEYDIR/release.key" \
       -pub "$KEYDIR/release.pub"          # prints nothing
   ```
   (The Java jk's keys are separate; this one is new.)
4. **O**, the maintainer's backups: the key and its public half copied file to file to each backup
   location the maintainer chose, then each copy's hash compared with the original's (the hashes
   are compared, never printed).
5. **O**, GitHub (`gh` under the maintainer's account), the `release` environment and its secret:
   ```
   id=$(gh api user --jq .id)
   printf '{"reviewers":[{"type":"User","id":%s}],"deployment_branch_policy":{"protected_branches":false,"custom_branch_policies":true}}' "$id" |
     gh api -X PUT repos/JumpKickOSS/jk/environments/release --input -
   gh api -X POST repos/JumpKickOSS/jk/environments/release/deployment-branch-policies -f name='v*' -f type=tag
   gh secret set JK_RELEASE_SIGNING_KEY --env release --repo JumpKickOSS/jk < "$KEYDIR/release.key"
   ```
   No repository variable is needed (`JK_RELEASE_KEYS` defaults to the installers' key) and
   `JK_SITE_UPLOAD_COMMAND` stays unset (the site is uploaded in step 11).
6. **Done 2026-11-29**: the `artifact-signing` environment (tags `v*` only) holds `AZURE_CLIENT_ID`,
   `AZURE_TENANT_ID` and `AZURE_SUBSCRIPTION_ID`. The identity is the Entra app registration
   `jk-artifact-signing` that holds the role (a second registration of the same name exists and
   holds no role: not that one). It holds **Artifact Signing Certificate Profile Signer**
   on the signing account `jumpkick` (profile `public-trust`, West US 2), and a federated
   credential whose subject is this repository's immutable form,
   `repo:JumpKickOSS@315441517/jk@1476386514:environment:artifact-signing` (GitHub sends the ids
   and ignores a request for the name-only form; the credential for the name alone, and the one
   with jk-java's repository id, do not match). Rehearsed without a release by
   `.github/workflows/sign-check.yml` on a tag `v0.0.0-signtest.<n>` (delete the tag afterwards):
   the signature came back Valid, `CN=Bryan Sant`, timestamped, and `jk-dist`'s `SignedFrom`
   accepts the real signed `jk.exe` against its unsigned build and refuses a changed byte.
7. **Done 2026-11-29**: the public key is in both installers (`BUILTIN_KEYS` in install.sh,
   `$BuiltinKeys` in install.ps1; `scripts/release/hosting.sh` and the build refuse two that differ).
   A later key is added beside it, space-separated, so installed clients keep verifying.
8. **O**, the tag, once the pre-tag checklist below holds on the commit (`V` is the version, e.g.
   `V=0.70.2`; the commands below use it):
   ```
   git tag -a v$V -m "jk $V" <commit> && git push origin v$V
   gh run list --repo JumpKickOSS/jk --workflow release.yml --limit 1     # the run's id
   gh run watch <id> --repo JumpKickOSS/jk
   ```
   Produces the `release` run. Its build job (about 30 min with the checks, which leave the e2e
   package to CI's run on the commit) assembles the pack from
   the tag, stages the plugin SDK (`jk-dist sdk` refuses a snapshot build), builds every platform
   twice and compares them (`build.sh: reproducible`), and keeps three artifacts: `unsigned-site`,
   `repo` and `windows-unsigned`. Verify: the build job's log names
   `jk-pack-java-$V.tar.gz` and `jk-repo-$V.sha256` among the files built; the authenticode
   job's summary says nothing was skipped. The run then waits for approval.
9. **owner**: approve the `release` deployment (the run's page, "Review deployments"). The publish job
   puts the signed Windows executables back (`swap-signed`), writes `jk.rb` and `jk.json` again,
   signs (`SHA256SUMS.sig`, `LATEST`, `LATEST.sig`), makes the Sigstore bundles and the SLSA
   provenance, verifies as a client (every archive, every stub's pin of the pack archive) and makes a
   **draft** GitHub release with every file. Verify: `gh release view v$V --repo JumpKickOSS/jk`
   lists the six archives, `jk-pack-java-$V.tar.gz`, `jk-repo-$V.sha256`, `SHA256SUMS` and
   its signature, `LATEST` and its signature, `jk.rb`, `jk.json` and the `.sigstore.json` bundles.
10. **O**, a machine with `gh` logged in, the release's files and the SDK's:
    ```
    gh release download v$V --repo JumpKickOSS/jk -D /var/tmp/jk-$V
    gh run download <id> --repo JumpKickOSS/jk -n repo -D /var/tmp/jk-$V-repo
    ```
11. **O**, a machine with the maintainer's Google account logged in to gcloud: the release site, then
    the Maven repository, each a dry pass then the upload:
    ```
    JK_UPLOAD_DRY_RUN=1 scripts/release/upload-site.sh $V /var/tmp/jk-$V
    CLOUDSDK_CORE_ACCOUNT=<owner's account> scripts/release/upload-site.sh $V /var/tmp/jk-$V
    JK_UPLOAD_DRY_RUN=1 scripts/release/upload-repo.sh $V /var/tmp/jk-$V-repo
    CLOUDSDK_CORE_ACCOUNT=<owner's account> scripts/release/upload-repo.sh $V /var/tmp/jk-$V-repo
    ```
    `upload-site.sh` copies the version (never overwriting an object), checks it is served as
    signed, then moves `LATEST`; it ends `serves jk $V, and latest/LATEST names it`.
    `upload-repo.sh` reads `jk-repo-$V.sha256` from the served, signed release, refuses any file
    it does not list or that differs, copies the version directories (never overwriting), replaces
    each `maven-metadata.xml`, and fetches every file back; it ends `serves the plugin SDK $V,
    every file as the release signed it`.
12. **O**, a machine with the maintainer's Firebase login and a checkout of jk-java:
    `scripts/release/hosting.sh /var/tmp/jk-hosting <jk-java checkout> --deploy` (it refuses unless
    the served `LATEST` verifies with the built-in key). Verify: `curl -fsSL https://jumpkick.build/install.sh | grep -c BUILTIN_KEYS=`
    prints 1, and the file is this tag's `install.sh` (`cmp`).
13. **O**: `gh release edit v$V --repo JumpKickOSS/jk --draft=false --latest`, then
    `gh workflow run verify-release.yml --repo JumpKickOSS/jk -f version=$V` and watch it pass
    (ed25519, every file `SHA256SUMS` lists, the Sigstore bundles, the SLSA provenance). The
    workflow is enabled and has passed for 0.70.0 and 0.70.1 (run 47257483817, on `e3bf51b4`).
    `verify.sh` follows the site's redirect (`curl -L`): jumpkick.build answers `/releases` with a
    302 to the bucket, and without it the first run checked the redirect's own text and failed at
    the first Sigstore bundle. The release workflow's own `verify` job runs it only when the
    publish job uploaded the site (`JK_SITE_UPLOAD_COMMAND`, unset), so for now it is this manual
    dispatch, after step 11.
14. **The release operator**, after the release is verified (step 13 green, step 15's Linux check
    passed), commits the version's formula and manifest into the tap and the bucket, by hand (no
    workflow pushes there). Run `scripts/release/channels.sh` from a checkout of the tag on the
    release's files (it ends `every digest the signed SHA256SUMS's`), copy the two files into
    checkouts of the two repositories, commit "jk $V" in each, push; the Scoop manifest goes at
    the bucket's root, never under `bucket/`:
    ```
    gh release download v$V --repo JumpKickOSS/jk -D /var/tmp/jk-$V-gh
    scripts/release/channels.sh $V /var/tmp/jk-$V-gh /var/tmp/jk-$V-channels
    git clone https://github.com/JumpKickOSS/homebrew-tap /var/tmp/jk-tap
    cp /var/tmp/jk-$V-channels/homebrew-tap/Formula/jk.rb /var/tmp/jk-tap/Formula/jk.rb
    git -C /var/tmp/jk-tap add Formula/jk.rb && git -C /var/tmp/jk-tap commit -m "jk $V" && git -C /var/tmp/jk-tap push
    git clone https://github.com/JumpKickOSS/scoop-bucket /var/tmp/jk-bucket
    cp /var/tmp/jk-$V-channels/scoop-bucket/jk.json /var/tmp/jk-bucket/jk.json
    git -C /var/tmp/jk-bucket add jk.json && git -C /var/tmp/jk-bucket commit -m "jk $V" && git -C /var/tmp/jk-bucket push
    ```
    Verify on a Mac: `brew install jumpkickoss/tap/jk && jk --version && brew test jk`; on Windows:
    `scoop bucket add jumpkick https://github.com/JumpKickOSS/scoop-bucket; scoop install jumpkick/jk; jk --version`.
15. **O**, the post-release check from clean homes, on each OS, then the record:
    - Linux: `H=$(mktemp -d /var/tmp/jk-clean.XXXX); curl -fsSL https://jumpkick.build/install.sh | HOME=$H JK_HOME=$H/.jk sh && HOME=$H $H/.jk/bin/jk --version`
      says `jk $V`; `jk self update --check` says it is the latest; `jk pack list` says the
      Java pack is fetched on first use; a Go module builds and `$H/.jk/pack-payloads` stays absent;
      a Java project is made and builds, the first Java command (`jk new`) says
      `Download  java pack $V` (`jk: + Download > java pack $V` piped), and `jk pack list` then
      says `installed $V`.
    - An update from the previous release, when that release's signatures are SSH signatures too: a
      home on it that built a Java project, `jk self update` says `Updated jk <previous> → $V` and
      shows the Java pack's `$V` files downloaded (`Download  java pack $V`); that project builds and `jk guard` passes in it
      with its `jk-guards.toml` untouched. A home on 0.71.0 or earlier cannot `jk self update`
      across the change to SSH signatures: run the installer again.
    - macOS: the same. `/usr/bin/ssh-keygen` verifies the signatures.
    - Windows: `$env:JK_HOME="$env:TEMP\jk-clean"; irm https://jumpkick.build/install.ps1 | iex`, then
      `jk --version`, `Get-AuthenticodeSignature $env:JK_HOME\bin\jk.exe` (Valid) and a Java build.
    - The SDK: `curl -fsSI https://jumpkick.build/repo/cc/jumpkick/jk-plugin-sdk/$V/jk-plugin-sdk-$V.pom`
      answers 200 (after the redirect), and `maven-metadata.xml` lists $V beside the older versions.
    - Evidence from anywhere: `scripts/release/verify.sh $V` with cosign and gh.
    - Then (0.70.0: push the prepared jk-examples branch, below, "jk-examples"), remove the clean homes,
      record the release in `docs/plan.md` Status, and move the user docs that name the current
      release to it (`README.md`, `docs/user/README.md`, `docs/user/install.md`; for 0.70.2,
      `fad23d84`): they say what is true, so they change once the release is live, not in the
      version commit.

### Rehearsing the release workflow

`release.yml` runs its build job alone, with nothing signed, published or uploaded, in two ways:
- on request: `gh workflow run release.yml --repo JumpKickOSS/jk --ref <branch>`. GitHub offers
  the dispatch only for a workflow whose file on the default branch has `workflow_dispatch`, and
  runs the file as it is at `--ref`: after this change is on `main`, `--ref main` rehearses `main`'s
  tip, and any branch that has the change can be named;
- on a tag `v<version>-rehearsal<anything>` (`v0.70.2-rehearsal.1`), pushed like a release tag
  on a commit that has this change; delete it afterwards (`git push origin :refs/tags/<tag>`).
  `rehearse.sh` never takes such a tag as the previous release.

The build job is the release's own, on the same runner: the Java pack assembled, the checks, the
plugin SDK staged, six platforms built twice and compared, the Windows executables taken out, and
the files checked ("What was built": the six archives, `jk-pack-java-<v>.tar.gz`,
`jk-repo-<v>.sha256`, `SHA256SUMS`, `jk.rb`, `jk.json`, the two Windows executables). A rehearsal
differs in three things only: its version is `packs/java/jvm/jk.toml`'s; the pack is a snapshot
build (`JK_RELEASE_SNAPSHOT_PACK=1`, `jk-dist sdk -allow-snapshot`), since only a checkout of the
tag `v<v>` builds the release's; and its three artifact uploads, the `authenticode`, `publish` and
`verify` jobs (and with them the `artifact-signing` and `release` environments and every secret)
are skipped by a condition on the event (`workflow_dispatch`, or a ref name containing
`-rehearsal`), never by a missing secret. Its concurrency group is `release-rehearsal`, so it never
queues behind or ahead of a release.

Run it and watch it:
```
gh workflow run release.yml --repo JumpKickOSS/jk --ref main
gh run list --repo JumpKickOSS/jk --workflow release.yml --event workflow_dispatch --limit 1   # the id
gh run watch <id> --repo JumpKickOSS/jk --exit-status
gh run view <id> --repo JumpKickOSS/jk --log | grep -E 'build.sh: reproducible|Rehearsal|jk-pack-java-|jk-repo-'
```
It passes when the build job is green (its wall time well inside the job's 90 minutes: note it), its
log says `build.sh: reproducible` and its summary lists `SHA256SUMS` with the six archives, the pack
archive and `jk-repo-<v>.sha256`, the run shows `authenticode`, `publish` and `verify` as skipped,
no deployment appears on the repository's environments page, and the run has no artifacts.

### What only the real release proves

The rehearsal cannot show these; each is checked at its step above:
- the `release` environment's approval gate (step 9) and the secret reaching only the publish job;
- Authenticode on the release's own executables (the rehearsal swaps in a stand-in signature;
  `sign-check.yml` proved the signing identity on a rehearsal tag);
- Sigstore bundles and SLSA provenance (no cosign and no GitHub OIDC here);
- the pack assembled from a clean checkout of the tag, named and reporting the version (here every
  pack build is a snapshot; `build.sh` and `jk-dist sdk` refuse one in the release);
- the real site: the bucket's objects and cache headers, Hosting's redirects of `/releases` and
  `/repo`, the installers served by Hosting, and clients following the redirects over TLS;
- macOS: Gatekeeper on binaries without notarization (a browser download is quarantined; `curl`
  and `brew` are not). `install.sh` itself ran on the Mac test host on 2026-12-01 against a scratch
  site with a throwaway key (0.69.9, self update, rollback, update, the Java pack on first use):
  no quarantine attribute after `curl | sh`, `spctl` says rejected (unsigned), the binaries run;
- Windows: SmartScreen's verdict on a newly signed `jk.exe` (reputation builds per certificate),
  Scoop. `install.ps1` ran under Windows PowerShell 5.1 and pwsh 7 on the Windows test host on
  2026-12-01 against a scratch site (the same steps): no Mark of the Web on what `irm | iex`
  installs, so SmartScreen is not asked; Defender let the unsigned build run;
- Homebrew's `brew audit`/`brew install` and Scoop's install, from the real tap and bucket.

What the owner does by hand: approve the deployment (step 9); the gcloud and Firebase logins for
steps 11 and 12 (the maintainer's accounts); the Mac and Windows checks of steps 14 and 15; push the
jk-examples branch. The release operator commits into the tap and the bucket (step 14) once the
release is verified.

### The rehearsal (2026-12-01)

`scripts/release/rehearse.sh /var/tmp/<scratch> <jk-java checkout>` on `646210df`, with the Java pack
assembled from that tree (a snapshot build: `JK_RELEASE_SNAPSHOT_PACK=1`, `jk-dist sdk
-allow-snapshot`), loads 10–30 (other work on the machine), printed `REHEARSAL PASSED`. Step by step:

| Step | Result |
|---|---|
| keygen | nothing printed; private file 0600; the public half committed into both installers (in the clone) |
| 0.69.9 | a fake earlier release built, signed, installed into home A |
| SDK staged | `jk-host` and `jk-plugin-sdk` 0.70.0: jar, sources, POM, sidecars, metadata; `jk-repo-0.70.0.sha256` |
| build.sh | six platforms twice from two paths, the same `SHA256SUMS` (61 s); `jk-pack-java-0.70.0.tar.gz` (239 files); platform archives carry the stub and `payload.json`, no jars |
| Authenticode | stand-in signatures on the real Windows executables, swapped in by `swap-signed` |
| sign.sh | another key refused; signed; `jk-dist verify`: every file matches, every stub pins the pack archive as `SHA256SUMS` lists it |
| publish.sh | a draft (stub `gh`), the pack archive among the assets |
| upload-site.sh, upload-repo.sh | the site and the repository laid out locally; a changed SDK jar refused against the signed list; `verify.sh` (no cosign, no attestation here) |
| tap, bucket | `Formula/jk.rb` (4 archives) and the bucket's `jk.json` (2), every URL under the site and every digest the signed `SHA256SUMS`'s |
| hosting.sh | the staged installers are the clone's |
| install.sh, home B | 0.70.0; the stub only; 141 MB on disk |
| Go project | built; no pack fetched |
| Java first use | site unreachable: refused naming `jk pack install java`, nothing left; an archive one byte longer: refused, nothing unpacked; one byte changed: the digest refused, nothing unpacked; then `jk test` fetched, verified and unpacked the pack and passed: 5 s for the first build, the fetch from a local server included; home 272 MB, the pack 116 MB of it |
| plugin | the fixture plugin compiled against the published SDK from a `file://` repository, trusted, run (`Hello from a jk plugin`); the consumer's lock pins `jk-plugin-sdk` 0.70.0 at the published digest |
| install.ps1 (pwsh 7, Linux) | home C with `JK_INSTALL_WITH=java` (the pack installed); home D the windows/amd64 zip, its executables the swapped ones |
| install.sh --with-java | home E with the pack installed |
| self update | home A 0.69.9 → 0.70.0 (no pack fetched: never used), rollback, update |
| refusals | a replayed `LATEST` (client, both installers), a `SHA256SUMS` changed under its signature, a tampered archive (client, installer, verify), a tampered pack archive (verify, `install.sh --with-java`), a `LATEST` signed by another key |

The first Java build's figure is a local server's; over the internet the 107 MB download adds what
the link takes.

### The previous release in the rehearsal

The update step takes the previous release as users have it: by default the published files of
the newest tag `v<x.y.z>` (the six archives, the pack archive, the SDK's list, `SHA256SUMS` and its
signature), mirrored into the local site and checked there by `verify.sh` against the key that
tag's `install.sh` builds in, installed by that tag's `install.sh`; with
`JK_REHEARSE_PREVIOUS_FROM=source`, built from the tag in a scratch clone and signed with the
throwaway key. The published binary trusts the throwaway key through `JK_RELEASE_KEYS`, as it
trusts the real one built into it. What it proves is the update mechanism: `jk self update` from
the previous release fetches, verifies and swaps in the candidate, the candidate then makes, locks,
builds, tests and guards a Java project of its own, `jk self rollback` swaps the previous release
back in and it runs, and the update again. It asserts nothing about a project, lock or guard file
the previous release wrote: before 1.0 a release reads none of them (`AGENTS.md`), and the release
notes say what to delete or regenerate. On `main` right after a release the tree is the previous
release's version, so the candidate is the next patch, set in the clone where `TestOneVersion`
holds it and the pack assembled there.

**Across the change to SSH signatures** (a previous release whose `SHA256SUMS.sig` is a raw ed25519
signature: 0.71.0 and earlier), the update above cannot happen: the candidate verifies SSH
signatures only and the previous client reads raw ones only. The rehearsal then verifies the
previous release's mirrored files with that tag's own `verify.sh` (in source mode, its own
`jk-dist`), asserts that its `jk self update` in homes A and A0 is refused (0.71.0: `LATEST: the
signature is not base64`) and leaves them on it, deletes home A and runs the candidate's
`install.sh` into it, as the release notes tell a user, and has that home make, lock, build, test
and guard a Java project. The candidate's own update path runs against the previous release's
`SHA256SUMS` re-signed in SSH form with the throwaway key: the published raw signature is refused
(`the signature is not an SSH signature`), `jk self update <previous>` by name fetches, verifies and
swaps in the published binary, that release's `jk self rollback` returns the home to the candidate,
which builds its project again. What it cannot prove: an update between two releases that both
publish SSH signatures (the first is the release after 0.71.1, whose rehearsal takes the path
above), and the published previous release's own signatures beyond what its own tag's verifier
checks. For 0.71.1 (2026-12-07, on `e534746f`, loads 2–8.4) it printed `REHEARSAL PASSED` in 152 s.

## Pre-tag checklist

On the commit to be tagged, before step 8:
- [ ] **One version.** `packs/java/jvm/jk.toml` says the release's version; `go test ./packs/java -run TestOneVersion`
      passes (pack host, `CHANGELOG.md`'s newest section, the plugin fixture); the Go
      binaries take theirs from the tag (`-X main.version`).
- [ ] **Notices and modules.** `go run ./internal/release/cmd/jk-dist notices -check` passes (CI's checks
      run it); `go mod tidy` leaves `go.mod`/`go.sum` unchanged; `packs/java/licenses.toml` names
      every jar `assemble.sh` lays down (`jk-pack-notices` fails otherwise).
- [ ] **One key.** `install.sh`'s `BUILTIN_KEYS` and `install.ps1`'s `$BuiltinKeys` name the same key,
      the public half of the key in the `release` environment (`jk-dist build` refuses installers that
      differ; `sign.sh` refuses a signing key whose public half they do not name).
- [ ] **The host JDK pins hold.** `JK_E2E_NETWORK=1 go test ./packs/java -run TestHostJDKTable -count=1`
      passes (every `packs/java/host-jdk.json` entry is Adoptium's published digest and size), and
      the pinned 25 is Temurin's newest security update (refresh with `JK_HOST_JDK_REFRESH=1`, commit,
      re-run); `JK_E2E_NETWORK=1 go test ./e2e -run TestJavaFirstRunNoJDK` passes (a first build with
      no JDK on the machine downloads it once and builds).
- [ ] **CI green on the commit**: the push jobs (`checks`, `guard`) and the daily jobs (the e2e suite on
      three OSes, the Java job, the pack's suite, the batteries, the self-host perf gate), run on
      request on this commit: `gh workflow run ci.yml --repo JumpKickOSS/jk --ref main`.
- [ ] **The rehearsal** passes on the commit: `scripts/release/rehearse.sh /var/tmp/<scratch>` prints
      `REHEARSAL PASSED`: the real previous release updated to this one, a Java project of this
      one's made, built, tested and guarded, rolled back and updated again.
- [ ] **The release workflow's build job** passes on the commit as a rehearsal
      (`gh workflow run release.yml --repo JumpKickOSS/jk --ref main`; "Rehearsing the release
      workflow").
- [ ] **The scoreboard and the examples re-run on the tip** (`e2e/BENCH.md`'s scoreboard, every
      jk-examples scenario), and the figures quoted in the notes are the committed ones.
- [ ] **The host-name scrub of the benchmark documents** is done (`e2e/BENCH.md`, `docs/`): no private
      machine name, account or path: `git grep -nE '<the fleet's host names>'` finds nothing.
- [ ] **`SECURITY.md`** describes this release: supported versions (the release's minor line), the release key and what it
      signs (the archives, the pack archive, the SDK's file list), how to report.
- [ ] **The release notes** (`CHANGELOG.md`, `## <version>`, no longer "unreleased") say in one
      line what an existing home or project must delete or regenerate (`delete ~/.jk`, `run jk
      lock`), what is refused, the known gaps, and quote only committed figures.
- [ ] **jk-examples' branch** is ready (below) and waits for the release.
- [ ] **The tap and the bucket** are not touched before the tag: their two commits (`Formula/jk.rb`,
      and `jk.json` at the bucket's root) are made by the
      release operator after the release is verified (runbook step 14).

## jk-examples

A branch in a clone of JumpKickOSS/jk-examples moves its pins to the release (the plugin SDK, the
starter guard packs) and relocks every workspace with the release's `jk lock`. It is pushed after
step 15, when it can be true: the release's SDK is served by jumpkick.build/repo (its scenarios
resolve `cc.jumpkick:jk-plugin-sdk:<v>` from there) and the release is out (`jk <v>` installs, its
pack carrying the guard packs at `<v>`). Where it waits is in the
release's tracking ticket.

Not done:
- the earlier client's `setup-terminal`, `setup-wsl`, `setup-windows` and `desktop`;
- auto-update;
- notarization of the macOS binaries (Gatekeeper quarantines a binary downloaded by a browser, but
  not one fetched by `curl` or `brew`; decided: not now);
- the SDK on Maven Central (jumpkick.build/repo only);
- the site's home page still lives in jk-java's `hosting/public`.
