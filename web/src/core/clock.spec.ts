import { createRoot, flush, type Accessor } from 'solid-js';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { createClock } from './clock';

let hidden = false;
beforeEach(() => {
  vi.useFakeTimers({ now: 1_000_000 });
  vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden);
});
afterEach(() => {
  hidden = false;
  vi.useRealTimers();
});

const show = (visible: boolean) => {
  hidden = !visible;
  document.dispatchEvent(new Event('visibilitychange'));
  flush();
};

it('runs one timer for all who use it, and none for nobody or a page out of view', () => {
  const clock = createClock();
  const users = [1, 2].map(() => createRoot((dispose) => ({ now: clock.every(1000), dispose })));
  const now = (users[0] as { now: Accessor<number> }).now;
  expect(vi.getTimerCount()).toBe(1);
  vi.advanceTimersByTime(3000);
  flush();
  expect(now()).toBe(1_003_000);

  show(false);
  expect(vi.getTimerCount()).toBe(0);
  vi.setSystemTime(1_500_000);
  show(true);
  expect(now(), 'right the moment it shows').toBe(1_500_000);
  expect(vi.getTimerCount()).toBe(1);

  for (const u of users) u.dispose();
  expect(vi.getTimerCount()).toBe(0);
});
