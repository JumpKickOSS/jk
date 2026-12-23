// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.Hashing;
import cc.jumpkick.model.Coordinate;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** What a slot in a Maven local repository says about who wrote it, with a memo and without one. */
class M2InstallMemoTest {

    @TempDir
    Path slot;

    private Path jar;

    @BeforeEach
    void aSlotAsAJkInstallLeftIt() throws Exception {
        jar = Files.writeString(slot.resolve("lib-1.0.jar"), "bytes");
        sidecar(Hashing.fileHex("SHA-1", jar));
        remotes(M2InstallMemo.REMOTE_REPOSITORIES_HEADER, "lib-1.0.jar>=");
    }

    @Test
    void a_file_with_its_sidecar_and_jk_s_provenance_line_is_jk_s() throws Exception {
        assertThat(M2InstallMemo.installedByJk(jar)).isTrue();
    }

    @Test
    void bytes_changed_since_the_sidecar_are_not_jk_s() throws Exception {
        Files.writeString(jar, "edited");
        assertThat(M2InstallMemo.installedByJk(jar)).isFalse();
    }

    @Test
    void maven_s_own_provenance_file_is_not_jk_s() throws Exception {
        remotes("#NOTE: This is a Maven Resolver internal implementation file", "lib-1.0.jar>=");
        assertThat(M2InstallMemo.installedByJk(jar)).isFalse();
    }

    @Test
    void a_file_the_provenance_does_not_name_or_names_with_a_repository_is_not_jk_s() throws Exception {
        remotes(M2InstallMemo.REMOTE_REPOSITORIES_HEADER, "lib-1.0.pom>=");
        assertThat(M2InstallMemo.installedByJk(jar)).isFalse();
        remotes(M2InstallMemo.REMOTE_REPOSITORIES_HEADER, "lib-1.0.jar>central=");
        assertThat(M2InstallMemo.installedByJk(jar)).isFalse();
    }

    @Test
    void a_missing_file_sidecar_or_provenance_is_not_jk_s() throws Exception {
        assertThat(M2InstallMemo.installedByJk(slot.resolve("absent.jar"))).isFalse();
        Files.delete(slot.resolve("lib-1.0.jar.sha1"));
        assertThat(M2InstallMemo.installedByJk(jar)).isFalse();
        sidecar(Hashing.fileHex("SHA-1", jar));
        Files.delete(slot.resolve("_remote.repositories"));
        assertThat(M2InstallMemo.installedByJk(jar)).isFalse();
    }

    @Test
    void a_memo_reads_back_and_owns_only_the_bytes_it_names(@TempDir Path store) throws Exception {
        String jarSha = "a".repeat(64);
        String pomSha = "b".repeat(64);
        Path file = M2InstallMemo.file(store, slot, Coordinate.of("com.example", "lib", "1.0"));
        new M2InstallMemo("com.example:lib:1.0", jarSha, pomSha).write(file);

        M2InstallMemo memo = M2InstallMemo.read(file).orElseThrow();

        assertThat(memo.owns(jarSha, pomSha)).isTrue();
        assertThat(memo.owns(jarSha, null))
                .as("a file that is absent does not disown the slot")
                .isTrue();
        assertThat(memo.owns("c".repeat(64), pomSha)).isFalse();
        assertThat(memo.owns(jarSha, "c".repeat(64))).isFalse();
        assertThat(M2InstallMemo.file(store, slot.resolve("other"), Coordinate.of("com.example", "lib", "1.0")))
                .as("another repository's slot is another memo")
                .isNotEqualTo(file);
        Files.writeString(file, "com.example:lib:1.0\nshort\n");
        assertThat(M2InstallMemo.read(file)).as("a damaged memo says nothing").isEmpty();
    }

    private void sidecar(String sha1) throws Exception {
        Files.writeString(slot.resolve("lib-1.0.jar.sha1"), sha1);
    }

    private void remotes(String header, String line) throws Exception {
        Files.writeString(slot.resolve("_remote.repositories"), header + "\n" + line + "\n");
    }
}
