"""The arms, tasks and measures this port adds to the earlier agent bench (bench/agent-loop/change-tasks),
installed over its module by `run` (`install`). Everything not named here is the earlier harness's.

Arms (Claude Code, file tools only, as the earlier harness drives it):

  vanilla    jk's build loop over MCP (build, diagnostics, skill) with every code-graph tool gone from the
             list and refused on every route (mcp-nograph), and the graph lines out of jk's AGENTS.md
             section: an agent with a build tool and its own Read, Grep and Glob
  jk-agents  the jk under test as `jk agents` wires Claude Code in the project (CLAUDE.md, .mcp.json,
             .claude/settings.json and its PreToolUse hook): on --system jkd the Go jk, on --system java
             the Java-only jk
  lsp        vanilla plus the standard language server through Claude Code's official plugin
             (claude-plugins-official: jdtls-lsp for Java, gopls-lsp for Go), with a correct project
             model: for Java the Eclipse files `jk ide -s` writes (.project, .classpath with every jar)
  gortex     vanilla plus Gortex as `gortex init --agents claude-code` wires it (.mcp.json, CLAUDE.md,
             AGENTS.md block, .claude/settings.json, the hooks in .claude/settings.local.json, skills),
             loaded with the project and local setting sources it writes to

Measures added to each row: `adoption` (the share of navigation calls that used the arm's code tools
rather than Grep, Glob or Read), `hook_denials` (tool calls a hook turned back, by tool) and what the
agent did next, `hook_context` (calls a hook let through with text added), the resident peak of the
arm's servers (`rss_mib`), Gortex's version and index time, and the spend so far.
"""

from __future__ import annotations

import hashlib
import json
import os
import re
import shutil
import subprocess
import threading
import time
import tomllib
from pathlib import Path

HERE = Path(__file__).resolve().parent

# The arms' code tools, for adoption: a navigation call is one of these, or Grep, Glob or Read.
LSP_TOOLS = {"LSP"}
NAV_FILE = {"Grep", "Glob", "Read"}

STATE: dict = {"arm": None, "task": None, "run_dir": None, "system": None, "base": None}


def spend_file(base: Path) -> Path:
    return base.parent / "spend.tsv"


def spent(base: Path) -> float:
    try:
        return sum(float(line.split("\t")[3]) for line in spend_file(base).read_text().splitlines() if line.strip())
    except (OSError, ValueError, IndexError):
        return 0.0


def cap() -> float:
    return float(os.environ.get("JK_AGENTBENCH_SPEND_CAP", "40"))


# ------------------------------------------------------------------------------------------- tasks

def load_tasks(ct, old_repo: Path) -> dict:
    mine = tomllib.loads((HERE / "tasks.toml").read_text())["tasks"]
    out = ct._old_tasks()
    for name, t in mine.items():
        t["name"] = name
        t.setdefault("tools", ["jk"])
        out[name] = t
    return out


def fixture_dir(task: dict, old_repo: Path) -> Path | None:
    f = task.get("fixture")
    if not f:
        return None
    return old_repo / f[len("@old/"):] if f.startswith("@old/") else HERE / f


def merged_task_files(ct, base: Path, old_repo: Path) -> Path:
    """One directory of hidden files: the earlier harness's tasks/, its smoke/tasks/, then this port's
    tasks/, each entry a symlink, so its TASK_FILES / <task> reaches every task's."""
    root = base / "task-files"
    shutil.rmtree(root, ignore_errors=True)
    root.mkdir(parents=True)
    for src in (old_repo / "bench/agent-loop/tasks", old_repo / "bench/agent-loop/smoke/tasks", HERE / "tasks"):
        if src.is_dir():
            for d in src.iterdir():
                link = root / d.name
                if link.is_symlink():
                    link.unlink()
                link.symlink_to(d)
    return root


