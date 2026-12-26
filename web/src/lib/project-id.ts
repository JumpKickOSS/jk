/**
 * A short stable id for a workspace's path: the `<id>` of `#project/<id>`. The daemon names a
 * workspace by its path; a route wants one segment, and a bookmarked one has to stay good.
 */
export function projectId(workspace: string): string {
  // FNV-1a, 64 bits in two halves: plenty for one person's checkouts.
  let h1 = 0x811c9dc5;
  let h2 = 0x01000193;
  for (let i = 0; i < workspace.length; i++) {
    const c = workspace.charCodeAt(i);
    h1 = Math.imul(h1 ^ c, 0x01000193) >>> 0;
    h2 = Math.imul(h2 ^ c, 0x811c9dc5) >>> 0;
  }
  return (h1.toString(16).padStart(8, '0') + h2.toString(16).padStart(8, '0')).slice(0, 12);
}
