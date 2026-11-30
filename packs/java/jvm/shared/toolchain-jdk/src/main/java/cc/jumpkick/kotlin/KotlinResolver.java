// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.kotlin;

import cc.jumpkick.compat.BuildTool;
import cc.jumpkick.compat.DistMirrors;
import cc.jumpkick.compat.ToolDistribution;
import cc.jumpkick.version.Versions;
import java.net.URI;
import org.jspecify.annotations.Nullable;

/**
 * Picks the Kotlin distribution to use for compiling {@code .kt} sources. Mirrors {@code
 * cc.jumpkick.mvn.MavenResolver} / {@code cc.jumpkick.gradle.GradleResolver}: a default pinned
 * version, downloaded once into {@code $JK_STORE_DIR/tools/kotlin/<version>/} and reused
 * thereafter.
 *
 * <p>v0.6 first iteration: no project-level pin yet (a {@code kotlin} field on {@code
 * jk.toml} lands when more user code lives in Kotlin). {@link #defaultDistribution()} is the single
 * source of truth.
 */
public final class KotlinResolver {

    /**
     * The oldest Kotlin jk's compile path drives. Two reasons stack:
     *
     * <ul>
     *   <li>The Kotlin compile path runs the Build Tools API via its {@code KotlinToolchains} entry
     *       point, which only exists in 2.4.0+.
     *   <li>2.4.0 itself is unusable for jk: its K2 frontend cannot compile a script using {@code
     *       @file:Import} ({@code Expected FirResolvedTypeRef with ConeKotlinType but was
     *       FirUserTypeRefImpl}), which build logic needs in order to split a large script without
     *       compiling several. Reproduced against Kotlin's own {@code main.kts} definition, so it is
     *       the compiler and not jk's wiring. 2.4.10 fixes it.
     * </ul>
     *
     * <p>The floor is therefore a patch version. A project declaring a Kotlin below it compiles with
     * the floor ({@link #floored}): the lock pins the floor and notes it, the build warns once per
     * module, and an import writes the floor with a row.
     */
    public static final String FLOOR_VERSION = "2.4.10";

    /**
     * The oldest {@code -api-version} the floor compiler accepts ("API version 1.9 is no longer
     * supported; use version 2.0 or greater"): a module on an older stdlib compiles against this API
     * and needs at least {@link #OLDEST_API_STDLIB} at run time.
     */
    public static final String OLDEST_API = "2.0";

    /** The stdlib of {@link #OLDEST_API}: what an import raises older {@code org.jetbrains.kotlin} pins to. */
    public static final String OLDEST_API_STDLIB = "2.0.21";

    /**
     * The {@code -api-version} a compiler of {@code compiler} needs to emit nothing the {@code stdlib}
     * the module runs on lacks (code compiled by 2.4 calls 2.x internals such as {@code SpillingKt}):
     * the stdlib's major.minor, never below {@link #OLDEST_API}; null when the stdlib is the
     * compiler's own line or newer.
     */
    public static @Nullable String apiVersionFor(String compiler, String stdlib) {
        String c = majorMinor(compiler);
        String s = majorMinor(stdlib);
        if (c == null || s == null || Versions.compare(s, c) >= 0) return null;
        return Versions.compare(s, OLDEST_API) < 0 ? OLDEST_API : s;
    }

    /** True when a stdlib of {@code version} is older than any API the floor compiler targets. */
    public static boolean belowOldestApi(String version) {
        String s = majorMinor(version);
        return s != null && Versions.compare(s, OLDEST_API) < 0;
    }

    private static @Nullable String majorMinor(String version) {
        String[] parts = version.trim().split("[.-]");
        if (parts.length < 2
                || !parts[0].chars().allMatch(Character::isDigit)
                || !parts[1].chars().allMatch(Character::isDigit)) return null;
        return parts[0] + "." + parts[1];
    }

    /** jk's bundled default Kotlin version. Never below {@link #FLOOR_VERSION}. */
    public static final String DEFAULT_VERSION = FLOOR_VERSION;

    private KotlinResolver() {}

    public static ToolDistribution defaultDistribution() {
        return distributionFor(DEFAULT_VERSION);
    }

    /** True when {@code version} sorts below {@link #FLOOR_VERSION} as a Maven version, a pre-release of the floor included. */
    public static boolean belowFloor(String version) {
        return Versions.compare(version.trim(), FLOOR_VERSION) < 0;
    }

    /** The compiler jk drives for a declared {@code version}: itself, or {@link #FLOOR_VERSION} when it is below the floor. */
    public static String floored(String version) {
        return belowFloor(version) ? FLOOR_VERSION : version;
    }

    /**
     * The one sentence for a manifest whose {@code kotlin} is below the floor: what jk compiles with
     * and what to check. The lock and the build both say it; an import rewrites the manifest instead.
     */
    public static String floorNote(String declared) {
        return "kotlin " + declared + " is below JumpKick's minimum, so " + FLOOR_VERSION
                + " compiles it; set kotlin = \"" + FLOOR_VERSION + "\"";
    }

    /**
     * The distribution for an explicit Kotlin version, from the configured mirror ({@link DistMirrors}).
     * The one place this URL is built.
     */
    public static ToolDistribution distributionFor(@Nullable String version) {
        String v = version == null || version.isBlank() ? DEFAULT_VERSION : version.trim();
        URI uri = DistMirrors.base(DistMirrors.Dist.KOTLIN).resolve("v" + v + "/kotlin-compiler-" + v + ".zip");
        return new ToolDistribution(BuildTool.KOTLIN, v, uri, "zip");
    }
}
