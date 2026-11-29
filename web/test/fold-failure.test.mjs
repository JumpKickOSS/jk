// SPDX-License-Identifier: Apache-2.0
// Headless tests for dashboard located and test-failure reports. Run by WebClientJsTest.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  isLocatedDiag,
  isTestFailureDiag,
  locatedReport,
  normalizeDiagnostic,
  parseAssertJMessage,
  stackFrameLines,
  testFailureReport,
} from './fold-harness.mjs';

test('isTestFailureDiag only matches structured per-test code', () => {
  assert.equal(isTestFailureDiag({ code: 'test-failure' }), true);
  assert.equal(isTestFailureDiag({ code: 'error' }), false);
  assert.equal(isTestFailureDiag(null), false);
});

test('parseAssertJMessage reformats description + expected/but was', () => {
  const a = parseAssertJMessage('[dogfood: hello]\nexpected: "42"\n but was: "41"');
  assert.ok(a);
  assert.equal(a.desc, 'dogfood: hello');
  assert.equal(a.expected, '42');
  assert.equal(a.actual, '41');
  assert.equal(parseAssertJMessage('plain boom'), null);
});

test('testFailureReport builds CLI-shaped model with snippet rows and error line', () => {
  const d = normalizeDiagnostic({
    code: 'test-failure',
    message: '[dogfood: hello]\nexpected: "42"\n but was: "41"',
    module: 'cc.jumpkick:jk-engine',
    testClass: 'cc.jumpkick.runtime.DogfoodFailureSnippetTest',
    method: 'deliberately_fails_to_show_source_snippet()',
    exceptionClass: 'org.opentest4j.AssertionFailedError',
    file: 'src/test/java/cc/jumpkick/runtime/DogfoodFailureSnippetTest.java',
    line: 23,
    snippetStart: 20,
    snippet: [
      '        // comment',
      '        assertThat(41)',
      '                .isEqualTo(42);',
      '    }',
    ],
  });
  // Force error line into snippet range for the * marker
  d.line = 22;
  d.snippetStart = 20;
  const rep = testFailureReport(d, { count: 1, showHeader: true });
  assert.ok(rep);
  assert.equal(rep.showHeader, true);
  assert.equal(rep.count, 1);
  assert.equal(rep.module, 'cc.jumpkick:jk-engine');
  assert.equal(rep.label, 'DogfoodFailureSnippetTest.deliberately_fails_to_show_source_snippet()');
  assert.ok(rep.assertj);
  assert.equal(rep.assertj.desc, 'dogfood: hello');
  assert.equal(rep.assertj.expected, '42');
  assert.equal(rep.assertj.actual, '41');
  assert.equal(rep.file, 'src/test/java/cc/jumpkick/runtime/DogfoodFailureSnippetTest.java');
  assert.equal(rep.exceptionClass, 'AssertionFailedError');
  assert.equal(rep.line, 22);
  assert.equal(rep.rows.length, 4);
  assert.equal(rep.rows[0].num, 20);
  assert.deepEqual(rep.frames, []);
  assert.equal(rep.rows[2].num, 22);
  assert.equal(rep.rows[2].error, true);
  assert.equal(rep.rows[0].error, false);
  // subsequent failure suppresses the shared header
  const second = testFailureReport(d, { count: 2, showHeader: false });
  assert.equal(second.showHeader, false);
  assert.equal(second.count, 2);
});

test('testFailureReport falls back to stack frames when snippet is missing', () => {
  const d = normalizeDiagnostic({
    code: 'test-failure',
    message: 'boom',
    testClass: 'pkg.FooTest',
    method: 'bar()',
    exceptionClass: 'java.lang.AssertionError',
    stack: 'java.lang.AssertionError: boom\n\tat pkg.FooTest.bar(FooTest.java:4)\n\tat java.base/java.lang.Thread.run(Thread.java:1)\n',
  });
  const rep = testFailureReport(d, { count: 1 });
  assert.ok(rep);
  assert.equal(rep.file, '');
  assert.equal(rep.exceptionClass, 'AssertionError');
  assert.deepEqual(rep.frames, [
    '\tat pkg.FooTest.bar(FooTest.java:4)',
    '\tat java.base/java.lang.Thread.run(Thread.java:1)',
  ]);
  assert.deepEqual(stackFrameLines('not a stack'), []);
});

test('isLocatedDiag is any non-test diagnostic with a file, whatever its code', () => {
  assert.equal(isLocatedDiag({ code: 'go:vet', file: 'a/b.go' }), true);
  assert.equal(isLocatedDiag({ code: '', file: 'jk.toml' }), true);
  assert.equal(isLocatedDiag({ code: 'javac', file: '' }), false);
  assert.equal(isLocatedDiag({ code: 'test-failure', file: 'a_test.go' }), false);
  assert.equal(isLocatedDiag(null), false);
});

test('locatedReport reads the structured fields and never parses the message', () => {
  const d = normalizeDiagnostic({
    severity: 'error',
    code: 'go:build',
    message: 'other/File.java:9: error: not a locus\nsecond line',
    file: 'pkg/main.go',
    line: 12,
    col: 5,
    snippetStart: 11,
    snippet: ['func main() {', '\tx := 1', '}'],
  });
  const rep = locatedReport(d, { showHeader: true, module: 'pkg' });
  assert.equal(rep.kind, 'located');
  assert.equal(rep.headerLabel, 'Error');
  assert.equal(rep.module, 'pkg');
  assert.equal(rep.code, 'go:build');
  assert.equal(rep.file, 'pkg/main.go', 'the location, not a path found in the text');
  assert.equal(rep.line, 12);
  assert.equal(rep.col, 5);
  assert.equal(rep.message, 'other/File.java:9: error: not a locus\nsecond line');
  assert.deepEqual(rep.rows.map((r) => [r.num, r.error]), [[11, false], [12, true], [13, false]]);
  assert.equal(locatedReport(normalizeDiagnostic({ code: 'javac', message: 'A.java:3: error: x' })), null);
  const notice = locatedReport(normalizeDiagnostic({ severity: 'notice', file: 'jk.toml', line: 2 }), { showHeader: false });
  assert.equal(notice.headerLabel, 'Notice');
  assert.equal(notice.showHeader, false);
  assert.deepEqual(notice.rows, []);
});
