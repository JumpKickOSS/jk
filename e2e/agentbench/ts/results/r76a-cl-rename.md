# r76a: lad-cl-rename after JK-11ZX1 (check runs the tests that use the renamed symbol)

Host: a 24-thread Linux desktop, 2026-12-18 19:12-19:35, load 2-4 at each start (nothing else heavy). jk and harness
at main 00e6ba5b; the Java pack as r75b's (no packs/java change since 889141aa); fresh jk-full home,
selfcheck, prep, warm as r75b. Sonnet (claude-sonnet-5-5, effort medium), 5 runs per arm,
plain and jk-full interleaved. r75b ran on the 20-thread mini PC, so its wall is from another host;
plain is the same-hour control. Rows: `r76a-cl-rename.rows.jsonl`.

| | turns | tokens in | cost USD | wall s |
|---|---|---|---|---|
| r76a plain | 6 [4-6] | 66k [39k-68k] | 0.064 [0.049-0.071] (4 runs) | 196 [187-430] |
| r76a jk-full | 2 [2-2] | 21k [21k-21k] | 0.020 [0.020-0.049] | 2.9 [2.7-12.5] |
| r75b plain | 6 [5-7] | 71k [42k-89k] | 0.052 [0.041-0.075] | 243 [231-438] |
| r75b jk-full | 2 [2-2] | 21k [21k-21k] | 0.020 [0.020-0.020] | 93 [93-105] |

Plain run 5 hit the wait cap (430 s, `sleep` on a background mvn); its turns and tokens are
counted from the transcript as r75b's filled plain run 2 was; no cost.

Decided: turns, tokens and wall apart from plain. Cost: jk's max (run 1, 0.04912) and plain's min
(0.04914) all but touch.

jk-full per run (all one call, `rename` with `check: true`; no build or test after it; the
answer only "DONE"; graded green in all 5):

| run | check passed | check s | tests ran | verdict in jk's answer |
|---|---|---|---|---|
| 1 | yes | 10.3 | 4308 in 28 containers, 2.1 s | "4308 tests … that use StringUtils.isEmpty passed … the rest of the suite did not run" |
| 2-5 | yes | 0.6 | 4308 in 28 containers, 0.1 s | same |

Runs 2-5 replay run 1's compile and test steps from the arm's action cache (same home across
runs, identical inputs, as in r75b); run 1 is the cold figure. r75b: compile passed, the whole
suite (95,939 tests) cut at 90 s, no test verdict, 93-105 s wall.

jk loses on no measure here. Plain passed 5/5 too.
