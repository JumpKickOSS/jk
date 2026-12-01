# Releases of the Go jk: build, sign, publish, install, update

Status (2026-11-29, branch `release070`, version 0.70.0): ready to release, nothing published.
`scripts/release/dry-run.sh` ran the whole flow here against a local file server, with a throwaway
key made by `jk-dist keygen -out … -pub …` (nothing printed): `build.sh` built all six platforms
twice, from two paths, to the same bytes (98 s at load 31); the Windows executables went out and
back with a stand-in signature (`swap-signed`); `sign.sh`, `publish.sh` with a stub `gh` (a draft),
`upload-site.sh` into a local site and `hosting.sh` staging ran; `install.sh` and `install.ps1`
installed 0.70.0 into clean homes (install.ps1 under PowerShell 7 on Linux, both archive kinds);
`jk self update` took a fake 0.69.9 to 0.70.0, rolled back and updated again; a replayed `LATEST`,
a `SHA256SUMS` changed under its signature, a tampered archive and a `LATEST` signed by another key
were refused by the clients and both installers. Not run: any workflow on GitHub (the YAML passes
`actionlint`, every script it calls ran here), cosign and the SLSA attestation (no cosign here; CI
makes them), a real Authenticode signature, Windows PowerShell 5.1. No real key exists; no site has
been uploaded to. The steps that need the owner's accounts are the runbook at the end.

## The site

```
<base>/latest/LATEST                       version <v>\nissued <unix-seconds>\n   (exactly two LF lines)
<base>/latest/LATEST.sig                   base64 ed25519 signature over LATEST
<base>/<v>/SHA256SUMS                      "<64 lowercase hex>  <name>\n" per archive, sorted, no duplicates
<base>/<v>/SHA256SUMS.sig                  base64 ed25519 signature over SHA256SUMS
<base>/<v>/jk-<v>-<os>-<arch>.tar.gz       linux, darwin × amd64, arm64
<base>/<v>/jk-<v>-windows-<arch>.zip       windows × amd64, arm64
<base>/<v>/<file>.sigstore.json            Sigstore bundle (cosign keyless) for each archive and SHA256SUMS
<base>/<v>/jk.rb, jk.json                  the Homebrew formula and the Scoop manifest of the version
```

`<base>` is `https://jumpkick.build/releases` unless `JK_RELEASES_URL` says otherwise. A version
directory never changes once published (`publish.sh` refuses to overwrite one with other bytes).
`LATEST` is the one pointer that moves, and it is uploaded last. The GitHub release for tag
`v<v>` carries the same files. The SLSA build provenance is a GitHub artifact attestation
(`gh attestation verify <file> --repo <owner/name>`).

### What an archive holds

```
bin/jk, bin/jkd, bin/jk-gocacheprog         (.exe on Windows)
LICENSE, NOTICE, THIRD_PARTY_NOTICES.md
packs/java/pack.json, describe.json, agents/, lib/*.jar, plugins/**, bin/jk-manifest-rewrite, THIRD_PARTY_NOTICES.md
```

What a pack ships is the pack's own `dist.toml` (globs, its notices file, the Go commands built per
platform into its `bin/`). A glob that matches nothing fails the build, so a release never ships
half a pack.

The Java pack makes each archive about 125 MiB (128–134 MB for 0.70.0; 24 MB without it): its jars
are 60 MiB in `lib/` and 50 MiB in `plugins/`, and they are already compressed. A shipped pack must
describe itself as the release's version (`dist.CheckPackVersion`: the Java pack's
`PackHostMain.VERSION`), or the build fails. An installed home is about 350 MiB, because
`versions/<v>/packs` and `<home>/packs` are both copies. The dashboard's vendored assets add
21.7 MB to `jkd`.

**What the Java pack's jars need.** They are platform-independent and are built once, by the pack
host's Java build (`packs/java/assemble.sh` from `server/pack-host`), then copied byte for byte into
every archive. Only `bin/jk-manifest-rewrite` is per platform, and it is built by the release with
the Go binaries.

Two things about the jars are not covered:
- **Jar reproducibility is not checked.** `build.sh` compares two packings of the same jars, not two
  builds of the jars.
