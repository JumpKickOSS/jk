# Install

The current release is 0.75.0 (`CHANGELOG.md`), for Linux and macOS on amd64 and arm64 and for
Windows on amd64 and arm64. Releases before 0.74.3 are deleted from the
release site and from GitHub, and only their git tags remain. Install with the installers, Homebrew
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
| `JK_HOME` | Where jk lives (default `~/.jk`); needed where `HOME` (`USERPROFILE` on Windows) is not set |
| `JK_VERSION` | A version to install (default: the latest) |
| `JK_RELEASES_URL` | The release site (default `https://jumpkick.build/releases`) |
| `JK_RELEASE_KEYS` | Trusted ed25519 public keys, base64, comma separated |
| `JK_INSTALL_STALL` | `install.sh`: seconds a download may stand still before the install gives up (default 30) |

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
time a Java project needs them; `jk pack install java` fetches them at any time (for a CI image, say).

A machine that is to build Java offline needs more than the pack: a JDK for jk's own Java side, and the
project's packages. While it is online:

```
jk pack install java
jk toolchain install jdk 25   # not needed when a JDK 25 or later is installed
jk sync                       # in each project: its lock's packages, into jk's store
jk build                      # once in each: also what its tests and plugins fetch as they run
```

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

This `jk` is a small script. The first time you run it, it installs jk into `~/.jk` (`JK_HOME` moves
it) with the same installer as above, checked against the digest the formula pins; from then on it
runs the jk in `~/.jk`. So `which jk` shows Homebrew's script, `jk self status` the jk that runs.
On Linux the installer needs `ssh-keygen` (your distribution's OpenSSH client).

jk updates itself in `~/.jk` (`jk self update` does it now); `brew upgrade jk` changes only the
script. `brew uninstall jk` leaves `~/.jk`: delete it to remove jk entirely.

## Scoop

Windows, from the bucket `JumpKickOSS/scoop-bucket`:

```
scoop bucket add jumpkick https://github.com/JumpKickOSS/scoop-bucket
scoop install jumpkick/jk
```

`scoop install` runs the installer above (`install.ps1`, checked against the digest the manifest
pins), which installs jk into `~\.jk`, and puts that `jk` on `PATH`. A jk already there is kept. jk
updates itself in `~\.jk` (`jk self update` does it now); `scoop update jk` changes only the
package. `scoop uninstall jk` leaves `~\.jk`: delete it to remove jk entirely. If you delete `~\.jk`
and keep the package, `scoop uninstall jk` and install it again.

## `jk self`

| Command | What |
|---|---|
| `jk self update` (alias `upgrade`) | Install the latest release, or a version, verified the same way. The daemon stops when its jobs are done: an installed service starts again as the new version, and without one the next command starts it |
| `jk self rollback` | Make the version before the last update current again; the daemon as above |
| `jk self status` | Which version is installed, and the one rollback returns to |

`jk self` reads `JK_RELEASES_URL` and `JK_RELEASE_KEYS` like the installers. It acts on the jk in
`~/.jk` (`JK_HOME`), however it was installed.

## `jk wrapper`

`jk wrapper` writes `./jk` and `./jk.bat` into a project: scripts that run jk and install it if
need be.

## Uninstall

`jk daemon stop` (and `jk daemon uninstall-service`, if you installed the service), delete `~/.jk`
(`JK_HOME`), and take its `bin` out of `PATH`: the line you added to your shell's profile, or on
Windows the entry in your user `Path`. `~/.jk` holds jk's settings, logins, build history, caches, your own
packs (`local-packs`) and the toolchains it downloaded; a project keeps only its `jk.toml`, `jk-lock.toml` and `target/`. With
Homebrew or Scoop, uninstall the package too.

## From source

```
go build -o <dir>/ ./cmd/jk
```

That is enough for Go projects. The Java harness also needs its JVM side built from
`packs/java/jvm` by `packs/java/assemble.sh`, which downloads the released jk it pins to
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

- Only the latest release can be installed; the earlier ones are deleted.
- Homebrew was tried on macOS arm64 and Scoop on Windows x86-64: install, first command and
  uninstall. Homebrew on Linux, Intel Macs and Windows arm64 have not been tried. While an agent's
  `jk mcp` started through Scoop runs, `scoop uninstall jk` leaves Scoop's `jk.exe` behind: close
  the agent first. The formula has no `livecheck` block.
- The macOS binaries are not notarized (a browser download is quarantined; `curl`, the installers
  and Homebrew are not).
- On Windows the user service (`jk daemon install-service`, a Task Scheduler task at logon) is for
  Windows 10 2004 (build 19041), Windows Server 2022, and later. Earlier builds (Windows 10 1809
  and LTSC 2019, 1903, 1909, Server 2019) run the task with a console host that is said to drop
  the quotes around a path, so a `jk.exe` or a `JK_HOME` with a space in its path would not start;
  jk has not been tried there.
- That task restarts a daemon that dies. A `jk.exe` that cannot be started at the logon (missing,
  or held open by another program) is not tried again by itself: the next `jk` command starts the
  task.
- `jk activate` does not write an rc-file block.
