"""The size ladder (ladder/gen.py) as tsbench tasks: the same five operations in Go, Java and
TypeScript on the same generated application at 1, 5, 20, 100 and 500 main source files, to find
the size below which jk only adds overhead and to compare one operation across languages at one
size. Kept here, as javago.py keeps the Java and Go tasks, so tsbench changes by a few hooks.

The operations, their prompts the same in every language apart from the names:
  usages     which files call Inventory.reserve (ANSWER.txt, the exact set of files)
  rename     reserve -> allocate (hidden test; the project's own tests hold the strings)
  move       Inventory to a new package `stock` (hidden test; nothing left at the old place)
  signature  a `reason` threaded through the direct callers (hidden test calls each caller)
  editask    reserve refuses a quantity of zero or less (hidden test), then every method in the
             main sources that reaches reserve (ANSWER.txt, F1 >= 0.9)
Every operation exists at rungs 5 to 500, usages and rename also at rung 1 (one file: a move has
no package to leave, a signature no caller to thread). GRIDS names the subsets a series runs.

Projects: <base>/projects/ladder-<lang>-<rung> (`tsbench setup --ladder`), the baseline variant,
Go formatted, TypeScript with its node_modules, Java with a pom.xml (the plain arm's build, Maven
offline on the javago tools) and a jk.toml (removed for the plain arm). Grading runs each
language's own tools on a copy with the hidden test added: `go vet` and `go test`; `tsc` and
`node --test`; `mvn test`.

    python3 ladder.py metrics [--write]      # the rungs' figures (ladder/rungs.json)
    python3 ladder.py jk --base B --jk JK    # jk on every task, without a model (the self-check)
"""
from __future__ import annotations

import argparse
import json
import os
import re
import shutil
import subprocess
import sys
import time
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE / "ladder"))
import gen  # noqa: E402

OPS = ("usages", "rename", "move", "signature", "editask")
RUNG_OPS = {1: ("usages", "rename"), **{r: OPS for r in (5, 20, 100, 500)}}
# The series' grids. `core`: usages and rename at every rung, the other three at 20 and 500
# (the floor and the top); `full`: every task.
GRIDS = {
    "core": [(r, op) for r in gen.RUNGS for op in ("usages", "rename")] + [(r, op) for r in (20, 500) for op in ("move", "signature", "editask")],
    "full": [(r, op) for r in gen.RUNGS for op in RUNG_OPS[r]],
}
METRICS = HERE / "ladder" / "rungs.json"

NAMES = {
    "go": dict(m="Reserve", new="Allocate", last="LastReason", fails="returns a non-nil error", pkgword="package",
               check="`go vet ./...` and `go test ./...`", key="`ShopFront.Open` (the receiver's type name, without `*`)",
               dest_pkg="`example.com/shop/stock`"),
    "java": dict(m="reserve", new="allocate", last="lastReason", fails="throws an IllegalArgumentException", pkgword="package",
                 check="`mvn test`", key="`ShopFront.open`", dest_pkg="`com.acme.shop.stock`"),
    "ts": dict(m="reserve", new="allocate", last="lastReason", fails="throws a RangeError", pkgword="directory",
               check="`npm run typecheck` and `npm test`", key="`ShopFront.open`", dest_pkg="`src/stock`"),
}

