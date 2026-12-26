/** Whether an address leads to the web. */
export const isWeb = (href: string): boolean => /^https?:\/\//i.test(href);

/**
 * The file of the workspace that a document's address names, from the root: `../img/a.png` in
 * `docs/guide/x.md` is `docs/img/a.png`, and `/a.md` is the root's. Undefined for an address of
 * something else, and for one that climbs out of the workspace.
 */
export function fileOf(address: string, document: string): string | undefined {
  const [path = ''] = address.split(/[?#]/);
  if (!path || path.startsWith('//') || /^[a-z][a-z\d+.-]*:/i.test(path)) return undefined;
  let decoded: string;
  try {
    decoded = decodeURIComponent(path);
  } catch {
    return undefined;
  }
  const at = decoded.startsWith('/') ? [] : document.split('/').slice(0, -1);
  for (const segment of decoded.split('/')) {
    if (segment === '..') {
      if (at.length === 0) return undefined;
      at.pop();
    } else if (segment && segment !== '.') {
      at.push(segment);
    }
  }
  return at.length > 0 ? at.join('/') : undefined;
}
