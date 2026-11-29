// Decode a SCIP index into the facts JSONL shape the compiler prototypes write:
// {k:"r"|"d", at:"file:line:col", to:[definition locations]} and {k:"impl", ...} from relationships.
// usage: node scip2facts.mjs <scipdir> <index.scip> <out.jsonl>
import fs from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
const [scipdir, input, out] = process.argv.slice(2);
const nm = path.join(scipdir, "node_modules");
const { fromBinary } = await import(pathToFileURL(path.join(nm, "@bufbuild/protobuf/dist/esm/index.js")));
const { IndexSchema } = await import(pathToFileURL(path.join(nm, "@scip-code/scip/dist/scip_pb.js")));
const t0 = performance.now();
const idx = fromBinary(IndexSchema, fs.readFileSync(input));
const defs = new Map(); // symbol -> [loc]
const rels = [];
for (const doc of idx.documents) {
  for (const o of doc.occurrences) if (o.symbolRoles & 1) {
    const loc = `${doc.relativePath}:${o.range[0]}:${o.range[1]}`;
    const key = o.symbol.startsWith("local ") ? doc.relativePath + "#" + o.symbol : o.symbol; (defs.get(key) ?? defs.set(key, []).get(key)).push(loc);
  }
  for (const si of doc.symbols) for (const r of si.relationships) if (r.isImplementation) rels.push([si.symbol, r.symbol]);
}
const fd = fs.openSync(out, "w"); let buf = []; const push = l => { buf.push(l); if (buf.length > 20000) { fs.writeSync(fd, buf.join("\n") + "\n"); buf = []; } };
let refs = 0, local = 0, ext = 0;
for (const doc of idx.documents) for (const o of doc.occurrences) {
  const at = `${doc.relativePath}:${o.range[0]}:${o.range[1]}`;
  const isDef = (o.symbolRoles & 1) !== 0;
  const to = defs.get(o.symbol.startsWith("local ") ? doc.relativePath + "#" + o.symbol : o.symbol);
  if (o.symbol.startsWith("local ")) local++;
  if (!to) ext++;
  refs++;
  push(JSON.stringify({ k: isDef ? "d" : "r", at, ndefs: to ? to.length : 0, to: to ? to.slice(0, 64) : ["ext:" + o.symbol.slice(0, 80)] }));
}
for (const [a, b] of rels) push(JSON.stringify({ k: "impl", at: defs.get(a)?.[0] ?? a, to: defs.get(b) ?? ["ext:" + b] }));
fs.writeSync(fd, buf.join("\n") + "\n"); fs.closeSync(fd);
console.log(JSON.stringify({ documents: idx.documents.length, occurrences: refs, localSymbols: local, externalOrUndefined: ext, implementationRels: rels.length, decodeMs: Math.round(performance.now() - t0) }));
