"""The earlier Java and Go agent tasks (javago.toml) on tsbench's terms: what tsbench needs beyond its
TypeScript tasks, kept here so its own code changes by a few hooks.

Terms, against the earlier harness (e2e/agentbench/bench and run, series of 2026-11-29):
- the agent has the shell (tsbench's Read, Edit, Write, Glob, Grep, Bash), not file tools only;
- the arms are `plain` (no jk anywhere: no MCP, no AGENTS.md, no hook, the project's jk.toml and
  jk-lock.toml removed, so a Java project is upstream's Maven build or, for the smoke fixture, bare
  sources) and jk as `jk agents` wires Claude Code (tsbench's jk arms, the Java pack beside the jk
  of the same commit) over the same tree plus jk's files;
- both arms' shells have the project's own tools: Go; for Java a JDK 25 (JAVA_HOME) and Maven 3.9
  (`mvn`, a wrapper that is offline and uses a private repository seeded once by `setup`);
- the prompt is the task's, then the earlier harness's answer-format paragraph (a question) or
  "keep the existing tests passing" (a change), then tsbench's TAIL; the earlier system prompt's
  first line ("You are working in a JumpKick (jk) project") and its "no shell" rule are gone;
- grading is the earlier criterion with a tool-neutral runner: a question's F1 >= 0.9 with the
  earlier keys (`Type.method`, Go's `Type.Method` / `pkg.Func`); a change's hidden files compiled
  with the sources (Java: javac over the main sources, where the earlier harness ran `jk build -S`;
  Go: `go test ./...`, where it ran `jk test`) and, for the field rename, its smoke-check.sh;
  edit-ask both.
"""
from __future__ import annotations

import os
import re
import shutil
import subprocess
import threading
import tomllib
from pathlib import Path

HERE = Path(__file__).resolve().parent
AGENTBENCH = HERE.parent
PROJECTS = ("goledger", "pflag", "smoke-java", "commons-lang")
JK_FILES = ("jk.toml", "jk-lock.toml")
PFLAG = ("https://github.com/spf13/pflag", "v1.1.0")
MAVEN = "3.9.11"
MAVEN_URL = f"https://repo1.maven.org/maven2/org/apache/maven/apache-maven/{MAVEN}/apache-maven-{MAVEN}-bin.tar.gz"

JAVA_FORMAT = """
Write the answer to {sandbox}/ANSWER.txt and change no other file; you do not need to build or test. One method per line as `ClassName.methodName`, where ClassName is the simple name of the innermost class that declares the method (a constructor is `ClassName.<init>`; list overloads once), or one type per line as its simple name when the question asks for types. Count main sources only, not tests. A call inside a lambda counts as a call from the method that contains the lambda.

For example, an ANSWER.txt that lists two methods and a constructor:

    OrderService.place
    InvoiceWriter.write
    Order.<init>
"""

GO_FORMAT = """
Write the answer to {sandbox}/ANSWER.txt and change no other file; you do not need to build or test. One function or method per line: `Type.Method` for a method (the receiver's type name, without `*`) or `package.Function` for a function (the package's name, as in `main.main`). Count main sources only, not _test.go files. A call inside a function literal counts as a call from the function that contains the literal; a function literal assigned to a package-level variable counts as `package.Variable`.

For example, an ANSWER.txt that lists a method and two functions:

    Server.Serve
    http.ListenAndServe
    main.main
"""

CHANGE = "\nKeep the existing tests passing; add or update tests where the task calls for it.\n"


def tasks() -> dict:
    out = tomllib.loads((HERE / "javago.toml").read_text())["tasks"]
    for name, t in out.items():
        t["name"] = name
        body = t["prompt"].strip() + "\n"
        if t["kind"] == "question":
            body += (GO_FORMAT if t["lang"] == "go" else JAVA_FORMAT)
        else:
            body += CHANGE
        t["prompt"] = body
    return out


def is_mine(task: dict) -> bool:
    return task.get("check") == "jg"


