// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.jdk;

import java.util.Objects;

/**
 * Plain-text {@code ensure-jdk} progress for the TUI / dashboard detail segment.
 *
 * <p>{@code downloading Temurin 25 ▰▰▰▰▰▱▱▱▱▱ 50%} then {@code installing Temurin 25 ▰…▰ 100%}.
 * Glyphs and percent live in the string so every client can paint the same shape; coloring is
 * client-side.
 */
public final class JdkProgressLabel {

    private JdkProgressLabel() {}

    /**
     * Short tree name: product + major ({@code Temurin 25}), matching the build-row mock. Falls
     * back to {@code JDK} when the feed row is missing a product.
     */
    public static String compactName(JdkCatalog.Entry entry) {
        Objects.requireNonNull(entry, "entry");
        String product = entry.product() == null || entry.product().isBlank() ? "JDK" : entry.product();
        return product + " " + entry.majorVersion();
    }
}
