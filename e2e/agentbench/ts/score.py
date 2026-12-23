"""Score agent-bench rows under the 2026-12-20 definition (e2e/BENCH.md, "Agent bench: how a cell
is scored"): per cell (task and model) and arm, correct (passed/runs), wall and cost, cost both as
billed and uncached at 1:5, then the diagnostics that are never scored, and the verdict of every
other arm against plain in the same series. Standard library only; reads rows, runs nothing.

    python3 -I score.py results/r81-*.rows.jsonl          # every series in the files
    python3 -I score.py --latest results/*.rows.jsonl     # each cell's latest series with plain
    python3 -I score.py --shares results/r81-*.rows.jsonl # cost by token class, per cell and arm
    python3 -I score.py --drift results/*.rows.jsonl      # one arm's median moving between series
    python3 -I score.py --runs ~/bench/runs results/r82-*.rows.jsonl  # counts from the transcripts
    python3 -I score.py --self-test

Two counts after a jk call that changed code, both diagnostics, never scored:
- double-checks: built-in reads and searches (Read, Grep, Glob, a shell line whose command is cat,
  grep, rg, head, tail, find, ls, wc or git) in the unbroken stretch of calls right after the change,
  counted per call. A shell line's command is what runs after a leading `cd DIR &&` or `cd DIR ;`,
  `( ... )`, `VAR=value` assignments and `env`. Rows alone hold only the first word of the line
  (`Bash:cd`), so without `--runs` a line starting with `cd` cannot be told and is not counted.
- read-only turns: requests (one assistant message, whatever number of calls) after the first change
  in which every call only reads or searches: Read, Grep, Glob, or a shell line that writes nothing
  and runs no build or test (no sed -i, perl -i, redirect into a file, tee, mv, cp, python, npm, npx,
  mvn, go, gofmt, jk, node, tsc). A request that mixes a read with an edit or a check costs no turn
  of its own and is not counted. Needs per-request calls, so only from transcripts: `--runs DIR`
  holds DIR/<series>/<arm>/<task>.<run>/transcript.jsonl (the harness's layout); a run without one
  shows "n/a".

Medians and ranges are over the passed runs, as the entries since r77 give them (`--all-runs`
takes every run); a failed run counts under correct. Output is sorted and deterministic.

Marks on an arm: `f` filled rows (`filled_from_transcript`: a run cut by the wait cap whose turns,
tokens and cost were taken from its transcript; its wall is the cap), `c` other cut runs
(`stop` not `exit`), `-` rows with no cost or tokens (left out of those measures).
"""
from __future__ import annotations

import argparse
import collections
import json
import math
import os
import re
import statistics
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
sys.dont_write_bytecode = True
import agents  # noqa: E402 - the current models and their prices

# Per million tokens: fresh input, cache read, cache write, output. Fitted on the rows' own
# `cost_usd` (every row of both models matches to the rounding of the cost); `check_prices` reports
# a row that does not. The current models' are agents.py's, from their price pages; every model here
# prices output at 5 times fresh input.
PRICES = {
    **agents.PRICES,
    "claude-sonnet-5-5": (2.0, 0.1, 4.0, 10.0),
    "claude-opus-5-5": (4.0, 0.2, 8.0, 20.0),
}
# A median difference smaller than this share of plain's median is even unless the ranges are apart
# (e2e/BENCH.md gives the drift it comes from).
EVEN = 0.20
# A pass-rate difference counts when a one-sided Fisher exact test puts it below this.
ALPHA = 0.05
# jk tools that change code; a read or search right after one is a double-check. A search after
# `usages` is counted apart, by name (`researched`): `sequence` does not mark the requests, and an
# agent often sends `usages` beside its first Read in one request.
JK_CHANGES = {"rename", "signature", "move", "call"}
# Built-in reads and searches, as `sequence` labels them (a shell line by its first word). A shell
# line that starts with `cd` is not counted: its label does not say what ran.
READS = {"Read", "Grep", "Glob", "Bash:cat", "Bash:grep", "Bash:rg", "Bash:head", "Bash:tail",
         "Bash:find", "Bash:ls", "Bash:ls;", "Bash:wc", "Bash:git"}


