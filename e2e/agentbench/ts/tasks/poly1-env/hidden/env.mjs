// The web client's settings read SHOP_HTTP_TIMEOUT_MS and not the old name: node env.mjs <web/src dir>
import { pathToFileURL } from "node:url";
import path from "node:path";
import assert from "node:assert/strict";

const { loadConfig } = await import(pathToFileURL(path.join(process.argv[2], "config.ts")).href);
const values = (c) => Object.values(c);
assert.ok(values(loadConfig({ SHOP_HTTP_TIMEOUT_MS: "1234" })).includes(1234), "SHOP_HTTP_TIMEOUT_MS is not read");
assert.ok(!values(loadConfig({ SHOP_REQUEST_TIMEOUT_MS: "77" })).includes(77), "the old name is still read");
assert.throws(() => loadConfig({ SHOP_HTTP_TIMEOUT_MS: "soon" }), /SHOP_HTTP_TIMEOUT_MS/);
console.log("web config: ok");
