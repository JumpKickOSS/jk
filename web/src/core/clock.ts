import { createSignal, onCleanup, type Accessor } from 'solid-js';

/** The page's clock: one timer for each period in use, and none for a page out of view. */
export interface Clock {
  /**
   * The time, for the component that calls it, renewed every `period` milliseconds while it is
   * mounted: 1000 for a running clock, a minute for "5m ago". It is right at once when the page
   * comes into view.
   */
  every(period: number): Accessor<number>;
}

interface Hand {
  now: Accessor<number>;
  tick(): void;
  users: number;
  timer?: ReturnType<typeof setInterval> | undefined;
}

export function createClock(): Clock {
  const hands = new Map<number, Hand>();

  function run(hand: Hand, period: number) {
    const wanted = hand.users > 0 && !document.hidden;
    if (wanted === (hand.timer !== undefined)) return;
    clearInterval(hand.timer);
    hand.timer = wanted ? setInterval(hand.tick, period) : undefined;
  }

  document.addEventListener('visibilitychange', () => {
    for (const [period, hand] of hands) {
      if (!document.hidden && hand.users > 0) hand.tick();
      run(hand, period);
    }
  });

  return {
    every(period) {
      let hand = hands.get(period);
      if (!hand) {
        const [now, setNow] = createSignal(Date.now(), { ownedWrite: true });
        hand = {
          now,
          tick: () => {
            setNow(Date.now());
          },
          users: 0,
        };
        hands.set(period, hand);
      }
      const used = hand;
      if (used.users === 0) used.tick();
      used.users++;
      run(used, period);
      onCleanup(() => {
        used.users--;
        run(used, period);
      });
      return used.now;
    },
  };
}
