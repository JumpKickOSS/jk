// Stands in for Vite, which would need packages.
import fs from "node:fs";
fs.mkdirSync("dist", { recursive: true });
fs.copyFileSync("index.html", "dist/index.html");
