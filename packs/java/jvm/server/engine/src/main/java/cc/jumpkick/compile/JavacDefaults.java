// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compile;

import cc.jumpkick.model.DebugInfo;
import java.util.ArrayList;
import java.util.List;

/**
 * The javac flags jk adds to every compile before the user's own: the debug-info level and the
 * lint policy.
 *
 * <p>Debug info defaults to {@link DebugInfo#FULL} ({@code -g}), matching Gradle and Maven,
 * so a debugger attached to a jk-built JVM sees local variable names; {@code [java.build] debug} picks
 * another level. Lint defaults to {@code -Xlint:deprecation,unchecked} so deprecation/unchecked
 * warnings surface; they are reported through the warn channel and never fail the build, so a
 * compile whose own arguments hold {@code -Werror} goes without jk's lint: javac would fail on
 * warnings nobody asked for. {@code [java.build] lint = false} turns them off everywhere.
 *
 * <p>Every flag here precedes the user's, so a flag the user passes through a profile or {@code
 * [java.javac] args} wins where javac takes the last one.
 */
public final class JavacDefaults {

    private JavacDefaults() {}

    /** The lint flags injected when {@code [java.build] lint} is on. */
    public static final List<String> LINT_ARGS = List.of("-Xlint:deprecation,unchecked");

    /** javac's flag that fails a compile on a warning, alone or with the categories it holds for. */
    private static final String WERROR = "-Werror";

    /**
     * The effective javac args: the debug-info flag, jk's lint flags (when {@code lintEnabled}, and
     * {@code args} do not make a warning an error), then {@code args}, every other argument of the
     * compile: a profile's, the project's, a plugin's.
     */
    public static List<String> effectiveArgs(boolean lintEnabled, DebugInfo debug, List<String> args) {
        List<String> out = new ArrayList<>(1 + LINT_ARGS.size() + args.size());
        out.add(debug.javacFlag());
        if (lintEnabled && args.stream().noneMatch(a -> a.equals(WERROR) || a.startsWith(WERROR + ":"))) {
            out.addAll(LINT_ARGS);
        }
        out.addAll(args);
        return List.copyOf(out);
    }
}
