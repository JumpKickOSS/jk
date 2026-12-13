// The orders API, in the storefront's own types.
import type { HttpClient } from "./http.ts";

export type OrderStatus = "open" | "cancelled";

export interface LineItem {
  sku: string;
  qty: number;
  unitCents: number;
}

export interface Order {
  id: string;
  customer: string;
  items: LineItem[];
  status: OrderStatus;
  totalCents: number;
  currency: string;
  createdAt: Date;
  cancelledAt?: Date;
}

interface ItemDTO {
  sku: string;
  qty: number;
  unit_cents: number;
}

interface OrderDTO {
  id: string;
  customer: string;
  items: ItemDTO[];
  status: OrderStatus;
  total_cents: number;
  currency: string;
  created_at: string;
  cancelled_at?: string;
}

export function fromDTO(dto: OrderDTO): Order {
  return {
    id: dto.id,
    customer: dto.customer,
    items: dto.items.map((it) => ({ sku: it.sku, qty: it.qty, unitCents: it.unit_cents })),
    status: dto.status,
    totalCents: dto.total_cents,
    currency: dto.currency,
    createdAt: new Date(dto.created_at),
    cancelledAt: dto.cancelled_at === undefined ? undefined : new Date(dto.cancelled_at),
  };
}

export class OrdersApi {
  private readonly http: HttpClient;

  constructor(http: HttpClient) {
    this.http = http;
  }

  async health(): Promise<boolean> {
    const res = await this.http.get<{ status: string }>("/health");
    return res.status === "ok";
  }

  async list(): Promise<Order[]> {
    return (await this.http.get<OrderDTO[]>("/v2/orders")).map(fromDTO);
  }

  async get(id: string): Promise<Order> {
    return fromDTO(await this.http.get<OrderDTO>(`/v2/orders/${encodeURIComponent(id)}`));
  }

  async create(customer: string, items: LineItem[]): Promise<Order> {
    const body = { customer, items: items.map((it) => ({ sku: it.sku, qty: it.qty, unit_cents: it.unitCents })) };
    return fromDTO(await this.http.post<OrderDTO>("/v2/orders", body));
  }

  async cancel(id: string): Promise<Order> {
    return fromDTO(await this.http.post<OrderDTO>(`/v2/orders/${encodeURIComponent(id)}/cancel`));
  }
}
