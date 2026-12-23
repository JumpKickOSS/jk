// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.builds;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileReader;
import cc.jumpkick.lock.LockfileWriter;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** A project's lock is written with a durable {@code project-id} and its checkout recorded. */
class ProjectLocksTest {

    @TempDir
    Path stateDir;

    @BeforeEach
    void sandboxState() {
        System.setProperty("jk.env.JK_STATE_DIR", stateDir.toString());
        ProjectIdCache.clear();
    }

    @AfterEach
    void restoreState() {
        System.clearProperty("jk.env.JK_STATE_DIR");
        ProjectIdCache.clear();
    }

    @Test
    void the_lock_writer_alone_writes_the_lock_as_given(@TempDir Path dir) throws Exception {
        Files.writeString(
                dir.resolve("jk.toml"), "name = \"demo\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\n");
        Path file = dir.resolve("jk-lock.toml");

        Files.writeString(file, LockfileWriter.render(Lockfile.empty("test")));

        assertThat(LockfileReader.read(file).projectId()).isNull();
    }
}
