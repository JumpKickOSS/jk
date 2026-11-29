// SPDX-License-Identifier: Apache-2.0
// The only file that talks HTTP: token bootstrap, fetch wrappers, and the SSE client. Routes and
// gates: internal/httpapi/ROUTES.md in jkd. Job events arrive in jkd's vocabulary and leave here
// in the view's (protocol.js translates); every other frame passes as it came.

import { DASHBOARD, JOB, createAdapter, isJobEvent, statusView } from './protocol.js';
import { EVENT, SSE } from './wire.js';

/**
 * The front-door prefix this page is served under, {@code /engines/<id>} when the machine's front
 * door proxies another engine's dashboard, '' on an engine's own pages. Every API path, the event
 * stream and the per-engine session keys carry it; the token does not, since the browser holds only
 * the front door's.
 */
export const BASE =
  typeof location === 'undefined' ? '' : (location.pathname.match(/^\/engines\/[0-9a-f]{12}(?=\/)/) || [''])[0];

/** {@code path} as this page reaches it: under {@link BASE} for an absolute path. */
export function at(path) {
  return path.startsWith('/') ? BASE + path : path;
}

const TOKEN_KEY = 'jk-http-token';
const EPOCH_KEY = 'jk-engine-epoch' + BASE;
const EPOCH_HEADER = 'X-Jk-Engine-Epoch';
const RELOAD_FLAG = 'jk-epoch-reload' + BASE;

/**
 * Most rows a list the dashboard keeps open for hours holds — sessions, notices, a session's
 * actions, the activity log — newest kept. Past it the oldest are left on the engine.
 */
export const LIST_CAP = 500;

/** {@code rows} with at most {@link LIST_CAP} of its first rows. */
export function capList(rows) {
  return (rows || []).length > LIST_CAP ? rows.slice(0, LIST_CAP) : rows || [];
}

/**
 * On load, adopt a token from the URL fragment — `#t=…` as `jk web` opens it (and prints it at a
 * terminal), or `?t=…` in a route's fragment query as the engine's own alerts carry it
 * (`#decision/<id>?t=…`) — stash it in sessionStorage <em>and</em> localStorage, and scrub it from
 * the address bar, keeping the route. Fragments never leave the browser. localStorage lets a new
 * tab on the same origin load history without re-opening the tokenized URL (sessionStorage alone
 * is per-tab).
 */
export function bootstrapToken() {
  const scrubbed = adoptFragmentToken(location.hash);
  if (scrubbed != null) {
    history.replaceState(null, '', location.pathname + location.search + scrubbed);
    return;
  }
  // Promote a previously stored token into this tab's session when the hash is absent
  // (plain refresh, new tab, bookmarked loopback URL).
  if (!sessionStorage.getItem(TOKEN_KEY)) {
    try {
      const saved = localStorage.getItem(TOKEN_KEY);
      if (saved) sessionStorage.setItem(TOKEN_KEY, saved);
    } catch {
      // private mode / blocked storage — token stays absent; loopback history still works
    }
  }
}

/**
 * Store the token a fragment carries and return the fragment without it (`''` when nothing else
 * was there), or null when the fragment carries no token. Exported for the headless suite.
 */
export function adoptFragmentToken(hash) {
  const h = String(hash || '');
  const bare = /^#t=([A-Za-z0-9_=-]+)$/.exec(h);
  if (bare) {
    storeToken(bare[1]);
    return '';
  }
  const q = h.indexOf('?');
  if (q < 0) return null;
  const params = h.slice(q + 1).split('&');
  const rest = params.filter((p) => !/^t=/.test(p));
  if (rest.length === params.length) return null;
  const token = /^t=([A-Za-z0-9_=-]+)$/.exec(params.find((p) => /^t=/.test(p)) || '');
  if (!token) return null;
  storeToken(token[1]);
  return h.slice(0, q) + (rest.length ? '?' + rest.join('&') : '');
}

function storeToken(value) {
  sessionStorage.setItem(TOKEN_KEY, value);
  try {
    localStorage.setItem(TOKEN_KEY, value);
  } catch {
    // best-effort cross-tab persistence
  }
}

/** Persist a bearer token (URL fragment bootstrap / tests). Scrubs surrounding whitespace. */
export function applyToken(value) {
  const t = (value || '').trim();
  if (!t) return false;
  storeToken(t);
  return true;
}

