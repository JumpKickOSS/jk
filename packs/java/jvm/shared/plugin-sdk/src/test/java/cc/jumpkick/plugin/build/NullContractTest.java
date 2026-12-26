// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.build;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.plugin.RuntimeEntry;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;

/** Representative nullable SPI values retain their documented Java shape. */
class NullContractTest {

    @Test
    void an_optional_runtime_entry_path_is_explicit() {
        RuntimeEntry container = new RuntimeEntry("app.aar", null, false, Path.of("app-aar"));

        assertThat(container.jar()).isNull();
        assertThat(container.container()).isEqualTo(Path.of("app-aar"));
    }
}
