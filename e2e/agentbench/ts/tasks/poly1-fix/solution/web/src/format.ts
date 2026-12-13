// Prices as the storefront shows them.

const SYMBOLS: Record<string, string> = { USD: "$", EUR: "€", GBP: "£" };

export function formatCents(cents: number, currency: string): string {
  const symbol = SYMBOLS[currency];
  const amount = (Math.abs(cents) / 100).toFixed(2);
  const sign = cents < 0 ? "-" : "";
  return symbol === undefined ? `${sign}${amount} ${currency}` : `${sign}${symbol}${amount}`;
}