/**
 * Drop the token the engine just rejected so this tab stops sending it. The copy shared across tabs
 * goes only when it is that same token: after a rotation another tab may already have stored the
 * new one there, and a stale tab's 401 must not delete it.
 */
export function clearToken() {
  const rejected = token();
  sessionStorage.removeItem(TOKEN_KEY);
  try {
    if (localStorage.getItem(TOKEN_KEY) === rejected) localStorage.removeItem(TOKEN_KEY);
  } catch {
    // private mode
  }
}

export function token() {
  return sessionStorage.getItem(TOKEN_KEY) || (() => {
    try {
      return localStorage.getItem(TOKEN_KEY);
    } catch {
      return null;
    }
  })();
}

export function loopback() {
  return ['127.0.0.1', 'localhost', '[::1]', '::1'].includes(location.hostname);
}

const ENGINE_KEY = 'jk-engine-id' + BASE;

/** The engine this tab has been showing, {@code {id, label}}, or null before its first status. */
export function shownEngine() {
  try {
    return JSON.parse(sessionStorage.getItem(ENGINE_KEY) || 'null');
  } catch {
    return null;
  }
}

/**
 * Latch the engine a status payload names. Returns {@code 'other'} when this tab was showing a
 * different engine: another engine answers on this address, and the tab must not render its builds.
 */
export function noteEngineIdentity(status) {
  const id = status && status.identity;
  if (!id || !id.id) return 'none';
  const prev = shownEngine();
  if (prev && prev.id !== id.id) return 'other';
  sessionStorage.setItem(ENGINE_KEY, JSON.stringify({ id: id.id, label: id.label || '' }));
  return 'ok';
}

/** Forget the engine this tab showed, so the next status latches whichever answers. */
export function forgetShownEngine() {
  sessionStorage.removeItem(ENGINE_KEY);
}

/** Which engine answers on this address, read without a token; null when none answers. */
export async function identityHere() {
  try {
    const r = await fetch(at('/api/identity'), { cache: 'no-store' });
    return r.ok ? await r.json() : null;
  } catch {
    return null;
  }
}

/** Latched process generation for fail-closed API calls. */
export function engineEpoch() {
  return sessionStorage.getItem(EPOCH_KEY) || null;
}

/**
 * Latch {@code engineEpoch} from a status payload. Returns {@code 'mismatch'} when the generation
 * changed (caller should hard-reload), {@code 'ok'} when unchanged or first latch, {@code 'none'}
 * when the payload has no epoch. With {@code fresh} — the page's own bootstrap, before it has read
 * anything — a changed generation is latched and answered {@code 'ok'}: the page holds nothing
 * from the older engine, so a reload could only repeat this load. Reloading there once left a
 * page dead: the loop guard swallowed the reload and the boot gave up without connecting.
 */
export function noteEngineEpoch(statusOrEpoch, { fresh = false } = {}) {
  const next =
    statusOrEpoch == null
      ? null
      : typeof statusOrEpoch === 'string'
        ? statusOrEpoch
        : statusOrEpoch.engineEpoch;
  if (next == null || next === '') return 'none';
  const prev = engineEpoch();
  if (prev == null) {
    sessionStorage.setItem(EPOCH_KEY, next);
    clearReloadLatch();
    return 'ok';
  }
  if (prev !== next) {
    // Latch the new generation before the caller reloads (mirrors handleEpochConflict) so the
    // post-reload hydrate sees a consistent epoch and clears the reload latch in one pass.
    sessionStorage.setItem(EPOCH_KEY, next);
    if (fresh) {
      clearReloadLatch();
      return 'ok';
    }
    return 'mismatch';
  }
  // Epoch-consistent hydrate: the tab and engine agree, so any pending reload latch is stale.
  // Clearing it here keeps the flag purely as an in-flight-reload latch — a genuine restart after
  // this point must hard-refresh on first detection, not be swallowed.
  clearReloadLatch();
  return 'ok';
}

function clearReloadLatch() {
  sessionStorage.removeItem(RELOAD_FLAG);
}

/**
 * A page that booted with no engine answering holds nothing from any engine: the reload that
 * brought it here is over, so the next generation change it sees reloads it rather than being
 * taken for a loop.
 */
export function settleEpochReload() {
  clearReloadLatch();
}