# ------------------------------------------------------------------------------------- the tools

def tools_dir(base: Path) -> Path:
    return base / "tools" / "javago"


def path_dirs(base: Path) -> list[str]:
    t = tools_dir(base)
    return [str(t / "bin"), str(t / "jdk" / "bin")]


def tool_env(base: Path) -> dict:
    """What every arm's shell gets on a Java or Go task: the JDK and the Maven wrapper first on PATH."""
    t = tools_dir(base)
    return {"JAVA_HOME": str(t / "jdk"), "MAVEN_OPTS": f"-Duser.home={base / 'home-maven'}"}


def sh(cmd, cwd=None, env=None, timeout=1800, check=False) -> subprocess.CompletedProcess:
    p = subprocess.run(cmd, cwd=cwd, env=env, capture_output=True, text=True, timeout=timeout,
                       stdin=subprocess.DEVNULL)
    if check and p.returncode != 0:
        raise RuntimeError(f"{' '.join(map(str, cmd))} (exit {p.returncode}): {(p.stdout + p.stderr)[-1200:]}")
    return p


def setup(base: Path, env: dict, log) -> None:
    """The JDK, Maven and its private repository, and the four projects under <base>/projects.

    $TSBENCH_JDK names a JDK 25 to copy (read only); $TSBENCH_COMMONS_LANG the earlier corpus's
    commons-lang checkout (git, with its jk.toml), read only. Maven and pflag come from the network once.
    """
    t = tools_dir(base)
    (t / "bin").mkdir(parents=True, exist_ok=True)
    (base / "home-maven").mkdir(parents=True, exist_ok=True)
    if not (t / "jdk" / "bin" / "javac").exists():
        jdk = os.environ.get("TSBENCH_JDK")
        if not jdk:
            raise SystemExit("setup needs TSBENCH_JDK, a JDK 25 to copy")
        sh(["cp", "-a", jdk.rstrip("/") + "/.", str(t / "jdk")], check=True)
    if not (t / "maven" / "bin" / "mvn").exists():
        dl = t / "download"
        dl.mkdir(exist_ok=True)
        tgz = dl / Path(MAVEN_URL).name
        sh(["curl", "-fsSL", "-o", str(tgz), MAVEN_URL], check=True)
        want = sh(["curl", "-fsSL", MAVEN_URL + ".sha512"], check=True).stdout.split()[0]
        got = sh(["sha512sum", str(tgz)], check=True).stdout.split()[0]
        if got != want:
            raise SystemExit(f"{tgz.name}: sha512 {got[:16]}… is not {want[:16]}…")
        (t / "maven").mkdir(exist_ok=True)
        sh(["tar", "-xzf", str(tgz), "-C", str(t / "maven"), "--strip-components=1"], check=True)
    settings = t / "settings.xml"
    settings.write_text("<settings/>\n")
    # Offline, the private repository, no user settings: what an agent's `mvn` is.
    mvn = t / "bin" / "mvn"
    mvn.write_text(f"#!/bin/sh\nexec {t / 'maven' / 'bin' / 'mvn'} -o -s {settings} "
                   f"-Dmaven.repo.local={base / 'm2'} \"$@\"\n")
    mvn.chmod(0o755)
    menv = {**env, **tool_env(base), "PATH": os.pathsep.join(path_dirs(base)) + os.pathsep + env["PATH"]}
    projects = base / "projects"
    # goledger and the smoke fixture: the tree's.
    for name, src in (("goledger", AGENTBENCH / "fixtures" / "goledger"), ("smoke-java", AGENTBENCH / "fixtures" / "smoke-java")):
        shutil.rmtree(projects / name, ignore_errors=True)
        shutil.copytree(src, projects / name)
    sh(["go", "test", "-count=1", "./..."], cwd=projects / "goledger", env=env, check=True)
    # pflag at its tag, as the earlier corpus had it (tracked files).
    src = base / "src" / "pflag"
    if not (src / ".git").exists():
        sh(["git", "clone", "-q", PFLAG[0], str(src)], check=True)
    sh(["git", "-C", str(src), "checkout", "-q", PFLAG[1]], check=True)
    if not (projects / "pflag").exists():
        (projects / "pflag").mkdir()
        archive = subprocess.run(["git", "-C", str(src), "archive", "HEAD"], capture_output=True, check=True).stdout
        subprocess.run(["tar", "-x", "-C", str(projects / "pflag")], input=archive, check=True)
    sh(["go", "test", "-count=1", "./..."], cwd=projects / "pflag", env=env, check=True)
    # commons-lang: upstream's tracked files and the corpus's jk.toml, in this jk's format.
    cl = projects / "commons-lang"
    if not cl.exists():
        corpus = Path(os.environ.get("TSBENCH_COMMONS_LANG") or "")
        if not (corpus / "jk.toml").exists():
            raise SystemExit("setup needs TSBENCH_COMMONS_LANG, the earlier corpus's commons-lang (with jk.toml)")
        cl.mkdir()
        archive = subprocess.run(["git", "-C", str(corpus), "archive", "HEAD"], capture_output=True, check=True).stdout
        subprocess.run(["tar", "-x", "-C", str(cl)], input=archive, check=True)
        shutil.copy(corpus / "jk.toml", cl / "jk.toml")
    form = base / "bin" / "jktree-form"
    sh(["go", "build", "-o", str(form), "./e2e/jktree/jktree-form"], cwd=HERE.parents[2],
       env={**os.environ, "CGO_ENABLED": "0"}, check=True)
    for name in ("smoke-java", "commons-lang"):
        sh([str(form), str(projects / name)], check=True)
    # Maven's repository: what upstream's build needs, fetched once (online), then checked offline.
    real = str(t / "maven" / "bin" / "mvn")
    online = [real, "-B", "-s", str(settings), f"-Dmaven.repo.local={base / 'm2'}"]
    plain = base / "runs" / "maven-warm"
    shutil.rmtree(plain, ignore_errors=True)
    shutil.copytree(cl, plain)
    for f in JK_FILES:
        (plain / f).unlink(missing_ok=True)
    for goals in (["test"], ["package", "-DskipTests"], []):
        log(f"maven (online): {' '.join(goals) or 'the default goal'}")
        p = sh(online + goals, cwd=plain, env=menv, timeout=3600)
        if p.returncode != 0:
            log(f"  exit {p.returncode}: {p.stdout[-600:]}")
    for goals in (["test-compile"], ["test", "-Dtest=StringUtilsContainsTest"]):
        p = sh([str(mvn), "-B", *goals], cwd=plain, env=menv, timeout=3600)
        log(f"maven offline {' '.join(goals)}: exit {p.returncode}")
        if p.returncode != 0:
            raise RuntimeError(f"offline Maven fails: {p.stdout[-800:]}")
    shutil.rmtree(plain, ignore_errors=True)


