import type { Api } from '../core/api';
import type { EventsOutput } from '../protocol/wire';

/** A console line of a finished run. */
export interface PrintedLine {
  member?: string | undefined;
  line: string;
}

/** Lines asked for at once. */
export const PAGE = 200;
/** As much of a run as a browser can scroll through: its boxes end near 17 million pixels. */
export const MAX_LINES = 800_000;
/** Pages kept; those read longest ago are asked for again when they come into view. */
const MAX_PAGES = 100;

/** What a run printed, read from its transcript a page at a time, as the lines come into view. */
export interface Transcript {
  /** The lines there are, but for those before the newest {@link MAX_LINES}. */
  count: number;
  /** The lines left out before the first. */
  before: number;
  /** A line by its place; undefined until its page is here. */
  line(index: number): PrintedLine | undefined;
  /** Asks for the lines from `first` to `last`, which are in view. */
  want(first: number, last: number): void;
}

/**
 * Opens a run's transcript at its end. The daemon counts pages from the newest line, so any page is
 * one request. `changed` is called when lines arrived, `failed` when they could not be read.
 */
export async function openTranscript(
  api: Pick<Api, 'details'>,
  record: string,
  { changed, failed }: { changed: () => void; failed: (error: unknown) => void },
): Promise<Transcript> {
  const pages = new Map<number, (PrintedLine | undefined)[]>();
  const asked = new Set<number>();
  let total = 0;
  let before = 0;

  /** Reads the lines [from, to) of the whole run. A page over the daemon's budget comes in parts, its end first. */
  async function read(from: number, to: number): Promise<PrintedLine[]> {
    let lines: PrintedLine[] = [];
    while (from < to) {
      const { events = [] } = await api.details(record, { types: 'output', tail: to - from, next: total - to, maxBytes: 1 << 20 });
      if (events.length === 0) break;
      lines = [...(events as EventsOutput[]).map(({ member, line }) => ({ member, line })), ...lines];
      to -= events.length;
    }
    return lines;
  }

  async function load(page: number) {
    asked.add(page);
    try {
      const from = before + page * PAGE;
      const to = Math.min(total, from + PAGE);
      const lines = await read(from, to);
      const missing = Array.from({ length: to - from - lines.length }, () => undefined);
      pages.set(page, [...missing, ...lines]);
      const oldest = pages.keys().next();
      if (pages.size > MAX_PAGES && !oldest.done) pages.delete(oldest.value);
      changed();
    } catch (e) {
      failed(e);
    } finally {
      asked.delete(page);
    }
  }

  const { count } = await api.details(record, { types: 'output', tail: 1, next: 0 });
  total = count;
  before = Math.max(0, total - MAX_LINES);
  const lines = total - before;
  if (lines > 0) await load(Math.floor((lines - 1) / PAGE));

  return {
    count: lines,
    before,
    line: (index) => pages.get(Math.floor(index / PAGE))?.[index % PAGE],
    want: (first, last) => {
      for (let page = Math.floor(first / PAGE); page <= Math.floor(last / PAGE); page++) {
        if (!pages.has(page) && !asked.has(page)) void load(page);
      }
    },
  };
}
