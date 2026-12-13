# jk results — FAIL

**FAIL** · build · #1 · 520ms · **exit 1** · jid 11
checkout: /contract/ws · trigger: cli · commit: abc1234 · jk 9.9.9
tokens ≈ <n>

- `core` `compile`: cannot find symbol
- `app` `build`: undefined: Foo

Members: 2 (**2 failed**)
Diagnostics: **3 errors**, 1 warning

Next: 0 of 2 members passed; failed: `core`, `app`. After the fix, run the same call again.

## Files

- This report: `<tmp>/ws/target/jk-results.md`
- Step log (JSONL, job events): `<tmp>/journal/workspaces/ws-38a91ec85ebb/runs/1/details.jsonl`

## Failures

### compile — core
`core/src/main/java/core/Foo.java:12:5`
```
cannot find symbol
  symbol:   method missing()
  location: class Foo
```
```
  void run() {
    missing();
    ^
```

`core/src/main/java/core/Bar.java:3:9`
```
cannot find symbol
  symbol:   method missing()
  location: class Foo
```

### build — app
`app/main.go:3:2`
```
undefined: Foo
```

## Failed steps

| Member | Step | Status | Time |
|---|---|---|---|
| core | `compile` | FAILED | 413ms |
| app | `build` | FAILED | 502ms |

_1 step skipped._

## Warnings

- `compile` `core/src/main/java/core/Util.java:7` — [deprecation] Thread.stop() has been deprecated

## Members

| Member | Outcome | Time |
|---|---|---|
| core | FAIL | 415ms |
| app | FAIL | 505ms |