- **No JDK ships.** At run time the pack host needs a JDK 25 or later, which the pack's toolchain
  support finds or downloads (`toolchainRequest: 25` in `pack.json`).

**How a pack is found.** `jkd` looks for packs in this order:
1. `--packs` and `$JK_PACKS`;
2. the `packs/` beside the `bin/` its own executable is in, through symlinks;
3. `<home>/packs`.

The second is how a package manager's install, which owns its files, reaches its pack:
- Homebrew keeps the archive in `libexec/` and links `bin/` into the prefix.
- Scoop shims `bin\*.exe` and keeps `packs\` beside it.

`TestReleaseShipsJavaPack` builds from that layout with no home packs.

## Building: `jk-dist` and `scripts/release`

`go run ./internal/release/cmd/jk-dist` has eight subcommands:
- `build`: cross-compiles and packs.
- `sign`: writes the ed25519 files.
- `verify`: checks a site as a client does, plus every archive and every platform.
- `manifests`: writes the Homebrew formula and the Scoop manifest.
- `notices`: regenerates `THIRD_PARTY_NOTICES.md` (`-check` in CI).
- `keygen`: makes a key pair (`-out` the private file, `-pub` the public one; then nothing is printed).
- `windows-exes` and `swap-signed`: the Windows executables out of the archives for Authenticode, and
  the signed ones back in (below).

The release workflow runs the scripts in `scripts/release`:
- `build.sh VERSION SITE`
- `sign.sh VERSION SITE --latest`
- `publish.sh VERSION SITE`
- `verify.sh [VERSION]`
- `notes.sh VERSION` (the `CHANGELOG.md` section), and for the orchestrator `upload-site.sh VERSION DIR`,
  `hosting.sh STAGE JAVA_REPO [--deploy]` and `dry-run.sh SCRATCH [JAVA_REPO]`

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
   before they use anything those files name, and an update with no trusted key is refused. The
   trusted keys are the union of:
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

`.github/workflows/verify-release.yml` re-verifies all three after every release and daily, for
`LATEST` and every GitHub release.

## CI

`.github/workflows/ci.yml`. Every push and pull request runs two Linux jobs side by side, so a push
is never held up by slow runners:
- `checks`: `scripts/ci/checks.sh`: gofmt, vet (all three GOOS on Linux), `go test -race -short ./...`
  without the e2e package, the notices check, shellcheck, and an `install.ps1` parse.
- `guard`: `scripts/ci/gate.sh guard`: the pinned Java jk's `jk guard` over `packs/java/jvm` (house
  rules, `KeyContract` tokens, size caps; with `CI` set an unformatted file fails it).

Once a day and on request it runs everything else:
- the checks on macOS and Windows;
- `scripts/ci/e2e.sh`: the e2e suite on all three, then `e2e/perfgate` over the metrics it recorded;
- the Java job: assembles the pack (`scripts/ci/java-pack.sh`), runs the e2e and pack Go suites with
  it, and passes the pack on as an artifact;
- the pack's own Java suite (`scripts/ci/gate.sh packtests`, `scripts/ci/java-pack-tests.sh`) under
  `JK_WORKER_BUDGET_MB`, the pinned jk's lease budget for its workers and test JVMs, so it fits a
  hosted runner's 16 GiB;
- the plugin batteries (`JK_E2E_NETWORK=1`, the e2e tests named `TestJavaQuarkus`,
  `TestJavaHibernate`, `TestJavaJavaFX`, `TestJavaLint`, `TestJavaThirdPartyPlugin`,
  `TestJavaGrails` and `TestJavaPlugin*`, chosen by that pattern);
- the slow tests (`-tags slow`) and the other network-gated tests;
- the self-host build of jk's tree with the performance gate. Its budgets are in
  `e2e/perf-budgets.toml`, with the Java-only jk's figures beside them. `JK_PERF_SCALE` scales the
  wall budgets and `JK_PERF_RUNNER` names a quieter runner.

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

`scripts/ci/gate.sh [stage...]` is what a branch passes before it lands on `main`; CI runs single
stages of it. Each stage's exit status, wall time and log (`JK_GATE_LOGS`, default
`target/gate/logs`) are reported, and the gate fails when any stage or the working tree changed.
The stages, in order: `assemble` (`packs/java/assemble.sh`), `guard` (the build home's engine
stopped first and given `JK_GATE_GUARD_WAIT` seconds, 20 by default), `checks`, `suites`
(`go test ./e2e ./packs/java/...`), `selfhost` (`TestSelfHostJavaTree`, network on, under
`flock $JK_GATE_SELFHOST_LOCK` when set) and `packtests`. The pinned jk runs only in the private
build home (`JK_PACK_BUILD_HOME`, default `$RUNNER_TEMP/jk-pack-build`, else
`/var/tmp/jk-pack-build`), never from PATH (`~/.jk/bin` is taken out of it). That home must be short
and outside any git checkout: the pack's own tests put Unix sockets under its private `HOME`
(`<home>/user/.jk-test-tmp/<pid>/…`, 102 bytes at most, which leaves about 24 characters for the
home) and some assert that their temp directory is in no repository; the gate refuses a home inside
the checkout, and CI uses `$HOME/jkb`. The Go suites run with the real `HOME` and no `JK_HOME`,
`JK_STORE_DIR` or `JK_M2_LOCAL`: each test makes its own private home seeded read-only from the
account's stores, or, with `JK_GATE_SEED_SUITES=1` (a machine with no stores of its own), from the
build home's.

On a 24-core workstation (2026-12-01, load 5–16, one run each): the guard with the store warm and
nothing compiled 69 s and an engine peak of 5,722 MiB; with everything compiled 3–9 s and
532–1,738 MiB. The pack's suite with every test rerun (`--rerun`, all
17,660 tests in 46 modules passing): uncapped 78 s and 6,804 MiB; as CI runs it
(`JK_WORKER_BUDGET_MB=6144`, and `JK_JOBS=4` for a 4-vCPU runner) 126 s and 3,565 MiB. The whole
gate: assemble 7 s, guard 23 s (20 of them the wait), checks 201 s, suites 262 s, selfhost 73 s.

## Installing

- `install.sh` needs POSIX sh, curl or wget, openssl, tar, and sha256sum or shasum.
  `JK_INSTALL_PLATFORM=<os>/<arch>` installs another platform's build.
- `install.ps1` runs on Windows PowerShell 5.1 (TLS 1.2 forced) and on PowerShell 7 on any OS. It
  uses `openssl` on PATH or Git for Windows' copy, because PowerShell has no ed25519. It unpacks a
  `.zip` with `Expand-Archive` and a `.tar.gz` with `tar`.
- **Homebrew and Scoop.** The release's `jk.rb` and `jk.json` pin each archive's digest from the
  verified `SHA256SUMS`. Scoop's `autoupdate` reads the next version's `SHA256SUMS`.
- `jk self update` refuses to run from a package manager's install and names that manager's update
  command (`--into-home` overrides).

Under the jk home:

```
<home>/versions/<v>/            each installed version, unpacked
<home>/versions/current         the version <home>/bin holds
<home>/versions/previous        the one jk self rollback returns to
<home>/bin/jk, jkd, …           copies of current's executables
<home>/packs/                   current's packs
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
`id-token: write`, and checks out nothing: it signs the eight executables the build job took out
of the Windows archives (`jk-dist windows-exes`: `jk.exe`, `jkd.exe`, `jk-gocacheprog.exe` and the
Java pack's `jk-manifest-rewrite.exe`, for amd64 and arm64), reads each back with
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
signature out), and `scripts/release/dry-run.sh` over the real Go-built Windows executables with a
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
- `releases/0.x/` of the Java jk stay. `releases/0.60.0/` must stay: `packs/java/build-home.sh`
  downloads the pinned Java jk from it to build the Java pack. The Go `jk self update 0.60.0` is
  refused (its `SHA256SUMS.sig` is RSA).
