import type { Diagnostic, Snippet } from '../protocol/wire';
import { simpleName, testLabel } from './label';
import { memberName } from './outcome';
import type { MemberRun, RunDiagnostic } from './run';

// A run's errors as the reports a page draws, from the fields the pack filled in. The message is
// shown, not read, but for the two values an assertion compares.

/** A line of source beside a failure. */
export interface SourceRow {
  number: number;
  code: string;
  /** The line the failure names. */
  error: boolean;
}

interface Report {
  /** The member it is in, for the head of the first report of its sort in it; absent on the others. */
  head?: { member: string; label: string };
  message: string;
  file: string;
  /** 0 when the pack named none. */
  line: number;
  col: number;
  rows: SourceRow[];
}

/** A failed test. */
export interface TestReport extends Report {
  kind: 'test';
  label: string;
  comparison?: Comparison;
  exception: string;
  /** The stack's frames, when there is no source to show instead. */
  frames: string[];
}

/** An error that names a place in a file. */
export interface LocatedReport extends Report {
  kind: 'located';
  code: string;
}

/** Any other error: its message. */
export interface PlainReport {
  kind: 'plain';
  step: string;
  message: string;
}

export type FailureReport = TestReport | LocatedReport | PlainReport;

/** The report of one of a member's errors. */
export function reportOf(member: MemberRun, item: RunDiagnostic): FailureReport {
  const d = item.diagnostic;
  const kind = kindOf(d);
  if (kind === 'plain') return { kind, step: item.step, message: d.message };
  const same = member.diagnostics.filter((x) => kindOf(x.diagnostic) === kind);
  const line = d.location?.line ?? 0;
  const base = {
    message: d.message,
    file: d.location?.file ?? '',
    line,
    col: d.location?.col ?? 0,
    rows: sourceRows(d.snippet, line),
    ...(same[0]?.id === item.id && { head: { member: memberName(member), label: headLabel(d, same.length) } }),
  };
  if (!d.test) return { ...base, kind: 'located', code: d.code ?? '' };
  const comparison = comparisonOf(d.message);
  return {
    ...base,
    kind: 'test',
    label: testLabel(d.test, d.worker),
    exception: simpleName(d.exception ?? ''),
    frames: base.file && base.rows.length > 0 ? [] : stackFrames(d.stack ?? ''),
    ...(comparison && { comparison }),
  };
}

function kindOf(d: Diagnostic): FailureReport['kind'] {
  if (d.test) return 'test';
  return d.location ? 'located' : 'plain';
}

function headLabel(d: Diagnostic, count: number): string {
  if (d.test) return `${count} ${count === 1 ? 'test' : 'tests'} failed`;
  return d.severity.charAt(0).toUpperCase() + d.severity.slice(1);
}

function sourceRows(snippet: Snippet | undefined, line: number): SourceRow[] {
  const start = snippet?.start || 1;
  return (snippet?.lines ?? []).map((code, i) => ({ number: start + i, code, error: start + i === line }));
}

/** The `at …` and `... 12 more` lines of a stack trace. */
export const stackFrames = (stack: string): string[] => stack.split('\n').filter((l) => /^\s*(at |\.\.\.)/.test(l));

/** What an assertion compared, and what it says of it. */
export interface Comparison {
  about: string;
  expected: string;
  actual: string;
}

/** `[about] expected: 1 but was: 2`, on one line or two, as its parts. */
export function comparisonOf(message: string): Comparison | undefined {
  const [, about = '', rest = ''] = /^\s*(?:\[([^\]]+)\])?\s*([\s\S]*?)\s*$/.exec(message) ?? [];
  const m =
    /^expected:\s*([^\n]+?)\s*\n\s*but was:\s*([^\n]+)$/i.exec(rest) ?? /^expected:\s*(.+?)\s+but was:\s*(.+)$/i.exec(rest);
  if (!m) return undefined;
  return { about: about.trim(), expected: unquoted(m[1] ?? ''), actual: unquoted(m[2] ?? '') };
}

const unquoted = (value: string): string => /^(?:"(.*)"|'(.*)'|<(.*)>)$/.exec(value)?.slice(1).find((v) => v !== undefined) ?? value;

/** The note a link into a file carries to the line it opens at: what was compared, or what was said. */
export function noteOf(report: TestReport | LocatedReport): string {
  if (report.kind === 'located') return report.message;
  const c = report.comparison;
  const lines = c ? [c.about, `Expected: ${c.expected}`, `But was: ${c.actual}`] : [report.exception, report.message];
  return lines.filter(Boolean).join('\n');
}

/**
 * A failure's file as a path from its workspace's root, where the page's file viewer can open it;
 * undefined when it lies outside, or is a bare name, which could be any of several. A pack names a
 * file from its member's directory, or by its whole path.
 */
export function workspacePath(workspace: string, member: string, file: string): string | undefined {
  const slashed = (path: string) => path.replace(/\\/g, '/').replace(/\/+$/, '');
  const root = slashed(workspace);
  let path = slashed(file);
  if (path.startsWith('/') || /^[A-Za-z]:\//.test(path)) {
    if (!root || !path.startsWith(`${root}/`)) return undefined;
    path = path.slice(root.length + 1);
  } else if (!path.includes('/')) {
    return undefined;
  } else if (member.startsWith('@')) {
    return undefined; // a member included from outside the workspace
  } else if (member !== '.') {
    path = `${member}/${path}`;
  }
  return path.split('/').includes('..') ? undefined : path;
}