/**
 * Unsaved-work probe. The editor owning a dirty buffer registers a zero-arg function
 * returning truthy while unsaved edits exist; {@link hardRefreshForEpoch} then asks before
 * discarding them instead of silently reloading over the buffer. One guard is enough — the Files
 * pane is the only editable surface.
 */
let dirtyGuard = null;
let epochReloadDeferred = false;

export function registerDirtyGuard(fn) {
  dirtyGuard = fn;
}

export function unregisterDirtyGuard(fn) {
  if (dirtyGuard === fn) dirtyGuard = null;
}

/**
 * The guard owner calls this when its buffer becomes clean (saved elsewhere, discarded, file
 * closed). If an epoch reload was deferred behind the dirty buffer, it proceeds now.
 */
export function releaseDeferredEpochReload() {
  if (!epochReloadDeferred) return;
  epochReloadDeferred = false;
  hardRefreshForEpoch();
}

function hasDirtyBuffer() {
  if (!dirtyGuard) return false;
  try {
    return !!dirtyGuard();
  } catch {
    return false;
  }
}

/**
 * Full shell reload when the engine generation under this tab has changed. Loop-safe. With a
 * dirty editor buffer, asks once before discarding; a declined reload is deferred (background
 * polls stop nagging) until the buffer is clean ({@link releaseDeferredEpochReload}) or the user
 * reloads by hand.
 */
export function hardRefreshForEpoch() {
  if (hasDirtyBuffer()) {
    if (epochReloadDeferred) return;
    const ok =
      typeof window !== 'undefined' && typeof window.confirm === 'function'
        ? window.confirm('The engine restarted and the page must reload. Discard unsaved changes?')
        : true;
    if (!ok) {
      epochReloadDeferred = true;
      return;
    }
  }
  epochReloadDeferred = false;
  if (sessionStorage.getItem(RELOAD_FLAG) === '1') {
    // A reload for this mismatch is already in flight (or the last one failed to resolve it);
    // don't loop. The latch is cleared by the next epoch-consistent hydrate (noteEngineEpoch).
    sessionStorage.removeItem(RELOAD_FLAG);
    return;
  }
  sessionStorage.setItem(RELOAD_FLAG, '1');
  location.reload();
}

/**
 * The /api routes jkd serves (internal/httpapi/ROUTES.md). Calls to any other path, the Java
 * engine's routes this dashboard still has screens for (sessions, activity, notices, the project
 * files pane, the dependency graph, metrics, savings, the new-project wizard, ...), fail at once as
 * {status: 501} without a request, so each screen takes the error path it already had and the
 * browser's console stays quiet. A route jkd gains is one line here.
 */
const SERVED = [
  /^\/api\/identity$/,
  /^\/api\/status$/,
  /^\/api\/jobs(\/|$)/,
  /^\/api\/cancel$/,
  /^\/api\/events(\/|$)/,
  /^\/api\/project$/,
  /^\/api\/history(\/[^/]+(\/details)?)?$/,
  /^\/api\/config$/,
  /^\/api\/toolchains$/,
  /^\/api\/decisions(\/[^/]+)?$/,
];

/**
 * Count more routes as served: the headless suites of screens whose routes jkd does not serve yet
 * (sessions, activity, notices) still drive those screens' logic through them.
 */
export function serveAlso(...patterns) {
  SERVED.push(...patterns);
}

/** Whether jkd serves {@code path} (query ignored). Exported for the headless suite. */
export function served(path) {
  const p = String(path || '').split('?')[0];
  return SERVED.some((r) => r.test(p));
}

/** The rejection a call to a route jkd does not serve gets. */
function notServed(path) {
  return Promise.reject({ status: 501, error: 'not served by this daemon', path });
}

function headers(includeEpoch) {
  const h = {};
  const t = token();
  if (t) h.Authorization = 'Bearer ' + t;
  if (includeEpoch !== false) {
    const ep = engineEpoch();
    if (ep) h[EPOCH_HEADER] = ep;
  }
  return h;
}

function throwHttp(resp, json) {
  const err = { status: resp.status };
  if (json && json.error) err.error = json.error;
  if (json && json.engineEpoch) err.engineEpoch = json.engineEpoch;
  // The whole reply as well: a stale-form 409 carries the new form, a 422 its per-field problems.
  if (json && typeof json === 'object') err.body = json;
  throw err;
}

