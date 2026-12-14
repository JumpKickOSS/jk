// The items API, in the UI's own types.
import type { ApiClient } from "./api.ts";

export interface Item {
  sku: string;
  onHand: number;
}

export class ItemsApi {
  constructor(private readonly api: ApiClient) {}

  list(): Promise<Item[]> {
    return this.api.get<Item[]>("/items");
  }

  show(sku: string): Promise<Item> {
    return this.api.get<Item>(`/items/${encodeURIComponent(sku)}`);
  }

  reserve(sku: string): Promise<void> {
    return this.api.post<void>(`/items/${encodeURIComponent(sku)}/reserve`);
  }
}
