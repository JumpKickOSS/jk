// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.format;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.testing.FakeClock;
import java.io.File;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.Test;

/**
 * The per-file bound: what it says while a file is merely slow, and what it decides once the
 * file is past saving. Time is a fake clock, what the threads used a number, and {@code tick} is
 * driven by hand, so the thresholds are asserted rather than waited on.
 */
class FormatWatchdogTest {

    private static final File FILE = new File("/w/LockfilePropertyTest.java");

    private final FakeClock clock = new FakeClock();
    private final List<String> notices = new ArrayList<>();
    private final AtomicInteger replacements = new AtomicInteger();

    /** What the threads used of a processor. */
    private long usedMs;

    @Test
    void a_file_inside_the_warn_threshold_says_nothing() {
        FormatWatchdog dog = watchdog(500, 2_000);
        try (var window = dog.watch(0, FILE, () -> {})) {
            advanceMs(400);
            dog.tick();

            assertThat(notices).isEmpty();
            assertThat(dog.verdict(0)).isNull();
        }
    }

    @Test
    void a_file_past_the_warn_threshold_is_named_with_its_elapsed_time() {
        FormatWatchdog dog = watchdog(500, 2_000);
        try (var window = dog.watch(0, FILE, () -> {})) {
            advanceMs(600);
            dog.tick();

            assertThat(notices).containsExactly(FILE + " @ 600 ms");
            // Naming is not killing: the file is still the run's to finish.
            assertThat(dog.verdict(0)).isNull();
        }
    }

    @Test
    void a_long_peg_is_named_on_a_backoff_rather_than_every_tick() {
        FormatWatchdog dog = watchdog(500, 0);
        try (var window = dog.watch(0, FILE, () -> {})) {
            for (int i = 0; i < 200; i++) {
                advanceMs(100);
                dog.tick();
            }

            // 20 seconds at ten ticks a second is 200 chances to speak; doubling off the elapsed
            // time takes that to a handful.
            assertThat(notices).hasSizeLessThan(10);
            assertThat(notices.getFirst()).isEqualTo(FILE + " @ 500 ms");
            assertThat(notices.getLast()).isEqualTo(FILE + " @ 16000 ms");
        }
    }

    /** Work the run shares, such as building the type index, is not charged to the file that asked. */
    @Test
    void time_spent_untimed_does_not_count_toward_the_bound() {
        FormatWatchdog dog = watchdog(500, 2_000);
        try (var window = dog.watch(0, FILE, () -> {})) {
            advanceMs(300);
            String built = window.untimed(() -> {
                advanceMs(5_000);
                dog.tick();
                return "index";
            });
            advanceMs(300);
            dog.tick();

            assertThat(built).isEqualTo("index");
            assertThat(dog.verdict(0)).isNull();
            assertThat(notices).isEmpty();

            advanceMs(1_800);
            dog.tick();
            assertThat(dog.verdict(0))
                    .as("the bound still holds after the pause")
                    .isNotNull();
        }
    }

    @Test
    void a_file_past_the_hard_threshold_is_abandoned_and_named_in_its_verdict() {
        FormatWatchdog dog = watchdog(500, 2_000);
        try (var window = dog.watch(3, FILE, () -> {})) {
            advanceMs(2_100);
            dog.tick();

            assertThat(dog.verdict(3)).isEqualTo("timed out after 2.1s (2.1s of it on a processor; limit 2000 ms)");
            // The run was told to replace the slot it lost.
            assertThat(replacements).hasValue(1);
        }
    }

    @Test
    void an_abandoned_file_is_not_abandoned_twice() {
        FormatWatchdog dog = watchdog(500, 2_000);
        try (var window = dog.watch(0, FILE, () -> {})) {
            advanceMs(2_100);
            dog.tick();
            advanceMs(60_000);
            dog.tick();

            assertThat(replacements).hasValue(1);
            assertThat(dog.verdict(0)).isEqualTo("timed out after 2.1s (2.1s of it on a processor; limit 2000 ms)");
        }
    }

    @Test
    void a_file_that_closed_its_window_can_no_longer_be_abandoned() {
        FormatWatchdog dog = watchdog(500, 2_000);
        var window = dog.watch(0, FILE, () -> {});
        advanceMs(2_100);
        window.close();

        dog.tick();

        assertThat(dog.verdict(0)).isNull();
        assertThat(replacements).hasValue(0);
    }

