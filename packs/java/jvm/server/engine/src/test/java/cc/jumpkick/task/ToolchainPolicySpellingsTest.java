// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.task;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.testing.ManifestSpellings;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.EnumSource;

/** The policy a manifest states is the same whichever way it is spelled. */
class ToolchainPolicySpellingsTest {

    @ParameterizedTest
    @EnumSource
    void each_spelling_states_the_requirement_and_the_match(ManifestSpellings spelling, @TempDir Path dir)
            throws Exception {
        Files.writeString(dir.resolve("jk.toml"), spelling.toml());
        assertThat(ToolchainPolicy.requirement(dir)).isEqualTo(new ToolchainPolicy.Requirement("graalvm", "25"));
        assertThat(ToolchainPolicy.match(dir)).isEqualTo(ToolchainPolicy.Match.BUILD);
    }
}
