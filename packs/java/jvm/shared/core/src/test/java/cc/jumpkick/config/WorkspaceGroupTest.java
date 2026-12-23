// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A root {@code jk.toml} that groups self-contained workspaces: its members, exclusions with their
 * reasons, the profiles that add excluded members back, the order {@code path} dependencies give,
 * and what it refuses.
 */
class WorkspaceGroupTest {

    @TempDir
    Path root;

    private void write(String rel, String text) throws IOException {
        Path file = root.resolve(rel);
        Files.createDirectories(file.getParent());
        Files.writeString(file, text);
    }

    private void project(String dir, String name) throws IOException {
        write(
                dir + "/jk.toml",
                "name = \"" + name + "\"\nversion = \"1.0.0\"\n\n[java]\n" + "group = \"com.example\"\n");
    }

    @Test
    void a_group_root_read_as_a_project_says_where_the_projects_are() throws IOException {
        project("cache", "acme-cache");
        write("jk.toml", "[workspaces]\nmembers = [\"cache\"]\n");

        assertThatThrownBy(() -> JkBuildParser.parse(root.resolve("jk.toml")))
                .hasMessageContaining("groups workspaces (cache) and is not a project")
                .hasMessageContaining("jk -C cache")
                // Every verb the root runs, as groups.md lists them, not a few of them.
                .hasMessageContaining("jk build, compile, test, native, image, sync, train, install, guard, format,"
                        + " explain, clean and lock run over every member from here");
    }
}
