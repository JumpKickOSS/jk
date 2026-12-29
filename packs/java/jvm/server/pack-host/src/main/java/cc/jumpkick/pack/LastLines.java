// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.PickedUpOptions;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.List;
import org.jspecify.annotations.Nullable;

/**
 * What a suite's test JVMs said last, for a run that ended with no result to
 * show: the test classes its runner could not discover, each with its cause, or the first error one of
 * them said it died of ({@link TestJvmEnd#deathLine}), else the last {@value #KEPT} lines. An error's
 * trace fills those with frames that name nothing.
 */
final class LastLines {

    private static final int KEPT = 8;

    private final ArrayDeque<String> last = new ArrayDeque<>();
    private @Nullable String death;

    /** What jk's runner heads the classes it could not discover with (its {@code DiscoveryFailures}). */
    private static final String UNDISCOVERED = "jk-test-runner: test discovery failed: ";

    private static final int CLASS_LINES = 24;

    /** That line without the runner's name, and under it the classes and their causes. */
    private final List<String> undiscovered = new ArrayList<>();

    synchronized void add(String line) {
        if (undiscovered.isEmpty() && line.startsWith(UNDISCOVERED)) {
            undiscovered.add(line.substring("jk-test-runner: ".length()));
        } else if (!undiscovered.isEmpty()
                && undiscovered.size() <= CLASS_LINES
                && (line.startsWith("  class: ") || line.startsWith("  caused by: "))) {
            undiscovered.add(line);
        }
        if (death == null) death = TestJvmEnd.deathLine(line);
        last.addLast(line);
        if (last.size() > KEPT) last.removeFirst();
    }

    /** Why a run whose JVM ended with {@code exit} has no result. */
    synchronized String why(int exit) {
        return undiscovered.isEmpty() ? "the test JVM exited " + exit + said() : String.join("\n", undiscovered);
    }

    /** The error or the lines, as the end of a sentence; "" when the JVMs printed none. */
    synchronized String said() {
        if (death != null) return ": " + death;
        List<String> said = PickedUpOptions.drop(List.copyOf(last));
        return said.isEmpty() ? "" : ": " + String.join(" | ", said);
    }
}
