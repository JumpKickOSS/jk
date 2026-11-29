// SPDX-License-Identifier: Apache-2.0
// protocol.js: jkd's job events, build records and status result, translated for the view layer.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { APP_DIR } from './app-dir.mjs';

const spa = (name) => import(pathToFileURL(path.join(APP_DIR, name)));
const {
  JOB,
  createAdapter,
  flatDiagnostic,
  historyRecord,
  historyRecords,
  isJobEvent,
  memberKey,
  projectIdOf,
  statusView,
  stepStatus,
  testName,
} = await spa('protocol.js');
const { foldEvent, seedFromHistory } = await spa('fold.js');
const { outcomeOf } = await spa('outcome.js');
const { served } = await spa('api.js');

test('every jkd job event type is known, and nothing else is', () => {
  for (const t of Object.values(JOB)) assert.ok(isJobEvent(t), t);
  for (const t of ['status', 'presence', 'request-start', 'task-finish', 'error']) assert.ok(!isJobEvent(t), t);
});

test('a member keys its row: the root is the single-plan row, others their directory under the checkout', () => {
  assert.equal(memberKey('.', '/w'), '');
  assert.equal(memberKey(undefined, '/w'), '');
  assert.equal(memberKey('app/core', '/w/'), '/w/app/core');
  assert.equal(memberKey('app', ''), 'app');
});

test('step statuses map onto the view\'s states', () => {
  assert.deepEqual(
    ['succeeded', 'cached', 'failed', 'interrupted', 'cancelled', 'skipped', 'running', undefined].map(stepStatus),
    ['success', 'success', 'failed', 'failed', 'cancelled', 'skipped', 'running', 'running'],
  );
});

