// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.base;

import cc.jumpkick.compat.ToolDistribution;
import cc.jumpkick.compat.ToolProgress;
import cc.jumpkick.compat.ToolProvisioning;
import cc.jumpkick.compat.ToolRegistry;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.groovy.GroovyResolver;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.http.Http;
import cc.jumpkick.kotlin.KotlinResolver;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.scala.ScalaResolver;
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
     * which falls back to the bundled default distribution. A version below jk's floor is the floor.
     */
    public static @Nullable String kotlinVersionFor(Lockfile lock, JkBuild project) {
        if (lock != null && lock.kotlin() != null && !lock.kotlin().isBlank()) {
            return KotlinResolver.floored(lock.kotlin());
        }
        if (project != null && project.project().kotlin() instanceof VersionSelector.Exact exact) {
            return KotlinResolver.floored(exact.version());
        }
        return null;
    }

    /**
     * Pick the Groovy compiler version to provision, mirroring {@link #kotlinVersionFor}:
     * the locked {@code org.apache.groovy:groovy} runtime first — the compiler must match what
     * actually ships (caret/tilde pins and BOM-managed grails floats resolve here,
     * else an exact {@code groovy} pin, else {@code null} (bundled default). A version below jk's
     * floor is the floored compiler.
     */
    public static @Nullable String groovyVersionFor(Lockfile lock, JkBuild project) {
        if (lock != null) {
            for (Lockfile.Artifact a : lock.artifacts()) {
                String name = a.name();
                if (name.equals("org.apache.groovy:groovy") || name.startsWith("org.apache.groovy:groovy:")) {
                    return GroovyResolver.floored(a.version());
                }
            }
        }
        if (project != null && project.project().groovy() instanceof VersionSelector.Exact exact) {
            return GroovyResolver.floored(exact.version());
        }
        return null;
    }

    /**
     * Pick the Scala 3 compiler version: lock pin first, else the locked {@code scala3-library_3}
     * artifact, else an exact {@code scala} pin, else {@code null} (bundled default). A version
     * below jk's floor is the floored compiler.
     */
    public static @Nullable String scalaVersionFor(@Nullable Lockfile lock, JkBuild project) {
        if (lock != null && lock.scala() != null && !lock.scala().isBlank()) {
            return ScalaResolver.floored(lock.scala());
        }
        if (lock != null) {
            for (Lockfile.Artifact a : lock.artifacts()) {
                String name = a.name();
                if (name.equals("org.scala-lang:scala3-library_3")
                        || name.startsWith("org.scala-lang:scala3-library_3:")) {
                    return a.version();
                }
            }
        }
        if (project != null && project.project().scala() instanceof VersionSelector.Exact exact) {
            return ScalaResolver.floored(exact.version());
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
                    dist, registry, new Http(), new ToolProvisioning.Policy(false, refresh, false), progress);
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
