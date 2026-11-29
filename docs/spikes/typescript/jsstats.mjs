// binding rates of a JS project's facts: identifiers and property accesses, bound in-repo / to libraries / unbound
import fs from "node:fs";
const c = { refs: 0, refInRepo: 0, refExt: 0, unbound: 0, pa: 0, paInRepo: 0, paExt: 0, paUnbound: 0 };
for (const l of fs.readFileSync(process.argv[2], "utf8").split("\n")) {
  if (!l) continue; const x = JSON.parse(l); if (x.k !== "r" && x.k !== "u") continue;
  const inRepo = x.k === "r" && x.to.some(t => !t.startsWith("ext:")), ext = x.k === "r" && !inRepo;
  c.refs++; if (inRepo) c.refInRepo++; else if (ext) c.refExt++; else c.unbound++;
  if (x.pa) { c.pa++; if (inRepo) c.paInRepo++; else if (ext) c.paExt++; else c.paUnbound++; }
}
c.boundPct = +(100 * (c.refInRepo + c.refExt) / c.refs).toFixed(1); c.paBoundPct = +(100 * (c.paInRepo + c.paExt) / Math.max(c.pa, 1)).toFixed(1);
console.log(JSON.stringify(c));
