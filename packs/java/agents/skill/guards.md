# Guards

`jk-guards.toml` at the root holds house rules. A failure's code is `guard:<rule id>`. Fix the site the message points at. An exemption is an `allow` entry with a reason, and that is the user's call. Do not edit `jk-guards-baseline.toml`. Do not add a suppression comment: there is no such syntax.

`jk guard explain <id>` says what to do instead. `jk guard --schema <kind>` lists that kind's keys. Kinds: forbid, annotate, classes, layers, cycles, coupling, split-package, api, depend, toolchain, tiers, text, metric, vocabulary, parity, generated, output, commit, test, statics.

Stop and ask when the fix is an exemption, the message names `jk guard freeze <id> -W "…"`, or the outcome is `blind`, `owner-missing`, `stale-allow`, `no-bite`, or `scanner-failed`.

`jk guard` (`build(kind=guard)`) runs every lane over the compiled classes, no tests; with `[format] enforce` it formats first (only checks under CI). Generated sources under `target/` are not judged. A module's `src/guard` tests are never run: `jk guard` warns of them. `jk test -g` runs the default and integration suites, then the guards.
