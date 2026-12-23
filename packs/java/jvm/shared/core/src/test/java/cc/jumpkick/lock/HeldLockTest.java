// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.lock;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.run.JkThreads;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** A held lock answers for its files on every thread, and only while it is held. */
class HeldLockTest {

    private static final String JKD_LOCK = """
            # jk-lock.toml: written by jk. Edit jk.toml and run jk lock instead of editing this file.

            [pack.java.members]
            "." = '''
            version = 1
            '''
            """;

    @Test
    void aHeldLockIsReadInPlaceOfTheFile(@TempDir Path dir) throws Exception {
        Path file = Files.writeString(dir.resolve("jk-lock.toml"), JKD_LOCK);
        assertThatThrownBy(() -> LockfileReader.read(file)).hasMessageContaining("version");

        Lockfile lock = new Lockfile(Lockfile.CURRENT_VERSION, "jkd", Lockfile.RESOLUTION_ALGORITHM, List.of());
        Path relative = Path.of("").toAbsolutePath().relativize(file);
        List<Lockfile> read = HeldLock.reading(
                List.of(file, file),
                lock,
                () -> List.of(
                        LockfileReader.read(file),
                        LockfileReader.read(relative),
                        JkThreads.io().submit(() -> LockfileReader.read(file)).get()));
        assertThat(read).hasSize(3).allSatisfy(r -> assertThat(r).isSameAs(lock));
        assertThatThrownBy(() -> LockfileReader.read(file)).hasMessageContaining("version");
    }
}
