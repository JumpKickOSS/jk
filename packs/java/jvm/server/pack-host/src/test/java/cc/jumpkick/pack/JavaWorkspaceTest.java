// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class JavaWorkspaceTest {

    private static void write(Path file, String text) throws IOException {
        Files.createDirectories(file.getParent());
        Files.writeString(file, text, StandardCharsets.UTF_8);
    }

    /** The smallest lock jk's reader accepts. */
    static final String JK_LOCK = "version = 1\ngenerated-by = \"jk test\"\nresolution-algorithm = \"pubgrub-v1\"\n";

    /** {@code dir}'s jk workspace root as a request of the host sees it: with the overlay bound. */
    private static Path rootThroughTheHost(Path root, Path member) throws Exception {
        Manifests m = new Manifests();
        m.learn(J.obj("member", root.relativize(member).toString().replace('\\', '/'), "dir", member.toString()));
        return m.reading(() -> JavaWorkspace.rootOf(member));
    }

    @Test
    void aRootWithAJkLockIsAJkWorkspace(@TempDir Path dir) throws Exception {
        write(dir.resolve("jk.toml"), "name = \"w\"\n[workspace]\nmembers = [\"a\"]\n[java]\ngroup = \"g\"\n");
        write(dir.resolve("jk-lock.toml"), JK_LOCK);
        write(dir.resolve("a/jk.toml"), "name = \"a\"\n");
        assertThat(rootThroughTheHost(dir, dir.resolve("a")))
                .isEqualTo(dir.toAbsolutePath().normalize());
    }

    @Test
    void aRootWithoutAJkLockIsNot(@TempDir Path dir) throws Exception {
        write(dir.resolve("jk.toml"), "name = \"w\"\n[workspace]\nmembers = [\"a\"]\n");
        write(dir.resolve("a/jk.toml"), "name = \"a\"\n");
        assertThat(rootThroughTheHost(dir, dir.resolve("a"))).isNull();
    }

    @Test
    void aLockJkCannotReadIsNotTheWorkspaceLock(@TempDir Path dir) throws IOException {
        write(dir.resolve("jk-lock.toml"), "[inputs]\njava = \"sha256:" + "a".repeat(64) + "\"\n[pack.java.members]\n");
        assertThat(JavaWorkspace.lockFile(dir)).isNull();
        Files.delete(dir.resolve("jk-lock.toml"));
        assertThat(JavaWorkspace.lockFile(dir)).isNull();
    }

    @Test
    void theFingerprintMovesWithAnyManifest(@TempDir Path dir) throws IOException, InterruptedException {
        write(dir.resolve("jk-lock.toml"), "version = 1\n");
        write(dir.resolve("jk.toml"), "[workspace]\nmodules = []\n");
        String before = JavaWorkspace.fingerprint(dir.resolve("jk-lock.toml"), List.of());
        assertThat(JavaWorkspace.fingerprint(dir.resolve("jk-lock.toml"), List.of()))
                .isEqualTo(before);
        write(dir.resolve("jk.toml"), "[workspace]\nmodules = [\"x\"]\n");
        assertThat(JavaWorkspace.fingerprint(dir.resolve("jk-lock.toml"), List.of()))
                .isNotEqualTo(before);
    }
}
