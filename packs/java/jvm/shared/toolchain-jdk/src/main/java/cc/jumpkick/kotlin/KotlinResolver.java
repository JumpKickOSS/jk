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
     * The oldest {@code -language-version} and {@code -api-version} a compiler of {@code compiler}
     * takes ("API version 2.0 is no longer supported; use version 2.2 or greater instead"), and so
     * the oldest line of the standard library it compiles for.
     */
    public static String oldestLanguage(String compiler) {
        return "2.4".equals(majorMinor(compiler)) ? "2.0" : "2.2";
    }

    /** The last stdlib of {@link #oldestLanguage}: what an import raises older {@code org.jetbrains.kotlin} pins to. */
    public static String oldestStdlib(String compiler) {
        return "2.0".equals(oldestLanguage(compiler)) ? "2.0.21" : "2.2.21";
    }

    /**
     * The {@code -api-version} a compiler of {@code compiler} needs to emit nothing the {@code stdlib}
     * the module runs on lacks (code compiled by 2.4 calls 2.x internals such as {@code SpillingKt}):
     * the stdlib's major.minor; null when the stdlib is the compiler's own line or newer. There is none
     * for a stdlib {@link #belowOldest}.
     */
    public static @Nullable String apiVersionFor(String compiler, String stdlib) {
        String c = majorMinor(compiler);
        String s = majorMinor(stdlib);
        return c == null || s == null || Versions.compare(s, c) >= 0 ? null : s;
    }

    /** True when {@code stdlib} is older than any a compiler of {@code compiler} compiles for. */
    public static boolean belowOldest(String compiler, String stdlib) {
        String s = majorMinor(stdlib);
        return s != null && Versions.compare(s, oldestLanguage(compiler)) < 0;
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
