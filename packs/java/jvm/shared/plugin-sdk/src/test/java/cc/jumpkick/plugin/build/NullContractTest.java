// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.build;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.plugin.RuntimeEntry;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;

/** Representative nullable SPI values retain their documented Java shape. */
class NullContractTest {

    @Test
    void optional_result_and_runtime_entry_paths_are_explicit() {
        ImageResult pushed = ImageResult.pushed("registry.example/app:1");
        ImageResult tarball = ImageResult.tarball(Path.of("app.tar"));
        RuntimeEntry container = new RuntimeEntry("app.aar", null, false, Path.of("app-aar"));

        assertThat(pushed.reference()).isEqualTo("registry.example/app:1");
        assertThat(pushed.tarball()).isNull();
        assertThat(tarball.reference()).isNull();
        assertThat(tarball.tarball()).isEqualTo(Path.of("app.tar"));
        assertThat(container.jar()).isNull();
        assertThat(container.container()).isEqualTo(Path.of("app-aar"));
    }
}
