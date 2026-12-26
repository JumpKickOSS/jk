// Stands in for Nuxt, which would need packages.
import fs from "node:fs";
fs.mkdirSync(".output/server", { recursive: true });
fs.copyFileSync("server.mjs", ".output/server/index.mjs");