test('each job event translates to what the cards fold', () => {
  const a = createAdapter();
  const t = (type, fields) => a.translate(type, { job: 7, type, ...fields });
  assert.deepEqual(t(JOB.queued, { reason: 'memory', ahead: 2, waitedMs: 5 }), [
    { type: 'request-queued', data: { jid: 7, kind: 'build', dir: '', ahead: 2, reason: 'memory' } },
  ]);
  assert.deepEqual(t(JOB.started, { verb: 'test', dir: '/w', buildNumber: 12, etaMs: 9000, t: 1000 }), [
    { type: 'request-start', data: { jid: 7, kind: 'test', dir: '/w', buildNumber: 12, startedAt: 1000 } },
    { type: 'eta', data: { jid: 7, millis: 9000 } },
  ]);
  assert.deepEqual(
    t(JOB.plan, {
      weight: 40,
      members: [{ member: 'app', name: 'app', weight: 40, steps: [{ step: 'compile', kind: 'go:compile', stage: 'build' }] }],
    }),
    [{ type: 'plan', data: { jid: 7, weight: 40 } }],
  );
  assert.deepEqual(t(JOB.memberStarted, { member: 'app' }), [
    { type: 'module-start', data: { jid: 7, dir: '/w/app', coord: 'app' } },
  ]);
  assert.deepEqual(t(JOB.stepStarted, { member: 'app', step: 'compile', kind: 'go:compile' }), [
    { type: 'task-start', data: { jid: 7, dir: '/w/app', task: 'compile', stage: 'build' } },
  ]);
  assert.deepEqual(t(JOB.stepLabel, { member: 'app', step: 'compile', text: 'main.go' })[0].data.label, 'main.go');
  assert.deepEqual(t(JOB.stepWaiting, { member: 'app', step: 'compile', for: 'memory' })[0].data.label, 'waiting for memory');
  assert.deepEqual(t(JOB.stepProgress, { member: 'app', step: 'compile', done: 3, total: 9 }), [
    { type: 'progress', data: { jid: 7, dir: '/w/app', numerator: 3, denominator: 9 } },
  ]);
  assert.deepEqual(t(JOB.stepFinished, { member: 'app', step: 'compile', status: 'cached', durationMs: 0 }), [
    { type: 'task-finish', data: { jid: 7, dir: '/w/app', task: 'compile', stage: 'build', status: 'success', millis: 0 } },
  ]);
  assert.deepEqual(t(JOB.output, { member: 'app', step: 'compile', stream: 'stderr', line: 'warning' }), [
    { type: 'output', data: { jid: 7, dir: '/w/app', line: 'warning' } },
  ]);
  // The ETA's range rides the next progress, where the view reads it.
  assert.deepEqual(t(JOB.eta, { remainingMs: 4000, lowMs: 3000, highMs: 6000 }), [{ type: 'eta', data: { jid: 7, millis: 4000 } }]);
  assert.deepEqual(t(JOB.progress, { done: 1, total: 4, remainingMs: 4000 }), [
    {
      type: 'workspace-progress',
      data: { jid: 7, numerator: 1, denominator: 4, progress: 25, remainingMs: 4000, etaLowMs: 3000, etaHighMs: 6000 },
    },
  ]);
  assert.deepEqual(t(JOB.holdStarted, { needBytes: 1, freeBytes: 0 }), [{ type: 'hold-start', data: { jid: 7 } }]);
  assert.deepEqual(t(JOB.holdEnded, { heldMs: 5 }), [{ type: 'hold-end', data: { jid: 7 } }]);
  assert.deepEqual(t(JOB.suspended, {}), [{ type: 'hold-start', data: { jid: 7 } }], 'a suspend stops the countdown');
  assert.deepEqual(t(JOB.resumed, { suspendedMs: 9 }), [{ type: 'hold-end', data: { jid: 7 } }]);
  assert.deepEqual(t(JOB.clockGap, { gapMs: 60000, monoMs: 0 }), [{ type: 'suspended', data: { jid: 7, suspendedMs: 60000 } }]);
  assert.deepEqual(
    t(JOB.downloads, { files: 3, settled: 1, bytes: 100, rows: [{ name: 'x.zip', bytes: 50, totalBytes: 80 }] }),
    [
      {
        type: 'downloads',
        data: { jid: 7, files: 3, settled: 1, planned: 3, bytes: 100, inflight: 2, rows: [{ label: 'x.zip', read: 50, total: 80 }] },
      },
    ],
  );
  assert.deepEqual(t(JOB.memberFinished, { member: 'app', status: 'skipped', durationMs: 3 }), [
    { type: 'module-finish', data: { jid: 7, dir: '/w/app', coord: 'app', success: true, didWork: false, cancelled: false, millis: 3 } },
  ]);
  assert.deepEqual(t(JOB.finished, { outcome: { job: 7, status: 'cancelled', durationMs: 12000, buildNumber: 12 } }), [
    { type: 'request-finish', data: { jid: 7, success: false, cancelled: true, millis: 12000, buildNumber: 12 } },
  ]);
  for (const quiet of [JOB.phase, JOB.note, JOB.testCase, JOB.testContainer, 'something-new']) {
    assert.deepEqual(t(quiet, {}), [], quiet);
  }
  assert.deepEqual(a.translate(JOB.output, { line: 'no job' }), [], 'an event without a job is dropped');
});

test('a diagnostic becomes a flat error; a test failure names its test; warnings stay out', () => {
  const a = createAdapter();
  a.translate(JOB.started, { job: 1, verb: 'build', dir: '/w' });
  const [err] = a.translate(JOB.diagnostic, {
    job: 1,
    member: 'lib',
    step: 'compile',
    diagnostic: {
      severity: 'error',
      code: 'go:vet',
      message: 'unused variable',
      location: { file: 'lib/a.go', line: 4, col: 2 },
      snippet: { start: 3, lines: ['x := 1'] },
    },
  });
  assert.equal(err.type, 'error');
  assert.deepEqual(err.data, {
    jid: 1,
    dir: '/w/lib',
    task: 'compile',
    severity: 'error',
    code: 'go:vet',
    message: 'unused variable',
    file: 'lib/a.go',
    exceptionClass: '',
    stack: '',
    worker: 0,
    line: 4,
    col: 2,
    snippet: ['x := 1'],
    snippetStart: 3,
  });
  const tf = flatDiagnostic({ severity: 'error', message: 'boom', test: { container: ['app.MainTest', 'Nested'], case: 'adds()' }, exception: 'AssertionError' });
  assert.equal(tf.code, 'test-failure');
  assert.equal(tf.test, 'app.MainTest > Nested#adds()');
  assert.equal(tf.testClass, 'Nested');
  assert.equal(tf.method, 'adds()');
  assert.equal(tf.exceptionClass, 'AssertionError');
  assert.equal(testName({ container: ['example.com/pkg'], case: 'TestX/sub' }), 'example.com/pkg#TestX/sub');
  assert.deepEqual(a.translate(JOB.diagnostic, { job: 1, diagnostic: { severity: 'warning', message: 'w' } }), []);
});

