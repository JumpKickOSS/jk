# Tests

Suites choose tests. `jk test` and `build()` run the default suite: the inner loop.

- Some tests: `jk test -S C`, `build(tests=["C"])`; one case: `-S C#m`, `tests=["C#m"]`. A container is what the language groups tests by (a class, a file, a package).
- One suite: `-s integration`, `build(suites=["integration"])`; every suite: `jk test -A`, never as a habit. After a failure, replay the same selection.
- Tags: `-I fast` / `-E slow`, `include_tags` / `exclude_tags` on `build`.
- `members` on `build` (CLI `-m`) limits the members.

A green suite replays while what it read holds: the key covers the files the tests read, so an edit to a fixture reruns them.

Slow tests: `jk slowest` (`--steps` for build steps), MCP `slowest()`*, ranked by the median of recent runs. Share fixtures, wait on a clock or latch rather than sleeping, or tag a slow test and leave it out of the inner loop.

## Flaky tests

`jk flaky` and `flaky()`* list tests whose recent runs disagree, with their pass and fail history. A test that fails and then passes with nothing changed, often enough in its window, is quarantined (`.jk/test/quarantine.toml`): its failures then say "quarantined flaky test failed, not your change" and fail no run. `jk flaky release C` (`flaky(action=release, test=C)`) ends that; `jk test --quarantined` runs only those.
