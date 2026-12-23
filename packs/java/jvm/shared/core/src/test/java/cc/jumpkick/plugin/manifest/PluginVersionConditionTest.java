// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.manifest;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.JkBuild;
import java.util.Map;
import org.junit.jupiter.api.Test;

/** A {@code when} version condition chooses between contributions by the table's version key. */
class PluginVersionConditionTest {

    /**
     * A version condition picks the contribution a tool's release line needs: Avro's IDL reader is
     * its own artifact from 1.12, and inside the compiler before that.
     */
    @Test
    void a_version_condition_picks_the_step_dependency_for_the_release_line() {
        PluginDescriptor manifest = PluginDescriptors.parse("""
                [plugin]
                id = "versioned-fixture"
                table = "versioned-fixture"

                [schema]
                version = { type = "string", default = "1.12.2" }

                [[contribute.step-dependency]]
                artifact   = "compiler"
                coordinate = "org.acme:compiler:${config.version}"
                with       = ["org.acme:idl:${config.version}"]
                transitive = true
                when       = { config = "version", at-least = "1.12" }

                [[contribute.step-dependency]]
                artifact   = "compiler"
                coordinate = "org.acme:compiler:${config.version}"
                when       = { config = "version", below = "1.12" }
                """, "versioned-fixture.toml");
        PluginTableRegistry.putBuiltIn(manifest, null);

        JkBuild current = JkBuildParser.parse("""
                name = "demo"
                version = "1.0.0"

                [java]
                group = "com.example"

                [java.versioned-fixture]
                """);
        JkBuild older = JkBuildParser.parse("""
                name = "demo"
                version = "1.0.0"

                [java]
                group = "com.example"

                [java.versioned-fixture]
                version = "1.11.5"
                """);

        assertThat(PluginContributions.stepDependencies(current, null, Map.of()))
                .singleElement()
                .satisfies(dep -> assertThat(dep.with()).containsExactly("org.acme:idl:1.12.2"));
        assertThat(PluginContributions.stepDependencies(older, null, Map.of()))
                .singleElement()
                .satisfies(dep -> {
                    assertThat(dep.coordinateSpec()).isEqualTo("org.acme:compiler:1.11.5");
                    assertThat(dep.with()).isEmpty();
                });
    }

    /** A set condition adds a companion artifact only when the table gives the key a value. */
    @Test
    void a_set_condition_picks_the_step_dependency_by_whether_the_key_has_a_value() {
        PluginDescriptor manifest = PluginDescriptors.parse("""
                [plugin]
                id = "set-fixture"
                table = "set-fixture"

                [schema]
                avro = { type = "string" }

                [[contribute.step-dependency]]
                artifact   = "tool"
                coordinate = "org.acme:tool:1.0"
                when       = { config = "avro", set = false }

                [[contribute.step-dependency]]
                artifact   = "tool"
                coordinate = "org.acme:tool:1.0"
                with       = ["org.apache.avro:avro-compiler:${config.avro}"]
                transitive = true
                when       = { config = "avro", set = true }
                """, "set-fixture.toml");
        PluginTableRegistry.putBuiltIn(manifest, null);
        String head =
                "name = \"demo\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\n\n" + "[java.set-fixture]\n";

        assertThat(PluginContributions.stepDependencies(JkBuildParser.parse(head), null, Map.of()))
                .singleElement()
                .satisfies(dep -> assertThat(dep.with()).isEmpty());
        assertThat(PluginContributions.stepDependencies(
                        JkBuildParser.parse(head + "avro = \"1.12.2\"\n"), null, Map.of()))
                .singleElement()
                .satisfies(dep -> assertThat(dep.with()).containsExactly("org.apache.avro:avro-compiler:1.12.2"));
    }
}
