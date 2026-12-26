// The daemon's bearer token. `jk web` opens the page with a code in the address's fragment, which a
// browser sends to nobody: `#c=<code>`, good for one sign-in, which the page gives the daemon for the
// token (`signInWith`). A reload of the page's own leaves the token itself there for the page it
// brings: `#t=<token>`, or `?t=<token>` on a route (`#project/<id>?t=<token>`).
// The page takes either out of the address at once and keeps the token in memory alone, so that it
// is in no history, bookmark, storage or request but the header of this daemon's own.

/** A fragment without its token, and the token; undefined when it carries none. */
export function splitToken(fragment: string): { token: string; rest: string } | undefined {
  const bare = /^#t=([\w=-]+)$/.exec(fragment);
  if (bare?.[1]) return { token: bare[1], rest: '' };
  const at = fragment.indexOf('?');
  if (at < 0) return undefined;
  const query = fragment.slice(at + 1).split('&');
  const token = query.map((p) => /^t=([\w=-]+)$/.exec(p)?.[1]).find(Boolean);
  if (!token) return undefined;
  const others = query.filter((p) => !p.startsWith('t='));
  return { token, rest: fragment.slice(0, at) + (others.length > 0 ? `?${others.join('&')}` : '') };
}

/** Takes the token out of the page's address; '' when there is none. */
export function takeToken(): string {
  const found = splitToken(window.location.hash);
  if (!found) return '';
  window.history.replaceState(null, '', window.location.pathname + window.location.search + found.rest);
  return found.token;
}

/** Takes the sign-in code out of the page's address; '' when there is none. */
export function takeCode(): string {
  const code = /^#c=([\w=-]+)$/.exec(window.location.hash)?.[1];
  if (!code) return '';
  window.history.replaceState(null, '', window.location.pathname + window.location.search);
  return code;
}

/** The token for a sign-in code; '' when the code is spent or too old, or nothing answers. */
export async function signInWith(code: string): Promise<string> {
  try {
    const answer = await fetch('/api/signin', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ code }),
      cache: 'no-store',
    });
    if (!answer.ok) return '';
    const { token } = (await answer.json()) as { token?: string };
    return token ?? '';
  } catch {
    return '';
  }
}

/** Puts the token back in the address, for the page that a reload is about to bring to take it. */
export function leaveToken(token: string): void {
  const { pathname, search, hash } = window.location;
  let fragment = `#t=${token}`;
  if (hash.length > 1) fragment = `${hash}${hash.includes('?') ? '&' : '?'}t=${token}`;
  window.history.replaceState(null, '', pathname + search + fragment);
}
