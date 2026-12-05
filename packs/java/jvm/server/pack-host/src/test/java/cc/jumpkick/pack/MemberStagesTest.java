// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.lock.LockfileReader;
import java.io.IOException;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.CyclicBarrier;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import org.junit.jupiter.api.Test;

/**
 * The members' stages after their solves run at once, up to the bound, and each answers what a
 * call on the resolving thread would have: its resolution, or the exception its stage threw.
 */
class MemberStagesTest {

    @Test
    void stages_run_at_once_up_to_the_bound() throws Exception {
        // Each stage waits for every other: one after another, the first would wait out the barrier.
        CyclicBarrier together = new CyclicBarrier(MemberStages.AT_ONCE);
        List<Future<Resolutions.Resolved>> futures = new ArrayList<>();
        try (MemberStages stages = new MemberStages()) {
            for (int i = 0; i < MemberStages.AT_ONCE; i++) {
                futures.add(stages.start(() -> {
                    together.await(10, TimeUnit.SECONDS);
                    return resolved();
                }));
            }
            for (Future<Resolutions.Resolved> f : futures) assertThat(f.get(20, TimeUnit.SECONDS)).isNotNull();
        }
    }

    @Test
    void a_stage_beyond_the_bound_waits_for_a_place() throws Exception {
        CountDownLatch release = new CountDownLatch(1);
        try (MemberStages stages = new MemberStages()) {
            for (int i = 0; i < MemberStages.AT_ONCE; i++) {
                stages.start(() -> {
                    release.await();
                    return resolved();
                });
            }
            AtomicBoolean started = new AtomicBoolean();
            Thread starter = Thread.ofPlatform().start(() -> {
                try {
                    stages.start(MemberStagesTest::resolved).get();
                    started.set(true);
                } catch (Exception e) {
                    throw new IllegalStateException(e);
                }
            });
            starter.join(300);
            assertThat(started).isFalse();
            release.countDown();
            starter.join(10_000);
            assertThat(started).isTrue();
        }
    }

    @Test
    void a_failed_stage_answers_its_own_exception() throws Exception {
        try (MemberStages stages = new MemberStages()) {
            Future<Resolutions.Resolved> f = stages.start(() -> {
                throw new IOException("the Kotlin compiler 2.4.10 is in no repository");
            });
            assertThatThrownBy(f::get).isInstanceOfSatisfying(ExecutionException.class, e -> assertThat(
                            MemberStages.failure(e))
                    .isInstanceOf(IOException.class)
                    .hasMessage("the Kotlin compiler 2.4.10 is in no repository"));
        }
    }

    @Test
    void closing_cancels_a_stage_still_running() throws Exception {
        CountDownLatch running = new CountDownLatch(1);
        AtomicBoolean interrupted = new AtomicBoolean();
        Future<Resolutions.Resolved> f;
        long start = System.nanoTime();
        try (MemberStages stages = new MemberStages()) {
            f = stages.start(() -> {
                running.countDown();
                try {
                    Thread.sleep(60_000);
                } catch (InterruptedException e) {
                    interrupted.set(true);
                    throw e;
                }
                return resolved();
            });
            running.await();
        }
        assertThat(f.isCancelled()).isTrue();
        assertThat(interrupted).isTrue();
        assertThat(TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - start)).isLessThan(MemberStages.CANCEL_GRACE_MS);
    }

    private static Resolutions.Resolved resolved() {
        var lock = LockfileReader.parse("""
                version = 1
                generated-by = "jk 0.70.0"
                resolution-algorithm = "pubgrub-v1"
                jk-min = "0.52.0"
                """);
        return new Resolutions.Resolved(
                lock, "", List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), false, false);
    }
}
