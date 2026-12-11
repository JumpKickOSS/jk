// The shop's orders, from the API.
const base = process.env.SHOP_API_URL ?? "";

export async function order(id: string): Promise<string> {
  const res = await fetch(`${base}/api/orders/${id}`);
  return res.text();
}

export async function placeOrder(body: string): Promise<number> {
  const res = await fetch(base + "/api/orders", { method: "POST", body });
  return res.status;
}