    @Test
    void both_thresholds_off_leaves_the_file_alone_forever() {
        FormatWatchdog dog = watchdog(0, 0);
        try (var window = dog.watch(0, FILE, () -> {})) {
            advanceMs(600_000);
            dog.tick();

            assertThat(notices).isEmpty();
            assertThat(dog.verdict(0)).isNull();
        }
    }

    @Test
    void a_verdict_is_only_ever_about_the_file_that_earned_it() {
        FormatWatchdog dog = watchdog(500, 2_000);
        AtomicInteger given = new AtomicInteger();
        var slow = dog.watch(7, FILE, given::incrementAndGet);
        advanceMs(1_000);
        try (var quick = dog.watch(8, new File("/w/Fine.java"), given::decrementAndGet)) {
            advanceMs(1_200);
            dog.tick();
        }

        assertThat(dog.verdict(7)).startsWith("timed out after 2.2s");
        assertThat(dog.verdict(8)).isNull();
        slow.close();
        assertThat(given).as("what the abandoned file held is given back, once").hasValue(1);
    }

    @Test
    void durations_read_as_milliseconds_below_a_second_and_seconds_above_it() {
        assertThat(FormatWatchdog.human(0)).isEqualTo("0 ms");
        assertThat(FormatWatchdog.human(999)).isEqualTo("999 ms");
        assertThat(FormatWatchdog.human(1_000)).isEqualTo("1.0s");
        assertThat(FormatWatchdog.human(416_000)).isEqualTo("416.0s");
    }

    /**
     * A busy host runs a file's thread now and then: the clock passes the limit many times over while
     * the file has hardly begun. It is named and left to finish; the limit counts what it used.
     */
    @Test
    void a_file_a_busy_host_starves_is_not_given_up_on() {
        FormatWatchdog dog = watchdog(500, 2_000);
        try (var window = dog.watch(0, FILE, () -> {})) {
            for (int i = 0; i < 9; i++) {
                clock.advance(Duration.ofSeconds(2));
                usedMs += 200;
                dog.tick();
            }
            assertThat(dog.verdict(0)).isNull();
            assertThat(notices).isNotEmpty();

            advanceMs(300);
            dog.tick();
            assertThat(dog.verdict(0)).isEqualTo("timed out after 18.3s (2.1s of it on a processor; limit 2000 ms)");
        }
    }

    /** A thread that waits for something uses no processor, so the clock ends it. */
    @Test
    void a_file_that_waits_for_ever_is_given_up_on_by_the_clock() {
        FormatWatchdog dog = watchdog(500, 2_000);
        try (var window = dog.watch(0, FILE, () -> {})) {
            clock.advance(Duration.ofSeconds(20));
            dog.tick();

            assertThat(dog.verdict(0))
                    .isEqualTo("timed out after 20.0s (0 ms of it on a processor; limit 2000 ms, or 20000 ms by the"
                            + " clock)");
            assertThat(replacements).hasValue(1);
        }
    }

    /** Where a thread's processor time cannot be read, the clock alone decides. */
    @Test
    void without_a_measure_the_clock_decides() {
        FormatWatchdog dog = new FormatWatchdog(0, 2_000, clock, id -> -1, (f, ms) -> {}, () -> {});
        try (var window = dog.watch(0, FILE, () -> {})) {
            clock.advance(Duration.ofSeconds(19));
            dog.tick();
            assertThat(dog.verdict(0)).isNull();
            clock.advance(Duration.ofSeconds(1));
            dog.tick();
            assertThat(dog.verdict(0)).isEqualTo("timed out after 20.0s (limit 2000 ms, or 20000 ms by the clock)");
        }
    }

    private FormatWatchdog watchdog(long warnMs, long limitMs) {
        return new FormatWatchdog(
                warnMs,
                limitMs,
                clock,
                id -> usedMs * 1_000_000L,
                (file, elapsedMs) -> notices.add(file + " @ " + elapsedMs + " ms"),
                replacements::incrementAndGet);
    }

    /** Time that passes with the file's thread on a processor throughout. */
    private void advanceMs(long ms) {
        clock.advance(Duration.ofMillis(ms));
        usedMs += ms;
    }
}
