// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.WorkingDirectory;
import cc.jumpkick.model.TestFailureMode;
import java.nio.file.Path;
import java.util.Map;
import java.util.Objects;
import java.util.concurrent.atomic.AtomicBoolean;
import lombok.With;
import org.jspecify.annotations.Nullable;

/**
 * Request-scoped context for one jk invocation: merged config, paths, JVM/JDK tuning, variant
 * selection, and cooperative cancellation. Per-request so concurrent builds in one JVM do not
 * clobber each other; threaded through the engine rather than process-global state.
 *
 * <p>Single-field copies are {@link With}-generated. Four are hand-written and say why, because
 * each one does something a generated wither cannot: {@link #withWorkingDir} absolutizes,
 * {@link #withJvm} maps {@code null} to {@link PluginTuning#NONE} where the canonical constructor
 * rejects it, and {@link #withVariant} / {@link #withToolchainSpecs} each set two components that
 * are only meaningful together. Every other normalisation lives in the canonical constructor, which
 * is what makes generating the rest safe — a generated wither runs it too.
 *
 * @param jdksDir JDK install root, or {@code null} for {@link JkDirs#jdks}
 * @param jdkSpec top-tier JDK selection ({@code --jdk}), or {@code null}
 * @param graalSpec top-tier GraalVM selection ({@code --graal}), or {@code null}
 * @param parallelTests when false, module tests serialize through the engine's test gate
 * @param cancel never null after construction; {@code null} input becomes {@link CancelToken#NONE}
 * @param testSelection suite/tag selection for {@code jk test}+)
 * @param debugJvm JDWP listener for the JVM under test/run, or {@code null}
 * @param coverage the suite JVMs run under the JaCoCo agent and the test step writes a report
 * @param rerunTests the selected suites run even where a green marker would replay them
 * @param testFailures the run's failure mode over each module's, or {@code null}
 * @param skipNode {@code --skip-node} / {@code JK_SKIP_NODE}: no node step runs
 * @param verifyCache {@code --verify-cache}: steps run for real and are held against the cache
 * @param io per-run byte accounting (network + local cache); shared by every copy of this session
 * @param revalidate version listings bypass their freshness window
 * @param keyAudit {@code JK_KEY_AUDIT}: the build re-keys its steps once it succeeds
 */
