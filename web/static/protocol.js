// SPDX-License-Identifier: Apache-2.0
// The client contract as the dashboard reads it: jkd's job events (protocol/schema
// client-events), its build records and its daemon/status result, translated into the shapes the
// view layer folds (fold.js, outcome.js, status.js). This is the one module that knows both
// vocabularies; nothing else reads a jkd wire name. Pure functions and one small per-job state, so
// node --test covers it headlessly.
//
// The new wire, in short (protocol/README.md): every job event carries `job` and `seq` (no `jid`),
// a member is its workspace-relative directory (`.` for the root, no absolute `dir` per event),
// durations are `…Ms`, and the job's last event is `job-finished` with the JobOutcome.

import { EVENT, SSE } from './wire.js';

/** jkd's job event types (protocol/events.go). */
export const JOB = Object.freeze({
  queued: 'job-queued',
  started: 'job-started',
  suspended: 'job-suspended',
  resumed: 'job-resumed',
  finished: 'job-finished',
  phase: 'phase',
  note: 'note',
  plan: 'plan',
  memberStarted: 'member-started',
  memberFinished: 'member-finished',
  stepStarted: 'step-started',
  stepProgress: 'step-progress',
  stepLabel: 'step-label',
  stepWaiting: 'step-waiting',
  stepFinished: 'step-finished',
  output: 'output',
  diagnostic: 'diagnostic',
  testContainer: 'test-container',
  testCase: 'test-case',
  progress: 'progress',
  eta: 'eta',
  holdStarted: 'hold-started',
  holdEnded: 'hold-ended',
  clockGap: 'clock-gap',
  downloads: 'downloads',
});

/**
 * The dashboard stream's own frames (GET /api/events beside the job events): vitals, the decision
 * queue, the tab's presence ping and notifications, the bell, the session log.
 */
export const DASHBOARD = Object.freeze({
  status: 'status',
  cache: 'cache',
  decision: 'decision',
  presence: 'presence',
  notify: 'notify',
  notice: 'notice',
  session: 'session',
  episode: 'episode',
  action: 'action',
});

const JOB_TYPES = new Set(Object.values(JOB));

/** True for a jkd job event type. */
export function isJobEvent(type) {
  return JOB_TYPES.has(type);
}

/** The root member. */
export const ROOT = '.';

/**
 * The view's key for a member's row: the root is the single-plan row ('' — one row, as a
 * single-project build has), any other member its absolute directory under the job's checkout, so
 * failure links resolve against the checkout (paths.js codePathForFailure).
 */
export function memberKey(member, checkout) {
  if (!member || member === ROOT) return '';
  if (!checkout) return member;
  return checkout.replace(/[\\/]+$/, '') + '/' + member;
}

/** A step-finished / record step status → the view's step state input (outcome.js stepState). */
export function stepStatus(status) {
  switch (status) {
    case 'succeeded':
    case 'cached':
      return 'success';
    case 'failed':
    case 'interrupted':
      return 'failed';
    case 'cancelled':
      return 'cancelled';
    case 'skipped':
      return 'skipped';
    default:
      return 'running';
  }
}

/** A neutral test id → `Container > Nested#case`, the view's one-line test name. */
export function testName(test) {
  if (!test) return '';
  const container = Array.isArray(test.container) ? test.container.join(' > ') : '';
  return test.case ? (container ? container + '#' + test.case : test.case) : container;
}

/**
 * A wire Diagnostic (with the member and step that reported it) → the view's flat diagnostic, as
 * fold.js normalizeDiagnostic reads it. A diagnostic naming a test is a test failure.
 */
export function flatDiagnostic(diag, { member, step, checkout } = {}) {
  const d = diag || {};
  const loc = d.location || {};
  const test = d.test || null;
  const out = {
    dir: memberKey(member, checkout),
    task: step || '',
    severity: d.severity || 'error',
    code: test ? 'test-failure' : d.code || '',
    message: d.message || '',
    file: loc.file || '',
    exceptionClass: d.exception || '',
    stack: d.stack || '',
    worker: typeof d.worker === 'number' ? d.worker : 0,
  };
  if (typeof loc.line === 'number') out.line = loc.line;
  if (typeof loc.col === 'number') out.col = loc.col;
  if (d.snippet && Array.isArray(d.snippet.lines)) {
    out.snippet = d.snippet.lines;
    out.snippetStart = d.snippet.start || 0;
  }
  if (test) {
    out.test = testName(test);
    out.testClass = Array.isArray(test.container) ? test.container[test.container.length - 1] || '' : '';
    out.method = test.case || '';
  }
  return out;
}

