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
  and the list of the files the wiring holds beside the section ("The list", below):
  `<!-- BEGIN:jumpkick form=1 files=.claude/settings.json,.mcp.json,CLAUDE.md -->`. It stands for
  every file `jk agents` wrote in that root. It is
  the same number, and the lock vouches for it: a job that writes a lock at this form regenerates
  an older wiring beside it in the same step, so where a lock names this jk's form the marker is
  not read. A root with no lock and no `jk.toml` (a go.mod, a package.json or a Maven `pom.xml`
  alone) holds none until a pack locks something there (below); there the marker is the record,
  and the next job regenerates an older wiring alone.

Every release also declares the oldest form whose project files it reads as they are,
`release.ReadsSince` (same file). While the layout of the lock and of the wiring is unchanged it
stays where it is; a release that changes either layout sets it to its own `Form`. It is 2 today: form 2
is the first whose lock holds the Java pack's section as rows, not as a text per member.

**A lock with no form line** is a lock whose record is missing, not an older format: the current
parser either reads it, and then it is treated as a lock of a form this jk reads as it is (where
jk may not write it runs from it unchanged; elsewhere the form line is added), or fails with the
plain parse error naming `jk lock`, as any lock it cannot read. There is no form 0 beyond that.

## Who may write what

"Frozen" is a CI, or the off switch (`auto-update`: `JK_AUTO_UPDATE=0` in the environment, or
`[config] auto-update = false` in the jk home's `config.toml`; a project's `jk.toml` may not set
it). A CI is any of the variables CI services set, `ci.Vars`: `CI`, `CONTINUOUS_INTEGRATION`,
`GITHUB_ACTIONS`, `GITLAB_CI`, `BUILDKITE`, `CIRCLECI`, `TRAVIS`, `BITBUCKET_BUILD_NUMBER`, `DRONE`,
`APPVEYOR`, `TF_BUILD` (Azure Pipelines), `TEAMCITY_VERSION`, `CODEBUILD_BUILD_ID` and
`JENKINS_URL`, set to anything but empty, `0`, `false`, `no` or `off`; the cause names the first found
(`TF_BUILD=True`). Jenkins' generic `BUILD_NUMBER` is not one: a local script sets it too. One function says which and where (`release.UpdatesOff`), the same
that holds the background update (`docs/design/release.md`, "Updates without asking"); the switch
is read first, so with both set the cause named is the switch. Every error and note names that
cause, never the other. Frozen means no **implicit** write of a project's
form (the lock's form line, the agent wiring) and no fetch of a release. On a CI, whatever the switch
says, it means no implicit write of the lock at all ("The lock on a CI", below); the switch alone
leaves a job writing the sections that moved. A command whose purpose is the write (`jk lock`, `jk update`, `jk agents`)
writes whatever this says.

| Who | Writes | Frozen | Not frozen |
|---|---|---|---|
| A job (`build`, `test`, `run`, `lock`, …), from the command line or MCP | its lock's sections that moved; the form (not at a release's checkout, below): lock line **and** wiring, through `settleLock` (`internal/pipeline/form.go`), the one function that brings a project to this jk's form; in a root with no lock and no `jk.toml`, the wiring alone; after a build, jk's section of `AGENTS.md` when the members' packs changed it (`agents.RefreshGuide`) | sections: on a CI never, one warning (below), unless the verb is `jk lock` / `jk update` or the request asked for a fresh lock (`--update-lock`); with the switch alone, written; the form never, unless the verb is `jk lock` / `jk update`; the section never; a record it reads as it is runs, with an info fact (with the off switch and an older wiring, a notice naming `jk agents`) | the form line and the wiring together, or neither (a wiring file it cannot write leaves both, one warning naming it); with no lock, the wiring or nothing |
| The IDE sync (`jk sync`, `jk ide`, `ide/model`) | the sections it resolved | on a CI nothing, the same warning; never the form | never the form |
| `jk toolchain pin` | one pin row | never the form (a new lock names none) | never the form |
| `jk agents` | the wiring it is asked for; never over a newer form: a root whose marker or lock is newer (or whose marker's form is not a number), or for `-g` a home whose `agents.json` is, refuses, `-R` included, run from inside the project or naming it from outside (`AGENTS.md is at form 2 and this jk (0.74.0) reads form 1 at most: run jk -C <root> agents -R, which updates jk first`: the client's check of that run is what updates jk) | yes (explicit) | yes |
| The client's check | nothing, ever | never | never |
| The client's check, a form this jk does not read as it is | nothing; may fetch a release | runs the release that reads it, side by side, the home's current unchanged; fetches it only in CI, online (below) | newer: updates jk and runs the command again; older: the job's |
| jkd's start | the home's user-level wiring, once per form (`agents.json`) | as not frozen (no tracked file) | re-applies, silently |

**The lock on a CI.** A job on a CI (`ci.Detect`) that did not ask for the lock never writes it,
whatever moved: a pin of a manifest, a pack's own rows (a plugin, a tool), a git dependency's
commit, or no lock at all (`lockState.write`, `errLockHeld`). It goes on with what it resolved, as
off a CI, and warns once a job (code `core:lock`): `jk-lock.toml is out of date, and jk writes no
lock by itself on a CI (CI is set): this run went on with what it resolved; run jk lock and commit the
file` (`is missing` where there is none). A job that uploads or makes a release is the exception (below). Any
other does not fail: a coding agent sets `CI=true` for its
verification build right after it edits `jk.toml`. Nothing later needs the file: the packs are
handed the sections the job resolved, never the file, and the action keys take what was resolved. The next
job resolves in lock mode again, from the lock as committed, says the same and takes its results from
the cache; a version a manifest leaves open is so chosen anew each time, which is what the warning
is for. The Go and node packs lock nothing (their pins are in `go.sum` and the package manager's
lock), so a moved pin of theirs is no warning, and a missing lock that would hold the form alone is
the info fact it was. `jk sync` and the IDE model judge the CI by the asker's
environment, which their params carry (`env`). `jk toolchain pin` is a command whose purpose is the write.

Beside a held lock, a program that opens `jk-lock.toml` itself (a script a build step runs, a test)
reads the lock on disk, not what the job resolved: nothing hands it the difference but the warning.
`jk deps`, `jk why` and `jk export` do not read it so: each resolves as a build would, from the
committed lock, and writes no lock, so they show the moved pin the lock lacks. They are resolutions
of their own, and say nothing of the lock being out of date; a version the manifest leaves open may
be chosen anew in each. A lock none of them could read is said (`lockState.unreadWarning`): one that
does not parse, or one of a form this jk does not read, which refuses where a build refuses.

**A lock replaced unread.** A lock of a form before `ReadsSince` is resolved anew, and nothing it held
is kept: not its versions, not a git dependency's commit, not a `jk toolchain pin`. The verb that
writes the new one over it says so in one warning a job (code `core:lock`, `lockState.replacedWarning`),
and so does `jk lock` over a file that does not parse; the warning names a few members where not all
were resolved, its `data` every one, and it is not given where the old file held no pack's rows, no
git dependency and no toolchain pin. No other verb writes over a file that does not parse: `jk add`,
`jk remove`, `jk update`, the relocks of `jk release`, and `jk lock` with `-m` or `--update-lock`,
which resolves not every member, refuse it, naming `jk lock`, the first three before they edit
`jk.toml` (`lockState.editable`). Until then its pins bind nothing, in a build, in a
shell's activation or in `jk toolchain list`, which notes it (`readLockAsJob`). A job that may not
write the new lock, as its wiring did not move or as it is the IDE sync, warns and names `jk lock`;
`jk lock` itself then fails, naming the file in the way, since that lock is what it was run for.