def load(paths: list[str]) -> list[dict]:
    rows = []
    for p in paths:
        with open(p, encoding="utf-8") as f:
            for line in f:
                if line.strip():
                    rows.append(json.loads(line))
    return rows


def has_tokens(r: dict) -> bool:
    return all(r.get(k) is not None for k in ("tokens_in_fresh", "tokens_cache_read", "tokens_cache_write", "tokens_out"))


def class_costs(r: dict) -> tuple[float, float, float, float] | None:
    """The billed cost of fresh input, cache read, cache write and output, in USD."""
    p = PRICES.get(r.get("model") or "")
    if p is None or not has_tokens(r):
        return None
    return (r["tokens_in_fresh"] * p[0] / 1e6, r["tokens_cache_read"] * p[1] / 1e6,
            r["tokens_cache_write"] * p[2] / 1e6, r["tokens_out"] * p[3] / 1e6)


def uncached(r: dict) -> float | None:
    """Every input token at the fresh price, output at five times it."""
    p = PRICES.get(r.get("model") or "")
    if p is None or not has_tokens(r):
        return None
    tin = r["tokens_in_fresh"] + r["tokens_cache_read"] + r["tokens_cache_write"]
    return (tin * p[0] + r["tokens_out"] * 5 * p[0]) / 1e6


def new_input(r: dict) -> int | None:
    if not has_tokens(r):
        return None
    return r["tokens_cache_write"] + r["tokens_in_fresh"]


RUNS_DIR: str | None = None  # `--runs`: where the transcripts are

# A shell line's prefixes that say nothing about what runs: `cd DIR &&`, `cd DIR ;`, `(`, VAR=value, env.
_PREFIX = re.compile(r"""^\s*(?:\(\s*|(?:cd|pushd)\s+(?:"[^"]*"|'[^']*'|\S+)\s*(?:&&|;|\|\|)\s*|env\s+|[A-Za-z_]\w*=(?:"[^"]*"|'[^']*'|\S*)\s+)""")


def shell_command(cmd: str) -> str:
    """The shell line without its leading cd, subshell paren, environment assignments and env."""
    while True:
        m = _PREFIX.match(cmd)
        if not m:
            return cmd.strip()
        cmd = cmd[m.end():]


def label(name: str, inp: dict) -> str:
    """The label `sequence` gives a call, with the shell line's real command after its prefixes."""
    if name == "Bash":
        return "Bash:" + (shell_command(str(inp.get("command", ""))).split() or ["?"])[0][:20]
    return name


# What a request may hold and still cost a read-only turn (no write, no build, no test, no jk).
_WRITE = re.compile(r"sed\s+-i|perl\s+-[a-z]*i|>\s*[^&/ ]|\btee\b|cat\s*>|xargs\s+sed|(^|[;&|(]\s*)(python3?|mv|cp|npm|npx|mvn|go|gofmt|jk|node|tsc)\s")


def read_only(name: str, inp: dict) -> bool:
    if name in ("Read", "Grep", "Glob"):
        return True
    if name == "Bash":
        c = re.sub(r"2>&1|2>/dev/null|>/dev/null", "", str(inp.get("command", "")))
        return not _WRITE.search(c)
    return False


def requests(path: str) -> list[list[tuple[str, dict]]] | None:
    """The tool calls of a transcript, grouped by request (assistant message id), in order."""
    try:
        f = open(path)
    except OSError:
        return None
    reqs: dict = {}
    with f:
        for line in f:
            e = json.loads(line).get("ev") or {}
            if e.get("type") != "assistant":
                continue
            mid = e["message"]["id"]
            for c in e["message"].get("content", []):
                if c.get("type") == "tool_use":
                    reqs.setdefault(mid, []).append((c["name"].split("__")[-1], c.get("input") or {}))
    return list(reqs.values())


def transcript(r: dict) -> list[list[tuple[str, dict]]] | None:
    if not RUNS_DIR:
        return None
    return requests(os.path.join(RUNS_DIR, str(r.get("series")), str(r.get("arm")), f"{r.get('task')}.{r.get('run')}", "transcript.jsonl"))


