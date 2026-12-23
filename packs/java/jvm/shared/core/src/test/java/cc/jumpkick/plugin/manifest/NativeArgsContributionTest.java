// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.manifest;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.JkBuild;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * What a framework's own build plugin passes native-image, its plugin here declares; the user's {@code [java.native] args} still wins because the engine appends it after.
 */
class NativeArgsContributionTest {

    @Test
    void a_micronaut_project_with_native_gets_the_plugins_args(@TempDir Path dir) throws Exception {
        JkBuild build = parse(dir, """
                name = "svc"
                version = "0.1.0"

                [java]
                group = "com.example"
                jdk = { version = "25" }
                [java.micronaut]
                version = "5"

                [java.native]
                enabled = "always"
                """);

        // Logback and Netty initialize at run time: nothing here may name them for the build.
        assertThat(PluginContributions.nativeArgs(build, dir)).containsExactly("-H:+SharedArenaSupport");
        assertThat(PluginContributions.nativeApplicationResources(build, dir)).isTrue();
    }

    @Test
    void without_native_declared_the_args_do_not_apply(@TempDir Path dir) throws Exception {
        JkBuild build = parse(dir, """
                name = "svc"
                version = "0.1.0"

                [java]
                group = "com.example"
                jdk = { version = "25" }
                [java.micronaut]
                version = "5"
                """);

        assertThat(PluginContributions.nativeArgs(build, dir)).isEmpty();
        assertThat(PluginContributions.nativeApplicationResources(build, dir)).isFalse();
    }

    @Test
    void a_project_with_no_plugin_table_contributes_nothing(@TempDir Path dir) throws Exception {
        JkBuild build = parse(dir, """
                name = "svc"
                version = "0.1.0"

                [java]
                group = "com.example"
                jdk = { version = "25" }
                [java.native]
                enabled = "always"
                """);

        assertThat(PluginContributions.nativeArgs(build, dir)).isEmpty();
        assertThat(PluginContributions.nativeApplicationResources(build, dir)).isFalse();
    }

    private static JkBuild parse(Path dir, String toml) throws Exception {
        Path file = dir.resolve("jk.toml");
        Files.writeString(file, toml);
        return JkBuildParser.parse(file);
    }
}
