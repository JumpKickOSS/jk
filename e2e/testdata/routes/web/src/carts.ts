// The shop's carts, from the Java service.
const base = process.env.SHOP_API_URL ?? "";

export async function cart(id: string): Promise<string> {
  const res = await fetch(`${base}/shop/carts/${id}`);
  return res.text();
}

export async function newCart(): Promise<string> {
  const res = await fetch(base + "/shop/carts", { method: "POST" });
  return res.text();
}