def double_checks(r: dict) -> int:
    """Built-in reads and searches in the unbroken stretch of calls right after a jk call that
    changed code (JK_CHANGES; on the CLI arm any `jk` shell line, whose label does not name the verb,
    so there it is an upper bound). From the transcript when `--runs` has it, else from `sequence`,
    where a line starting with `cd` is only `Bash:cd` and is not counted."""
    tr = transcript(r)
    seq = [label(n, i) for req in tr for n, i in req] if tr is not None else r.get("sequence") or []
    n, after = 0, False
    for lb in seq:
        if lb in JK_CHANGES or lb == "Bash:jk":
            after = True
        elif after and lb in READS:
            n += 1
        else:
            after = False
    return n


def read_only_turns(r: dict) -> int | None:
    """Requests after the first jk call that changed code whose every call only reads or searches;
    None when the run has no transcript."""
    tr = transcript(r)
    if tr is None:
        return None
    n, seen = 0, False
    for calls in tr:
        if any(nm in JK_CHANGES for nm, _ in calls):
            seen = True
        elif seen and all(read_only(nm, i) for nm, i in calls):
            n += 1
    return n


def host(r: dict) -> str:
    return "vm" if "win_cpu" in (r.get("host_start") or {}) else "native"


MEASURES = [  # scored: name, value
    ("wall_s", lambda r: r.get("wall_s")),
    ("usd", lambda r: r.get("cost_usd")),
    ("usd_1to5", uncached),
]
DIAG = [  # never scored
    ("turns", lambda r: r.get("turns")),
    ("cache_read", lambda r: r.get("tokens_cache_read")),
    ("new_in", new_input),
    ("out", lambda r: r.get("tokens_out")),
    ("dchk", double_checks),
    ("researched", lambda r: len(r.get("researched") or [])),
]


def stats(vals: list) -> tuple[float, float, float] | None:
    v = [x for x in vals if x is not None]
    if not v:
        return None
    return statistics.median(v), min(v), max(v)


def compare(jk: tuple | None, plain: tuple | None, even: float) -> str:
    """'+' better (lower), '-' worse, '=' even, '?' not measured. Solid when the ranges are apart;
    otherwise a median difference of `even` or more of plain's median counts."""
    if jk is None or plain is None:
        return "?"
    if jk[2] < plain[1]:
        return "+"
    if jk[1] > plain[2]:
        return "-"
    if plain[0] == 0:
        return "="
    d = (jk[0] - plain[0]) / plain[0]
    return "+" if d <= -even else "-" if d >= even else "="


def fisher_less(a_pass: int, a_n: int, b_pass: int, b_n: int) -> float:
    """One-sided Fisher exact: the chance, with equal pass rates, that arm a passes a_pass or fewer
    of its runs given the total passes."""
    total, k = a_n + b_n, a_pass + b_pass
    denom = math.comb(total, k)
    return sum(math.comb(a_n, i) * math.comb(b_n, k - i) for i in range(0, a_pass + 1)
               if 0 <= k - i <= b_n) / denom


def correct(jk: tuple[int, int], plain: tuple[int, int]) -> tuple[str, float]:
    """'-' when jk passed fewer and chance explains it below ALPHA; '~' when it passed fewer and
    chance does explain it (the cell can then be no better than even); '+' only when plain's
    shortfall is beyond chance."""
    if jk[0] * plain[1] == plain[0] * jk[1]:
        return "=", 1.0
    if jk[0] * plain[1] < plain[0] * jk[1]:
        p = fisher_less(jk[0], jk[1], plain[0], plain[1])
        return ("-" if p < ALPHA else "~"), p
    p = fisher_less(plain[0], plain[1], jk[0], jk[1])
    return ("+" if p < ALPHA else "="), p


def verdict(marks: list[str]) -> str:
    """Loss when any is worse; win when none is worse, at least one better, and jk passed no fewer
    runs than plain; otherwise even."""
    if "-" in marks:
        return "loss"
    if "+" in marks and "~" not in marks:
        return "win"
    return "even"


