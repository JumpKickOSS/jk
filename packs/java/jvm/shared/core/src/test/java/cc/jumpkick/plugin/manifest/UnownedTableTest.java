// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.manifest;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.config.JkBuildParseException;
import cc.jumpkick.config.JkBuildParser;
import java.util.List;
import org.junit.jupiter.api.Test;

class UnownedTableTest {

    @Test
    void unowned_table_is_an_error_naming_the_remedy() {
        assertThatThrownBy(() -> JkBuildParser.parse("""
                        name = "demo"
                        version = "1.0.0"

                        [java]
                        group = "com.example"

                        [java.not-a-real-plugin]
                        version = "4.0.0"
                        """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[java.not-a-real-plugin]: no installed plugin reads this table")
                .hasMessageContaining("add the plugin under [java.plugins]");
    }

    @Test
    void unowned_table_error_lists_the_installed_tables_sorted_by_name() {
        List<String> expected = PluginTableRegistry.manifests().stream()
                .map(PluginDescriptor::table)
                .sorted()
                .map(table -> "[java." + table + "]")
                .toList();
        assertThat(expected).hasSizeGreaterThan(1);

        assertThatThrownBy(() -> JkBuildParser.parse("""
                        name = "demo"
                        version = "1.0.0"

                        [java]
                        group = "com.example"

                        [java.not-a-real-plugin]
                        version = "4.0.0"
                        """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("plugin tables: " + String.join(", ", expected));
    }

    @Test
    void the_registry_lists_its_manifests_in_table_order() {
        List<String> tables = PluginTableRegistry.manifests().stream()
                .map(PluginDescriptor::table)
                .toList();
        assertThat(tables).isSorted();
    }

    @Test
    void core_and_plugin_tables_pass() {
        var build = JkBuildParser.parse("""
                name = "demo"
                version = "1.0.0"

                [java]
                group = "com.example"

                [java.dependencies]

                [java.test-dependencies]

                [java.jvm]
                max-ram-percent = 50

                [java.deny]

                [java.spring-boot]
                version = "4.0.1"
                """);
        assertThat(build.pluginConfig("spring-boot")).isPresent();
    }

    @Test
    void unresolved_declarations_suppress_the_gate() {
        // [acme] cannot be judged: the declared plugin's manifest is not materialized (no lock,
        // no store), so the parse must stay soft — the engine materializes and re-parses.
        var build = JkBuildParser.parse("""
                name = "demo"
                version = "1.0.0"

                [java]
                group = "com.example"

                [java.plugins]
                acme = { group = "com.example", name = "acme-jk-plugin", version = "1.0.0", sha256 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" }

                [java.acme]
                widgets = true
                """);
        assertThat(build.plugins()).hasSize(1);
        assertThat(build.pluginConfig("acme")).isEmpty();
    }

    /** A quoted key is one key, dots and all: no path into another table, and no plugin's. */
    @Test
    void a_quoted_key_with_a_dot_in_it_is_an_unowned_table() {
        for (String table : List.of("[java.\"foo.bar\"]\nx = 1\n", "[java.\"jdk.vendor\"]\nx = 1\n")) {
            assertThatThrownBy(() -> JkBuildParser.parse("name = \"demo\"\nversion = \"1.0.0\"\n" + table))
                    .isInstanceOf(JkBuildParseException.class)
                    .hasMessageContaining("no installed plugin reads this table");
        }
    }
}
