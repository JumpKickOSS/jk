# jk results — CANCELLED

**CANCELLED** · test · #1 · 20.0s · suspended 1m 00s · **exit 130** · jid 13
checkout: /contract/ws · trigger: cli · commit: abc1234 · jk 9.9.9
tokens ≈ <n>

- `lib` `test`: `test` was in flight for 20.0s when the run was cancelled

Members: 2 (none failed, 2 cancelled)
Diagnostics: **1 error**

## Files

- This report: `<tmp>/ws/target/jk-results.md`
- Step log (JSONL, job events): `<tmp>/journal/workspaces/ws-38a91ec85ebb/runs/1/details.jsonl`

## Failures

### test — lib
```
`test` was in flight for 20.0s when the run was cancelled
```
```
Running lib.ParserTest
Running lib.LexerTest
```

## Failed steps

| Member | Step | Status | Time |
|---|---|---|---|
| lib | `test` | CANCELLED | 20.0s |
| web | `test` | CANCELLED | 19.1s |

_1 step cached._

## Members

| Member | Outcome | Time |
|---|---|---|
| lib | CANCELLED | 20.0s |
| web | CANCELLED | 20.0s |

