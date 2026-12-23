// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static java.util.Objects.requireNonNull;
import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.JkBuild;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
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

    @Test
    void merged_declarations_keep_every_step_with_its_owner_and_the_main_artifact_packager(@TempDir Path dir)
            throws Exception {
        JkBuild build = JkBuildParser.parse(HEADER + """
                [java.spring-boot]
                version = "4.1.1"

                [java.openapi]
                generator = "spring"
                """);
        List<ActivePlugin> active = ActivePlugins.of(build, dir);
        Map<String, PluginDeclarations> byId = Map.of(
                "spring-boot",
                        new PluginDeclarations(
                                List.of(step("spring-aot")),
                                new PluginDeclarations.PackagerDecl("boot-jar", List.of("classes")),
                                List.of()),
                "openapi",
                        new PluginDeclarations(
                                List.of(step("generate-openapi")),
                                null,
                                List.of(new PluginDeclarations.CommandDecl("openapi-validate", "validate"))));

        ActivePlugins.Declared merged = ActivePlugins.merge(
                active, a -> requireNonNull(byId.get(a.manifest().id())));

        assertThat(merged.decls().steps())
                .extracting(TaskDecl::name)
                .containsExactlyInAnyOrder("spring-aot", "generate-openapi");
        assertThat(merged.ownerOf(step("generate-openapi")).manifest().id()).isEqualTo("openapi");
        assertThat(merged.ownerOf(step("spring-aot")).manifest().id()).isEqualTo("spring-boot");
        assertThat(requireNonNull(merged.decls().packager()).name()).isEqualTo("boot-jar");
        assertThat(requireNonNull(merged.packager()).manifest().id()).isEqualTo("spring-boot");
        assertThat(requireNonNull(merged.commandOwners().get("openapi-validate"))
                        .manifest()
                        .id())
                .isEqualTo("openapi");
    }

    @Test
    void a_step_name_two_plugins_register_is_refused(@TempDir Path dir) {
        JkBuild build = JkBuildParser.parse(HEADER + """
                [java.spring-boot]
                version = "4.1.1"

                [java.openapi]
                generator = "spring"
                """);
        List<ActivePlugin> active = ActivePlugins.of(build, dir);

        assertThatThrownBy(() -> ActivePlugins.merge(
                        active, a -> new PluginDeclarations(List.of(step("generate")), null, List.of())))
                .isInstanceOf(IllegalStateException.class)
                .hasMessageContaining("both register a step named `generate`")
                .hasMessageContaining("[java.openapi]")
                .hasMessageContaining("[java.spring-boot]");
    }

    private static TaskDecl step(String name) {
        return new TaskDecl(
                name, List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(), List.of(),
                null, null, false, null);
    }
}
