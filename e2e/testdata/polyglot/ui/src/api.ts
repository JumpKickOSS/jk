// A small JSON client for the inventory API.
import type { Settings } from "./settings.ts";

const API_PREFIX = "/api";

export type Fetch = typeof fetch;

export class ApiClient {
  private readonly base: string;
  private readonly fetchImpl: Fetch;

  constructor(settings: Settings, fetchImpl: Fetch = fetch) {
    this.base = settings.apiUrl + API_PREFIX;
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
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    if (!res.ok) {
      throw new Error(`${method} ${path}: ${res.status}`);
    }
    return (await res.json()) as T;
  }
}
