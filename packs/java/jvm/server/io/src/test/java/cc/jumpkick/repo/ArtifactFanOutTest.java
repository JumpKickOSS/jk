// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.io.FileNotFoundException;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.LinkedBlockingQueue;
import java.util.concurrent.ThreadPoolExecutor;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.Test;

class ArtifactFanOutTest {

    @Test
    void answers_come_back_in_the_order_asked() throws Exception {
        List<ArtifactFanOut.Fetch<String>> fetches = List.of(
                () -> {
                    Thread.sleep(50);
                    return "slow first";
                },
                () -> "fast second");

        assertThat(ArtifactFanOut.concurrently(fetches)).containsExactly("slow first", "fast second");
    }

    @Test
    void a_wide_set_runs_no_more_at_once_than_the_download_slots() throws Exception {
        AtomicInteger alive = new AtomicInteger();
        AtomicInteger peak = new AtomicInteger();
        List<ArtifactFanOut.Fetch<Integer>> fetches = new ArrayList<>();
        List<Integer> order = new ArrayList<>();
        for (int i = 0; i < DownloadSlots.width() * 4; i++) {
            int n = i;
            order.add(n);
            fetches.add(() -> {
                peak.accumulateAndGet(alive.incrementAndGet(), Math::max);
                try {
                    Thread.sleep(10);
                } finally {
                    alive.decrementAndGet();
                }
                return n;
            });
        }

        assertThat(ArtifactFanOut.concurrently(fetches)).isEqualTo(order);
        assertThat(peak.get()).isGreaterThan(1).isLessThanOrEqualTo(DownloadSlots.width());
    }

    @Test
    void a_failure_cancels_the_rest_instead_of_waiting_for_them() throws Exception {
        CountDownLatch never = new CountDownLatch(1);
        CountDownLatch running = new CountDownLatch(1);
        CountDownLatch cancelled = new CountDownLatch(1);
        // The failure waits for the long fetch to be running: one cancelled before it starts never
        // runs at all, and the point here is the one in flight.
        List<ArtifactFanOut.Fetch<String>> fetches = List.of(
                () -> {
                    running.await();
                    throw new FileNotFoundException("gone");
                },
                () -> {
                    running.countDown();
                    try {
                        never.await();
                        return "never";
                    } catch (InterruptedException e) {
                        cancelled.countDown();
                        throw e;
                    }
                });

        assertThatThrownBy(() -> ArtifactFanOut.concurrently(fetches)).isInstanceOf(FileNotFoundException.class);
        assertThat(await(cancelled)).as("the long fetch was interrupted").isTrue();
    }

    @Test
    void a_fetch_no_thread_could_be_started_for_stops_the_ones_running() throws Exception {
        CountDownLatch running = new CountDownLatch(1);
        AtomicBoolean stopped = new AtomicBoolean();
        AtomicInteger started = new AtomicInteger();
        var pool = new ThreadPoolExecutor(3, 3, 0, TimeUnit.SECONDS, new LinkedBlockingQueue<>()) {
            @Override
            public void execute(Runnable task) {
                if (started.getAndIncrement() > 0) {
                    try {
                        running.await();
                    } catch (InterruptedException e) {
                        Thread.currentThread().interrupt();
                    }
                    throw new OutOfMemoryError("unable to create native thread");
                }
                super.execute(task);
            }
        };
        try {
            ArtifactFanOut.Fetch<String> held = () -> {
                running.countDown();
                try {
                    new CountDownLatch(1).await();
                    return "never";
                } finally {
                    stopped.set(true);
                }
            };
            assertThatThrownBy(() -> ArtifactFanOut.concurrently(pool, List.of(held, held, held)))
                    .isInstanceOf(OutOfMemoryError.class);
            assertThat(stopped)
                    .as("the fetch in flight ended before the call did")
                    .isTrue();
        } finally {
            pool.shutdownNow();
        }
    }

    @Test
    void an_interrupted_caller_cancels_every_fetch_and_returns_at_once() throws Exception {
        CountDownLatch started = new CountDownLatch(1);
        CountDownLatch cancelled = new CountDownLatch(1);
        try (var pool = Executors.newVirtualThreadPerTaskExecutor()) {
            Future<?> caller = pool.submit(() -> ArtifactFanOut.concurrently(List.<ArtifactFanOut.Fetch<String>>of(
                    () -> {
                        started.countDown();
                        try {
                            new CountDownLatch(1).await();
                            return "never";
                        } catch (InterruptedException e) {
                            cancelled.countDown();
                            throw e;
                        }
                    },
                    () -> {
                        new CountDownLatch(1).await();
                        return "never";
                    })));
            assertThat(await(started)).isTrue();
            caller.cancel(true);

            assertThat(await(cancelled))
                    .as("the fetch in flight was interrupted")
                    .isTrue();
        }
    }

    @Test
    void fetches_cancelled_before_they_ran_do_not_hold_the_call_for_its_grace() {
        int n = 200;
        List<AtomicBoolean> claimed = new ArrayList<>();
        List<Future<?>> pending = new ArrayList<>();
        for (int i = 0; i < n; i++) {
            claimed.add(new AtomicBoolean());
            pending.add(new CompletableFuture<>()); // never scheduled
        }
        CountDownLatch stopped = new CountDownLatch(n);
        long start = System.nanoTime();

        ArtifactFanOut.cancelAndWait(pending, claimed, stopped);

        assertThat(stopped.getCount()).isZero();
        assertThat(TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - start))
                .as("not the %s grace", ArtifactFanOut.CANCEL_GRACE)
                .isLessThan(1_000);
    }

    private static boolean await(CountDownLatch latch) throws InterruptedException {
        return latch.await(5, TimeUnit.SECONDS);
    }
}
