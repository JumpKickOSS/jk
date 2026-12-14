import { createHmac } from "node:crypto";

// sign is a delivery's signature over its timestamp and body.
export function sign(secret: string, at: number, body: string): string {
  return createHmac("sha256", secret).update(`${at}.${body}`).digest("hex");
}

// fresh reports whether a signature made at `at` is within tolerance seconds of now.
export function fresh(at: number, now: number, tolerance: number): boolean {
  return Math.abs(now - at) <= tolerance;
}