def group(rows: list[dict]) -> dict:
    """(model, task) -> series -> arm -> rows."""
    g: dict = collections.defaultdict(lambda: collections.defaultdict(lambda: collections.defaultdict(list)))
    for r in rows:
        g[(r.get("model") or "?", r["task"])][r["series"]][r["arm"]].append(r)
    return g


def series_date(arms: dict) -> str:
    return max(r.get("date") or "" for rs in arms.values() for r in rs)


def marks_of(rs: list[dict]) -> str:
    f = sum(1 for r in rs if r.get("filled_from_transcript"))
    c = sum(1 for r in rs if r.get("stop") not in (None, "exit") and not r.get("filled_from_transcript"))
    m = sum(1 for r in rs if r.get("cost_usd") is None or not has_tokens(r))
    return "".join(s for s in (f"f{f}" if f else "", f"c{c}" if c else "", f"-{m}" if m else "") if s)


def fmt(name: str, x: float) -> str:
    if name.startswith("usd"):
        return f"{x:.3f}"
    if name == "wall_s":
        return f"{x:.0f}" if x >= 20 else f"{x:.1f}"
    if name in ("cache_read", "new_in", "out"):
        return f"{x / 1000:.1f}k"
    return f"{x:g}"


def cell_text(name: str, s: tuple | None) -> str:
    return "–" if s is None else f"{fmt(name, s[0])} [{fmt(name, s[1])}-{fmt(name, s[2])}]"


def pct(jk: tuple | None, plain: tuple | None) -> str:
    if jk is None or plain is None or plain[0] == 0:
        return ""
    return f" ({(jk[0] - plain[0]) / plain[0] * 100:+.0f}%)"


def score_cell(arms: dict, all_runs: bool, even: float) -> list[dict]:
    """One dict per arm: its figures and, for an arm other than plain, the verdict against plain."""
    out = []
    plain = arms.get("plain")
    base = None
    for arm in sorted(arms, key=lambda a: (a != "plain", a)):
        rs = sorted(arms[arm], key=lambda r: r.get("run") or 0)
        used = rs if all_runs else [r for r in rs if r.get("pass")]
        d = {"arm": arm, "passed": sum(1 for r in rs if r.get("pass")), "runs": len(rs), "marks": marks_of(rs),
             "m": {n: stats([f(r) for r in used]) for n, f in MEASURES},
             "diag": {n: stats([f(r) for r in used]) for n, f in DIAG},
             "dchk_sum": sum(double_checks(r) for r in rs), "researched_sum": sum(len(r.get("researched") or []) for r in rs)}
        if arm == "plain":
            base = d
        elif plain is not None and base is not None:
            c, p = correct((d["passed"], d["runs"]), (base["passed"], base["runs"]))
            ms = {n: compare(d["m"][n], base["m"][n], even) for n, _ in MEASURES}
            d["vs"] = {"correct": c, "correct_p": p, **ms}
            # The verdict uses wall and billed cost; the uncached cost is shown beside it and a
            # disagreement is printed, never scored apart.
            d["verdict"] = verdict([c, ms["wall_s"], ms["usd"]])
            d["verdict_1to5"] = verdict([c, ms["wall_s"], ms["usd_1to5"]])
        out.append(d)
    return out


def print_table(g: dict, keys: list, all_runs: bool, even: float) -> None:
    print("| model | cell | series | arm | passed | wall s | USD billed | USD uncached 1:5 | verdict (correct/wall/USD) |")
    print("|---|---|---|---|---|---|---|---|---|")
    for (model, task), series in keys:
        arms = g[(model, task)][series]
        res = score_cell(arms, all_runs, even)
        base = next((d for d in res if d["arm"] == "plain"), None)
        for d in res:
            m = d["m"]
            cols = []
            for n, _ in MEASURES:
                t = cell_text(n, m[n])
                if d["arm"] != "plain" and base:
                    t += pct(m[n], base["m"][n])
                cols.append(t)
            v = ""
            if "vs" in d:
                vs = d["vs"]
                v = f"**{d['verdict']}** ({vs['correct']}/{vs['wall_s']}/{vs['usd']})"
                if d["verdict_1to5"] != d["verdict"]:
                    v += f"; at 1:5 {d['verdict_1to5']}"
            mk = f" {d['marks']}" if d["marks"] else ""
            print(f"| {model.removeprefix('claude-')} | {task} | {series} | {d['arm']} | {d['passed']}/{d['runs']}{mk} | "
                  + " | ".join(cols) + f" | {v} |")


