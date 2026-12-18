# Install

The current release is 0.73.0 (`CHANGELOG.md`), for Linux and macOS on amd64 and arm64 and for
Windows on amd64 and arm64. 0.70.0 and 0.70.1 were withdrawn: their archives are no longer on the
release site or on GitHub, and only their git tags remain. Install with the installers, Homebrew
or Scoop, or build from source (below).

## The installers

Linux and macOS (`install.sh`):

```
curl -fsSL https://jumpkick.build/install.sh | sh
```

Windows (`install.ps1`):

```
irm https://jumpkick.build/install.ps1 | iex
```

Both install `jk` and the packs into `$JK_HOME` (default `~/.jk`), with `jk` in `$JK_HOME/bin`:
one executable, the client and the daemon it starts (`jk daemon run`). They read:

| Variable | Meaning |
|---|---|
| `JK_HOME` | Where jk lives (default `~/.jk`) |
| `JK_VERSION` | A version to install (default: the latest) |
| `JK_RELEASES_URL` | The release site (default `https://jumpkick.build/releases`) |
| `JK_RELEASE_KEYS` | Trusted ed25519 public keys, base64, comma separated |

What they check before installing anything: the signature on `LATEST` and on `SHA256SUMS`
(an ed25519 SSH signature, verified with `ssh-keygen`), then the archive against `SHA256SUMS`. A
failed check installs nothing. `install.sh` needs `curl` or `wget`, `ssh-keygen` (OpenSSH 8.0 or
later), `tar`, and `sha256sum` or `shasum`. It supports Linux and macOS on amd64 and arm64.
`install.ps1` runs under Windows PowerShell 5.1 and PowerShell 7, and needs `ssh-keygen` (the
Windows OpenSSH Client, or Git for Windows).

Each version is unpacked to `$JK_HOME/versions/<v>`; `versions/current` and `versions/previous`
record which is active. A running `jk` keeps its file: the old binary is renamed aside. If
`$JK_HOME/bin` is not on `PATH`, the installer prints the line to add.

A release builds its key into both installers and into `jk`; `JK_RELEASE_KEYS` adds others.

`install.sh --with-java` (or `JK_INSTALL_WITH=java`) also installs the Java pack's files, verified
against the same `SHA256SUMS`. Without it, jk fetches them into `$JK_HOME/pack-payloads` the first
time a Java project needs them; `jk pack install java` fetches them at any time (for a CI image, or
a machine about to go offline).

## In CI

Install with the installer in the pipeline (cache `$JK_HOME` between runs if you like). With `CI`
set, jk never writes a tracked file and never moves the installed version: when the project's
`jk-lock.toml` is of a form the installed jk does not read as it is, jk runs the newest release
that does, fetched beside it from the same signed site, and says so in one line (`jk 0.75.2 runs
this project (form 1); installed 0.76.0`). The project's committed form chooses the jk, so a new
release never breaks a pipeline; a form retired for more than two weeks fails with `run jk locally
and commit the regenerated files`. To pin a version, install it with `JK_VERSION` and set
`JK_AUTO_UPDATE=0`: nothing is fetched then.

## Homebrew

macOS and Linux, from the tap `JumpKickOSS/homebrew-tap`:

```
brew install jumpkickoss/tap/jk
```

The formula installs `jk` from the same archives as the installers,
checked against the digests it pins. Homebrew owns those files: update with `brew upgrade jk`, not
`jk self update`. jk keeps its state in `~/.jk` (`JK_HOME` moves it), and fetches the Java pack's
files there as above.

## Scoop

Windows, from the bucket `JumpKickOSS/scoop-bucket`:

```
scoop bucket add jumpkick https://github.com/JumpKickOSS/scoop-bucket
scoop install jumpkick/jk
```

The manifest installs the Windows archive, checked against the digest it pins, and puts `jk` on
`PATH` through a Scoop shim. Scoop owns those files: update with
`scoop update jk`, not `jk self update`. State and the Java pack's files go to `~\.jk` as above.

## `jk self`

| Command | What |
|---|---|
| `jk self update` (alias `upgrade`) | Install the latest release, or a version, verified the same way, then restart the daemon |
| `jk self rollback` | Make the version before the last update current again |
| `jk self status` | Which version is installed, and the one rollback returns to |

`jk self` reads `JK_RELEASES_URL` and `JK_RELEASE_KEYS` like the installers. It is for an install
made by the installers; a Homebrew or Scoop install is updated by its package manager.

## `jk wrapper`

`jk wrapper` writes `./jk` and `./jk.bat` into a project: scripts that run jk and install it if
need be.

## From source

```
go build -o <dir>/ ./cmd/jk
```

That is enough for Go projects. The Java harness also needs its JVM side built from
`packs/java/jvm` by `packs/java/assemble.sh`, which downloads the pinned released Java jk 0.60.0 to
build it (`JK_PACK_BUILD_HOME=/var/tmp/<dir> packs/java/assemble.sh`; see `packs/java/README.md`).
Point jkd at it with `JK_PACKS=<repo>/packs`.

## Shell integration

`eval "$(jk activate zsh)"` keeps the project's toolchains on `PATH` (PowerShell:
`jk activate pwsh | Out-String | Invoke-Expression`, or `powershell` for Windows PowerShell 5.1);
`jk shell` starts a shell with them; `jk deactivate` says how to remove the hook. A prompt never
starts a daemon: it reads the workspace's activation cached under `$JK_HOME/activation`, else asks a
running daemon, else computes it. `jk completion` writes completion scripts for bash, zsh, fish,
pwsh and powershell.

`jkx <tool>`, installed beside `jk`, is `jk tool run <tool>`.

## What is missing

- Only the latest release can be installed; 0.70.0 and 0.70.1 cannot (withdrawn).
- The formula was tried with 0.72.0 on macOS arm64 (install, `brew test`); the manifest was last
  tried on Windows amd64 with an earlier release's files (`scoop install`); neither was installed
  from at 0.73.1. Linux, Intel Macs,
  Windows arm64 and upgrades through either have not been tried. The formula has no `livecheck`
  block.
- The macOS binaries are not notarized (a browser download is quarantined; `curl`, the installers
  and Homebrew are not). On Windows the user service (`jk daemon install-service`, a Task
  Scheduler task) does not restart a daemon that was killed.
- `jk activate` does not write an rc-file block.
