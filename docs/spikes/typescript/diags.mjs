import { createRequire } from "node:module"; import path from "node:path";
const [tsdir, cfg] = process.argv.slice(2); const ts = createRequire(path.join(tsdir, "x.js"))("typescript");
const p = ts.getParsedCommandLineOfConfigFile(path.resolve(cfg), {}, { ...ts.sys, onUnRecoverableConfigFileDiagnostic: () => {} });
const prog = ts.createProgram({ rootNames: p.fileNames, options: p.options, projectReferences: p.projectReferences });
const c = new Map(); let n = 0;
for (const d of ts.getPreEmitDiagnostics(prog)) { n++; const k = `TS${d.code} ${ts.flattenDiagnosticMessageText(d.messageText, " ").slice(0, 70)}`; c.set(k, (c.get(k) ?? 0) + 1); }
console.log("files", p.fileNames.length, "diags", n); [...c].sort((a, b) => b[1] - a[1]).slice(0, 8).forEach(([k, v]) => console.log(v, k));