def install_materialise(ct, old_repo: Path) -> None:
    real = ct.materialise

    def materialise(task: dict, tool: str, sandbox: Path) -> None:
        fixture = fixture_dir(task, old_repo)
        if fixture is None and not task.get("corpus"):
            return real(task, tool, sandbox)
        if fixture is not None:
            shutil.copytree(fixture, sandbox)
        else:
            tree = ct.CORPUS / task["repo"]
            if not (tree / ".git").exists():
                raise RuntimeError(f"{task['repo']} is not in the corpus ({tree}): e2e/agentbench/bench setup")
            sandbox.mkdir(parents=True)
            archive = subprocess.run(["git", "-C", str(tree), "archive", "HEAD"], capture_output=True, check=True).stdout
            subprocess.run(["tar", "-x", "-C", str(sandbox)], input=archive, check=True)
        inject = ct.TASK_FILES / task["name"] / "inject"
        for overlay in (inject / "all", inject / tool):
            if overlay.exists():
                shutil.copytree(overlay, sandbox, dirs_exist_ok=True)
        subprocess.run(["git", "init", "-q"], cwd=sandbox, check=True)
        subprocess.run(["git", "add", "-A"], cwd=sandbox, check=True)
        subprocess.run(["git", "-c", "user.name=bench", "-c", "user.email=bench@localhost", "commit", "-q", "-m",
                        "baseline"], cwd=sandbox, check=True)

    ct.materialise = materialise
    real_rev = ct.corpus_rev

    def corpus_rev(task: dict) -> str:
        fixture = fixture_dir(task, old_repo)
        if fixture is None:
            return real_rev(task)
        h = hashlib.sha1()
        for p in sorted(fixture.rglob("*")):
            if p.is_file():
                h.update(str(p.relative_to(fixture)).encode() + b"\0" + p.read_bytes())
        return "fixture-" + h.hexdigest()[:12]

    ct.corpus_rev = corpus_rev


# ------------------------------------------------------------------------------------------ grading

def go_key(line: str) -> str:
    """`Type.Method` or `pkg.Func` as written: the last two dotted parts, receivers' `*` and `()` dropped."""
    line = re.sub(r"^[-*\d.)\s]+(?=[A-Za-z_(])", "", line.strip()).strip("`'\" ,;")
    line = re.sub(r"\(\s*\*?\s*(\w+)\s*\)\.", r"\1.", line)  # (*T).M
    line = re.sub(r"\(.*\)$", "", line).replace("*", "")
    parts = [p for p in line.split(".") if p]
    return ".".join(parts[-2:]) if len(parts) >= 2 else (parts[0] if parts else "")


def install_grading(ct) -> None:
    real_grade = ct.grade
    real_key = ct.answer_key

    def grade(task: dict, sandbox: Path) -> dict:
        ct.answer_key = go_key if task.get("lang") == "go" else real_key
        try:
            return real_grade(task, sandbox)
        finally:
            ct.answer_key = real_key

    ct.grade = grade


GO_QUESTION_PROMPT = """You are working in a {tool_label} project at {sandbox}.

Use only the tools you are given (the MCP tools and the file tools), on files under {sandbox}. Do not run shell commands and do not use git.

The task is a question about the code. Write the answer to {sandbox}/ANSWER.txt and change no other file; you do not need to build or test. One function or method per line: `Type.Method` for a method (the receiver's type name, without `*`) or `package.Function` for a function (the package's name, as in `main.main`). Count main sources only, not _test.go files. A call inside a function literal counts as a call from the function that contains the literal; a function literal assigned to a package-level variable counts as `package.Variable`.

For example, an ANSWER.txt that lists a method and two functions:

    Server.Serve
    http.ListenAndServe
    main.main

When ANSWER.txt is written, reply with one line: DONE.
"""


# --------------------------------------------------------------------------------------------- arms

def install_arms(ct) -> None:
    base = dict(tool="jk", extra=[], hooks=None, prompt="")
    ct.ARMS["vanilla"] = dict(base, hide_graph=True, strip_usages=True, nograph=True)
    ct.ARMS["jk-agents"] = dict(base, hide_graph=False, hooks="jk-agents")
    ct.ARMS["lsp"] = dict(base, hide_graph=True, strip_usages=True, nograph=True, hooks="lsp")
    ct.ARMS["gortex"] = dict(base, hide_graph=True, strip_usages=True, nograph=True, hooks="gortex")
    # The same two installs without their hooks: what the rules files and MCP alone move, where an agent
    # has no hooks (the YouTuber's claim is about that case).
    ct.ARMS["gortex-nohooks"] = dict(base, hide_graph=True, strip_usages=True, nograph=True, hooks="gortex",
                                     no_hooks=True)
    ct.ARMS["jk-agents-nohook"] = dict(base, hide_graph=False, hooks="jk-agents", no_hooks=True)


