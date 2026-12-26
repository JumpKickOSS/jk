// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

/**
 * The identity of one run. The request that starts a run makes one and carries it ({@code
 * cc.jumpkick.config.Request#io}); {@code Session.defaults()} adopts the bound request's, so every
 * session derived inside that request, on whatever thread, holds the same one. Outside a request a
 * session gets one of its own.
 */
public final class IoLedger {

    /** What this run has said once and where its notes go ({@link RunNotices}). */
    private final RunNotices.Run notices = new RunNotices.Run();

    RunNotices.Run notices() {
        return notices;
    }
}
