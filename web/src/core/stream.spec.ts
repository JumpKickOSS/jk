import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ApiError } from './api';
import { frameParser, openStream, type Connection, type Frame } from './stream';

/** Taken before a test sets the clock. */
const realTimeout = setTimeout;

const bytes = (text: string) => new TextEncoder().encode(text);

describe('the frames of a stream', () => {
  it('are whole whatever the pieces they come in', () => {
    const text = ': ping\n\nid: 3\nevent: output\ndata: {"line":"é▰"}\n\nevent: status\r\ndata: {"a":\r\ndata: 1}\r\n\r\n';
    for (const size of [1, 2, 7, 1000]) {
      const parse = frameParser();
      const all = bytes(text);
      const frames: Frame[] = [];
      for (let i = 0; i < all.length; i += size) frames.push(...parse(all.slice(i, i + size)));
      expect(frames).toEqual([
        { id: '3', type: 'output', data: { line: 'é▰' } },
        { id: '', type: 'status', data: { a: 1 } },
      ]);
    }
  });

  it('are dropped when they are not JSON, and the next is not', () => {
    expect(frameParser()(bytes('event: a\ndata: {\n\nevent: b\ndata: 1\n\n'))).toEqual([{ id: '', type: 'b', data: 1 }]);
  });
});

describe('the stream', () => {
  let hidden: boolean;
  let asked: { id: string; signal: AbortSignal; body: ReadableStreamDefaultController<Uint8Array> }[];
  let refuse: ApiError | undefined;
  let states: Connection[];
  let batches: Frame[][];
  let stream: { stop(): void };

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
    hidden = false;
    vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden);
    [asked, refuse, states, batches] = [[], undefined, [], []];
    stream = openStream({
      api: {
        events: (id, signal) => {
          if (refuse) return Promise.reject(refuse);
          const body = new ReadableStream<Uint8Array>({
            start: (controller) => {
              asked.push({ id, signal, body: controller });
              signal.addEventListener('abort', () => {
                controller.error(new DOMException('aborted', 'AbortError'));
              });
            },
          });
          return Promise.resolve(new Response(body));
        },
      },
      onFrames: (frames) => batches.push(frames),
      onState: (state) => states.push(state),
    });
  });
  afterEach(() => {
    stream.stop();
    vi.useRealTimers();
  });

  const settle = async (ms = 0) => {
    await vi.advanceTimersByTimeAsync(ms);
    await new Promise((resolve) => realTimeout(resolve, 0));
    await vi.advanceTimersByTimeAsync(0);
  };
  const last = () => asked.at(-1) as (typeof asked)[number];
  const show = (visible: boolean) => {
    hidden = !visible;
    document.dispatchEvent(new Event('visibilitychange'));
  };

  it('hands over the frames of one read together', async () => {
    await settle();
    last().body.enqueue(bytes('event: a\ndata: 1\n\nevent: b\ndata: 2\n\n'));
    await settle();
    expect(batches.map((b) => b.map((f) => f.type))).toEqual([['a', 'b']]);
    expect(states).toEqual(['connecting', 'live']);
  });

  it('keeps every frame in order through a long backlog, in view or not', async () => {
    await settle();
    for (const visible of [true, false]) {
      show(visible);
      for (let i = 0; i < 300; i++) last().body.enqueue(bytes(`event: n\ndata: ${i}\n\n`));
      // No timer runs: a page out of view would wait up to a minute for one.
      await vi.waitFor(() => {
        expect(batches.flat()).toHaveLength(300);
      });
      expect(batches.flat().map((f) => f.data)).toEqual(Array.from({ length: 300 }, (_, i) => i));
      batches.length = 0;
    }
  });

  it('goes on from the last frame it had when it is lost', async () => {
    await settle();
    last().body.enqueue(bytes('id: 41\nevent: a\ndata: 1\n\nevent: status\ndata: 2\n\n'));
    await settle();
    last().body.close();
    await settle(300);
    expect(asked.map((a) => a.id)).toEqual(['', '41']);
    expect(states).toEqual(['connecting', 'live', 'connecting', 'live']);
  });

  it('takes one that is silent for lost', async () => {
    await settle();
    await settle(34_000);
    last().body.enqueue(bytes(': ping\n\n'));
    await settle(34_000);
    expect(asked).toHaveLength(1);
    await settle(2000);
    await settle(1000);
    expect(asked).toHaveLength(2);
  });

  it('tries again ever more rarely while nothing answers, and at once when it comes into view', async () => {
    await settle();
    refuse = new ApiError(0, 'no');
    last().body.close();
    await settle(300);
    expect(states.at(-1)).toBe('offline');
    await settle(120_000);
    refuse = undefined;
    show(true);
    await settle();
    expect(states.at(-1)).toBe('live');
  });

  it('waits to be in view before it looks for a daemon that is gone', async () => {
    await settle();
    show(false);
    refuse = new ApiError(0, 'no');
    last().body.close();
    await settle(600_000);
    refuse = undefined;
    await settle(600_000);
    expect(asked).toHaveLength(1);
    show(true);
    await settle();
    expect(asked).toHaveLength(2);
  });

  it('ends when the token is refused', async () => {
    await settle();
    refuse = new ApiError(401, 'unauthorized');
    last().body.close();
    await settle(60_000);
    refuse = undefined;
    await settle(60_000);
    expect(states.at(-1)).toBe('refused');
    expect(asked).toHaveLength(1);
  });

  it('lets go of the daemon when it is stopped', async () => {
    await settle();
    stream.stop();
    await settle(60_000);
    expect(last().signal.aborted).toBe(true);
    expect(asked).toHaveLength(1);
  });
});
