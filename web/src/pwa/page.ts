/**
 * Whether the daemon serves another page than this one: its page names a script or a stylesheet that
 * this page was not made of. The names carry a hash of what is in them, so this holds for a build of
 * the same version too, and for a page that came out of the worker's cache while no daemon ran. A
 * daemon that has no page to give, or does not answer, replaces nothing.
 */
export async function isPageReplaced(): Promise<boolean> {
  const answer = await fetch('/', { cache: 'no-store' }).catch(() => undefined);
  if (!answer?.ok) return false;
  const page = new DOMParser().parseFromString(await answer.text(), 'text/html');
  const files = (doc: Document) => [...doc.querySelectorAll('script[src^="/assets/"], link[href^="/assets/"]')].map((e) => e.getAttribute('src') ?? e.getAttribute('href'));
  const own = files(document);
  return files(page).some((file) => !own.includes(file));
}

/**
 * Installs the worker that keeps the page's own files (worker.ts). There are none over plain HTTP
 * from another machine; the page does without.
 */
export function installWorker(): void {
  if (!('serviceWorker' in navigator)) return;
  // 'none': a browser's cache never stands between an updated daemon and its worker.
  navigator.serviceWorker.register('/sw.js', { updateViaCache: 'none' }).catch((e: unknown) => {
    console.info('The page is not kept for when no daemon runs:', e);
  });
}
