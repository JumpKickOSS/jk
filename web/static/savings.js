// SPDX-License-Identifier: Apache-2.0
// What the cache, the code graph and the guards saved, as tiles: an episode's receipt on the
// console. The Projects panels and the status bar's running total read GET /api/stats, which jkd
// does not serve, and are gone.

import { count, fmtDuration } from './format.js';

/**
 * The time saved, marked as the estimate it is, and how much of it rests on measured times: the
 * cache hits the daemon had a measured time for, as a share of all it counted.
 */
export function savedTime(row) {
  const hits = row.estimatedSkips || 0;
  const measured = hits ? Math.round((100 * (row.coveredSkips || 0)) / hits) : null;
  return {
    value: '~' + fmtDuration(row.savedMillis || 0),
    note: measured == null ? 'estimate' : 'estimate · ' + measured + '% measured',
  };
}

/** A token count in a few characters: 950, 12k, 1.2M. */
export function fmtTokens(n) {
  const v = n || 0;
  if (Math.abs(v) >= 1e6) return (v / 1e6).toFixed(1) + 'M';
  if (Math.abs(v) >= 1e3) return Math.round(v / 1e3) + 'k';
  return String(v);
}

/** Millionths of a dollar as dollars: three decimals under one dollar, cents above. */
export function fmtUsd(micros) {
  const usd = (micros || 0) / 1e6;
  return Math.abs(usd) < 1 ? '$' + usd.toFixed(3)
    : '$' + usd.toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 2 });
}

/** How the tokens and dollars saved are estimated (docs/user/web.md). */
export const TOKENS_METHOD = 'https://github.com/JumpKickOSS/jk/blob/main/docs/user/web.md#tokens-and-dollars-saved';

/**
 * The tokens and dollars a row saved the agents, marked as the estimate they are, with the date of
 * the bench runs behind the tokens, of the API list prices behind the dollars, and the link to the
 * method; null for no row.
 */
export function tokensSaved(row) {
  if (!row) return null;
  const bench = row.ratesMeasured ? ' of ' + row.ratesMeasured : '';
  const date = row.pricesRetrieved ? ' of ' + row.pricesRetrieved : '';
  const unpriced = row.tokensUnpriced ? '; ' + fmtTokens(row.tokensUnpriced) + ' tokens on models with no price' : '';
  return {
    tokens: '~' + fmtTokens(row.tokensSaved),
    usd: '~' + fmtUsd(row.usdSavedMicros),
    tip: 'Estimate from bench runs' + bench + ', at API list prices' + date + unpriced,
    method: TOKENS_METHOD,
  };
}

/** One tile per figure, in the order `jk stats` prints them. */
export function savingsTiles(row) {
  if (!row) return [];
  const saved = savedTime(row);
  const tokens = tokensSaved(row);
  const stops = row.guardStops || 0;
  return [
    { key: 'saved', label: 'time avoided', value: saved.value, note: saved.note,
      tip: 'Build and test time the cache avoided: an estimate from each run’s cold-cache critical path' },
    { key: 'tokens', label: 'tokens saved', value: tokens.tokens, note: tokens.usd + ' · estimate', tip: tokens.tip,
      href: tokens.method },
    { key: 'steps', label: 'steps from cache', value: row.stepsSkipped || 0, note: (row.suitesSkipped || 0) + ' test suites',
      tip: 'Steps whose result came from the cache instead of running' },
    { key: 'classes', label: 'classes not re-run', value: row.testClassesNotRerun || 0,
      tip: 'Test classes a re-run left out because they passed under the same inputs' },
    { key: 'graph', label: 'code answers', value: row.graphCalls || 0,
      tip: 'Code questions an agent asked instead of reading files' },
    { key: 'refactorings', label: 'refactorings · edits',
      value: (row.refactorings || 0) + ' · ' + (row.edits || 0),
      tip: 'Refactorings the code graph applied and dependency edits made through jk' },
    { key: 'guards', label: 'guard stops', value: row.guardViolations || 0,
      note: stops ? 'in ' + stops + (stops === 1 ? ' run' : ' runs') : '',
      tip: 'Guard rules broken and stopped before a commit, each rule in each file counted once' },
  ];
}

/**
 * An episode's receipt (its `saved` row from /api/sessions/<id>): the panel's tiles for the
 * figures it counted, in the same order, then the tokens its agent counted when the daemon read
 * them; empty when it saved nothing yet.
 */
export function receiptTiles(row) {
  if (!row) return [];
  const counted = {
    saved: row.savedMillis,
    tokens: row.tokensSaved,
    steps: row.stepsSkipped,
    classes: row.testClassesNotRerun,
    graph: row.graphCalls,
    refactorings: (row.refactorings || 0) + (row.edits || 0),
    guards: row.guardViolations,
  };
  const tiles = savingsTiles(row).filter((t) => (counted[t.key] || 0) > 0);
  const tokens = row.tokens;
  if (tokens && tokens.total > 0) {
    tiles.push({ key: 'tokens', label: 'agent tokens', value: count(tokens.total),
      note: tokens.agent + '’s own count' + (tokens.wholeSession ? ', whole session' : ''),
      tip: 'Tokens the agent used in '
        + (tokens.wholeSession ? 'the whole session this episode ended in or after' : 'this episode')
        + ', read from its own session files: '
        + count(tokens.cacheRead || 0) + ' read from its cache, ' + count(tokens.output || 0) + ' output' });
  }
  return tiles;
}

export const savingsMethods = {
  receiptTiles,
};
