// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class JkConfigLoaderTest {
    @Test
    void a_project_config_table_refuses_a_key_it_does_not_have(@TempDir Path tempDir) throws IOException {
        Path toml = tempDir.resolve("jk.toml");
        Files.writeString(toml, """
            name = "m"
            version = "1.0"

            [java]
            group = "g"

            [config]
            directory = "app"
            """);
        assertThatThrownBy(() -> JkBuildParser.parse(toml))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[config] unknown key `directory`");
    }
}