test('a whole jkd build folds into a finished card with its member rows and step chains', () => {
  const a = createAdapter();
  const cards = [];
  const feed = (type, fields) => {
    for (const e of a.translate(type, { job: 7, type, ...fields })) foldEvent(cards, { ...e, at: 1000 + cards.length });
  };
  feed(JOB.started, { verb: 'build', dir: '/w', buildNumber: 3 });
  feed(JOB.plan, {
    weight: 2,
    members: [
      { member: 'core', name: 'core', weight: 1, steps: [{ step: 'compile', kind: 'go:compile', stage: 'build' }] },
      { member: 'app', name: 'app', weight: 1, steps: [{ step: 'test', kind: 'go:test', stage: 'test' }] },
    ],
  });
  feed(JOB.memberStarted, { member: 'core' });
  feed(JOB.stepStarted, { member: 'core', step: 'compile', kind: 'go:compile' });
  feed(JOB.stepFinished, { member: 'core', step: 'compile', status: 'succeeded', durationMs: 120 });
  feed(JOB.memberFinished, { member: 'core', status: 'succeeded', durationMs: 130 });
  feed(JOB.memberStarted, { member: 'app' });
  feed(JOB.stepStarted, { member: 'app', step: 'test', kind: 'go:test' });
  feed(JOB.diagnostic, {
    member: 'app',
    step: 'test',
    diagnostic: { severity: 'error', message: 'want 2, got 3', test: { container: ['example.com/app'], case: 'TestAdd' } },
  });
  feed(JOB.stepFinished, { member: 'app', step: 'test', status: 'failed', durationMs: 900 });
  feed(JOB.memberFinished, { member: 'app', status: 'failed', durationMs: 910 });
  assert.equal(cards[0].state, 'running');
  feed(JOB.finished, { outcome: { job: 7, status: 'failed', durationMs: 1200, buildNumber: 3 } });

  const card = cards[0];
  assert.equal(cards.length, 1);
  assert.equal(card.id, 7);
  assert.equal(card.dir, '/w');
  assert.equal(card.buildNumber, 3);
  assert.equal(card.state, 'finished');
  assert.equal(card.success, false);
  assert.equal(card.millis, 1200);
  assert.equal(outcomeOf(card), 'failed');
  const [core, app] = card.modules;
  assert.deepEqual([core.dir, core.coord, core.state, core.millis], ['/w/core', 'core', 'success', 130]);
  assert.deepEqual(core.steps.map((s) => [s.name, s.phase, s.state, s.millis]), [['compile', 'build', 'success', 120]]);
  assert.deepEqual([app.state, app.steps[0].state], ['failed', 'failed']);
  assert.equal(app.diagnostics.length, 1);
  assert.equal(app.diagnostics[0].message, 'want 2, got 3');
});

test('a jkd build record becomes a history row the cards seed from', () => {
  const single = historyRecord({
    workspace: '/w',
    buildNumber: 4,
    job: 9,
    verb: 'build',
    state: 'finished',
    status: 'succeeded',
    begunAt: 900,
    startedAt: 1000,
    finishedAt: 3000,
    durationMs: 2000,
    trigger: 'cli',
    members: [{ member: '.', name: 'demo', status: 'succeeded', durationMs: 1900, steps: [{ step: 'compile', stage: 'build', status: 'cached' }] }],
    diagnostics: [{ member: '.', step: 'compile', diagnostic: { severity: 'warning', message: 'w' } }],
  });
  assert.equal(single.id, '4@/w');
  assert.equal(single.kind, 'build');
  assert.equal(single.dir, '/w');
  assert.equal(single.projectId, projectIdOf('/w'));
  assert.equal(single.millis, 2000);
  assert.equal(single.success, true);
  assert.equal(single.running, false);
  assert.equal(single.jid, undefined, 'a finished record names no live job');
  assert.deepEqual(single.tasks, [{ name: 'compile', stage: 'build', status: 'success', millis: 0 }]);
  assert.equal(single.modules, undefined);

  const multi = historyRecord({
    workspace: '/w',
    buildNumber: 5,
    job: 10,
    verb: 'test',
    state: 'running',
    begunAt: 900,
    members: [
      { member: 'a', name: 'a', status: 'succeeded', durationMs: 5, steps: [{ step: 'test', status: 'succeeded', durationMs: 5 }] },
      { member: 'b', name: 'b', steps: [{ step: 'test', status: 'running' }] },
    ],
  });
  assert.equal(multi.running, true);
  assert.equal(multi.jid, 10);
  assert.deepEqual(multi.modules.map((m) => [m.dir, m.finished, m.success]), [
    ['/w/a', true, true],
    ['/w/b', false, false],
  ]);

  const cards = seedFromHistory([], historyRecords([single, multi, null, 'x']));
  assert.equal(cards.length, 2);
  assert.ok(cards.some((c) => c.id === 10 && c.state === 'running'), 'the running record is the live job\'s card');
  assert.ok(cards.some((c) => c.historyId === '4@/w' && c.state === 'finished'));
  assert.deepEqual(historyRecords({ records: [single] }).length, 1);
  assert.deepEqual(historyRecords(undefined), []);
  const legacy = { id: 'r', millis: 5, modules: [] };
  assert.equal(historyRecord(legacy), legacy, 'a row already in the view\'s shape passes');
});

