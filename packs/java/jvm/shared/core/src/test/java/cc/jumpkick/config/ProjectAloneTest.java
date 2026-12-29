// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** A manifest read alone names no members, and neither answer is remembered for the other. */
class ProjectAloneTest {

    @Test
    void aRootReadAloneIsTheProjectItDeclares(@TempDir Path dir) throws Exception {
        Path root = Files.writeString(dir.resolve("jk.toml"), """
                name = "root"
                version = "1.0"
                [java]
                group = "g"
                [workspace]
                members = ["app"]
                """);
        Files.createDirectories(dir.resolve("app"));
        Files.writeString(dir.resolve("app/jk.toml"), "name = \"app\"\nversion = \"1.0\"\njava.group = \"g\"\n");

        for (int i = 0; i < 2; i++) {
            assertThat(WorkspaceScan.membersListed(root)).containsExactly("app");
            assertThat(JkBuildParser.parseLocal(root).isWorkspaceRoot()).isTrue();
            assertThat(ProjectAlone.reading(() -> WorkspaceScan.membersListed(root)))
                    .isEmpty();
            assertThat(ProjectAlone.reading(() -> JkBuildParser.parseLocal(root))
                            .isWorkspaceRoot())
                    .isFalse();
            assertThat(ProjectAlone.reading(() -> MemberFolders.below(dir)))
                    .as("another project's directory stays one")
                    .containsExactly(dir.resolve("app"));
        }
    }
}
