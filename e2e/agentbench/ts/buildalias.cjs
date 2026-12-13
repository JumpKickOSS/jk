// What DriverUtils.buildAlias returns over a fixed set of parts and options, run from the
// project's TypeScript sources (each file transpiled as it is required): the behaviour half of the
// ts1-signature check. `node buildalias.cjs <project> old|new` prints one JSON array.
const path = require("node:path");
const Module = require("node:module");
const root = path.resolve(process.argv[2]);
const form = process.argv[3];
const ts = Module.createRequire(path.join(root, "package.json"))("typescript");
const fs = require("node:fs");
require.extensions[".ts"] = (m, filename) => {
  const out = ts.transpileModule(fs.readFileSync(filename, "utf8"), {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022, experimentalDecorators: true,
      esModuleInterop: true },
    fileName: filename,
  });
  m._compile(out.outputText, filename);
};
const { DriverUtils } = require(path.join(root, "src/driver/DriverUtils.ts"));
const cases = [];
for (const maxAliasLength of [undefined, 0, 12, 63]) {
  for (const opts of [undefined, { joiner: "__" }, { shorten: true }, { shorten: true, joiner: "." }]) {
    for (const parts of [["post"], ["post", "author"], ["photoAlbumRelation", "photographerName", "id"],
      ["a_very_long_alias_name_that_will_not_fit", "another_part"]]) {
      const d = { maxAliasLength };
      const r = form === "old" ? DriverUtils.buildAlias(d, opts, ...parts) : DriverUtils.buildAlias(d, parts, opts);
      cases.push(r);
    }
  }
}
console.log(JSON.stringify(cases));
