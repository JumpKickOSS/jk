// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import java.util.Locale;

/**
 * The event names of the test runner's results, lowercase on the wire ({@link JsonEventWriter}).
 */
public enum EventType {

    /**
     * A test or container is about to execute. Payload: {@code {id, display, parent, type, source}}.
     */
    STARTED,

    /**
     * A test or container finished. Payload: {@code {id, status, duration_ms, throwable?}}.
     */
    FINISHED,

    /** A test was skipped. Payload: {@code {id, reason}}. */
    SKIPPED,

    /** A dynamic test was registered (e.g. {@code @TestFactory}). Payload: {@code {id, parent}}. */
    DYNAMIC_REGISTERED,

    /**
     * Emitted once per top-level test class during discovery (one-shot, list-only, and parallel modes
     * all emit this up-front). Lets the parent build the work queue and populate the progress bar's
     * total before any test runs. Payload: {@code {"class": "<fqcn>", "guessed": true?}}: guessed
     * when it was listed for its shape, no engine asked ({@link VintageNames}).
     */
    DISCOVERED,

    /**
     * Emitted once after the runner finishes enumerating the test plan, before any tests start.
     * Carries the totals the parent needs to render a "{n of N}" progress bar without counting events
     * itself. Payload: {@code {"classes": <int>, "tests": <int>}}.
     */
    DISCOVERY_TOTAL,

    /**
     * Pull-mode signal: this worker finished its current class and is ready for another. The worker
     * then says so on its command socket too, so the parent reads the results at once. Parent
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
     * A class that was to run and did not, as its plan's execution ended ({@link Due}). Payload:
     * {@code {"class": "<name>", "engine": "<name>"?, "test": <boolean>?}}: the engine that found it
     * and never said its end; without one, no engine found a test in the class this JVM was told to
     * run, and {@code test} says whether its class file declares one.
     */
    UNRUN,

    /**
     * Emitted once per suite the run left tests to ({@code --left}), after its discovery. Payload:
     * {@code {"suite": "<name>", "tests": <int>, "classes": <int>}}: the tests it claims by tag, one
     * that runs several cases counted once, and the test classes it claims whole; both 0 when what
     * it holds is not known.
     */
    SUITE_LEFT,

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
     * {"exit": <int>, "events": <long>}}: the status the runner returns, and how many events came
     * before this one, which the parent counts against those it read.
     */
    RETURNED;

    /** Lowercase wire form, e.g. {@code "plan_finished"}. */
    public String wire() {
        return name().toLowerCase(Locale.ROOT);
    }
}
