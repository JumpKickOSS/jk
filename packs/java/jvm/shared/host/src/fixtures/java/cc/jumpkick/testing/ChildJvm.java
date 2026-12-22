// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testing;

import java.util.List;
import java.util.stream.Collectors;

/**
 * A JVM a test starts to read what it prints.
 *
 * <p>A test JVM is given the variables every JVM reads its options from as the caller has them, and
 * a JVM that finds {@code JAVA_TOOL_OPTIONS} or {@code _JAVA_OPTIONS} says so in a line of its own
 * on stderr. A test that compares a child's merged output line for line would then fail on a machine
 * that sets one.
 */
public final class ChildJvm {

    /** The variables every JVM reads its options from. */
    private static final List<String> OPTIONS = List.of("JAVA_TOOL_OPTIONS", "_JAVA_OPTIONS", "JDK_JAVA_OPTIONS");

    private ChildJvm() {}

    /** {@code builder}, its child started without the caller's JVM options. */
    public static ProcessBuilder plain(ProcessBuilder builder) {
        builder.environment().keySet().removeAll(OPTIONS);
        return builder;
    }

    /**
     * {@code output} less the lines in which the JVM names the options it picked up, for a child the
     * code under test starts, whose environment is that code's to decide.
     */
    public static String said(String output) {
        return output.lines()
                .filter(line -> OPTIONS.stream().noneMatch(name -> line.contains("Picked up " + name + ":")))
                .map(line -> line + "\n")
                .collect(Collectors.joining());
    }
}
