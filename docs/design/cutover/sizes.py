import sys, os, subprocess, collections
root = sys.argv[1]; mods = sys.argv[2:]
files = subprocess.run(["git","-C",root,"ls-files","-z"],capture_output=True,check=True).stdout.decode().split("\0")
def kind(rel):
    p = rel.split("/")
    if p[0] != "src": return "module-root"
    if len(p) < 2: return "other"
    return {"main":"main","test":"test","e2e":"test","integration":"test","fixtures":"fixtures","guard":"guard"}.get(p[1], "other:"+p[1])
tot = collections.defaultdict(lambda:[0,0,0,0,0])
print("| module | main files | main lines | main bytes | main .java files/lines | test files | test lines | test bytes | fixtures+guard files/lines |")
print("|---|---|---|---|---|---|---|---|---|")
for m in mods:
    s = collections.defaultdict(lambda:[0,0,0,0,0])
    for f in files:
        if not f.startswith(m+"/"): continue
        rel = f[len(m)+1:]
        if any(f.startswith(o+"/") and o != m and len(o) > len(m) for o in mods): continue
        k = kind(rel); fp = os.path.join(root,f)
        if not os.path.isfile(fp): continue
        data = open(fp,"rb").read(); ln = data.count(b"\n")
        e = s[k]; e[0]+=1; e[1]+=ln; e[2]+=len(data)
        if f.endswith(".java"): e[3]+=1; e[4]+=ln
    for k,v in s.items():
        t = tot[k]
        for i in range(5): t[i]+=v[i]
    mn=s["main"]; ts=s["test"]; fx=[s["fixtures"][i]+s["guard"][i] for i in range(5)]
    oth = {k:v[0] for k,v in s.items() if k.startswith("other")}
    print(f"| {m} | {mn[0]} | {mn[1]} | {mn[2]} | {mn[3]}/{mn[4]} | {ts[0]} | {ts[1]} | {ts[2]} | {fx[0]}/{fx[1]} |" + (f" {oth}" if oth else ""))
for k,v in sorted(tot.items()):
    print(f"TOTAL {k}: files={v[0]} lines={v[1]} bytes={v[2]} java={v[3]}/{v[4]}")