def strip_graph_lines(sandbox: Path) -> None:
    """jk's AGENTS.md section without the lines that send an agent to a code-graph tool the no-graph arms
    lack (the Go jk's table row for usages and rename, and its "usages answer is final" bullet; the earlier
    section's usages bullet, which strip_usages already takes)."""
    agents_md = sandbox / "AGENTS.md"
    if not agents_md.exists():
        return
    kept = [line for line in agents_md.read_text().splitlines(keepends=True)
            if not re.search(r"`usages`|`rename`|jk code usages", line)]
    agents_md.write_text("".join(kept))


def gortex_env(run_dir: Path) -> dict:
    """A run's own Gortex: its home (config, tracked repositories, store) and its own daemon. The daemon's
    socket is otherwise $XDG_RUNTIME_DIR/gortex.sock, one per user, so a daemon left by another run would
    answer for a repository that is gone (an empty graph); the socket path is kept under the AF_UNIX limit."""
    home = run_dir / "gortex-home"
    home.mkdir(parents=True, exist_ok=True)
    socks = Path(os.environ.get("JK_AGENTBENCH_GORTEX_SOCKETS", "/var/tmp/gortex-bench-sockets"))
    socks.mkdir(parents=True, exist_ok=True)
    sock = socks / (hashlib.sha1(str(run_dir).encode()).hexdigest()[:12] + ".sock")
    return {"HOME": str(home), "XDG_CONFIG_HOME": str(home / ".config"), "XDG_DATA_HOME": str(home / ".local/share"),
            "XDG_CACHE_HOME": str(home / ".cache"), "XDG_STATE_HOME": str(home / ".local/state"),
            "GORTEX_NO_UPDATE_CHECK": "1", "GORTEX_DAEMON_SOCKET": str(sock),
            "GORTEX_DAEMON_PIDFILE": str(home / "daemon.pid"), "GORTEX_DAEMON_LOGFILE": str(home / "daemon.log")}


def gortex_daemon(sandbox: Path, run_dir: Path) -> dict:
    """Start the run's Gortex daemon (`gortex daemon start --detach`, as its quick start runs it once per
    machine) and wait until it is ready and has indexed the sandbox; its figures for the row."""
    env = {**os.environ, **gortex_env(run_dir)}
    env.pop("XDG_RUNTIME_DIR", None)
    start = time.monotonic()
    p = subprocess.run(["gortex", "daemon", "start", "--detach"], cwd=sandbox, capture_output=True, text=True, env=env,
                       timeout=120, stdin=subprocess.DEVNULL)
    if p.returncode != 0:
        raise RuntimeError(f"gortex daemon start failed: {(p.stdout + p.stderr)[-300:]}")
    status: dict = {}
    while time.monotonic() - start < 600:
        q = subprocess.run(["gortex", "daemon", "status", "--format", "json"], cwd=sandbox, capture_output=True,
                           text=True, env=env, timeout=60)
        try:
            status = json.loads(q.stdout)
        except json.JSONDecodeError:
            status = {}
        repos = [r for r in status.get("tracked_repos") or [] if str(r.get("path", "")).rstrip("/") == str(sandbox)]
        if status.get("ready") and status.get("enrichment_complete") and repos and (repos[0].get("nodes") or 0) > 0:
            return {"gortex_index_s": round(time.monotonic() - start, 1), "gortex_nodes": repos[0].get("nodes"),
                    "gortex_edges": repos[0].get("edges"), "gortex_daemon_mib": round((status.get("memory_bytes") or 0) / 2**20)}
        time.sleep(1)
    raise RuntimeError(f"gortex daemon did not index {sandbox} in 600 s: {json.dumps(status)[:300]}")


def gortex_stop(run_dir: Path) -> None:
    """The run's own daemon only: `gortex daemon stop`, then its pid from its pidfile if it is still alive."""
    genv = gortex_env(run_dir)
    env = {**os.environ, **genv}
    env.pop("XDG_RUNTIME_DIR", None)
    subprocess.run(["gortex", "daemon", "stop"], capture_output=True, env=env, timeout=120)
    try:
        pid = int(Path(genv["GORTEX_DAEMON_PIDFILE"]).read_text().split()[0])
        if Path(f"/proc/{pid}/exe").resolve().name == "gortex":
            os.kill(pid, 15)
    except (OSError, ValueError, IndexError):
        pass
    Path(genv["GORTEX_DAEMON_SOCKET"]).unlink(missing_ok=True)


