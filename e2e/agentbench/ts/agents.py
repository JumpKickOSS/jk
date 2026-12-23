"""The coding agents the bench runs, one per vendor's CLI, and the models it runs them on (MATRIX).

Each driver gives a command line, the environment changes that keep the owner's settings out of the
run, and a translation of the CLI's own events into Claude Code's stream-json shape, which is what
tsbench measures and score.py reads: one transcript format whatever the agent. No driver copies or
prints a login: codex reads its own under its real CODEX_HOME with the user's config ignored, agy
reads the session keyring under a throwaway HOME.

  claude  `claude -p`, ToolSearch among its tools as in a user's session: Claude Code defers MCP
          tools behind it unless a tool asks to load upfront. (Rows up to r83 ran without it, which
          loads every MCP tool upfront.)
  codex   `codex exec --json`, the project trusted and its hook taken as reviewed for this session
          only, as a user's is after `jk agents`: .codex/'s MCP server and hook run. The server's
          program and variables are given again in full, since codex starts it with few of its own.
          No login shell, whose profile would put the owner's jk on PATH; the owner's skills off.
  agy     `agy -p`, jk's MCP server in the throwaway home's mcp_config.json, the project's
          .agents/rules read as always.

Costs of codex and agy are list prices over the reported tokens (PRICES); Claude Code reports its own.
"""
import json
import os
import re
from pathlib import Path

# The bench's models, all at medium: what most users run. (agent, model).
EFFORT = "medium"
MATRIX = {
    "opus": ("claude", "claude-opus-5-6"),
    "sonnet": ("claude", "claude-sonnet-5-6"),
    "neon": ("agy", "gemini-4-neon-medium"),
    "astra": ("codex", "gpt-6.3-astra"),
}
AGENT_OF = {model: agent for agent, model in MATRIX.values()}
# USD per million tokens: fresh input, cache read, cache write, output (2026-12-22).
# Claude: platform.claude.com pricing, the 1-hour cache write Claude Code uses. Astra:
# developers.openai.com/api/docs/pricing, short context (to 272K input), the 30-minute write. Neon:
# aistudio.google.com/docs/pricing, implicit caching only, so a write is input.
PRICES = {
    "claude-opus-5-6": (4.0, 0.2, 8.0, 20.0),
    "claude-sonnet-5-6": (2.0, 0.1, 4.0, 10.0),
    "gpt-6.3-astra": (8.0, 0.4, 10.0, 40.0),
    "gemini-4-neon-medium": (3.0, 0.15, 3.0, 15.0),
}
# Variables of the session that starts the bench, which would tell an agent or jk it runs inside it.
SESSION_VARS = re.compile(r"^(CLAUDE|CODEX_|AI_AGENT$|ENABLE_TOOL_SEARCH$)")
SSH_VARS = ("SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY")


def clean(env: dict) -> dict:
    return {k: v for k, v in env.items() if not SESSION_VARS.match(k)}


def cost(model: str, fresh: int, read: int, write: int, out: int) -> float | None:
    p = PRICES.get(model)
    return p and (fresh * p[0] + read * p[1] + write * p[2] + out * p[3]) / 1e6


def owner_skills() -> list[str]:
    home = Path.home()
    return sorted(str(p) for d in (".codex/skills", ".agents/skills") for p in (home / d).glob("*/SKILL.md"))


def codex_cmd(prompt: str, sandbox: Path, model: str, servers: dict) -> list[str]:
    q = json.dumps  # a JSON string is a TOML string
    conf = [f"model_reasoning_effort={q(EFFORT)}", "allow_login_shell=false",
            f"projects={{{q(str(sandbox))}={{trust_level=\"trusted\"}}}}",
            "skills.config=[" + ",".join(f"{{path={q(p)},enabled=false}}" for p in owner_skills()) + "]"]
    for name, s in servers.items():
        env = ",".join(f"{q(k)}={q(v)}" for k, v in s.get("env", {}).items())
        conf += [f"mcp_servers.{name}.command={q(s['command'])}", f"mcp_servers.{name}.args={q(s.get('args', []))}",
                 f"mcp_servers.{name}.env={{{env}}}"]
    cmd = ["codex", "exec", "--json", "--ephemeral", "--ignore-user-config", "--ignore-rules", "--disable", "plugins",
           "--dangerously-bypass-approvals-and-sandbox", "--dangerously-bypass-hook-trust", "-m", model, "-C", str(sandbox)]
    for c in conf:
        cmd += ["-c", c]
    return [*cmd, prompt]


def agy_cmd(prompt: str, model: str, max_seconds: int) -> list[str]:
    return ["agy", "-p", prompt, "--output-format", "stream-json", "--model", model, "--no-server",
            "--dangerously-skip-permissions", "--print-timeout", f"{max_seconds}s"]


def agy_env(env: dict, home: Path, servers: dict) -> dict:
    """env with a throwaway HOME that holds jk's MCP entry and nothing of the owner's."""
    conf = home / ".gemini" / "config"
    conf.mkdir(parents=True, exist_ok=True)
    (conf / "mcp_config.json").write_text(json.dumps({"mcpServers": servers}, indent=2) + "\n")
    return {**{k: v for k, v in env.items() if k not in SSH_VARS}, "HOME": str(home)}


