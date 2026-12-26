import { vi } from 'vitest';
import type { HistoryRow } from '../jobs/history';
import type { JobEvent, StatusResult } from '../protocol/wire';

/** One request the page made. */
export interface Asked {
  method: string;
  path: string;
  headers: Record<string, string>;
}

/** A daemon behind `fetch`, as the tests need it: one token, a history, and streams the test writes to. */
export class FakeDaemon {
  id = 'daemon-1';
  label = 'jk on box';
  token = 'tok';
  startedAt = 100;
  version = '0.75.0';
  /** What is in the head of the page it serves. */
  page = '';
  history: HistoryRow[] = [];
  up = true;
  asked: Asked[] = [];
  /** Answers other paths; undefined is a 404. */
  answer: (asked: Asked) => Response | undefined = () => undefined;
  private frame = 0;
  private readonly streams = new Set<ReadableStreamDefaultController<Uint8Array>>();

  constructor() {
    vi.stubGlobal('fetch', (path: string, init: RequestInit = {}) => this.fetch(path, init));
  }

  get epoch(): string {
    return `${this.version}@${this.startedAt}`;
  }

  get openStreams(): number {
    return this.streams.size;
  }

  requests(path: string): Asked[] {
    return this.asked.filter((a) => a.path.split('?')[0] === path);
  }

  status(): StatusResult {
    return {
      version: this.version,
      pid: 4711,
      startedAt: this.startedAt,
      identity: { id: this.id, label: this.label },
      activeRequests: 0,
      draining: false,
      host: { cores: 8, cpuLoad: 0.254, loadAverage: 1.26, totalMemoryBytes: 2 ** 34, availableMemoryBytes: 2 ** 33 },
      http: { url: 'http://127.0.0.1:1/' },
      memory: { budgetBytes: 2 ** 32, leasedBytes: 0, rssBytes: 2 ** 27 },
    };
  }

  /** Writes frames to every open stream, in one piece. */
  send(...frames: { type: string; [field: string]: unknown }[]): void {
    const text = frames.map((f) => `id: ${++this.frame}\nevent: ${f.type}\ndata: ${JSON.stringify(f)}\n\n`).join('');
    for (const stream of this.streams) stream.enqueue(new TextEncoder().encode(text));
  }

  event(event: JobEvent): void {
    this.send({ ...event });
  }

  /** The process ends: its streams break and nothing answers. */
  stop(): void {
    this.up = false;
    for (const stream of this.streams) stream.close();
    this.streams.clear();
  }

  /** Another process of the same daemon takes its place. */
  restart(): void {
    this.stop();
    this.startedAt += 1000;
    this.up = true;
  }

  private fetch(path: string, init: RequestInit): Promise<Response> {
    const asked = { method: init.method ?? 'GET', path, headers: init.headers as Record<string, string> };
    this.asked.push(asked);
    if (!this.up) return Promise.reject(new TypeError('Failed to fetch'));
    const json = (body: unknown, status = 200, headers = {}) =>
      Promise.resolve(new Response(JSON.stringify(body), { status, headers }));
    if (path === '/') return Promise.resolve(new Response(`<!doctype html><head>${this.page}</head>`));
    if (path === '/api/identity') return json({ id: this.id, label: this.label });
    if (asked.headers.Authorization !== `Bearer ${this.token}`) return json({ error: 'unauthorized' }, 401);
    const epoch = asked.headers['X-Jk-Daemon-Epoch'];
    if (epoch && epoch !== this.epoch) return json({ error: 'daemon-epoch-mismatch', daemonEpoch: this.epoch }, 409);
    if (path === '/api/events') return Promise.resolve(this.open(init.signal ?? undefined));
    if (path === '/api/status') return json(this.status(), 200, { 'X-Jk-Daemon-Epoch': this.epoch });
    if (path.split('?')[0] === '/api/history') return json(this.history);
    return Promise.resolve(this.answer(asked) ?? new Response('{"error":"not found"}', { status: 404 }));
  }

  private open(signal?: AbortSignal): Response {
    let own: ReadableStreamDefaultController<Uint8Array> | undefined;
    const body = new ReadableStream<Uint8Array>({
      start: (controller) => {
        own = controller;
        this.streams.add(controller);
        const status = `event: status\ndata: ${JSON.stringify(this.status())}\n\n`;
        controller.enqueue(new TextEncoder().encode(status));
      },
    });
    signal?.addEventListener('abort', () => {
      if (own && this.streams.delete(own)) own.error(new DOMException('aborted', 'AbortError'));
    });
    return new Response(body, { status: 200 });
  }
}
