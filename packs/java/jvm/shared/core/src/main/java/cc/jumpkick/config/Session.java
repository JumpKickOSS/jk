// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.WorkingDirectory;
import java.nio.file.Path;
import java.time.Instant;
import java.util.Map;
import java.util.Objects;
import lombok.With;
import org.jspecify.annotations.Nullable;

/**
 * Request-scoped context for the work running now: merged config, paths, JVM tuning and the caller's
 * environment. Per-request so concurrent work in one JVM does not clobber each other; threaded
 * through rather than process-global state.
 *
 * <p>Single-field copies are {@link With}-generated, except {@link #withWorkingDir}, which
 * absolutizes. Every other normalisation lives in the canonical constructor, which a generated
 * wither runs too.
 *
 * @param io per-run byte accounting (network + local cache); shared by every copy of this session
 * @param revalidate version listings kept from before this instant are asked for again
 */
public record Session(
        @With JkConfig config,
        Path workingDir,
        @With Path cacheDir,
        @With PluginTuning jvm,
        @With @Nullable Map<String, String> clientEnv,
        /** Per-run byte accounting — one ledger per invocation, shared by every copy. */
        @With IoLedger io,
        /**
         * The build ships the declared version; otherwise it is a snapshot of the next release, each
         * module's effective version its declared one plus {@code -SNAPSHOT} ({@link
         * SnapshotQualifier}). The engine decides it from the tree and {@link #releaseVerb}.
         */
        @With boolean release,
        /**
         * {@code jk release} / {@code jk publish}, else {@link ReleaseVerb#NONE}: what the engine's
         * release rule needs besides the tree to decide {@link #release}.
         */
        @With ReleaseVerb releaseVerb,
        /**
         * {@code jk update}, {@code jk outdated}: when the verb began. A version listing kept from
         * before it is asked for again, however fresh; one asked since answers the rest of the verb.
         * Null for every other verb, which trusts a listing for its window.
         */
        @With @Nullable Instant revalidate) {

    public Session {
        Objects.requireNonNull(config, "config");
        Objects.requireNonNull(workingDir, "workingDir");
        Objects.requireNonNull(cacheDir, "cacheDir");
        Objects.requireNonNull(jvm, "jvm");
        clientEnv = (clientEnv == null || clientEnv.isEmpty()) ? Map.of() : Map.copyOf(clientEnv);
        io = (io == null) ? new IoLedger() : io;
        releaseVerb = releaseVerb == null ? ReleaseVerb.NONE : releaseVerb;
    }

    /**
     * A default session: empty config, current working directory, default cache root, no tuning. Its
     * {@link IoLedger} is the bound {@link Request}'s, else a fresh detached ledger.
     */
    public static Session defaults() {
        return new Session(
                JkConfig.empty(),
                WorkingDirectory.current(),
                JkDirs.cache(),
                PluginTuning.NONE,
                null,
                requestIo(),
                false,
                ReleaseVerb.NONE,
                null);
    }

    private static IoLedger requestIo() {
        Request r = Request.current();
        return r != null ? r.io() : new IoLedger();
    }

    /** A copy rooted at {@code dir}, absolutized — the working directory is never relative. */
    public Session withWorkingDir(Path dir) {
        return new Session(
                config, WorkingDirectory.resolve(dir), cacheDir, jvm, clientEnv, io, release, releaseVerb, revalidate);
    }

    public boolean offline() {
        return config.offlineOr(false);
    }
}