PROMPTS = {
    "usages": """
Which files call the method `{m}` of the type `Inventory` (declared in `{decl}`)? Count the
tests too. Other types' methods named `{m}`, and other types named `Inventory`, do not count.

Write the answer to {{sandbox}}/ANSWER.txt, one path per line relative to the repository root (as
`{decl}`), and change no other file.
""",
    "rename": """
Rename the method `{m}` of the type `Inventory` (in `{decl}`) to `{new}`, keeping its behaviour,
and update every use of it, tests included. Other types' methods named `{m}`, and other types named
`Inventory`, are different and keep their names. The project's checks must pass ({check}).
""",
    "move": """
Move `{decl}`, which declares the type `Inventory`, to `{dest}` (a new {pkgword}, {dest_pkg}),
keeping the type's name, and update every use of it, tests included. Leave nothing at the old
place: no file, alias or re-export. Other types named `Inventory` stay where they are. The
project's checks must pass ({check}).
""",
    "signature": """
Add a parameter `reason` (a string) as the last parameter of the method `{m}` of the type
`Inventory` (in `{decl}`). The inventory keeps the reason given with its latest successful call; a
new method `{last}` returns it (empty before any). Thread it through the callers: every method in
the main sources that calls `{m}` directly takes the same `reason` as its own new last parameter
and passes it on; every other call of those methods passes the string "auto" in the main sources
and "test" in the tests, and so does every other call of `{m}`. Other types' methods named `{m}`
keep their parameters. The project's checks must pass ({check}).
""",
    "editask": """
First, make the method `{m}` of the type `Inventory` (in `{decl}`) refuse a quantity of zero or
less: it then {fails} and changes nothing. The project's checks must pass ({check}).

Then, with that change in place, write to {{sandbox}}/ANSWER.txt every method in the main sources
(not the tests) that can reach `Inventory.{m}` through a chain of direct calls: its callers, their
callers, and so on. One per line as `Type.method`, for example {key}. Leave `Inventory.{m}` itself
out, and change no other file for this part.
""",
}


def project(lang: str, rung: int) -> str:
    return f"ladder-{lang}-{rung}"


def task_name(lang: str, rung: int, op: str) -> str:
    return f"lad-{lang}{rung:03d}-{op}"


def dest(lang: str, rung: int) -> str:
    return gen.decl_path(lang, rung, "move")


def metrics() -> dict:
    return json.loads(METRICS.read_text()) if METRICS.exists() else {}


def tasks() -> dict:
    out = {}
    figures = metrics()
    for lang in gen.LANGS:
        for rung in gen.RUNGS:
            fig = figures.get(f"{lang}-{rung}", {})
            for op in RUNG_OPS[rung]:
                n = NAMES[lang]
                decl = gen.decl_path(lang, rung)
                prompt = PROMPTS[op].format(decl=decl, dest=dest(lang, rung) if op == "move" else "", **n).strip() + "\n"
                name = task_name(lang, rung, op)
                out[name] = {
                    "name": name, "project": project(lang, rung), "tier": 1, "kind": "question" if op == "usages" else op,
                    "check": "ladder", "lang": lang, "rung": rung, "op": op, "prompt": prompt,
                    # The figures the report plots against (ladder/rungs.json).
                    "files": fig.get("files"), "lines": fig.get("lines"), "uses": fig.get("uses"),
                    "use_files": fig.get("use_file_count"), "touched": (fig.get("touched") or {}).get(op),
                }
    return out


def is_mine(task: dict) -> bool:
    return task.get("check") == "ladder"


def needs_java(task: dict) -> bool:
    return is_mine(task) and task["lang"] == "java"


# ------------------------------------------------------------------------------------- the tools

def java_env(base: Path, env: dict) -> dict:
    t = base / "tools" / "javago"
    return {**env, "JAVA_HOME": str(t / "jdk"), "MAVEN_OPTS": f"-Duser.home={base / 'home-maven'}",
            "PATH": os.pathsep.join([str(t / "bin"), str(t / "jdk" / "bin")]) + os.pathsep + env["PATH"]}


def sh(cmd, cwd=None, env=None, timeout=1800, check=False) -> subprocess.CompletedProcess:
    p = subprocess.run(cmd, cwd=cwd, env=env, capture_output=True, text=True, timeout=timeout, stdin=subprocess.DEVNULL)
    if check and p.returncode != 0:
        raise RuntimeError(f"{' '.join(map(str, cmd))} (exit {p.returncode}): {(p.stdout + p.stderr)[-1200:]}")
    return p


