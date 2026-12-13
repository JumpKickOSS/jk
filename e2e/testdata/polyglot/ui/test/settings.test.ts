import { settings } from "../src/settings.ts";

const s = settings({ INV_API_URL: "http://x", INV_REQUEST_TIMEOUT_MS: "250" });
if (s.timeoutMs !== 250) {
  throw new Error("INV_REQUEST_TIMEOUT_MS was not read");
}
