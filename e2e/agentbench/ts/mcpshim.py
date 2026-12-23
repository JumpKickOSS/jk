#!/usr/bin/env python3
"""mcpshim.py [--upfront none|core|all] [--instructions TEXT] -- CMD...: an MCP stdio server (CMD) with
what an arm changes in what the host reads and nothing else: which tools' rows ask Claude Code to load
them upfront (_meta anthropic/alwaysLoad), and initialize's instructions. Newline-delimited JSON-RPC
both ways; every other message passes unchanged."""
import argparse
import json
import subprocess
import sys
import threading

KEY = "anthropic/alwaysLoad"
CORE = ("build", "usages", "rename", "signature")


def edit(method: str | None, result: dict, upfront: str | None, instructions: str | None) -> dict:
    if method == "initialize" and instructions:
        return {**result, "instructions": instructions}
    if method == "tools/list" and upfront:
        rows = []
        for t in result.get("tools") or []:
            meta = {k: v for k, v in (t.get("_meta") or {}).items() if k != KEY}
            if upfront == "all" or upfront == "core" and t["name"] in CORE:
                meta[KEY] = True
            rows.append({**{k: v for k, v in t.items() if k != "_meta"}, **({"_meta": meta} if meta else {})})
        return {**result, "tools": rows}
    return result


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--upfront", choices=["none", "core", "all"])
    ap.add_argument("--instructions")
    ap.add_argument("cmd", nargs=argparse.REMAINDER)
    ns = ap.parse_args()
    p = subprocess.Popen(ns.cmd[1:] if ns.cmd[:1] == ["--"] else ns.cmd, stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True, bufsize=1)
    pending: dict = {}
    lock = threading.Lock()

    def upstream() -> None:
        for line in sys.stdin:
            try:
                m = json.loads(line)
                if "id" in m and "method" in m:
                    with lock:
                        pending[m["id"]] = m["method"]
            except json.JSONDecodeError:
                pass
            p.stdin.write(line)
            p.stdin.flush()
        p.stdin.close()

    threading.Thread(target=upstream, daemon=True).start()
    for line in p.stdout:
        try:
            m = json.loads(line)
            with lock:
                method = pending.pop(m["id"], None) if "id" in m and "method" not in m else None
            if method in ("initialize", "tools/list") and isinstance(m.get("result"), dict):
                m["result"] = edit(method, m["result"], ns.upfront, ns.instructions)
                line = json.dumps(m, ensure_ascii=False) + "\n"
        except json.JSONDecodeError:
            pass
        sys.stdout.write(line)
        sys.stdout.flush()
    return p.wait()


if __name__ == "__main__":
    sys.exit(main())
