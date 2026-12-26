// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.java.compiler;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** What the resident compiler remembers of a workspace's files goes with the workspace. */
class ContentHashesTest {

    @Test
    void aForgottenWorkspacesFilesAreForgotten(@TempDir Path dir) throws Exception {
        Path gone = Files.createDirectories(dir.resolve("gone"));
        Path kept = Files.createDirectories(dir.resolve("kept"));
        int before = ContentHashes.size();
        for (int i = 0; i < 3; i++) ContentHashes.of(Files.writeString(gone.resolve("A" + i), "a" + i));
        String sha = ContentHashes.of(Files.writeString(kept.resolve("B"), "b"));
        assertThat(ContentHashes.size()).isEqualTo(before + 4);

        ZincJavaCompiler.forgetWorkspace(gone);

        assertThat(ContentHashes.size()).isEqualTo(before + 1);
        assertThat(ContentHashes.of(kept.resolve("B"))).isEqualTo(sha);
    }
}