def plain_strip(task: dict, sandbox: Path) -> None:
    """The plain arm's copy has no jk file."""
    for f in JK_FILES:
        for p in sandbox.rglob(f):
            if ".git" not in p.parts:
                p.unlink()


# ------------------------------------------------------------------------------------------ grading

def answer_key(line: str) -> str:
    """`Type.method` or `Type` as the truth names it (the earlier harness's change-tasks)."""
    line = re.sub(r"^[-*\d.)\s]+(?=[A-Za-z_$])", "", line.strip()).strip("`'\" ,;")
    line = re.sub(r"\(.*\)$", "", line).replace("$", ".").replace("#", ".")
    parts = [p for p in line.split(".") if p]
    if len(parts) >= 2 and parts[-1] == parts[-2]:
        parts[-1] = "<init>"
    if len(parts) >= 2 and (parts[-1] == "<init>" or parts[-1][:1].islower()):
        return ".".join(parts[-2:])
    return parts[-1] if parts else ""


def go_key(line: str) -> str:
    """`Type.Method` or `pkg.Func` (arms.py's)."""
    line = re.sub(r"^[-*\d.)\s]+(?=[A-Za-z_(])", "", line.strip()).strip("`'\" ,;")
    line = re.sub(r"\(\s*\*?\s*(\w+)\s*\)\.", r"\1.", line)
    line = re.sub(r"\(.*\)$", "", line).replace("*", "")
    parts = [p for p in line.split(".") if p]
    return ".".join(parts[-2:]) if len(parts) >= 2 else (parts[0] if parts else "")


