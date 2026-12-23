// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.test;

import cc.jumpkick.engine.plugin.WorkerEnv;
import cc.jumpkick.host.HostLoad;
import cc.jumpkick.host.HostProcessors;
import cc.jumpkick.host.ProcessEnv;
import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/** What a pull-mode test worker runs under: its private env and how long it may stay silent. */
public final class TestWorkerEnv {

    private TestWorkerEnv() {}

    /**
     * Per-worker env when {@code W > 1}: private temp root, and for a suite with a {@code
     * JK_STATE_DIR} one per worker. Engine identity is keyed on (state, store), so a shared
     * state dir means one socket for every worker — and one worker's engine force-stop aborts
     * its siblings mid-request. The suffix stays short: the state dir holds Unix domain sockets,
     * and the JDK stops binding past 102 characters (the budget is
     * {@code UnixSocketPaths.MAX_PATH_LENGTH}, proven there by binding).
     */
    static WorkerEnv forWorker(WorkerEnv base, int workerId, Path tmp) {
        Map<String, String> env = new LinkedHashMap<>();
        env.put("TMPDIR", tmp.toString());
        env.put("TMP", tmp.toString());
        env.put("TEMP", tmp.toString());
        // A child of the run's state dir, as TestTmpDir.forWorker splits the temp root, so deleting
        // the run's dir reaches every worker's.
        Map<String, String> extras = base.extras();
        String stateDir = extras.get("JK_STATE_DIR");
        if (stateDir != null)
            env.put("JK_STATE_DIR", Path.of(stateDir).resolve("w" + workerId).toString());
        return base.with(env);
    }

    /**
     * What {@link #forWorker} changes of a run's environment {@code base} for the first worker of a
     * pool whose temp root is {@code tmp}: each variable it sets to a value {@code base} does not
     * hold. The stamp keys these with stand-ins for the directories, so a change to what a worker
     * gets moves the key.
     */
    public static Map<String, String> overrides(WorkerEnv base, Path tmp) {
        Map<String, String> before = base.extras();
        Map<String, String> out = new LinkedHashMap<>();
        forWorker(base, 1, tmp).extras().forEach((name, value) -> {
            if (!value.equals(before.get(name))) out.put(name, value);
        });
        return out;
    }

    /** The silence a test worker is allowed on a quiet host before it is taken for hung. */
    static final long DEFAULT_IDLE_MS = 10 * 60_000L;

    /**
     * Inactivity window for pull-mode test workers. Generous: single tests are legitimately
     * slow (the Android ladder runs minutes per class), but the runner emits an event per test
     * start/finish, so a silent worker is a hung one — a JLine tty probe once stalled a worker
     * (and the whole suite) for 3.5h with zero output. The default stretches with the host's
     * load per processor ({@link HostLoad}): a test whose build crawls under a load average in
     * the hundreds is slow, not hung. Override, taken as written whatever the load:
     * {@code -Djk.test.worker.idle.ms} / {@code JK_TEST_WORKER_IDLE_MS}; {@code 0} disables.
     */
    static long idleTimeoutMs() {
        String prop = System.getProperty("jk.test.worker.idle.ms", ProcessEnv.get("JK_TEST_WORKER_IDLE_MS"));
        return idleTimeoutMs(prop, HostLoad.loadAverage(), HostProcessors.count());
    }

    /** How long a suite run whole in one JVM may print nothing before it is killed as hung. */
    static final long DEFAULT_SUITE_IDLE_MS = 30 * 60_000L;

    /** The single suite JVM's window: {@code [test] idle-timeout} when set (positive), else {@link #DEFAULT_SUITE_IDLE_MS}. */
    static long suiteIdleTimeoutMs(long setting) {
        return setting > 0 ? setting : DEFAULT_SUITE_IDLE_MS;
    }

    /** A pull-mode worker's window: {@code [test] idle-timeout} when set (positive), else {@link #idleTimeoutMs()}. */
    static long poolIdleTimeoutMs(long setting) {
        return setting > 0 ? setting : idleTimeoutMs();
    }

    /** {@link #idleTimeoutMs()} with its inputs explicit. */
    static long idleTimeoutMs(@Nullable String setting, double loadAverage, int processors) {
        if (setting != null && !setting.isBlank()) {
            try {
                return Long.parseLong(setting.trim());
            } catch (NumberFormatException ignored) {
                // an unreadable setting is no setting
            }
        }
        return DEFAULT_IDLE_MS * HostLoad.factor(loadAverage, processors);
    }
}
