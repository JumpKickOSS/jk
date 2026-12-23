// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.jdk;

import static org.assertj.core.api.Assertions.assertThat;

import org.junit.jupiter.api.Test;

class JdkLtsTest {

    @Test
    void legacy_pre_17_majors_are_not_lts() {
        // jk intentionally drops 8 and 11 — they're below the supported floor.
        assertThat(JdkLts.isLtsMajor(8)).isFalse();
        assertThat(JdkLts.isLtsMajor(11)).isFalse();
    }

    @Test
    void cadence_lts_from_17() {
        assertThat(JdkLts.isLtsMajor(17)).isTrue();
        assertThat(JdkLts.isLtsMajor(21)).isTrue();
        assertThat(JdkLts.isLtsMajor(25)).isTrue();
        assertThat(JdkLts.isLtsMajor(29)).isTrue();
        assertThat(JdkLts.isLtsMajor(33)).isTrue();
    }

    @Test
    void interim_majors_are_not_lts() {
        for (int m : new int[] {9, 10, 12, 13, 14, 15, 16, 18, 19, 20, 22, 23, 24, 26, 27, 28}) {
            assertThat(JdkLts.isLtsMajor(m)).as("major %d should not be LTS", m).isFalse();
        }
    }
}
