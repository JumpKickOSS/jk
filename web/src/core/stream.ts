import { ApiError, type Api } from './api';

/** One message of the daemon's event stream, its data parsed. */
export interface Frame {
  /** Where a new stream can go on from; '' on a frame that is no such place. */
  id: string;
  type: string;
  data: unknown;
}

/** How the page stands to the daemon. `connecting` is the first try, or the one after a lost stream. */
export type Connection = 'connecting' | 'live' | 'offline' | 'refused';

export interface StreamOptions {
  api: Pick<Api, 'events'>;
  /** Takes the frames of one read together, in order. */
  onFrames(frames: Frame[]): void;
  /** `refused` ends the stream: the daemon does not take the token. */
  onState(state: Connection): void;
}

/** The daemon sends something every ten seconds: a stream silent for this long is dead. */
const SILENCE_MS = 35_000;
/** The wait before a new try: short after a stream that worked, then longer each time. */
const FIRST_WAIT_MS = 250;
const LAST_WAIT_MS = 30_000;
/** A page in view gives the browser a turn after this much work on frames. */
const TURN_MS = 8;

/**
 * Reads the dashboard's stream (`GET /api/events`) until `stop`, and opens it again when it is lost,
 * from the last frame it had: the daemon then sends what the page missed, or, when it keeps that no
 * more or is another process, everything a page needs to begin.
 *
 * It is a `fetch` and not an `EventSource`: that one takes the token only in the address, gives up
 * for good on any answer but 200, and does not say which it was. Frames are handled as the network
 * brings them, on no timer, so a page out of view keeps up; one that finds no daemon waits until it
 * is in view to try again.
 */
export function openStream({ api, onFrames, onState }: StreamOptions): { stop(): void } {
  const stopped = new AbortController();
  let lastEventId = '';
  let wait = FIRST_WAIT_MS;

  async function read(): Promise<void> {
    const lost = new AbortController();
    const signal = AbortSignal.any([stopped.signal, lost.signal]);
    let silence = setTimeout(() => {
      lost.abort();
    }, SILENCE_MS);
    try {
      const response = await api.events(lastEventId, signal);
      const reader = (response.body as ReadableStream<Uint8Array>).getReader();
      onState('live');
      wait = FIRST_WAIT_MS;
      const parse = frameParser();
      let turnBegan = performance.now();
      for (;;) {
        const { done, value } = await reader.read();
        if (done || stopped.signal.aborted) return;
        clearTimeout(silence);
        silence = setTimeout(() => {
          lost.abort();
        }, SILENCE_MS);
        const frames = parse(value);
        lastEventId = frames.findLast((f) => f.id !== '')?.id ?? lastEventId;
        if (frames.length > 0) onFrames(frames);
        if (!document.hidden && performance.now() - turnBegan > TURN_MS) {
          await nextTurn();
          turnBegan = performance.now();
        }
      }
    } finally {
      clearTimeout(silence);
    }
  }

  async function run(): Promise<void> {
    onState('connecting');
    while (!stopped.signal.aborted) {
      try {
        await read();
        if (!stopped.signal.aborted) onState('connecting');
      } catch (e) {
        if (stopped.signal.aborted) return;
        if (e instanceof ApiError && e.status === 401) {
          onState('refused');
          return;
        }
        onState('offline');
      }
      await pause(wait, stopped.signal);
      wait = Math.min(LAST_WAIT_MS, wait * 1.5);
    }
  }
  void run();

  return {
    stop: () => {
      stopped.abort();
    },
  };
}

/** Waits `ms` and until the page is in view, or until `signal`. A page that comes into view waits no longer. */
function pause(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    const end = () => {
      clearTimeout(timer);
      signal.removeEventListener('abort', end);
      document.removeEventListener('visibilitychange', shown);
      resolve();
    };
    const shown = () => {
      if (!document.hidden) end();
    };
    const timer = setTimeout(() => {
      if (!document.hidden) end();
    }, ms);
    signal.addEventListener('abort', end);
    document.addEventListener('visibilitychange', shown);
    if (signal.aborted) end();
  });
}

/** Lets the browser paint and handle input. A message, as a page out of view gets few timers. */
function nextTurn(): Promise<void> {
  return new Promise((resolve) => {
    const { port1, port2 } = new MessageChannel();
    port1.onmessage = () => {
      port1.close();
      resolve();
    };
    port2.postMessage(null);
  });
}

/**
 * Turns the bytes of an event stream into its frames, whatever the pieces they come in. A frame
 * whose data is not JSON is dropped: it is no reason to lose the stream.
 */
export function frameParser(): (chunk: Uint8Array) => Frame[] {
  const decoder = new TextDecoder();
  let rest = '';
  return (chunk) => {
    const messages = (rest + decoder.decode(chunk, { stream: true })).split(/\r?\n\r?\n/);
    rest = messages.pop() ?? '';
    return messages.flatMap((message) => {
      const fields: Record<string, string> = {};
      for (const line of message.split(/\r?\n/)) {
        const [, name, value] = /^(\w+): ?(.*)$/.exec(line) ?? [];
        if (name) fields[name] = name in fields ? `${fields[name] ?? ''}\n${value ?? ''}` : (value ?? '');
      }
      if (!fields.event || fields.data === undefined) return [];
      try {
        return [{ id: fields.id ?? '', type: fields.event, data: JSON.parse(fields.data) as unknown }];
      } catch {
        return [];
      }
    });
  };
}
