#!/usr/bin/env python3
"""Compiler-side truth for a Go question: the functions and methods of a module's main sources that
reach a target through a chain of direct calls, from gopls's call hierarchy (gopls on PATH).

    gotruth.py <module dir> <file.go:line:col of the target's name> [--direct]

Prints one `Type.Method` (a method) or `pkg.Func` (a function; pkg the package name) per line.
Test files are left out, as the Java tasks count main sources only.
"""
import re
import subprocess
import sys
from pathlib import Path

CALLER = re.compile(r"^caller\[\d+\]: ranges .* from/to function (\S+) in (\S+):(\d+):(\d+)-(\d+)$")
FUNC = re.compile(r"^func\s*(?:\(\s*\w*\s*\*?\s*(\w+)(?:\[[^\]]*\])?\s*\)\s*)?(\w+)")


def name_at(path: str, line: int) -> str:
    text = Path(path).read_text().splitlines()
    m = FUNC.match(text[line - 1])
    pkg = next(l.split()[1] for l in text if l.startswith("package "))
    if not m:
        return f"?{path}:{line}"
    recv, fn = m.groups()
    return f"{recv}.{fn}" if recv else f"{pkg}.{fn}"


def callers(root: Path, pos: str) -> list[tuple[str, str]]:
    out = subprocess.run(["gopls", "call_hierarchy", pos], cwd=root, capture_output=True, text=True, timeout=300)
    found = []
    for line in out.stdout.splitlines():
        m = CALLER.match(line)
        if not m:
            continue
        _, path, ln, col, _ = m.groups()
        if path.endswith("_test.go") or not path.startswith(str(root)):
            continue
        found.append((name_at(path, int(ln)), f"{path}:{ln}:{col}"))
    return found


def main() -> int:
    root = Path(sys.argv[1]).resolve()
    direct = "--direct" in sys.argv
    start = sys.argv[2]
    seen: dict[str, str] = {}
    todo = [start if start.startswith("/") else str(root / start)]
    while todo:
        pos = todo.pop()
        for name, where in callers(root, pos):
            if name not in seen:
                seen[name] = where
                if not direct:
                    todo.append(where)
    for n in sorted(seen):
        print(n)
    return 0


if __name__ == "__main__":
    sys.exit(main())
