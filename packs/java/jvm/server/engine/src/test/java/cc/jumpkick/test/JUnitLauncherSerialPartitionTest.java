// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.test;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.run.TestSummary;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;

/**
 * {@code [test] serial-tags} splits one suite into a sharded pool and a trailing serial pool. The
 * launcher hands back their merge, so a {@code --class} that only matched serial classes is a
 * suite that ran, never an empty pool judged on its own.
 */
class JUnitLauncherSerialPartitionTest {

    @Test
    void the_merge_keeps_the_wider_pool_as_the_suite_concurrency() {
        TestSummary sharded = new TestSummary(4, 4, 0, 0, 4, List.of(), Map.of(), 3);
        TestSummary serial = new TestSummary(1, 1, 0, 0, 1, List.of(), Map.of(), 1);
        assertThat(sharded.plus(serial).workers()).isEqualTo(3);
    }
}
