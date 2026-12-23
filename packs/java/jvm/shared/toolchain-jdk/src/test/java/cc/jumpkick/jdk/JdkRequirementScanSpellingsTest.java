// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.jdk;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.testing.ManifestSpellings;
import cc.jumpkick.model.JdkTable;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.EnumSource;

/** A required JDK is required whichever way the manifest spells it. */
class JdkRequirementScanSpellingsTest {

    @ParameterizedTest
    @EnumSource
    void each_spelling_states_the_requirement(ManifestSpellings spelling, @TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), spelling.toml());
        assertThat(JdkRequirementScan.of(dir)).isEqualTo(JdkTable.spec("graalvm", "25", true));
    }
}