def lang_checks(lang: str, c: Path, base: Path, env: dict) -> list[str]:
    """The project's own checks in c: the build and every test, the language's own tools."""
    problems = []
    if lang == "go":
        cmds = [["go", "vet", "./..."], ["go", "test", "-count=1", "./..."]]
        e = env
    elif lang == "ts":
        cmds = [["node", "node_modules/typescript/bin/tsc", "--noEmit", "--pretty", "false"], ["node", "--test"]]
        e = env
    else:
        shutil.rmtree(c / "target", ignore_errors=True)  # a jk build's output is not Maven's
        cmds = [["mvn", "-B", "-q", "test"]]
        e = java_env(base, env)
    for cmd in cmds:
        p = sh(cmd, cwd=c, env=e, timeout=1200)
        if p.returncode != 0:
            lines = [ln for ln in (p.stdout + p.stderr).splitlines() if ln.strip() and not ln.startswith(("ok ", "?", "✔", "ℹ"))
                     and ("error" in ln.lower() or "fail" in ln.lower() or ".go:" in ln or "TS" in ln or "expected" in ln.lower())]
            problems.append(f"{' '.join(cmd[:2])}: {' | '.join(lines[:6])[:500]}")
    return problems


# ------------------------------------------------------------------------------------------ setup

def materialise_project(lang: str, rung: int, d: Path, base: Path, variant: str = "baseline") -> None:
    shutil.rmtree(d, ignore_errors=True)
    d.mkdir(parents=True)
    write_variant(lang, rung, variant, d)
    if lang == "ts":
        modules = base / "projects" / "ladder-node-modules"
        sh(["cp", "-a", "--reflink=auto", str(modules / "node_modules"), str(d / "node_modules")], check=True)


def write_variant(lang: str, rung: int, variant: str, d: Path) -> None:
    e = gen.emit(lang, rung, variant)
    gen.write(e.files, d)
    if lang == "go":
        sh(["gofmt", "-w", "."], cwd=d, check=True)


def setup(base: Path, env: dict, log) -> None:
    """Every rung of every language under <base>/projects, each checked green with its own tools.
    TypeScript's node_modules are installed once, offline, from the npm cache tsbench's setup made."""
    modules = base / "projects" / "ladder-node-modules"
    if not (modules / "node_modules" / "typescript").is_dir():
        shutil.rmtree(modules, ignore_errors=True)
        modules.mkdir(parents=True)
        (modules / "package.json").write_text(gen.emit("ts", 1).files["package.json"])
        (modules / "package-lock.json").write_text(gen.package_lock())
        sh(["npm", "ci", "--ignore-scripts", "--no-audit", "--no-fund"], cwd=modules, env=env, check=True)
    for lang in gen.LANGS:
        for rung in gen.RUNGS:
            d = base / "projects" / project(lang, rung)
            materialise_project(lang, rung, d, base)
            c = base / "runs" / "ladder-setup" / project(lang, rung)
            shutil.rmtree(c, ignore_errors=True)
            c.parent.mkdir(parents=True, exist_ok=True)
            sh(["cp", "-a", "--reflink=auto", str(d), str(c)], check=True)
            problems = lang_checks(lang, c, base, env)
            shutil.rmtree(c, ignore_errors=True)
            if problems:
                raise RuntimeError(f"{project(lang, rung)} is not green: {problems}")
            log(f"ladder: {project(lang, rung)} green")


def plain_strip(task: dict, sandbox: Path) -> None:
    """The plain arm's copy has no jk file (a Java rung keeps its pom.xml)."""
    for f in ("jk.toml", "jk-lock.toml"):
        (sandbox / f).unlink(missing_ok=True)


# ---------------------------------------------------------------------------------------- grading

def answer_files(text: str) -> set[str]:
    out = set()
    for line in text.splitlines():
        m = re.search(r"((?:\./)?[\w@./-]+\.(?:go|java|ts))\b", line.strip().strip("`*-• "))
        if m:
            out.add(m.group(1).removeprefix("./"))
    return out


def answer_keys(lang: str, text: str) -> set[str]:
    sys.path.insert(0, str(HERE))
    import javago
    key = javago.go_key if lang == "go" else javago.answer_key
    return {k for k in (key(line) for line in text.splitlines()) if k}