def f1(task: dict, sb: Path) -> dict:
    path = sb / "ANSWER.txt"
    key = go_key if task["lang"] == "go" else answer_key
    got = {k for k in (key(line) for line in path.read_text(errors="replace").splitlines()) if k} if path.exists() else set()
    want = set(task["answer"])
    hit = got & want
    r = len(hit) / len(want)
    p = len(hit) / len(got) if got else 0.0
    f = 2 * r * p / (r + p) if hit else 0.0
    return {"f1": round(f, 3), "missed": sorted(want - got), "extra": sorted(got - want)}


def javac(c: Path, base: Path, env: dict) -> tuple[bool, str]:
    srcs = [str(p) for p in (c / "src" / "main" / "java").rglob("*.java")]
    (c / "javac-files.txt").write_text("\n".join(srcs) + "\n")
    out = c / "javac-out"
    p = sh([str(tools_dir(base) / "jdk" / "bin" / "javac"), "-proc:none", "-nowarn", "-encoding", "UTF-8",
            "-d", str(out), "@" + str(c / "javac-files.txt")], cwd=c, env=env, timeout=900)
    errs = [line for line in (p.stdout + p.stderr).splitlines() if ": error:" in line]
    return p.returncode == 0, "; ".join(errs[:4])


def check(task: dict, sb: Path, run_dir: Path, base: Path, env: dict, copy_for_check) -> dict:
    problems = []
    out: dict = {}
    if task["kind"] in ("question", "edit-ask"):
        out.update(f1(task, sb))
        if out["f1"] < 0.9:
            problems.append(f"F1 {out['f1']}: missed {out['missed'][:6]}, extra {out['extra'][:6]}")
    if task["kind"] == "question":
        changed = [line for line in sh(["git", "status", "--porcelain"], cwd=sb).stdout.splitlines()
                   if not line.endswith("ANSWER.txt") and "target/" not in line and ".jk" not in line]
        out["other_changes"] = changed[:5]
    else:
        c = copy_for_check(sb, run_dir)
        hidden = AGENTBENCH / "tasks" / task["name"] / "all"
        if hidden.exists():
            shutil.copytree(hidden, c, dirs_exist_ok=True)
        if task["lang"] == "go":
            p = sh(["go", "test", "-count=1", "./..."], cwd=c, env=env, timeout=900)
            if p.returncode != 0:
                problems.append("go test: " + " | ".join(l for l in (p.stdout + p.stderr).splitlines()
                                                         if l.strip() and not l.startswith("ok"))[-300:])
        else:
            ok, errs = javac(c, base, env)
            if not ok:
                problems.append(f"javac: {errs[:300]}")
            if (c / "smoke-check.sh").exists() and sh(["sh", "smoke-check.sh"], cwd=c, env=env).returncode != 0:
                problems.append("smoke-check.sh failed (template or column)")
    out["tests_ok"] = not any(p.startswith(("go test", "javac", "smoke-check")) for p in problems)
    out["pass"] = not problems
    out["detail"] = "; ".join(problems) or "graded green" + (f", F1 {out['f1']}" if "f1" in out else "")
    return out


# --------------------------------------------------------------------------------------- selfcheck

def gopls_rename(base: Path, sb: Path, env: dict, file: str, marker: str, ident: str, to: str) -> None:
    text = (sb / file).read_text()
    off = len(text[:text.index(marker) + marker.index(ident)].encode())
    sh([str(base / "tools" / "bin" / "gopls"), "rename", "-w", f"{file}:#{off}", to], cwd=sb, env=env, check=True)