def _use(cid: str, name: str, inp: dict, usage: dict | None = None) -> dict:
    msg = {"role": "assistant", "content": [{"type": "tool_use", "id": cid, "name": name, "input": inp}]}
    return {"type": "assistant", "message": {**msg, **({"usage": usage} if usage else {})}}


def _answer(cid: str, text: str, error: bool) -> dict:
    return {"type": "user", "message": {"role": "user", "content": [
        {"type": "tool_result", "tool_use_id": cid, "content": text, "is_error": error}]}}


def _said(text: str, usage: dict | None = None) -> dict:
    msg = {"role": "assistant", "content": [{"type": "text", "text": text}] if text else []}
    return {"type": "assistant", "message": {**msg, **({"usage": usage} if usage else {})}}


def _usage(fresh: int, read: int, write: int, out: int) -> dict:
    return {"input_tokens": fresh, "cache_read_input_tokens": read, "cache_creation_input_tokens": write, "output_tokens": out}


class Translator:
    """One run's events, turned into Claude Code's as they arrive."""

    def __init__(self, model: str, version: str = ""):
        self.model, self.version = model, version
        self.open: set[str] = set()
        self.calls = 0
        self.text = ""

    def init(self) -> dict:
        return {"type": "system", "subtype": "init", "model": self.model, "claude_code_version": self.version}

    def begin(self, cid: str, name: str, inp: dict) -> list[dict]:
        if cid in self.open:
            return []
        self.open.add(cid)
        self.calls += 1
        return [_use(cid, name, inp)]

    def result(self, tokens: tuple[int, int, int, int] | None, error: str = "") -> dict:
        # Turns as the rows count Claude Code's: tool calls plus the answer.
        out = {"type": "result", "subtype": "error" if error else "success", "is_error": bool(error),
               "num_turns": self.calls + 1, "result": error or self.text}
        if tokens:
            out["usage"] = _usage(*tokens)
            out["total_cost_usd"] = cost(self.model, *tokens)
        return out


class Claude(Translator):
    def feed(self, ev: dict) -> list[dict]:
        return [ev]


# The command inside codex's `zsh -lc '…'` wrapper.
_SHELL = re.compile(r"""^\S*(?:zsh|bash|sh)\s+-\w*c\s+(['"])(.*)\1\s*$""", re.S)


class Codex(Translator):
    def feed(self, ev: dict) -> list[dict]:
        kind = ev.get("type")
        if kind == "thread.started":
            return [self.init()]
        if kind in ("item.started", "item.completed"):
            return self.item(ev.get("item") or {}, kind == "item.completed")
        if kind == "turn.completed":
            u = ev.get("usage") or {}
            read, write = int(u.get("cached_input_tokens") or 0), int(u.get("cache_write_input_tokens") or 0)
            fresh = int(u.get("input_tokens") or 0) - read - write
            return [self.result((fresh, read, write, int(u.get("output_tokens") or 0)))]
        if kind == "turn.failed":
            return [self.result(None, json.dumps(ev.get("error") or ev)[:300])]
        return []

    def item(self, it: dict, done: bool) -> list[dict]:
        kind, cid = it.get("type"), str(it.get("id"))
        if kind == "agent_message":
            self.text = it.get("text") or self.text
            return [_said(self.text)] if done else []
        if kind == "command_execution":
            m = _SHELL.match((it.get("command") or "").strip())
            name, inp = "Bash", {"command": m.group(2) if m else it.get("command") or ""}
            text, bad = it.get("aggregated_output") or "", bool(it.get("exit_code"))
        elif kind == "mcp_tool_call":
            name, inp = f"mcp__{it.get('server')}__{it.get('tool')}", it.get("arguments") or {}
            res = it.get("result") or {}
            text = "\n".join(c.get("text", "") for c in res.get("content") or [] if isinstance(c, dict))
            bad = bool(it.get("error")) or it.get("status") == "failed"
            text = text or json.dumps(it.get("error") or "")
        elif kind == "file_change":
            paths = [c.get("path") for c in it.get("changes") or [] if isinstance(c, dict)]
            name, inp, text, bad = "Edit", {"file_path": (paths or [""])[0], "files": paths}, "", it.get("status") == "failed"
        else:
            return []  # tool_call wraps the calls above; reasoning and to-do lists are not calls
        out = self.begin(cid, name, inp)
        return out + [_answer(cid, text, bad)] if done else out


# agy's tools under the names the measures know.
_AGY = {"run_command": "Bash", "grep_search": "Grep", "find_by_name": "Glob", "view_file": "Read", "read_file": "Read",
        "edit_file": "Edit", "replace_file_content": "Edit", "multi_replace_file_content": "Edit", "write_to_file": "Write"}