/**
 * Translates one job event at a time into the view's events. It remembers, per job, what later
 * events leave out: the checkout (job-started), members' names and steps' stages (plan), and the
 * ETA's range (eta, carried on the next progress). One instance lives for the page.
 */
export function createAdapter() {
  /** @type {Map<number, {dir: string, names: Map<string,string>, stages: Map<string,string>, low?: number, high?: number}>} */
  const jobs = new Map();
  const state = (job) => {
    let s = jobs.get(job);
    if (!s) {
      s = { dir: '', names: new Map(), stages: new Map() };
      jobs.set(job, s);
    }
    return s;
  };

  /** {type, data} in jkd's vocabulary → zero or more {type, data} in the view's. */
  function translate(type, data) {
    const d = data || {};
    const jid = d.job;
    if (jid == null) return [];
    const s = state(jid);
    const key = (member) => memberKey(member, s.dir);
    const stage = (member, step) => s.stages.get((member || ROOT) + '\u0000' + step) || '';
    const at = typeof d.t === 'number' && d.t > 0 ? { startedAt: d.t } : {};
    switch (type) {
      case JOB.queued:
        return [{ type: SSE.requestQueued, data: { jid, kind: 'build', dir: '', ahead: d.ahead || 0, reason: d.reason || '' } }];
      case JOB.started: {
        s.dir = d.dir || '';
        const out = [
          {
            type: SSE.requestStart,
            data: { jid, kind: d.verb || 'build', dir: s.dir, buildNumber: d.buildNumber || null, ...at },
          },
        ];
        if (typeof d.etaMs === 'number' && d.etaMs > 0) out.push({ type: EVENT.eta, data: { jid, millis: d.etaMs } });
        return out;
      }
      case JOB.plan:
        for (const m of d.members || []) {
          if (m.name) s.names.set(m.member || ROOT, m.name);
          for (const st of m.steps || []) {
            if (st.stage) s.stages.set((m.member || ROOT) + '\u0000' + st.step, st.stage);
          }
        }
        return [{ type: SSE.plan, data: { jid, weight: d.weight || 0 } }];
      case JOB.memberStarted:
        return [{ type: EVENT.moduleStart, data: { jid, dir: key(d.member), coord: s.names.get(d.member || ROOT) || null } }];
      case JOB.memberFinished: {
        const status = d.status || '';
        return [
          {
            type: EVENT.moduleFinish,
            data: {
              jid,
              dir: key(d.member),
              coord: s.names.get(d.member || ROOT) || null,
              success: status === 'succeeded' || status === 'skipped',
              didWork: status !== 'skipped',
              cancelled: status === 'cancelled',
              millis: typeof d.durationMs === 'number' ? d.durationMs : null,
            },
          },
        ];
      }
      case JOB.stepStarted:
        return [{ type: EVENT.taskStart, data: { jid, dir: key(d.member), task: d.step, stage: stage(d.member, d.step) } }];
      case JOB.stepLabel:
        return [{ type: EVENT.label, data: { jid, dir: key(d.member), task: d.step, stage: stage(d.member, d.step), label: d.text || '' } }];
      case JOB.stepWaiting:
        return [
          {
            type: EVENT.label,
            data: { jid, dir: key(d.member), task: d.step, stage: stage(d.member, d.step), label: d.for ? 'waiting for ' + d.for : 'waiting' },
          },
        ];
      case JOB.stepProgress:
        return [{ type: EVENT.progress, data: { jid, dir: key(d.member), numerator: d.done || 0, denominator: d.total || 0 } }];
      case JOB.stepFinished:
        return [
          {
            type: EVENT.taskFinish,
            data: {
              jid,
              dir: key(d.member),
              task: d.step,
              stage: stage(d.member, d.step),
              status: stepStatus(d.status),
              millis: typeof d.durationMs === 'number' ? d.durationMs : undefined,
            },
          },
        ];
      case JOB.output:
        return typeof d.line === 'string' ? [{ type: EVENT.output, data: { jid, dir: key(d.member), line: d.line } }] : [];
      case JOB.diagnostic: {
        const flat = flatDiagnostic(d.diagnostic, { member: d.member, step: d.step, checkout: s.dir });
        if (flat.severity !== 'error') return []; // warnings and notes stay in the record and the CLI
        return [{ type: EVENT.error, data: { jid, ...flat } }];
      }
      case JOB.progress: {
        const total = d.total || 0;
        const out = { jid, numerator: d.done || 0, denominator: total };
        if (total > 0) out.progress = Math.min(100, (100 * (d.done || 0)) / total);
        if (typeof d.remainingMs === 'number') out.remainingMs = d.remainingMs;
        if (s.low != null && s.high != null) {
          out.etaLowMs = s.low;
          out.etaHighMs = s.high;
        }
        return [{ type: EVENT.workspaceProgress, data: out }];
      }
      case JOB.eta:
        if (typeof d.lowMs === 'number' && typeof d.highMs === 'number') {
          s.low = d.lowMs;
          s.high = d.highMs;
        }
        return typeof d.remainingMs === 'number' ? [{ type: EVENT.eta, data: { jid, millis: d.remainingMs } }] : [];
      // A memory hold and a user's suspend both stop the countdown where it stands.
      case JOB.holdStarted:
      case JOB.suspended:
        return [{ type: EVENT.holdStart, data: { jid } }];
      case JOB.holdEnded:
      case JOB.resumed:
        return [{ type: EVENT.holdEnd, data: { jid } }];
      case JOB.clockGap:
        return [{ type: EVENT.suspended, data: { jid, suspendedMs: d.gapMs || 0 } }];
      case JOB.downloads: {
        const files = d.files || 0;
        const settled = d.settled || 0;
        const rows = (d.rows || []).map((r) => ({
          label: r.name || '',
          read: r.bytes || 0,
          total: typeof r.totalBytes === 'number' ? r.totalBytes : -1,
        }));
        return [
          {
            type: EVENT.downloads,
            data: { jid, files, settled, planned: files, bytes: d.bytes || 0, inflight: Math.max(0, files - settled), rows },
          },
        ];
      }
      case JOB.finished: {
        const o = d.outcome || {};
        jobs.delete(jid);
        return [
          {
            type: SSE.requestFinish,
            data: {
              jid,
              success: o.status === 'succeeded',
              cancelled: o.status === 'cancelled',
              millis: typeof o.durationMs === 'number' ? o.durationMs : null,
              buildNumber: o.buildNumber || null,
            },
          },
        ];
      }
      default:
        // phase, note, test-case, test-container and anything newer: nothing the cards draw yet.
        return [];
    }
  }

  return {
    translate,
    /** Forget every job (a fresh stream, after an outage). */
    reset: () => jobs.clear(),
  };
}