def lsp_plugin(base: Path, lang: str) -> Path:
    """The official plugin's definition as a plugin directory: claude-plugins-official's marketplace entry
    for jdtls-lsp or gopls-lsp (its `lspServers`, verbatim), loaded with --plugin-dir."""
    name = "gopls-lsp" if lang == "go" else "jdtls-lsp"
    market = Path(os.environ.get("CLAUDE_PLUGINS_OFFICIAL", base.parent / "claude-plugins-official"))
    entries = json.loads((market / ".claude-plugin" / "marketplace.json").read_text())["plugins"]
    entry = next(p for p in entries if p["name"] == name)
    out = base / "plugins" / name
    (out / ".claude-plugin").mkdir(parents=True, exist_ok=True)
    plugin = {k: entry[k] for k in ("name", "description", "version", "author", "lspServers") if k in entry}
    (out / ".claude-plugin" / "plugin.json").write_text(json.dumps(plugin, indent=2))
    src = market / entry["source"]
    for f in ("LICENSE", "README.md"):
        if (src / f).exists():
            shutil.copy2(src / f, out / f)
    return out


def install_wiring(ct, system: str, base: Path) -> None:
    real_hooks = ct.install_hooks

    def install_hooks(kind, sandbox: Path, run_dir: Path) -> None:
        arm = ct.ARMS.get(STATE["arm"] or "", {})
        if arm.get("nograph"):
            strip_graph_lines(sandbox)
        task = STATE["task"] or {}
        if kind == "jk-agents":
            # `jk agents` as a user runs it from Claude Code's shell: CLAUDECODE says which agent to wire.
            env = {**os.environ, "CLAUDECODE": "1"}
            env.pop("JK_AGENTS", None)
            p = subprocess.run(["jk", "-u", "-x", "agents"], cwd=sandbox, capture_output=True, text=True, env=env,
                               timeout=300)
            (run_dir / "jk-agents.log").write_text(p.stdout + p.stderr)
            if p.returncode != 0 or not (sandbox / ".mcp.json").exists():
                raise RuntimeError(f"jk agents did not wire Claude Code (exit {p.returncode}): {(p.stdout + p.stderr)[-300:]}")
            if arm.get("no_hooks"):
                settings = sandbox / ".claude" / "settings.json"
                data = json.loads(settings.read_text())
                data.pop("hooks", None)
                settings.write_text(json.dumps(data, indent=2) + "\n")
        elif kind == "gortex":
            env = {**os.environ, **gortex_env(run_dir)}
            env.pop("XDG_RUNTIME_DIR", None)
            v = subprocess.run(["gortex", "version"], capture_output=True, text=True, env=env, timeout=60)
            STATE["gortex_version"] = (v.stdout.split() + ["?", "?"])[1]
            start = time.monotonic()
            p = subprocess.run(["gortex", "init", "--yes", "--agents", "claude-code",
                                *(["--no-hooks"] if arm.get("no_hooks") else [])], cwd=sandbox, capture_output=True,
                               text=True, env=env, timeout=1800, stdin=subprocess.DEVNULL)
            STATE["gortex_init_s"] = round(time.monotonic() - start, 1)
            (run_dir / "gortex-init.log").write_text(p.stdout + p.stderr)
            if p.returncode != 0 or not (sandbox / ".mcp.json").exists():
                raise RuntimeError(f"gortex init failed (exit {p.returncode}): {(p.stdout + p.stderr)[-300:]}")
            STATE.update(gortex_daemon(sandbox, run_dir))
        elif kind == "lsp":
            lang = task.get("lang") or "java"
            if lang != "go":
                p = subprocess.run(["jk", "-u", "-x", "ide", "-s", "--no-sources"], cwd=sandbox, capture_output=True,
                                   text=True, timeout=900)
                (run_dir / "jk-ide.log").write_text(p.stdout + p.stderr)
                if p.returncode != 0 or not (sandbox / ".classpath").exists():
                    raise RuntimeError(f"jk ide -s wrote no .classpath (exit {p.returncode}): {(p.stdout + p.stderr)[-300:]}")
            server = "gopls" if lang == "go" else "jdtls"
            if not shutil.which(server):
                raise RuntimeError(f"the lsp arm needs `{server}` on PATH")
            STATE["plugin_dir"] = str(lsp_plugin(base, lang))
            STATE["lsp_server"] = server
        else:
            real_hooks(kind, sandbox, run_dir)

    ct.install_hooks = install_hooks
    real_servers = ct.mcp_servers
    drop = ",".join(ct.JK_GRAPH_TOOLS + ct.JK_RELEASED_GRAPH_TOOLS)

    def mcp_servers(tool, extra, hide_graph, sandbox: Path, extended=False):
        arm_name = STATE["arm"] or ""
        arm = ct.ARMS.get(arm_name, {})
        if arm_name.startswith("jk-agents"):
            wired = json.loads((sandbox / ".mcp.json").read_text())["mcpServers"]
            return "jk", {k: {"type": "stdio", **v} for k, v in wired.items()}
        if arm.get("nograph"):
            server, servers = real_servers(tool, extra, False, sandbox, False)
            cfg = servers[server]
            servers[server] = {"type": "stdio", "command": str(HERE / "mcp-nograph"),
                               "args": ["--drop", drop, "--", cfg["command"], *cfg["args"]]}
            if arm_name.startswith("gortex"):
                wired = json.loads((sandbox / ".mcp.json").read_text())["mcpServers"]
                servers.update({k: {"type": "stdio", **v} for k, v in wired.items() if k != "jk"})
            return server, servers
        return real_servers(tool, extra, hide_graph, sandbox, extended)

    ct.mcp_servers = mcp_servers
    real_preflight = ct.preflight

    def preflight(spec, tool, sandbox, server, edges):
        real_preflight(spec, tool, sandbox, server, edges)
        if (STATE["arm"] or "").startswith("gortex"):
            from harnesslib.mcp import StdioMcp
            wired = json.loads((sandbox / ".mcp.json").read_text())["mcpServers"]["gortex"]
            env_before = dict(os.environ)
            os.environ.update(gortex_env(STATE["run_dir"]))
            os.environ.pop("XDG_RUNTIME_DIR", None)
            try:
                client = StdioMcp([wired["command"], *wired.get("args", [])], cwd=sandbox)
                try:
                    names = sorted(t.get("name") for t in client.tools())
                finally:
                    client.close()
            finally:
                os.environ.clear()
                os.environ.update(env_before)
            if not names:
                raise RuntimeError("preflight: gortex answered tools/list with no tools")
            STATE["gortex_tools"] = names
            settings = sandbox / ".claude" / "settings.local.json"
            hooked = "PreToolUse" in (settings.read_text() if settings.exists() else "")
            if hooked == bool(ct.ARMS[STATE["arm"]].get("no_hooks")):
                raise RuntimeError(f"preflight: gortex init {'wrote' if hooked else 'wrote no'} PreToolUse hook")

    ct.preflight = preflight


