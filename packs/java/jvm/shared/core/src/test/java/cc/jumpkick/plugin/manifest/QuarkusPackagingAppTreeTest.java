// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.manifest;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.config.JkBuildParseException;
import cc.jumpkick.model.PluginConfig;
import java.util.Objects;
import org.junit.jupiter.api.Test;
import org.tomlj.Toml;

/**
 * Packaging can declare an app-dir/app-jar tree so images ship the packager layout
 * (Quarkus {@code quarkus-app/} + {@code quarkus-run.jar}) instead of a lock-derived classpath.
 */
class QuarkusPackagingAppTreeTest {

    @Test
    void packaging_app_dir_and_app_jar_parse() {
        String toml = """
                [plugin]
                id = "quarkus"
                table = "quarkus"
                version = "1.0.0"

                [packaging]
                packager = "quarkus-fast-jar"
                app-dir = "quarkus-app"
                app-jar = "quarkus-run.jar"
                exec-mode = "jar"
                self-contained = true
                """;
        PluginDescriptor d = PluginDescriptors.parse(toml, "test-quarkus.toml");
        var packaging = Objects.requireNonNull(d.packaging(), "quarkus packaging");
        assertThat(packaging.appDir()).isEqualTo("quarkus-app");
        assertThat(packaging.appJar()).isEqualTo("quarkus-run.jar");
        assertThat(d.packaging().selfContained()).isTrue();
    }

    @Test
    void built_in_quarkus_manifest_declares_the_same_tree() {
        PluginDescriptor d = PluginTableRegistry.byTable("quarkus").orElseThrow();
        var packaging = Objects.requireNonNull(d.packaging(), "quarkus packaging");
        assertThat(packaging.appDir()).isEqualTo("quarkus-app");
        assertThat(packaging.appJar()).isEqualTo("quarkus-run.jar");
    }

    /** One runner jar has nothing beside it: neither the jar's outputs nor an image look for a tree. */
    @Test
    void an_uber_jar_has_no_tree_and_no_other_spelling_is_taken() {
        PluginDescriptor d = PluginTableRegistry.byTable("quarkus").orElseThrow();
        var packaging = Objects.requireNonNull(d.packaging(), "quarkus packaging");
        assertThat(packaging.resolve(config(d, "")).appDir()).isEqualTo("quarkus-app");
        assertThat(config(d, "").stringOpt("package")).contains("fast-jar");
        var uber = packaging.resolve(config(d, "package = \"uber-jar\""));
        assertThat(uber.appDir()).isEmpty();
        assertThat(uber.appJar()).isEmpty();
        assertThat(uber.nativeImageSources()).isEqualTo(packaging.nativeImageSources());
        assertThat(uber.packager()).isEqualTo(packaging.packager());
        for (String other : new String[] {"war", "uberjar", "Uber-Jar"}) {
            assertThatThrownBy(() -> config(d, "package = \"" + other + "\""))
                    .isInstanceOf(JkBuildParseException.class)
                    .hasMessageContaining("package")
                    .hasMessageContaining("uber-jar");
        }
    }

    private static PluginConfig config(PluginDescriptor quarkus, String line) {
        return PluginTableRegistry.validate(quarkus, Toml.parse("version = \"4.0.2.1\"\n" + line));
    }
}
