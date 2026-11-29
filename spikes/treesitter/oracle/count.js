// count.js prints the declarations the TypeScript compiler's parser finds,
// one "kind<TAB>name" line each, as the oracle for the TypeScript check.
// Run: TS_LIB=/path/to/node_modules/typescript node count.js file.ts
const ts = require(process.env.TS_LIB || "typescript");
const fs = require("fs");
const file = process.argv[2];
const sf = ts.createSourceFile(file, fs.readFileSync(file, "utf8"), ts.ScriptTarget.Latest, true);
const K = ts.SyntaxKind;
function name(n) { return n.name ? n.name.getText(sf) : ""; }
function visit(n) {
  switch (n.kind) {
    case K.ClassDeclaration: case K.InterfaceDeclaration: case K.EnumDeclaration:
    case K.TypeAliasDeclaration:
      if (n.name) console.log("type\t" + name(n));
      break;
    case K.FunctionDeclaration:
      if (n.name) console.log("method\t" + name(n));
      break;
    case K.MethodDeclaration: case K.MethodSignature: case K.GetAccessor: case K.SetAccessor:
      console.log("method\t" + name(n));
      break;
    case K.Constructor:
      console.log("method\tconstructor");
      break;
  }
  ts.forEachChild(n, visit);
}
visit(sf);
