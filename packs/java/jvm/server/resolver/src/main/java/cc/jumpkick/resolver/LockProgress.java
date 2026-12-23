// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import cc.jumpkick.host.time.Clock;
import cc.jumpkick.model.PackageId;
import java.util.LinkedHashSet;
import java.util.Set;

/**
 * What one lock reports about itself: the {@link ResolveObserver} budget and ticks. The budget is graph phase plus
 * materialize phase (about twelve packages per declared root, each); the denominator grows when the
 * graph outruns the estimate, and every package ticks once — live as the solver decides it, caught
 * up after the solve if the solver did not report it, and once more when its artifact lands.
 */
final class LockProgress {

    private final ResolveObserver observer;
    /** How often the graph phase says where it is, for a lock that runs with no progress bar. */
    static final long HEARTBEAT_NANOS = 5_000_000_000L;

    private final Set<String> graphSeen = new LinkedHashSet<>();
    private int estimate;
    private long graphStartNanos;
    private long lastHeartbeatNanos;

    LockProgress(ResolveObserver observer) {
        this.observer = observer;
    }

    /** Announce the graph phase with a budget sized from {@code declared} roots. */
    void graphPhase(int declared) {
        estimate = Math.max(10, declared * 12);
        observer.onTotal(estimate * 2);
        observer.onPhase("Resolving dependency graph…");
        graphStartNanos = Clock.SYSTEM.nanos();
        lastHeartbeatNanos = graphStartNanos;
    }

    /**
     * One graph tick per display module, whether it arrives live from a solver decision or is
     * caught up after a solve. Grows the denominator when the graph outruns the initial estimate.
     */
    void graphPackage(String moduleOrKey, String version) {
        String display = displayModule(moduleOrKey);
        if (!graphSeen.add(display)) return;
        observer.onGraphPackage(display, version);
        if (graphSeen.size() > estimate) {
            observer.onTotal(graphSeen.size() * 2 + 16);
        }
        heartbeat();
    }

    /**
     * Every {@link #HEARTBEAT_NANOS} of graph time, one phase line saying how far the solve is: a
     * reactor of a few hundred modules resolves for minutes, and a run without a progress bar
     * otherwise shows nothing between the phase's first line and its outcome.
     */
    private void heartbeat() {
        long now = Clock.SYSTEM.nanos();
        if (now - lastHeartbeatNanos < HEARTBEAT_NANOS) return;
        lastHeartbeatNanos = now;
        long seconds = (now - graphStartNanos) / 1_000_000_000L;
        observer.onPhase("Resolving dependency graph… " + graphSeen.size() + " packages so far, " + seconds + "s");
    }

    /** Catch-up ticks for the packages of a finished solve that the live decisions did not report. */
    void noteGraph(Resolution resolution) {
        for (Resolution.ResolvedModule mod : resolution.modules().values()) {
            graphPackage(mod.module(), mod.version());
        }
    }

    /** Distinct display modules ticked so far. */
    int graphPackages() {
        return graphSeen.size();
    }

    /** Announce the download phase with the exact remaining budget for {@code uniquePackages} rows. */
    void materializePhase(int uniquePackages) {
        observer.onTotal(Math.max(estimate * 2, graphSeen.size() + uniquePackages));
        observer.onPhase("Downloading " + uniquePackages + " artifacts…");
    }

    void materialized(String module, String version) {
        observer.onPackage(module, version);
    }

    void warning(String line) {
        observer.onWarning(line);
    }

    /** Human-facing module id: {@code group:artifact} for Maven package keys. */
    static String displayModule(String moduleOrKey) {
        if (moduleOrKey == null) return "";
        if (PackageId.isMavenPackageKey(moduleOrKey)) {
            try {
                return PackageId.parse(moduleOrKey).ga();
            } catch (RuntimeException ignored) {
                return moduleOrKey;
            }
        }
        return moduleOrKey;
    }
}
