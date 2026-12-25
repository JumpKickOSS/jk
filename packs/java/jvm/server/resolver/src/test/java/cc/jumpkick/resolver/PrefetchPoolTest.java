// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.run.JkThreads;
import cc.jumpkick.testing.Await;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.Semaphore;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.Test;

/** The workers of every solve's pool share one count; a pool that can have none drops its work. */
class PrefetchPoolTest {

    private final Semaphore permits = new Semaphore(3);
    private final AtomicInteger alive = new AtomicInteger();
    private final AtomicInteger peak = new AtomicInteger();
    private final AtomicInteger ran = new AtomicInteger();
    private final AtomicInteger dropped = new AtomicInteger();

    @Test
    void pools_side_by_side_share_the_workers() throws Exception {
        List<PrefetchPool> pools = new ArrayList<>();
        for (int i = 0; i < 4; i++) pools.add(pool());
        for (int i = 0; i < 25; i++) for (PrefetchPool pool : pools) pool.submit(counted(() -> Thread.sleep(2)));

        Await.until(Duration.ofSeconds(30), () -> ran.get() + dropped.get() == 100);
        for (PrefetchPool pool : pools) pool.quiesce();

        assertThat(peak.get()).isBetween(1, 3);
        assertThat(ran.get()).isPositive();
        assertThat(permits.availablePermits()).isEqualTo(3);
    }

    @Test
    void work_that_finds_every_worker_with_another_pool_is_dropped_and_not_waited_for() throws Exception {
        CountDownLatch end = new CountDownLatch(1);
        PrefetchPool busy = pool();
        for (int i = 0; i < 3; i++) busy.submit(counted(() -> end.await(20, TimeUnit.SECONDS)));
        Await.until(Duration.ofSeconds(10), () -> alive.get() == 3);

        PrefetchPool late = pool();
        late.submit(counted(() -> {}));
        assertThat(dropped).as("told at once").hasValue(1);
        late.quiesce();

        busy.submit(counted(() -> {}));
        assertThat(dropped).as("a pool with workers keeps its work for them").hasValue(1);
        end.countDown();
        Await.until(Duration.ofSeconds(10), () -> permits.availablePermits() == 3);
        assertThat(ran).hasValue(4);
        late.submit(counted(() -> {}));
        Await.until(Duration.ofSeconds(10), () -> ran.get() == 5);
    }

    @Test
    void a_worker_no_thread_could_be_started_for_gives_its_permit_back_and_drops_the_work() {
        PrefetchPool pool = new PrefetchPool(() -> {}, permits, body -> {
            throw new OutOfMemoryError("unable to create native thread");
        });

        assertThatThrownBy(() -> pool.submit(counted(() -> {}))).isInstanceOf(OutOfMemoryError.class);

        assertThat(permits.availablePermits()).isEqualTo(3);
        assertThat(dropped).hasValue(1);
        pool.quiesce(); // returns: nothing is outstanding
    }

    private PrefetchPool pool() {
        return new PrefetchPool(() -> {}, permits, JkThreads.platform());
    }

    private PrefetchPool.Work counted(PrefetchPool.Work body) {
        return new PrefetchPool.Work() {
            @Override
            public void run() throws Exception {
                peak.accumulateAndGet(alive.incrementAndGet(), Math::max);
                try {
                    body.run();
                } finally {
                    alive.decrementAndGet();
                    ran.incrementAndGet();
                }
            }

            @Override
            public void dropped() {
                dropped.incrementAndGet();
            }
        };
    }
}
