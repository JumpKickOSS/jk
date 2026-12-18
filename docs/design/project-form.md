# A project's form: the record of what jk wrote into it

Epic JK-PDQQ5, tickets JK-41ZN1 (the record) and JK-WZZA2 (the agent wiring rides on it). The
lock's format is in `docs/manifest.md`; the agent wiring in `docs/user/agents.md`.

jk writes files into a project: `jk-lock.toml`, and, once a person ran `jk agents`, jk's section of
`AGENTS.md` and each agent's files (`.mcp.json`, `.claude/settings.json`, rule files). Their
shape changes between releases. A project records which shape it holds as one number, its
**form**; every release declares the form it writes (`release.Form`, `internal/release/form.go`).
The form moves only when a release changes what jk writes into projects, never by itself, and
only upward.

## The record

- **In the lock**: `form = <N>`, the first key of `jk-lock.toml`, on the line after its header
  comment, before every table:

  ```toml
  # jk-lock.toml: written by jk. Edit jk.toml and run jk lock instead of editing this file.
  form = 1

  [inputs]
  ```

- **In the agent wiring**: the begin marker of jk's `AGENTS.md` section carries the same number,
  `<!-- BEGIN:jumpkick form=1 -->`. It stands for every file `jk agents` wrote in that root. It is
  the same number, and the lock vouches for it: a job that writes a lock at this form regenerates
  an older wiring beside it in the same step, so where a lock names this jk's form the marker is
  not read. A project of a go.mod alone holds no lock (below); there the marker is the record.

Every release also declares the oldest form whose project files it reads as they are,
`release.ReadsSince` (same file). While the layout of the lock and of the wiring is unchanged it
stays where it is (1 today); a release that changes either layout sets it to its own `Form`.

**A lock with no form line** is a lock whose record is missing, not an older format: the current
parser either reads it, and then it is treated as a lock of a form this jk reads as it is (where
jk may not write it runs from it unchanged; elsewhere the form line is added), or fails with the
plain parse error naming `jk lock`, as any lock it cannot read. There is no form 0 beyond that.

## Who may write what

"Frozen" is `CI` set to a true value, or the off switch (`auto-update`: `JK_AUTO_UPDATE=0` in the
environment, or `[config] auto-update = false` in the jk home's `config.toml`; a project's
`jk.toml` may not set it). One function says which and where (`release.UpdatesOff`), the same
that holds the background update (`docs/design/release.md`, "Updates without asking"); the switch
is read first, so with both set the cause named is the switch. Every error and note names that
cause, never the other. Frozen means no **implicit** write of a project's files and
no fetch of a release. A command whose purpose is the write (`jk lock`, `jk update`, `jk agents`)
writes whatever this says.

| Who | Writes | Frozen | Not frozen |
|---|---|---|---|
| A job (`build`, `test`, `run`, `lock`, …) | its lock's sections that moved (as before forms); the form: lock line **and** wiring, through `settleLock` (`internal/pipeline/form.go`), the one function that brings a project to this jk's form | sections as before; the form never, unless the verb is `jk lock` / `jk update`; a record it reads as it is runs, with an info fact | the form line and the wiring together, or neither (a wiring file it cannot write leaves both, one warning naming it) |
| The IDE sync (`jk sync`, `jk ide`, `ide/model`) | the sections it resolved | never the form | never the form |
| `jk toolchain pin` | one pin row | never the form (a new lock names none) | never the form |
| `jk agents` | the wiring it is asked for | yes (explicit) | yes |
| The client's check | nothing, ever: a repository with no `jk.toml` is never written by the form | never | never |
| The client's check, newer form | nothing; fetches a release | never fetches: the error says why and how to proceed | updates jk and runs the command again |
| jkd's start | the home's user-level wiring, once per form (`agents.json`) | as not frozen (no tracked file) | re-applies, silently |

