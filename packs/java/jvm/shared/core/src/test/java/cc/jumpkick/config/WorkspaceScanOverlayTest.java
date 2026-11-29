// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.Settled;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A root's modules read under a {@link ManifestOverlay} are the overlay's, whatever a read of the
 * file on disk remembered before (the jkd pack reads jkd's manifests as jk's flat text this way),
 * and the overlay's answer is not remembered for a later read of the disk.
 */
class WorkspaceScanOverlayTest {

    @Test
    void an_overlay_is_read_past_what_the_disk_answered(@TempDir Path dir) throws Exception {
        Path root = dir.resolve("jk.toml");
        Files.writeString(root, "[workspace]\nmembers = [\"app\"]\n");
        // Settled, so the memo keeps what the disk says.
        Settled.aheadForTests(Duration.ofMinutes(1));
        try {
            assertThat(WorkspaceScan.modulesListed(root)).isEmpty();

            List<String> overlaid = ManifestOverlay.reading(
                    Map.of(root, "[workspace]\nmodules = [\"app\"]\n"), () -> WorkspaceScan.modulesListed(root));

            assertThat(overlaid).containsExactly("app");
            assertThat(WorkspaceScan.modulesListed(root)).isEmpty();
        } finally {
            Settled.aheadForTests(null);
        }
    }

    @Test
    void an_overlays_answer_follows_its_text_and_is_kept_for_the_same_text(@TempDir Path dir) throws Exception {
        Path root = dir.resolve("jk.toml");
        Files.writeString(root, "[workspace]\nmodules = [\"disk\"]\n");
        String one = "[workspace]\nmodules = [\"a\", \"b\"]\n";
        String two = "[workspace]\nmodules = [\"c\"]\n";
        List<String> first = ManifestOverlay.reading(Map.of(root, one), () -> WorkspaceScan.modulesListed(root));
        List<String> again = ManifestOverlay.reading(Map.of(root, one), () -> WorkspaceScan.modulesListed(root));
        List<String> other = ManifestOverlay.reading(Map.of(root, two), () -> WorkspaceScan.modulesListed(root));
        assertThat(first).containsExactly("a", "b");
        assertThat(again).isSameAs(first);
        assertThat(other).containsExactly("c");
        // A file the overlay does not hold is read from disk.
        Path elsewhere = dir.resolve("sub/jk.toml");
        Files.createDirectories(elsewhere.getParent());
        Files.writeString(elsewhere, "[workspace]\nmodules = [\"x\"]\n");
        assertThat(ManifestOverlay.reading(Map.of(root, one), () -> WorkspaceScan.modulesListed(elsewhere)))
                .containsExactly("x");
    }
}
