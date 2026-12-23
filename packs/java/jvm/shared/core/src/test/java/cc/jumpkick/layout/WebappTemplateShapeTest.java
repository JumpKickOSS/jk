// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.layout;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.PathUtil;
import cc.jumpkick.model.NodeTable;
import cc.jumpkick.testing.RepoRoot;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** The webapp template's {@code web} module is a node module jk builds, with no hand-run npm step. */
class WebappTemplateShapeTest {

    private static final Path REPO = RepoRoot.find(WebappTemplateShapeTest.class);

    @TempDir
    Path tmp;

    @Test
    void the_web_module_is_a_node_module_vite_builds_into_dist() throws IOException {
        for (String lang : List.of("java", "kotlin")) {
            Path g8 = REPO.resolve("server/engine/templates/jk-g8/" + lang + "/spring-boot/webapp.g8/src/main/g8");
            Path web = tmp.resolve(lang);
            PathUtil.copyTree(g8.resolve("web"), web);
            assertThat(Files.readString(web.resolve("jk.toml")))
                    .as(lang)
                    .contains("pack = \"node\"")
                    .contains("[node]\nversion = ");
            assertThat(NodeProject.infer(web, NodeTable.EMPTY).out()).as(lang).isEqualTo("dist");
            assertThat(Files.readString(web.resolve("vite.config.ts"))).as(lang).doesNotContain("outDir");
            assertThat(Files.readString(g8.resolve(".gitignore"))).as(lang).doesNotContain("web/resources");
            assertThat(Files.readString(g8.resolve("README.md"))).as(lang).doesNotContain("npm ci");
        }
    }
}
