// SPDX-License-Identifier: Apache-2.0
// The Status view and the polling behind it: the /api/status and /api/config reads, the offline
// fallback that takes over when the SSE stream drops, and the system meters daemon/status drives.
// Spread into the root component's `methods`.

import { get, hardRefreshForEpoch, noteEngineEpoch, noteEngineIdentity } from './api.js';
import { statusView } from './protocol.js';
import { outcomeOf } from './outcome.js';

export const statusMethods = {
  clearOfflineStatusFallback() {
    if (this._offlineStatusTimer != null) {
      clearTimeout(this._offlineStatusTimer);
      this._offlineStatusTimer = null;
    }
  },
  /**
   * Offline-only status poll with stepped backoff (5s → … → 30s). No-op while SSE is live or
   * the document is hidden (keep EventSource open; do not REST-hammer a background tab).
   */
  scheduleOfflineStatusFallback() {
    this.clearOfflineStatusFallback();
    if (document.hidden || this.connection === 'live' || this.connection === 'unauthorized') return;
    const delay = this._offlineStatusBackoffMs || 5_000;
    this._offlineStatusTimer = setTimeout(async () => {
      this._offlineStatusTimer = null;
      if (document.hidden || this.connection === 'live' || this.connection === 'unauthorized') return;
      // A non-200 answer (503 during an engine respawn, exhausted SSE budget, 421) kills
      // EventSource for good — it only auto-reconnects after network errors. The offline poll
      // doubles as the reconnect probe so the stream comes back once the engine is healthy
      //.
      if (this._eventSource && this._eventSource.readyState === EventSource.CLOSED) {
        this.connectEvents();
      }
      await this.refreshStatus();
      this._offlineStatusBackoffMs = Math.min(30_000, Math.round((this._offlineStatusBackoffMs || 5_000) * 1.5));
      this.scheduleOfflineStatusFallback();
    }, delay);
  },
  // Merge a live `status` SSE frame into this.status. Frames carry core vitals only (not httpUrl
  // / config knobs from GET /api/status) — keep REST fields when present.
  applyStatusEvent(frame) {
    if (this.authModal || this.connection === 'unauthorized') return;
    if (!frame || typeof frame !== 'object') return;
    const data = statusView(frame); // a `status` frame is daemon/status's result
    if (noteEngineIdentity(data) === 'other') {
      this.markOtherEngine(data.identity);
      return;
    }
    if (noteEngineEpoch(data) === 'mismatch') {
      hardRefreshForEpoch();
      return;
    }
    this.status = this.status ? { ...this.status, ...data } : { ...data };
  },
  /**
   * Immediate plan-count update from request-start/finish. When the event carries
   * {@code activeBuildPlans}, use it; otherwise count running activity cards so the footer
   * never lags the Live feed.
   */
  applyActiveBuildPlans(data) {
    const n =
      data && typeof data.activeBuildPlans === 'number'
        ? data.activeBuildPlans
        : this.runningCardCount();
    if (!this.status) this.status = {};
    this.status = { ...this.status, activeBuildPlans: n };
  },
  /** Number of Live activity cards still in flight. */
  runningCardCount() {
    let n = 0;
    for (const c of this.cards || []) {
      if (outcomeOf(c) === 'running') n++;
    }
    return n;
  },
  // REST hydrate / offline fallback for header sysbox + footer heap / builds-running.
  async refreshStatus() {
    if (this.authModal) return;
    return this.fetchOnce('status', async () => {
      try {
        const s = await get('/api/status', { bootstrap: true });
        if (noteEngineIdentity(s) === 'other') {
          this.markOtherEngine(s.identity);
          return;
        }
        if (noteEngineEpoch(s) === 'mismatch') {
          hardRefreshForEpoch();
          return;
        }
        this.status = s;
      } catch (e) {
        this.handleHttpError(e);
      }
    });
  },
  /** Effective machine config.toml (key / default / override, parse error) for the Status Configuration panel. */
  async refreshConfig() {
    if (this.authModal) return;
    return this.fetchOnce('config', async () => {
      try {
        const payload = await get('/api/config');
        this.configPath = payload.path || null;
        this.configParseError = payload.parseError || null;
        this.configRows = Array.isArray(payload.rows) ? payload.rows : [];
      } catch (e) {
        this.handleHttpError(e);
      }
    });
  },
  /** Hydrate REST surfaces for the current view: status always, the config on the Status view. */
  async refresh(opts) {
    if (this.authModal) return;
    const wantStatus = !opts || opts.status !== false;
    if (wantStatus) await this.refreshStatus();
    if (this.view === 'status') await this.refreshConfig();
  },
  // Header / about: whole-host CPU utilisation from /api/status systemCpuLoad ∈ [0,1].
  // The bean returns -1 until the first sample; show an em-dash rather than "0%".
  loadPercent() {
    const n = this.cpuPercent();
    return n == null ? '—' : n + '%';
  },
  /** Whole-host CPU % for the header sysbox meter, or null when not yet sampled. */
  cpuPercent() {
    const load = this.status?.systemCpuLoad;
    if (load == null || load < 0) return null;
    return Math.min(100, Math.round(load * 100));
  },
  /**
   * Host RAM used % for the header sysbox: (total − available) / total.
   * availableMemoryBytes is available headroom (see StatusSnapshot).
   */
  ramPercent() {
    const s = this.status;
    if (!s || s.totalMemoryBytes == null || s.totalMemoryBytes <= 0) return null;
    const avail = s.availableMemoryBytes;
    if (avail == null || avail < 0) return null;
    const used = Math.max(0, s.totalMemoryBytes - avail);
    return Math.min(100, Math.round((100 * used) / s.totalMemoryBytes));
  },
  /** Used host RAM in bytes (total − available), or null. */
  ramUsedBytes() {
    const s = this.status;
    if (!s || s.totalMemoryBytes == null || s.totalMemoryBytes <= 0) return null;
    const avail = s.availableMemoryBytes;
    if (avail == null || avail < 0) return null;
    return Math.max(0, s.totalMemoryBytes - avail);
  },
  /** 1-minute load average formatted to one decimal, or null when unobservable. */
  loadAverageText() {
    const avg = this.status?.systemLoadAverage;
    if (avg == null || avg < 0) return null;
    return avg.toFixed(1);
  },
  /** Sysbox percent label ({@code 6%}, {@code 51%}); em-dash when unsampled. */
  sysMeterPct(pct) {
    return pct == null ? '—' : pct + '%';
  },
  /**
   * CPU sysbox tip on the % / load text: total cores + 1m load as "cores used".
   * Example: {@code 24 cores. 1.4 cores used recently}
   */
  cpuSysTip() {
    const cores = this.status?.availableProcessors;
    const load = this.loadAverageText();
    if (cores == null && load == null) return '';
    const c = cores != null ? String(cores) : '—';
    const l = load != null ? load : '—';
    return c + ' cores. ' + l + ' cores used recently';
  },
  /**
   * RAM sysbox tip on the % / used text: total + used.
   * Example: {@code 30.4 GiB total RAM. 15.6 GiB used.}
   */
  ramSysTip() {
    const total = this.status?.totalMemoryBytes;
    const used = this.ramUsedBytes();
    if (total == null && used == null) return '';
    return this.gib(total) + ' total RAM. ' + this.gib(used) + ' used.';
  },
  /** CSS level on a sysrow: cyan default, warn >90%, crit >97%. */
  sysMeterLevel(pct) {
    if (pct == null) return '';
    if (pct > 97) return 'crit';
    if (pct > 90) return 'warn';
    return '';
  },
  // Header version pill: "v0.10.0" — the build-metadata suffix (-SNAPSHOT) is dropped for the chip.
  versionPill() {
    return this.status ? 'v' + String(this.status.version).replace(/-SNAPSHOT$/, '') : '';
  },
  /**
   * Footer "Builds Running": lockstep with Live activity while live.
   * Offline falls back to last status snapshot.
   */
  buildsRunning() {
    if (this.connection === 'live') return this.runningCardCount();
    return this.status?.activeBuildPlans ?? 0;
  },
  /** Leased share of the daemon's memory budget, for the Admin meter. */
  leasedPercent() {
    const s = this.status;
    if (!s || !(s.memoryBudgetBytes > 0) || !(s.memoryLeasedBytes >= 0)) return 0;
    return Math.min(100, Math.round((100 * s.memoryLeasedBytes) / s.memoryBudgetBytes));
  },
  uptime() {
    const s = this.status;
    if (!s) return '—';
    const total = Math.max(0, Math.floor((this.now - s.startedAt) / 1000));
    const h = Math.floor(total / 3600);
    const m = Math.floor((total % 3600) / 60);
    return h + 'h ' + m + 'm ' + (total % 60) + 's';
  },
};
