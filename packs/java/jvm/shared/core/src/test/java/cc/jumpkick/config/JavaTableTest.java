// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.model.DeclaredSuite;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.run.SourceLocation;
import java.util.Objects;
import java.util.stream.Stream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.Arguments;
import org.junit.jupiter.params.provider.MethodSource;

/** Which tables hold the Java pack's keys, and what each refuses. */
class JavaTableTest {

    private static final String PROJECT = "name = \"app\"\nversion = \"1.0\"\n";

    /** Each half of a split table is read where it is written, and the two make one setting. */
    @Test
    void theHalvesOfASplitTableAreReadTogether() {
        JkBuild b = JkBuildParser.parse(PROJECT + """
                [test]
                workers = 2
                [test.suites.it]
                tags = ["it"]
                [java]
                group = "g"
                [java.test]
                jvm-args = ["-ea"]
                [java.test.suites.it]
                classes = ["*IT"]
                [publish]
                sbom = true
                [java.publish]
                url = "https://example.com/u"
                """);
        assertThat(b.build().testWorkers()).isEqualTo(2);
        assertThat(b.build().testJvm().jvmArgs()).containsExactly("-ea");
        DeclaredSuite it = Objects.requireNonNull(b.build().testSuites().get("it"));
        assertThat(it.tags()).containsExactly("it");
        assertThat(it.classes()).containsExactly("*IT");
        assertThat(Objects.requireNonNull(b.publish()).url()).isEqualTo("https://example.com/u");
        assertThat(Objects.requireNonNull(b.publish()).sbom()).isTrue();
    }

    @Test
    void aProfilesJvmSettingsAreInItsJavaTable() {
        JkBuild b = JkBuildParser.parse(PROJECT + """
                java.group = "g"
                [profiles.ci]
                env = { A = "b" }
                java.javac = ["-Werror"]
                """);
        assertThat(b.profiles().resolve("ci").javacArgs()).containsExactly("-Werror");
    }

    /** [java.includes] is the pack host's (a composite build): the model takes it and reads nothing of it. */
    @Test
    void includesAreLeftToThePackHost() {
        JkBuild b =
                JkBuildParser.parse(PROJECT + "[java]\ngroup = \"g\"\n[java.includes]\nplatform = \"../platform\"\n");
        assertThat(b.project().name()).isEqualTo("app");
    }

    @Test
    void dependenciesKeepTheirOrder() {
        JkBuild b = JkBuildParser.parse(PROJECT + "[java]\nversion = 21\ngroup = \"g\"\n"
                + "[java.dependencies]\nzeta = \"org.z:zeta:1\"\nalpha = \"org.a:alpha:1\"\n");
        assertThat(b.project().javaRelease()).isEqualTo(21);
        assertThat(b.dependencies().byScope().values().iterator().next())
                .extracting(d -> d.library())
                .containsExactly("zeta", "alpha");
    }

    /** A key no table takes, or the wrong one, is refused at its line with the nearest place for it. */
    static Stream<Arguments> refused() {
        return Stream.of(
                Arguments.of("[java]\ngruop = \"g\"\n", "[java] unknown key `gruop` (did you mean `group`?)", 2),
                Arguments.of(
                        "[java]\ncatalog = \"libs.toml\"\n",
                        "[java] unknown key `catalog` — expected one of: version, group,",
                        2),
                Arguments.of(
                        "[java]\nsourcs = [\"src\"]\n", "[java] unknown key `sourcs` (did you mean `sources`?)", 2),
                Arguments.of(
                        "[java.aplication]\nmain = \"M\"\n",
                        "[java] unknown key `aplication` (did you mean `application`?)",
                        1),
                Arguments.of(
                        "[[java.variant]]\nname = \"v\"\n",
                        "[java] unknown key `variant` (did you mean `variants`?)",
                        1),
                Arguments.of(
                        "[java]\ngroup = \"g\"\n[java.test]\nworkrs = 2\n",
                        "[java.test] unknown key `workrs` (did you mean `workers` under [test]?)",
                        4),
                Arguments.of(
                        "[java]\ngroup = \"g\"\n[java.test]\nworkers = 2\n",
                        "[java.test] unknown key `workers`; write it under [test]",
                        4),
                Arguments.of(
                        "[java]\ngroup = \"g\"\n[test]\njvm-args = [\"-ea\"]\n",
                        "[test] unknown key `jvm-args`; write it under [java.test]",
                        4),
                Arguments.of(
                        "[java]\ngroup = \"g\"\n[java.test]\njvm-arg = [\"-ea\"]\n",
                        "[java.test] unknown key `jvm-arg` (did you mean `jvm-args`?)",
                        4),
                Arguments.of(
                        "[java]\ngroup = \"g\"\n[java.test.suits.it]\nclasses = [\"*IT\"]\n",
                        "[java.test] unknown key `suits` (did you mean `suites`?)",
                        3),
                Arguments.of(
                        "[workspace.java]\ndependncies = { guava = \"33\" }\n",
                        "[workspace.java] unknown key `dependncies` (did you mean `dependencies`?) — expected one of: dependencies",
                        2),
                Arguments.of(
                        "[workspace.java.catalog]\nguava = \"33\"\n",
                        "[workspace.java] unknown key `catalog` — expected one of: dependencies",
                        1),
                Arguments.of("group = \"g\"\n", "unknown top-level key `group` — did you mean [java.group]?", 1),
                Arguments.of(
                        "[dependencies]\nguava = \"33\"\n",
                        "unknown top-level key `dependencies` — did you mean [java.dependencies]?",
                        1),
                Arguments.of(
                        "[java]\ngroup = \"g\"\n[workspace]\nmodules = [\"a\"]\n",
                        "[workspace] unknown key `modules`",
                        4),
                Arguments.of(
                        "[java.dependencies]\nlib = { git = \"https://example.com/l.git\", tag = \"v1\", submodules = true }\n",
                        "java.dependencies.lib unknown key `submodules`",
                        2),
                Arguments.of(
                        "[java]\ngroup = \"g\"\n[profiles.ci.java]\njvm-arg = [\"-ea\"]\n",
                        "[profiles.ci.java] unknown key `jvm-arg` (did you mean `jvm-args`?)",
                        4),
                Arguments.of("java = 25\n", "`java` must be a table", 1));
    }

    @ParameterizedTest(name = "{0}")
    @MethodSource("refused")
    void aKeyInTheWrongPlaceIsRefusedAtItsLine(String text, String message, int line) {
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + text))
                .isInstanceOfSatisfying(JkBuildParseException.class, e -> {
                    assertThat(e.refusal()).startsWith(message);
                    assertThat(e.location())
                            .isNotNull()
                            .extracting(SourceLocation::line)
                            .isEqualTo(line + 2);
                });
    }

    @Test
    void theKeysNameEveryTableThePackTakes() {
        assertThat(JavaTable.keys())
                .contains("version", "jar", "test", "publish", "format", "dependencies", "spring-boot", "protobuf");
    }
}