def print_diag(g: dict, keys: list, all_runs: bool, even: float) -> None:
    print("| model | cell | series | arm | turns | cache read | new input | output | double-checks (runs with any) | read-only turns after a change (runs with any) | researched |")
    print("|---|---|---|---|---|---|---|---|---|---|---|")
    for (model, task), series in keys:
        arms = g[(model, task)][series]
        res = score_cell(arms, all_runs, even)
        base = next((d for d in res if d["arm"] == "plain"), None)
        for d in res:
            cols = []
            for n in ("turns", "cache_read", "new_in", "out"):
                t = cell_text(n, d["diag"][n])
                if d["arm"] != "plain" and base:
                    t += pct(d["diag"][n], base["diag"][n])
                cols.append(t)
            rs = arms[d["arm"]]
            with_any = sum(1 for r in rs if double_checks(r))
            dc = f"{d['dchk_sum']} ({with_any}/{len(rs)})" if d["arm"] != "plain" else "–"
            tv = [read_only_turns(r) for r in rs]
            if d["arm"] == "plain":
                rt = "–"
            elif any(v is None for v in tv):
                rt = "n/a"
            else:
                rt = f"{sum(tv)} ({sum(1 for v in tv if v)}/{len(rs)})"
            print(f"| {model.removeprefix('claude-')} | {task} | {series} | {d['arm']} | " + " | ".join(cols)
                  + f" | {dc} | {rt} | {d['researched_sum'] if d['arm'] != 'plain' else '–'} |")


def print_shares(g: dict, keys: list, all_runs: bool) -> None:
    print("| model | cell | series | arm | fresh | cache read | cache write | output | cache read, share of tokens in |")
    print("|---|---|---|---|---|---|---|---|---|")
    for (model, task), series in keys:
        arms = g[(model, task)][series]
        for arm in sorted(arms, key=lambda a: (a != "plain", a)):
            rs = [r for r in arms[arm] if all_runs or r.get("pass")]
            cc = [c for c in (class_costs(r) for r in rs) if c]
            tot = sum(sum(c) for c in cc)
            tin = sum(r["tokens_in_fresh"] + r["tokens_cache_read"] + r["tokens_cache_write"] for r in rs if has_tokens(r))
            crd = sum(r["tokens_cache_read"] for r in rs if has_tokens(r))
            if not tot:
                continue
            sh = [sum(c[i] for c in cc) / tot * 100 for i in range(4)]
            print(f"| {model.removeprefix('claude-')} | {task} | {series} | {arm} | " + " | ".join(f"{x:.0f}%" for x in sh)
                  + f" | {crd / tin * 100:.0f}% |")


def keys_all(g: dict) -> list:
    return sorted(((mt, s) for mt, ss in g.items() for s in ss), key=lambda k: (k[0], series_date(g[k[0]][k[1]])))


def keys_latest(g: dict) -> list:
    out = []
    for mt, ss in g.items():
        both = [s for s, arms in ss.items() if "plain" in arms and len(arms) > 1]
        if both:
            out.append((mt, max(both, key=lambda s: series_date(ss[s]))))
    return sorted(out)


