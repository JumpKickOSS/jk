# jk results — FAIL

**FAIL** · test · #1 · 1.6s · **exit 4** · jid 12
checkout: /contract/ws · trigger: mcp · session: claude-code 3f9a · commit: abc1234 · jk 9.9.9
tokens ≈ <n>

- `calc` `test`: division by zero: got 0, want panic

Tests: **1 failed** · 6 passed, 1 skipped (8 total; 3 passed before on identical inputs) · 1 passed on a rerun · _took 1.5s_

Next: Rerun the failed tests (the other cases of the same container or template run too): `jk test -S example.com/calc`; once they pass, run the same call again.

## Files

- This report: `<tmp>/ws/target/jk-results.md`
- Step log (JSONL, job events): `<tmp>/journal/workspaces/ws-38a91ec85ebb/runs/1/details.jsonl`

## Tests

**88%** pass rate · **1 failure** out of **8** tests · _took 1.5s_

| Container | Fail | Skip | Pass | Total |
|---|---|---|---|---|
| example.com/calc | 1 | 1 | 3 | 5 |
| example.com/calc/internal | 0 | 0 | 3 | 3 |

### Failed tests
#### example.com/calc.TestDiv
##### `by_zero` — _took 3ms_
`calc_test.go:41`
```
calc_test.go:41: division by zero: got 0, want panic
```

## Slowest tests

Tests that took 1.0s or more. Cached suites are not timed.
To speed one up, share fixtures, avoid real waits, or move it to a slower suite.

| Container | Member | Suite | Took |
|---|---|---|---|
| `example.com/calc` | calc | fast | 1.5s |

| Case | Member | Suite | Took |
|---|---|---|---|
| `example.com/calc#TestSlow` | calc | fast | 1.5s |

## Failed steps

| Member | Step | Status | Time |
|---|---|---|---|
| calc | `test` | FAILED | 1.6s |

_1 step cached._

