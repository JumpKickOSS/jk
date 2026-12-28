// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.kotlin;

import cc.jumpkick.compat.BuildTool;
import cc.jumpkick.compat.DistMirrors;
import cc.jumpkick.compat.ToolDistribution;
import cc.jumpkick.version.LanguageCompiler;
import cc.jumpkick.version.Versions;
import java.net.URI;
import org.jspecify.annotations.Nullable;

/**
 * Picks the Kotlin distribution to use for compiling {@code .kt} sources. Mirrors {@code
 * cc.jumpkick.mvn.MavenResolver} / {@code cc.jumpkick.gradle.GradleResolver}: a default pinned
 * version, downloaded once into {@code $JK_STORE_DIR/tools/kotlin/<version>/} and reused
 * thereafter.
 */
public final class KotlinResolver {

    /**
     * The oldest {@code -api-version} the floor compiler accepts ("API version 1.9 is no longer
     * supported; use version 2.0 or greater"): a module on an older stdlib compiles against this API
     * and needs at least {@link #OLDEST_API_STDLIB} at run time.
     */
    public static final String OLDEST_API = "2.0";

    /** The oldest {@code -language-version} and {@code -api-version} a compiler of {@code compiler} takes. */
    public static String oldestLanguage(String compiler) {
        return "2.4".equals(majorMinor(compiler)) ? OLDEST_API : "2.2";
    }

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

    private KotlinResolver() {}

    public static ToolDistribution defaultDistribution() {
        return distributionFor(LanguageCompiler.KOTLIN.standard());
    }

    /**
     * The distribution for an explicit Kotlin version, from the configured mirror ({@link DistMirrors}).
     * The one place this URL is built.
     */
    public static ToolDistribution distributionFor(@Nullable String version) {
        String v = version == null || version.isBlank() ? LanguageCompiler.KOTLIN.standard() : version.trim();
        URI uri = DistMirrors.base(DistMirrors.Dist.KOTLIN).resolve("v" + v + "/kotlin-compiler-" + v + ".zip");
        return new ToolDistribution(BuildTool.KOTLIN, v, uri, "zip");
    }
}
