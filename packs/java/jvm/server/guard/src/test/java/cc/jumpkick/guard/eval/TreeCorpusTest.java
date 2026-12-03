// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.eval;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class TreeCorpusTest {

    @Test
    void a_scan_holds_the_corpus_and_each_directory_with_the_children_it_skipped(@TempDir Path dir) throws IOException {
        Path root = dir.toAbsolutePath().normalize();
        Files.createDirectories(root.resolve("app/src/main/java/demo/target"));
        Files.createDirectories(root.resolve("app/target/classes"));
        Files.createDirectories(root.resolve("web/node_modules/left-pad"));
        Files.writeString(root.resolve("jk.toml"), "name = \"x\"\n");
        Files.writeString(root.resolve("app/src/main/java/demo/A.java"), "class A {}\n");
        // A package named target under src/ is source, not output.
        Files.writeString(root.resolve("app/src/main/java/demo/target/T.java"), "class T {}\n");
        Files.writeString(root.resolve("app/target/classes/A.class"), "x");
        Files.writeString(root.resolve("web/node_modules/left-pad/index.js"), "x");
        Files.writeString(root.resolve("web/logo.png"), "x");

        TreeCorpus.Scan scan = TreeCorpus.scan(root);
        // The binary beside the sources is no corpus file, but another rule may read it: it is held.
        assertThat(scan.files().keySet())
                .containsExactlyInAnyOrder(
                        root.resolve("jk.toml"),
                        root.resolve("app/src/main/java/demo/A.java"),
                        root.resolve("app/src/main/java/demo/target/T.java"),
                        root.resolve("web/logo.png"));
        assertThat(scan.dirs().get(root)).isEmpty();
        assertThat(scan.dirs().get(root.resolve("app"))).isEqualTo(List.of("target"));
        assertThat(scan.dirs().get(root.resolve("web"))).isEqualTo(List.of("node_modules"));
        assertThat(scan.dirs().get(root.resolve("app/src/main/java/demo"))).isEmpty();
        assertThat(scan.dirs()).containsKey(root.resolve("app/src/main/java/demo/target"));
        assertThat(scan.dirs()).doesNotContainKey(root.resolve("app/target"));
        assertThat(scan.dirs()).doesNotContainKey(root.resolve("web/node_modules"));
    }
}
