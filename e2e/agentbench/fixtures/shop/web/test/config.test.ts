import { test } from "node:test";
import assert from "node:assert/strict";
import { loadConfig } from "../src/config.ts";

test("defaults", () => {
  assert.deepEqual(loadConfig({}), { apiUrl: "http://localhost:8080", timeoutMs: 5000, currency: "USD" });
});

test("from the environment", () => {
  assert.deepEqual(
    loadConfig({ SHOP_API_URL: "http://api:8080/", SHOP_REQUEST_TIMEOUT_MS: "250", SHOP_CURRENCY: "EUR" }),
    { apiUrl: "http://api:8080", timeoutMs: 250, currency: "EUR" },
  );
  assert.throws(() => loadConfig({ SHOP_REQUEST_TIMEOUT_MS: "soon" }), /SHOP_REQUEST_TIMEOUT_MS/);
});