class Agy(Translator):
    def __init__(self, model: str, version: str = ""):
        super().__init__(model, version)
        self.sum = [0, 0, 0, 0]

    def feed(self, ev: dict) -> list[dict]:
        if ev.get("event") == "init":
            return [self.init()]
        if ev.get("event") == "result":
            r = ev.get("result") or {}
            self.text = r.get("response") or self.text
            bad = "" if r.get("status") == "SUCCESS" else str(r.get("error") or r.get("status"))[:300]
            return [self.result(self.tokens(r.get("usage")) or tuple(self.sum), bad)]
        step = ev.get("step_update") or {}
        done, kind, cid = step.get("state") in ("DONE", "ERROR"), step.get("step_type"), f"step_{step.get('step_index')}"
        if kind == "agent_response":
            t = self.tokens(step.get("usage"))
            if not done or not t:
                return []
            self.sum = [a + b for a, b in zip(self.sum, t)]
            return [_said("", _usage(*t))]
        if kind != "tool":
            return []
        info = step.get("tool_info") or {}
        p = info.get("parameters") or {}
        name = step.get("tool_name") or "?"
        if name == "call_mcp_tool":
            name, inp = f"mcp__{p.get('ServerName')}__{p.get('ToolName')}", p.get("Arguments") or {}
            if isinstance(inp, str):
                inp = json.loads(inp or "{}")
        elif name == "run_command":
            name, inp = "Bash", {"command": p.get("CommandLine") or ""}
        elif name == "grep_search":
            name, inp = "Grep", {**p, "pattern": p.get("Query") or ""}
        else:
            name, inp = _AGY.get(name, name), p
        out = self.begin(cid, name, inp)
        return out + [_answer(cid, str(info.get("output") or ""), step.get("state") == "ERROR")] if done else out

    @staticmethod
    def tokens(u: dict | None) -> tuple[int, int, int, int] | None:
        # input_tokens is what the cache did not serve; output_tokens holds the thinking.
        return u and (int(u.get("input_tokens") or 0), int(u.get("cache_read_tokens") or 0), 0, int(u.get("output_tokens") or 0)) or None


def translator(model: str, version: str = "") -> Translator:
    return {"claude": Claude, "codex": Codex, "agy": Agy}[AGENT_OF.get(model, "claude")](model, version)


def selftest() -> None:
    """The translations over events recorded from codex 0.179.0 and agy 1.6.2 (2026-12-22)."""
    c = Codex("gpt-6.3-astra")
    evs = [x for e in [
        {"type": "thread.started"},
        {"type": "item.started", "item": {"id": "1", "type": "tool_call", "tool": "exec"}},
        {"type": "item.started", "item": {"id": "2", "type": "command_execution", "command": "/usr/bin/zsh -lc 'grep -n Foo a.go'"}},
        {"type": "item.completed", "item": {"id": "2", "type": "command_execution", "command": "/usr/bin/zsh -lc 'grep -n Foo a.go'", "aggregated_output": "2:x", "exit_code": 0}},
        {"type": "item.completed", "item": {"id": "3", "type": "agent_message", "text": "DONE."}},
        {"type": "turn.completed", "usage": {"input_tokens": 23325, "cached_input_tokens": 21075, "cache_write_input_tokens": 0, "output_tokens": 65}},
    ] for x in c.feed(e)]
    assert [e["type"] for e in evs] == ["system", "assistant", "user", "assistant", "result"], evs
    assert evs[1]["message"]["content"][0]["input"] == {"command": "grep -n Foo a.go"}
    assert evs[-1]["num_turns"] == 2 and evs[-1]["result"] == "DONE." and evs[-1]["usage"]["input_tokens"] == 2250
    assert abs(evs[-1]["total_cost_usd"] - (2250 * 8 + 21075 * 0.4 + 65 * 40) / 1e6) < 1e-12
    a = Agy("gemini-4-neon-medium")
    call = {"step_index": 4, "step_type": "tool", "tool_name": "call_mcp_tool",
            "tool_info": {"parameters": {"Arguments": {"address": "A.b"}, "ServerName": "jk", "ToolName": "usages"}, "output": "2 uses"}}
    evs = [x for e in [
        {"event": "init", "init": {}},
        {"event": "step_update", "step_update": {"step_index": 1, "state": "DONE", "step_type": "agent_response", "usage": {"input_tokens": 10, "output_tokens": 3, "cache_read_tokens": 5}}},
        {"event": "step_update", "step_update": {**call, "state": "ACTIVE"}},
        {"event": "step_update", "step_update": {**call, "state": "DONE"}},
        {"event": "result", "result": {"status": "SUCCESS", "response": "DONE.", "usage": {"input_tokens": 10, "output_tokens": 3, "cache_read_tokens": 5}}},
    ] for x in a.feed(e)]
    assert [e["type"] for e in evs] == ["system", "assistant", "assistant", "user", "result"], evs
    assert evs[2]["message"]["content"][0]["name"] == "mcp__jk__usages" and evs[-1]["num_turns"] == 2
    assert "CLAUDE_CONFIG_DIR" not in clean({"CLAUDE_CONFIG_DIR": "x", "PATH": "y"})


if __name__ == "__main__":
    selftest()
    print("agents.py: ok")
