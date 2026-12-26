// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine.plugin;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.ArrayList;
import java.util.List;
import org.junit.jupiter.api.Test;

/** The retry heaps after a worker runs out of its own, and the failure that names them. */
class HeapLadderTest {

    private static final long MIB = 1L << 20;
    private static final long GIB = 1L << 30;

    /**
     * The ceiling bounds the heap: on a 31.8 GiB host whose test JVMs may reach a
     * quarter of it, the ladder once stopped at 7.1 GiB, the heap whose lease fits 7.95 GiB.
     */
    @Test
    void the_ceiling_ends_the_ladder_at_the_ceiling_and_says_so() {
        long ceiling = 34_144_990_003L / 4;
        List<Long> ranOut = new ArrayList<>(List.of(2700 * MIB));
        for (Long next = HeapLadder.next(ranOut, ceiling); next != null; next = HeapLadder.next(ranOut, ceiling)) {
            ranOut.add(next);
        }
        assertThat(ranOut).containsExactly(2700 * MIB, 5400 * MIB, ceiling / MIB * MIB);
        assertThat(HeapLadder.ranOut(ranOut, ceiling))
                .isEqualTo("ran out of heap at 2.6 GiB, 5.3 GiB and 7.9 GiB, a quarter of this host's RAM");
    }

    @Test
    void the_worker_budget_is_named_when_no_ceiling_ends_the_ladder() {
        assertThat(HeapLadder.ranOut(List.of(GIB, 2 * GIB), 0))
                .isEqualTo("ran out of heap at 1.0 GiB and 2.0 GiB, the most the worker budget can lease");
    }

    @Test
    void spent_retries_name_no_bound() {
        assertThat(HeapLadder.ranOut(List.of(GIB, 2 * GIB, 4 * GIB, 8 * GIB), 16 * GIB))
                .isEqualTo("ran out of heap at 1.0 GiB, 2.0 GiB, 4.0 GiB and 8.0 GiB");
    }
}