def drift(g: dict, all_runs: bool) -> None:
    """For each cell and arm (plain and jk-full) measured in more than one series: the change of its
    median between adjacent series, oldest first; then the spread of those changes."""
    names = [("wall_s", MEASURES[0][1]), ("usd", MEASURES[1][1]), ("usd_1to5", MEASURES[2][1]),
             ("turns", DIAG[0][1])]
    changes: dict = collections.defaultdict(list)
    print("| model | cell | arm | series a -> b | host | " + " | ".join(n for n, _ in names) + " |")
    print("|---|---|---|---|---|" + "---|" * len(names))
    for (model, task), ss in sorted(g.items()):
        for arm in ("plain", "jk-full"):
            seq = sorted((s for s in ss if arm in ss[s]), key=lambda s: series_date(ss[s]))
            for a, b in zip(seq, seq[1:]):
                ra = [r for r in ss[a][arm] if all_runs or r.get("pass")]
                rb = [r for r in ss[b][arm] if all_runs or r.get("pass")]
                ha, hb = host(ss[a][arm][0]), host(ss[b][arm][0])
                cut = any(marks_of(ss[s][arm]) for s in (a, b))
                cols = []
                for n, f in names:
                    sa, sb = stats([f(r) for r in ra]), stats([f(r) for r in rb])
                    if not sa or not sb or not sa[0]:
                        cols.append("–")
                        continue
                    c = (sb[0] - sa[0]) / sa[0]
                    if ha == hb and not cut:
                        changes[(arm, n)].append(abs(c))
                    cols.append(f"{c * 100:+.0f}%")
                where = ha if ha == hb else ha + "->" + hb
                print(f"| {model.removeprefix('claude-')} | {task} | {arm} | {a} -> {b}{' (cut runs)' if cut else ''} | {where} | "
                      + " | ".join(cols) + " |")
    print()
    print("Absolute change of the median between adjacent series on the same host, pairs with a cut or filled run left")
    print("out: n, median, 75th and 90th percentile, max.")
    print()
    print("| arm | measure | n | median | p75 | p90 | max |")
    print("|---|---|---|---|---|---|---|")
    for (arm, n), v in sorted(changes.items()):
        v = sorted(v)
        q = statistics.quantiles(v, n=20, method="inclusive") if len(v) > 1 else v * 19
        print(f"| {arm} | {n} | {len(v)} | {statistics.median(v) * 100:.0f}% | {q[14] * 100:.0f}% | {q[17] * 100:.0f}% | {v[-1] * 100:.0f}% |")


def check_prices(rows: list[dict]) -> list[str]:
    bad = []
    for r in rows:
        cc = class_costs(r)
        if cc is None or r.get("cost_usd") in (None, 0):
            continue
        if abs(sum(cc) - r["cost_usd"]) / r["cost_usd"] > 0.005:
            bad.append(f"{r['series']} {r['task']} {r['arm']} #{r.get('run')}: billed {r['cost_usd']:.5f}, prices give {sum(cc):.5f}")
    return bad


