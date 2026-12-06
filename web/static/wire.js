// SPDX-License-Identifier: Apache-2.0
// The view's own event vocabulary: the names fold.js, the console and the chrome switch on. jkd's
// wire names live in protocol.js, which translates job events into these (api.js runs it on every
// frame), so the fold layer and its suites stayed as they were when the dashboard moved from the
// Java daemon to jkd. The dashboard-only frames (`status`, `cache`, `decision`, `presence`,
// `notify`, `notice`, the session log) are the same name on the wire and here.

/** Build activity, as the cards fold it (protocol.js produces these from jkd's job events). */
export const EVENT = Object.freeze({
  moduleStart: 'module-start',
  taskStart: 'task-start',
  taskFinish: 'task-finish',
  label: 'label',
  progress: 'progress',
  workspaceProgress: 'workspace-progress',
  holdStart: 'hold-start',
  holdEnd: 'hold-end',
  suspended: 'suspended',
  eta: 'eta',
  output: 'output',
  error: 'error',
  buildplanFinish: 'buildplan-finish',
  moduleFinish: 'module-finish',
  status: 'status',
  downloads: 'downloads',
});

/**
 * A run's lifecycle as the cards fold it (from job-queued / job-started / job-finished), and the
 * dashboard stream's own frames: `decision`, `presence` / `notify` (the stream's id and ping, and a
 * browser notification to show), `notice` (the bell), `cache`.
 */
export const SSE = Object.freeze({
  requestQueued: 'request-queued',
  requestStart: 'request-start',
  requestFinish: 'request-finish',
  runSnapshot: 'run-snapshot',
  plan: 'plan',
  cache: 'cache',
  decision: 'decision',
  presence: 'presence',
  notify: 'notify',
  notice: 'notice',
});

/**
 * The session log's dashboard-only frames: a session started, went idle or changed its current
 * episode; an episode started, was retitled or settled; one non-run MCP action.
 */
export const LOG = Object.freeze({
  session: 'session',
  episode: 'episode',
  action: 'action',
});

