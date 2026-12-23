// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.jdk;

/**
 * Which JDK majors jk surfaces: floor {@link #MIN_MAJOR} (17), every LTS at or above it, plus the
 * single newest major in the filtered set (bleeding edge between LTS cuts).
 */
public final class SupportedJdk {

    /** Lowest major jk will accept anywhere. */
    public static final int MIN_MAJOR = 17;

    private SupportedJdk() {}

    /**
     * Cheap "is this major fundamentally acceptable" check — strictly the {@link #MIN_MAJOR} floor.
     * Use this for jk.toml parsing where we don't have catalog context yet; downstream resolution
     * will reject non-LTS / non-latest values when the catalog filter strips them.
     */
    public static boolean isSupported(int major) {
        return major >= MIN_MAJOR;
    }

    /**
     * Full predicate: an LTS at or above 17, or the single latest major in the surrounding set.
     * {@code latestAvailable} is the max major the caller wants to admit as "current"; pass it 0 to
     * mean "no latest pass" (LTS-only).
     */
    public static boolean isFirstClass(int major, int latestAvailable) {
        if (major < MIN_MAJOR) return false;
        if (JdkLts.isLtsMajor(major)) return true;
        return latestAvailable > 0 && major == latestAvailable;
    }
}
