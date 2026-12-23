// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import java.util.List;
import java.util.regex.Pattern;

/**
 * The line a JVM prints for each options variable it finds in its environment, before it runs
 * anything: {@code Picked up JAVA_TOOL_OPTIONS: …}. It is on stderr whether the program goes on to
 * succeed or fail, so a failure that quotes its child's output leaves it out ({@link #drop}): a child
 * that said nothing else said nothing.
 */
public final class PickedUpOptions {

    /** The launcher says {@code NOTE:} ahead of its own variable; the JVM library does not of its two. */
    private static final Pattern LINE = Pattern.compile(
            "^(?:NOTE: )?Picked up (?:JAVA_TOOL_OPTIONS|_JAVA_OPTIONS|JDK_JAVA_OPTIONS):", Pattern.MULTILINE);

    /**
     * What a JVM that did not start says; the options it picked up may then be the reason. The
     * last three are an agent's refusal: the debug agent's options or port, and one written in Java.
     */
    private static final List<String> NOT_STARTED = List.of(
            "Could not create the Java Virtual Machine",
            "Error occurred during initialization of ",
            "ERROR: JDWP ",
            "JDWP exit error ",
            "processing of -javaagent failed");

    private PickedUpOptions() {}

    /** Whether {@code line} is the JVM naming the options it picked up. */
    public static boolean is(String line) {
        return LINE.matcher(line).lookingAt();
    }

    /** {@code output} less those lines; all of it when the JVM did not start. */
    public static String drop(String output) {
        if (!LINE.matcher(output).find() || NOT_STARTED.stream().anyMatch(output::contains)) return output;
        StringBuilder kept = new StringBuilder(output.length());
        for (String line : output.split("(?<=\n)")) if (!is(line)) kept.append(line);
        return kept.toString();
    }

    /** As {@link #drop(String)} for output held as lines. */
    public static List<String> drop(List<String> lines) {
        String all = String.join("\n", lines);
        if (drop(all).equals(all)) return lines;
        return lines.stream().filter(line -> !is(line)).toList();
    }
}
