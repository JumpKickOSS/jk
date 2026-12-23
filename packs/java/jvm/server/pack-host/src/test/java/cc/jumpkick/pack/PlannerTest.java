// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.JavacConfig;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

class PlannerTest {

    @ParameterizedTest
    @CsvSource({
        // verb, skipTests, jar, tests, runTests, program
        "build,false,true,true,true,false",
        "build,true,true,false,false,false",
        "compile,false,false,false,false,false",
        "package,false,true,false,false,false",
        "run,false,true,false,false,true",
        "test,false,true,true,true,false",
    })
    void theVerbPicksTheActions(String verb, boolean skip, boolean jar, boolean tests, boolean run, boolean program) {
        Planner.Want w = Planner.Want.of(verb, skip ? J.obj("skipTests", true) : J.obj());
        assertThat(w).isEqualTo(new Planner.Want(jar, tests, run, program));
    }

    @Test
    void javacPluginsAreOneArgumentEachBeforeTheVerbatimArgs() {
        Map<String, List<String>> plugins = new LinkedHashMap<>();
        plugins.put("ErrorProne", List.of("-XepDisableAllChecks", "-Xep:NullAway:ERROR"));
        JavacConfig javac = new JavacConfig(plugins, List.of("-XDcompilePolicy=simple"));
        assertThat(Planner.javacOptions(List.of("-g"), javac))
                .containsExactly(
                        "-g",
                        "-Xplugin:ErrorProne -XepDisableAllChecks -Xep:NullAway:ERROR",
                        "-XDcompilePolicy=simple");
        assertThat(Planner.javacOptions(List.of("-g"), JavacConfig.EMPTY)).containsExactly("-g");
    }

    @ParameterizedTest
    @CsvSource({
        "src/fixtures/java,src/fixtures/java/**/*.java",
        "src/fixtures/java/,src/fixtures/java/**/*.java",
        "../intellij/src/main/java/cc/jumpkick/idea/JkJson.java,../intellij/src/main/java/cc/jumpkick/idea/JkJson.java",
    })
    void aSourceRootOrFileIsAGlob(String rel, String glob) {
        assertThat(Planner.sourceGlob(rel)).isEqualTo(glob);
    }

    @Test
    void theDefaultSuiteLeavesOutEveryTagASuiteClaims(@TempDir Path dir) throws IOException {
        Path toml = dir.resolve("jk.toml");
        Files.writeString(toml, """
                name = "m"
                version = "1"

                [java]
                group = "g"
                [test.suites.integration]
                tags = ["integration"]
                [test.suites.slow]
                tags = ["slow", "network"]
                """, StandardCharsets.UTF_8);
        assertThat(Planner.defaultSuiteExcludes(JkBuildParser.parseLocal(toml)))
                .containsExactly("integration", "network", "slow");
    }

    @Test
    void skipKindsDropsTheMatchingActionsAndWhatReadsTheirOutputs() {
        List<Object> actions = List.of(
                J.obj("id", "a:java:compile", "kind", "java:compile", "inputs", List.of()),
                J.obj(
                        "id",
                        "a:java:compile-test",
                        "kind",
                        "java:compile",
                        "inputs",
                        List.of(J.obj("role", "classpath", "action", "a:java:compile", "output", "classes"))),
                J.obj(
                        "id",
                        "a:java:test",
                        "kind",
                        "java:test",
                        "inputs",
                        List.of(J.obj("role", "classpath", "action", "a:java:compile-test", "output", "test-classes"))),
                J.obj(
                        "id",
                        "a:report",
                        "kind",
                        "java:jar",
                        "inputs",
                        List.of(J.obj("role", "input", "action", "a:java:test", "output", "results"))));
        assertThat(Planner.skipKinds(actions, List.of("java:test")))
                .extracting(PlannerTest::id)
                .containsExactly("a:java:compile", "a:java:compile-test");
        assertThat(Planner.skipKinds(actions, List.of())).isSameAs(actions);
        assertThat(Planner.skipKinds(actions, List.of("*:te*"))).hasSize(2);
        assertThat(Planner.globMatches("java:*", "java:jar")).isTrue();
        assertThat(Planner.globMatches("java:*", "node:jar")).isFalse();
    }

    @SuppressWarnings("unchecked")
    private static String id(Object action) {
        return J.str((Map<String, Object>) action, "id");
    }
}
