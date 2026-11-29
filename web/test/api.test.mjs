// SPDX-License-Identifier: Apache-2.0
// Headless tests for api.js epoch and dirty-guard behaviour. The module reads
// sessionStorage/location/window lazily, so plain stubs are enough.
import { test, beforeEach } from 'node:test';
import assert from 'node:assert/strict';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { APP_DIR } from './app-dir.mjs';

const store = new Map();
globalThis.sessionStorage = {
  getItem: (k) => (store.has(k) ? store.get(k) : null),
  setItem: (k, v) => store.set(k, String(v)),
  removeItem: (k) => store.delete(k),
};
globalThis.localStorage = globalThis.sessionStorage;
let reloads = 0;
globalThis.location = {
  hash: '',
  hostname: '127.0.0.1',
  pathname: '/',
  search: '',
  reload: () => {
    reloads++;
  },
};
let confirmAnswer = true;
let confirmCalls = 0;
globalThis.window = {
  confirm: () => {
    confirmCalls++;
    return confirmAnswer;
  },
};

const {
  hardRefreshForEpoch,
  noteEngineEpoch,
  settleEpochReload,
  registerDirtyGuard,
  unregisterDirtyGuard,
  releaseDeferredEpochReload,
  events,
  isServerFrame,
  post,
  clearToken,
  token,
} = await import(pathToFileURL(path.join(APP_DIR, 'api.js')));

beforeEach(() => {
  store.clear();
  reloads = 0;
  confirmCalls = 0;
  confirmAnswer = true;
  unregisterDirtyGuard(currentGuard);
  currentGuard = null;
});

/**
 * Waits for `done()` to hold, a macrotask at a time, failing after `ms`: the drain runs on its own
 * timer, and under load a fixed sleep can end before it does.
 */
async function until(done, ms = 10_000) {
  const deadline = Date.now() + ms;
  while (!done()) {
    if (Date.now() > deadline) assert.fail(`not true within ${ms} ms`);
    await new Promise((r) => setTimeout(r, 1));
  }
}

let currentGuard = null;
function guard(fn) {
  currentGuard = fn;
  registerDirtyGuard(fn);
}

test('clean buffer (or no guard) reloads without prompting', () => {
  hardRefreshForEpoch();
  assert.equal(reloads, 1);
  assert.equal(confirmCalls, 0);

  guard(() => false);
  store.clear();
  hardRefreshForEpoch();
  assert.equal(reloads, 2);
  assert.equal(confirmCalls, 0);
});

test('dirty buffer prompts; accepting reloads', () => {
  guard(() => true);
  confirmAnswer = true;
  hardRefreshForEpoch();
  assert.equal(confirmCalls, 1);
  assert.equal(reloads, 1);
});

test('declined reload defers, stops nagging, and releases when clean', () => {
  let dirty = true;
  guard(() => dirty);
  confirmAnswer = false;
  hardRefreshForEpoch();
  assert.equal(confirmCalls, 1);
  assert.equal(reloads, 0);

  // Background polls hit the same path — no second prompt while deferred.
  hardRefreshForEpoch();
  hardRefreshForEpoch();
  assert.equal(confirmCalls, 1);
  assert.equal(reloads, 0);

  // Buffer goes clean (saved or discarded): the deferred reload proceeds.
  dirty = false;
  releaseDeferredEpochReload();
  assert.equal(reloads, 1);

  // Release is one-shot.
  releaseDeferredEpochReload();
  assert.equal(reloads, 1);
});

test('reload latch still breaks reload loops', () => {
  store.set('jk-epoch-reload', '1');
  hardRefreshForEpoch();
  assert.equal(reloads, 0, 'in-flight latch swallows the second reload');
  assert.equal(store.has('jk-epoch-reload'), false, 'latch consumed');
});

