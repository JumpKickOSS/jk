// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.run;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicReference;
import org.junit.jupiter.api.Test;

/**
 * The CPU pool floors at 8 threads, a fan-out keeps to its width, and no pool lends a virtual thread.
 */
class JkThreadsTest {

    @Test
    void cpu_pool_is_cores_with_a_floor_of_eight() {
        assertThat(JkThreads.CPU_THREADS)
                .isEqualTo(Math.max(Runtime.getRuntime().availableProcessors(), 8))
                .isGreaterThanOrEqualTo(8);
    }

    @Test
    void a_fan_out_runs_no_more_at_once_than_its_width_and_outlives_its_shutdown() throws Exception {
        ExecutorService pool = JkThreads.atMost(3);
        AtomicInteger alive = new AtomicInteger();
        AtomicInteger peak = new AtomicInteger();
        List<Future<String>> pending = new ArrayList<>();
        for (int i = 0; i < 20; i++) {
            pending.add(pool.submit(() -> {
                peak.accumulateAndGet(alive.incrementAndGet(), Math::max);
                Thread.sleep(10);
                alive.decrementAndGet();
                Thread self = Thread.currentThread();
                assertThat(self.isVirtual()).isFalse();
                assertThat(self.isDaemon()).isTrue();
                return self.getName();
            }));
        }
        pool.shutdown();

        for (Future<String> f : pending) assertThat(f.get(10, TimeUnit.SECONDS)).startsWith("jk-fan-");
        assertThat(peak.get()).isEqualTo(3);
        assertThat(pool.awaitTermination(10, TimeUnit.SECONDS))
                .as("its threads end")
                .isTrue();
    }

    @Test
    void platform_runs_each_task_on_a_daemon_platform_thread_with_the_callers_context() throws Exception {
        var name = new AtomicReference<String>();
        var virtual = new AtomicBoolean(true);
        var daemon = new AtomicBoolean(false);
        JkThreads.platform()
                .submit(() -> {
                    virtual.set(Thread.currentThread().isVirtual());
                    daemon.set(Thread.currentThread().isDaemon());
                    name.set(Thread.currentThread().getName());
                })
                .get();
        assertThat(virtual).isFalse();
        assertThat(daemon).isTrue();
        assertThat(name.get()).startsWith("jk-run-");
    }
}
