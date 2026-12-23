// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.plugin.ProjectFacts;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;

/**
 * A plugin's action key has one renderer for its declared inputs and one for the project facts.
 * Both are pinned here because the defect they replaced is silent: an input or a fact that reaches
 * a plugin body without reaching its key restores a stale artifact and reports it as up-to-date.
 */
class PluginActionKeyTokensTest {

    private static final String TOML = """
            name = "demo"
            version = "0.1.0"

            [java]
            group = "com.demo"
            version = 25
            """;

    /**
     * Every fact a plugin body receives changes the key. {@code nativeDeclared} and {@code kotlin}
     * used to reach the body and not the step key, so a project gaining a {@code [java.native]} table
     * restored the non-native artifact.
     */
    @Test
    void the_facts_token_moves_for_every_fact_a_plugin_body_sees() {
        ProjectFacts base =
                new ProjectFacts("com.demo", "demo", "0.1.0", 25, "ex.Main", false, false, Map.of("K", "v"));
        assertThat(List.of(
                        base.token(),
                        new ProjectFacts("other", "demo", "0.1.0", 25, "ex.Main", false, false, Map.of("K", "v"))
                                .token(),
                        new ProjectFacts("com.demo", "other", "0.1.0", 25, "ex.Main", false, false, Map.of("K", "v"))
                                .token(),
                        new ProjectFacts("com.demo", "demo", "0.2.0", 25, "ex.Main", false, false, Map.of("K", "v"))
                                .token(),
                        new ProjectFacts("com.demo", "demo", "0.1.0", 21, "ex.Main", false, false, Map.of("K", "v"))
                                .token(),
                        new ProjectFacts("com.demo", "demo", "0.1.0", 25, "ex.Other", false, false, Map.of("K", "v"))
                                .token(),
                        new ProjectFacts("com.demo", "demo", "0.1.0", 25, "ex.Main", true, false, Map.of("K", "v"))
                                .token(),
                        new ProjectFacts("com.demo", "demo", "0.1.0", 25, "ex.Main", false, true, Map.of("K", "v"))
                                .token(),
                        new ProjectFacts("com.demo", "demo", "0.1.0", 25, "ex.Main", false, false, Map.of("K", "w"))
                                .token()))
                .as("one distinct token per ProjectFacts component")
                .doesNotHaveDuplicates()
                .hasSize(ProjectFacts.class.getRecordComponents().length + 1);
    }

    /**
     * Adding a component to {@link ProjectFacts} must add it to {@link ProjectFacts#token()} in the
     * same change — this is the assertion that fails when it does not.
     */
    @Test
    void the_facts_token_covers_every_projectfacts_component() {
        assertThat(ProjectFacts.class.getRecordComponents())
                .as("render any new ProjectFacts component in token(), then widen the sweep above")
                .hasSize(8);
    }

    /** The [java.native] table and a kotlin version reach the body through facts(), so they key it. */
    @Test
    void a_declared_native_table_and_kotlin_change_the_facts_token() {
        JkBuild plain = JkBuildParser.parse(TOML);
        JkBuild nativeDeclared = JkBuildParser.parse(TOML + "\n[java.native]\nenabled = \"always\"\n");
        JkBuild kotlin = JkBuildParser.parse(TOML + "kotlin = \"2.1.0\"\n");

        assertThat(PluginBuild.facts(nativeDeclared, "ex.Main").token())
                .isNotEqualTo(PluginBuild.facts(plain, "ex.Main").token());
        assertThat(PluginBuild.facts(kotlin, "ex.Main").token())
                .isNotEqualTo(PluginBuild.facts(plain, "ex.Main").token());
    }
}
