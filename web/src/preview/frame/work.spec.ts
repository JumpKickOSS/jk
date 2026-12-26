import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { Task } from '../messages';
import { TooLong, createHelper, type WorkerLike } from './work';

let started: (WorkerLike & { asked: string[]; ended: boolean })[];
const start = () => {
  const worker = {
    asked: [] as string[],
    ended: false,
    onmessage: null,
    onerror: null,
    postMessage: ({ text }: Task) => worker.asked.push(text),
    terminate: () => (worker.ended = true),
  };
  started.push(worker as never);
  return worker as unknown as WorkerLike;
};
const says = (at: number, data: object) => started[at]?.onmessage?.call({} as Worker, { data } as MessageEvent);

beforeEach(() => {
  started = [];
  vi.useFakeTimers();
});
afterEach(() => {
  vi.useRealTimers();
});

it('gives one worker one text after another', async () => {
  const helper = createHelper(start, 100);
  const first = helper.ask('a');
  says(0, { result: 'A' });
  expect(await first).toBe('A');
  const second = helper.ask('b');
  says(0, { error: 'wrong at line 1' });
  await expect(second).rejects.toThrow('wrong at line 1');
  expect(started.map((w) => w.asked)).toEqual([['a', 'b']]);
  await vi.advanceTimersByTimeAsync(1000);
  expect(started[0]?.ended).toBe(false);
});

it('ends a worker that does not finish, and gives the next text to another', async () => {
  const helper = createHelper(start, 100);
  const stuck = expect(helper.ask('forever')).rejects.toBeInstanceOf(TooLong);
  await vi.advanceTimersByTimeAsync(100);
  await stuck;
  expect(started[0]?.ended).toBe(true);
  const next = helper.ask('b');
  says(1, { result: 'B' });
  expect(await next).toBe('B');
});

it('says so when a worker does not start', async () => {
  const asked = createHelper(start, 100).ask('a');
  started[0]?.onerror?.call({} as Worker, { message: 'refused by the policy' } as ErrorEvent);
  await expect(asked).rejects.toThrow('refused by the policy');
});
