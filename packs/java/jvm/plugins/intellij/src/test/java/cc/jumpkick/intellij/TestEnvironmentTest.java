// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.intellij;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.plugin.testing.FakeBuildIo;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.stream.Stream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * The test JVM of an {@code [java.intellij]} module: the distribution's launcher flags, the state
 * directories the run's own and the log's relative to the module, and the jars of every bundled
 * plugin the named ones need.
 */
class TestEnvironmentTest {

    @TempDir
    Path tmp;

    @Test
    void the_step_writes_the_flags_and_the_required_plugins_jars() throws Exception {
        Path ide = new FakeIde(tmp.resolve("ide"))
                .plugin("com.intellij.java", "java", """
                        <idea-plugin><dependencies><plugin id="intellij.todo.plugin"/></dependencies></idea-plugin>
                        """)
                .plugin("intellij.todo.plugin", "todo", "<idea-plugin/>")
                .module("intellij.todo.impl", "moduleV2", "plugins/todo/lib/modules/todo-impl.jar", "<idea-plugin/>")
                .write();
        FakeBuildIo io = new FakeBuildIo(tmp.resolve("io"), "intellij")
                .extra(IntellijPlugin.IDE, ide)
                .config("version", "262.10968.63")
                .config("plugins", List.of("java"));

        TestEnvironment.run(io);

        Path out = io.scratch().resolve(IntellijPlugin.TEST_ENV_DIR);
        assertThat(Files.readAllLines(out.resolve("jvm.args")))
                .contains(
                        "-Djava.system.class.loader=com.intellij.util.lang.PathClassLoader",
                        "-Didea.config.path=${test.tmp}/config-test",
                        "-Didea.system.path=${test.tmp}/system-test",
                        "-Didea.log.path=target/intellij-sandbox/262.10968.63/log-test",
                        "-Didea.force.use.core.classloader=true",
                        "-Djava.awt.headless=true",
                        "-Didea.disable.collect.statistics=true",
                        "-Didea.suppress.statistics.report=true");
        assertThat(Files.readAllLines(out.resolve("classpath")))
                .as("the named plugin is on the classpath already; what it needs joins it")
                .containsExactly(
                        "${extra:intellij-ide}/plugins/todo/lib/modules/todo-impl.jar",
                        "${extra:intellij-ide}/plugins/todo/lib/todo.jar");
        // A result replayed in another home must not lead into this one's distribution.
        assertThat(Files.readString(out.resolve("jvm.args")) + Files.readString(out.resolve("classpath")))
                .doesNotContain(tmp.toString());
    }

    /**
     * The bundled plugins' jars join the test JVMs alone, as the manifest and the docs say: at a
     * compile's scope every plain build would fetch and unpack the whole distribution.
     */
    @Test
    void the_distributions_jars_are_the_test_jvms_alone() throws Exception {
        String manifest;
        try (var in = IntellijPlugin.class.getResourceAsStream("/jk-plugin.toml")) {
            assertThat(in).isNotNull();
            manifest = new String(in.readAllBytes(), StandardCharsets.UTF_8);
        }
        String provided = Stream.of(manifest.split("\\[\\[contribute\\.provided-classpath]]"))
                .skip(1)
                .filter(entry -> entry.contains("dependency = \"" + IntellijPlugin.IDE + "\""))
                .findFirst()
                .orElseThrow();
        assertThat(provided)
                .contains("plugins/${config.plugins}/lib/*.jar")
                .containsPattern("scope += \"test-runtime\"");
    }

    @Test
    void a_plugin_the_distribution_does_not_bundle_is_named(@TempDir Path ideDir) throws IOException {
        Path ide = new FakeIde(ideDir).write();
        FakeBuildIo io = new FakeBuildIo(tmp.resolve("io"), "intellij")
                .extra(IntellijPlugin.IDE, ide)
                .config("version", "262.10968.63")
                .config("plugins", List.of("gradle"));

        assertThatThrownBy(() -> TestEnvironment.run(io))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("[java.intellij] plugins names `gradle`");
    }
}
