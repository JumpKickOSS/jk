// classify LSP definition answers against the compiler's: exact, contains (superset), differs, empty; per top dir
import fs from "node:fs";
const res = {};
for (const l of fs.readFileSync(process.argv[2], "utf8").split("\n")) {
  if (!l) continue; const x = JSON.parse(l);
  const wi = x.want.filter(w => !w.startsWith("ext:")), gi = x.got.filter(w => !w.startsWith("ext:"));
  const dir = /(^|\/)(test|tests|__tests__)\/|\.spec\.|\.test\./.test(x.at) ? "tests" : "sources";
  const r = res[dir] ??= { n: 0, exact: 0, contains: 0, differs: 0, empty: 0, extOnly: 0 };
  r.n++;
  if (!x.got.length) r.empty++;
  else if (!wi.length && !gi.length) r.extOnly++;
  else if (wi.join("|") === gi.join("|")) r.exact++;
  else if (wi.length && wi.every(w => gi.includes(w))) r.contains++;
  else r.differs++;
}
for (const r of Object.values(res)) r.exactOrContainsPct = +(100 * (r.exact + r.contains + r.extOnly) / r.n).toFixed(1);
console.log(JSON.stringify(res));
