// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class JkConfigLoaderTest {

    @Test
    void empty_leaves_every_setting_unset() {
        JkConfig empty = JkConfig.empty();
        assertThat(empty.color()).isNull();
        assertThat(empty.offline()).isNull();
        assertThat(empty.dir()).isNull();
    }

    @Test
    void mergedWith_overlays_set_values() {
        JkConfig base = JkConfig.empty().withColor(JkConfig.ColorChoice.NEVER).withOffline(true);
        JkConfig over = JkConfig.empty().withColor(JkConfig.ColorChoice.ALWAYS).withNoProgress(true);
        JkConfig merged = base.mergedWith(over);
        assertThat(merged.color()).isEqualTo(JkConfig.ColorChoice.ALWAYS); // over wins
        assertThat(merged.offline()).isTrue(); // base passes through
        assertThat(merged.noProgress()).isTrue(); // over sets it
    }
    /**
     * "First of force, rebuild that is set" is the wrong rule: with force set-and-false (every wire
     * decode), it never consults rebuild — this exact bug shipped briefly.
     */
    @Test
    void rebuildOr_sees_rebuild_even_when_force_is_present_and_false() {
        JkConfig wireShaped = JkConfig.empty()
                .withOffline(false)
                .withRebuild(true)
                .withVerbose(false)
                // force: set-and-false, as every wire decode materializes it
                .withForce(false);
        assertThat(wireShaped.rebuildOr(false)).isTrue();
        assertThat(wireShaped.forceOr(false)).isFalse();

        JkConfig unset = JkConfig.empty();
        assertThat(unset.rebuildOr(true)).isTrue(); // both empty -> fallback
        assertThat(unset.rebuildOr(false)).isFalse();
    }

    @Test
    void a_project_config_table_refuses_a_key_it_does_not_have(@TempDir Path tempDir) throws IOException {
        Path toml = tempDir.resolve("jk.toml");
        Files.writeString(toml, """
            name = "m"
            version = "1.0"

            [java]
            group = "g"

            [config]
            directory = "app"
            """);
        assertThatThrownBy(() -> JkBuildParser.parse(toml))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[config] unknown key `directory`");
    }
}
