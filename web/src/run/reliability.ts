/** The colour of a pass rate. */
export function reliabilityColor(percent: number | undefined): string {
  if (percent === undefined) return 'text-muted';
  if (percent >= 90) return 'text-ok';
  return percent >= 70 ? 'text-warn' : 'text-error';
}
