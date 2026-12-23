// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.jdk;

import org.jspecify.annotations.Nullable;

/**
 * De-facto default GraalVM when no explicit {@code jk jdk graal} / lock {@code [graal]} is set:
 * preferred newest among Oracle GraalVM and GraalVM CE. Pure/offline — not persisted ({@link
 * JdkInventory} wins when present).
 */
public final class DefaultGraalPolicy {

    private DefaultGraalPolicy() {}

    /**
     * True for the two GraalVM flavours. Takes the vendor alone, for a caller holding a catalog
     * entry rather than an installed hit — {@code JdkInstaller} asks this to decide whether an
     * install has to carry a {@code native-image} launcher to count as finished.
     */
    public static boolean isGraal(@Nullable JdkVendor vendor) {
        return vendor == JdkVendor.ORACLE_GRAALVM || vendor == JdkVendor.GRAALVM_CE;
    }
}