test('a project id is short, stable and per workspace', () => {
  assert.equal(projectIdOf('/w'), projectIdOf('/w'));
  assert.notEqual(projectIdOf('/w'), projectIdOf('/x'));
  assert.match(projectIdOf('/home/me/src/demo'), /^[0-9a-f]{12}$/);
  assert.equal(projectIdOf(''), null);
});

test('daemon/status becomes the Admin view\'s fields, the epoch from the header first', () => {
  const r = {
    version: '0.1.0',
    pid: 4,
    startedAt: 1700,
    identity: { id: 'abc', label: 'laptop' },
    draining: false,
    activeRequests: 2,
    jobs: [
      { job: 1, verb: 'build', dir: '/w', state: 'live', since: 1 },
      { job: 2, verb: 'test', dir: '/w', state: 'queued', since: 2 },
    ],
    memory: { rssBytes: 100, budgetBytes: 1000, leasedBytes: 250 },
    host: { cores: 8, totalMemoryBytes: 16, availableMemoryBytes: 4, cpuLoad: 0.5, loadAverage: 1.5 },
    packs: [{ pack: 'go', state: 'ready', pid: 9 }],
    workers: { busy: 1, idle: 2 },
    http: { url: 'http://127.0.0.1:8910/' },
  };
  const v = statusView(r, '0.1.0@1700');
  assert.equal(v.engineEpoch, '0.1.0@1700');
  assert.equal(statusView(r).engineEpoch, '0.1.0@1700', 'derived when the header is absent');
  assert.equal(v.availableProcessors, 8);
  assert.equal(v.systemCpuLoad, 0.5);
  assert.equal(v.systemLoadAverage, 1.5);
  assert.equal(v.rssBytes, 100);
  assert.equal(v.memoryBudgetBytes, 1000);
  assert.equal(v.memoryLeasedBytes, 250);
  assert.equal(v.activeBuildPlans, 1);
  assert.equal(v.queuedJobs, 1);
  assert.deepEqual(v.packHosts, [{ pack: 'go', state: 'ready', pid: 9 }]);
  assert.equal(v.httpUrl, 'http://127.0.0.1:8910/');
  assert.equal(v.identity.id, 'abc', 'the result\'s own fields stay');
  assert.equal(statusView(undefined).activeBuildPlans, 0);
});

test('the page calls only the routes jkd serves', () => {
  for (const p of [
    '/api/identity', '/api/status', '/api/jobs', '/api/jobs/3', '/api/jobs/3/cancel', '/api/jobs/3/events',
    '/api/cancel', '/api/events', '/api/events/abc', '/api/project?dir=/w', '/api/history', '/api/history?since=4',
    '/api/history/r1', '/api/history/r1/details', '/api/config', '/api/toolchains', '/api/decisions', '/api/decisions/d1',
  ]) {
    assert.ok(served(p), p);
  }
  for (const p of ['/api/log', '/api/cache', '/api/metrics', '/api/stats', '/api/project/file', '/api/forms/new-project', '/api/engines', '/api/history/a/b/c']) {
    assert.ok(!served(p), p);
  }
});
