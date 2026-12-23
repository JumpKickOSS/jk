// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.base;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileReader;
import cc.jumpkick.wire.protocol.GeneratedFiles;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class GenerateOpsTest {

    @TempDir
    Path dir;

    @Test
    void a_member_pom_names_its_sibling_by_coordinate() throws IOException {
        write("jk.toml", """
                name  = "root"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [workspace]
                members = ["core", "app"]
                """);
        write("core/jk.toml", """
                name  = "core"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25
                """);
        write("app/jk.toml", """
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.dependencies]
                core = { workspace = true }
                """);

        GeneratedFiles out = GenerateOps.generate(dir, "export-maven");

        assertThat(out.error()).isNull();
        String appPom = out.contents()
                .get(out.paths().indexOf(dir.resolve("app/pom.xml").toString()));
        assertThat(appPom)
                .contains("      <groupId>com.example</groupId>\n      <artifactId>core</artifactId>\n"
                        + "      <version>${project.version}</version>\n")
                .doesNotContain("workspace");
    }

    @Test
    void the_lock_comes_from_the_caller_when_it_holds_one() throws IOException {
        write("jk.toml", """
                name  = "app"
                version = "1.2.3"

                [java]
                group = "com.example"
                version = 25

                [java.dependencies]
                commons-lang3 = "3.21.0"
                """);
        Lockfile held = LockfileReader.parse("""
                version = 1
                generated-by = "jk test"
                resolution-algorithm = "pubgrub-v1"

                [[artifact]]
                name     = "org.apache.commons:commons-lang3:jar:"
                version  = "3.21.0"
                source   = "central+https://repo.maven.apache.org/maven2/"
                checksum = "sha256:a2af247ec4db6eb8947e18e23e0433e4871a7c5d0a40e1f92e46ede54ae1defe"
                scopes   = ["main"]
                """);

        // No jk-lock.toml on disk: the BOM is refused as before, and made from the lock handed in.
        assertThat(GenerateOps.generate(dir, "export-bom").error()).contains("no jk-lock.toml");
        GeneratedFiles bom = GenerateOps.generate(dir, "export-bom", Map.of(), d -> d.equals(dir) ? held : null);
        assertThat(bom.error()).isNull();
        assertThat(bom.paths())
                .containsExactly(dir.resolve("target/app-bom.pom").toString());
        assertThat(bom.contents().get(0))
                .contains("<artifactId>commons-lang3</artifactId>")
                .contains("<version>3.21.0</version>");
        GeneratedFiles pom = GenerateOps.generate(dir, "export-maven", Map.of(), d -> d.equals(dir) ? held : null);
        assertThat(pom.contents().get(0)).contains("<version>3.21.0</version>");
    }

    private void write(String rel, String text) throws IOException {
        Path file = dir.resolve(rel);
        Files.createDirectories(file.getParent());
        Files.writeString(file, text);
    }
}
