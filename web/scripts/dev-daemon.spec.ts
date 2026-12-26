import { mkdir, mkdtemp, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, expect, it, vi } from 'vitest';
import { originFor, signInAddress, signInOffers } from './dev-daemon';

afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

it('passes the page of this server on as jkd’s own, and no other', () => {
  expect(originFor('http://localhost:5173', 'localhost:5173')).toBe('http://127.0.0.1:8945');
  expect(originFor('https://evil.example', 'localhost:5173')).toBe('https://evil.example');
  expect(originFor('null', 'localhost:5173')).toBe('null');
  expect(originFor(undefined, 'localhost:5173')).toBeUndefined();
});

it.each(['here', 'container-3f2a'])('gets a code from the jkd whose token is in %s, and never says the token', async (place) => {
  const dir = await mkdtemp(join(tmpdir(), 'jk-dev-'));
  try {
    for (const name of ['container-3f2a', 'container-old']) await mkdir(join(dir, name));
    await writeFile(join(dir, 'container-old', 'jkd.http-token'), 'gone\n');
    await writeFile(join(dir, 'jkd.http-token'), place === 'here' ? 'live\n' : 'other\n');
    if (place !== 'here') await writeFile(join(dir, place, 'jkd.http-token'), 'live\n');
    vi.stubGlobal('fetch', (url: string, { headers }: { headers: Record<string, string> }) => {
      expect(url).toBe('http://127.0.0.1:8945/api/signin/codes');
      const ok = headers['Authorization'] === 'Bearer live';
      return Promise.resolve(new Response(JSON.stringify(ok ? { code: 'one-use' } : { error: 'no' }), { status: ok ? 200 : 401 }));
    });
    expect(await signInAddress(dir)).toBe('http://localhost:5173/#c=one-use');
  } finally {
    await rm(dir, { recursive: true, force: true });
  }
});

it('has no address while no jkd runs', async () => {
  expect(await signInAddress('/nowhere/at/all')).toBeUndefined();
});

it('says another address only when the last was tried or is too old', async () => {
  vi.useFakeTimers();
  let n = 0;
  const said: string[] = [];
  const offers = signInOffers(() => Promise.resolve(++n === 1 ? undefined : `#${n}`), (address) => said.push(address));
  await offers.offer(); // no jkd yet
  expect(offers.open()).toBe(false);
  await offers.offer();
  await offers.offer(); // a page opened while the first is good
  expect(said).toEqual(['#2']);
  offers.spent();
  await offers.offer();
  expect(said).toEqual(['#2', '#3']);
  vi.advanceTimersByTime(120_000);
  await offers.offer();
  expect(said).toEqual(['#2', '#3', '#4']);
});