def self_test() -> None:
    assert compare((10, 9, 11), (20, 18, 22), EVEN) == "+"          # ranges apart
    assert compare((10, 5, 30), (11, 6, 30), EVEN) == "="           # inside the spread
    assert compare((14, 5, 30), (10, 6, 30), EVEN) == "-"           # +40% median, ranges overlap
    assert compare(None, (1, 1, 1), EVEN) == "?"
    assert abs(fisher_less(9, 10, 10, 10) - 0.5) < 1e-9
    assert abs(fisher_less(7, 10, 10, 10) - 120 / 1140) < 1e-9
    assert correct((6, 10), (10, 10))[0] == "-" and correct((7, 10), (10, 10))[0] == "~"
    assert correct((10, 10), (9, 10))[0] == "="
    assert verdict(["~", "+", "+"]) == "even" and verdict(["=", "+", "="]) == "win" and verdict(["+", "-", "+"]) == "loss" and verdict(["=", "=", "="]) == "even"
    r = {"model": "claude-sonnet-5-5", "tokens_in_fresh": 10, "tokens_cache_read": 52761, "tokens_cache_write": 16497,
         "tokens_out": 1327, "cost_usd": 0.0845541,
         "sequence": ["Read", "usages", "Read", "rename", "Read", "Grep", "Edit", "signature", "Bash:cd", "Read"]}
    assert abs(sum(class_costs(r)) - r["cost_usd"]) < 1e-6
    assert abs(uncached(r) - ((10 + 52761 + 16497) * 2 + 1327 * 10) / 1e6) < 1e-12
    assert double_checks(r) == 2 and new_input(r) == 16507
    # Shell prefixes: the command after cd, subshell, env assignments.
    for cmd, want in [("grep -rn foo src", "grep"), ("cd /x && grep -rn foo src", "grep"), ("cd /x; ls", "ls"),
                      ("cd '/a b' && cat f", "cat"), ("(cd /x && grep foo .)", "grep"), ("FOO=1 BAR=\"a b\" rg x", "rg"),
                      ("env X=1 head f", "head"), ("cd /x && FOO=1 find .", "find"), ("cd /x && go build ./...", "go"),
                      ("cd /x", "cd")]:
        got = label("Bash", {"command": cmd})
        assert got == "Bash:" + want, (cmd, got)
    assert label("Read", {}) == "Read" and label("mcp__jk__rename", {}) == "mcp__jk__rename"
    # From a transcript: cd lines count, and a read sent with an edit or a check costs no turn.
    import tempfile
    def msg(mid, *calls):
        return json.dumps({"ev": {"type": "assistant", "message": {"id": mid, "content": [
            {"type": "tool_use", "name": n, "input": i} for n, i in calls]}}})
    with tempfile.TemporaryDirectory(dir=os.environ.get("TMPDIR") or "/var/tmp") as d:
        rd = os.path.join(d, "s", "jk-full", "t.1")
        os.makedirs(rd)
        lines = [msg("a", ("mcp__jk__usages", {}), ("Read", {})),
                 msg("b", ("mcp__jk__signature", {})),
                 msg("c", ("Bash", {"command": "cd /x && grep -rn foo src"})),       # read-only turn, a double-check
                 msg("d", ("Read", {}), ("Edit", {})),                                 # mixed: no turn, ends the stretch
                 msg("e", ("Bash", {"command": "(cd /x ; ls)"}), ("Grep", {})),      # read-only turn
                 msg("f", ("Bash", {"command": "cd /x && go test ./..."}), ("Read", {})),  # a check: no turn
                 msg("g", ("Bash", {"command": "cd /x && sed -i s/a/b/ f"}))]       # a write: no turn
        open(os.path.join(rd, "transcript.jsonl"), "w").write("\n".join(lines) + "\n")
        global RUNS_DIR
        RUNS_DIR = d
        row = {"series": "s", "arm": "jk-full", "task": "t", "run": 1, "sequence": ["usages", "Read", "signature", "Bash:cd"]}
        assert read_only_turns(row) == 2, read_only_turns(row)
        assert double_checks(row) == 2, double_checks(row)    # c's grep and d's Read; the Edit ends the stretch
        assert read_only_turns({**row, "run": 2}) is None
        RUNS_DIR = None
        assert double_checks(row) == 0        # from `sequence`: Bash:cd is not told
    print("self-test: ok")


def main() -> None:
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("rows", nargs="*")
    ap.add_argument("--latest", action="store_true", help="each cell's latest series that has plain and another arm")
    ap.add_argument("--all-runs", action="store_true", help="medians over every run, not the passed ones")
    ap.add_argument("--shares", action="store_true", help="cost by token class")
    ap.add_argument("--drift", action="store_true", help="medians moving between adjacent series")
    ap.add_argument("--even", type=float, default=EVEN, help=f"the median difference under which a measure is even (default {EVEN})")
    ap.add_argument("--runs", help="the runs directory: <series>/<arm>/<task>.<run>/transcript.jsonl; counts after a change come from it")
    ap.add_argument("--self-test", action="store_true")
    a = ap.parse_args()
    global RUNS_DIR
    RUNS_DIR = a.runs
    if a.self_test:
        self_test()
        return
    if not a.rows:
        ap.error("no rows files")
    rows = load(a.rows)
    g = group(rows)
    for line in check_prices(rows):
        print("price misfit:", line, file=sys.stderr)
    if a.drift:
        drift(g, a.all_runs)
        return
    keys = keys_latest(g) if a.latest else keys_all(g)
    if a.shares:
        print_shares(g, keys, a.all_runs)
        return
    print_table(g, keys, a.all_runs, a.even)
    print()
    print_diag(g, keys, a.all_runs, a.even)


if __name__ == "__main__":
    main()
