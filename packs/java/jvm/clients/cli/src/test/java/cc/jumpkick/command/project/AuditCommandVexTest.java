// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.command.project;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.audit.AuditReport;
import cc.jumpkick.audit.AuditReport.Finding;
import cc.jumpkick.audit.AuditReport.Severity;
import cc.jumpkick.jsonl.Jsonl;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** {@link AuditCommand#writeVex}: the product a VEX document names, from the project's manifest. */
class AuditCommandVexTest {

    /** A member names the product by its own name and the group and version its workspace root declares. */
    @Test
    void a_workspace_member_is_the_product_with_the_roots_group_and_version(@TempDir Path root) throws Exception {
        Files.writeString(root.resolve("jk.toml"), """
                group = "com.foo"
                version = "0.2.0"

                [workspace]
                modules = ["app"]
                """);
        Path app = Files.createDirectories(root.resolve("app"));
        Files.writeString(app.resolve("jk.toml"), "name = \"app\"\n");
        Files.writeString(root.resolve("jk-lock.toml"), """
                version = 1
                generated-by = "jk test"
                resolution-algorithm = "pubgrub-v1"

                [[artifact]]
                name     = "com.foo:leaf"
                version  = "1.0"
                source   = "central+https://repo.maven.apache.org/maven2/"
                checksum = "sha256:00"
                scopes   = ["test"]
                """);
        Path vex = root.resolve("out.vex.json");

        AuditCommand.writeVex(
                vex,
                app,
                root.resolve("jk-lock.toml"),
                new AuditReport(List.of(new Finding("com.foo:leaf", "1.0", "GHSA-1", "", Severity.HIGH, null))));

        String statement =
                Jsonl.objectArray(Files.readString(vex), "statements").getFirst();
        assertThat(Jsonl.str(Jsonl.objectArray(statement, "products").getFirst(), "@id"))
                .isEqualTo("pkg:maven/com.foo/app@0.2.0");
        assertThat(Jsonl.str(statement, "status")).isEqualTo("not_affected");
    }

    @Test
    void a_project_with_no_version_is_refused_and_nothing_is_written(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), "group = \"com.foo\"\nname = \"app\"\n");
        Files.writeString(dir.resolve("jk-lock.toml"), """
                version = 1
                generated-by = "jk test"
                resolution-algorithm = "pubgrub-v1"
                """);
        Path vex = dir.resolve("out.vex.json");

        assertThatThrownBy(
                        () -> AuditCommand.writeVex(vex, dir, dir.resolve("jk-lock.toml"), new AuditReport(List.of())))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("no group, name and version");
        assertThat(vex).doesNotExist();
    }
}
