import { describe, expect, it, vi } from 'vitest';
import type { DetailsQuery } from '../core/api';
import { PAGE, openTranscript } from './transcript';

/** A run that printed `total` lines, whose daemon answers `most` of them at a time. */
function printed(total: number, most = Infinity) {
  const asked: DetailsQuery[] = [];
  const details = (_: string, query: DetailsQuery) => {
    asked.push(query);
    const to = total - query.next;
    const from = Math.max(0, to - Math.min(query.tail, most));
    const events = Array.from({ length: to - from }, (_, i) => ({ type: 'output', member: '.', line: `line ${from + i}` }));
    return Promise.resolve({ path: '/d', types: ['output'], count: total, events });
  };
  return { api: { details }, asked };
}

const open = async (total: number, most?: number) => {
  const daemon = printed(total, most);
  const changed = vi.fn();
  const failed = vi.fn();
  const transcript = await openTranscript(daemon.api, '4@/w', { changed, failed });
  return { ...daemon, changed, failed, transcript };
};

describe('a transcript', () => {
  it('opens at its end, and reads any other page with one request', async () => {
    const { transcript, asked, changed } = await open(100_000);
    expect(transcript.count).toBe(100_000);
    expect(transcript.line(99_999)?.line).toBe('line 99999');
    expect(transcript.line(0)).toBeUndefined();
    const before = asked.length;
    changed.mockClear();
    transcript.want(5 * PAGE + 10, 5 * PAGE + 40);
    transcript.want(5 * PAGE + 12, 5 * PAGE + 42);
    await vi.waitFor(() => {
      expect(changed).toHaveBeenCalledOnce();
    });
    expect(asked).toHaveLength(before + 1);
    expect(asked.at(-1)).toMatchObject({ tail: PAGE, next: 100_000 - 6 * PAGE });
    expect(transcript.line(5 * PAGE)?.line).toBe(`line ${5 * PAGE}`);
    expect(transcript.line(6 * PAGE - 1)?.line).toBe(`line ${6 * PAGE - 1}`);
  });

  it('puts together a page that comes in parts', async () => {
    const { transcript } = await open(150, 60);
    expect(Array.from({ length: 150 }, (_, i) => transcript.line(i)?.line)).toEqual(Array.from({ length: 150 }, (_, i) => `line ${i}`));
  });

  it('leaves out the first lines of a run longer than a page can be', async () => {
    const { transcript } = await open(1_000_000);
    expect([transcript.count, transcript.before]).toEqual([800_000, 200_000]);
    expect(transcript.line(799_999)?.line).toBe('line 999999');
  });

  it('is empty for a run that printed nothing', async () => {
    const { transcript, asked } = await open(0);
    expect(transcript.count).toBe(0);
    expect(asked).toHaveLength(1);
  });

  it('says when a page cannot be read, and asks again the next time it is in view', async () => {
    const { api, failed, transcript, changed } = await open(1000);
    const works = api.details;
    api.details = () => Promise.reject(new Error('gone'));
    changed.mockClear();
    transcript.want(0, 10);
    await vi.waitFor(() => {
      expect(failed).toHaveBeenCalledOnce();
    });
    api.details = works;
    transcript.want(0, 10);
    await vi.waitFor(() => {
      expect(transcript.line(0)?.line).toBe('line 0');
    });
  });
});
