// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.lock.ToolEntry;
import cc.jumpkick.model.Coordinate;
import java.util.List;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.Test;

/**
 * A compiler's closure started ahead of its member's turn is resolved once: the member waits for
 * the walker's answer instead of resolving it again, and resolves it itself when the walker was
 * stopped first.
 */
class CompilerWarmTest {

    private static final CompilerPins.Compiler KOTLIN = new CompilerPins.Compiler(
            "Kotlin", List.of(Coordinate.of("org.jetbrains.kotlin", "kotlin-build-tools-impl", "2.4.10")));

    private static final List<ToolEntry> ROWS = List.of(ToolEntry.single(
            Coordinate.of("org.jetbrains.kotlin", "kotlin-build-tools-impl", "2.4.10"), "0".repeat(64)));

    @Test
    void the_member_takes_the_walkers_closure_and_does_not_resolve_it_again() throws Exception {
        AtomicInteger resolves = new AtomicInteger();
        CountDownLatch walking = new CountDownLatch(1);
        CountDownLatch release = new CountDownLatch(1);
        try (CompilerWarm warm = CompilerWarm.walking(w -> w.closure("k", KOTLIN, () -> {
            resolves.incrementAndGet();
            walking.countDown();
            release.await();
            return ROWS;
        }))) {
            assertThat(walking.await(10, TimeUnit.SECONDS)).isTrue();
            Thread member = Thread.ofPlatform().start(() -> {
                try {
                    assertThat(warm.closure("k", KOTLIN, () -> {
                                resolves.incrementAndGet();
                                return List.of();
                            }))
                            .isEqualTo(ROWS);
                } catch (InterruptedException e) {
                    throw new IllegalStateException(e);
                }
            });
            release.countDown();
            member.join(10_000);
            assertThat(member.isAlive()).isFalse();
        }
        assertThat(resolves).hasValue(1);
    }

    @Test
    void another_member_or_compiler_is_resolved_on_its_own() throws Exception {
        AtomicInteger resolves = new AtomicInteger();
        try (CompilerWarm warm = CompilerWarm.walking(w -> w.closure("k", KOTLIN, () -> {
            resolves.incrementAndGet();
            return ROWS;
        }))) {
            assertThat(warm.closure("other", KOTLIN, () -> {
                        resolves.incrementAndGet();
                        return null;
                    }))
                    .isNull();
        }
        assertThat(resolves.get()).isBetween(1, 2);
    }

    @Test
    void a_closure_the_stopped_walker_left_is_resolved_by_its_member() throws Exception {
        CountDownLatch walking = new CountDownLatch(1);
        CompilerWarm warm = CompilerWarm.walking(w -> w.closure("k", KOTLIN, () -> {
            walking.countDown();
            Thread.sleep(60_000);
            return ROWS;
        }));
        assertThat(walking.await(10, TimeUnit.SECONDS)).isTrue();
        long start = System.nanoTime();
        warm.close();
        assertThat(TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - start)).isLessThan(CompilerWarm.STOP_GRACE_MS);
        assertThat(warm.closure("k", KOTLIN, () -> ROWS)).isEqualTo(ROWS);
    }

    @Test
    void off_resolves_every_ask() throws Exception {
        AtomicInteger resolves = new AtomicInteger();
        CompilerWarm.OFF.closure("k", KOTLIN, () -> {
            resolves.incrementAndGet();
            return ROWS;
        });
        CompilerWarm.OFF.closure("k", KOTLIN, () -> {
            resolves.incrementAndGet();
            return ROWS;
        });
        assertThat(resolves).hasValue(2);
    }
}