def install_driver(agents) -> None:
    """Claude Code's command line per arm: the setting sources the arm's installer writes to, the LSP plugin
    and tool, and Gortex's home; and a sampler of the arm's servers' resident memory."""
    real = agents._run_streaming

    def run_streaming(cmd, cwd, env, max_seconds, transcript_path, on_event=None):
        arm = STATE["arm"]
        cmd = list(cmd)
        if cmd and "--setting-sources" in cmd:
            # No user skills reach the throwaway config directory, so skills need no switch; project skills
            # (Gortex's generated ones) load as their installer meant.
            cmd = [c for c in cmd if c != "--disable-slash-commands"]
            if (arm or "").startswith("gortex"):
                cmd[cmd.index("--setting-sources") + 1] = "project,local"
                env = {**env, **gortex_env(STATE["run_dir"])}
                env.pop("XDG_RUNTIME_DIR", None)
            if arm == "lsp":
                i = cmd.index("--tools") + 1
                cmd[i] = cmd[i] + ",LSP"
                cmd += ["--plugin-dir", STATE["plugin_dir"]]
                env = {**env, "ENABLE_LSP_TOOL": "1"}
        sampler = RssSampler(os.environ.get("JK_HOME", ""), STATE["run_dir"])
        sampler.start()
        try:
            return real(cmd, cwd, env, max_seconds, transcript_path, on_event)
        finally:
            sampler.stop()
            STATE["rss_mib"] = sampler.peaks()

    agents._run_streaming = run_streaming


