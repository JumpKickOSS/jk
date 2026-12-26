/**
 * The mistakes Solid's development build names in a console call: `[STRICT_READ_UNTRACKED] …`. One
 * is the router's own: it makes the memo behind a route's parameter or query field when that is
 * first read, under the router and not under the reader, which is right for a value all share.
 */
export function solidDiagnostics(args: unknown[]): string[] {
  const text = args.map(String).join(' ');
  if (/^\[RUN_WITH_ANCESTOR_OWNER\] .*\n {2}in [^\n]*<Router>\n/.test(text)) return [];
  return /\[[A-Z]+(?:_[A-Z]+)+\]/.test(text) ? [text] : [];
}
