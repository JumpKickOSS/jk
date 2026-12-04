// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.runtime.ActivePlugin;
import java.util.LinkedHashMap;
import java.util.Map;

/**
 * Which verbs run a check step (a step that reads the compiled classes and contributes nothing,
 * {@link Plugins#check}), and the one place that decides it. A verb does what its name says: build
 * makes the artifact, test runs the tests, guard judges the code. So the lint plugin's steps
 * (Checkstyle, PMD, SpotBugs, detekt: {@code [java.lint]}, written by hand or by {@code jk import})
 * run where the verb runs the guard lanes ({@code jk guard}, {@code jk test -g}), and in every verb
 * that builds the jar only when the table writes {@code run-on = "build"}, as before. The Apache
 * Commons projects run these tools only from their {@code <defaultGoal>}, never at {@code package}.
 * Any other plugin's check runs where the verb builds the jar, as before.
 */
final class LintVerb {

    /** The plugin whose checks this class places. */
    static final String PLUGIN = "lint";

    /** The table key that names the verb: {@link #GUARD} (the default) or {@link #BUILD}. */
    static final String KEY = "run-on";

    static final String GUARD = "guard";
    static final String BUILD = "build";

    private LintVerb() {}

    /**
     * Where a verb's plan stands for check steps: {@code built}, it builds the jar (not {@code jk
     * compile} or {@code jk run}); {@code judged}, it runs the guard lanes and judges (not {@code jk
     * guard explain} or {@code freeze}).
     */
    record Checks(boolean built, boolean judged) {}

    /** Whether a check step of {@code a} is planned under {@code checks}. */
    static boolean planned(ActivePlugin a, Checks checks) {
        return planned(a.manifest().id(), a.config().values(), checks);
    }

    /** Whether a check step of plugin {@code id}, its table {@code values}, is planned under {@code checks}. */
    static boolean planned(String id, Map<String, Object> values, Checks checks) {
        if (!checks.built()) return false;
        if (!PLUGIN.equals(id)) return true;
        return checks.judged() || BUILD.equals(values.get(KEY));
    }

    /**
     * {@code a}'s table as its steps read and key it: without {@link #KEY}, which places the steps
     * and changes nothing they do, so moving a table between the verbs keeps its cache.
     */
    static Map<String, Object> keyed(ActivePlugin a) {
        return keyed(a.manifest().id(), a.config().values());
    }

    static Map<String, Object> keyed(String id, Map<String, Object> values) {
        if (!PLUGIN.equals(id) || !values.containsKey(KEY)) return values;
        Map<String, Object> out = new LinkedHashMap<>(values);
        out.remove(KEY);
        return out;
    }
}
