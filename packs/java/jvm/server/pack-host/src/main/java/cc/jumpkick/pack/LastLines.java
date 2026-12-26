// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.PickedUpOptions;
import java.util.ArrayDeque;
import java.util.List;
import org.jspecify.annotations.Nullable;

/**
 * What a suite's test JVMs said last outside the protocol, for a run that ended with no result to
 * show: the first error one of them said it died of ({@link TestJvmEnd#deathLine}), else the last
 * {@value #KEPT} lines. An error's trace fills those with frames that name nothing.
 */
final class LastLines {

    private static final int KEPT = 8;

    private final ArrayDeque<String> last = new ArrayDeque<>();
    private @Nullable String death;

    synchronized void add(String line) {
        if (death == null) death = TestJvmEnd.deathLine(line);
        last.addLast(line);
        if (last.size() > KEPT) last.removeFirst();
    }

    /** The error or the lines, as the end of a sentence; "" when the JVMs printed none. */
    synchronized String said() {
        if (death != null) return ": " + death;
        List<String> said = PickedUpOptions.drop(List.copyOf(last));
        return said.isEmpty() ? "" : ": " + String.join(" | ", said);
    }
}
