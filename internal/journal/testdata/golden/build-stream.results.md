# jk results — FAIL

**FAIL** · build · #1 · 2.6s · **exit 4** · jid 7
checkout: /contract/ws · trigger: cli · commit: abc1234 · jk 9.9.9
tokens ≈ <n>

- `app` `test`: expected 4 but was 5

Members: 2 (**1 failed**)
Tests: **1 failed** · 2 passed (3 total) · _took 12ms (test 1.6s)_
Diagnostics: 1 warning

Next: 1 of 2 members passed; failed: `app`. Rerun only the failed tests: `jk test -S 'app.MainTest#fails()'`; once they pass, run the same call again: passing members replay from the cache.

## Files

- This report: `<tmp>/ws/target/jk-results.md`
- Step log (JSONL, job events): `<tmp>/journal/workspaces/ws-38a91ec85ebb/runs/1/details.jsonl`

## Tests

**67%** pass rate · **1 failure** out of **3** tests · _took 12ms (test 1.6s)_

| Container | Fail | Skip | Pass | Total |
|---|---|---|---|---|
| app.MainTest | 1 | 0 | 2 | 3 |

### Failed tests
#### app.MainTest
##### `fails()` — _took 12ms_
`app/src/test/java/app/MainTest.java:20`
```
org.opentest4j.AssertionFailedError: expected 4 but was 5
```

## Failed steps

| Member | Step | Status | Time |
|---|---|---|---|
| app | `test` | FAILED | 1.6s |

_1 step cached._

## Warnings

- `compile` `lib/src/main/java/lib/Util.java:12:9` — [deprecation] Thread.stop() has been deprecated

## Notes

- 1 test failed in app; see target/jk-results.md

## Members

| Member | Outcome | Time |
|---|---|---|
| app | FAIL | 1.9s |
| lib | OK | 631ms |

