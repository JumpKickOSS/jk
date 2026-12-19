// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import java.util.Locale;

/**
 * Stable event names used in the jk-test wire protocol. The string form (lowercase enum name) is
 * what travels on the wire — kept short to keep the payload tight, and stable across encodings so
 * the JSON-today / CBOR-tomorrow switch is purely an encoding change.
 */
public enum EventType {

    /**
     * A test or container is about to execute. Payload: {@code {id, display, parent, type, source}}.
     */
    STARTED,

    /**
     * A test or container finished. Payload: {@code {id, status, duration_ms, throwable?}}; a failure's
     * {@code throwable} carries {@code snapshot} when {@link FailureSnapshots} recorded one.
     */
    FINISHED,

    /** A test was skipped. Payload: {@code {id, reason}}. */
    SKIPPED,

    /** A dynamic test was registered (e.g. {@code @TestFactory}). Payload: {@code {id, parent}}. */
    DYNAMIC_REGISTERED,

    /**
     * Emitted once per top-level test class during discovery (one-shot, list-only, and parallel modes
     * all emit this up-front). Lets the parent build the work queue and populate the progress bar's
     * total before any test runs. Payload: {@code {"class": "<fqcn>"}}.
     */
    DISCOVERED,

    /**
     * Emitted once after the runner finishes enumerating the test plan, before any tests start.
     * Carries the totals the parent needs to render a "{n of N}" progress bar without counting events
     * itself. Payload: {@code {"classes": <int>, "tests": <int>}}.
     */
    DISCOVERY_TOTAL,

    /**
     * Pull-mode signal: this worker finished its current class and is ready for another. Parent
     * replies on the worker's command socket with a {@code RUN <fqcn>} line or {@code DONE} to terminate. The
     * {@code w} field on every event already identifies which worker it is.
     */
    READY,

    /**
     * A runner-side diagnostic the parent should surface at default verbosity
     * e.g. "discovery found 0 tests but N class files exist". Payload: {@code {code, message}}.
     */
    WARNING,

    /**
     * Final summary emitted once at the end. Payload: {@code {total, successful, failed, skipped,
     * aborted, duration_ms}}.
     */
    PLAN_FINISHED,

    /**
     * Emitted last, as the runner returns: the most this JVM held resident over its life, which a
     * parent reading it from outside every so often can miss when the JVM ends between two reads.
     * Payload: {@code {"bytes": <long>, "heapBytes": <long>, "liveBytes": <long>,
     * "committedBytes": <long>}}: {@code bytes} only where the OS says it ({@code VmHWM} on Linux);
     * the heap's fullest, the most a collection left and the most committed ({@link HeapWatch}).
     */
    PEAK,

    /**
     * Emitted after every other event, as the runner returns: its result is whole, and what the JVM
     * does from here is its shutdown (the shutdown hooks a suite registered). Payload: {@code
     * {"exit": <int>}}, the status the runner returns.
     */
    RETURNED;

    /** Lowercase wire form, e.g. {@code "plan_finished"}. */
    public String wire() {
        return name().toLowerCase(Locale.ROOT);
    }
}
