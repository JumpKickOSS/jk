# Install

The current release is 0.74.0 (`CHANGELOG.md`), for Linux and macOS on amd64 and arm64 and for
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

### A mirror of the release site

A network that cannot reach `jumpkick.build` serves a copy of the release site's files, under the
same paths, and names it in `$JK_HOME/config.toml`:

```toml
[release]
site = "https://mirror.example.com/jk"
```

jk's updates and the Java pack's files then come from there and nowhere else. `JK_RELEASES_URL` goes
over it for the command it is set for (`jk self update`, `jk pack install`, or a build, `jk new`,
`jk sync`, `jk ide`, `jk deps` or other command that fetches a pack); the background update never reads it. The site is an `http://` or `https://`
URL without a login in it: jk prints the URL, so it refuses one.

The mirror needs no key: what it serves must be what JumpKick released, checked against the release's
signature, or the digest your installed jk holds for its pack, before anything is unpacked. A mirror
that signs its own releases has its key in `trusted-keys = ["<key>"]` beside `site`. JDKs and a
project's packages do not come from it.

## In CI

Install with the installer in the pipeline (cache `$JK_HOME` between runs if you like). With `CI`
set, jk never writes a tracked file and never moves the installed version: when the project's
`jk-lock.toml` is of a form the installed jk does not read as it is, jk runs the newest release
that does, fetched beside it from the same signed site, and says so in one line (`jk 0.75.2 runs
this project (form 1); installed 0.76.0`). The project's committed form chooses the jk, so a new
release never breaks a pipeline; a form retired for more than two weeks fails with `run jk locally
and commit the regenerated files`. To pin a version, install it with `JK_VERSION` and set
`JK_AUTO_UPDATE=0`: nothing is fetched then.

With a remote cache configured, a CI's builds upload to it by default only on a CI jk knows by its
runner's own variable and its pull-request signal (GitHub Actions, GitLab CI, Buildkite, Travis
CI, Bitbucket Pipelines, Drone, AppVeyor, Azure Pipelines, AWS CodeBuild: the table in
`docs/user/remote-cache.md`), never for a pull or merge request. On Jenkins, TeamCity, CircleCI,
or a CI that sets only `CI`, set `JK_CACHE_REMOTE_WRITE=1` in the jobs that should upload. Give
the write credential only to trusted jobs, and do not share a jk home between pull-request jobs
and trusted ones.

**A coding agent's verification build.** An agent that ends its task with `CI=true jk build` (or
`test`, `guard`) on a laptop gets, for that command: plain output; no self-update; no implicit
write of `jk-lock.toml` or of the agent wiring (where the lock is missing or out of date, as after
an edit of `jk.toml`, the build goes on with what it resolved and warns: run `jk lock` and commit
it; an image push there, and a release anywhere, stops instead); `jk guard` checking formatting where it
would rewrite it (`[format] enforce = true`); and no upload to a remote cache. Nothing else
changes.

## Homebrew

macOS and Linux, from the tap `JumpKickOSS/homebrew-tap`:

```
brew install jumpkickoss/tap/jk
```

The formula installs `jk` from the same archives as the installers, checked against the digests it
pins. That `jk` is an entry point: its first command installs jk into `~/.jk` (`JK_HOME` moves it)
the way the installers do, and from then on every `jk` runs the one in `~/.jk`, which updates itself
there. `brew upgrade jk` changes only the entry point, not the jk you run; `brew uninstall jk`
leaves `~/.jk` (delete it to remove jk entirely). The Java pack's files go to `~/.jk` as above.

The entry point installs nothing and runs as itself for `--version` and `--help`, on CI, with
`JK_AUTO_UPDATE=0` (or `auto-update = false`), offline, and for an hour after an install failed.
It refuses (exit 2, saying how to fix it) a home that others could change: one owned by another
user, writable by its group or others, under a directory another user can rename, or whose `bin/jk`
is a link.

## Scoop

Windows, from the bucket `JumpKickOSS/scoop-bucket`:

```
scoop bucket add jumpkick https://github.com/JumpKickOSS/scoop-bucket
scoop install jumpkick/jk
```

The manifest installs the Windows archive, checked against the digest it pins, and puts `jk` on
`PATH` through a Scoop shim. That `jk` is an entry point, as Homebrew's: its first command installs
jk into `~\.jk`, which updates itself; `scoop update jk` changes only the entry point and `scoop
uninstall jk` leaves `~\.jk`.

## `jk self`

| Command | What |
|---|---|
| `jk self update` (alias `upgrade`) | Install the latest release, or a version, verified the same way, then restart the daemon |
| `jk self rollback` | Make the version before the last update current again |
| `jk self status` | Which version is installed, and the one rollback returns to |

`jk self` reads `JK_RELEASES_URL` and `JK_RELEASE_KEYS` like the installers. It acts on the jk in
`~/.jk` (`JK_HOME`), however it was installed; from a Homebrew or Scoop jk with nothing installed
yet, `jk self update` installs it there.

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
- Homebrew was tried on macOS arm64 and Scoop on Windows x86-64: install, first command, update,
  upgrade and uninstall. Linux, Intel Macs and Windows arm64 have not been tried. Scoop does not
  uninstall jk while an agent's `jk mcp` started through it runs: close the agent first. The
  formula has no `livecheck` block.
- The macOS binaries are not notarized (a browser download is quarantined; `curl`, the installers
  and Homebrew are not). On Windows the user service (`jk daemon install-service`, a Task
  Scheduler task) does not restart a daemon that was killed.
- `jk activate` does not write an rc-file block.
