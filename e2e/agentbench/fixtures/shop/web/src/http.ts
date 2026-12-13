// A small JSON client for the shop API.
import type { WebConfig } from "./config.ts";

const API_PREFIX = "/api";

export class ApiError extends Error {
  readonly status: number;
  constructor(status: number, message: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
  }
}

export type Fetch = typeof fetch;

export class HttpClient {
  private readonly base: string;
  private readonly timeoutMs: number;
  private readonly fetchImpl: Fetch;

  constructor(config: WebConfig, fetchImpl: Fetch = fetch) {
    this.base = config.apiUrl + API_PREFIX;
    this.timeoutMs = config.timeoutMs;
    this.fetchImpl = fetchImpl;
  }

  get<T>(path: string): Promise<T> {
    return this.request<T>("GET", path);
  }

  post<T>(path: string, body?: unknown): Promise<T> {
    return this.request<T>("POST", path, body);
  }

  private async request<T>(method: string, path: string, body?: unknown): Promise<T> {
    const res = await this.fetchImpl(this.base + path, {
      method,
      headers: body === undefined ? {} : { "content-type": "application/json" },
      body: body === undefined ? undefined : JSON.stringify(body),
      signal: AbortSignal.timeout(this.timeoutMs),
    });
    const text = await res.text();
    if (!res.ok) {
      let message = res.statusText;
      try {
        message = (JSON.parse(text) as { error?: string }).error ?? message;
      } catch {
        // not JSON: keep the status text
      }
      throw new ApiError(res.status, `${method} ${path}: ${message}`);
    }
    return JSON.parse(text) as T;
  }
}
