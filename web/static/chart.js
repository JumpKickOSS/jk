// SPDX-License-Identifier: Apache-2.0
// The ECharts surface: the Projects tab's per-project build sparkline. ECharts paints to a <canvas> and cannot resolve `var()`, so every
// colour is read out of :root here at render time — style.css stays the one palette.

import { echartsTooltipChrome } from './api.js';
import { escapeHtml, fmtDuration } from './format.js';

// The Projects tab's per-project history spark: one vertical bar per recent build (height = wall
// clock, colour = outcome), drawn with Apache ECharts (loaded globally from vendor/ — see
// index.html). Kept deliberately chrome-less (no axes, no grid) so it reads as a sparkline inside the
// row. The x-axis is a fixed 30 slots so every bar is a consistent 1/30 width, packed left-to-right:
// a project with one build shows one bar occupying 1/30 of the track, not a single fat bar. Re-renders
// only when its `builds` prop changes (projectsList is a computed, so the 1s tick never thrashes it).
/** Read a CSS custom property off :root, falling back to a literal. ECharts paints to a <canvas>
 * and can't resolve var(), so the spark's bar/tooltip colours are looked up here at render time
 * (after the stylesheet has applied) — style.css :root stays the single source of the palette, and
 * the literal fallbacks (equal to those tokens) only cover the pre-stylesheet window. */
function cssVar(name, fallback) {
  const v = getComputedStyle(document.documentElement).getPropertyValue(name).trim();
  return v || fallback;
}

/** Outcome → spark-bar colour, resolved from the style.css palette via cssVar (see BuildBars).
 * Fallbacks must equal :root tokens (Jk Dark) — not Material leftovers. */
const buildColors = () => ({
  success: cssVar('--ok', '#00ff87'),
  failed: cssVar('--err', '#ff3366'),
  cancelled: cssVar('--dim', '#5c6d78'),
  running: cssVar('--run', '#3d9bff'),
});

/** Fixed number of build slots the spark reserves — a single build fills 1/30 of the width. */
const BUILD_SLOTS = 30;

export const BuildBars = {
  props: { builds: { type: Array, required: true } },
  template: `<div class="build-bars" ref="el"></div>`,
  mounted() {
    if (window.echarts) this.chart = echarts.init(this.$refs.el, null, { renderer: 'canvas' });
    this.render();
    // The row's centre column is flex-sized; the chart must follow it (and any window resize).
    this.ro = new ResizeObserver(() => this.chart && this.chart.resize());
    this.ro.observe(this.$refs.el);
  },
  beforeUnmount() {
    if (this.ro) this.ro.disconnect();
    if (this.chart) this.chart.dispose();
  },
  watch: {
    builds() {
      this.render();
    },
  },
  methods: {
    render() {
      if (!this.chart) return;
      const builds = this.builds || [];
      const colors = buildColors();
      // A fixed BUILD_SLOTS-long category axis: builds fill the leftmost slots (oldest → newest),
      // the rest are empty (zero-height) placeholders so every bar keeps the same 1/30 width.
      const data = [];
      for (let i = 0; i < BUILD_SLOTS; i++) {
        const b = builds[i];
        data.push(
          b
            ? { value: Math.max(1, b.millis || 0), itemStyle: { color: colors[b.outcome] || cssVar('--dim', '#5c6d78'), borderRadius: [2, 2, 0, 0] } }
            : { value: 0, itemStyle: { color: 'transparent' } },
        );
      }
      this.chart.setOption(
        {
          animation: false,
          grid: { left: 1, right: 1, top: 6, bottom: 1, containLabel: false },
          xAxis: {
            type: 'category',
            show: false,
            data: Array.from({ length: BUILD_SLOTS }, (_, i) => i),
            boundaryGap: true,
          },
          yAxis: { type: 'value', show: false, min: 0 },
          tooltip: {
            trigger: 'axis',
            ...echartsTooltipChrome(cssVar),
            padding: [4, 8],
            axisPointer: { type: 'none' },
            formatter: (ps) => {
              const b = builds[ps[0].dataIndex];
              if (!b) return '';
              const n = b.buildNumber ? '#' + escapeHtml(b.buildNumber) + ' · ' : '';
              return n + escapeHtml(b.outcome) + ' · ' + escapeHtml(fmtDuration(b.millis));
            },
          },
          series: [{ type: 'bar', data, barWidth: '80%', z: 2 }],
        },
        true,
      );
    },
  },
};
