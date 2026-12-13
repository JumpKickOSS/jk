// Lists the orders of a running shopd: node src/main.ts
import { loadConfig } from "./config.ts";
import { HttpClient } from "./http.ts";
import { OrdersApi } from "./orders.ts";
import { formatCents } from "./format.ts";

const config = loadConfig();
const orders = new OrdersApi(new HttpClient(config));
if (!(await orders.health())) {
  throw new Error(`the API at ${config.apiUrl} is not healthy`);
}
for (const o of await orders.list()) {
  console.log(`${o.id}\t${o.customer}\t${o.status}\t${formatCents(o.totalCents, o.currency)}`);
}