/**
 * A short stable id for a workspace path: the project route's `#project/<id>`. jkd's records name
 * their workspace by path; the dashboard's routes want one segment.
 */
export function projectIdOf(workspace) {
  const s = String(workspace || '');
  if (!s) return null;
  // FNV-1a, 64-bit in two halves: deterministic and plenty for a person's set of checkouts.
  let h1 = 0x811c9dc5;
  let h2 = 0x01000193;
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i);
    h1 = Math.imul(h1 ^ c, 0x01000193) >>> 0;
    h2 = Math.imul(h2 ^ c, 0x811c9dc5) >>> 0;
  }
  return (h1.toString(16).padStart(8, '0') + h2.toString(16).padStart(8, '0')).slice(0, 12);
}

/**
 * One jkd build record (internal/journal Record) → the history row the view seeds cards from
 * (fold.js historyCard). A row already in the view's shape (it has `millis` or `modules`) passes.
 */
export function historyRecord(rec) {
  if (!rec || typeof rec !== 'object') return null;
  if ('millis' in rec || 'modules' in rec || 'tasks' in rec) return rec;
  const checkout = rec.workspace || rec.dir || '';
  const running = rec.state === 'running';
  const status = rec.status || '';
  const members = Array.isArray(rec.members) ? rec.members : [];
  const toTasks = (steps) =>
    (steps || []).map((st) => ({
      name: st.step,
      stage: st.stage || '',
      status: stepStatus(st.status),
      millis: typeof st.durationMs === 'number' ? st.durationMs : st.status === 'cached' ? 0 : undefined,
    }));
  const row = {
    id: rec.id || (rec.buildNumber ? String(rec.buildNumber) + '@' + checkout : String(rec.begunAt || '')),
    kind: rec.verb || 'build',
    dir: checkout,
    projectId: projectIdOf(checkout),
    buildNumber: rec.buildNumber || null,
    trigger: rec.trigger || null,
    session: rec.session || null,
    startedAt: rec.startedAt || rec.begunAt || null,
    finishedAt: rec.finishedAt || null,
    millis: typeof rec.durationMs === 'number' ? rec.durationMs : null,
    suspendedMillis: rec.suspendedMs || 0,
    running,
    success: running ? undefined : status === 'succeeded',
    cancelled: status === 'cancelled',
    tests: rec.tests || null,
    diagnostics: (rec.diagnostics || []).map((x) =>
      flatDiagnostic(x.diagnostic, { member: x.member, step: x.step, checkout: members.length === 1 && members[0].member === ROOT ? '' : checkout }),
    ),
  };
  if (running && typeof rec.job === 'number') row.jid = rec.job;
  if (members.length === 1 && (members[0].member || ROOT) === ROOT) {
    row.tasks = toTasks(members[0].steps);
    for (const dg of row.diagnostics) dg.dir = '';
  } else {
    row.modules = members.map((m) => ({
      dir: memberKey(m.member, checkout),
      coord: m.name || null,
      finished: !!m.status,
      success: m.status === 'succeeded' || m.status === 'skipped',
      didWork: m.status !== 'skipped',
      cancelled: m.status === 'cancelled',
      millis: typeof m.durationMs === 'number' ? m.durationMs : null,
      tasks: toTasks(m.steps),
    }));
  }
  return row;
}

