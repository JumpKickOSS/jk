# Install

**Not released yet.** No release has been published and no release signing key exists. The
installers and `jk self` are implemented and tested only against a local file server
(`e2e/self_test.go`, `internal/release`, `docs/design/release.md`). Until a release exists, build
from source (below).

## The installers

Linux and macOS (`install.sh`):

```
curl -fsSL https://jumpkick.build/install.sh | sh
```

Windows (`install.ps1`):

```
irm https://jumpkick.build/install.ps1 | iex
```

Both install `jk`, `jkd`, `jk-gocacheprog` and the packs into `$JK_HOME` (default `~/.jk`), with
the binaries in `$JK_HOME/bin`. They read:

| Variable | Meaning |
|---|---|
| `JK_HOME` | Where jk lives (default `~/.jk`) |
| `JK_VERSION` | A version to install (default: the latest) |
| `JK_RELEASES_URL` | The release site (default `https://jumpkick.build/releases`) |
| `JK_RELEASE_KEYS` | Trusted ed25519 public keys, base64, comma separated |

What they check before installing anything: the signature on `LATEST` and on `SHA256SUMS`
(ed25519, verified with `openssl`), then the archive against `SHA256SUMS`. A failed check installs
nothing. `install.sh` needs `curl` or `wget`, `openssl`, `tar`, and `sha256sum` or `shasum`. It
supports Linux and macOS on amd64 and arm64. `install.ps1` needs `openssl.exe` (Git for Windows has
one).

Each version is unpacked to `$JK_HOME/versions/<v>`; `versions/current` and `versions/previous`
record which is active. A running `jk` keeps its file: the old binary is renamed aside. If
`$JK_HOME/bin` is not on `PATH`, the installer prints the line to add.

A release builds its key into both installers and into `jk`; `JK_RELEASE_KEYS` adds others. Until
0.70.0 is published, the installers in this repository have no key built in and need
`JK_RELEASE_KEYS`.

## `jk self`

| Command | What |
|---|---|
| `jk self update` (alias `upgrade`) | Install the latest release, or a version, verified the same way, then restart the daemon |
| `jk self rollback` | Make the version before the last update current again |
| `jk self status` | Which version is installed, and the one rollback returns to |

`jk self` reads `JK_RELEASES_URL` and `JK_RELEASE_KEYS` like the installers.

## `jk wrapper`

`jk wrapper` writes `./jk` and `./jk.bat` into a project: scripts that run jk and install it if
need be.

## From source

```
go build -o <dir>/ ./cmd/jk ./cmd/jkd ./cmd/jk-gocacheprog
```

That is enough for Go projects. The Java harness also needs its JVM side built from
`packs/java/jvm` by `packs/java/assemble.sh`, which downloads the pinned released Java jk 0.60.0 to
build it (`JK_PACK_BUILD_HOME=/var/tmp/<dir> packs/java/assemble.sh`; see `packs/java/README.md`).
Point jkd at it with `JK_PACKS=<repo>/packs`.

## Shell integration

`eval "$(jk activate zsh)"` keeps the project's toolchains on `PATH`; `jk shell` starts a shell
with them; `jk deactivate` says how to remove the hook. `jk completion` writes completion scripts
for bash, zsh, fish and pwsh.

## What is missing

- 0.70.0, the first release, is prepared but not published (`CHANGELOG.md`;
  `docs/design/release.md`, the runbook). The Java pack ships inside every archive (about 130 MB).
- No Homebrew tap or Scoop bucket yet: the release carries `jk.rb` and `jk.json`.
- The macOS binaries are not notarized; the user service is systemd only.
- `install.ps1` runs under PowerShell 7 (tested on Linux); Windows PowerShell 5.1 has not run it.
- `jk activate` does not write an rc-file block.