async function handleEpochConflict(resp) {
  if (resp.status !== 409) return false;
  let json = {};
  try {
    json = await resp.clone().json();
  } catch {
    // not JSON
  }
  if (json.error === 'engine-epoch-mismatch' || json.engineEpoch) {
    if (json.engineEpoch) sessionStorage.setItem(EPOCH_KEY, json.engineEpoch);
    hardRefreshForEpoch();
    return true;
  }
  return false;
}

/**
 * GET an /api path as parsed JSON. Throws {status, error?} on any non-2xx so callers can branch on
 * 401 or show the server's message (the engine puts a human-readable `error` in 4xx bodies).
 * Optional {@code opts.signal} (AbortSignal) cancels the fetch when a lazy panel is closed. {@code opts.bootstrap} skips the epoch header (only for GET /api/status discovery).
 */
export async function get(path, opts = {}) {
  if (!served(path)) return notServed(path);
  const status = path === '/api/status' || path.startsWith('/api/status?');
  const bootstrap = !!opts.bootstrap || status;
  const resp = await fetch(at(path), { headers: headers(!bootstrap), signal: opts.signal });
  if (await handleEpochConflict(resp)) throw { status: 409, error: 'engine-epoch-mismatch' };
  if (!resp.ok) {
    const json = await resp.json().catch(() => ({}));
    throwHttp(resp, json);
  }
  // daemon/status's result, with the process epoch the daemon sends beside it in a header.
  if (status) return statusView(await resp.json(), resp.headers.get(EPOCH_HEADER));
  return resp.json();
}

/** POST a flat object to an /api path; returns parsed JSON, throws {status, error} on non-2xx. */
export async function post(path, body) {
  if (!served(path)) return notServed(path);
  const resp = await fetch(at(path), {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', ...headers(true) },
    body: JSON.stringify(body),
  });
  if (await handleEpochConflict(resp)) throw { status: 409, error: 'engine-epoch-mismatch' };
  const json = await resp.json().catch(() => ({}));
  if (!resp.ok) throwHttp(resp, json);
  return json;
}

/** PUT a flat object to an /api path; returns parsed JSON, throws {status, error} on non-2xx. */
export async function put(path, body) {
  if (!served(path)) return notServed(path);
  const resp = await fetch(at(path), {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json', ...headers(true) },
    body: JSON.stringify(body),
  });
  if (await handleEpochConflict(resp)) throw { status: 409, error: 'engine-epoch-mismatch' };
  const json = await resp.json().catch(() => ({}));
  if (!resp.ok) throwHttp(resp, json);
  return json;
}

/**
 * GET an /api path as a Blob (raw file bytes for image Preview). Throws {status, error?} on
 * non-2xx. Uses the same Authorization / epoch headers as other mutations.
 */
export async function getBlob(path, opts = {}) {
  if (!served(path)) return notServed(path);
  const resp = await fetch(at(path), { headers: headers(true), signal: opts.signal });
  if (await handleEpochConflict(resp)) throw { status: 409, error: 'engine-epoch-mismatch' };
  if (!resp.ok) {
    const json = await resp.json().catch(() => ({}));
    throwHttp(resp, json);
  }
  return resp.blob();
}

/** GET an /api path as plain text (the log tail). Throws {status} on any non-2xx. */
export async function getText(path) {
  if (!served(path)) return notServed(path);
  const resp = await fetch(at(path), { headers: headers(true) });
  if (await handleEpochConflict(resp)) throw { status: 409, error: 'engine-epoch-mismatch' };
  if (!resp.ok) throw { status: resp.status };
  return resp.text();
}

/** DELETE an /api path (a mutation — always token-bearing). Throws {status} on non-2xx. */
export async function del(path) {
  if (!served(path)) return notServed(path);
  const resp = await fetch(at(path), { method: 'DELETE', headers: headers(true) });
  if (await handleEpochConflict(resp)) throw { status: 409, error: 'engine-epoch-mismatch' };
  if (!resp.ok) throw { status: resp.status };
  return resp.json().catch(() => ({}));
}

/**
 * Event types the dashboard listens for (EventSource needs a listener per named event): jkd's job
 * events, which protocol.js translates for fold.js, and the dashboard's own frames (`status` /
 * `cache` update the vitals; the session log and decision frames feed the console).
 */