public record Session(
        @With JkConfig config,
        Path workingDir,
        @With Path cacheDir,
        @With @Nullable Path jdksDir,
        PluginTuning jvm,
        @Nullable String jdkSpec,
        @Nullable String graalSpec,
        /**
         * The caller's {@code GRAALVM_HOME}, when they set one.
         *
         * <p>A home path, not a spec, which is why it cannot ride {@link #graalSpec}. It carries here
         * for the reason the specs do: the engine is a daemon, so a {@code System.getenv} inside it
         * answers from whichever shell started it, and a resident engine was picking the Graal that
         * shell knew about rather than the one the caller named.
         */
        @Nullable Path graalHome,
        /**
         * The caller's {@code JAVA_HOME}, when they set one.
         *
         * <p>Here for the same reason {@link #graalHome} is, and deliberately NOT on {@code
         * clientEnv}: everything on that map is merged into every forked test JVM through a
         * channel no action key can see, which is the hole {@code ClientEnvForwardTest} keeps
         * shut. As a typed field it reaches toolchain resolution and nothing else.
         *
         * <p>It is a late tier — {@code --jdk}, the lock, the project's pin and the installed
         * JDKs all answer first — so it decides only on a machine that has no jk-managed JDK yet.
         * That is precisely a first run, and before this field the tier read the daemon's
         * environment: the JDK a fresh machine built with came from whichever shell had started
         * the engine.
         */
        @Nullable Path javaHome,
        @With boolean parallelTests,
        /**
         * The raw {@code -w N} the caller asked for, or {@code 0} for auto.
         *
         * <p>Distinct from the resolved share the build plans with: once auto has been turned
         * into a number, nothing downstream can tell an explicit {@code -w 1} from a share that
         * happened to land on one, and a suite dispatching into an idle machine must be free to
         * grow only in the second case.
         */
        @With int requestedTestWorkers,
        @With CancelToken cancel,
        // Variant selection + client-resolved env (env: indirection for signing secrets).
        String variant,
        @Nullable Map<String, String> clientEnv,
        /** CLI packaging override: empty, {@code fat}, or {@code minified} ({@code jk assemble -W}). */
        @With String assemblyOverride,
        /** Test suite / tag selection ({@code jk test -s}/tags); default = unit suite only. */
        @With TestSelection testSelection,
        /**
         * {@code --debug-jvm}: start the one JVM under test with a JDWP listener at this address;
         * null for an ordinary run. Never applied to the engine or to any other worker.
         */
        @With @Nullable DebugJvm debugJvm,
        /**
         * {@code --coverage}: every suite JVM runs under the JaCoCo agent and the module's test step
         * writes {@code reports/jacoco.xml}. A coverage run never replays a green marker.
         */
        @With boolean coverage,
        /**
         * {@code jk test --rerun}: every selected suite runs whatever its last green marker says,
         * while compiles, packages and every key stay as they are.
         */
        @With boolean rerunTests,
        /** {@code --test-failures} / {@code JK_TEST_FAILURES}: overrides every module's {@code [test] failures}; null for none. */
        @With @Nullable TestFailureMode testFailures,
        /** {@code --skip-node} / {@code JK_SKIP_NODE}: no module's node steps run, as if each said {@code [java.node] skip}. */
        @With boolean skipNode,
        /**
         * {@code --verify-cache} / {@code JK_VERIFY_CACHE}: every step runs for real, its outputs are
         * held against the record already filed under its key, and a step the forecast would have
         * skipped must key exactly as the forecast said.
         */
        @With boolean verifyCache,
        /**
         * {@code --verify-sample N}: a verifying build checks this many of the modules the preflight
         * would have skipped, chosen at random, and leaves the rest; {@code 0} checks every one.
         */
        @With int verifySample,
        /** {@code -p}: the build profile the run selected; null for auto. */
        @With @Nullable String profile,
        /** {@code --continue}: finish the graph and report every failure, not just the first. */
        @With boolean keepGoing,
        /** A guard run: every jar is packaged for the output lane and no delivery artifact beside it. */
        @With boolean lanesOnly,
        /** {@code build kind=test affected=true}: rank and run WIP test classes. */
        @With boolean affected,
        /** Cross-module changed-type carrier for {@code --affected}; shared by every copy. */
        @With AffectedChanged affectedChanged,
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
         * {@code jk publish} / {@code jk javadoc}: write the javadoc jar of every library whose
         * manifest leaves {@code javadoc} unset ({@link cc.jumpkick.model.JavadocMode#PUBLISH}). A
         * plain {@code jk build} leaves it off, so only a module that opted in documents itself on
         * every build.
         */
        @With boolean javadoc,
        /**
         * {@code jk update}, {@code jk outdated}: version listings skip their freshness window and
         * revalidate with the repository (a conditional GET when validators exist).
         */
        @With boolean revalidate,
        /**
         * {@code JK_KEY_AUDIT}: once the build has succeeded, every step's key is taken again from
         * the tree it left and a key that moved is reported ({@code key-moved}), or fails the build.
         */
        @With KeyAuditMode keyAudit) {

    public Session {
        Objects.requireNonNull(config, "config");
        Objects.requireNonNull(workingDir, "workingDir");
        Objects.requireNonNull(cacheDir, "cacheDir");
        Objects.requireNonNull(jvm, "jvm");
        cancel = (cancel == null) ? CancelToken.NONE : cancel;
        variant = (variant == null) ? "" : variant;
        clientEnv = (clientEnv == null || clientEnv.isEmpty()) ? Map.of() : Map.copyOf(clientEnv);
        assemblyOverride = (assemblyOverride == null || assemblyOverride.isBlank()) ? "" : assemblyOverride.trim();
        testSelection = testSelection == null ? TestSelection.DEFAULT : testSelection;
        affectedChanged = (affectedChanged == null) ? new AffectedChanged() : affectedChanged;
        io = (io == null) ? new IoLedger() : io;
        keyAudit = keyAudit == null ? KeyAuditMode.OFF : keyAudit;
        releaseVerb = releaseVerb == null ? ReleaseVerb.NONE : releaseVerb;
    }

    /** A copy carrying the given variant selection + client-resolved env — two components, one fact. */
    public Session withVariant(@Nullable String variant, @Nullable Map<String, String> clientEnv) {
        return new Session(
                config,
                workingDir,
                cacheDir,
                jdksDir,
                jvm,
                jdkSpec,
                graalSpec,
                graalHome,
                javaHome,
                parallelTests,
                requestedTestWorkers,
                cancel,
                variant == null ? "" : variant,
                clientEnv,
                assemblyOverride,
                testSelection,
                debugJvm,
                coverage,
                rerunTests,
                testFailures,
                skipNode,
                verifyCache,
                verifySample,
                profile,
                keepGoing,
                lanesOnly,
                affected,
                affectedChanged,
                io,
                release,
                releaseVerb,
                javadoc,
                revalidate,
                keyAudit);
    }

    /**
     * Cooperative job control for one session: cancellation, and suspension (a client's Ctrl-Z).
     * Front-end calls {@link #cancel} / {@link #suspend}; engine polls {@link #cancelled} and holds
     * new steps in {@link #awaitResumed}. Thread-safe.
     */
    public interface CancelToken {

        /** Whether cancellation has been requested. */
        boolean cancelled();

        /** Request cancellation. Idempotent; safe to call from any thread. A suspended session resumes to end. */
        void cancel();

        /** Whether the session is suspended. */
        default boolean suspended() {
            return false;
        }

        /** Hold every step that has not started yet until {@link #resume}. Idempotent. */
        default void suspend() {}

        /** Let held steps start. Idempotent. */
        default void resume() {}

        /** Return once the session is not suspended, or is cancelled. */
        default void awaitResumed() throws InterruptedException {}

        /** A shared, inert token: {@link #cancelled()} is always {@code false} and {@link #cancel()} is a no-op. */
        CancelToken NONE = new CancelToken() {
            @Override
            public boolean cancelled() {
                return false;
            }

            @Override
            public void cancel() {
                // no-op: NONE is never cancellable
            }
        };

        /** A fresh, live token backed by an {@link AtomicBoolean} — thread-safe and one-shot. */
        static CancelToken live() {
            return new CancelToken() {
                private final AtomicBoolean flag = new AtomicBoolean(false);

                @Override
                public boolean cancelled() {
                    return flag.get();
                }

                private boolean held;

                @Override
                public void cancel() {
                    flag.set(true);
                    resume();
                }

                @Override
                public synchronized boolean suspended() {
                    return held;
                }

                @Override
                public synchronized void suspend() {
                    if (!flag.get()) held = true;
                }

                @Override
                public synchronized void resume() {
                    held = false;
                    notifyAll();
                }

                @Override
                public synchronized void awaitResumed() throws InterruptedException {
                    while (held && !flag.get()) wait();
                }
            };
        }
    }

    /**
     * A default session: empty config, current working directory, default cache/JDK roots, no tuning,
     * and a fresh {@link CancelToken#live live} cancellation token so a front-end can cancel it.
     * Its {@link IoLedger} is the bound {@link Request}'s, else a fresh detached ledger.
     */
    public static Session defaults() {
        return new Session(
                JkConfig.empty(),
                WorkingDirectory.current(),
                JkDirs.cache(),
                null,
                PluginTuning.NONE,
                null,
                null,
                null,
                null,
                false,
                0,
                CancelToken.live(),
                "",
                null,
                "",
                TestSelection.DEFAULT,
                null,
                false,
                false,
                null,
                false,
                false,
                0,
                null,
                false,
                false,
                false,
                new AffectedChanged(),
                requestIo(),
                false,
                ReleaseVerb.NONE,
                false,
                false,
                KeyAuditMode.OFF);
    }

    private static IoLedger requestIo() {
        Request r = Request.current();
        return r != null ? r.io() : new IoLedger();
    }

    /** A copy rooted at {@code dir}, absolutized — the working directory is never relative. */
    public Session withWorkingDir(Path dir) {
        return new Session(
                config,
                WorkingDirectory.resolve(dir),
                cacheDir,
                jdksDir,
                jvm,
                jdkSpec,
                graalSpec,
                graalHome,
                javaHome,
                parallelTests,
                requestedTestWorkers,
                cancel,
                variant,
                clientEnv,
                assemblyOverride,
                testSelection,
                debugJvm,
                coverage,
                rerunTests,
                testFailures,
                skipNode,
                verifyCache,
                verifySample,
                profile,
                keepGoing,
                lanesOnly,
                affected,
                affectedChanged,
                io,
                release,
                releaseVerb,
                javadoc,
                revalidate,
                keyAudit);
    }

    /** A copy with the given JVM tuning ({@code null} → {@link PluginTuning#NONE}). */
    public Session withJvm(PluginTuning tuning) {
        return new Session(
                config,
                workingDir,
                cacheDir,
                jdksDir,
                tuning == null ? PluginTuning.NONE : tuning,
                jdkSpec,
                graalSpec,
                graalHome,
                javaHome,
                parallelTests,
                requestedTestWorkers,
                cancel,
                variant,
                clientEnv,
                assemblyOverride,
                testSelection,
                debugJvm,
                coverage,
                rerunTests,
                testFailures,
                skipNode,
                verifyCache,
                verifySample,
                profile,
                keepGoing,
                lanesOnly,
                affected,
                affectedChanged,
                io,
                release,
                releaseVerb,
                javadoc,
                revalidate,
                keyAudit);
    }

    /**
     * The request's toolchain selection: {@code --jdk} / {@code --graal} (with the {@code JK_JDK} /
     * {@code JK_GRAAL} spellings folded in by the client), plus the caller's {@code GRAALVM_HOME}
     * and {@code JAVA_HOME}. Blanks normalize to null.
     */
    public Session withToolchainSpecs(
            @Nullable String jdk, @Nullable String graal, @Nullable Path graalHome, @Nullable Path javaHome) {
        return new Session(
                config,
                workingDir,
                cacheDir,
                jdksDir,
                jvm,
                blankToNull(jdk),
                blankToNull(graal),
                graalHome,
                javaHome,
                parallelTests,
                requestedTestWorkers,
                cancel,
                variant,
                clientEnv,
                assemblyOverride,
                testSelection,
                debugJvm,
                coverage,
                rerunTests,
                testFailures,
                skipNode,
                verifyCache,
                verifySample,
                profile,
                keepGoing,
                lanesOnly,
                affected,
                affectedChanged,
                io,
                release,
                releaseVerb,
                javadoc,
                revalidate,
                keyAudit);
    }

    private static @Nullable String blankToNull(@Nullable String s) {
        return (s == null || s.isBlank()) ? null : s.trim();
    }

    /** JDK install root, resolving the default when unset. */
    public Path jdksRoot() {
        return jdksDir != null ? jdksDir : JkDirs.jdks();
    }

    // ---- convenience delegators onto config -------------------------------

    public boolean offline() {
        return config.offlineOr(false);
    }

    public boolean force() {
        return config.forceOr(false);
    }

    public boolean quiet() {
        return config.quietOr(false);
    }

    public boolean verbose() {
        return config.verboseOr(false);
    }

    /** Whether this session's {@link #cancel() cancellation token} has been signalled. */
    public boolean cancelled() {
        return cancel.cancelled();
    }
}