class RssSampler(threading.Thread):
    """Peak resident memory per kind of server this run started, sampled from /proc at 2 Hz and summed over
    a kind's processes: the language server (`jdtls`, `gopls`) and Gortex (`gortex`: its MCP proxy and its
    daemon) where their environment names this run's directory, and jk (`jk`: jkd and its pack hosts, or the
    Java-only jk's engine) where it names this system's JK_HOME. jk's daemon serves every run of a system, so
    its figure is the shared daemon's while this run was on it."""

    def __init__(self, jk_home: str, run_dir: Path):
        super().__init__(daemon=True)
        self.jk_home = ("JK_HOME=" + jk_home).encode() if jk_home else None
        self.run_dir = str(run_dir).encode()
        self.peak: dict[str, int] = {}
        self.done = threading.Event()

    def kind(self, d: Path) -> str | None:
        try:
            args = (d / "cmdline").read_bytes()
            environ = (d / "environ").read_bytes()
        except OSError:
            return None
        head = Path(args.split(b"\0")[0].decode(errors="replace")).name
        line = args.replace(b"\0", b" ")
        if head == "gopls" or b"jdt.ls" in line or head == "gortex":
            try:
                cwd = os.readlink(d / "cwd").encode()
            except OSError:
                cwd = b""
            mine = self.run_dir in environ or cwd.startswith(self.run_dir)
            return ("jdtls" if b"jdt.ls" in line else head) if mine else None
        parts = args.split(b"\0")
        daemon = head == "jk" and parts[1:3] == [b"daemon", b"run"]  # jkd is jk's `daemon run`, not a client
        if self.jk_home and self.jk_home in environ.split(b"\0") and (head == "java" or daemon):
            return "jk"
        return None

    def run(self):
        while not self.done.wait(0.5):
            now: dict[str, int] = {}
            for d in Path("/proc").iterdir():
                if not d.name.isdigit():
                    continue
                k = self.kind(d)
                if not k:
                    continue
                try:
                    now[k] = now.get(k, 0) + int((d / "statm").read_text().split()[1]) * 4096
                except (OSError, ValueError, IndexError):
                    continue
            for k, v in now.items():
                self.peak[k] = max(self.peak.get(k, 0), v)

    def stop(self):
        self.done.set()
        self.join(timeout=2)

    def peaks(self):
        return {k: round(v / 2**20) for k, v in self.peak.items()}


# --------------------------------------------------------------------------------------- adoption

def install_navigation(ct) -> None:
    """Gortex's and the language server's calls count as code-tool calls: their names collide with the
    earlier harness's text-tool names (`search`, `read`), so they are tagged before it classifies."""
    real = ct.navigation

    def navigation(summary, sandbox=None):
        tagged = []
        for e in summary:
            name = str(e.get("tool_use") or "")
            if name.startswith("mcp__gortex__") or name in LSP_TOOLS:
                e = {**e, "tool_use": "mcp__graphify__" + name}
            tagged.append(e)
        out = real(tagged, sandbox)
        out["tool_calls"] = {k.removeprefix("mcp__graphify__"): v for k, v in out["tool_calls"].items()}
        if out.get("first_tool"):
            out["first_tool"] = out["first_tool"].removeprefix("mcp__graphify__")
        return out

    ct.navigation = navigation


DENY = re.compile(r"hook|denied|blocked|not allowed|use (?:the )?(?:gortex|jk|mcp)", re.I)


def hook_events(transcript: Path) -> dict:
    """From Claude Code's stream: tool calls a hook denied (an error result whose text a hook wrote), the
    agent's next call after each, and calls let through with hook text added (`additionalContext`)."""
    calls: dict[str, str] = {}
    order: list[str] = []
    denied: list[tuple[str, str]] = []
    context = 0
    try:
        lines = transcript.read_text(errors="replace").splitlines()
    except OSError:
        return {}
    for line in lines:
        try:
            ev = json.loads(line)
        except json.JSONDecodeError:
            continue
        msg = ev.get("message") or {}
        for block in msg.get("content") or [] if isinstance(msg.get("content"), list) else []:
            if block.get("type") == "tool_use":
                calls[block.get("id")] = block.get("name")
                order.append(block.get("id"))
            elif block.get("type") == "tool_result":
                text = block.get("content")
                text = " ".join(c.get("text", "") for c in text if isinstance(c, dict)) if isinstance(text, list) else str(text or "")
                if block.get("is_error") and DENY.search(text) and "PreToolUse" in text or (
                        block.get("is_error") and re.search(r"hook", text, re.I)):
                    denied.append((block.get("tool_use_id"), text[:200]))
        if ev.get("type") == "system" and "hook" in str(ev.get("subtype", "")) and "additionalContext" in line:
            context += 1
    after = []
    for call_id, _ in denied:
        i = order.index(call_id) if call_id in order else -1
        after.append(calls.get(order[i + 1]) if 0 <= i < len(order) - 1 else None)
    by_tool: dict[str, int] = {}
    for call_id, _ in denied:
        t = calls.get(call_id) or "?"
        by_tool[t] = by_tool.get(t, 0) + 1
    return {"hook_denials": len(denied), "hook_denied_tools": by_tool or None,
            "after_denial": after or None, "hook_denial_text": denied[0][1] if denied else None,
            "hook_context": context}


