import { test } from "node:test";
import assert from "node:assert/strict";
import { HttpClient, ApiError, type Fetch } from "../src/http.ts";
import { OrdersApi } from "../src/orders.ts";

const dto = {
  id: "1", customer: "ada", items: [{ sku: "tea", qty: 2, unit_cents: 450 }], status: "open",
  total_cents: 900, currency: "USD", created_at: "2026-01-02T03:04:05Z",
};

function fake(routes: Record<string, [number, unknown]>, seen: string[]): Fetch {
  return (async (input: string | URL | Request, init?: RequestInit) => {
    const key = `${init?.method ?? "GET"} ${String(input)}`;
    seen.push(key);
    const [status, body] = routes[key] ?? [404, { error: "order not found" }];
    return new Response(JSON.stringify(body), { status });
  }) as Fetch;
}

const config = { apiUrl: "http://shop.test", timeoutMs: 1000, currency: "USD" };

test("orders", async () => {
  const seen: string[] = [];
  const api = new OrdersApi(new HttpClient(config, fake({
    "GET http://shop.test/api/health": [200, { status: "ok" }],
    "GET http://shop.test/api/v2/orders": [200, [dto]],
    "GET http://shop.test/api/v2/orders/1": [200, dto],
    "POST http://shop.test/api/v2/orders": [201, dto],
    "POST http://shop.test/api/v2/orders/1/cancel": [200, { ...dto, status: "cancelled", cancelled_at: "2026-01-02T04:00:00Z" }],
  }, seen)));
  assert.equal(await api.health(), true);
  assert.equal((await api.list())[0].totalCents, 900);
  assert.equal((await api.get("1")).items[0].unitCents, 450);
  assert.equal((await api.create("ada", [{ sku: "tea", qty: 2, unitCents: 450 }])).id, "1");
  const cancelled = await api.cancel("1");
  assert.equal(cancelled.status, "cancelled");
  assert.equal(cancelled.cancelledAt?.toISOString(), "2026-01-02T04:00:00.000Z");
  assert.equal(seen.length, 5);
});

test("errors carry the status", async () => {
  const api = new OrdersApi(new HttpClient(config, fake({}, [])));
  await assert.rejects(api.get("9"), (e: unknown) => e instanceof ApiError && e.status === 404);
});
