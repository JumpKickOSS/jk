// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.Hashing;
import cc.jumpkick.model.RepositorySpec;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** A row an install served is read where an install keeps it, as long as it is the bytes the lock pins. */
class LocalInstallTest {

    private static final String JAR = "zz/local/liba/0.1.0-SNAPSHOT/liba-0.1.0-SNAPSHOT.jar";

    @TempDir
    Path tmp;

    private @Nullable String was;

    @BeforeEach
    void isolateM2() {
        was = System.getProperty(M2Dirs.LOCAL_PROPERTY);
        System.setProperty(M2Dirs.LOCAL_PROPERTY, tmp.resolve("m2").toString());
    }

    @AfterEach
    void restoreM2() {
        if (was == null) System.clearProperty(M2Dirs.LOCAL_PROPERTY);
        else System.setProperty(M2Dirs.LOCAL_PROPERTY, was);
    }

    @Test
    void the_maven_local_repository_answers() throws Exception {
        Path jar = write(tmp.resolve("m2"), "installed");

        assertThat(LocalInstall.locate(store(), JAR, sha("installed")))
                .hasValue(jar.toAbsolutePath().normalize());
    }

    @Test
    void the_shelf_answers_when_the_maven_local_repository_holds_other_bytes() throws Exception {
        write(tmp.resolve("m2"), "another build");
        Path jar = write(store().resolve("repos").resolve(RepositorySpec.JK_LOCAL), "shelved");

        assertThat(LocalInstall.locate(store(), JAR, sha("shelved")))
                .hasValue(jar.toAbsolutePath().normalize());
    }

    @Test
    void an_install_built_again_no_longer_answers_and_is_left_alone() throws Exception {
        Path jar = write(tmp.resolve("m2"), "second build, installed again");

        assertThat(LocalInstall.locate(store(), JAR, sha("first build"))).isEmpty();
        assertThat(jar).hasContent("second build, installed again");
    }

    private Path store() {
        return tmp.resolve("store");
    }

    private static Path write(Path repo, String body) throws Exception {
        Path jar = repo.resolve(JAR);
        Files.createDirectories(jar.getParent());
        return Files.writeString(jar, body);
    }

    private static String sha(String body) {
        return Hashing.sha256Hex(body.getBytes(StandardCharsets.UTF_8));
    }
}
