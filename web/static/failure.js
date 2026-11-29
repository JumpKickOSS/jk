// SPDX-License-Identifier: Apache-2.0
// Failure diagnostics → the report models the fail-report component renders: the test-failure
// report (with the AssertJ expected/actual split) and the located report every pack's diagnostic
// with a location gets, both from the wire Diagnostic's structured fields.

import { shortTestLabel, simpleTypeName } from './label.js';

/**
 * Parse AssertJ-style messages into { desc, expected, actual } or null.
 * Matches CLI {@code tryPaintAssertJ}.
 */
export function parseAssertJMessage(message) {
  if (!message) return null;
  let rest = String(message).trim();
  let desc = null;
  if (rest.startsWith('[')) {
    const close = rest.indexOf(']');
    if (close > 0) {
      desc = rest.slice(1, close).trim();
      rest = rest.slice(close + 1).trim();
    }
  }
  let m = rest.match(/^expected:\s*([^\n]+?)\s*\n\s*but was:\s*([^\n]+?)\s*$/i);
  if (!m) {
    m = rest.match(/^expected:\s*(.+?)\s+but was:\s*(.+?)\s*$/i);
  }
  if (!m) return null;
  return { desc, expected: stripValueQuotes(m[1].trim()), actual: stripValueQuotes(m[2].trim()) };
}

function stripValueQuotes(v) {
  if (!v) return '';
  const s = v.trim();
  if (s.length >= 2) {
    const a = s[0];
    const b = s[s.length - 1];
    if ((a === '"' && b === '"') || (a === "'" && b === "'")) return s.slice(1, -1);
    if (a === '<' && b === '>') return s.slice(1, -1);
  }
  return s;
}

/**
 * Build a structured report model for a test-failure diagnostic (CLI flat report, no rail).
 * Non-test-failure diags return null — callers keep the legacy one-line render.
 *
 * @param {object} d normalized diagnostic
 * @param {{ count?: number, showHeader?: boolean }} [opts]
 *  {@code count} — total test failures in the module (header "N test failed").
 *  {@code showHeader} — false for subsequent failures in the same module so only the first
 *  report carries {@code ✘ Test failure in … › N tests failed} (CLI multi-failure parity).
 */
export function testFailureReport(d, opts) {
  if (!d || d.code !== 'test-failure') return null;
  const count = opts && opts.count > 0 ? opts.count : 1;
  const showHeader = !opts || opts.showHeader !== false;
  const assertj = parseAssertJMessage(d.message);
  const simpleEx = simpleTypeName(d.exceptionClass);
  const label = shortTestLabel(d);
  const snippet = Array.isArray(d.snippet) ? d.snippet : [];
  const errorLine = d.line > 0 ? d.line : 0;
  const rows = snippetRows(snippet, d.snippetStart, errorLine);
  return {
    module: d.module || '',
    count,
    showHeader,
    label,
    assertj,
    message: d.message || '',
    file: d.file || '',
    line: errorLine,
    exceptionClass: simpleEx,
    rows,
    // CLI paints `at …` frames when there is no snippet; hide them when source is present.
    frames: d.file && snippet.length ? [] : stackFrameLines(d.stack),
  };
}

/**
 * Gutter rows for a snippet: its lines numbered from {@code start} (1 when absent), the
 * {@code errorLine} marked, each padded to the widest line.
 */
function snippetRows(lines, start, errorLine) {
  const snippet = Array.isArray(lines) ? lines : [];
  const first = start > 0 ? start : 1;
  let maxCode = 0;
  for (const line of snippet) maxCode = Math.max(maxCode, String(line).length);
  // Gutter sizes to the widest line number: a fixed 4ch overflows at five digits.
  const gutter = Math.max(4, String(first + Math.max(0, snippet.length - 1)).length);
  return snippet.map((code, i) => {
    const num = first + i;
    const text = String(code);
    return {
      num,
      gutter: String(num).padStart(gutter, ' '),
      error: errorLine > 0 && num === errorLine,
      code: text,
      pad: Math.max(0, maxCode - text.length),
    };
  });
}

/** {@code at …} / {@code ... N more} lines from a printStackTrace string. */
export function stackFrameLines(stack) {
  if (!stack) return [];
  const out = [];
  for (const line of String(stack).split('\n')) {
    const t = line.trimStart();
    if (t.startsWith('at ') || t.startsWith('...')) out.push(line);
  }
  return out;
}

/** True when the diagnostic should use the rich test-failure report. */
export function isTestFailureDiag(d) {
  return !!(d && d.code === 'test-failure');
}

/**
 * True when a diagnostic that is not a test failure names a file (the wire Diagnostic's
 * {@code location}): it gets the located report, from any pack. The rest stay one-liners.
 */
export function isLocatedDiag(d) {
  return !!(d && !isTestFailureDiag(d) && d.file);
}

/**
 * The located report model for a diagnostic with a file: header, message, {@code file:line:col},
 * and the pack's snippet when it sent one. Built from the structured fields alone; the message
 * text is shown, never parsed. Null for a diagnostic without a file.
 *
 * @param {object} d normalized diagnostic
 * @param {{ showHeader?: boolean, module?: string }} [opts]
 */
export function locatedReport(d, opts) {
  if (!isLocatedDiag(d)) return null;
  const sev = d.severity || 'error';
  const line = d.line > 0 ? d.line : 0;
  return {
    kind: 'located',
    showHeader: !opts || opts.showHeader !== false,
    headerLabel: sev.charAt(0).toUpperCase() + sev.slice(1),
    module: (opts && opts.module) || d.module || '',
    code: d.code || '',
    message: d.message || '',
    file: d.file,
    line,
    col: d.col > 0 ? d.col : 0,
    rows: snippetRows(d.snippet, d.snippetStart, line),
  };
}
