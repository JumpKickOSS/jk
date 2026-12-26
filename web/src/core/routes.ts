import { hashHistory, type RouterHistory } from '@solidjs/router';

// The dashboard's addresses. They live in the fragment, `#project/<id>/run/7`, which terminals,
// alerts and bookmarks hold: their form does not change. No slash follows the `#`, so the router,
// which counts paths from "/", sees them through this history.
//
//   #projects
//   #project/<id>                     follows the project's newest run
//   #project/<id>/run/<build>         one run
//   #project/<id>/files/<path>?line=<n>&col=<n>&err=true&msg=<note>
//   #status
//
// A project's address may name one checkout, `?dir=<path>`: every worktree of a repository has the
// project's id.

/** The address bar's fragment as the router's history. */
export function fragmentHistory(): RouterHistory {
  const hash = hashHistory();
  return {
    ...hash,
    get: () => pathOf(window.location.hash),
    set: (next) => {
      hash.set({ ...next, value: next.value.replace(/^\//, '') });
    },
    utils: { ...hash.utils, renderPath: (path) => `#${path.replace(/^\//, '')}`, parsePath: pathOf },
  };
}

/** The router's path in an address: what follows the `#`, with one slash before it. */
const pathOf = (address: string): string => `/${address.replace(/^[^#]*#?\/*/, '')}`;

/** Where in a file a link points. */
export interface FilePlace {
  /** From the checkout's root; undefined for the list of files alone. */
  path?: string;
  /** 1-based; 0 for none. */
  line: number;
  col: number;
  /** The line is an error's, and this is what it says. */
  error: boolean;
  note: string;
}

export interface ProjectAddress {
  id: string;
  /** The checkout, when the project has several. */
  dir?: string | undefined;
  run?: number | undefined;
  file?: Partial<FilePlace> | undefined;
}

/** The address of a project, of one of its runs, or of a place in one of its files. */
export function projectHref({ id, dir, run, file }: ProjectAddress): string {
  let href = `#project/${encodeURIComponent(id)}`;
  const query: string[] = [];
  if (file) {
    href += ['/files', ...(file.path ?? '').split('/').filter(Boolean).map(encodeURIComponent)].join('/');
    if (file.line) {
      query.push(`line=${file.line}`);
      if (file.col) query.push(`col=${file.col}`);
      if (file.error) query.push('err=true');
      const note = shortNote(file.note ?? '');
      if (note) query.push(`msg=${encodeURIComponent(note)}`);
    }
  } else if (run) {
    href += `/run/${run}`;
  }
  if (dir) query.push(`dir=${encodeURIComponent(dir)}`);
  return query.length > 0 ? `${href}?${query.join('&')}` : href;
}

/** A place in a file from its route's `path` and query. A path that climbs out of the checkout names no file. */
export function filePlace(path: string | undefined, query: Query): FilePlace {
  const segments = (path ?? '').split('/').filter(Boolean).map(decoded);
  const inside = segments.length > 0 && segments.every((s) => s !== undefined && s !== '.' && s !== '..');
  return {
    ...(inside && { path: segments.join('/') }),
    line: positive(query.line),
    col: positive(query.col),
    error: /^(1|true|yes|on)$/i.test(one(query.err).trim()),
    note: one(query.msg),
  };
}

/** A route's query, as the router reads it. */
export type Query = Record<string, string | string[] | undefined>;

const one = (value: string | string[] | undefined): string => (Array.isArray(value) ? value[0] : value) ?? '';

/** A line, a column or a build's number; 0 for anything that is none. */
export function positive(value: string | string[] | undefined): number {
  const n = Number.parseInt(one(value), 10);
  return n > 0 ? n : 0;
}

function decoded(segment: string): string | undefined {
  try {
    return decodeURIComponent(segment);
  } catch {
    return undefined;
  }
}

/** `path`, `path:line` or `path:line:col`: a place as text, which is still a place when copied. */
export function placeLabel({ path = '', line = 0, col = 0 }: Partial<FilePlace>): string {
  if (!path || !line) return path;
  return col ? `${path}:${line}:${col}` : `${path}:${line}`;
}

const MAX_NOTE = 800;

/** A note no longer than an address should carry. */
export function shortNote(note: string): string {
  const text = note.trim();
  return text.length > MAX_NOTE ? `${text.slice(0, MAX_NOTE - 1)}…` : text;
}
