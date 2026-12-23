// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.junit.jupiter.api.Assertions.assertTrue;

import cc.jumpkick.config.BuildLogicToml;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

@Tag("integration")
class BuildLogicSupportTest {

    @Test
    void logic_off_skips_even_if_jk_exists(@TempDir Path dir) throws Exception {
        Path project = dir.resolve("proj");
        Files.createDirectories(project.resolve(".jk/scripts"));
        Files.writeString(project.resolve("jk.toml"), """
                name = "t"
                version = "0.0.1"

                [java]
                group = "t"
                jdk = { version = "25" }
                [java.build]
                logic = "off"
                """);
        Files.writeString(
                project.resolve(".jk/scripts/after-resources.groovy"), "outDir.resolve('x.txt').toFile().text = 'x'\n");
        assertTrue(BuildLogicToml.resolve(project).isEmpty());
    }
}
