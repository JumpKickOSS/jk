export class Money {
  constructor(readonly cents: number) {}
}

export function format(m: Money): string {
  return `${m.cents}`;
}