/** GET /api/history's body (an array, or `{records: [...]}`) → view rows, malformed ones dropped. */
export function historyRecords(body) {
  const list = Array.isArray(body) ? body : body && Array.isArray(body.records) ? body.records : [];
  return list.map(historyRecord).filter(Boolean);
}

/**
 * daemon/status's result (StatusResult) → the fields the Admin view and footer read, beside the
 * result's own. Absent facts stay absent; the view hides what it is not given.
 */
export function statusView(result, epoch) {
  const r = result || {};
  const host = r.host || {};
  const mem = r.memory || {};
  const jobs = Array.isArray(r.jobs) ? r.jobs : [];
  const view = { ...r };
  if (epoch) view.daemonEpoch = epoch;
  else if (r.version && r.startedAt) view.daemonEpoch = r.version + '@' + r.startedAt;
  if (typeof host.cores === 'number') view.availableProcessors = host.cores;
  if (typeof host.totalMemoryBytes === 'number') view.totalMemoryBytes = host.totalMemoryBytes;
  if (typeof host.availableMemoryBytes === 'number') view.availableMemoryBytes = host.availableMemoryBytes;
  if (typeof host.cpuLoad === 'number') view.systemCpuLoad = host.cpuLoad;
  if (typeof host.loadAverage === 'number') view.systemLoadAverage = host.loadAverage;
  if (typeof mem.rssBytes === 'number') view.rssBytes = mem.rssBytes;
  view.memoryBudgetBytes = mem.budgetBytes || 0;
  view.memoryLeasedBytes = mem.leasedBytes || 0;
  view.activeBuildPlans = jobs.filter((j) => j.state !== 'queued').length;
  view.queuedJobs = jobs.filter((j) => j.state === 'queued').length;
  view.packHosts = Array.isArray(r.packs) ? r.packs : [];
  view.workerCounts = r.workers || null;
  if (r.http && r.http.url) view.httpUrl = r.http.url;
  return view;
}