const EVENT_TYPES = [...new Set([...Object.values(JOB), ...Object.values(DASHBOARD)])];

/** The job-event translator, for the page's life: replayed and live frames share its memory. */
const adapter = createAdapter();

/**
 * Event types that are safe to coalesce to the latest pending frame per request (or globally for
 * chrome). Collapsing these in the browser keeps the main thread free so the progress bar and ETA
 * keep painting while a storm of structural/output frames is still being parsed.
 */
const COALESCE_TYPES = new Set([
  EVENT.workspaceProgress,
  EVENT.progress,
  EVENT.eta,
  EVENT.label,
  EVENT.status,
  SSE.cache,
]);

/**
 * Frames handed over as they arrive, never queued: the engine's presence ping, which the tab
 * answers with its state, and a browser notification to show. Both matter most in a hidden tab,
 * where the drain's timers run late.
 */
const IMMEDIATE_TYPES = new Set([SSE.presence, SSE.notify]);

/**
 * True for an error-typed event that is really an engine frame (`event: error` with a payload),
 * false for EventSource's own data-less error when the connection drops. Exported for the
 * headless suite.
 */
export function isServerFrame(e) {
  return !!e && typeof e.data === 'string';
}

/**
 * The id of the last frame any stream of this tab received. EventSource sends it as
 * `Last-Event-ID` when it reconnects on its own; a stream this tab re-creates (after a non-200
 * closed the last one) names it in the query, so the engine replays what the tab missed instead of
 * a snapshot that has no failure details.
 */
let lastEventId = '';

/** The stream's URL: the token, and the last frame seen so the engine can replay from there. */
export function eventsUrl(accessToken, afterId) {
  const params = [];
  if (accessToken) params.push('access_token=' + encodeURIComponent(accessToken));
  if (afterId) params.push('lastEventId=' + encodeURIComponent(afterId));
  return at('/api/events') + (params.length ? '?' + params.join('&') : '');
}

/**
 * Open the SSE stream. `onEvent({type, data})` per engine event; `onState('live'|'offline')` as the
 * connection comes and goes. EventSource reconnects on its own after NETWORK errors only — any
 * non-200 response (503 while the engine respawns or the SSE budget is exhausted, 421 bad Host)
 * closes it permanently, so the caller's offline poll re-creates the source when it finds
 * readyState CLOSED. An HTTP-enabled engine never idles out (docs/http.md), so
 * 'offline' only ever means an explicit stop, an upgrade respawn, or a crash. EventSource cannot
 * send headers, so non-loopback origins carry the token as a query parameter.
 *
 * <p>Handlers return immediately: frames are queued and drained on animation frames so a burst of
 * compiler {@code output} cannot freeze Vue (the CLI TUI is on a separate socket and stays smooth).
 */
