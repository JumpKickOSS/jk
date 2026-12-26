import { describe, expect, it } from 'vitest';
import type { Diagnostic } from '../protocol/wire';
import { comparisonOf, noteOf, reportOf, stackFrames, workspacePath, type LocatedReport, type TestReport } from './failure';
import { addDiagnostic, type MemberRun, type RunDiagnostic } from './run';

function member(...diagnostics: Diagnostic[]): MemberRun {
  const m: MemberRun = { member: 'app', name: 'app', state: 'failed', steps: [], diagnostics: [], activeAt: 0 };
  for (const d of diagnostics) addDiagnostic(m, 'go:vet', d);
  return m;
}

const reports = (...diagnostics: Diagnostic[]) => {
  const m = member(...diagnostics);
  return m.diagnostics.map((d) => reportOf(m, d));
};
const first = (d: Diagnostic) => reports(d)[0];

describe('a failed test', () => {
  const failure: Diagnostic = {
    severity: 'error',
    message: '[dogfood: hello]\nexpected: "42"\n but was: "41"',
    test: { container: ['cc.jumpkick.DogfoodTest'], case: 'fails()' },
    exception: 'org.opentest4j.AssertionFailedError',
    location: { file: 'src/DogfoodTest.java', line: 22 },
    snippet: { start: 20, lines: ['// comment', 'assertThat(41)', '  .isEqualTo(42);', '}'] },
  };

  it('has what was compared, its source and the line that failed', () => {
    expect(first(failure)).toMatchObject({
      kind: 'test',
      label: 'DogfoodTest.fails()',
      head: { member: 'app', label: '1 test failed' },
      comparison: { about: 'dogfood: hello', expected: '42', actual: '41' },
      exception: 'AssertionFailedError',
      file: 'src/DogfoodTest.java',
      line: 22,
      frames: [],
      rows: [{ number: 20, error: false }, { number: 21 }, { number: 22, error: true }, { number: 23 }],
    });
  });

  it('has one head for all of a member\'s', () => {
    const all = reports(failure, { severity: 'error', message: 'x', location: { file: 'a.go' } }, failure);
    expect(all.map((r) => (r.kind === 'plain' ? undefined : r.head?.label))).toEqual(['2 tests failed', 'Error', undefined]);
  });

  it('shows the stack\'s frames when there is no source', () => {
    const stack = 'java.lang.AssertionError: boom\n\tat pkg.FooTest.bar(FooTest.java:4)\n\t... 12 more\n';
    const test = { container: ['pkg.FooTest'], case: 'bar()' };
    expect(first({ severity: 'error', message: 'boom', test, stack, exception: 'java.lang.AssertionError' })).toMatchObject({
      file: '',
      exception: 'AssertionError',
      frames: ['\tat pkg.FooTest.bar(FooTest.java:4)', '\t... 12 more'],
    });
    expect(stackFrames('not a stack')).toEqual([]);
  });

  it('reads the two values in the forms assertion libraries write', () => {
    expect(comparisonOf('expected: <1> but was: <2>')).toEqual({ about: '', expected: '1', actual: '2' });
    expect(comparisonOf('plain boom')).toBeUndefined();
  });
});

describe('an error in a file', () => {
  it('is known by its location, whichever pack it is from, and its message is not read', () => {
    const message = 'other/File.java:9: error: not a locus\nsecond line';
    const d: Diagnostic = {
      severity: 'error',
      code: 'go:build',
      message,
      location: { file: 'pkg/main.go', line: 12, col: 5 },
      snippet: { start: 11, lines: ['func main() {', '\tx := 1', '}'] },
    };
    expect(first(d)).toEqual({
      kind: 'located',
      head: { member: 'app', label: 'Error' },
      code: 'go:build',
      message,
      file: 'pkg/main.go',
      line: 12,
      col: 5,
      rows: [
        { number: 11, code: 'func main() {', error: false },
        { number: 12, code: '\tx := 1', error: true },
        { number: 13, code: '}', error: false },
      ],
    });
  });

  it('is a plain message without one, whatever the code says', () => {
    const message = '/w/A.java:3: error: cannot find symbol';
    expect(first({ severity: 'error', code: 'javac', message })).toEqual({ kind: 'plain', step: 'go:vet', message });
  });

  it('has the head of its sort on the first alone', () => {
    const at = (file: string): Diagnostic => ({ severity: 'error', message: file, location: { file, line: 1 } });
    expect(reports(at('x.cs'), at('y.cs')).map((r) => 'head' in r)).toEqual([true, false]);
  });
});

describe('the note on a link to a failure', () => {
  const note = (d: Diagnostic) => noteOf(reportOf(member(d), { id: 0, step: '', diagnostic: d } satisfies RunDiagnostic) as TestReport | LocatedReport);
  const test = { container: ['T'], case: 'x' };

  it('says what was compared, else what was thrown, else the message', () => {
    expect(note({ severity: 'error', message: '[sum] expected: 1 but was: 2', test })).toBe('sum\nExpected: 1\nBut was: 2');
    expect(note({ severity: 'error', message: 'boom', test, exception: 'a.b.Oops' })).toBe('Oops\nboom');
    expect(note({ severity: 'error', message: 'undefined: x', location: { file: 'a.go' } })).toBe('undefined: x');
  });
});

describe('where a failure\'s file is in the workspace', () => {
  it.each([
    ['a member\'s file', '/w', 'core', 'src/A.java', 'core/src/A.java'],
    ['the root member\'s', '/w', '.', 'src/A.java', 'src/A.java'],
    ['a whole path inside', '/w', 'core', '/w/core/src/A.java', 'core/src/A.java'],
    ['a whole path inside, on Windows', 'C:\\w', 'core', 'C:\\w\\core\\A.java', 'core/A.java'],
    ['a whole path outside', '/w', 'core', '/etc/passwd', undefined],
    ['one whose folder only begins alike', '/w', '.', '/w2/A.java', undefined],
    ['one beside the member\'s manifest', '/w', 'core', 'main_test.go', 'core/main_test.go'],
    ['one that climbs out', '/w', '.', 'src/../../A.java', undefined],
    ['a member outside the workspace', '/w', '@lib', 'src/A.java', undefined],
    ['none', '/w', '.', '', undefined],
  ])('%s', (_, workspace, name, file, path) => {
    expect(workspacePath(workspace, name, file)).toBe(path);
  });
});
