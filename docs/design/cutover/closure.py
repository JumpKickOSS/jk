import sys, os, tomllib, json
root = sys.argv[1]
top = tomllib.load(open(os.path.join(root, "jk.toml"), "rb"))
mods = top["workspace"]["modules"]
byname = {}; info = {}
for m in mods:
    d = tomllib.load(open(os.path.join(root, m, "jk.toml"), "rb"))
    byname[d["name"]] = m
    def ws(tbl):
        out = []
        for k, v in (d.get(tbl) or {}).items():
            if isinstance(v, dict) and v.get("workspace"): out.append(k)
        return out
    main = ws("dependencies") + ws("provided-dependencies") + ws("processor-dependencies") + ws("runtime-dependencies") + ws("api-dependencies")
    test = ws("test-dependencies")
    other = [t for t in d if t.endswith("dependencies") and t not in ("dependencies","provided-dependencies","processor-dependencies","test-dependencies","runtime-dependencies","api-dependencies")]
    info[m] = dict(main=main, test=test, other=other)
def closure(starts, with_test):
    seen = []; stack = list(starts)
    while stack:
        m = stack.pop()
        if m in seen: continue
        seen.append(m)
        deps = info[m]["main"] + (info[m]["test"] if with_test else [])
        for n in deps:
            stack.append(byname[n])
    return seen
starts = sys.argv[2:]
print(json.dumps(dict(main=sorted(closure(starts, False)), withtest=sorted(closure(starts, True)), info={m: info[m] for m in closure(starts, True)}), indent=1))
