# Releases of the Go jk: build, sign, publish, install, update

Status (2026-11-28, branch `release`): built, signed, verified and installed end to end against
local file servers, nothing published. `scripts/release/build.sh` builds all six platforms twice,
from two paths, and gets the same bytes. `sign.sh`, `verify.sh` and `publish.sh` (with a stub `gh`
and a local upload command) ran here. `install.sh` and `install.ps1` install from those sites
(`e2e/install_test.go`, `e2e/self_test.go`, `internal/release/...`). `install.ps1` runs under
PowerShell 7 on Linux for both archive kinds; Windows PowerShell 5.1 has not run it. No release
key exists, no site has been uploaded to, and no workflow has run on GitHub: the YAML passes
`actionlint`, and every script it calls ran here.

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

The Java pack makes each archive about 125 MiB: its jars are 60 MiB in `lib/` and 50 MiB in
`plugins/`, and they are already compressed. An installed home is about 350 MiB, because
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

`go run ./internal/release/cmd/jk-dist` has six subcommands:
- `build`: cross-compiles and packs.
- `sign`: writes the ed25519 files.
- `verify`: checks a site as a client does, plus every archive and every platform.
- `manifests`: writes the Homebrew formula and the Scoop manifest.
- `notices`: regenerates `THIRD_PARTY_NOTICES.md` (`-check` in CI).
- `keygen`: makes a key pair.

The release workflow runs the scripts in `scripts/release`:
- `build.sh VERSION SITE`
- `sign.sh VERSION SITE --latest`
- `publish.sh VERSION SITE`
- `verify.sh [VERSION]`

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
   binaries can never trust different keys. `sign.sh` refuses to run without
   `JK_RELEASE_SIGNING_KEY`. Signing is idempotent: a valid signature is kept.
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

`.github/workflows/ci.yml`. Every push and pull request runs only `scripts/ci/checks.sh` on Linux, so a
push is never held up by slow runners. Once a day and on request it runs everything:
- `scripts/ci/checks.sh`: gofmt, vet (all three GOOS on Linux), `go test -race -short ./...`, the
  notices check, shellcheck, and an `install.ps1` parse.
- `scripts/ci/e2e.sh`: the e2e suite and the pack suites, then `e2e/perfgate` over the metrics the
  suite recorded.

The Java job assembles the pack from `packs/java/jvm` (`scripts/ci/java-pack.sh`), runs the suites
with it, and passes the pack on as an artifact. The jk that builds it is the released Java jk that
`packs/java/jvm/.jk/ci/` pins by version and SHA-256, downloaded into a private build home by
`packs/java/build-home.sh`; the job needs no repository variable and no installed jk.

On the schedule:
- the slow tests (`-tags slow`);
- the network-gated tests (`JK_E2E_NETWORK=1`);
- the self-host build of jk's tree with the performance gate. Its budgets are in
  `e2e/perf-budgets.toml`, with the Java-only jk's figures beside them. `JK_PERF_SCALE` scales the
  wall budgets and `JK_PERF_RUNNER` names a quieter runner.

Every action is pinned by commit.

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

## What needs the owner

1. **The release key.** Create it with `jk-dist keygen -out <file>`, on a machine you trust, and
   keep the private file offline. Then:
   - store its base64 seed as the secret `JK_RELEASE_SIGNING_KEY` in the release environment;
   - put the public key in the repository variable `JK_RELEASE_KEYS`, in `BUILTIN_KEYS` in
     `install.sh` and in `$BuiltinKeys` in `install.ps1` (commit those two).
   - Decide on a second key held offline, for rotation. Both installers and the client accept
     several keys.
2. **The repository** (roadmap decision 2): the fresh `JumpKickOSS/jk`. The `release` environment
   needs required reviewers, and the Java pack's source variables must be set (CI section). Until
   the pack host's Java moves into this repository, it builds from a second checkout with a
   bootstrap jk. Which jk that is, and its installer URL, is your decision: the Java-only jk's
   installer serves `jumpkick.build/install.sh` today.
3. **The site.** Decide where `jumpkick.build/releases` is hosted, and store an upload command as the
   secret `JK_SITE_UPLOAD_COMMAND`. It is run as `sh -c "$cmd" upload <dir> <path>`, for example a
   `gsutil rsync` or an `rclone copy`.
   - The Java-only jk's Firebase hosting serves `/install.sh` and `/install.ps1` today. Switching
     them to this repository's installers moves every new install to the Go jk.
   - The old engine's release layout (`latest/LATEST` with an RSA signature inside it) is not kept.
     Old clients will not update into the Go jk.
4. **A Homebrew tap and a Scoop bucket** (repositories) to put `jk.rb` and `jk.json` in. Pushing to
   them is not automated.
5. **The first tag**, `v<version>`, pushed after the above. The workflow stops at the `release`
   environment for your approval before anything is uploaded.

Not done:
- the earlier client's `setup-terminal`, `setup-wsl`, `setup-windows` and `desktop`;
- auto-update;
- downgrade protection (an older signed version is installed when asked for by name; `LATEST`'s
  `issued` is not compared);
- notarization of the macOS binaries (Gatekeeper quarantines a binary downloaded by a browser, but
  not one fetched by `curl` or `brew`);
- Authenticode signing of the Windows executables.
