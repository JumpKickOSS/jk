# jk results — FAIL

**FAIL** · build · #1 · 811ms · **exit 1** · jid 14
checkout: /contract/ws · trigger: cli · commit: abc1234 · jk 9.9.9
tokens ≈ <n>

- `a` `compile` failed

Members: 3 (**1 failed**, 1 skipped)

Next: 1 of 3 members passed; failed: `a`. After the fix, run the same call again: passing members replay from the cache.

## Files

- This report: `<tmp>/ws/target/jk-results.md`
- Step log (JSONL, job events): `<tmp>/journal/workspaces/ws-38a91ec85ebb/runs/1/details.jsonl`

## Failed steps

| Member | Step | Status | Time |
|---|---|---|---|
| a | `compile` | FAILED | 297ms |

- not run: a `jar`, b `compile`, b `jar` — dependency a:compile failed

## Notes

- kept going past a failure: 1 member skipped

## Members

| Member | Outcome | Time |
|---|---|---|
| a | FAIL | 299ms |
| b | SKIPPED | 0ms |
| c | OK | 799ms |