Every lock write goes through `writeLockFile`, which never writes a lower form over a higher one
(it reads the file's form again just before). The job trusts the parsed lock's form; the text scan
(`workspace.ReadForm`, the client's) reads past its first KiB when that does not settle it, and
stops at a merge's conflict marker.

**A lock that does not parse** (an unresolved merge's conflict markers, any TOML error, a key this
jk does not know at a form it reads) names no form, whatever its text says: a form is trusted only
from a lock that parses (`ParseLock`, or for a newer or older layout the TOML document's `form`
key). No job writes it, frozen or not, at any form; each job warns, naming its first bad line:
`jk-lock.toml does not parse at line 2 (<<<<<<< HEAD), so this build resolved without it and wrote
nothing: resolve it or run jk lock` (a warning, code `core:lock`: a state the person must act on,
said on every job until it is fixed). The packs then resolve as with no lock, as a first build
does (the Java pack in lock mode, from its repositories): the build is correct, not pinned. `jk
lock` replaces the file with a lock at this form.

**Regeneration rewrites only what is jk's already** (`agents.Regenerate`): jk's section of
`AGENTS.md` (which must carry jk's marker), and every file of each agent the project is wired for,
an agent being wired when one of its files holds jk's own entry (a file named for jk, `CLAUDE.md`'s
import of `AGENTS.md`, jk's MCP server key, jk's hook command). Of those agents' files only the
ones holding jk's entry are rewritten: a deleted file stays deleted, and so does an entry a person
took out; a directory or file of another agent with nothing of jk's in it (`.vscode/`, a
teammate's `.cursor/`) is no consent, and no file appears for it: `jk agents` stays the one way a
file appears. Before writing, every file it would rewrite must take a write, or nothing is written
(a read-only `AGENTS.md`: one warning on each job, `AGENTS.md cannot be written (permission
denied): the form stays`). A hand edit inside jk's markers is replaced with the section, as the
section's own text says it will be; nothing says so (see "Open").

**Which workspaces hold a lock.** Every root with a `jk.toml` (a Go-only or node workspace
included: its first job writes a lock of the header and the form line alone), and every root
where a pack locked something (a Java project from its `pom.xml` alone, as today). A root known
only by its native files whose packs lock nothing (a go.mod, a package.json without a jk.toml) gets
no lock: jk writes nothing into such a repository (`workspace.OutputDir`), so there is nothing of
jk's in it for a form to describe, and no newer jk's file for an older jk to meet. If it is wired
for agents, the marker is its record. Writing a lock there instead would break the promise that
zero-configuration Go and node repositories stay untouched, for no reader.

**`jk-lock.toml` is watched** (`jk watch`, `jk dev`): a person's edit of it starts a build, as an
edit of any input does; jk's own writes of it and of the wiring do not. Each such write is noted
under the jk home before it is made (`internal/ownwrite`: the file's digest), and the poller drops
a change whose bytes are jk's last noted write (`fswatch.Poller.Own`); the store's staging temps
(`.put-…`), through which the lock and the agent files are written, are never watched
(`cas.IsStaging`). So the rewrite a form move or a resolve makes inside the watch loop wakes no
second build. A record excuses one change and is consumed by it: once a watch has seen the file,
any later change is a person's, an edit reverted to jk's bytes included (it builds, so the last
build never ran on the reverted-from text). A record no watch consumed is pruned by the home's
cache retention (`ownwrite.Prune`, from `Pipeline.Maintain`): at once when its file is gone, and
after 14 days (`ownwrite.MaxAge`). Two watches of one project at once (`jk watch` and `jk dev`)
share the record, so the second to see jk's write builds once.

## The check

`cmd/jk/form.go`, before every command (exempt: `self`, `version`, `help`, `completion`, `daemon`,
`doctor` and `agent-hook`; `mcp` regenerates nothing). It reads the record once, at the root the
client knows:

1. The nearest `jk.toml` from `-C` or the working directory: the client's settings search
   (`clientcfg.FindProject`, under `JK_CEILING_DIRECTORIES`), which the verb's output decision
   reads anyway and which is kept for it, so the climb is done once per invocation.
2. The lock's head beside it (at most 1 KiB, up to the first table). A `jk.toml` with no lock beside
   it may be a member's: the next `jk.toml` up is found and its lock read.
3. Only when no lock was found, or the lock names a form other than this jk's: the `AGENTS.md`
   marker at that root.

With no `jk.toml` the start directory itself is read (a zero-configuration project, checked where it
is run: at its root, where an agent runs).

**No verb knows the workspace root at this point**: the root is jkd's answer (`workspace.Open`:
a member listed by its root's `[workspace]`, a native `go.work` root, a project a pack's marker
file claims, which only the packs' claims in jkd know). The client knows the nearest `jk.toml`, so
the check reads there and one `jk.toml` up. What it does not see is a member of a native root or of
a root found by a pack's marker, and a subdirectory of a zero-configuration project: a lock of a
newer form there is met by the job, which fails naming it (`NewerRefusal`); a lock of an older form
there is regenerated by the job, as everywhere.

Cost (`BenchmarkFormCheck`, cmd/jk, a lock of this form, a wired `AGENTS.md`, a 13-level path on
btrfs, the host at load 29): the read of the lock's head is 5-6 µs, from the root or six levels
below; with the `jk.toml` search it saves the verb, 14 µs from six levels below and 8 µs from the
root. The climb of the first slice (two failed opens per level and both reads) measured 31-35 µs
in the same run. No budget row moves (`go.tiny.*` runs in a zero-configuration repository).

| What it finds | Not frozen | Frozen |
|---|---|---|
| A lock of this jk's form | nothing (the marker is not read) | nothing |
| A form newer than this jk's | **older jk**: update and re-run (below) | no fetch: one error naming the cause and how to proceed |
| A lock of an older form from `ReadsSince` on, or of none | the next job writes it back at this form with the wiring beside it, one notice line | the job runs from it as it is, writes nothing, an info fact; `jk lock` writes |
| A lock older than `ReadsSince` | the next job resolves it anew and writes it at this form, with the wiring | the job fails, naming `jk lock` (error 3); `jk lock` writes |
| No lock in a `jk.toml` workspace | the next job writes one (the form alone) and regenerates an older wiring beside it | nothing written; an info fact |
| No lock, no `jk.toml`, a marker of an older form | nothing: no job writes there, and the check never writes | nothing |
| A lock that does not parse | the job resolves without it, writes nothing, one warning | the same |

**Regenerating the lock.** The lock is read only by jobs, so a job is where it is regenerated. A
lock of a form from `ReadsSince` on (or of none) is in this form's layout: a job reads it as any
lock (frozen where its inputs did not move: no resolve, no network) and writes it back with this
form's line. That is regeneration of what jk owns, not a migration: no code reads an older layout.
A lock older than `ReadsSince` is not parsed at all: regenerating it is resolving the members anew
and writing a new lock. For form 1 the 0.73 lock is read as it is with `form = 1` added, and an
offline laptop builds at its first 0.74.0 command. A lock that does not parse stays as it is
(above): never overwritten by a build, replaced by `jk lock`.

**The notice** (severity `notice`, code `core:form`, so a person sees it under `-q`, and `-O
jsonl` carries it as a `diagnostic` record):

    notice: rewrote jk-lock.toml, AGENTS.md, .mcp.json for form 1 (jk 0.74.0): commit them

One line per root: the job that writes the lock regenerates the wiring (`pipeline.Rewire`, which
jkd's front serves with `agents.Regenerate`; a job that arrives before the front installed it
waits for it) and names both. The client never writes the wiring: a repository with no `jk.toml`
keeps the wiring `jk agents` wrote until `jk agents` runs again. In agent mode (`-a`) the verdict
carries the line (`notice: …`), since the agent is who commits the files; `-O jsonl`, the details
and `jk-results.md` keep it as a diagnostic.

**Caches** need nothing: every cache jk keeps lives in the home and is keyed by the version and
inputs that made it; `target/` holds build outputs that actions rebuild.

**What a person wrote** (a `jk.toml` key renamed in a release) is never rewritten: it stays the
plain error naming the fix (`docs/manifest.md`).

## On CI and with updates off

Frozen (above): a pipeline never breaks merely because a release appeared, and jk writes no
project file by itself. A record this jk reads as it is (none, or a form from `ReadsSince` on)
runs unchanged with an info fact (`-v`, `-O jsonl`, the details) naming the cause. Only a lock
older than `ReadsSince`, which this jk would have to resolve anew, fails the job, naming `jk lock`
(error 3). A newer form fails without fetching (error 4). `jk lock`, `jk update` and `jk agents`
write all the same: that is what they are for. Choosing an older jk for CI by the form is JK-92YQ9.

## Group roots

A group root (`[workspaces]`) runs each member's command on a client of its own; each gets the
check at the member's root. A member whose lock or marker is of a newer form stops that member's
run with the error its job would end with (`jk-lock.toml is at form N and this jk (V) reads form M
at most: run any jk command in the project from a shell, which updates jk first`); the others run,
and the group fails naming it. Each member's job writes its own lock back and says its own notice
line: one line per member lock rewritten.

## The first run of 0.74.0 on a developer's machine

What appears or changes in an existing project, by kind (the release note quotes this). Nothing
needs the network: a lock that parses is written back as it is, with the form line.

- **A Java workspace (or a Maven project) with a lock**: the first job (`jk build`, `jk test`, `jk
  lock`, …) reads the lock as 0.73.1 did and writes it back with `form = 1` as its first key;
  nothing else in it changes unless a pack's resolution moved, as on any build. If the project is
  wired, the same job rewrites the wiring. One notice: `rewrote jk-lock.toml, AGENTS.md for form 1
  (jk 0.74.0): commit them`.
- **A Go-only or node workspace with a `jk.toml`**: the first job writes a new `jk-lock.toml` of
  two lines (the header and `form = 1`), an info note saying so, and, if the project is wired, a
  notice naming the wiring files it rewrote. Commit them.
- **A repository with no `jk.toml`** (a go.mod or a package.json alone): nothing appears or
  changes, wired or not; `jk agents` brings its wiring to 0.74.0's.
- **The wiring**, wherever it is rewritten: jk's section of `AGENTS.md` (its begin marker becomes
  `<!-- BEGIN:jumpkick form=1 -->`) and every file holding jk's entry, where 0.74.0 writes them
  differently (`.mcp.json`, `.claude/settings.json`, rule files). No
  agent is newly wired. Commands that run no job (`jk status`, `jk code …`) in a project with a
  lock leave both to the next job.
- **The home**: the first daemon rewrites the user-level wiring of `jk agents -g`, silently, and
  `agents.json` gains `"form": 1`. `~/.jk/agent-hook/` (0.73.0's) is left; delete it.

So a release note says: commit the rewritten `jk-lock.toml` and agent files after the first build;
nothing needs `jk agents` or `jk lock` by hand.

## The older jk

A form newer than this jk's: jk has its daemon update it the way the background update does, and
runs the same command line again as the version now current (`cmd/jk/form.go`, `formNewer`):

1. A home whose current version is newer than this jk already (the background update swapped
   while it ran, or this is an older binary) runs that version at once (step 6).
2. Frozen (the off switch, CI: `release.UpdatesOff`) or offline (`JK_OFFLINE`, `[config]
   offline`), nothing is asked (error 4, with that cause's remedy). Only the home this binary is
   installed in (`release.Own`) and only a jk the background update may replace
   (`release.Eligible`: not a development build, a package manager's install or a checkout's
   binary, with a trusted key, the version the home's installer made current) go on; another is
   error 4 too.
3. The client asks its daemon (started when none runs) with `daemon/update`; it never stops a
   daemon to update. The daemon applies the background update's own switch (its environment, its
   starter's, any connected client's) and stages a release that reaches the form
   (`release.StageForForm`): a release whose form, by the signed index, is N or newer (it reads
   the project as it is, or brings it forward with the usual notice: upgrade only), from the site
   and keys of the binary and the home's `config.toml` alone (`release.HomeRelease`; never
   `JK_RELEASES_URL` or `JK_RELEASE_KEYS`).
4. Before any request: a release staged already that reaches the form is taken; one that reaches
   it but is refused or set aside here (a failed trial) is error 2b, naming why, since when, and
   `jk self update <v>`, which installs it all the same. The site is then asked at most once per
   ten minutes per home (`release.FormCheckEvery`; the check is recorded as the background
   update's is): within that, the last check answers (error 2a), so a lock naming form 999 costs
   one request per ten minutes, not four per command.
5. The swap is the background update's: at an idle boundary (`RunAtIdle`, `atIdle`,
   `release.SwapStaged` under the activation lock, with its trial and notice), never while a job
   runs, the next job held off while it happens. While other shells' jobs run the client asks
   again every half second, says once on stderr after two seconds `waiting for 2 running build(s)
   to finish before jk updates`, and gives up after ten minutes (error 1, naming the count and
   "run the command again"); Ctrl-C ends the wait and leaves the jobs alone. A failed step never
   falls through to a swap.
6. The command runs again as `<home>/bin/jk` (`homeExe`; exec on Unix; on Windows a child the
   parent waits for, an interrupt meanwhile the child's alone). That jk says once `jk 2.1.0 (was
   2.0.0)` and proves it reaches its daemon (the trial), or hands the proof back to the version
   before (the rollback), as after any background swap; its client drains the old daemon (whose
   jobs finish) and starts its own, as any client of a new version does.

So the two fit as one: the background update stages and swaps when it finds a newer release on
its own schedule; a project of a newer form asks the same daemon to do so now, under the same
rules, and waits; either may have done the staging. Nothing of it reaches stdout: a person sees
one line on stderr (`jk-lock.toml is at form 2: updating jk`, a hint `-q` drops), and under `-O
jsonl` it says nothing of its own (the new jk's `self-updated` record carries the fact). The run
again gets `JK_FORM_RERUN=<N>` and takes it out of its own environment as it starts, so nothing it
starts inherits it; one that still does not read form N fails (error 2c) instead of updating
again; any other value of the variable stops nothing. `jk mcp` never updates mid-session: it skips
the check, and a job it runs in a project of a newer form answers its tool with the one error (the
job's `NewerRefusal`); the agent's client starts it again as the jk then current. A job that meets
a newer lock (an MCP build under an older daemon) fails naming it; it never writes.

## The errors

1. `jk-lock.toml is at form 3 and this jk (0.74.0) reads form 2 at most; updating jk failed: <why>.
   Install a newer jk and run the command again`
2. (a) `jk-lock.toml is at form 3 and this jk (0.74.0) reads form 2 at most, and no release
   writes form 3 yet (last checked 12 min ago): the jk that wrote it is newer than any released;
   use that jk` (or `the last check, 12 min ago, failed: <why>`); (b) `… reads form 2 at most; jk
   0.75.0, which writes it, is refused on this machine since 3 h ago (<why>): jk self update
   0.75.0 installs it all the same`; (c) in the jk an older one updated to and ran again: `… and
   jk 0.74.1, which an older jk updated to and ran again for it, reads form 2 at most: install a jk
   that reads form 3 and run the command again`
3. `jk-lock.toml is at form 1, older than any this jk (0.80.0) reads as it is (form 2 on), and jk
   writes no project file by itself here: CI=true. Run jk lock with jk 0.80.0 on a developer's
   machine and commit what it rewrites`; with updates off: `… auto-update is off
   (JK_AUTO_UPDATE). Run jk lock with jk 0.80.0 (it writes here too), or turn updates on, and
   commit what it rewrites`
4. `jk-lock.toml is at form 3 and this jk (0.74.0) reads form 2 at most, and jk fetches no release
   by itself here: <cause>. <remedy>`, by cause: the off switch (`auto-update is off
   (<home>/config.toml). Install a jk that reads form 3 (jk self update does), or turn updates on,
   and run the command again`), CI (`CI=true. Pin a jk that reads form 3 in the pipeline`),
   offline (`… Run the command again online, or install a jk that reads form 3`), and a jk that may
   not update its home (`this jk is not the one installed in its home (…). Run the jk installed in
   the home, or install a jk that reads form 3, and run the command again`)

Each is one error diagnostic coded `core:form` and exit 2 (`error: …` plainly), from the client's
check and from a job alike. CI counts as set for any value of `CI` but empty, `0` or `false`
(`release.CISet`).

## The home

The home's record of wirings (`<home>/agents.json`) holds `form` too. A daemon of a release
whose form is newer than the record's re-applies each user-level wiring the record lists (`jk
agents -g`), once, when it starts, and stamps the record; nothing is printed (no tracked file
changed). This replaces `jk self update`'s re-application of every recorded project and home and
the hidden `jk agents --reapply`: one mechanism, which also covers installer, Homebrew and Scoop
upgrades and other machines. Stale state a former jk kept in the home (0.73.0's
`~/.jk/agent-hook/`) is not listed anywhere: a list of what earlier releases wrote is the
compatibility record AGENTS.md forbids. From this form on, a file or directory jk's agent features
create in a home is listed in the record (as `dirs` are), and a form move removes the listed ones
the new jk no longer writes.

## What moves the form

A release that changes a byte jk writes into a project: the lock's layout or a key of it (that
release makes the lock reader refuse the forms below the new one, and a job regenerate such a lock
by resolving it anew, rather than read it in a layout it no longer has), a pack's
lock section, jk's `AGENTS.md` section (a pack's `section.md` included), an agent's file `jk agents`
writes, the hook command. The pre-tag checklist (`docs/design/release.md`) asks it. A tripwire
holds the agent files and the lock's layout: `TestFormDigest` (`internal/release`) digests the
section and every file `jk agents --all` writes into a sample project (with the shipped packs'
`section.md`, with and without the rename tool, and merged into a project's own files), and the
encoding of a sample lock, and compares them with `internal/release/testdata/form-digest.txt`,
which names the form and `ReadsSince` it was taken at, whether that form was released, and the
last release's layout digest (the lock's encoding and the markers): a layout that differs from it
fails until `Form` and `ReadsSince` both move. A change under an unreleased form is recorded with `-update-form-digest`; under a
released one the test fails until `Form` moves. Not covered: a pack's own lock section (the Java
pack's layout lives in its JVM source); a pack contract test is the place for it.

## Open

- **A hand edit inside jk's markers** is replaced without a word. Saying so needs to know what jk
  wrote there: in a form move the old section's text is whatever an earlier jk wrote, and at this
  form the section is rewritten only by the AGENTS.md refresh after a build, which runs once the
  job's outcome is sent, with no line to a person. Either a digest of the written section beside
  the marker, or the refresh moved into the job, would let it say so.
