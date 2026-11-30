// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.lock;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.config.ManifestOverlay;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * The jkd pack host hands its guard the lock's facts as a jk-format text bound over the path, where
 * the file on disk is jkd's lock: every read of that path reads the text while the overlay is bound.
 */
class LockfileReaderOverlayTest {

    private static final String JKD_LOCK = """
            # jk-lock.toml: written by jk. Edit jk.toml and run jk lock instead of editing this file.

            [pack.java.members]
            "." = '''
            version = 1
            '''
            """;

    @Test
    void a_bound_text_is_read_in_place_of_jkds_lock_on_disk(@TempDir Path dir) throws Exception {
        Path lock = dir.resolve("jk-lock.toml");
        Files.writeString(lock, JKD_LOCK);
        assertThatThrownBy(() -> LockfileReader.read(lock)).hasMessageContaining("version");

        Lockfile view = new Lockfile(Lockfile.CURRENT_VERSION, "jkd", Lockfile.RESOLUTION_ALGORITHM, List.of())
                .withPlugins(List.of(Lockfile.PluginEntry.fetched(
                        "cc.jumpkick.guards:library", "0.70.0", "sha256:" + "0".repeat(64), "pack:java")));
        String text = LockfileWriter.render(view);
        Lockfile read = ManifestOverlay.reading(Map.of(lock, text), () -> LockfileReader.read(lock));
        assertThat(read.plugins())
                .extracting(Lockfile.PluginEntry::coordinate)
                .containsExactly("cc.jumpkick.guards:library");
        // A relative spelling of the same file reads the same text; outside the overlay, the file again.
        Path relative = Path.of("").toAbsolutePath().relativize(lock);
        assertThat(ManifestOverlay.reading(Map.of(lock, text), () -> LockfileReader.read(relative))
                        .plugins())
                .hasSize(1);
        assertThatThrownBy(() -> LockfileReader.read(lock)).hasMessageContaining("version");
    }
}
