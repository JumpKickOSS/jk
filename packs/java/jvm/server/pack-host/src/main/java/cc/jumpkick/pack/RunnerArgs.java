// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.regex.Pattern;

/**
 * The test runner's arguments as a run narrows them ({@code TestRunner}'s {@code --filter},
 * {@code --method=}, {@code --exclude-tags=}): which classes a run may leave out, and the
 * arguments with classes left out (settled ones, or those a JVM that ran out of heap finished).
 */
final class RunnerArgs {

    private RunnerArgs() {}

    /** Whether a run with these runner arguments may leave whole classes out: none names a method. */
    static boolean leavable(List<String> runnerArgs) {
        for (String a : runnerArgs) if (a.startsWith("--method=")) return false;
        return true;
    }

    /**
     * {@code runnerArgs} with {@code classes} (top-level, fully qualified) and their nested classes
     * left out of the runner's class filter, which keeps its own pattern
     * ({@code TestRunner.classNamePattern}: a substring unless anchored).
     */
    static List<String> withoutClasses(List<String> runnerArgs, List<String> classes) {
        if (classes.isEmpty()) return runnerArgs;
        StringBuilder names = new StringBuilder();
        for (String c : classes) {
            if (names.length() > 0) names.append('|');
            names.append(Pattern.quote(c));
        }
        String keep = ".*";
        List<String> out = new ArrayList<>();
        for (String a : runnerArgs) {
            if (a.startsWith("--filter=")) {
                // The runner matches whole names: an anchored pattern as it is, any other as a substring.
                String raw = a.substring("--filter=".length()).trim();
                String f = raw;
                if (raw.startsWith("^") || raw.endsWith("$")) {
                    if (f.startsWith("^")) f = f.substring(1);
                    if (f.endsWith("$")) f = f.substring(0, f.length() - 1);
                } else {
                    f = ".*" + raw + ".*";
                }
                keep = "(?:" + f + ")";
                continue;
            }
            out.add(a);
        }
        out.add("--filter=^(?!(?:" + names + ")(?:\\$.*)?$)" + keep + "$");
        return out;
    }

    /** The runner arguments of a spec from before it carried them: the excluded tags alone. */
    static List<String> excludeTags(Map<String, Object> spec) {
        List<String> exclude = J.strs(spec, "excludeTags");
        return exclude.isEmpty() ? List.of() : List.of("--exclude-tags=" + String.join(",", exclude));
    }
}
