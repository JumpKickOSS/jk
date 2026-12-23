// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.jdk;

import org.jspecify.annotations.Nullable;

/**
 * Resolves keyword specs ({@code lts}/{@code stable}/{@code latest} → Temurin major;
 * {@code native} → latest Oracle GraalVM) from the current JetBrains feed.
 */
public final class JdkKeywords {

    private JdkKeywords() {}

    /**
     * Parse the leading digit sequence of a JDK version string (e.g. {@code "25"} from {@code
     * "25.0.3"}).
     */
    public static @Nullable Integer leadingMajor(@Nullable String version) {
        if (version == null || version.isEmpty()) return null;
        int end = 0;
        while (end < version.length() && Character.isDigit(version.charAt(end))) end++;
        if (end == 0) return null;
        try {
            return Integer.parseInt(version.substring(0, end));
        } catch (NumberFormatException e) {
            return null;
        }
    }
}