// The engine restarted twice: the first restart's reload landed while no engine answered, and the
// page booted against the second. Its bootstrap saw a changed epoch, the latch swallowed the
// reload, and the boot gave up: a dashboard that never connected until reloaded by hand.
test("a page's own bootstrap latches a changed epoch and carries on, never reloading", () => {
  store.set('jk-engine-epoch', 'engine-2');
  store.set('jk-epoch-reload', '1');
  assert.equal(noteEngineEpoch({ engineEpoch: 'engine-3' }, { fresh: true }), 'ok');
  assert.equal(store.get('jk-engine-epoch'), 'engine-3');
  assert.equal(store.has('jk-epoch-reload'), false, 'the reload that brought the page here is over');
  assert.equal(reloads, 0);

  assert.equal(noteEngineEpoch({ engineEpoch: 'engine-4' }), 'mismatch', 'a page that has read from engine 3 must reload');
});

test('a page that booted with no engine answering reloads on the next engine, not swallowing it', () => {
  store.set('jk-engine-epoch', 'engine-2');
  store.set('jk-epoch-reload', '1');
  settleEpochReload();
  hardRefreshForEpoch();
  assert.equal(reloads, 1);
});

// A failed build's diagnostics arrive as `diagnostic` frames, which the page folds as the view's
// `error`. EventSource dispatches a named frame called `error` to onerror as well, and the stream
// used to read that as a disconnect: every red build flipped every open dashboard to OFFLINE.
test('a diagnostic is an error event, and a frame with data is not a disconnect', async () => {
  const sources = [];
  globalThis.document = { hidden: false, addEventListener() {}, removeEventListener() {} };
  globalThis.EventSource = class {
    static CLOSED = 2;
    constructor(url) {
      this.url = url;
      this.readyState = 1;
      this.listeners = new Map();
      sources.push(this);
    }
    addEventListener(type, fn) {
      this.listeners.set(type, fn);
    }
  };
  const states = [];
  const got = [];
  events((ev) => got.push(ev), (s) => states.push(s));
  const source = sources[0];
  source.onopen();
  const diag = { job: 1, seq: 2, type: 'diagnostic', member: '.', step: 'compile', diagnostic: { severity: 'error', message: 'type not found: Bird' } };
  source.listeners.get('diagnostic')({ data: JSON.stringify(diag) });
  // A named frame carrying data reaching onerror is still an event, never the stream going away.
  source.onerror({ type: 'error', data: JSON.stringify({ message: 'x' }) });
  await until(() => got.length > 0);
  assert.deepEqual(states, ['live'], 'the stream stays live through a failed build');
  assert.equal(got.length, 1);
  assert.equal(got[0].type, 'error');
  assert.equal(got[0].data.message, 'type not found: Bird');

  // The connection really dropping: a data-less error.
  source.onerror({ type: 'error' });
  assert.deepEqual(states, ['live', 'offline']);
});

// A loaded host can deschedule the page between the drain reading its start time and its first
// budget check; that turn still delivers a frame, or a drain that always loses the race re-arms for
// ever and the page shows nothing.
test('a drain whose budget is spent before its first frame still delivers it', async () => {
  const sources = [];
  globalThis.document = { hidden: false, addEventListener() {}, removeEventListener() {} };
  globalThis.EventSource = class {
    static CLOSED = 2;
    constructor() {
      this.readyState = 1;
      this.listeners = new Map();
      sources.push(this);
    }
    addEventListener(type, fn) {
      this.listeners.set(type, fn);
    }
  };
  const real = Object.getOwnPropertyDescriptor(globalThis, 'performance');
  let clock = 0;
  // Every reading is 10 ms after the last: each turn's budget is gone by its first check.
  Object.defineProperty(globalThis, 'performance', { value: { now: () => (clock += 10) }, configurable: true });
  try {
    const got = [];
    events((ev) => got.push(ev), () => {});
    for (const message of ['a', 'b', 'c']) {
      sources[0].listeners.get('diagnostic')({
        data: JSON.stringify({ job: 1, type: 'diagnostic', member: '.', diagnostic: { severity: 'error', message } }),
      });
    }
    await until(() => got.length === 3, 2_000);
    assert.deepEqual(got.map((e) => e.data.message), ['a', 'b', 'c']);
  } finally {
    Object.defineProperty(globalThis, 'performance', real);
  }
});