def other_changes(sb: Path) -> list[str]:
    return [ln for ln in sh(["git", "status", "--porcelain"], cwd=sb).stdout.splitlines()
            if not ln.endswith("ANSWER.txt") and "target/" not in ln and ".jk" not in ln and "jk-lock.toml" not in ln]


def check(task: dict, sb: Path, run_dir: Path, base: Path, env: dict, copy_for_check) -> dict:
    lang, rung, op = task["lang"], task["rung"], task["op"]
    truth = gen.truth(lang, rung)
    ans = sb / "ANSWER.txt"
    if op == "usages":
        want = set(truth["use_files"])
        got = answer_files(ans.read_text(errors="replace")) if ans.exists() else set()
        tp = len(want & got)
        p, r = (tp / len(got) if got else 0.0), tp / len(want)
        f1 = 2 * p * r / (p + r) if p + r else 0.0
        changed = other_changes(sb)
        return {"pass": got == want and not changed, "f1": round(f1, 3),
                "detail": f"{len(got)} named, {tp} of {len(want)} right; missed {sorted(want - got)[:6]}; extra {sorted(got - want)[:6]}"
                          + (f"; other files changed: {changed[:3]}" if changed else "")}
    c = copy_for_check(sb, run_dir)
    (c / "ANSWER.txt").unlink(missing_ok=True)
    gen.write(gen.hidden(lang, rung, op), c)
    problems = []
    out: dict = {}
    if op == "move":
        problems += move_leftovers(lang, rung, c)
    problems += lang_checks(lang, c, base, env)
    out["tests_ok"] = not any(p.startswith(("go ", "node ", "mvn")) for p in problems)
    if op == "editask":
        want = set(truth["callers"])
        got = answer_keys(lang, ans.read_text(errors="replace")) if ans.exists() else set()
        hit = got & want
        r, p = len(hit) / len(want), (len(hit) / len(got) if got else 0.0)
        out["f1"] = round(2 * r * p / (r + p), 3) if hit else 0.0
        if out["f1"] < 0.9:
            problems.append(f"F1 {out['f1']}: missed {sorted(want - got)[:6]}, extra {sorted(got - want)[:6]}")
    out["pass"] = not problems
    out["detail"] = "; ".join(problems)[:1200] or ("graded green" + (f", F1 {out['f1']}" if "f1" in out else ""))
    return out


def move_leftovers(lang: str, rung: int, c: Path) -> list[str]:
    """What a move left at the old place: the file, a re-export or an alias."""
    old = gen.decl_path(lang, rung)
    problems = []
    if (c / old).exists():
        problems.append(f"{old} still exists")
    if lang == "go":
        for f in (c / "inventory").glob("*.go") if (c / "inventory").is_dir() else []:
            if re.search(r"\btype\s+Inventory\b|\bInventory\s*=|\bfunc\s+New\s*\(", f.read_text()):
                problems.append(f"inventory/{f.name} still declares Inventory or New")
    elif lang == "ts":
        for f in (c / "src" / "inventory").glob("*.ts") if (c / "src" / "inventory").is_dir() else []:
            if re.search(r"export\s+(?:type\s+)?\{[^}]*\bInventory\b[^}]*\}\s*from|export\s+\*\s+from\s+[\"'][^\"']*stock/Inventory", f.read_text()):
                problems.append(f"src/inventory/{f.name} re-exports Inventory")
    return problems


# --------------------------------------------------------------------------------------- solutions

def clear_sources(sb: Path) -> None:
    keep = {".git", "node_modules", "target", ".jk", "jk-lock.toml", "jk.toml", "AGENTS.md", "CLAUDE.md", ".claude", ".mcp.json"}
    for p in sb.iterdir():
        if p.name in keep:
            continue
        shutil.rmtree(p) if p.is_dir() else p.unlink()


def solve(task: dict, sb: Path, base: Path, env: dict) -> None:
    """A reference solution without a model: the variant of the operation, emitted whole."""
    lang, rung, op = task["lang"], task["rung"], task["op"]
    truth = gen.truth(lang, rung)
    if op == "usages":
        (sb / "ANSWER.txt").write_text("\n".join(truth["use_files"]) + "\n")
        return
    had_jk = (sb / "jk.toml").exists()
    clear_sources(sb)
    write_variant(lang, rung, op, sb)
    if not had_jk:
        (sb / "jk.toml").unlink(missing_ok=True)
    if op == "editask":
        (sb / "ANSWER.txt").write_text("\n".join(truth["callers"]) + "\n")