- `repo/`, `updates/` and the Hosting redirects to them (`/repo`, `/updates.json`, `/prices.toml`,
  `/rates.json`, `/libraries.toml`, `/jdks.json`) stay for the old clients and whatever reads them.

## Which download carries the Java pack

Measured in the dry run (0.70.0, linux/amd64): the archive with the pack is 129.7 MB; without it,
24.0 MB. The pack's jars are 109 MiB (60 in `lib/`, 50 in `plugins/`, already compressed); an
installed home is 351 MB. **0.70.0 ships the pack in every archive**: one signed download, nothing
fetched later, an offline install works, and Homebrew and Scoop own every file they install. A
Go-only user downloads 106 MB they do not use, and the site stores six copies of the jars (about
640 MB per release). Fetching the pack on first use in a Java workspace needs a signed pack archive
and a verified download path in jkd; that is a follow-up, not this release.

## Releasing 0.70.0 (the runbook)

**Where the release key is.** Releases are signed with an ed25519 key whose public half is built
into both installers and the binaries. The private key is made and kept offline by the maintainer,
with backups the maintainer holds; it is in no repository and on no shared machine. CI signs only
through the protected GitHub environment `release`, whose secret is readable by the publish job
alone, after the maintainer approves the deployment.

In order. **O** is the orchestrator, **owner** the maintainer. Nothing in this list prints a private
key: every key moves file to file, by redirection or a file copy, and copies are compared by hash
without being read.

