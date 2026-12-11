// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import java.util.regex.Pattern;

/**
 * A line of HotSpot's own unified logging ({@code -Xlog}), as its default decorations start it:
 * {@code [12.345s][warning][jfr,system] Error in Periodic task: Metaspace}. Such a line is the JVM's
 * and says nothing of the tests: a JVM whose tests stopped can print one every second for ever (JFR's
 * periodic task failing in a JVM out of Metaspace; GC lines under {@code -Xlog:gc}), so it is no
 * sign of life to the hang watch ({@code TestWatch}).
 */
final class JvmLogLine {

    private static final Pattern DECORATED =
            Pattern.compile("\\[[0-9.]+m?s\\]\\[(?:error|warning|info|debug|trace) *\\]\\[[a-z0-9_,]+ *\\]");

    private JvmLogLine() {}

    /** Whether {@code line} starts as HotSpot's unified logging starts a line. */
    static boolean is(String line) {
        return DECORATED.matcher(line).lookingAt();
    }
}
