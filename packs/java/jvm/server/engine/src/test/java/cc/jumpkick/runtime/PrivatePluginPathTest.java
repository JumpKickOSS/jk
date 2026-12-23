// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.config.JkBuildParseException;
import cc.jumpkick.config.JkBuildParser;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * : path-pinned private plugins with required sha256 (fail closed on missing /
 * mismatch).
 */
@Tag("integration")
class PrivatePluginPathTest {

    @Test
    void missing_sha256_is_a_parse_error(@TempDir Path tmp) throws Exception {
        Path project = Files.createDirectories(tmp.resolve("proj"));
        Files.writeString(project.resolve("jk.toml"), """
                name = "demo"
                version = "0.1.0"

                [java]
                group = "com.demo"

                [java.plugins]
                acme = { path = "vendor/x.jar" }
                """);
        assertThatThrownBy(() -> JkBuildParser.parse(project.resolve("jk.toml")))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("sha256")
                .hasMessageContaining("acme");
    }

    @Test
    void coord_without_sha256_is_a_parse_error() {
        assertThatThrownBy(() -> JkBuildParser.parse("""
                        name = "demo"
                        version = "0.1.0"

                        [java]
                        group = "com.demo"

                        [java.plugins]
                        hello = { group = "com.example", name = "hello", version = "1.0.0" }
                        """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("sha256");
    }
}
