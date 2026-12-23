// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.jdk;

import cc.jumpkick.model.JdkTable;
import cc.jumpkick.model.ToolchainSpec;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.List;
import java.util.Locale;
import java.util.Optional;
import org.jspecify.annotations.Nullable;

/** Which installed JDK meets what a manifest requires ({@code jdk = { …, required = true }}). */
public final class JdkMatch {

    private JdkMatch() {}

    /** The newest installed hit meeting {@code required}, or empty when none does and jk must install. */
    public static Optional<JdkHit> choose(List<JdkHit> installed, ToolchainSpec required) {
        return best(installed.stream().filter(h -> satisfies(h, required)).toList());
    }

    /** True when {@code hit} is of the vendor and the version {@code required} requires. */
    public static boolean satisfies(JdkHit hit, ToolchainSpec required) {
        return (required.requiredVendor().isEmpty() || vendorMatches(hit.vendor(), required.requiredVendor()))
                && JdkTable.admits(hit.version(), required.requiredVersion());
    }

    /** A sentence naming what {@code required} requires, for messages: {@code temurin >=25.0.5}. */
    public static String requirementText(ToolchainSpec required) {
        String t = (required.requiredVendor() + " " + required.requiredVersion()).strip();
        return t.isEmpty() ? "a JDK" : t;
    }

    /**
     * Catalog/install spec for an unmet requirement ({@code temurin-25}, {@code 25}, {@code temurin}). An exact
     * build installs that build; a required major or patch floor installs the major's newest, which
     * the caller holds to the floor once it is on disk.
     */
    public static String installSpec(ToolchainSpec required) {
        String version = required.requiredVersion();
        if (version.startsWith(">=") || version.indexOf('.') < 0) {
            version = version.replace(">=", "");
            Integer major = JdkKeywords.leadingMajor(version);
            if (major != null) version = String.valueOf(major);
        }
        String vendor = required.requiredVendor();
        return vendor.isEmpty() ? version : version.isEmpty() ? vendor : vendor + "-" + version;
    }

    public static boolean vendorMatches(JdkVendor vendor, String locked) {
        if (vendor == null || locked == null || locked.isBlank()) return false;
        String want = locked.strip().toLowerCase(Locale.ROOT);
        if (vendor.jbPrefix().isPresent() && vendor.jbPrefix().get().equalsIgnoreCase(want)) return true;
        if (vendor.foojayDistro().isPresent() && vendor.foojayDistro().get().equalsIgnoreCase(want)) {
            return true;
        }
        if (vendor.sdkmanSuffix().isPresent() && vendor.sdkmanSuffix().get().equalsIgnoreCase(want)) {
            return true;
        }
        return vendor.name().replace('_', '-').equalsIgnoreCase(want);
    }

    public static boolean sameHome(@Nullable Path a, @Nullable Path b) {
        if (a == null || b == null) return false;
        try {
            return Files.isSameFile(a, b);
        } catch (IOException e) {
            return a.toAbsolutePath().normalize().equals(b.toAbsolutePath().normalize());
        }
    }

    public static Optional<JdkHit> hitFor(Path home, List<JdkHit> installed) {
        if (home == null || installed == null) return Optional.empty();
        for (JdkHit h : installed) {
            if (sameHome(h.home(), home)) return Optional.of(h);
        }
        return Optional.empty();
    }

    private static Optional<JdkHit> best(List<JdkHit> pool) {
        if (pool.isEmpty()) return Optional.empty();
        List<JdkHit> sorted = new ArrayList<>(pool);
        sorted.sort(Comparator.comparingInt((JdkHit h) -> {
                    Integer m = JdkKeywords.leadingMajor(h.version());
                    return m == null ? Integer.MIN_VALUE : m;
                })
                .reversed()
                .thenComparing(
                        h -> h.version() == null ? "" : JdkSelector.versionKey(h.version()), Comparator.reverseOrder())
                .thenComparingInt(
                        h -> h.vendor() == null ? Integer.MAX_VALUE : h.vendor().preferenceRank()));
        return Optional.of(sorted.getFirst());
    }
}
