/** What a file can be drawn as, beside its text. */
export type PreviewKind = 'markdown' | 'diagram';

const KINDS: Record<string, PreviewKind> = { md: 'markdown', markdown: 'markdown', mmd: 'diagram', mermaid: 'diagram' };

/**
 * What a file can be drawn as, by its name; undefined for one that shows as text alone. AsciiDoc and
 * Graphviz are among those: their renderers would add 1.5 MB each to every jk, and Graphviz's is
 * WebAssembly, which the page's policy runs none of.
 */
export function previewOf(path: string): PreviewKind | undefined {
  const extension = /\.([^./]+)$/.exec(path)?.[1]?.toLowerCase() ?? '';
  return Object.hasOwn(KINDS, extension) ? KINDS[extension] : undefined;
}
