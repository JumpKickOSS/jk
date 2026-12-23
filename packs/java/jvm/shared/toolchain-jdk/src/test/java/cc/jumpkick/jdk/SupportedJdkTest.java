// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.jdk;

import static org.assertj.core.api.Assertions.assertThat;

import org.junit.jupiter.api.Test;

class SupportedJdkTest {

    @Test
    void floor_rejects_anything_below_17() {
        assertThat(SupportedJdk.isSupported(8)).isFalse();
        assertThat(SupportedJdk.isSupported(11)).isFalse();
        assertThat(SupportedJdk.isSupported(16)).isFalse();
        assertThat(SupportedJdk.isSupported(17)).isTrue();
        assertThat(SupportedJdk.isSupported(21)).isTrue();
        assertThat(SupportedJdk.isSupported(25)).isTrue();
        assertThat(SupportedJdk.isSupported(26)).isTrue();
    }
}
