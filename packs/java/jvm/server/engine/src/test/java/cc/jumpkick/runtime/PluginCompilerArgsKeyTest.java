// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileWriter;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.plugin.manifest.PluginContributions;
import cc.jumpkick.plugin.manifest.PluginDescriptorStore;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Set;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A pinned plugin's {@code [[contribute.compiler-args]]} reaches the consumer's compile: the parse
 * that follows the manifest's materialization sees the plugin without being told to re-read, and
 * the contributed javac args are part of the compile action key.
 */
class PluginCompilerArgsKeyTest {

    private static final String WITH_PARAMETERS = manifest("[\"-parameters\"]");

    private static String manifest(String javac) {
        return """
                [plugin]
                id      = "hello"
                table   = "hello"
                version = "1.0.0"

                [schema]
                greeting = { type = "string", default = "hi" }

                [[contribute.compiler-args]]
                javac = %s
                """.formatted(javac);
    }

    @Test
    void the_parse_after_materialization_sees_the_plugin_without_a_reparse(@TempDir Path tmp) throws Exception {
        Path project = Files.createDirectories(tmp.resolve("proj"));
        String hex = pin(project, "hello-a");
        Path toml = project.resolve("jk.toml");

        // Declared, not yet locked: the table validates softly and contributes nothing.
        JkBuild before = JkBuildParser.parse(toml);
        assertThat(before.pluginConfig("hello")).isEmpty();
        assertThat(PluginContributions.javacArgs(before, project, Set.of())).doesNotContain("-parameters");

        // The lock pins the plugin and the engine extracts its manifest; jk.toml is untouched.
        lockAndMaterialize(project, hex, WITH_PARAMETERS);

        JkBuild after = JkBuildParser.parse(toml);
        assertThat(after.pluginConfig("hello"))
                .as("a plain parse sees the materialized plugin")
                .isPresent();
        assertThat(PluginContributions.javacArgs(after, project, Set.of())).contains("-parameters");
    }

    /** Write the pinned jar stand-in and a jk.toml declaring it under [java.plugins]; returns the pin. */
    private static String pin(Path project, String jarContent) throws Exception {
        Path jar = Files.writeString(project.resolve("hello.jar"), jarContent, StandardCharsets.UTF_8);
        String hex = Hashing.sha256Hex(jar);
        Files.writeString(project.resolve("jk.toml"), """
                name    = "demo"
                version = "0.1.0"

                [java]
                group   = "com.demo"
                version = 25

                [java.plugins]
                hello = { path = "hello.jar", sha256 = "%s" }

                [java.hello]
                greeting = "yo"
                """.formatted(hex));
        return hex;
    }

    /** What `jk lock` leaves behind for a path pin: the lock row and the materialized manifest. */
    private static void lockAndMaterialize(Path project, String hex, String manifest) throws Exception {
        Files.writeString(
                project.resolve("jk-lock.toml"),
                LockfileWriter.render(new Lockfile(
                        Lockfile.CURRENT_VERSION,
                        "test",
                        Lockfile.RESOLUTION_ALGORITHM,
                        null,
                        null,
                        List.of(),
                        List.of(new Lockfile.PluginEntry("path:hello", "local", "sha256:" + hex)))));
        Files.createDirectories(PluginDescriptorStore.storeDir(project));
        Files.writeString(PluginDescriptorStore.fileFor(project, hex), manifest);
    }
}
