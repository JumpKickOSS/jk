import type { HistoryRow } from '../jobs/history';
import type {
  CancelResult,
  ControlResult,
  DaemonIdentity,
  HistoryDetailsResult,
  JobOutcome,
  ProjectInfo,
  StatusResult,
  SubmitParams,
} from '../protocol/wire';

/**
 * The daemon process that answered, `version@startedAt`. A request names the one its page has read
 * from, and another process refuses it: a job's number means another job there.
 */
const EPOCH_HEADER = 'X-Jk-Daemon-Epoch';

/** A request the daemon refused, or that never reached it (`status` 0). */
export class ApiError extends Error {
  override name = 'ApiError';

  constructor(
    readonly status: number,
    message: string,
    /** The daemon's whole reply. */
    readonly body: unknown = undefined,
  ) {
    super(message);
  }
}

/** `GET /api/config`: every setting of the machine's configuration file, set there or not. */
export interface ConfigResult {
  path: string;
  /** Why the file cannot be read; the rows are then the defaults. */
  parseError?: string;
  rows: { key: string; default: string; value: string; overridden: boolean }[];
}

/** `GET /api/project/tree`: one directory of a workspace's files, by name. */
export interface TreeResult {
  path: string;
  entries: { name: string; dir?: boolean; size?: number }[];
  /** There are more than the daemon lists. */
  truncated?: boolean;
}

/** `GET /api/project/file`: a file as text. */
export interface FileResult {
  path: string;
  size: number;
  modifiedAt: number;
  encoding: string;
  content: string;
}

/** Which events of a run's transcript to read: `tail` of them, before the newest `next`. */
export interface DetailsQuery {
  types: string;
  tail: number;
  next: number;
  maxBytes?: number;
}

/** Which runs of the history to read. */
export interface HistoryQuery {
  dir?: string;
  /** The runs that finished since, and those that go on. */
  since?: number;
  /** The runs before this one, by its record's id. */
  before?: string;
  limit?: number;
}

export interface Api {
  /** The daemon process this page reads from; '' before its first answer. */
  epoch(): string;
  /** Another answer named the process: the stream says it in its status frames. */
  noteEpoch(epoch: string): void;
  /** How far this page's clock is ahead of the daemon's, in milliseconds, by its newest answer. */
  behind(): number;
  setToken(token: string): void;
  token(): string;
  status(): Promise<StatusResult>;
  /** Which daemon answers here. It asks for no token. */
  identity(): Promise<DaemonIdentity>;
  history(query?: HistoryQuery): Promise<HistoryRow[]>;
  record(id: string): Promise<HistoryRow>;
  details(id: string, query: DetailsQuery): Promise<HistoryDetailsResult>;
  project(dir: string): Promise<ProjectInfo>;
  /** The files of a workspace the history has a run of; `path` is relative to it, '' for its root. */
  tree(dir: string, path: string): Promise<TreeResult>;
  file(dir: string, path: string): Promise<FileResult>;
  /** A file's bytes, an image's with its type: SVG alone comes without one. */
  raw(dir: string, path: string): Promise<Blob>;
  config(): Promise<ConfigResult>;
  submit(params: Pick<SubmitParams, 'verb' | 'dir'> & Partial<SubmitParams>): Promise<JobOutcome>;
  cancel(job: number): Promise<CancelResult>;
  suspend(job: number): Promise<ControlResult>;
  resume(job: number): Promise<ControlResult>;
  /** The dashboard's stream, from after the frame `lastEventId`. */
  events(lastEventId: string, signal: AbortSignal): Promise<Response>;
}

export interface ApiOptions {
  token?: string;
  /** Called when another daemon process answers than the one before it. */
  onEpoch?: () => void;
}

/** The daemon's HTTP API (internal/httpapi/ROUTES.md), on the origin that served the page. */
export function createApi({ token: first = '', onEpoch }: ApiOptions = {}): Api {
  let token = first;
  let epoch = '';
  let behind = 0;

  function noteEpoch(next: string | null | undefined) {
    if (!next || next === epoch) return;
    const first = epoch === '';
    epoch = next;
    if (!first) onEpoch?.();
  }

  async function send(path: string, init: RequestInit & { headers?: Record<string, string> } = {}): Promise<Response> {
    const headers: Record<string, string> = { ...init.headers };
    if (token) headers.Authorization = `Bearer ${token}`;
    if (epoch) headers[EPOCH_HEADER] = epoch;
    let response: Response;
    try {
      response = await fetch(path, { ...init, headers });
    } catch (e) {
      if (init.signal?.aborted) throw e;
      throw new ApiError(0, 'Cannot reach the daemon');
    }
    noteEpoch(response.headers.get(EPOCH_HEADER));
    // An answer is dated to the second: less than two apart is one clock.
    const ahead = Date.now() - Date.parse(response.headers.get('Date') ?? '');
    behind = Math.abs(ahead) > 2000 ? ahead : 0;
    if (response.ok) return response;
    const body: unknown = await response.json().catch(() => undefined);
    const said = (body ?? {}) as { error?: unknown; daemonEpoch?: unknown };
    if (said.error === 'daemon-epoch-mismatch' && typeof said.daemonEpoch === 'string') {
      noteEpoch(said.daemonEpoch);
      // Reading again is safe and is what the caller meant. What acts was meant for the old process.
      if ((init.method ?? 'GET') === 'GET') return send(path, init);
      throw new ApiError(409, 'The daemon restarted. Try again.', body);
    }
    throw new ApiError(response.status, typeof said.error === 'string' ? said.error : `HTTP ${response.status}`, body);
  }

  const get = async <T>(path: string): Promise<T> => (await send(path)).json() as Promise<T>;
  const post = async <T>(path: string, body: object = {}): Promise<T> => {
    const headers = { 'Content-Type': 'application/json' };
    return (await send(path, { method: 'POST', headers, body: JSON.stringify(body) })).json() as Promise<T>;
  };

  return {
    epoch: () => epoch,
    noteEpoch,
    behind: () => behind,
    setToken: (next) => {
      token = next;
    },
    token: () => token,
    status: () => get('/api/status'),
    identity: () => get('/api/identity'),
    history: (query = {}) => get(`/api/history${queryString({ ...query })}`),
    record: (id) => get(`/api/history/${encodeURIComponent(id)}`),
    details: (id, query) => get(`/api/history/${encodeURIComponent(id)}/details${queryString({ ...query })}`),
    project: (dir) => get(`/api/project${queryString({ dir })}`),
    tree: (dir, path) => get(`/api/project/tree${queryString({ dir, path: path || undefined })}`),
    file: (dir, path) => get(`/api/project/file${queryString({ dir, path })}`),
    raw: async (dir, path) => (await send(`/api/project/file/raw${queryString({ dir, path })}`)).blob(),
    config: () => get('/api/config'),
    submit: (params) => post('/api/jobs', params),
    cancel: (job) => post(`/api/jobs/${job}/cancel`),
    suspend: (job) => post(`/api/jobs/${job}/suspend`),
    resume: (job) => post(`/api/jobs/${job}/resume`),
    events: (lastEventId, signal) => {
      const headers: Record<string, string> = { Accept: 'text/event-stream' };
      if (lastEventId) headers['Last-Event-ID'] = lastEventId;
      return send('/api/events', { headers, signal, cache: 'no-store' });
    },
  };
}

function queryString(query: Record<string, string | number | undefined>): string {
  const pairs = Object.entries(query).filter((p): p is [string, string | number] => p[1] !== undefined);
  return pairs.length > 0 ? `?${new URLSearchParams(pairs.map(([k, v]) => [k, String(v)])).toString()}` : '';
}
