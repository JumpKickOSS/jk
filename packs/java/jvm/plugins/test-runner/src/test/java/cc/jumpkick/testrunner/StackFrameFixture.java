// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import java.util.List;
import java.util.concurrent.CopyOnWriteArrayList;
import org.junit.jupiter.api.Test;

/**
 * Records the stack, thread and daemon flags its one test runs on, for {@code TestThreadTest}: what a test that
 * reads its own stack (AssertJ's soft assertions) sees below it. Passes wherever it runs.
 */
class StackFrameFixture {

    /** The class of every frame of the last run, innermost first. */
    static final List<String> FRAMES = new CopyOnWriteArrayList<>();

    /** The name of the thread the last run ran on. */
    static volatile String thread = "";

    /** Whether the last run's thread was a daemon, and a {@code new Thread()} it made. */
    static volatile boolean daemon = true;

    static volatile boolean childDaemon = true;

    @Test
    void records() {
        FRAMES.clear();
        for (StackTraceElement e : new Throwable().getStackTrace()) FRAMES.add(e.getClassName());
        thread = Thread.currentThread().getName();
        daemon = Thread.currentThread().isDaemon();
        childDaemon = new Thread(() -> {}).isDaemon();
    }
}
