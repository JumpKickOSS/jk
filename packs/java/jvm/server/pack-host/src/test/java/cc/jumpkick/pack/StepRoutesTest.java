// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.net.URI;
import org.junit.jupiter.api.Test;

class StepRoutesTest {

    /** A plan, which jkd keeps and shows, never carries a proxy's user and password. */
    @Test
    void aProxyIsWrittenWithoutItsUser() {
        assertThat(StepRoutes.withoutUser(URI.create("http://bob:secret@proxy.example:3128")))
                .isEqualTo("http://proxy.example:3128");
        assertThat(StepRoutes.withoutUser(URI.create("http://proxy.example:3128")))
                .isEqualTo("http://proxy.example:3128");
    }
}
