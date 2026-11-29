// Compare fact files from the prototypes position by position.
// usage: node compare.mjs name1=file1.jsonl name2=file2.jsonl ...  (first is the reference)
import fs from "node:fs";
const sets = process.argv.slice(2).map(a => { const [n, f] = a.split("="); return [n, f]; });
const internal = l => !l.startsWith("ext:") && l !== "?";
function load(f) {
  const refs = new Map(), over = new Map(), impl = new Set(), ext = new Set();
  const fd = fs.openSync(f, "r"); const chunk = Buffer.alloc(1 << 24); let rest = ""; let nread;
  const lines = function* () { while ((nread = fs.readSync(fd, chunk, 0, chunk.length)) > 0) { const parts = (rest + chunk.toString("utf8", 0, nread)).split("\n"); rest = parts.pop(); yield* parts; } if (rest) yield rest; };
  for (const line of lines()) {
    if (!line) continue;
    const x = JSON.parse(line);
    if (x.k === "r" || x.k === "d") refs.set(x.at, { nd: x.ndefs, to: [...new Set(x.to.filter(internal))].sort(), any: x.to.length > 0, isDef: x.k === "d", n: x.n, sym: x.sym });
    else if (x.k === "o") over.set(x.at, x.to);
    else if (x.k === "impl" || x.k === "ext") for (const t of x.to) if (internal(t)) (x.k === "impl" ? impl : ext).add(x.at + ">" + t);
  }
  return { refs, over, impl, ext };
}
const data = sets.map(([n, f]) => [n, load(f)]);
const [refName, ref] = data[0];
const res = {};
for (const [name, d] of data) {
  const r = { positions: d.refs.size, internalBound: [...d.refs.values()].filter(v => v.to.length).length, overloads: d.over.size, implEdges: d.impl.size, extEdges: d.ext.size };
  if (name !== refName) {
    let defsBoth = 0, both = 0, agree = 0, onlyRef = 0, onlyThis = 0, superset = 0, subset = 0; const samples = [];
    for (const [at, v] of ref.refs) {
      const w = d.refs.get(at);
      if (v.isDef || (w && w.isDef)) { if (w && v.isDef && w.isDef) defsBoth++; continue; }
      if (!v.to.length && !(w && w.to.length)) continue;
      if (!w || !w.to.length) { onlyRef++; if (samples.length < 6 && Math.random() < 0.01) samples.push(["missing", at, v.n, v.to.slice(0, 2)]); continue; }
      if (!v.to.length) { onlyThis++; continue; }
      both++;
      const a = v.to.join("|"), b = w.to.join("|");
      if (a === b) agree++;
      else if (v.to.every(x => w.to.includes(x))) superset++;
      else if (w.to.every(x => v.to.includes(x))) subset++;
      else if (samples.length < 12 && Math.random() < 0.05) samples.push(["differ", at, v.n, v.to.slice(0, 2), w.to.slice(0, 2)]);
    }
    for (const [at, w] of d.refs) if (w.to.length && !w.isDef && !ref.refs.has(at)) onlyThis++;
    r.vsRef = { refsBoth: both, agree, agreePct: +(100 * agree / Math.max(both, 1)).toFixed(2), containsRefPct: +(100 * (agree + superset) / Math.max(both, 1)).toFixed(2), defsBoth, thisHasMore: superset, thisHasFewer: subset, onlyInRef: onlyRef, onlyInThis: onlyThis, samples };
    let oa = 0, ob = 0; for (const [at, to] of ref.over) { if (d.over.has(at)) { ob++; if (d.over.get(at) === to) oa++; } }
    if (d.over.size) r.vsRef.overloadsSame = `${oa}/${ob} of ${ref.over.size}`;
    // overloads as SCIP sees them: the reference's target list at the call position
    if (!d.over.size) { let one = 0, many = 0, exact = 0, none = 0; for (const [at, to] of ref.over) { const w = d.refs.get(at); if (!w || !w.to.length) { none++; continue; } if (w.to.length === 1) { one++; if (w.to[0] === to) exact++; } else many++; } r.vsRef.overloadCalls = { singleTarget: one, singleIsResolvedOverload: exact, allOverloads: many, missing: none }; }
    const inter = [...ref.impl].filter(e => d.impl.has(e)).length;
    r.vsRef.implSame = `${inter} of ref ${ref.impl.size}, this ${d.impl.size}`;
  }
  res[name] = r;
}
console.log(JSON.stringify(res, null, 1));
