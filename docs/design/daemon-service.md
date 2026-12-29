# The daemon as a user service

Status: implemented (`internal/service`, `cmd/jk/service.go`). Tested on Linux against a real
`systemctl --user`; the launchd and Task Scheduler backends are tested only as rendered text and
command lists, not run on macOS or Windows.

Without a service, the first `jk` command of a home spawns `jkd` detached, and it stops ten
minutes after it last had a client, a job or anything in hand (a pack host or worker running, a
graph in memory, an HTTP request open); the next command starts another, which plans from what
the last one kept on disk. With one, the user's service manager owns the daemon: it starts it at login and
starts it again when it crashes.

```
jk daemon install-service     # write the unit, load it, enable it, start it
jk daemon uninstall-service   # stop it, unload it, remove the file
jk daemon status              # a "Service" row: unit name, manager, state (jsonl: "service"); "starting" until its jkd answers
```

| OS | Unit | Crash restart | Commands |
|---|---|---|---|
| Linux | `~/.config/systemd/user/jkd-<id>.service` (`$XDG_CONFIG_HOME` honoured) | `Restart=on-failure`, `RestartSec=2` | `systemctl --user daemon-reload`, `enable --now`, `start`, `stop`, `restart`, `disable --now` |
| macOS | `~/Library/LaunchAgents/build.jumpkick.jkd.<id>.plist` | `KeepAlive` `{SuccessfulExit: false}`, `RunAtLoad` | `launchctl bootstrap gui/<uid>`, `kickstart` (`-k` to restart), `bootout` |
| Windows | Task `\JumpKick\jkd-<id>` at logon, its XML kept in `%LOCALAPPDATA%\JumpKick\services` | `RestartOnFailure` every minute, 999 times; no time limit | `schtasks /Create /XML`, `/Run`, `/End`, `/Delete` |

`<id>` is 12 hex digits of the sha256 of the absolute jk home, so each home has its own unit. The
unit runs the daemon this `jk` would spawn, its own executable (links resolved; for an installed jk
that is `<home>/bin/jk`, which `jk self update` replaces in place), as `jk daemon run --home
<home> --idle-timeout 0`, with the environment a spawn would get (the minimal one: `PATH`, the
locale, `JK_*` but the settings of one command such as `JK_OFFLINE` and `JK_CACHE_REMOTE`,
`workspace.CommandVar`; no proxy, which each command brings, `internal/netproxy`;
the file is owner-only). A line added to the unit by hand counts for jkd's own work and for a request
that carries no environment, never for a command that sent its own (`lookupFor`, internal/pipeline). A Windows task has no environment of its own:
jkd gets the logon's, and its home from `--home`. Task Scheduler restarts only a task that fails
to start, so the task runs `jk daemon supervise --home <home> --idle-timeout 0`, which runs `jk
daemon run` as its child in a job object and starts it again whenever it ends other than
successfully. A `jk.exe` that cannot be started at the logon is not tried again by the scheduler
(conhost started, and ended with the reason); the next client asks for the task's start.
`docs/user/install.md` states the Windows builds the task is for.

An install that fails is undone: the unit file it wrote is removed and unloaded, or the unit that was there
before is written and loaded again.

Only a crash is restarted. `jk daemon stop`, `jk self update` and a jkd that finds another
already serving the home exit 0, and no manager restarts a clean exit.

## How the verbs route once a unit is installed

- **First command / `jk daemon start`.** A client that finds no daemon asks the manager to start
  the unit and waits up to 15 s for it, instead of spawning. When the unit's process already runs
  but does not answer (another client just started it, or it is draining after a stop), the client
  waits 2 s and then spawns a successor itself, as it does on a version takeover. A manager that
  cannot be reached (no user session bus) also falls back to the spawn. The election keeps one
  daemon in every case; a spawned one runs outside the unit until it idles out, and the next
  start goes through the unit again.
- **`jk daemon stop`.** The daemon drains (or stops at once with `-n`) over its socket as before,
  then the manager is told to stop the unit, which cancels a restart pending after a crash. When
  jobs are still draining the manager is left alone (its stop signal would cut the drain to jkd's
  10 s signal grace); the clean exit that follows is not restarted.
- **`jk daemon restart`.** The daemon is asked to drain (it releases the home at once), then the
  manager restarts the unit: a unit's daemon still draining gets the stop signal and its 10 s
  grace. A daemon that was spawned before the unit was installed is handed over this way.

## Test hook

`JK_SERVICE_DRY_RUN=<dir>` writes the unit file into `<dir>` instead of the manager's directory
and appends every manager command to `<dir>/commands.log` instead of running it; state is
reported as `unknown`, and a client that would start the unit records the start and spawns. It is
for tests (`e2e/service_test.go`) and is never written into a unit.