def replace(sb: Path, file: str, pairs: list[tuple[str, str]]) -> None:
    f = sb / file
    s = f.read_text()
    for a, b in pairs:
        if a not in s:
            raise RuntimeError(f"{file}: no {a!r}")
        s = s.replace(a, b)
    f.write_text(s)


def solve(task: dict, sb: Path, base: Path, env: dict) -> None:
    """A reference solution, without a model."""
    name = task["name"]
    if task["kind"] in ("question", "edit-ask"):
        (sb / "ANSWER.txt").write_text("\n".join(task["answer"]) + "\n")
    L = "src/main/java/com/acme/ledger/"
    if name == "smoke-rename":
        replace(sb, L + "Ledger.java", [("public void post(Entry entry)", "public void record(Entry entry)"),
                                        ("post(new Entry(from", "record(new Entry(from"),
                                        ("post(new Entry(to", "record(new Entry(to")])
        replace(sb, L + "Billing.java", [("ledger.post(", "ledger.record(")])
        replace(sb, L + "Refunds.java", [("ledger.post(", "ledger.record(")])
    elif name == "smoke-rename-field":
        replace(sb, L + "Account.java", [("owner", "holder"), ("Owner", "Holder")])
        replace(sb, L + "Statement.java", [("getOwner", "getHolder"), ("setOwner", "setHolder")])
        replace(sb, "src/main/resources/templates/statement.html", [("account.owner", "account.holder")])
    elif name == "go0-rename":
        gopls_rename(base, sb, env, "ledger/ledger.go", "func (l *Ledger) Post(", "Post", "Record")
    elif name == "go1-rename-total":
        gopls_rename(base, sb, env, "report/statement.go", "func (s Statement) Total(", "Total", "Balance")
        replace(sb, "report/templates/statement.tmpl", [("{{.Total}}", "{{.Balance}}")])
    elif name == "go1-edit-ask-bonus":
        (sb / "payroll" / "bonus.go").write_text(
            'package payroll\n\nimport "example.com/ledger/ledger"\n\n'
            "// Bonus pays a bonus from the payroll account.\n"
            "func Bonus(l *ledger.Ledger, who string, cents int64) error {\n"
            '\treturn l.Transfer("payroll", who, cents)\n}\n')
    elif name == "j1-edit-ask-containsonce":
        f = sb / "src/main/java/org/apache/commons/lang3/StringUtils.java"
        s = f.read_text()
        i = s.rindex("}")
        f.write_text(s[:i] + """
    public static boolean containsOnce(final CharSequence seq, final CharSequence searchSeq) {
        if (seq == null || searchSeq == null) {
            return false;
        }
        final int first = CharSequenceUtils.indexOf(seq, searchSeq, 0);
        return first >= 0 && CharSequenceUtils.indexOf(seq, searchSeq, first + 1) < 0;
    }
""" + s[i:])


# ------------------------------------------------------------------------------------------ memory

class MemPeak(threading.Thread):
    """The host's memory in use (MemTotal - MemAvailable), sampled at 1 Hz while the agent runs: the
    peak above the level at its start, in MiB. Host-wide (the jk daemon, a JVM, Maven, the agent's own
    processes), so a rough bound, not one process's resident set."""

    def __init__(self):
        super().__init__(daemon=True)
        self.start_mib = self.used()
        self.peak = self.start_mib
        self.done = threading.Event()

    @staticmethod
    def used() -> int:
        info = dict(line.split(":", 1) for line in Path("/proc/meminfo").read_text().splitlines())
        kib = lambda k: int(info[k].split()[0])  # noqa: E731
        return (kib("MemTotal") - kib("MemAvailable")) // 1024

    def run(self):
        while not self.done.wait(1):
            self.peak = max(self.peak, self.used())

    def stop(self) -> dict:
        self.done.set()
        self.join(timeout=3)
        return {"mem_start_mib": self.start_mib, "mem_peak_mib": self.peak, "mem_rise_mib": self.peak - self.start_mib}

