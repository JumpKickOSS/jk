// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.orchestrator;

import cc.jumpkick.config.TestSelection;
import java.util.List;
import org.jspecify.annotations.Nullable;

/**
 * What a {@code --class} selection that matched nothing means, per module and for the run.
 *
 * <p>The patterns are judged against the whole run, not each module: in a workspace most modules
 * do not contain the class the user named, and each of them skips. Only when no module matched
 * anything is the pattern a typo, and a typo must never pass green. A standalone project is its own
 * run, so there the empty match fails on the spot, and so does a module a qualified pattern names
 * ({@code server/engine:EngineIT}): the pattern was meant for it alone. Either way it is a {@link
 * #NO_TESTS_MATCHED} usage error, not a failed test.
 */
public final class TestClassMatch {

    /** The diagnostic code of a selection that matched no test: a usage error, never a red test. */
    public static final String NO_TESTS_MATCHED = "no-tests-matched";

    private TestClassMatch() {}

    /**
     * True when no pattern's class half carries a {@code *}: the selection names its classes, so a named class
     * the tag filter drops fails the run instead of passing green without it. A wildcard composes
     * with the tag filter, and the classes it reaches that the filter drops are a warning.
     */
    public static boolean namesClasses(TestSelection selection) {
        return !selection.classes().isEmpty()
                && selection.classes().stream().noneMatch(p -> {
                    int hash = p.indexOf('#');
                    return (hash < 0 ? p : p.substring(0, hash)).indexOf('*') >= 0;
                });
    }

    /** The failure line: the patterns, so the typo is on the screen; "tests" when one names a method. */
    public static String noMatchMessage(List<String> patterns) {
        boolean method = patterns.stream().anyMatch(p -> p.indexOf('#') >= 0);
        return "no test " + (method ? "methods" : "classes") + " matched --class " + String.join(", ", patterns);
    }

    /**
     * The failure line. It opens with the patterns; when they name classes a suite the run did not
     * select owns, {@code suiteHint} naming that suite follows, then any {@code tag-excluded}
     * warning. Otherwise the {@code tag-excluded} warning alone when the {@code -I}/{@code -E}
     * filter dropped what the patterns named, since it names each class, its tags and the flag to
     * drop.
     */
    public static String noMatchMessage(
            TestSelection selection, @Nullable String tagExcluded, @Nullable String suiteHint) {
        String head = noMatchMessage(selection.classes());
        String tagged = tagExcluded == null || tagExcluded.isBlank() ? null : tagExcluded;
        if (suiteHint != null && !suiteHint.isBlank()) {
            String line = head + ": " + suiteHint;
            return tagged != null ? line + "; " + tagged : line;
        }
        return tagged == null ? head : tagged;
    }
}