# --------------------------------------------------------------------------------------- metrics

def figures() -> dict:
    out = {}
    for lang in gen.LANGS:
        for rung in gen.RUNGS:
            t = gen.truth(lang, rung)
            out[f"{lang}-{rung}"] = {
                "files": t["files"], "lines": t["lines"], "test_files": t["test_files"], "test_lines": t["test_lines"],
                "uses": t["uses"], "use_file_count": len(t["use_files"]), "main_uses": t["main_uses"],
                "main_use_files": t["main_use_files"], "callers": len(t["callers"]), "direct_callers": len(t["direct_callers"]),
                "type_files": len(t["type_files"]), "touched": t["touched"],
                "lookalike_types": t["lookalike_types"], "lookalike_calls": t["lookalike_calls"], "audit_holders": t["audit_holders"],
            }
    return out


# ------------------------------------------------------------------------------- jk's self-check

JK_ADDR = {"go": "Inventory.Reserve", "java": "Inventory.reserve", "ts": "Inventory.reserve"}


class JkCheck:
    """jk on each task without a model: a fresh copy prepared as a jk arm is (built, graph
    refreshed), then the operation done with jk's own verbs, then graded by the task's check."""

    def __init__(self, base: Path, jk: Path, packs: Path, out: Path):
        self.base, self.jk, self.packs, self.out = base, jk, packs, out
        self.home = out / "home"
        self.env = self.make_env()

    def make_env(self) -> dict:
        env = dict(os.environ)
        for k in ("JK_STORE_DIR", "CLAUDECODE", "JK_PACKS"):
            env.pop(k, None)
        tmp = self.out / "tmp"
        for d in (self.home, tmp, self.out / "jkhome"):
            d.mkdir(parents=True, exist_ok=True)
        env.update({"JK_HOME": str(self.out / "jkhome"), "HOME": str(self.home), "JK_FORGE_CLI": "0",
                    "JK_SELF_UPDATE": "never", "JK_NONINTERACTIVE": "1", "JK_PACKS": str(self.packs),
                    "JK_M2_LOCAL": str(self.base / "m2"), "TMPDIR": str(tmp),
                    "GOCACHE": str(self.out / "gocache"), "GOPATH": str(self.out / "gopath"), "GOTOOLCHAIN": "local",
                    "GOPROXY": "off", "GOFLAGS": "", "npm_config_cache": str(self.base / "npm-cache-run"),
                    "npm_config_offline": "true", "CLAUDECODE": "1",
                    "PATH": os.pathsep.join(p for p in env["PATH"].split(os.pathsep) if "/.jk/" not in p + "/")})
        env = java_env(self.base, env)
        env["PATH"] = str(self.jk.parent) + os.pathsep + env["PATH"]
        real = Path.home()
        for k in ("JK_HOME", "HOME"):
            if env[k] == str(real) or env[k].startswith(str(real / ".jk")):
                raise SystemExit(f"refusing: {k}={env[k]}")
        return env

    def jk_run(self, sb: Path, *args, timeout=1800) -> tuple[float, int, str]:
        t0 = time.monotonic()
        p = sh([str(self.jk), *args], cwd=sb, env=self.env, timeout=timeout)
        return round(time.monotonic() - t0, 2), p.returncode, p.stdout + p.stderr

    def prepare(self, task: dict) -> tuple[Path, dict]:
        sb = self.out / "runs" / task["name"] / "sandbox"
        shutil.rmtree(sb.parent, ignore_errors=True)
        sb.parent.mkdir(parents=True)
        sh(["cp", "-a", "--reflink=auto", str(self.base / "projects" / task["project"]), str(sb)], check=True)
        g = ["git", "-c", "user.name=bench", "-c", "user.email=bench@localhost", "-c", "commit.gpgsign=false"]
        sh(g + ["init", "-q"], cwd=sb, check=True)
        (sb / ".git" / "info" / "exclude").write_text("node_modules/\n")
        sh(g + ["add", "-A"], cwd=sb, check=True)
        sh(g + ["commit", "-q", "-m", "baseline"], cwd=sb, check=True)
        b, code, out = self.jk_run(sb, "-a", "-o", "build")
        r, _, gout = self.jk_run(sb, "code", "status", "--refresh")
        return sb, {"prep_build_s": b, "prep_build_ok": code == 0, "prep_graph_s": r, "prep_build": out.strip().splitlines()[0][:200] if out.strip() else ""}

    def run_task(self, task: dict) -> dict:
        lang, rung, op = task["lang"], task["rung"], task["op"]
        truth = gen.truth(lang, rung)
        row = {"task": task["name"], "lang": lang, "rung": rung, "op": op}
        sb, prep = self.prepare(task)
        row.update(prep)
        calls = []

        def call(*args):
            s, code, out = self.jk_run(sb, *args)
            calls.append({"args": " ".join(args), "s": s, "exit": code, "head": out.strip()[:600]})
            return s, code, out

        addr = JK_ADDR[lang]
        if op == "usages":
            s1, _, out1 = call("code", "usages", addr)
            s2, _, out2 = call("code", "usages", addr)
            files = jk_usage_files(out1)
            row.update({"first_s": s1, "warm_s": s2, "jk_files": len(files),
                        "jk_exact": files == set(truth["use_files"]),
                        "jk_missed": sorted(set(truth["use_files"]) - files), "jk_extra": sorted(files - set(truth["use_files"]))})
            (sb / "ANSWER.txt").write_text("\n".join(sorted(files)) + "\n")
        elif op == "rename":
            s, code, out = call("code", "rename", addr, NAMES[lang]["new"])
            row.update({"first_s": s, "jk_ok": code == 0})
        elif op == "move":
            if lang == "ts":
                s, code, out = call("code", "rename", "file:" + gen.decl_path(lang, rung), dest(lang, rung))
            else:
                # The type move as a qualified rename, then the file move; both are refused today.
                qual = {"go": "inventory.Inventory", "java": "com.acme.shop.inventory.Inventory"}[lang]
                to = {"go": "stock.Inventory", "java": "com.acme.shop.stock.Inventory"}[lang]
                s, code, out = call("code", "rename", qual, to)
                if code != 0:
                    s, code, out = call("code", "rename", "file:" + gen.decl_path(lang, rung), dest(lang, rung))
            row.update({"first_s": s, "jk_ok": code == 0})
        elif op == "signature":
            decl = {"go": "reason string", "ts": "reason: string", "java": "String reason"}[lang]
            direct = ", ".join(truth["direct_callers"])
            s1, c1, _ = call("code", "signature", direct, "...", f'{decl} <- "auto"')
            s2, c2, _ = call("code", "signature", addr, "...", f'{decl} <- reason else "test"')
            row.update({"first_s": s1, "second_s": s2, "jk_ok": c1 == 0 and c2 == 0})
            if c1 == 0 and c2 == 0:
                self.hand_edit(lang, rung, "signature", sb)
        elif op == "editask":
            self.hand_edit(lang, rung, "editask", sb)
            s, _, out = call("code", "usages", addr, "-t")
            keys = jk_main_callers(lang, out)
            want = set(truth["callers"])
            hit = keys & want
            r, p = len(hit) / len(want), (len(hit) / len(keys) if keys else 0)
            row.update({"first_s": s, "jk_callers": len(keys), "jk_f1": round(2 * r * p / (r + p), 3) if hit else 0.0,
                        "jk_missed": sorted(want - keys), "jk_extra": sorted(keys - want)})
            (sb / "ANSWER.txt").write_text("\n".join(sorted(keys)) + "\n")
        sh([str(self.jk), "daemon", "stop", "--now"], cwd=sb, env=self.env, timeout=120)
        run_dir = sb.parent

        def copy_for_check(sb: Path, run_dir: Path) -> Path:
            c = run_dir / "check"
            shutil.rmtree(c, ignore_errors=True)
            sh(["cp", "-a", "--reflink=auto", str(sb), str(c)], check=True)
            return c
        g = check(task, sb, run_dir, self.base, self.env, copy_for_check)
        row.update({"graded": g["pass"], "grade_detail": g["detail"][:400], "calls": calls})
        shutil.rmtree(run_dir, ignore_errors=True)
        return row

    @staticmethod
    def hand_edit(lang: str, rung: int, variant: str, sb: Path) -> None:
        """What the jk verbs leave to the agent: the body of Inventory (the reason kept and its
        accessor; the refusal), written as the variant has it."""
        rel = gen.decl_path(lang, rung)
        e = gen.emit(lang, rung, variant)
        (sb / rel).write_text(e.files[rel])
        if lang == "go":
            sh(["gofmt", "-w", rel], cwd=sb, check=True)


