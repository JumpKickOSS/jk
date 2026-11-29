// SPDX-License-Identifier: Apache-2.0
// A diagnostic from any pack that carries a location gets the located report on the run page:
// the card methods decide from the wire Diagnostic's location, not from a compiler's name.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { APP_DIR } from './app-dir.mjs';

const spa = (name) => import(pathToFileURL(path.join(APP_DIR, name)));
const { cardMethods } = await spa('cards.js');
const { flatDiagnostic } = await spa('protocol.js');
const { normalizeDiagnostic } = await spa('fold.js');

const wire = (diag) => normalizeDiagnostic(flatDiagnostic(diag, { member: 'app', step: 'go:vet' }));

test('a located diagnostic from a non-compiler pack gets the located report', () => {
  const d = wire({
    severity: 'error',
    code: 'go:vet',
    message: 'printf: fmt.Sprintf format %d has arg s of wrong type string',
    location: { file: 'app/main.go', line: 7, col: 2 },
    snippet: { start: 7, lines: ['\tfmt.Sprintf("%d", s)'] },
  });
  const mod = { coord: 'app', diagnostics: [d] };
  assert.equal(cardMethods.isLocated(d), true);
  const [rep] = cardMethods.locReports(mod, d);
  assert.equal(rep.file, 'app/main.go');
  assert.equal(rep.line, 7);
  assert.equal(rep.col, 2);
  assert.equal(rep.showHeader, true);
  assert.equal(rep.rows.length, 1);
  assert.equal(rep.rows[0].error, true);
});

test('a diagnostic without a location stays a one-line message, whatever its code says', () => {
  const d = wire({ severity: 'error', code: 'javac', message: '/w/A.java:3: error: cannot find symbol' });
  assert.equal(cardMethods.isLocated(d), false);
  assert.deepEqual(cardMethods.locReports({ diagnostics: [d] }, d), []);
});

test('only the first located diagnostic in a module carries the header', () => {
  const a = wire({ severity: 'error', message: 'a', location: { file: 'x.cs', line: 1 } });
  const b = wire({ severity: 'error', message: 'b', location: { file: 'y.cs', line: 2 } });
  const mod = { diagnostics: [a, b] };
  assert.equal(cardMethods.locReports(mod, a)[0].showHeader, true);
  assert.equal(cardMethods.locReports(mod, b)[0].showHeader, false);
});
