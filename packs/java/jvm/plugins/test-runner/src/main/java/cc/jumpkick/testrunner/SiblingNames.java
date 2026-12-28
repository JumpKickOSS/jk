// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import java.util.HashMap;
import java.util.Map;
import org.junit.platform.launcher.TestIdentifier;
import org.junit.platform.launcher.TestPlan;

/**
 * The display name each node of a running plan is reported by, no two under one parent the same: the
 * first keeps its name, every later one is numbered ({@code same}, {@code same (2)}, {@code same
 * (3)}), as jk numbers equal titles in any report. An invocation of a template is a case by its
 * display name, and {@code @ParameterizedTest(name = "same")} gives one name to all of them: taken
 * for one case, an invocation that failed before one that passed read as passed on a rerun.
 *
 * <p>The number follows the order the Platform names the nodes in (the plan's, then each
 * invocation's as it is registered, before it runs), never the order they end in: invocations that
 * run at once keep their names from run to run.
 *
 * <p>Holds the names under the containers running now. Thread-safe.
 */
final class SiblingNames {

    /** Under each open parent, by unique id: how many nodes took a name, by name. */
    private final Map<String, Map<String, Integer>> taken = new HashMap<>();
    /** The nodes not reported by the display name they have, by unique id. */
    private final Map<String, String> numbered = new HashMap<>();

    /** Container {@code id} starts, or is skipped with what is under it: its children of {@code plan} take their names. */
    synchronized void open(TestPlan plan, TestIdentifier id) {
        if (!id.isContainer() || taken.containsKey(id.getUniqueId())) return;
        Map<String, Integer> names = new HashMap<>();
        taken.put(id.getUniqueId(), names);
        for (TestIdentifier child : plan.getChildren(id)) take(names, child);
    }

    /** {@code id} joins the running plan. */
    synchronized void registered(TestIdentifier id) {
        id.getParentId().ifPresent(parent -> take(taken.computeIfAbsent(parent, k -> new HashMap<>()), id));
    }

    private void take(Map<String, Integer> names, TestIdentifier id) {
        String display = id.getDisplayName();
        Integer had = names.putIfAbsent(display, 1);
        if (had == null) return;
        int n = had + 1;
        while (names.containsKey(display + " (" + n + ")")) n++;
        names.put(display, n);
        String name = display + " (" + n + ")";
        names.put(name, 1);
        numbered.put(id.getUniqueId(), name);
    }

    /** What {@code id} is reported by. */
    synchronized String of(TestIdentifier id) {
        return numbered.getOrDefault(id.getUniqueId(), id.getDisplayName());
    }

    /** {@code id} was reported for the last time. */
    synchronized void close(TestIdentifier id) {
        taken.remove(id.getUniqueId());
        numbered.remove(id.getUniqueId());
    }
}
