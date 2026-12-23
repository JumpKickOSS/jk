// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.test;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.Collections;
import java.util.List;
import org.junit.jupiter.api.Test;

class TestWorkersTest {

    /**
     * spring-petclinic, one module: the longest class is ~18.5 s and the other nineteen sum to ~6.5 s,
     * so {@code ceil(Σ / max)} is 2 even when the share is every core.
     */
    @Test
    void a_long_tail_suite_forks_two_workers() {
        List<Long> petclinic = List.of(
                18_501L, 4_094L, 544L, 494L, 317L, 208L, 208L, 173L, 113L, 98L, 84L, 84L, 22L, 13L, 10L, 4L, 4L, 2L, 2L,
                1L);
        assertThat(TestWorkers.uncapped(24, petclinic)).isEqualTo(2);
        assertThat(TestWorkers.autoCount(24, petclinic)).isEqualTo(TestWorkers.clampByHeap(2));
    }

    @Test
    void even_classes_shard_up_to_the_share() {
        List<Long> even = Collections.nCopies(8, 1_000L);
        assertThat(TestWorkers.uncapped(24, even)).isEqualTo(8);
        assertThat(TestWorkers.uncapped(3, even)).isEqualTo(3);
    }

    @Test
    void a_class_without_a_wall_is_not_counted() {
        assertThat(TestWorkers.uncapped(8, List.of(10_000L, 10_000L, 0L))).isEqualTo(2);
        assertThat(TestWorkers.uncapped(8, List.of(0L))).as("no walls at all").isEqualTo(2);
        assertThat(TestWorkers.uncapped(1, List.of())).isEqualTo(1);
    }
}