1. **O**: merge this branch to `main`; CI (`ci.yml`) green on the merge.
2. **O**: optional rehearsal, `scripts/release/dry-run.sh /var/tmp/release-dry <jk-java checkout>`
   (about 5 min; prints `DRYRUN PASSED`; removes nothing outside its scratch).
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
8. **O**, the tag on that commit: `git tag -a v0.70.0 -m "jk 0.70.0" && git push origin v0.70.0`.
   `release.yml` runs: build (about 30 min with the checks), authenticode (check its summary says
   nothing was skipped), then waits for approval.
9. **owner**: approve the `release` deployment of the run in the Actions page. The publish job signs,
   attests, verifies and makes a **draft** GitHub release.
10. **O**, a machine with `gh` logged in: `gh release download v0.70.0 --repo JumpKickOSS/jk -D /var/tmp/jk-0.70.0`.
11. **O**, a machine with the maintainer's Google account logged in to gcloud, a dry pass then the upload:
    ```
    JK_UPLOAD_DRY_RUN=1 scripts/release/upload-site.sh 0.70.0 /var/tmp/jk-0.70.0
    CLOUDSDK_CORE_ACCOUNT=<owner's account> scripts/release/upload-site.sh 0.70.0 /var/tmp/jk-0.70.0
    ```
12. **O**, a machine with the maintainer's Firebase login: `scripts/release/hosting.sh /var/tmp/jk-hosting ~/src/oss/jk-java --deploy`
    (a jk-java checkout there, or copy one; it refuses unless the served `LATEST` verifies).
13. **O**: `gh release edit v0.70.0 --repo JumpKickOSS/jk --draft=false --latest`, then
    `gh workflow run verify-release.yml --repo JumpKickOSS/jk -f version=0.70.0` and watch it pass
    (ed25519, every archive, Sigstore bundles, SLSA provenance).
14. **O**, the post-release check from clean homes, on each OS:
    - Linux: `H=$(mktemp -d /var/tmp/jk-clean.XXXX); curl -fsSL https://jumpkick.build/install.sh | HOME=$H JK_HOME=$H/.jk sh && HOME=$H $H/.jk/bin/jk --version` says `jk 0.70.0`; `jk self update --check` says it is the latest.
    - macOS: the same, with OpenSSL 3 on PATH (`brew install openssl@3`).
    - Windows: `$env:JK_HOME="$env:TEMP\jk-clean"; irm https://jumpkick.build/install.ps1 | iex`, then
      `jk --version` and `Get-AuthenticodeSignature $env:JK_HOME\bin\jk.exe` (Valid).
    - Evidence from anywhere: `scripts/release/verify.sh 0.70.0` with cosign and gh.
15. **O**: remove the clean homes; record the release in `docs/plan.md` Status.

Not done:
- the earlier client's `setup-terminal`, `setup-wsl`, `setup-windows` and `desktop`;
- auto-update;
- notarization of the macOS binaries (Gatekeeper quarantines a binary downloaded by a browser, but
  not one fetched by `curl` or `brew`; decided: not now);
- a Homebrew tap and a Scoop bucket to publish `jk.rb` and `jk.json`;
- the site's home page still lives in jk-java's `hosting/public`.
