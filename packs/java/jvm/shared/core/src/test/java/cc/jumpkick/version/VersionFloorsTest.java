// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.version;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.model.VersionSelector;
import java.util.List;
import org.junit.jupiter.api.Test;

class VersionFloorsTest {

    @Test
    void a_selector_that_admits_nothing_at_the_floor_is_below_it() {
        for (String old :
                List.of("2.4.9", "=2.4.0", "2.4.10-RC1", "~2.3", "~2.3.21", "^1.9", ">=2,<2.4.10", "[2.0,2.4]"))
            assertThat(below(old, "2.4.10")).as(old).isTrue();
        for (String old : List.of("26.0.1", "^4", "^26", "~26.9", "[3,27)"))
            assertThat(below(old, "27")).as(old).isTrue();
    }

    @Test
    void a_selector_that_reaches_the_floor_passes() {
        for (String ok : List.of(
                "2.4.10",
                "2.5.0",
                "3.0.0",
                "^2",
                "^2.2",
                "~2.4",
                "~2.4.0",
                ">=2.0",
                ">=2,<3",
                "[2.0,2.4.10]",
                "latest",
                "snapshot")) assertThat(below(ok, "2.4.10")).as(ok).isFalse();
    }

    private static boolean below(String selector, String floor) {
        return VersionFloors.below(VersionSelector.parse(selector), floor);
    }
}
