// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.model.JkBuild;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Map;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A manifest read through a bound {@link ManifestOverlay} is parsed once per text: jkd's pack host
 * binds an overlay on every request and reads each member's manifest for every member it is asked
 * about, so without a memo a 65-member workspace was parsed thousands of times per plan.
 */
class JkBuildParserOverlayMemoTest {

    private static final String TEXT = """
            group = "com.example"
            name = "app"
            version = "1.0.0"
            """;

    @BeforeEach
    void startClean() {
        JkBuildParser.dropMemos();
    }

    @Test
    void the_same_overlay_text_is_parsed_once(@TempDir Path dir) throws Exception {
        Path toml = Files.writeString(dir.resolve("jk.toml"), "name = \"on-disk\"\n");
        JkBuild first = ManifestOverlay.reading(Map.of(toml, TEXT), () -> JkBuildParser.parseLocal(toml));
        JkBuild second = ManifestOverlay.reading(Map.of(toml, TEXT), () -> JkBuildParser.parseLocal(toml));

        assertThat(first.project().name()).isEqualTo("app");
        assertThat(second).isSameAs(first);
    }

    @Test
    void another_text_is_parsed_again_and_the_disk_is_not_the_overlay(@TempDir Path dir) throws Exception {
        Path toml = Files.writeString(dir.resolve("jk.toml"), "name = \"on-disk\"\nversion = \"1\"\n");
        JkBuild first = ManifestOverlay.reading(Map.of(toml, TEXT), () -> JkBuildParser.parseLocal(toml));
        JkBuild other = ManifestOverlay.reading(
                Map.of(toml, TEXT.replace("\"app\"", "\"lib\"")), () -> JkBuildParser.parseLocal(toml));

        assertThat(other.project().name()).isEqualTo("lib");
        assertThat(JkBuildParser.parseLocal(toml).project().name()).isEqualTo("on-disk");
        assertThat(ManifestOverlay.reading(Map.of(toml, TEXT), () -> JkBuildParser.parseLocal(toml))
                        .project()
                        .name())
                .isEqualTo(first.project().name());
    }
}
