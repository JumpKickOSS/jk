// The web client against a running shopd on the new paths: node e2e.mjs <web/src dir> <api url>
import { pathToFileURL } from "node:url";
import path from "node:path";
import assert from "node:assert/strict";

const [src, apiUrl] = process.argv.slice(2);
const load = (f) => import(pathToFileURL(path.join(src, f)).href);
const { HttpClient } = await load("http.ts");
const { OrdersApi } = await load("orders.ts");
const api = new OrdersApi(new HttpClient({ apiUrl, timeoutMs: 3000, currency: "USD" }));
assert.equal(await api.health(), true, "health");
const made = await api.create("ada", [{ sku: "tea", qty: 2, unitCents: 450 }]);
assert.equal(made.totalCents, 900, "create");
assert.equal((await api.get(made.id)).customer, "ada", "get");
assert.ok((await api.list()).some((o) => o.id === made.id), "list");
const c = await api.cancel(made.id);
assert.equal(c.status, "cancelled", "cancel");
console.log("web client: ok");
