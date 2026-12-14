// label is how an event is shown: its kind, then its id.
export function label(kind: string, id: number): string {
  return `${kind}#${id}`;
}
