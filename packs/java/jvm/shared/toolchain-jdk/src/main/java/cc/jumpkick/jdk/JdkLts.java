// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.jdk;

/**
 * Knows which JDK majors are LTS, without an external service call.
 *
 * <p>jk targets the forward-facing Java/Kotlin developer; 8 and 11 are intentionally <em>not</em>
 * recognised as LTS here — they're below the floor enforced by {@link SupportedJdk#MIN_MAJOR}. The
 * LTS cadence we encode is the post-Sep-2021 one: every 4th major starting at 17 ({@code 17, 21,
 * 25, 29, 33, …}).
 *
 */
public final class JdkLts {

    private JdkLts() {}

    /** The first LTS major to follow the every-4-years cadence (Sep 2021). */
    private static final int CADENCE_BASE = 17;

    /**
     * The newest LTS major that has reached GA as of this jk build — the offline source of truth
     * for "latest LTS" when the JetBrains feed isn't consulted (e.g. fast build-time JDK resolution
     * / the de-facto-default rule). Bump when a new LTS ships.
     */
    public static final int OFFLINE_LATEST_LTS = 25;

    /**
     * Is {@code major} an LTS release per Oracle's post-2021 cadence? Does not check whether the
     * major has actually shipped.
     */
    public static boolean isLtsMajor(int major) {
        if (major < CADENCE_BASE) return false;
        return (major - CADENCE_BASE) % 4 == 0;
    }
}
