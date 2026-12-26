/** Escape sequences (colours, cursor moves, links) and the control characters that show as nothing. */
const CONTROL = new RegExp(
  [
    String.raw`\u001b\][^\u0007\u001b]*(?:\u0007|\u001b\\)?`,
    String.raw`\u001b\[[0-?]*[ -/]*[@-~]`,
    String.raw`\u001b[@-_]?`,
    String.raw`[\u0000-\u0008\u000b-\u001f\u007f]`,
  ].join('|'),
  'g',
);

/** A console's line as the text it leaves on a page. */
export const consoleText = (line: string): string => line.replace(CONTROL, '');

/** A line no longer than a browser lays out at once; the rest is counted. */
export function clipped(line: string, max = 5000): string {
  return line.length > max ? `${line.slice(0, max)}… ${(line.length - max).toLocaleString()} more characters` : line;
}
