// Ask a live Node runtime what a module's exports are and where each function was defined:
// the inspector's [[FunctionLocation]] gives script and line, which static facts could not bind.
// usage: node js-origin.cjs <module path> [property path of an object to walk, e.g. response]
const inspector = require("node:inspector"); const path = require("node:path"); const url = require("node:url");
const t0 = performance.now();
const mod = require(path.resolve(process.argv[2]));
const tLoad = performance.now() - t0;
const s = new inspector.Session(); s.connect();
const post = (m, p) => { let r, e; s.post(m, p, (err, res) => { e = err; r = res; }); if (e) throw e; return r; };
post("Debugger.enable"); const scripts = new Map();
s.on("Debugger.scriptParsed", ({ params }) => scripts.set(params.scriptId, params.url));
post("Debugger.disable"); post("Debugger.enable");
globalThis.__jkMod = mod;
const roots = [["(module)", mod], ...Object.entries(mod).filter(([, v]) => v && typeof v === "object").map(([k, v]) => [k, v])];
let n = 0, located = 0; const rows = [];
for (const [rk, obj] of roots) {
  for (const k of Object.getOwnPropertyNames(obj)) {
    let v; try { v = obj[k]; } catch { continue; }
    if (typeof v !== "function") continue; n++;
    globalThis.__jkFn = v;
    const { result } = post("Runtime.evaluate", { expression: "globalThis.__jkFn" });
    const { internalProperties } = post("Runtime.getProperties", { objectId: result.objectId, ownProperties: true });
    const loc = internalProperties?.find(p => p.name === "[[FunctionLocation]]")?.value?.value;
    if (loc) { located++; const f = scripts.get(loc.scriptId) ?? loc.scriptId; rows.push(`${rk}.${k} -> ${f.startsWith("file://") ? path.relative(process.cwd(), url.fileURLToPath(f)) : f}:${loc.lineNumber}`); }
  }
}
console.log(JSON.stringify({ loadMs: Math.round(tLoad), askMs: Math.round(performance.now() - t0 - tLoad), functions: n, located, sample: rows.filter(r => !r.includes("node:")).slice(0, 6) }));
