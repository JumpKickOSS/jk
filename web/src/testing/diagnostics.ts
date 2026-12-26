/** The mistakes Solid's development build names in a console call: `[STRICT_READ_UNTRACKED] …`. */
export function solidDiagnostics(args: unknown[]): string[] {
  const text = args.map(String).join(' ');
  return /\[[A-Z]+(?:_[A-Z]+)+\]/.test(text) ? [text] : [];
}
