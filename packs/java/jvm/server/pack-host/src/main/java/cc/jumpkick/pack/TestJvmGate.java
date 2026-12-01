// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import java.util.HashMap;
import java.util.Map;
import java.util.function.BooleanSupplier;

/**
 * The test JVMs this host runs, by suite. A split suite's JVMs past its first start once no other
 * suite of the host runs a test JVM: its first JVM runs beside the other suites' as before, and
 * the rest join as they end. Two suites' splits at once held every JVM's heap together where the
 * project's own tool runs one fork after another: guava's two modules, each JVM at its own {@code
 * -Xmx1536M}, peaked at 6.1 GiB in three test JVMs (Maven 4.5), and the three on 7 cores slowed
 * guava-testlib's JVM from 172 to 226 s.
 */
final class TestJvmGate {

    private static final Map<Object, Integer> RUNNING = new HashMap<>();

    private TestJvmGate() {}

    /** A test JVM of {@code suite} started. */
    static void started(Object suite) {
        synchronized (RUNNING) {
            RUNNING.merge(suite, 1, Integer::sum);
        }
    }

    /** A test JVM of {@code suite} ended. */
    static void ended(Object suite) {
        synchronized (RUNNING) {
            RUNNING.computeIfPresent(suite, (k, n) -> n > 1 ? n - 1 : null);
            RUNNING.notifyAll();
        }
    }

    /**
     * Wait until no suite but {@code suite} runs a test JVM, or {@code done} holds (the queue ran
     * out, the run was cancelled). Whether it waited at all.
     */
    static boolean awaitAlone(Object suite, BooleanSupplier done) throws InterruptedException {
        boolean waited = false;
        synchronized (RUNNING) {
            while (!done.getAsBoolean() && others(suite)) {
                waited = true;
                RUNNING.wait(500);
            }
        }
        return waited;
    }

    private static boolean others(Object suite) {
        for (Object s : RUNNING.keySet()) if (s != suite) return true;
        return false;
    }
}