**A release needs the lock its commit holds.** Where the lock is missing, out of date or does not
parse, a verb that makes, installs or ships artifacts (`build`, `package`, `dist`, `assemble`,
`native`, `docs`, `image`, `install`, `publish`: `makesArtifacts` in `plannables`,
`internal/pipeline/pipeline.go`) at the release tag's clean checkout, and any of `jk release`'s own
jobs, ends with an error, on a CI or off one, a fresh lock asked for (`--update-lock`) or not:
`jk-lock.toml is out of date, and a release is made only from the lock its commit holds: run jk lock,
commit the file, move the tag v1.2.0 there and run this again`, and for a verb that makes a snapshot
elsewhere (not `publish`) `; to make a snapshot instead, run jk lock and run this again`; under
`jk release`, before its tag, the end is `and run jk release again` (`lockState.remedy`). It says so
once the plan shows it
(`lockState.held`), with nothing scheduled, sent or written, and `jk release` so before it tags. The
job's own write would come after the tree was judged clean, and what it made would be in no commit's
lock. `jk uninstall` makes nothing and is never stopped.

A verb whose answer is its own (`checksOnly`: `test`, `guard`, `run`, `compile`, `check`, `format`,
`audit`, `deny`, …) runs there all the same. A pack may package on
the way to its answer (the Java pack's `test`, `guard` and `run` make the jar), so the job is planned
again as a snapshot, and warns with the version it is of (`core:snapshot`: `HEAD is v1.2.0 but
jk-lock.toml is out of date, so this run went on with what it resolved, as 1.2.0-SNAPSHOT, not the
release: …`, in place of the CI's own warning; the suffix is the pack's, `snapshotSuffix` in its
`pack.json`): nothing it leaves is named for the release, and a test
that asserts the release's version and fails there has its reason beside it, in the agent's verdict
too. A new verb is placed in that list, or `TestEveryVerbIsPlaced` fails.

No job at a release's checkout writes into the tree by itself, whatever its verb (`sealed` in
`runVerbOnce`, `Pipeline.AtRelease`): a changed file would stop the publish after it. It moves no
form (nor does an upload), writes no lock its plan moved (a `checksOnly` verb's warning says so),
quarantines no flaky test (the re-run is counted all the same) and only checks where `[format]
enforce` formats first; and the `AGENTS.md` refresh after a build leaves the section. What was asked
for is written: `jk lock`, `--update-lock` on a verb that makes no release, `jk format`. A lock
current but for its form line ships as it is; the first job off the release moves it.

`jk release` relocks after it moved the version, and that relock may move the form: the version
commit holds what it changed of the lock and the wiring. Where the version move, the relock or the
commit fails, or an interrupt comes before the commit, the tag and those changes are taken back
(`cmd/jk/releasecut.go`). The relock's outcome names each file jkd wrote with the digests of its
bytes before and after (`JobOutcome.wrote`), so `jk release` commits and puts back what jkd wrote
and leaves what a person did. A record in the git directory (`jk-releases/`), there before the tag
is, holds the same for `jk release --undo` after a kill or a power loss, and says when an upload
began. A lock file beside it is held for the release's life.

An upload that is no such release (`jk image` pushing a snapshot, `jk publish` outside git:
`shipping`) writes the lock off a CI as any job does, a first one with its form line (unless the
wiring beside it is of an older form, whose move is the next job's). On a CI it is refused in words of its own, `jk
writes no lock by itself on a CI (CI is set) nor uploads what it made from another`, unless the lock
was asked for: after `jk lock`, or with `--update-lock`, it goes.

A release from a git checkout asks one thing more (`lockState.fault`, `releasetree.Committed`): that
HEAD holds the lock as it is on disk, read from the commit and not from `git status`, which says
nothing of an ignored file. A current lock git ignores is refused as `is not committed`. HEAD's copy
is read through the filters git checks it out with (git-lfs, git-crypt); one that is missing here or
fails is a refusal with git's own reason, never a pass. A linked lock is held where the commit holds
the link and the file it leads to, by a relative path inside the checkout; one that leads out of it
is not. Git is asked once a job, and only at a release's checkout. A plan that locks nothing asks
nothing of the file.

**A lock that does not parse** (an unresolved merge's conflict markers, any TOML error, a key this
jk does not know at a form it reads) names no form, whatever its text says: a form is trusted only
from a lock that parses (`ParseLock`, or for a newer or older layout the TOML document's `form`
key). No job writes it, frozen or not, at any form; each job warns, naming its first bad line:
`jk-lock.toml does not parse at line 2 (<<<<<<< HEAD), so jk resolved without it and wrote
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
file appears.

**The marker is written last.** The begin marker's form claims every file beside it, so it is
written only after every other file of the wiring was written: every file is read, parsed and
edited in memory first (a plan that writes nothing), then written in the plan's order with
`AGENTS.md` last (`agents.plan.commit`), and the lock's form line after the wiring (`settleLock`).
The one rule for that line: it is written only when, after the regeneration, the marker is at this
form. A regeneration that left it older, for whatever reason (an error, another jk holding the
root past the wait, a wiring it left with a fact), moved nothing: no form line, no notice, and the
next job tries again. Before anything is written, the plan is checked: a file of the wiring of an
agent the project is wired for that is there but does not read may hold jk's entry and is never
taken for one without it (a path of an agent it is not wired for is nothing to it, whatever is
there: a file named `.kiro`, a directory at `.codex/hooks.json`); a file jk cannot read or
edit as it expects (JSON with `//` comments, a trailing comma, a key twice, an array or `null`
where an object belongs, an edit that does not read back, below); a file that does not open for
writing; and a directory that takes no new file (each write stages its bytes beside the file and
renames them over it, so a staging file is created there and removed). Any of these leaves every
file as it is, the form with them, and the job warns once, naming the file and why:
`.mcp.json: not strict JSON (…): fix it, then build`, `.claude/settings.json cannot be written
(its directory: permission denied): fix it, then build`, `.claude/settings.json cannot be read
(permission denied): fix it, then build`, never naming a staging file. A person hears it once per
daemon and root, as a warning; later jobs say it at info level, so the agents' channels carry it
every time, and a stop on another file or for another cause is a warning again. A
write that fails anyway (a disk filling, a file held open on Windows) stops there: nothing after it
is written, the marker and the lock keep their older form, the warning names the file, and no
notice names files for a form that was not reached. The files written before it stay written:
they are valid content of the newer form, an info fact names them for agents (`jk changed .mcp.json
(wrote or removed) before the write that failed; …`), and the next job does the rest. `jk agents`, asked, writes in
the same order: a write that fails stops it with an error naming the file, and the marker is not
written; a file it cannot read or edit is left with a note (`Left .mcp.json alone: …`) and the
others are written, as asked, but the section's begin marker is then written with the bytes it had
(a bare `<!-- BEGIN:jumpkick -->` stays bare; a new section's is `form=0`), never this jk's: no
form is stamped that the files do not all carry, and the next job says what stops it. A hand edit
inside jk's markers is replaced with the section, as the section's own text says it will be;
nothing says so (see "Open").

**The list.** A regeneration rewrites only what this form writes, so a file an earlier form wrote
and this one does not would stay in the project, committed, going stale. So the begin marker names
the project files the wiring holds, committed with the project (`internal/agents/files.go`):

    <!-- BEGIN:jumpkick form=1 files=.claude/settings.json,.cursor/rules/jk.mdc#aefea5589b1c,.mcp.json,CLAUDE.md -->

Each entry is a path relative to the root, slash-separated, sorted; a file named for jk (a rule
file, `.continue/mcpServers/jk.json`, `.github/hooks/jk.json`) is wholly jk's and carries `#` and the
first 12 hex digits of the SHA-256 of the bytes jk wrote; any other is shared (jk's entry or line
beside the project's own). The list is every file of this form's wiring that holds jk's entry once
the run is written, whichever agents that run wired; `AGENTS.md` itself is not in it. A list of
more than 64 entries (every agent's wiring holds 21) is a malformed marker, as a form that is not a
number: a job leaves the wiring with an info fact (`AGENTS.md's begin marker lists 65 files, more
than the 64 a marker may name: delete the files= attribute from AGENTS.md's begin marker (jk agents writes it
again), and jk leaves the wiring as it is`), and `jk agents` refuses it. One place for
both kinds of project: the marker is in every wired root, a lock only in some, and the marker is
already the wiring's record and written last.

The digest answers "are these still the bytes jk wrote" against an accident (a hand edit matching
by chance: once in 2^48). It is no defence against a forged list and need not be: whoever can
commit an entry can as well commit the deletion, and a digest names only bytes its writer already
knew, so a file it matches loses nothing unknown. What bounds a forged list is what jk will take
out at all. A list deletes a whole file only when it is jk-named, `jk.<ext>` with an extension,
under a directory whose first segment begins with a dot (an agent's directory: every rule file and
hook file jk writes is one), and byte-identical to the digest the list gives it; it edits a shared
file only to take out an entry in the very shape jk's writers give it (below). Nothing else is
reached: `jk.toml`, `jk-lock.toml`, `jk-guards.toml`, a binary `bin/jk` and any file at the project's
root are never deleted. An entry is a path relative and clean, never `..`, never under `.git`, never
`AGENTS.md`, never a spelling a file system reads as another path (a segment ending in a dot or a
space, which Windows drops; a colon, a Windows stream; a tilde, an 8.3 short name), on every system
alike; a digest exactly on a jk-named file, never on another (so `build/cache/.lock#e3b0c44298fc`, an
empty file's digest, and `jk.toml#…` are no entries), and no jk-named file without one; never a path
whose resolved location leaves the project through a symlink (the regeneration's own rule). An entry
that is not such a path is no entry.

**What the list takes out.** A path the list names that no agent's wiring of this form writes (the
form's whole file set, not the agents this run wires) is taken out, by kind. A path that is, on this
file system, the same file as one this form writes (`.MCP.json` on a case-insensitive system, a
short name, a link to it) is this form's file, and is not:

- a file wholly jk's goes if and only if its bytes still match the digest, and then each directory
  on its path left empty, deepest first, stopping at the first that is not (never the root or
  above, never through a link). One edited since stays, and is named (`left .cursor/rules/old.mdc
  (edited by hand)`); a symlink there stays too, as `jk agents` never writes a file of jk's own
  through a link. Either is the project's now, and the new list does not name it;
- a shared file is touched only while it holds jk's own entry in the shape jk's writers give it:
  its server named `jk` under a table an agent keeps servers in, with no key but the ones jk writes
  (`type`, `command`, `args`, `trust`, `enabled`, `source`, `disabled`) and its arguments, the first
  `mcp` (the command may be the person's, as the regeneration keeps it); its hook, `jk agent-hook`
  with only jk's flags, in the entry jk writes; in TOML its `[mcp_servers.jk]` table with `command`
  and `args` alone. Something named `jk` in any other shape (a server with a `url` and headers, an
  `env`, other arguments; a hook command with more in it) is the person's: the file is left as it
  is, named as edited by hand, and the new list does not name it. A context's file names holding `AGENTS.md`, `jk` in `enabledMcpjsonServers`, a permission
  rule such as `mcp__jk`, or an `@AGENTS.md` import are no proof the file is jk's, and a file of
  any kind but JSON and TOML holds no entry of jk's: such a file is left as it is, and the new list
  does not name it. One that holds jk's entry loses jk's entries by the edits that take them out,
  read back like every edit of a shared file: in JSON jk's server under any such table, its
  permission rules, its hooks, `AGENTS.md` in a context's file names; in TOML its table. The file
  stays, unless it is left with nothing, the rule every removal of jk's entry follows (as `jk
  agents -R`), which so only ever follows taking out an entry that was jk's. A shared file that is a symlink to a file inside the project is edited through the
  link, as the regeneration edits every shared file. One whose text spells jk's server or hook but
  does not parse (JSON with comments) is never edited; it stops the job: `conf/x.jsonc: it may hold
  jk's entry, which jk cannot take out (not strict JSON (…)); take jk's entry out by hand, or take
  the file out of the files= list in AGENTS.md's begin marker, then build`;
- a path already gone is nothing to do. A marker with no list names nothing, and nothing is taken
  out; the next regeneration or `jk agents` writes one.

A job does it in the regeneration, under the same lock and guards (each removal reads the marker
again first, and a wholly-jk file is checked again right before it goes: still a file of its own in
the project, with the digest's bytes, else the job stops there as at a failed write). A file it
cannot read or edit, or whose directory takes no change (`.old/jk.md cannot be removed (its
directory: permission denied)`), stops the regeneration before anything is written, as any file of
the wiring does: one warning, the form not stamped, and the next job finishes. The notice names what
went: `rewrote AGENTS.md for form 2 (jk 0.75.0), removed .old/rules/jk.md, jk's entry in
.old/mcp.json, left .older/jk.md (edited by hand): commit them` (each list cut at four), and an info
fact names every one for agents (`AGENTS.md's marker named files this jk's wiring no longer writes:
removed …; left …, no longer jk's`). `jk agents` does the same (each in its changes, `deleted` or
`removed`; a file left, a note), and `jk agents -R` takes the listed files out first, before the
rest: one it cannot take out keeps the section and its list, so the next `-R` still finds it named.

**The list is written last, with the form**: it is in the begin marker, in `AGENTS.md`, which the
commit writes after every other write and every removal, in one rename. A job that stops before it
(a crash, a failed write or removal) leaves the old marker, so the old form and the old list: the
next job regenerates again and computes the same removals from the same list, and a path already
removed is nothing to do, a shared file whose entry went already is unchanged. A job that reaches it
has done every removal. So no removal is forgotten, and none is done twice
(`TestTheListIsWrittenLastWithTheForm`, e2e `TestFormMoveTakesOutWhatTheFormNoLongerWrites`). The
refresh after a build rewrites the section and keeps the marker as it is, its list with it.

**No selection un-wires an agent.** `jk agents` wires the agents detected (on the machine, or whose
files the project holds), all, or none; none of these says "stop wiring this one" (a detect run
after `-A` would otherwise take out Copilot's hook wherever its CLI is not installed). So only what
this form no longer writes for any agent is taken out; to un-wire an agent, delete its files, or run
`jk agents -R` and wire again.

**Cost.** The list is an HTML comment on the marker's own line, the construct Claude Code leaves
out of an agent's context (as the section's rewrite comment, measured on the agent bench): nothing
there. An agent that reads `AGENTS.md` as it is (Codex, Cursor, the others) reads it: 48 bytes for
Claude Code alone (three files), 531 for every agent (21 files, nine with a digest).

Regeneration keeps each file's own layout: a JSON file keeps its indentation unit (the first
indented line's: tabs, two or four spaces), its line endings (CRLF stays CRLF), its final
newline (or its absence) and a UTF-8 byte-order mark at its start (read as no part of the JSON,
written back), and a rule jk adds back goes after the rule before it in jk's order, so a
person's removed rule comes back as a one-line diff. Every token jk does not change is written as
the bytes it was read from, by its own place in the file: escapes included (`\u003c`, a lone
surrogate's `\ud83d`, which a decoder turns into U+FFFD, beside a `\ufffd` and a raw U+FFFD
elsewhere, each kept as it was; `"\u0041"` and `"A"` side by side), and numbers as written; an
array's elements keep theirs beside the ones jk adds. What it cannot keep: the white space inside a
line (`"a" : 1` comes back `"a": 1`), and an object or array written on one line is written out one
entry per line once jk changes the file (key order is kept).

**The net under the writers.** Every edit of a shared file is read back before anything is
written: the text jk would write is parsed with the same parser as the file (strict JSON;
go-toml), and with jk's own entries and rules taken out of both (its server entry, its hook, its
permission rules, `AGENTS.md` in Gemini's `context.fileName`, the `version` and `$schema` jk adds
to an empty file) the document must equal the file as read. One whose edit does not parse, or
changes anything else, is a file jk cannot edit: the regeneration stops on it, as above, and `jk
agents` leaves it with a note. The layout-keeping writers are the means; this comparison is what
the wiring relies on.

**jk's server entry.** Of the entry named `jk` only its arguments are jk's: regeneration and `jk
agents` bring stale arguments to this jk's (and set a command only where the entry names none).
The rest of the entry is the person's and stays as written: a command naming a jk of their own
(`/opt/jk`), `env`, opencode's `environment`, any key jk does not set. A command written as an
array (opencode: the program, then its arguments) keeps its program and takes this jk's arguments.
An entry whose command and arguments are this jk's already is not touched at all, even where jk
would write more keys into a new one. A TOML file (`.codex/config.toml`) gets the smallest edit of
its lines: the `args` line of `[mcp_servers.jk]` is replaced in place (or added after the command
line), the table stays where it is, its comments, sub-tables (`[mcp_servers.jk.env]`) and the
quoting of every other value with it. The `args` key is found however it is written (`args`,
`"args"`, `'args'`; its spelling stays), and only its value is replaced: a comment ending the
line stays. Where even that is not possible the file is one jk cannot edit (the regeneration stops
on it; `jk agents` leaves it with a note): a jk server defined inline (`mcp_servers = { jk = … }`)
or by dotted keys, or `args` written over several lines. Whether the file holds jk's table is the
TOML parser's answer, not its text's: `[mcp_servers."jk"]` and `[ mcp_servers.jk ]` are jk's table,
a header commented out or inside a multi-line string is not, and no line inside such a string is
taken for a key. The edit of jk's table reads back with every key of it but `args` and `command`
as it was.

What a job leaves, each with an info fact (`-v`, `-O jsonl`, the details: never a person's screen,
and said once, naming the file once) and nothing written, where `jk agents` asked reports the same
as an error:

- markers that are not one pair: two begin markers, a begin without its end, the end before the
  begin (`AGENTS.md holds 2 <!-- BEGIN:jumpkick --> and 1 <!-- END:jumpkick --> markers: fix them by
  hand, and jk leaves the wiring as it is`), and a marker quoted in a fenced code block or inside a line
  (`AGENTS.md quotes jk's marker at line 12, in a code block or inside a line: fix it by hand`);
- a form attribute that is not a non-negative integer as jk writes it (`form=abc`, `form=`,
  `form=-3`, `form=2.1`, `form=01`): `AGENTS.md's begin marker names form "abc", which no jk
  writes`. It is left as a newer form is: no jk wrote it, so none may assume it is older;
- a newer form (`AGENTS.md is at form 3, newer than this jk's (2), and jk leaves the wiring as it
  is`);
- a file whose path leads outside the project through a symlink, on the file or on any directory
  above it (`.claude -> /elsewhere`): the whole path is resolved and compared with the resolved
  root (`.claude/settings.json leads outside the project through a symlink, and jk leaves it as it
  is (jk agents writes through it)`). `AGENTS.md` leaves the whole wiring; another agent's file is
  skipped and the rest regenerated. `jk agents` writes through such a link, as asked. A link put
  at a file, or at a directory above it, after the regeneration found it inside the project is
  not written through either: right before each rename the path is resolved again (a symlink put
  at the file or changed since the write resolved it stops that write in every writer:
  `.mcp.json cannot be written (a symlink was put at it or changed meanwhile)`), and the
  regeneration's guard compares the whole resolved path with the root again (`.claude/settings.json
  cannot be written (it leads outside the project through a symlink now)`); the regeneration stops
  there as at any failed write. What remains is the microseconds between that check and the
  rename. This is the one
exception to all or nothing: the file is out of the project by the person's own choice, and no
commit of the project would carry it.

A marker is quoted, for a job, when it is not at its line's start (indentation does not count) or
when it sits inside a code block: a fence of ``` or `~~~` and the next fence of the same kind. A
fence never closed opens no block (Markdown would render the rest as code, but a stray fence above
jk's section is likelier a typo than a quote of it). **`jk agents`, asked, reads the markers as it
always did**: one begin and one end, in that order, wherever they are; an indented marker or an
unbalanced fence above the section is no fault. The end before the begin names what the file
says (`AGENTS.md has <!-- END:jumpkick --> before <!-- BEGIN:jumpkick form=0 -->: fix it by hand`).
A form that is not a non-negative integer is refused with the line it is on (`AGENTS.md's begin
marker at line 3 names form "abc", which no jk writes: fix it by hand`), and so is a newer form.
Both refusals are form errors: an error diagnostic coded `core:form` and exit 2, as the check's and
a job's (the daemon's refusal carries the code in its error's data; the client's call path renders
any such refusal the same way).

**Two jks at once.** A job decides from the marker it read when the job began, and another jk (a
newer one in another shell, another job of this one) may write the wiring meanwhile. So every
write of a regeneration reads the marker again immediately before its atomic rename, in the one
function every agent file is written through (`agents.writer`, `cas.WriteFileAtomicIf`), and lands
only while the marker is the one the regeneration began from: a marker at this jk's form means
another job did it (nothing to do, nothing said); a newer or unparseable one, markers taken out, or
any other change leave the file and every later one with the usual fact (`AGENTS.md`, last, among
them). `jk agents` and the post-build refresh do the same against their own rule (never over a
newer form; only over a section of this form).

The re-read narrows the race to the time between that read and the rename; under load that window
is real (a second review saw the older form win 1 of 200 jobs started 0-250 ms apart). So the
regeneration of one root is also serialised across processes and homes: an advisory lock on a file
in the machine's temporary directory named by a digest of the root's real path
(`jk-wiring-<digest>.lock`; never a file in the project, never under a jk home, since two jks of
two forms have two homes), taken through `cas.TryLockFile` (flock; LockFileEx on Windows) and held
from the first read of the files to the last rename. A holder is waited for, up to two seconds
(tried every 10 ms), and then the marker is read again under the lock, so what it wrote decides (the form the regeneration starts from, which every write re-checks, is the one read under the lock); one kept past that leaves this job's
regeneration to it, with an info fact (`another jk is rewriting the agent wiring here; the next job
finds the form it wrote`), and the lock keeps its form with the marker. The regeneration runs inside the job, before the build (`settleLock`),
not after its answer: the wait is the job's, and it is only ever paid where two jks regenerate one
root at once (a holder keeps the lock for the milliseconds a regeneration takes); every other job
takes a free lock at once. jkd does not hold its record's lock across the wait, so a root whose
regeneration waits stalls no other root's and no `jk agents`. A lock that cannot be taken for
another reason (a temporary directory jk cannot write, or none) is no lock: the regeneration runs,
and the re-reads still hold. A lock file stays after its unlock (removing it then would race a
process that opened it meanwhile), so taking one sweeps the others: a `jk-wiring-*.lock` older than
a day that no process holds is removed (`cas.RemoveLockFile`), at most 64 a sweep and one sweep an
hour a process. It never lets two processes hold one root's lock: on Unix the sweep unlinks a file
only while it holds its lock and the path still names it, and every locker, once it has a lock,
checks that the path still names the file it locked, and opens the path again if not (a file
opened before an unlink and locked after it is no lock); on Windows every locker keeps the file
open, without delete sharing, from before its lock to its unlock, so the removal succeeds only
while no process has the file open. What remains: two
processes whose temporary directories differ (`TMPDIR` set differently for each) do not see each
other's lock, and fall back to the re-reads' window; and `jk agents`, asked, takes no lock (a
person runs it, and its guard still refuses a newer section). With the lock, the reviewer's `race.sh` (200 trials, a form-1 and a form-2 jk, 0-250 ms apart) ended at form 2 in 200 of 200, one section each (without the bounded wait, skipping at once when busy, it was 198: the newer jk skipped while the older held the lock; with the marker read before the lock instead of under it, 199: the newer jk, having waited, took the older's fresh stamp for a change by another jk and left it).

**Which workspaces hold a lock.** Every root with a `jk.toml` (a Go-only or node workspace
included: its first job writes a lock of the header and the form line alone), and every root
where a pack locked something. The predicate is exact (`lockState.wiringAlone`): a root with no
`jk-lock.toml` and no `jk.toml` has only its wiring as a record, whatever its native files (a
go.mod, a package.json, a `pom.xml` the Maven pack builds: none of their packs lock anything
today). jk writes nothing into such a repository (`workspace.OutputDir`) unless someone ran `jk
agents` there, so the only thing of jk's in it a form can describe is the wiring. If it is wired
for agents, the marker is its record: the next job that may write (not frozen) regenerates an
older wiring alone, through the same `settleLock` and `agents.Regenerate`, on the same notice line
(`rewrote AGENTS.md, .claude/settings.json for form 2 (jk 0.75.0): commit them`). Should a pack
lock something in such a root, that first lock is written at this form in the same job, beside the
regenerated wiring, on that one notice line, so no second job moves it again; a lock is never made
from nothing there. Where jk may not write, a CI runs from it as it is with an info fact
(`AGENTS.md is at form 1; jk reads it as it is and writes nothing by itself here: CI=true`); with
the off switch the job ends with one notice instead, since the person set it on their own machine
and nothing else will ever bring the wiring forward: `AGENTS.md is at form 1 and auto-update is off
(JK_AUTO_UPDATE): jk agents brings the wiring to form 2`. That is the one case `jk agents` is run by
hand to move a form. A person hears it once per daemon and root; later jobs say it at info level
(`-v`), and the agents' channels (`-O jsonl`, the details) carry it on every job: the severity
decides (`Pipeline.offNotice`), never the renderer's mode. With CI set as well, CI wins: nothing
reads the wiring there, and the job says the CI's info fact, naming the switch as the cause. The same notice ends a job in a `jk.toml` workspace with updates off whose lock
is not at this form and whose wiring is older. The cost is one read of `AGENTS.md` per job in such a root
(`BenchmarkReadGuideForm`: 1.2 µs when there is none, 6.3 µs for a wired one), none where a lock
of this form vouches. Writing a lock there instead would break the promise that zero-configuration
Go and node repositories stay untouched, for no reader. That an implicit edit of a tracked file
happens with no lock written beside it is the same consent as in a `jk.toml` workspace: the person
ran `jk agents` there, the edit touches only what holds jk's entry, and the notice says to commit
it.

**`jk-lock.toml` is watched** (`jk watch`, `jk dev`): a person's edit of it starts a build, as an
edit of any input does; jk's own writes of it and of the wiring do not. Each such write is noted
under the jk home right before it lands (`internal/ownwrite`: the file's digest): after every check
that may still stop it (for the wiring, the marker read again before the rename), and the note is
taken back when the write fails after all, so a write that did not happen leaves no record to
excuse a person's later edit with. The poller drops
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
| A form newer than this jk's | **older jk**: update and re-run (below) | the release that reads it runs ("In CI the project chooses the jk") |
| A lock of an older form from `ReadsSince` on, or of none | the next job writes it back at this form with the wiring beside it, one notice line | the job runs from it as it is, writes nothing, an info fact; `jk lock` writes |
| A lock older than `ReadsSince` | the next job resolves it anew and writes it at this form, with the wiring | the release that reads it runs, as above; a jk that cannot choose one (not installed in its home) leaves it to the job, which fails naming `jk lock` (error 3) |
| No lock in a `jk.toml` workspace | the next job writes one (the form alone) and regenerates an older wiring beside it | nothing written; an info fact |
| No lock, no `jk.toml`, a marker of an older form | the next job regenerates the wiring alone (no lock appears), one notice line | the job runs from it as it is, writes nothing; on CI an info fact, with the off switch one notice naming `jk agents` |
| No lock, no `jk.toml`, a marker taken out by hand | nothing: no wiring | nothing |
| Markers that are not one pair, quoted in a code block, or of a form that is not a number | nothing written, an info fact | the same |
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
waits for it) and names both; in a root with no lock it names the wiring alone. The client never
writes the wiring; a job does, whatever started it: a build over MCP regenerates it as one from
the shell does, and the answer of whichever tool ran the job carries the notice (the agent is who
commits the files): `build`'s verdict says it, and for any other tool (`rename` with its check, a
graph answer that compiled first) the MCP server ends the answer with the same `notice: …` line
(`mcp.Options.Postscript`, appended after the answer is cut to its byte limit, so a notice marked
told is always in it, an error's answer too; fed by the front from the form notices of jobs MCP
calls started, keyed by directory, each told once; one no answer carried goes when the job's
record would, ten minutes after it was heard). An MCP session that never runs a job regenerates nothing: its
wiring moves at the next job, from the shell or a tool.
That is not the update `jk mcp` never makes mid-session: the binary stays; the session's MCP
registration is the same `jk mcp`, and the rewritten section is read by the agent's next session.
In agent mode (`-a`) the verdict
carries the line (`notice: …`), since the agent is who commits the files; `-O jsonl`, the details
and `jk-results.md` keep it as a diagnostic.

**Caches** need nothing: every cache jk keeps lives in the home and is keyed by the inputs that
made it, a format it does not read is ignored and rebuilt ("Two versions on one home" below), and
`target/` holds build outputs that actions rebuild.

**What a person wrote** (a `jk.toml` key renamed in a release) is never rewritten: it stays the
plain error naming the fix (`docs/manifest.md`).

## On CI and with updates off

Frozen (above): a pipeline never breaks merely because a release appeared, and jk writes no
project file by itself. A record this jk reads as it is (none, or a form from `ReadsSince` on)
runs unchanged with an info fact (`-v`, `-O jsonl`, the details) naming the cause. A record it
does not read as it is (a newer form, or a lock older than `ReadsSince`) runs the release that
reads it, next section. `jk lock`, `jk update` and `jk agents` write all the same: that is what
they are for. With updates off this jk runs them itself over a record older than it reads
(`formWriters`, `cmd/jk/form.go`) and writes at its own form, whichever releases are installed; in
CI, the off switch set too or not, the release the project's form chose runs them. `jk update` asks
`deps/outdated` and `deps/edit` first, which an older form refuses to anyone else (`update` in their
params). `jk add` and `jk remove` are not of these: they refuse before `jk.toml` is written.

## In CI the project chooses the jk

JK-92YQ9. The owner's rule: on a developer's machine jk is always the latest release and brings a
project forward to its form; in CI, and with the off switch, jk never writes a tracked file and
never breaks merely because a release appeared. So in CI the project chooses the jk, not the
machine: a CI runs the newest release that reads the project's form as it is. Floating is CI's
alone; a developer's machine never runs anything but its current version.

### What runs where, by cell

The installed jk writes form `F` and reads from `R` (`ReadsSince`); the lock is at form `L`
(none, or no form line: read by every jk). "Frozen" is `CI` set or the off switch
(`release.UpdatesOff`). Before this slice (main at 1ce45759), established by reading
`cmd/jk/form.go`, `internal/pipeline/lock.go` and running the e2e cases:

| Lock | Not frozen (unchanged) | CI, before | Off switch, before |
|---|---|---|---|
| `R ≤ L ≤ F`, or none | runs; a job writes `L < F` back at `F` (notice) | runs, writes nothing (info) | the same |
| `L > F` (an older jk) | its daemon stages and swaps a release reaching `L`, the command runs again | the client's check: error 4 (`CI=true. Pin a jk …`), exit 2, nothing fetched | error 4, nothing fetched |
| `L < R` (a newer jk) | the job resolves anew and writes at `F` (notice) | the check passes; every job fails with error 3 (`Run jk lock … on a developer's machine`), exit 2; a verb that runs no job (`jk code …`) runs | the job's error 3 |
| an `AGENTS.md` marker `> F` with no lock of `F` | as `L > F` | as `L > F` | as `L > F` |

With this slice the not-frozen column and the first row are unchanged; every frozen cell that
failed runs the release that reads `L` instead:

| Lock | CI | Off switch (with `CI` or not) |
|---|---|---|
| `L > F` or `L < R` | the newest release whose range holds `L` runs, fetched beside the current one if absent | an installed version that reads `L` runs; none: error 4 / error 3, naming the release that would |
| `L` defunct in the index | `jk-lock.toml: form L is retired since DATE: run jk locally and commit the regenerated files`, exit 2 | the same, when the home's kept index says so |
| no release reads `L` | error 2a (newer) or `… no release reads it (last checked …): run jk locally and commit the regenerated files` (older) | the same by the kept index |
| offline (`JK_OFFLINE`) | as the off switch | — |

### The choice (`release.SelectForForm`)

1. **Who.** The client's check (`cmd/jk/form.go`, `formSelect`), before every command it checks,
   when the record is one this jk does not read as it is and jk is frozen. A jk not installed in
   its home (`release.Own`: a checkout's, `JK_HOME` naming another) cannot
   choose: a newer form is error 4 as before, an older lock the job's error 3. With the off switch and no CI, `jk lock`, `jk update` and `jk agents` over a
   lock older than this jk reads choose nothing: this jk runs them.
2. **The index.** The home's kept copy (`<home>/versions/INDEX`, one file holding the index and the
   signature it was served with, written whole, verified against the home's keys at every read:
   an unverifiable copy is ignored and fetched again) while the home's last check is under `release.FormCheckEvery` (10 min) old;
   otherwise one fetch of `latest/INDEX` and its signature, recorded as the home's check (the rate
   limit the older jk's update and the background update share). A served index is refused, and
   the kept copy stays in force, when it does not verify, was issued before the kept copy, or names
   no `release` line for the running jk's own version: an index older than this release cannot
   list it, so a fresh home's floor is the release its installer put there (`servedIndex`, which
   the background update's check goes through too). A development build (`…-dev`) has no such
   floor. Only in CI and online: the off switch and offline never ask the site (a repository can
   force this path by its own offline setting; it then runs only what is installed). Site and keys
   are the binary's and the home's `config.toml`'s (`release.HomeRelease`), never
   `JK_RELEASES_URL` or `JK_RELEASE_KEYS`.
3. **The pick** (`Index.Pick`). A form the index names defunct is the retired error, whatever is
   installed. Otherwise the newest release whose `release` line's range (`reads-since` to `form`)
   holds `L`; one the index withdraws is replaced by its successor when that is a release the
   index names whose range holds `L`, and is skipped otherwise. Only `release` lines count: a
   release published without the updater is never chosen, nor is an installed version a present
   index has no `release` line for.
4. **The install.** A pick installed already runs when it verifies and its recorded form is the
   index's (`release.VerifiedForm`: its signed `SHA256SUMS`, the archive digest, every file of
   `bin` and `packs`, and `FORM`, which `INSTALLED` now records as it records the binary, by jk
   and both installers); that read is the whole cost of a later run (hashing the 83 MB binary took
   55 ms here; the packs' stubs add little, their payloads are not under `packs`). Otherwise, in CI
   and online, it is fetched as the background update fetches (`fetch`: signed `SHA256SUMS`,
   archive digest, unpacked through the home's `os.Root` beside its place and renamed in,
   `INSTALLED`), with no lock held: two pipelines on one home choosing it at once both get it (one
   that finds it placed meanwhile, intact, keeps it), and an ordinary invocation never waits for
   the activation lock beyond main's rule. Then it is checked as above. `current`, `previous` and
   `staged` never change: CI caches are shared between projects of different forms, so the choice
   is per invocation, never a swap. No form is read from a file the record does not hold.
5. **The fallback.** When the pick cannot be had (no fetch allowed, its fetch failed): with a
   verified index, the newest installed version it names by a `release` line whose range holds
   `L`, not withdrawn, that verifies with its recorded form the index's. With no verified index at
   all nothing can be known withdrawn or even released, so only an installed version that verifies
   (it was put there by the installer or a choice, with its signed `SHA256SUMS`) and whose recorded
   form is `L` runs. Whenever a choice ran without verifying the index itself in this invocation
   (within the rate limit, offline, the off switch, the site unreachable), the notice says when the
   home last did: `; withdrawals last checked 2026-12-18 14:02` (local time, the kept copy's write,
   renewed at every verified fetch), or `never` when no verified index is kept. None: the frozen refusal (errors 3 and 4), naming the pick when the index has one
   (`(jk 0.75.2 reads form 1)`), or a failed fetch said as such.
6. **The run.** `<home>/versions/<v>/bin/jk` with the same arguments (`jkx …` as `jk tool run
   …`, since a version's `bin` holds `jk` alone), through the older jk's run again (`c.rerun`:
   exec on Unix, so the exit code and Ctrl-C are the chosen jk's; on Windows a child the parent
   waits for, an interrupt meanwhile the child's alone), with `JK_FORM_RERUN=<L>`. A jk started
   with that variable set at all (chosen, or updated to by an older jk) never chooses or updates
   again: when the project still holds a record it does not read (the lock's form and an
   `AGENTS.md` marker of another), it ends with one error naming each record and its form, so a
   run is at most two processes deep on every platform. A chosen version is never the running one.

**What a person sees.** One notice line on stderr, before the chosen jk starts, coded `core:form`
(so `-q` keeps it): `jk 0.75.2 runs this project (form 1); installed 0.76.0`. It says "runs", not
"ran": on Unix the chosen jk replaces the process, so the line can only come before. A download
says once on stderr `jk-lock.toml is at form 1: fetching the jk that reads it` (a hint). Under `-O
jsonl` stderr stays empty and stdout holds the notice as a `diagnostic` record and a
`form-release` record: `file`, `form`, `version`, `installed`, `fetched` (downloaded for this run),
`withdrawalsCheckedNow` (this run verified the index) and `withdrawalsLastChecked` (RFC 3339, when it
did not; empty: never). The older jk's update says the same to agents in a `form-update` record
(`file`, `form`, `from`, `to`) before its run again, whose `self-updated` record follows.

**The daemon.** The chosen jk is a client like any: it dials the home's daemon with its own
version. Main's election, read in `internal/transport/dial.go`: one daemon per home; a connect
whose version differs from the running daemon's (either way: there is no "newer wins") gets
`version-skew`, asks that daemon to drain and spawns its own. A drain cancels nothing: the running
jobs finish on their connections (`TestCISelectionLeavesARunningBuild`). That rule is kept: the
chosen version starts its own daemon from its own `bin`, with its own packs (`versions/<v>/packs`
first, `daemoncmd.withReleasePacks`). No per-version daemons, no second socket. The cost: a
pipeline that alternates projects of two forms on one home starts a cold daemon at each switch
(its caches in memory are lost; those on disk are shared), and while a build runs on the old one
two daemons overlap, the draining one until its last job ends. The chosen version's daemon is
never `Eligible` (not the current version), so it never updates or cleans the home; `MarkInUse`
keeps its version from the cleanup while it runs. A chosen release of a newer form re-applies the
home's user-level agent wiring once (as any daemon of a newer form does): a write to the home, not
to a tracked file.

**Two versions on one home.** What each store does when a jk meets what a newer or older jk wrote
there (read at `ae5716d7`). Refuse and rebuild: action records (`internal/action/record.go`
`Format`; the key now names the record format, so versions of different formats never meet each
other's keys, and versions of one format share hits by the pack's own key version, not jk's);
graph fragments and snapshots (magic and layout checked, keys carry the extractor version,
anything that fails to decode is extracted again); the daemon (version skew drains it, above).
Ignore and rebuild: the plan cache and digest memo (header names the build and version; the file
name now does too, `pack.keepName`, so two versions keep one each instead of overwriting each
other at every switch); the catalog cache; a toolchain install whose marker it does not read (now
taken out of the way and installed again, `toolchain.store.place`; before, the rename onto it
failed the install). Ignore: the CAS (content-addressed, read by digest); `config.toml` (an unknown
key is reported and skipped; no jk writes it); own-writes and `children/` (unknown lines skipped).
Additive by rule, read leniently: the journal (`journal/model.go`); a run whose record this jk does
not decode (a field whose type changed) is another version's, not corruption: every listing
leaves it out and counts it (`unread` on `history/list` and `history/last`), `jk history`,
`jk results` and `jk details` say so in one info line (`core:journal-unread`: `-v`, `-O jsonl`)
and exit 0, `jk history show` of it says whose it is, and retention takes it by its directory's
age (JK-0CM4Y). Kept as written: `memory.json` (each sample is stored as written; this jk recalls
the ones it decodes and writes every other back untouched, unknown fields included, so neither
version's leases lose the other's samples; one file rather than one per version, because a file
per version would start every release with no samples). The rule for the CAS and the action
cache, probed by `e2e/twoversions_test.go` (JK-VBE95): a missing blob is a miss that rebuilds,
never an error, and the prune keeps what another version's records name. A record of another
format (its `FORMAT` line names another) is neither read nor taken for junk, as it was until
JK-VBE95 (the other version's whole cache went an hour after each prune): it goes by age alone,
once unused for the longest window by its mtime, which its own version's hits refresh, and until
then every 64-hex word it spells roots its blob or read set, found without reading its format
(over-rooting is the safe error), outside the action budget. That is the simpler of the two sound
designs: a shared root list every version writes would be a format all of them must read
forever. A root a newer jk adds outside action records (a live set: the gocacheprog index, laid
down packages, the graph's marks) an older prune does not know, so its blobs go after the grace:
a miss for the action cache and the gocacheprog index (the test builds again with every blob
gone), and a fragment extracted again for the graph. Neither version ever misreads the other's data into a
wrong answer.

**Retention.** Each choice writes `<home>/versions/<v>/selected` (its time). The cleanup keeps a
version selected within 14 days (`selected <date>` in `jk self status`, `selected` in its `-O
jsonl` rows) ahead of the superseded and unused rules, since a newer release of its form may read
a different range; a withdrawn or defunct one goes at once. A selection counts as a run for the
superseded rule. The daemon's cleanup does not run under `CI=true`, so after a choice that fetched,
the choosing jk runs the cleanup for selected versions alone (`RetainOptions.SelectedOnly`: never
current, previous, staged, one on trial, one in use or one selected within 14 days; only tried:
skipped, silently, while another holds the lock). A home on a persistent runner thus holds at most
the versions selected in the last 14 days besides what the cleanup keeps. `jk cache clean` runs
the whole cleanup on demand.

**A pin.** No key is needed: the off switch is the pin. `JK_VERSION=<v>` for the installer plus
`JK_AUTO_UPDATE=0` in the pipeline runs that version and fetches nothing; a project of a form it
does not read runs another installed version that does, else fails naming the release that would.
An exact pin for a CI whose cache holds several versions would need a key; nothing asks for it yet.

**Security.** What is unchanged from the update path: only the jk's own home (`release.Own`); site
and keys only from the binary and that home's `config.toml`; a repository chooses a **form**,
never a version, site or key. What a repository can do with that, stated plainly:

- It can make a CI run the newest release of **any** form the index names and has not marked
  defunct, by committing that form number. Nothing time-based bounds this on the client: a form
  stays selectable until we mark it defunct in the signed index, a deliberate step that policy
  takes two weeks after the form is superseded. A security withdrawal ignores that window, and
  withdrawal (with a successor) is the control for a flawed release: a withdrawn release is never
  chosen.
- It can force the no-fetch path through its own offline setting (`[config] offline`, honoured):
  jk then runs only what is installed, or refuses, and goes by the withdrawals the home last
  verified. A repository can thereby keep CI on what the home last knew: a release withdrawn since
  that check still runs there. The notice says so each time (`withdrawals last checked <when>`).
- The binary run is one a signed `release` line names and the signed `SHA256SUMS` vouches for,
  verified (with its recorded form) before each run; the kept index is verified at each read.

Caching a jk home in CI caches its trust: `config.toml`'s `[release]` keys and site, `versions/`
(every installed binary and its record), the kept index and its signature. Whoever can write the
cache can change all of it, as they could change `bin/jk`. Cache the whole home, `bin` included,
or none of it; never restore part of a home over another.

**Not covered.** A
group root's member of a form this jk does not read is not chosen for inside the group's run: in
CI and with the off switch it fails with `… run the command in the member itself (jk -C charlie
...), where jk runs the release that reads it`, naming the member as `-C` takes it from where the
person stands (relative to the working directory inside it, else absolute), which is true there
(the member's own run makes the choice); elsewhere with the error it had.

## Group roots

A group root (`[workspaces]`) runs each member's command on a client of its own; each gets the
check at the member's root. A member whose lock or marker is of a newer form stops that member's
run with the error its job would end with (`jk-lock.toml is at form N and this jk (V) reads form M
at most: run any jk command in the project from a shell, which updates jk first`); the others run,
and the group fails naming it. Each member's job writes its own lock back and says its own notice
line: one line per member lock rewritten. The group root itself has no lock and no job, so nothing
rewrites its own `AGENTS.md` section (`agents.GroupSection`) but `jk agents` run there.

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
- **A repository with no `jk.toml`** (a go.mod, a package.json or a `pom.xml` alone): no lock
  appears. If it is wired, the first job rewrites the wiring, one notice naming the files;
  otherwise nothing changes.
- **The wiring**, wherever it is rewritten: jk's section of `AGENTS.md` (its begin marker becomes
  `<!-- BEGIN:jumpkick form=1 -->`) and every file holding jk's entry, where 0.74.0 writes them
  differently (`.mcp.json`, `.claude/settings.json`, rule files). No
  agent is newly wired. Commands that run no job (`jk status`, `jk code …`) in a project with a
  lock leave both to the next job.
- **The home**: the first daemon rewrites the user-level wiring of `jk agents -g`, silently, and
  `agents.json` gains `"form": 1`. `~/.jk/agent-hook/` (0.73.0's) is left; delete it. A version
  under `versions/` an earlier jk or installer unpacked records no `FORM` in `INSTALLED` and no
  longer verifies (a rollback to it, or choosing it, is refused with its directory): run the
  installer again, or delete `~/.jk`. The action cache starts cold once.

- **A CI**: nothing to change or migrate. Until the rewritten files are committed the lock has no
  form line, which every jk reads as it is; after, a CI whose installed jk does not read the
  committed form runs the release that does (above).

So a release note says: commit the rewritten `jk-lock.toml` and agent files after the first build;
nothing needs `jk agents` or `jk lock` by hand, and nothing in a pipeline changes. The one
exception is a machine with updates switched off: its jobs write nothing by themselves, and say
once per job to run `jk agents` (and `jk lock`).

## The older jk

A form newer than this jk's: jk has its daemon update it the way the background update does, and
runs the same command line again as the version now current (`cmd/jk/form.go`, `formNewer`):

1. A home whose current version is newer than this jk already (the background update swapped
   while it ran, or this is an older binary) runs that version at once (step 6).
2. Frozen (the off switch, CI: `release.UpdatesOff`) never gets here: the release that reads the
   form runs instead ("In CI the project chooses the jk"). Offline (`JK_OFFLINE`, `[config]
   offline`), nothing is asked (error 4, with that cause's remedy). Only the home this binary is
   installed in (`release.Own`) and only a jk the background update may replace
   (`release.Eligible`: not a development build or a checkout's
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
   and run the command again`), CI, from a jk that cannot choose a release (`CI=true. Install jk in the pipeline with its
   installer, which then runs the release that reads form 3, or pin a jk that reads it`),
   offline (`… Run the command again online, or install a jk that reads form 3`), and a jk that may
   not update its home (`this jk is not the one installed in its home (…). Run the jk installed in
   the home, or install a jk that reads form 3, and run the command again`)

Each is one error diagnostic coded `core:form` and exit 2 (`error: …` plainly), from the client's
check and from a job alike. A CI is any variable of `ci.Vars` (above) set to anything but
empty, `0`, `false`, `no` or `off` (`ci.Detect`). That wide set only ever makes jk do less: it
also turns `jk guard`'s format pass into a check. What a person sees (output modes, glyphs) reads
the `CI` variable alone, with the same truthiness (`ci.Declared`), so a variable a developer
exports for another tool (`JENKINS_URL` for the Jenkins CLI) never changes it. What jk does more
of on a CI (the remote cache's upload default) needs a real CI's
evidence (`ci.Hosted`): the own variable of a CI whose pull-request signal jk knows (one table
pairs each with its test, `ci.PullRequest`, which outranks everything), never `CI` or
`CONTINUOUS_INTEGRATION` alone (anyone sets them, and a coding agent sets `CI=true` for its
verification build on a laptop), never `JENKINS_URL` (the Jenkins CLI's) and never
`TEAMCITY_VERSION` (TeamCity sets no pull-request variable by default). A Jenkins or TeamCity job,
or one on a CI jk does not know, that should upload sets `JK_CACHE_REMOTE_WRITE=1`.

## The home

The home's record of wirings (`<home>/agents.json`) holds `form` too. A daemon of a release
whose form is newer than the record's re-applies each user-level wiring the record lists (`jk
agents -g`), once, when it starts, and stamps the record; nothing is printed (no tracked file
changed). A record of a newer form is left alone by an older daemon, and an older jk's `jk agents
-g` (and `-g -R`) refuses it (`…/agents.json is at form 2 and this jk (0.74.0) reads form 1 at
most: update jk (jk self update) and run jk agents -g again`), so the newer daemon's stamp always describes what
is there. Whoever writes the record writes its form, and the form only rises: every write keeps
the higher of the record's form and this jk's, so a newer jk's first `jk agents -g` in a home whose
record had none leaves no record an older jk or daemon could take for its own, and an older jk's
project-level `jk agents` leaves a newer record's form (its `-g`, `-g -R` and daemon keep refusing
or leaving it). It rises to this jk's only where the user-level wiring is this jk's whole (or none
is recorded): a `-g` or a daemon's re-application that left a file (one jk cannot edit, a write
that failed) keeps the older form, and the next daemon start tries again. This replaces `jk self update`'s re-application of every recorded project and home and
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
released one the test fails until `Form` moves. Not covered: a pack's own lock section. The Java
pack's layout lives in its JVM source, and `LockSectionTest` there holds a section written out in
full: a change of it moves `Form` and `ReadsSince` as the core's layout does.

## Open

- **A hand edit inside jk's markers** is replaced without a word (the notice names `AGENTS.md`). Saying so needs to know what jk
  wrote there: in a form move the old section's text is whatever an earlier jk wrote, and at this
  form the section is rewritten only by the AGENTS.md refresh after a build, which runs once the
  job's outcome is sent, with no line to a person. Either a digest of the written section beside
  the marker, or the refresh moved into the job, would let it say so.
