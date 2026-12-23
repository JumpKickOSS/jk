// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class WorkspaceLocatorTest {

    private static void write(Path file, String content) throws IOException {
        Files.createDirectories(file.getParent());
        Files.writeString(file, content, StandardCharsets.UTF_8);
    }

    @Test
    void finds_root_for_a_module_listed_through_a_glob(@TempDir Path tmp) throws IOException {
        write(tmp.resolve("jk.toml"), """
                name = "root"
                version = "0.1.0"

                [java]
                group = "com.example"

                [workspace]
                members = ["libs/*"]
                """);
        Path core = tmp.resolve("libs/core");
        write(core.resolve("jk.toml"), "name = \"core\"\n");
        assertThat(WorkspaceLocator.findRoot(core))
                .contains(tmp.toAbsolutePath().normalize());
        Path stray = tmp.resolve("apps/stray");
        write(stray.resolve("jk.toml"), "name = \"stray\"\n");
        assertThat(WorkspaceLocator.findRoot(stray)).isEmpty();
    }
}
