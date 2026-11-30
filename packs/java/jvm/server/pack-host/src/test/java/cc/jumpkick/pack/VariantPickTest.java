// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.List;
import org.junit.jupiter.api.Test;

class VariantPickTest {

    @Test
    void theRequestsVariantsAreJksWireSelection() {
        // As jk's --variant: repeated or comma-separated, a bare value for the one custom
        // dimension, build-type= for the build type.
        assertThat(VariantPick.selector(List.of())).isEmpty();
        assertThat(VariantPick.selector(List.of("contentType=demo"))).isEqualTo("contentType=demo");
        assertThat(VariantPick.selector(List.of("demo"))).isEqualTo("*=demo");
        assertThat(VariantPick.selector(List.of("tier=free,build-type=release", "region=eu")))
                .isEqualTo("release|tier=free|region=eu");
        // The last value of a dimension wins.
        assertThat(VariantPick.selector(List.of("tier=free", "tier=paid"))).isEqualTo("tier=paid");
    }
}