// A hidden tab's timers run as late as once a minute: the presence ping and a notification to show
// are handed over as they arrive, not queued behind the drain.
test('the presence ping and a notification skip the drain queue', () => {
  const sources = [];
  globalThis.document = { hidden: true, addEventListener() {}, removeEventListener() {} };
  globalThis.EventSource = class {
    static CLOSED = 2;
    constructor() {
      this.readyState = 1;
      this.listeners = new Map();
      sources.push(this);
    }
    addEventListener(type, fn) {
      this.listeners.set(type, fn);
    }
  };
  const got = [];
  events((ev) => got.push(ev), () => {});
  const source = sources[0];
  source.listeners.get('presence')({ data: JSON.stringify({ stream: 's-1' }) });
  source.listeners.get('notify')({ data: JSON.stringify({ id: 'd1' }) });
  source.listeners.get('status')({ data: JSON.stringify({}) });
  assert.deepEqual(got.map((e) => e.type), ['presence', 'notify'], 'synchronously, before any drain');
});

/** An EventSource stand-in whose listeners a test calls, and a timer queue the test runs a turn at a time. */
function streamHarness(hidden) {
  const sources = [];
  const timers = [];
  const saved = { document: globalThis.document, setTimeout: globalThis.setTimeout, performance: Object.getOwnPropertyDescriptor(globalThis, 'performance') };
  globalThis.document = { hidden, addEventListener() {}, removeEventListener() {} };
  globalThis.EventSource = class {
    static CLOSED = 2;
    constructor() {
      this.readyState = 1;
      this.listeners = new Map();
      sources.push(this);
    }
    addEventListener(type, fn) {
      this.listeners.set(type, fn);
    }
  };
  globalThis.setTimeout = (fn) => timers.push(fn);
  let clock = 0;
  // Every reading is 4 ms after the last: a shown tab's 6 ms budget hands over two frames a turn.
  Object.defineProperty(globalThis, 'performance', { value: { now: () => (clock += 4) }, configurable: true });
  const got = [];
  events((ev) => got.push(ev), () => {});
  return {
    got,
    send: (type, data) => sources[0].listeners.get(type)({ data: JSON.stringify(data) }),
    turn: () => timers.splice(0).forEach((fn) => fn()),
    turns: () => {
      let n = 0;
      while (timers.length) {
        timers.splice(0).forEach((fn) => fn());
        n++;
      }
      return n;
    },
    restore: () => {
      globalThis.document = saved.document;
      globalThis.setTimeout = saved.setTimeout;
      Object.defineProperty(globalThis, 'performance', saved.performance);
    },
  };
}

// A hidden tab's timers fire as late as once a minute; at 6 ms of frames a turn, a long build's
// output outran the drain and the queue grew for as long as the tab stayed hidden.
test('a hidden tab hands over every queued frame on its next timer', () => {
  const h = streamHarness(true);
  try {
    for (let i = 0; i < 50; i++) h.send('output', { job: 1, line: 'l' + i });
    h.turn();
    assert.equal(h.got.length, 50, 'one turn, the whole queue');
    assert.deepEqual(h.got.map((e) => e.data.line), Array.from({ length: 50 }, (_, i) => 'l' + i));
  } finally {
    h.restore();
  }
});

test('a long backlog drains in order, a newer progress frame replacing the one still waiting', () => {
  const h = streamHarness(false);
  // A member's step-progress folds as that member's progress row; one key per job and member.
  const tick = (done) => h.send('step-progress', { job: 1, member: 'a', step: 'test', done, total: 10 });
  try {
    for (let i = 0; i < 3000; i++) h.send('output', { job: 1, line: 'l' + i });
    tick(1);
    h.send('output', { job: 1, line: 'tail' });
    tick(2); // replaces 1 in its place
    // Past the point where the handed-over front is shed, a waiting slot still takes the newer frame.
    while (h.got.length < 2100) h.turn();
    tick(3);
    h.turns();
    const lines = h.got.filter((e) => e.type === 'output').map((e) => e.data.line);
    assert.equal(lines.length, 3001);
    assert.equal(lines[2999], 'l2999');
    assert.equal(lines[3000], 'tail');
    const progress = h.got.filter((e) => e.type === 'progress');
    assert.deepEqual(progress.map((e) => e.data.numerator), [3]);
    assert.equal(h.got.indexOf(progress[0]), 3000, 'in the first progress frame\'s place');
    // Once everything is handed over, a new frame of the same key queues afresh.
    tick(4);
    h.turns();
    assert.deepEqual(h.got.slice(-1).map((e) => e.data.numerator), [4]);
  } finally {
    h.restore();
  }
});

