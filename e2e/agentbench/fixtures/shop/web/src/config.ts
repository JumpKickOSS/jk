// The storefront's settings, from the environment.

export interface WebConfig {
  apiUrl: string;
  timeoutMs: number;
  currency: string;
}

export function loadConfig(env: NodeJS.ProcessEnv = process.env): WebConfig {
  const timeout = env.SHOP_REQUEST_TIMEOUT_MS ?? "5000";
  const timeoutMs = Number(timeout);
  if (!Number.isInteger(timeoutMs) || timeoutMs <= 0) {
    throw new Error(`SHOP_REQUEST_TIMEOUT_MS: ${JSON.stringify(timeout)} is not a positive number of milliseconds`);
  }
  return {
    apiUrl: (env.SHOP_API_URL ?? "http://localhost:8080").replace(/\/+$/, ""),
    timeoutMs,
    currency: env.SHOP_CURRENCY ?? "USD",
  };
}
