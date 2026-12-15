---
name: jk
description: Build, test, fix, and navigate code with JumpKick. Use in a project jk builds: a build, test, lockfile, or dependency task, or who calls a function or renaming one.
---

# JumpKick

Where the project has `jk.toml`, that is its manifest and `jk-lock.toml` its lock (one per workspace, at its root; commit it). Build, test and change dependencies through jk, not by running the build tool yourself.

## Loop

Run, read the verdict, edit, rerun. The verdict is the whole answer; scrape nothing else. \* is off the default tool list: `skill(tool=name)` is its card and says how to run it.

| | Shell | MCP |
|---|---|---|
| test | `jk test` | `build()` |
| some tests / a suite | `jk test -S T` / `-s s` | `build(tests=["T"])` / `build(suites=["s"])` |
| build | `jk build` | `build(kind=build)` |
| format, or check it | `jk format` / `--check` | `build(kind=format)` / `check=true` |
| add, remove or pin a dependency, where the harness edits them (topic dependencies) | | `call(tool="deps", args={action: "add", …})` |
| every problem, with lines | `jk results -A` | `skill(tool="diagnostics", args={})` |
| who calls or uses a symbol, and whether that is complete (`transitive`: all reaching it) | `jk code usages T.m` | `usages(address=T.m)` |
| rename a function, field or type (topic code) | `jk code rename T.m new` | `rename(address=T.m, to=new)` |
| move a file or directory and fix what imports it | `jk code rename file:src/a.ts src/lib/a.ts` | `rename(address=file:src/a.ts, to=src/lib/a.ts)` |
| one skill topic | `jk skill <topic>` | `skill(topic=…)` |

A package is named as the project's language names it (topic dependencies).

`passed before on identical inputs` is verified for the files as they are: do not rerun. A `W` that an input moved while it ran: rerun.

A dependency edit relocks in the same call. Registered as `jk mcp`, tools take no `dir`; over HTTP, pass `dir` (the root) on the first call. A wait that runs out answers `TIMEOUT build jid=N` and `build(jid=N)`, which waits on the same job.

## Verdict

```
FAIL build app · 1 error · 0.9s
E src/web/server.x:3:8 undefined: handler
  3|	use handler
```

One line per problem: `E path:line:col message` (project-relative), `T <test>` for a failed test with its expectation and `at path:line`; under either, `N|`, a tab, then the source line verbatim (an Edit's `old_string`); `FIX` when JumpKick knows the edit, and `+K more: jk results -A | skill(tool="diagnostics", args={"file":…})` past the cap.
