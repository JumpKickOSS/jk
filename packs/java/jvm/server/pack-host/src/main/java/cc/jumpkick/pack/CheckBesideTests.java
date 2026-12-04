// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import java.util.List;
import java.util.Map;

/**
 * Where the verb also runs a member's tests ({@code jk test -g}; {@code jk test} and {@code jk
 * build} without {@code -S} under {@code [java.lint] run-on = "build"}, {@link LintVerb}), its
 * check steps (Checkstyle, PMD, SpotBugs) hold one lock ({@code cost.locks}, the scheduler's
 * named mutex): their tools run one at a time beside the test JVMs, off the job's critical path,
 * instead of all at once. commons-io's test after a body edit held its three lint JVMs (1.1-1.3 GiB)
 * beside the test JVMs and the host, a 1,885-1,947 MiB peak against Maven's 1,438, whose {@code
 * test} runs no lint; one at a time, 1,298-1,323 MiB at the same wall (e2e/BENCH.md, "Branch {@code
 * test-heap}"). Where the verb runs no tests ({@code jk guard}) the tools are the critical path
 * and run together (docs/design/leases.md section 13).
 */
final class CheckBesideTests {

    /** The lock every check step of a verb that runs the tests holds. */
    static final String LOCK = "java:check-beside-tests";

    private CheckBesideTests() {}

    /**
     * {@code actions} (a member's plugin steps), each check step holding {@link #LOCK} when {@code
     * runsTests}.
     */
    static List<Object> locked(List<Object> actions, boolean runsTests) {
        if (!runsTests) return actions;
        for (Object o : actions) {
            if (!(o instanceof Map<?, ?> raw)) continue;
            @SuppressWarnings("unchecked")
            Map<String, Object> a = (Map<String, Object>) raw;
            if (!Plugins.KIND_STEP.equals(J.str(a, "kind")) || !"check".equals(J.str(a, "stage"))) continue;
            Map<String, Object> cost = J.map(a, "cost");
            cost.put("locks", J.list(LOCK));
            a.put("cost", cost);
        }
        return actions;
    }
}