def jk_usage_files(out: str) -> set[str]:
    files = set()
    for line in out.splitlines():
        if line.startswith(("Declared at", "Searched:", "Complete", "Usages of", "[i]")):
            continue
        for m in re.finditer(r"([\w./-]+\.(?:go|java|ts)):\d", line):
            files.add(m.group(1))
    return files


def jk_main_callers(lang: str, out: str) -> set[str]:
    keys = set()
    tests = False
    for line in out.splitlines():
        s = line.strip()
        if s.startswith("tests,"):
            tests = True
        elif s.startswith("hop "):
            tests = False
        m = re.match(r"^\s{2}([\w$.]+)\(", line)
        if m and not tests:
            parts = m.group(1).split(".")
            keys.add(".".join(parts[-2:]))
    return keys


def jk_main(ns) -> int:
    base = Path(ns.base)
    out = Path(ns.out or base / "jkcheck")
    jc = JkCheck(base, Path(ns.jk).resolve(), Path(ns.packs).resolve(), out)
    all_tasks = tasks()
    rows = []
    results = out / "rows.jsonl"
    for name, t in sorted(all_tasks.items(), key=lambda kv: (kv[1]["lang"], kv[1]["rung"], OPS.index(kv[1]["op"]))):
        if ns.lang and t["lang"] not in ns.lang or ns.rung and t["rung"] not in ns.rung or ns.op and t["op"] not in ns.op:
            continue
        row = jc.run_task(t)
        rows.append(row)
        with results.open("a") as f:
            f.write(json.dumps(row) + "\n")
        print(json.dumps({k: v for k, v in row.items() if k != "calls"}), flush=True)
    return 0


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    sub = ap.add_subparsers(dest="cmd", required=True)
    p = sub.add_parser("metrics")
    p.add_argument("--write", action="store_true")
    p = sub.add_parser("jk", help="jk's verbs on every task, without a model")
    p.add_argument("--base", required=True)
    p.add_argument("--jk", required=True)
    p.add_argument("--packs", required=True, help="a packs directory holding the built Java pack")
    p.add_argument("--out")
    p.add_argument("--lang", action="append")
    p.add_argument("--rung", action="append", type=int)
    p.add_argument("--op", action="append")
    p = sub.add_parser("tasks")
    p.add_argument("--grid", choices=list(GRIDS))
    ns = ap.parse_args()
    if ns.cmd == "metrics":
        f = figures()
        if ns.write:
            METRICS.write_text(json.dumps(f, indent=1) + "\n")
        elif metrics() != f:
            print("ladder/rungs.json is not the generator's: run `ladder.py metrics --write`", file=sys.stderr)
            return 1
        for k, v in f.items():
            print(k, {x: v[x] for x in ("files", "lines", "uses", "use_file_count", "touched")})
        return 0
    if ns.cmd == "tasks":
        sel = set(GRIDS[ns.grid]) if ns.grid else None
        for name, t in sorted(tasks().items()):
            if sel is None or (t["rung"], t["op"]) in sel:
                print(name)
        return 0
    return jk_main(ns)


if __name__ == "__main__":
    sys.exit(main())