def adoption(row: dict, arm: str) -> float | None:
    """The share of navigation calls that used the arm's code tools rather than Grep, Glob or Read."""
    graph, text = row.get("graph") or 0, row.get("text") or 0
    if arm == "vanilla" or graph + text == 0:
        return None if arm != "vanilla" else 0.0
    return round(graph / (graph + text), 3)


# ------------------------------------------------------------------------------------------ the run

def install_run(ct, base: Path, system: str) -> None:
    real = ct.run_one

    def run_one(name, task, arm, run_no, ns, run_root):
        total = spent(base)
        if total >= cap():
            return {"date": ns.date, "driver": ns.driver, "task": name, "arm": arm, "run": run_no, "outcome": "error",
                    "kind": task.get("kind"), "repo": task.get("repo"), "system": system,
                    "finding": f"not run: spend {total:.2f} USD is past the cap {cap():.0f} (JK_AGENTBENCH_SPEND_CAP)"}
        STATE.update(arm=arm, task=task, system=system, base=base,
                     run_dir=run_root / ns.driver / arm / f"{name}.{run_no}")
        for k in ("gortex_version", "gortex_init_s", "gortex_index_s", "gortex_nodes", "gortex_edges",
                  "gortex_daemon_mib", "gortex_tools", "plugin_dir", "lsp_server", "rss_mib"):
            STATE.pop(k, None)
        saved_q = ct.QUESTION_PROMPT
        if task.get("lang") == "go":
            ct.QUESTION_PROMPT = GO_QUESTION_PROMPT
        try:
            row = real(name, task, arm, run_no, ns, run_root)
        finally:
            ct.QUESTION_PROMPT = saved_q
            if arm.startswith("gortex"):
                gortex_stop(STATE["run_dir"])
        row["system"] = system
        row["tier"] = task.get("tier")
        row["lang"] = task.get("lang") or "java"
        for k in ("gortex_version", "gortex_init_s", "gortex_index_s", "gortex_nodes", "gortex_edges",
                  "gortex_daemon_mib", "lsp_server", "rss_mib"):
            if STATE.get(k) is not None:
                row[k] = STATE[k]
        transcript = STATE["run_dir"] / "transcript.jsonl"
        if transcript.exists():
            row.update(hook_events(transcript))
        row["adoption"] = adoption(row, arm)
        if task.get("kind") == "edit-ask" and row.get("outcome") in ("green", "red", "claimed"):
            graded = ct.grade(task, Path(row["sandbox"]))
            row.update(graded)
            tests_ok = bool(row.get("accepted"))
            row["tests_ok"] = tests_ok
            row["accepted"] = tests_ok and graded["f1"] >= 0.9
            row["outcome"] = "green" if row["accepted"] else ("claimed" if row.get("claimed") else "red")
        cost = row.get("cost_usd") or 0
        with spend_file(base).open("a") as f:
            f.write(f"{ns.date}\t{system}\t{arm}\t{cost}\t{name}\t{run_no}\n")
        row["spent_usd"] = round(spent(base), 2)
        return row

    ct.run_one = run_one


def install(ct, agents, system: str, base: Path, old_repo: Path) -> None:
    ct._old_tasks = ct.tasks
    ct.tasks = lambda: load_tasks(ct, old_repo)
    ct.TASK_FILES = merged_task_files(ct, base, old_repo)
    install_materialise(ct, old_repo)
    install_grading(ct)
    install_arms(ct)
    install_wiring(ct, system, base)
    install_driver(agents)
    install_navigation(ct)
    install_run(ct, base, system)
