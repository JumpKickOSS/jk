import { EventEmitter } from "events";
import { format, Money as M } from "./money";
import * as util from "../util";

/** A shopping cart. */
export class Cart extends EventEmitter implements Totalled {
  #secret = 0;
  static count = 0;
  private items: Item[] = [];

  constructor(public readonly owner: string) {
    super();
  }

  add(item: Item): void {
    this.items.push(item);
    this.emit("add", item);
    Cart.count++;
  }

  total(): number {
    let sum = 0;
    for (const it of this.items) {
      sum += it.price;
    }
    return util.round(sum);
  }

  get label(): string {
    return format(new M(this.total()));
  }
}

export interface Totalled {
  total(): number;
}

export interface Item {
  name: string;
  price: number;
}

export type Pair = [Item, Item];

export enum Status {
  Open,
  Closed = "closed",
}

export namespace Carts {
  export function empty(owner: string): Cart {
    return new Cart(owner);
  }
}

export const makeCart = (owner: string): Cart => Carts.empty(owner);

function internal(c: Cart) {
  const n = c.total();
  {
    const n = 2;
    return n;
  }
}

export default function () {
  return internal(makeCart("x"));
}
