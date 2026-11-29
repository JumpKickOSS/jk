// SPDX-License-Identifier: Apache-2.0
// `<fail-report>`: one body for a test failure or a located diagnostic (any pack's diagnostic
// with a file), shared by the compact card and the per-module branch. The two inline template
// copies it replaced had already drifted apart. The source rows are the pack's own snippet.

import { detailSegments } from './label.js';
import { codePathForFailure } from './paths.js';
import { buildProjectHash, locusLabel } from './route.js';


// One fail-report body shared by the compact-card and workspace-module branches — the two
// inline template copies drifted once already; a single component cannot.
export const FailReport = {
  props: {
    rep: { type: Object, required: true },
    projectId: { type: String, default: null },
    checkoutDir: { type: String, default: null },
    moduleDir: { type: String, default: null },
  },
  computed: {
    isLocated() {
      return !!(this.rep && this.rep.kind === 'located');
    },
    headerLabel() {
      return this.isLocated ? this.rep.headerLabel || 'Error' : 'Test failure';
    },
    codePath() {
      return codePathForFailure({
        checkoutDir: this.checkoutDir,
        moduleDir: this.moduleDir,
        file: this.rep.file,
      });
    },
    canOpen() {
      return !!(this.projectId && this.codePath);
    },
    displayRows() {
      return (this.rep && this.rep.rows) || [];
    },
    /** Path plus line/col so a copied fail-report still names the jump. */
    fileLocus() {
      const r = this.rep;
      if (!r) return '';
      const path = this.codePath || r.file || '';
      if (!path) return '';
      return locusLabel(path, r.line || 0, r.column || r.col || 0);
    },
    /** Real hash deep link into the Monaco files pane (copyable, middle-clickable). */
    deepLink() {
      if (!this.canOpen) return undefined;
      return buildProjectHash({
        projectId: this.projectId,
        dir: this.checkoutDir,
        files: true,
        path: this.codePath,
        line: this.rep.line || 0,
        col: this.rep.column || this.rep.col || 0,
        err: true, // red error-line highlight on the fail jump
        msg: this.hoverNote,
      });
    },
    /** Assertion / exception / diagnostic note for the Monaco hover ({@code ?msg=}). */
    hoverNote() {
      const r = this.rep;
      if (!r) return '';
      if (r.kind === 'located') return r.message || '';
      if (r.assertj) {
        const lines = [];
        if (r.assertj.desc) lines.push(String(r.assertj.desc));
        lines.push('Expected: ' + (r.assertj.expected ?? ''));
        lines.push('But was: ' + (r.assertj.actual ?? ''));
        return lines.join('\n');
      }
      const lines = [];
      if (r.exceptionClass) lines.push(String(r.exceptionClass));
      if (r.message) lines.push(String(r.message));
      return lines.join('\n');
    },
  },
  methods: {
    failLabelSegs(label) {
      return detailSegments(label);
    },
  },
  template: `
    <template v-if="rep.showHeader">
      <div class="fail-head">
        <span class="console-err">\u2718</span>
        <span class="fail-mid">\u00a0{{ headerLabel }}</span>
        <template v-if="rep.module">
          <span class="fail-mid"> in </span><span class="det-coord">{{ rep.module }}</span>
        </template>
        <template v-if="!isLocated">
          <span class="console-sep"> \u203a </span>
          <span class="det-focus">{{ rep.count }}</span>
          <span class="fail-mid"> test{{ rep.count === 1 ? '' : 's' }} failed</span>
        </template>
      </div>
      <div class="fail-blank"></div>
    </template>
    <template v-if="isLocated">
      <div v-if="rep.code" class="fail-line fail-dim">{{ rep.code }}</div>
      <div v-for="(ml, mi) in rep.message.split('\\n')" :key="'m'+mi" class="fail-line fail-kv">{{ ml }}</div>
    </template>
    <template v-else>
      <div class="fail-line">
        <span class="fail-failed">FAILED&nbsp;</span><template v-for="(seg, si) in failLabelSegs(rep.label)" :key="si">
          <span :class="seg.cls">{{ seg.text }}</span>
        </template>
      </div>
      <div class="fail-blank"></div>
      <template v-if="rep.assertj">
        <div v-if="rep.assertj.desc" class="fail-line">
          <span class="fail-dim">"</span><span class="fail-desc">{{ rep.assertj.desc }}</span><span class="fail-dim">"</span>
        </div>
        <!-- expected/actual bodies stay uncolored, matching the CLI (d8dd7760) —
             values are data, not verdicts; the FAILED chip already carries the verdict. -->
        <div class="fail-line">
          <span class="fail-mid">&nbsp;Expected:&nbsp;</span><span>{{ rep.assertj.expected }}</span>
        </div>
        <div class="fail-line">
          <span class="fail-mid">&nbsp;&nbsp;But Was:&nbsp;</span><span>{{ rep.assertj.actual }}</span>
        </div>
      </template>
      <template v-else-if="rep.message">
        <div class="fail-line fail-mid" v-for="(ml, mi) in rep.message.split('\\n')" :key="'m'+mi">{{ ml }}</div>
      </template>
    </template>
    <template v-if="rep.file || displayRows.length">
      <div class="fail-blank"></div>
      <component
        v-if="fileLocus"
        :is="canOpen ? 'a' : 'div'"
        class="fail-line fail-path"
        :class="{ link: canOpen }"
        :href="deepLink"
      >{{ fileLocus }}</component>
      <div
        v-for="(row, ri) in displayRows"
        :key="'s'+ri"
        class="fail-src"
        :class="{ 'fail-src-err': row.error }"
      >
        <span class="fail-gutter" :class="{ 'fail-gutter-err': row.error }">{{ row.gutter }}</span><span class="fail-gutter-rail">\u2502</span><span class="fail-src-code">{{ row.code }}{{ ' '.repeat(row.pad) }}</span>
      </div>
      <div v-if="!isLocated && rep.exceptionClass" class="fail-line fail-thrown">
        <span class="det-type">{{ rep.exceptionClass }}</span><span class="fail-mid"> thrown at line </span><span class="det-focus">{{ rep.line }}</span>
      </div>
    </template>
    <template v-else-if="!isLocated">
      <div v-if="rep.exceptionClass" class="fail-line fail-thrown">
        <span class="det-type">{{ rep.exceptionClass }}</span>
      </div>
      <div v-for="(fr, fi) in (rep.frames || [])" :key="'st'+fi" class="fail-line fail-stack">{{ fr }}</div>
    </template>
  `,
};
