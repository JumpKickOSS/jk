// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.manifest;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.config.JkBuildParseException;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import org.junit.jupiter.api.Test;

/** {@code [packaging] development-only}, {@code run-only} and {@code unshipped-jars}: what a framework keeps out of what ships. */
class UnshippedPackagingTest {

    private static final String HEAD = """
            [plugin]
            id = "fw"
            table = "fw"
            version = "1.0.0"

            [packaging]
            packager = "fw-jar"
            exec-mode = "jar"
            """;

    @Test
    void they_parse_and_are_empty_when_absent() {
        var declared = packaging("""
                development-only = ["fw:reload"]
                run-only = ["fw:services"]
                unshipped-jars = { Fw-Jar-Type = ["starter", "tool"] }
                """);
        assertThat(declared.developmentOnly()).containsExactly("fw:reload");
        assertThat(declared.runOnly()).containsExactly("fw:services");
        assertThat(declared.unshippedJars()).containsExactly(Map.entry("Fw-Jar-Type", List.of("starter", "tool")));
        assertThat(packaging("").developmentOnly()).isEmpty();
        assertThat(packaging("").runOnly()).isEmpty();
        assertThat(packaging("").unshippedJars()).isEmpty();
        assertThat(packaging("").runsProvided()).isFalse();
        assertThat(packaging("").shipsOptional()).isNull();
    }

    @Test
    void a_module_is_a_group_and_an_artifact() {
        assertThatThrownBy(() -> packaging("development-only = [\"reload\"]"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("development-only lists group:artifact modules");
        assertThatThrownBy(() -> packaging("run-only = [\"services\"]"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("run-only lists group:artifact modules");
    }

    /** What Boot's own build plugins leave out, but for what the jar jk run starts keeps. */
    @Test
    void boot_and_grails_ship_no_development_tool() {
        for (String table : List.of("spring-boot", "grails")) {
            var shape = Objects.requireNonNull(
                    PluginTableRegistry.byTable(table).orElseThrow().packaging());
            assertThat(shape.developmentOnly()).containsExactly("org.springframework.boot:spring-boot-devtools");
            assertThat(shape.runOnly()).containsExactly("org.springframework.boot:spring-boot-docker-compose");
            assertThat(shape.runsProvided()).isTrue();
            assertThat(shape.shipsOptional())
                    .isEqualTo(new PluginDescriptor.Packaging.ShipsOptional(
                            "org.springframework.boot:spring-boot", "4.0"));
            assertThat(shape.unshippedJars())
                    .containsExactly(Map.entry(
                            "Spring-Boot-Jar-Type",
                            List.of("annotation-processor", "dependencies-starter", "development-tool")));
        }
    }

    private static PluginDescriptor.Packaging packaging(String keys) {
        return Objects.requireNonNull(
                PluginDescriptors.parse(HEAD + keys, "t.toml").packaging());
    }
}
