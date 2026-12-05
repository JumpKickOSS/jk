// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver.stall;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.testing.FakeClock;
import java.time.Duration;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.Timeout;

/**
 * The window opens when {@link StallWatch#start} is called, not when the watcher thread first
 * runs: on a loaded machine the watcher may be scheduled long after the work it watches has
 * parked, and time that passed in between is time the progress counter stood still.
 */
class StallWatchOpensAtStartTest {

    @Test
    @Timeout(20)
    void time_that_passes_before_the_watcher_first_runs_counts_toward_the_window() throws Exception {
        FakeClock clock = new FakeClock();
        Thread starter = Thread.currentThread();
        CountDownLatch watcherMayRun = new CountDownLatch(1);
        StallWatch watch = new StallWatch(
                clock,
                300,
                "no step",
                () -> {
                    // The watcher thread is held here until the clock has moved: a watch that took
                    // its first clock reading on the watcher would open the window after the move
                    // and never see it pass.
                    if (Thread.currentThread() != starter) awaitQuietly(watcherMayRun);
                    return 0L;
                },
                () -> "working",
                () -> "");
        try {
            watch.start(starter);
            clock.advance(Duration.ofSeconds(1));
            watcherMayRun.countDown();

            long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(10);
            while (!watch.tripped() && System.nanoTime() < deadline) {
                try {
                    Thread.sleep(10);
                } catch (InterruptedException e) {
                    // the watch's own interrupt: it tripped
                }
            }
            assertThat(watch.tripped())
                    .as("the second that passed before the watcher ran is past the 300 ms window")
                    .isTrue();
            assertThat(watch.stall()).startsWith("no step advanced for 0 s while working (after 0 completed)");
        } finally {
            watcherMayRun.countDown();
            watch.stop();
        }
        assertThat(Thread.currentThread().isInterrupted())
                .as("the watch's interrupt does not outlive the work")
                .isFalse();
    }

    private static void awaitQuietly(CountDownLatch latch) {
        try {
            latch.await(15, TimeUnit.SECONDS);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        }
    }
}
