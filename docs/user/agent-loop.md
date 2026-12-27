# The agent loop

Build, read the verdict, edit, build again. The verdict is the whole answer: an agent needs to
scrape nothing else.

| | Shell | MCP |
|---|---|---|
| test (the default suite) | `jk test` | `build()` |
| build and package, tests included | `jk build` | `build(kind=build)` |
| the same without the tests | `jk build -S` | `build(kind=build, skip_tests=true)` |
| some tests / one suite | `jk test -S T` / `-s s` | `build(tests=["T"])` / `build(suites=["s"])` |
| format, or check it | `jk format` / `--check` | `build(kind=format)` / `check=true` |
| every problem, with lines | `jk results -A` | `diagnostics()` |
| an agent's terse report | `jk test -a` | (always) |

This table follows the skill's own (`internal/mcp/tools/skill/SKILL.md`, printed by `jk skill`).

## The verdict

```
FAIL build app · 1 error · 0.9s
E src/web/server.x:3:8 undefined: handler
  3|	use handler
```

- The headline is `OK …`, `FAIL …` or `CANCELLED …`, with the counts and the wall. An `OK`
  headline names the checks that ran, from the cache too (`OK test shop · type-check, vet, 15
  tests · 2.1s`): the packs' labels for their steps of stage `check`. `-O jsonl`'s outcome has
  them as `checks`, and `jk-results.md` as `checks: …` under its headline.
- `E path:line:col message`: an error, the path relative to the project.
- `T <test>`: a failed test, with its expectation and `at path:line`.
- `W …`: a notice the run went without something. A `W` that an input moved while it ran means
  rerun.
- `note: slowest tests: …`: the containers, then the cases, that took a second or more in this run,
  three of each. `jk-results.md` has the longer table. The run's other notes are in `jk-results.md`
  and the details, not in the verdict.
- `FIX …`: an edit the diagnostic itself names.
- Under a problem: two spaces, the line number, `|`, a tab, then the source line verbatim. Drop
  everything up to the tab and you have an Edit tool's `old_string`, indentation included.
- At most five problems on the headline report, then `+K more: jk results -A | skill(tool="diagnostics", args={…})`.
  `jk results -A` and `diagnostics()` give up to 200, with three source lines each.
- `· up to date` means nothing was left to run.

The code is `internal/journal/agent.go` (`AgentVerdict`, `AgentProblems`).

After a passing build the verdict may end with stale anchors: places that still use a name a hand
edit changed, such as an environment variable (`internal/anchors`; see [graph.md](graph.md)).

A quarantined flaky test that fails does not fail the run; the headline says `quarantined flaky
test failed, not your change` (see [java/tests.md](java/tests.md)).

## Long builds

A wait that runs out answers `TIMEOUT build jid=N`. Call `build(jid=N)` to wait on the same job.
Without the id the same call is a new job, which runs after that one and sees every edit made before
the call; only a job that has not begun is shared. `cancel(jid=N)` stops it. Cancelling the MCP call that started a job cancels the job and still
answers with its verdict.

## Files

Every run writes `target/jk-results.md` (`jk results` prints it) and a details transcript (`jk
details`). `jk history` browses past runs.

## What is missing

- The verdict's failure parsing still knows JVM shapes best: the dashboard parses AssertJ messages
  and `at …` frames and shortens Java-style names (`docs/plan.md`, Phase 2).
- A job turned into a failure after its build (`jk run` with no program) is journaled as succeeded
  first.
- The `-O json` single-document output is refused; use `-O jsonl`.
