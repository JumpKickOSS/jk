# `jk dev`: the program, its sidecars, and a restart on every change

`jk dev` builds the program `jk run` would start, starts the services the manifest declares beside
it (a database, a docs server, any command: *sidecars*), starts the program with the environment
they contribute, and then watches the workspace: on a change it rebuilds, and when the build
succeeds it restarts the program. A build that fails leaves the running program up and says so.
Ctrl-C stops the program and every sidecar, with everything they started.

```bash
jk dev                     # the program of this directory's member (or the workspace's one program)
jk dev -- --port=9090      # arguments for the program
jk dev -m backend/rest     # pick the program at a workspace root, as jk run does
jk dev -T                  # the program alone, without [dev.sidecars]
jk dev --debounce-ms 300   # quiet time after a save before the rebuild (default 150)
jk dev -O jsonl            # every event on stdout, one JSON object a line
```

The session runs inside `jkd`, as a job of verb `dev`: `jk status` lists it, and it ends when its
client goes (Ctrl-C, a closed terminal, a killed `jk`) or when `jkd` stops. Either way the
program is stopped first, then the sidecars in reverse start order, each with its whole process
tree (a soft signal, then a kill: 3 s of grace for the program, 15 s for a sidecar, so a
container engine's `compose up` can stop its containers).

## What a change does

The workspace is polled for changed files (no file-event service; the period adapts to the
tree's size, 100 ms to 2 s, about 2% of one core at most). Output trees, version control, dot
directories, `node_modules`, the lock and editors' backup files are not watched. A burst of saves
is one change: the rebuild starts once the tree has been quiet for the debounce, or 2 s after the
first save of a burst that never goes quiet.

| After the rebuild | The session |
|---|---|
| it succeeded and changed what the program runs | stops the program and starts the new one; `dev-ready` again once it is ready |
| it changed nothing the program runs (a README edit) | leaves the program running: `nothing the app runs changed` |
| it failed | leaves the program running and prints the errors: `build failed: …; the app keeps running` |
| it was the first build, and failed on the project's configuration (nothing to run) | ends the session, saying why |
| the program exited on its own | says so; the next successful build starts it again |

The rebuild is the same build `jk run` does (the same cache, so a one-line edit is an incremental
compile and a package; "changed" is judged by the build's step keys, so an undone edit, all cache
hits, still restarts the program), and the restart is a new process: there is no in-process class reload and
no framework dev mode (Quarkus dev mode) in this release. A development dependency
(`[java.dev-dependencies]`, Spring Boot DevTools) is beside the program. A change to a
`[dev]` table mid-session is reported, not applied: restart `jk dev`.

## Sidecars (`[dev.sidecars]`)

```toml
[dev.sidecars]
db  = { command = "docker compose up --force-recreate db", env = { PYTHONUNBUFFERED = "1" }, ready-pattern = "listening on IPv4 address", ready-timeout = "3m", run-before = true }
web = { command = ["npm", "run", "dev"], cwd = "../web", ready = "http://localhost:5173", front-door = true }
docs = { command = "mkdocs serve", restart = "on-exit" }
```

| Key | Meaning | Default |
|---|---|---|
| `command` | A string split as a shell splits words (whitespace separates, quotes group, a backslash is literal unless it precedes a quote, a space or a backslash), with nothing expanded and no shell; or the argv array | required |
| `cwd` | Working directory, relative to the manifest that declares the sidecar | `"."` |
| `env` | Values laid over the inherited environment | none |
| `ready` | An HTTP(S) URL polled until it answers 2xx/3xx (a `localhost` URL is tried on `127.0.0.1` and `[::1]`) | none |
| `ready-pattern` | A regular expression over the sidecar's stdout and stderr lines; a sidecar has `ready` or `ready-pattern`, not both. With neither, one second alive is ready | none |
| `ready-timeout` | `"60s"`, `"2m"`, `"500ms"`, or a number of seconds. A sidecar that is not ready in time, or exits first, **fails the session** with its last lines | `"60s"` |
| `front-door` | This sidecar's `ready` URL is the session's address (`dev-ready`, the `ready ·` line) | `false` |
| `run-before` | The program starts only once this sidecar is ready (a database it connects to at startup). Other sidecars start beside it | `false` |
| `restart` | `never` (the exit is reported, the session goes on) or `on-exit` (restarted after 0.5 s, 1 s, 2 s, … up to 30 s; five failures in a row and jk dev gives up; a run that passed its probe or lasted 30 s starts the count over) | `"never"` |

Every sidecar starts at once, before the first build ends: a database initialises while the
program compiles. Sidecars start once per session and survive the program's restarts.

The workspace root's table and the table of the member `jk dev` runs in are both read; the
member's entry wins a name both declare. Any other key is refused by name, with its place in the
file. `jk build`, `jk test` and `jk run` never read the table, and nothing in it is part of a
build's key.

## The program's own readiness (`[dev] ready`)

```toml
[dev]
ready = "http://localhost:8080/actuator/health"   # or: ready-pattern = "Started \\w+ in"
ready-timeout = "90s"
```

The same three keys give the program a probe, run after every start and every restart. Without
one, the program is ready once a port it prints answers (`Tomcat started on port 8080`,
`listening on :3000`, as MCP's `run start` judges it), and `http://localhost:<port>` is the
session's address when no sidecar is the front door; a program that prints no port is ready
after 3 s of quiet following its last line, or after 15 s if it has printed nothing (a first line
can be late on a loaded machine). A probe that fails is said; the session goes on (the next save may fix it).

Ready means this session's program is serving, not that something answers on its port. Before
each start, the port of the `ready` URL (a `localhost`, loopback or `0.0.0.0` one), or with no
`[dev]` probe the port the program's previous run printed, is checked; when another program
already listens there the session says so, with its pid and command where the OS tells (Linux's
`/proc`, macOS's `lsof`, Windows' TCP table): `port 8080 is already taken by pid 4242 (node
server.js) on 127.0.0.1`. That program's answers never make the session ready: only once it lets
go of the port, or the program starts listening beside it (another address on the same port),
does the probe count. A program that has exited is never ready, and one that exits before it was
ready is reported with its last lines (`listen tcp 127.0.0.1:8080: bind: address already in
use`). The program speaks no protocol for any of this; a free port costs one refused connection
(the OS's table on Windows) before the start.

## Environment

The program and every sidecar get the environment of the shell `jk dev` was started from, less
jk's own secrets (repository logins, forge tokens, the signing passphrase, the remote cache's
token: `internal/secrets`); the workspace root's `.env` and the member's fill in what the shell
does not set. Every process with a `ready` URL is `JK_DEV_<NAME>_URL` in every other process's
environment (`JK_DEV_WEB_URL=http://localhost:5173`; the program's is named after its member).

A `.env` file has a `NAME=value` a line, with an optional `export` before it, and `#` comments. A value may stand in
double quotes, single quotes or backticks, over several lines too, as Node's `--env-file` and the dotenv package
read it:

```sh
SIGNING_KEY="-----BEGIN PRIVATE KEY-----
MIIE...
-----END PRIVATE KEY-----"
```

In double quotes `\n`, `\t`, `\r`, `\"` and `\\` are escapes; in the others nothing is. Nothing is expanded. After
the closing quote only a comment may follow. A quote that is never closed is part of a value that ends with its line. Without
quotes a comment starts at a `#` after a space. `jk env` prints the same values.

Running `jk dev` is consent to run the sidecar commands the repository's manifest names, as
`jk run` is consent to run its program.

## Output

On a terminal the program's lines are its own, each sidecar's line is prefixed with its name in a
colour chosen from the name (`db │ …`), and the session's notes and a failed build's errors go to
stderr. Under `-O jsonl` every event is a line: the builds' events as for `jk build`, and

| `type` | Fields |
|---|---|
| `sidecar-started` | `name`, `pid` |
| `sidecar-output` | `name`, `stream`, `line` |
| `sidecar-ready` | `name`, `url`, `frontDoor` |
| `sidecar-exited` | `name`, `pid`, `exit`, `restartInMs`, `gaveUp` (an exit the session did not cause) |
| `app-started`, `app-exited` | `module`, `pid` (`exit`) |
| `app-output` | `module`, `stream`, `line` |
| `dev-ready` | `url` (the first front door), `urls`, `app` |

These are the Java-only jk's names and fields, so its `example-dev-smoke.sh` runs against this jk
unchanged. A carriage-return repaint (a bundler's percentage) shows as its final state.

## Memory

At rest a session costs the program and its sidecars, plus `jkd` and the harness's host as they
already are: no extra process. Each of the session's processes is leased against jkd's memory
ledger (`docs/design/leases.md`), charged at its sampled resident set, so a build beside a running
program is admitted against the memory the program holds.

## What is missing

- **A front end's own dev server.** The Java-only jk started a Node member's `dev` script (Vite,
  `ng serve`, Next) as an inferred sidecar, the front door with hot reload. This jk serves the
  front end from the program's build instead (the JVM serves the bundle under `static/`), and a
  front-end edit rebuilds the bundle and restarts the program; the session says so for each such
  member. Declare the dev server in `[dev.sidecars]` to run it.
- A whole workspace as one stack (every program of a root at once, each restarted on its own
  changes): `jk dev` runs one program, picked as `jk run` picks it.
- In-process reload: Quarkus dev mode, class hot-swap. This one restarts the process; Spring Boot
  DevTools, declared under `[java.dev-dependencies]`, is beside the program and restarts nothing by
  itself, for a rebuild replaces the process.
- The keys `r` (rebuild and restart), `c` (clear) and `q` (quit) on a terminal.
- MCP starts no dev session: its `build` tool lists the build verbs only, and `run` starts the
  program alone. One started over `POST /api/jobs` gets jkd's minimal environment.
- The sessions' builds are not recorded as runs of their own (`jk history` does not list them).
- Tested on Linux only. On Windows the session uses the same process containment as every job
  (a job object), not verified for a dev session; macOS is not verified either.