export function events(onEvent, onState) {
  // EventSource cannot send Authorization headers — always pass the token as a query param
  // when present (required on loopback too now that /api/* is fully gated).
  const source = new EventSource(eventsUrl(token(), lastEventId));
  source.onopen = () => onState('live');
  // The engine publishes a failed build's diagnostics as a named `error` frame, and EventSource
  // hands named frames to onerror too: that one carries data and is an event (the listener below
  // queues it), not a dropped connection. Only a data-less error is the stream going away.
  source.onerror = (e) => {
    if (!isServerFrame(e)) onState('offline');
  };

  /**
   * Frames not yet handed over start at {@code head}: a drain advances it instead of shifting the
   * array, and the queue empties (or sheds its handed-over front) in one step.
   * @type {({type: string, data: object} | undefined)[]}
   */
  let queue = [];
  let head = 0;
  /** Coalesced slots: key → index in queue of the pending frame a newer one replaces in place. */
  const coalesceAt = new Map();
  let drainScheduled = false;

  function coalesceKey(type, data) {
    if (!COALESCE_TYPES.has(type)) return null;
    if (type === EVENT.status || type === SSE.cache) return type;
    const rid = data && data.jid != null ? data.jid : '';
    // progress is per-module; label targets a specific STEP row — with parallel workers in
    // one plan, a (type, rid, dir) key let step B's pending label overwrite step A's before the
    // drain, leaving A's detail stale until its next tick.
    if (type === EVENT.label) {
      return type + ':' + rid + ':' + ((data && data.dir) || '') + ':' + ((data && (data.task || data.step)) || '');
    }
    if (type === EVENT.progress) {
      return type + ':' + rid + ':' + ((data && data.dir) || '');
    }
    return type + ':' + rid;
  }

  function enqueue(event) {
    const key = coalesceKey(event.type, event.data);
    if (key != null) {
      const idx = coalesceAt.get(key);
      // A slot before head was handed over already: the newer frame queues behind it.
      if (idx != null && idx >= head) {
        queue[idx] = event; // keep position; replace payload with newest
        return;
      }
      coalesceAt.set(key, queue.length);
    }
    queue.push(event);
  }

  function drain() {
    drainScheduled = false;
    // Bound work per turn so paint/ETA timers stay responsive under a backlog.
    // The first frame is delivered whatever the clock says: a turn preempted (or paused for GC)
    // between reading `start` and the first check would otherwise deliver nothing and only
    // re-arm, and a page that loses every such race never shows a frame.
    // A hidden tab paints nothing and its next timer may be a minute away: it takes the lot.
    const budgetMs = document.hidden ? Infinity : 6;
    const start = performance.now();
    let n = 0;
    while (head < queue.length && (n === 0 || performance.now() - start < budgetMs)) {
      const ev = queue[head];
      queue[head++] = undefined;
      n++;
      try {
        onEvent(ev);
      } catch {
        // a bad handler must not stall the drain loop
      }
    }
    if (head === queue.length) {
      queue = [];
      head = 0;
      coalesceAt.clear();
      return;
    }
    // Shed the handed-over front once it outweighs what waits, so the array stays proportional.
    if (head > 1024 && head * 2 > queue.length) {
      queue = queue.slice(head);
      for (const [k, i] of coalesceAt) {
        if (i < head) coalesceAt.delete(k);
        else coalesceAt.set(k, i - head);
      }
      head = 0;
    }
    scheduleDrain();
  }

  function scheduleDrain() {
    if (drainScheduled) return;
    drainScheduled = true;
    // rAF aligns with paint; fall back to macrotask when the tab is backgrounded (rAF throttles).
    if (typeof requestAnimationFrame === 'function' && !document.hidden) {
      requestAnimationFrame(drain);
    } else {
      setTimeout(drain, 0);
    }
  }

  // A drain armed on rAF never fires once the tab hides (background tabs get no animation
  // frames): drainScheduled stayed true, every later scheduleDrain() no-opped, and an overnight
  // build's frames piled up unapplied for hours. Re-arm on a macrotask at the hide
  // transition; drain() clears the flag first, so a stale rAF firing on the next show just
  // drains whatever is left. The listener unhooks itself once the stream is closed.
  const rearmOnHide = () => {
    if (source.readyState === EventSource.CLOSED) {
      document.removeEventListener('visibilitychange', rearmOnHide);
      return;
    }
    if (document.hidden && drainScheduled) setTimeout(drain, 0);
  };
  document.addEventListener('visibilitychange', rearmOnHide);

  for (const type of EVENT_TYPES) {
    source.addEventListener(type, (e) => {
      if (e.lastEventId) lastEventId = e.lastEventId;
      try {
        const data = JSON.parse(e.data);
        // A hidden tab's timers are throttled to a minute: the ping and a notification to show
        // cannot wait in the drain queue.
        if (IMMEDIATE_TYPES.has(type)) {
          onEvent({ type, data });
          return;
        }
        if (isJobEvent(type)) {
          for (const event of adapter.translate(type, data)) enqueue(event);
        } else {
          enqueue({ type, data });
        }
        scheduleDrain();
      } catch {
        // a malformed frame is dropped, never fatal to the stream
      }
    });
  }
  return source;
}

/** Shared ECharts tooltip chrome — soft Jk Dark panel, not a harsh black slab. */
export function echartsTooltipChrome(cssVar) {
  const mono = cssVar('--mono', 'monospace');
  return {
    appendToBody: true,
    backgroundColor: cssVar('--tip-bg', '#0b0f13'),
    borderColor: cssVar('--bd', '#2a3742'),
    borderWidth: 1,
    padding: [6, 10],
    textStyle: { color: cssVar('--tx', '#cfd8dc'), fontSize: 11, fontFamily: mono },
    extraCssText:
      'border-radius:6px;box-shadow:0 10px 28px -8px rgba(0,0,0,0.55);font-family:' + mono + ';',
  };
}
