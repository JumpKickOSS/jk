// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.JkBuild;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A module runs every code plugin whose table it declares; capability decides how many of a kind
 * it may hold. One packager replaces the main artifact, a second one is refused by name, and the
 * merged plan owns one namespace of step and command names.
 */
class ActivePluginsTest {

    private static final String HEADER = """
            name = "svc"
            version = "1.0.0"

            [java]
            group = "com.example"
            version = 25
            """;

    @Test
    void a_generator_table_beside_a_framework_table_makes_two_active_plugins(@TempDir Path dir) {
        JkBuild build = JkBuildParser.parse(HEADER + """
                [java.spring-boot]
                version = "4.1.1"

                [java.openapi]
                generator = "spring"
                """);

        List<ActivePlugin> active = ActivePlugins.of(build, dir);
        assertThat(active).extracting(a -> a.manifest().id()).containsExactlyInAnyOrder("spring-boot", "openapi");
        assertThat(ActivePlugins.packager(active))
                .as("the framework packages the jar; the generator only contributes a step")
                .map(a -> a.manifest().id())
                .contains("spring-boot");
    }

    @Test
    void two_main_artifact_packagers_are_refused_by_name(@TempDir Path dir) {
        JkBuild build = JkBuildParser.parse(HEADER + """
                [java.spring-boot]
                version = "4.1.1"

                [java.quarkus]
                version = "3.38.0"
                """);

        assertThatThrownBy(() -> ActivePlugins.of(build, dir))
                .isInstanceOf(IllegalStateException.class)
                .hasMessageContaining("both package this module's main artifact")
                .hasMessageContaining("[java.spring-boot]")
                .hasMessageContaining("[java.quarkus]");
    }

    @Test
    void a_packager_that_writes_beside_the_main_artifact_joins_the_one_that_replaces_it(@TempDir Path dir) {
        JkBuild build = JkBuildParser.parse(HEADER + """
                [java.application]
                main     = "com.example.App"
                minified = true

                [java.spring-boot]
                version = "4.1.1"

                [java.minified]
                """);

        List<ActivePlugin> active = ActivePlugins.of(build, dir);
        assertThat(active).extracting(a -> a.manifest().id()).containsExactlyInAnyOrder("spring-boot", "minified");
        assertThat(ActivePlugins.packager(active)).map(a -> a.manifest().id()).contains("spring-boot");
    }

    @Test
    void a_lone_generator_table_is_active_with_no_packager(@TempDir Path dir) {
        JkBuild build = JkBuildParser.parse(HEADER + """
                [java.openapi]
                generator = "spring"

                [java.platform-dependencies]
                spring-boot-dependencies = "4.1.1"
                """);

        List<ActivePlugin> active = ActivePlugins.of(build, dir);
        assertThat(active).extracting(a -> a.manifest().id()).containsExactly("openapi");
        assertThat(ActivePlugins.packager(active)).isEmpty();
    }

    /** Asked for alone: the packager that writes beside the main artifact, never the one that replaces it. */
    @Test
    void the_packager_beside_the_main_artifact_is_the_one_that_does_not_replace_it(@TempDir Path dir) {
        JkBuild both = JkBuildParser.parse(HEADER + """
                [java.application]
                main     = "com.example.App"
                minified = true

                [java.spring-boot]
                version = "4.1.1"

                [java.minified]
                """);
        assertThat(ActivePlugins.besideMainArtifact(both, dir))
                .map(a -> a.manifest().id())
                .contains("minified");

        JkBuild framework = JkBuildParser.parse(HEADER + """
                [java.spring-boot]
                version = "4.1.1"
                """);
        assertThat(ActivePlugins.besideMainArtifact(framework, dir)).isEmpty();
    }
}
