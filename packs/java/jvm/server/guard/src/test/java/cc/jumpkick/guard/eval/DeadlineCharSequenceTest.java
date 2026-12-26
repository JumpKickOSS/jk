// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.eval;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.testing.FakeClock;
import java.time.Duration;
import java.util.concurrent.atomic.AtomicLong;
import org.junit.jupiter.api.Test;

/** What a scan may use before its rule is given up on: the thread's processor time, never the clock alone. */
class DeadlineCharSequenceTest {

    private final FakeClock clock = new FakeClock();
    private final AtomicLong usedNanos = new AtomicLong(7_000_000_000L);
    private final CharSequence text = new DeadlineCharSequence("a".repeat(10_000), 2_000, clock, usedNanos::get);

    /** A 232 KB lock scanned in 217 ms on a quiet host met 2000 ms by the clock at a load of 30. */
    @Test
    void a_scan_a_busy_host_starves_goes_on() {
        clock.advance(Duration.ofMinutes(1));
        usedNanos.addAndGet(217_000_000L);

        read();
        assertThat(text.toString()).hasSize(10_000);
    }

    @Test
    void a_regex_that_runs_away_is_given_up_on() {
        clock.advance(Duration.ofSeconds(3));
        usedNanos.addAndGet(2_100_000_000L);

        assertThatThrownBy(this::read)
                .isInstanceOf(DeadlineCharSequence.Expired.class)
                .hasMessage("regex exceeded 2000 ms of processor time");
    }

    private void read() {
        for (int i = 0; i < text.length(); i++) text.charAt(i);
    }
}