test('isServerFrame tells an engine frame from a dropped connection', () => {
  assert.equal(isServerFrame({ type: 'error', data: '{}' }), true);
  assert.equal(isServerFrame({ type: 'error' }), false);
  assert.equal(isServerFrame(undefined), false);
});

test("a rejected post carries the server's reply: a stale form, a field's problem", async () => {
  const reply = { error: 'stale', form: { rev: 'r2', fields: [] }, problems: [{ key: 'name', message: 'taken' }] };
  globalThis.fetch = async () =>
    new Response(JSON.stringify(reply), { status: 409, headers: { 'Content-Type': 'application/json' } });
  await assert.rejects(post('/api/jobs', {}), (e) => {
    assert.equal(e.status, 409);
    assert.deepEqual(e.body.form, reply.form);
    assert.equal(e.body.problems[0].message, 'taken');
    return true;
  });
  assert.equal(reloads, 0);
});

test("a stale tab's rejected token does not delete the newer one another tab stored", () => {
  // The test shims share one store for both; split them for this case.
  const local = new Map([['jk-http-token', 'new-token']]);
  const session = new Map([['jk-http-token', 'old-token']]);
  const saved = [globalThis.sessionStorage, globalThis.localStorage];
  const shim = (m) => ({
    getItem: (k) => (m.has(k) ? m.get(k) : null),
    setItem: (k, v) => m.set(k, String(v)),
    removeItem: (k) => m.delete(k),
  });
  globalThis.sessionStorage = shim(session);
  globalThis.localStorage = shim(local);
  try {
    clearToken();
    assert.equal(token(), 'new-token');
    clearToken();
    assert.equal(token(), null, 'the rejected shared token goes');
  } finally {
    [globalThis.sessionStorage, globalThis.localStorage] = saved;
  }
});

test('a re-created event stream names the last frame it saw, beside the token', async () => {
  const { eventsUrl } = await import(pathToFileURL(path.join(APP_DIR, 'api.js')));
  assert.equal(eventsUrl('', ''), '/api/events');
  assert.equal(eventsUrl('t k', ''), '/api/events?access_token=t%20k');
  assert.equal(eventsUrl('t', '41'), '/api/events?access_token=t&lastEventId=41');
  assert.equal(eventsUrl('', '41'), '/api/events?lastEventId=41');
});

test('a page the front door serves under /engines/<id>/ reaches that engine through the prefix', async () => {
  const saved = globalThis.location.pathname;
  globalThis.location.pathname = '/engines/caf4beecf11d/';
  try {
    // A fresh instance: BASE is read from the page's path when the module loads.
    const url = pathToFileURL(path.join(APP_DIR, 'api.js')).href + '?prefixed';
    const { at, eventsUrl, BASE } = await import(url);
    assert.equal(BASE, '/engines/caf4beecf11d');
    assert.equal(at('/api/status'), '/engines/caf4beecf11d/api/status');
    assert.equal(at('style.css'), 'style.css', 'a relative link resolves under the prefix by itself');
    assert.equal(eventsUrl('t', ''), '/engines/caf4beecf11d/api/events?access_token=t');
  } finally {
    globalThis.location.pathname = saved;
  }
  const { BASE } = await import(pathToFileURL(path.join(APP_DIR, 'api.js')));
  assert.equal(BASE, '', "an engine's own pages have no prefix");
});
