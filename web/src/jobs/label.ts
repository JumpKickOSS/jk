import type { TestId } from '../protocol/wire';
import { stagesOf } from './outcome';
import type { MemberRun } from './run';

// The text beside a running step and at the head of a failure. The terminal shortens the same
// strings the same way.

/** What a member's running step is doing; '' when none says. The latest stage speaks for the member. */
export function liveDetail(member: MemberRun): string {
  for (const stage of stagesOf(member).reverse()) {
    const step = stage.steps.findLast((s) => s.state === 'running' && s.message !== '');
    if (stage.state === 'running' && step) return detail(member.name, step.message);
  }
  return '';
}

/** A step's message without its member's name before it (`core :: `), and without package names. */
export function detail(member: string | undefined, message: string): string {
  const text = message.trim();
  return shortLabel(member && text.startsWith(`${member} :: `) ? text.slice(member.length + 4).trim() : text);
}

/** What a piece of a step's detail is, for its colour. */
export type SegmentKind = 'number' | 'path' | 'coord' | 'name' | 'plain' | 'bar-full' | 'bar-empty';

export interface Segment {
  text: string;
  kind: SegmentKind;
}

/** A detail cut into its coloured pieces. */
export function segmentsOf(text: string): Segment[] {
  const [body, worker] = splitWorker(shortLabel(text));
  const segments = transferSegments(body) ?? proseSegments(body);
  if (worker) segments.push({ text: worker, kind: 'plain' });
  return segments;
}

/** `installing toolchain:go:1.25 ▰▰▰▰▰▱▱▱▱▱ 50%`: a download or an install of a named thing. */
const TRANSFER = /^(downloading|installing) (.+?)(?: ([▰▱]+) (\d+%))?$/;

function transferSegments(text: string): Segment[] | undefined {
  const [, verb, name, bar, percent] = TRANSFER.exec(text.trim()) ?? [];
  if (!verb || !name) return undefined;
  const segments: Segment[] = [
    { text: `${verb} `, kind: 'plain' },
    { text: name, kind: 'name' },
  ];
  if (bar && percent) {
    segments.push({ text: ' ', kind: 'plain' });
    const full = bar.replace(/▱+$/, '');
    if (full) segments.push({ text: full, kind: 'bar-full' });
    if (full.length < bar.length) segments.push({ text: bar.slice(full.length), kind: 'bar-empty' });
    segments.push({ text: ` ${percent}`, kind: 'plain' });
  }
  return segments;
}

const PROSE =
  /(?<number>\b\d+(?:\.\d+)?\b)|(?<path>(?:~\/|\/|\.\/|\.\.\/)[\w./+-]+)|(?<coord>\b[\w.-]+:[\w.-]+(?::[\w.-]+)?\b)|(?<plain>\S+|\s+)/g;

function proseSegments(text: string): Segment[] {
  return [...text.matchAll(PROSE)].map((m) => {
    const kinds = ['number', 'path', 'coord'] as const;
    return { text: m[0], kind: kinds.find((k) => m.groups?.[k] !== undefined) ?? 'plain' };
  });
}

/** A label and the ` [w2]` after it, which names the worker that said it. */
function splitWorker(text: string): [string, string] {
  const at = text.lastIndexOf('  [w');
  return at > 0 && text.endsWith(']') ? [text.slice(0, at), text.slice(at)] : [text, ''];
}

/** A type's name without its package. */
export const simpleName = (name: string): string => name.slice(name.lastIndexOf('.') + 1);

/**
 * A test's or a type's label without package names: `org.acme.FooTest.bar(java.nio.file.Path)` is
 * `FooTest.bar(Path)`. Prose, versions and file names stay as they are.
 */
export function shortLabel(text: string): string {
  const [body, worker] = splitWorker(text.trim());
  if (!isQualifiedName(body)) return body.trimEnd() + worker;
  const label = shortParameters(body.trim());
  const paren = label.indexOf('(');
  const end = paren < 0 ? label.length : paren;
  const dot = label.lastIndexOf('.', end - 1);
  if (dot <= 0 || dot >= label.length - 1) return label + worker;
  if (/^[a-z_<]/.test(label.slice(dot + 1, end))) {
    return `${simpleName(label.slice(0, dot))}.${label.slice(dot + 1)}${worker}`;
  }
  return simpleName(label.slice(0, end)) + label.slice(end) + worker;
}

/** Whether a text is a member's or a type's name: spaces only among its parameters. */
function isQualifiedName(text: string): boolean {
  const open = text.indexOf('(');
  const name = open < 0 ? text : text.slice(0, open);
  if (!/^[A-Za-z_$]/.test(text) || name.includes(' ')) return false;
  if (open >= 0) {
    const close = text.lastIndexOf(')');
    return close > open && !text.includes(' ', close) && (text.includes('.') || /^[A-Z]/.test(text));
  }
  return /^(?:[a-z][\w$]*\.)*[A-Z][\w$]*(?:\.[A-Za-z_][\w$]*)?$/.test(text) || /^[A-Z][^.]*$/.test(text);
}

/** `bar(java.nio.file.Path, int[])` as `bar(Path, int[])`. */
export function shortParameters(method: string): string {
  const open = method.indexOf('(');
  const close = method.lastIndexOf(')');
  if (open < 0 || close <= open) return method.trim();
  const inside = method.slice(open + 1, close).split(',');
  const short = inside.map((p) => p.trim().replace(/^.*\.(?=[^.[\]]+(?:\.\.\.|\[\])*$)/, ''));
  return `${method.slice(0, open).trim()}(${short.join(', ')})${method.slice(close + 1)}`;
}

/**
 * A failed test's label, and the worker it ran in: `FooTest.bar()` for a case of a type, and for
 * any other the last word of its container's path before the case, `store > TestAdd/empty`.
 */
export function testLabel(test: TestId, worker = 0): string {
  const label = caseLabel(test.container.at(-1) ?? '', shortParameters((test.case ?? '').split(' > ').at(-1) ?? ''));
  return worker > 0 ? `${label}  [w${worker}]` : label;
}

function caseLabel(container: string, method: string): string {
  if (!/^[\w$.]*$/.test(container)) {
    return [container.slice(container.lastIndexOf('/') + 1), method].filter(Boolean).join(' > ');
  }
  // The case may name its type itself: `org.acme.FooTest.bar()`.
  const paren = method.indexOf('(');
  const dot = method.lastIndexOf('.', paren < 0 ? undefined : paren);
  const own = dot > 0 && /^[a-z_<]/.test(method.slice(dot + 1));
  const type = simpleName(container || (own ? method.slice(0, dot) : ''));
  const name = own ? method.slice(dot + 1) : method;
  return [type, name && !name.includes('(') ? `${name}()` : name].filter(Boolean).join('.') || '?';
}
