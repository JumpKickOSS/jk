// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.base;

import cc.jumpkick.compat.ToolDistribution;
import cc.jumpkick.compat.ToolProgress;
import cc.jumpkick.compat.ToolProvisioning;
import cc.jumpkick.compat.ToolRegistry;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.http.Http;
import cc.jumpkick.kotlin.KotlinResolver;
import cc.jumpkick.layout.LanguageRuntimes;
import cc.jumpkick.lock.LockView;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.version.LanguageCompiler;
import java.io.IOException;
import java.nio.file.Path;
import java.util.function.Consumer;
import org.jspecify.annotations.Nullable;

/**
 * Resolves the Kotlin distribution for {@code kotlinc}: {@code KOTLIN_HOME}, else auto-install
 * under {@code $JK_STORE_DIR/tools/kotlin/}.
 */
public final class CompileToolchain {

    private CompileToolchain() {}

    /**
     * Pick the Kotlin compiler version to provision: the version pinned in {@code jk-lock.toml} (resolved
     * by {@code jk lock}) if present, else an exact {@code kotlin} pin, else {@code null}
     * which falls back to the bundled default distribution.
     */
    public static @Nullable String kotlinVersionFor(Lockfile lock, JkBuild project) {
        if (lock != null && lock.kotlin() != null && !lock.kotlin().isBlank()) {
            return lock.kotlin();
        }
        if (project != null && project.project().kotlin() instanceof VersionSelector.Exact exact) {
            return exact.version();
        }
        return null;
    }

    /**
     * Pick the Groovy compiler version to provision, mirroring {@link #kotlinVersionFor}:
     * the locked {@code org.apache.groovy:groovy} runtime first — the compiler must match what
     * actually ships (caret/tilde pins and BOM-managed grails floats resolve here,
     * else an exact {@code groovy} pin, else {@code null} (bundled default). A runtime
     * older than the compilers jk drives, which only a platform or another library brings, is
     * compiled for by {@link LanguageCompiler#advised}, and the build says so once.
     */
    public static @Nullable String groovyVersionFor(Lockfile lock, JkBuild project) {
        String runtime = groovyRuntime(lock);
        if (runtime != null) {
            return LanguageCompiler.GROOVY.belowFloor(runtime) ? LanguageCompiler.GROOVY.advised() : runtime;
        }
        if (project != null && project.project().groovy() instanceof VersionSelector.Exact exact) {
            return exact.version();
        }
        return null;
    }

    /** The {@code org.apache.groovy:groovy} on the member's class path, null when it has none. */
    public static @Nullable String groovyRuntime(@Nullable Lockfile lock) {
        return onClassPath(lock, "org.apache.groovy:groovy");
    }

    /** The {@code kotlin-stdlib} on the member's class path, null when it has none. */
    public static @Nullable String kotlinLibrary(@Nullable Lockfile lock) {
        return onClassPath(lock, LanguageRuntimes.KOTLIN);
    }

    /** The version of {@code module} the member compiles and runs with; a processor's own is none of it. */
    private static @Nullable String onClassPath(@Nullable Lockfile lock, String module) {
        Lockfile.Artifact row = lock == null ? null : lock.on(LockView.TEST).row(module);
        return row == null ? null : row.version();
    }

    /**
     * Pick the Scala 3 compiler version: lock pin first, else the locked {@code scala3-library_3}
     * artifact, else an exact {@code scala} pin, else {@code null} (bundled default).
     */
    public static @Nullable String scalaVersionFor(@Nullable Lockfile lock, JkBuild project) {
        if (lock != null && lock.scala() != null && !lock.scala().isBlank()) {
            return lock.scala();
        }
        String library = onClassPath(lock, "org.scala-lang:scala3-library_3");
        if (library != null) return library;
        if (project != null && project.project().scala() instanceof VersionSelector.Exact exact) {
            return exact.version();
        }
        return null;
    }

    /**
     * The Kotlin home for {@code version}, provisioned when absent; a one-line provisioning notice
     * ("Linked/Installed Kotlin …") goes to {@code notice}, whose owner decides how to surface it.
     */
    public static Path resolveKotlinHome(Path cacheDir, @Nullable String versionOverride, Consumer<String> notice) {
        return resolveKotlinHome(cacheDir, versionOverride, notice, ToolProgress.NONE);
    }

    /** As above, drawing a download's progress on {@code progress}, as a JDK download draws its own. */
    public static Path resolveKotlinHome(
            Path cacheDir, @Nullable String versionOverride, Consumer<String> notice, ToolProgress progress) {
        // ToolProvisioning already runs the EnvVarProbe (which reads
        // KOTLIN_HOME), so we don't need a separate fast-path. Going
        // through the full plan guarantees we leave a symlink under
        // $JK_STORE_DIR/tools/kotlin/<version>/ — subsequent invocations
        // don't depend on the env var still being set.
        Path toolsRoot = JkDirs.tools();
        ToolRegistry registry = new ToolRegistry(toolsRoot);
        ToolDistribution dist = KotlinResolver.distributionFor(versionOverride);
        try {
            boolean refresh = SessionContext.current().config().forceOr(false);
            ToolProvisioning.Result result = ToolProvisioning.provision(
                    dist, registry, new Http(), new ToolProvisioning.Policy(false, refresh), progress);
            switch (result.source()) {
                case LINKED -> notice.accept("Linked Kotlin " + dist.version() + " from " + result.detail());
                case DOWNLOADED -> notice.accept("Installed Kotlin " + dist.version() + " from " + result.detail());
                case CACHED -> {
                    /* silent */
                }
            }
            return result.tool().home();
        } catch (IOException | InterruptedException e) {
            if (e instanceof InterruptedException) Thread.currentThread().interrupt();
            throw new RuntimeException("failed to provision Kotlin " + dist.version() + ": " + e.getMessage(), e);
        }
    }
}
