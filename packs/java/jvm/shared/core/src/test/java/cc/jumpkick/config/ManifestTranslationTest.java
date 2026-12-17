// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.model.JkBuild;
import cc.jumpkick.run.SourceLocation;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.stream.Stream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.Arguments;
import org.junit.jupiter.params.provider.MethodSource;

class ManifestTranslationTest {

    static Stream<Arguments> cases() {
        return Stream.of(
                Arguments.of("the example", """
                        name = "app"
                        version = "0.1.0"

                        [java]
                        version = 25
                        group = "com.example"

                        [java.dependencies]
                        commons-lang3 = "3.21.0"

                        [java.test-dependencies]
                        junit-jupiter = "6.1.3"
                        """, false, """
                        name = "app"
                        version = "0.1.0"
                        java = 25
                        group = "com.example"
                        [dependencies]
                        commons-lang3 = "3.21.0"
                        [test-dependencies]
                        junit-jupiter = "6.1.3"
                        """),
                // [java.includes] is the pack host's (a composite build): jk's model never sees it.
                Arguments.of("includes stay with the pack host", """
                        name = "app"

                        [java.includes]
                        platform = "../platform"

                        [java.dependencies]
                        lib = "com.example:lib:1.0.0"
                        """, false, """
                        name = "app"
                        [dependencies]
                        lib = "com.example:lib:1.0.0"
                        """),
                // Keys merge in the order the document's tables first appear: [java] (opened by
                // [java.test]) comes before [publish], so its url leads.
                Arguments.of("split tables merge back", """
                        [test]
                        guard-suites = ["test"]
                        [test.suites.it]
                        tags = ["it"]
                        [java.test]
                        jvm-args = ["-ea"]
                        [java.test.suites.it]
                        classes = ["*IT"]
                        [publish]
                        key-file = "k"
                        [java.publish]
                        url = "u"
                        """, false, """
                        [test]
                        guard-suites = ["test"]
                        jvm-args = ["-ea"]
                        [test.suites]
                        [test.suites.it]
                        tags = ["it"]
                        classes = ["*IT"]
                        [publish]
                        url = "u"
                        key-file = "k"
                        """),
                Arguments.of(
                        "workspace, catalog and profiles; members stay members outside a jk workspace",
                        """
                        name = "ws"
                        [workspace]
                        members = ["a", "b"]
                        [workspace.java.dependencies]
                        guava = "33"
                        [profiles.ci]
                        inherits = "base"
                        java.javac = ["-Werror"]
                        """,
                        false,
                        """
                        name = "ws"
                        [workspace]
                        members = ["a", "b"]
                        [workspace.dependencies]
                        guava = "33"
                        [profiles]
                        [profiles.ci]
                        inherits = "base"
                        javac = ["-Werror"]
                        """),
                Arguments.of(
                        "members are jk's modules in a jk workspace",
                        "[workspace]\nmembers = [\"a\"]\n",
                        true,
                        "[workspace]\nmodules = [\"a\"]\n"),
                Arguments.of(
                        "an inherited release",
                        "name = \"m\"\n[java]\nversion = { workspace = true }\n",
                        false,
                        "name = \"m\"\n[java]\nworkspace = true\n"),
                Arguments.of("values of every kind, keys quoted where they must be", """
                        [java]
                        sources = true
                        [java.build-info]
                        when = 1979-05-27T07:32:00Z
                        day = 2026-01-02
                        ratio = 0.5
                        big = inf
                        "a.b" = "x\\ty \\"q\\""
                        list = [1, "two", { three = 3 }]
                        """, false, """
                        sources = true
                        [build-info]
                        when = 1979-05-27T07:32:00Z
                        day = 2026-01-02
                        ratio = 0.5
                        big = inf
                        "a.b" = "x\\ty \\"q\\""
                        list = [1, "two", { three = 3 }]
                        """),
                Arguments.of("empty", "", false, ""));
    }

    @ParameterizedTest(name = "{0}")
    @MethodSource("cases")
    void translates(String name, String in, boolean modules, String want) {
        assertThat(ManifestTranslation.toFlat(in, modules)).isEqualTo(want);
    }

    @Test
    void aKeyInBothHalvesOfASplitTableIsAnError() {
        assertThatThrownBy(() -> ManifestTranslation.toFlat("[test]\nenv = []\n[java.test]\nenv = []\n", false))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("`java.test.env` is also written as `test.env`");
    }

    /**
     * A key [java], [java.test] or [workspace.java] does not take is refused at its line, naming the
     * table, the nearest key it takes and every key it takes: scalars (which jk's model never judged
     * at its top level, so a misspelt one was dropped in silence), arrays and tables alike.
     */
    static Stream<Arguments> unknownKeys() {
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
                        "[java.test]\nworkrs = 2\n",
                        "[java.test] unknown key `workrs` (did you mean `workers`?) — expected one of: workers,",
                        2),
                Arguments.of(
                        "[java.test]\njvm-arg = [\"-ea\"]\n",
                        "[java.test] unknown key `jvm-arg` (did you mean `jvm-args`?)",
                        2),
                Arguments.of(
                        "[java.test.suits.it]\ntags = [\"it\"]\n",
                        "[java.test] unknown key `suits` (did you mean `suites`?)",
                        1),
                Arguments.of(
                        "[workspace.java]\ndependncies = { guava = \"33\" }\n",
                        "[workspace.java] unknown key `dependncies` (did you mean `dependencies`?) — expected one of: dependencies",
                        2),
                Arguments.of(
                        "[workspace.java.catalog]\nguava = \"33\"\n",
                        "[workspace.java] unknown key `catalog` — expected one of: dependencies",
                        1));
    }

    @ParameterizedTest(name = "{0}")
    @MethodSource("unknownKeys")
    void aKeyThePacksTablesDoNotTakeIsRefusedAtItsLine(String text, String message, int line) {
        assertThatThrownBy(() -> ManifestTranslation.toFlat("name = \"app\"\n" + text, false))
                .isInstanceOfSatisfying(JkBuildParseException.class, e -> {
                    assertThat(e.refusal()).startsWith(message);
                    assertThat(e.location())
                            .isNotNull()
                            .extracting(SourceLocation::line)
                            .isEqualTo(line + 1);
                });
    }

    /** What the tables take reads as before, and a declared plugin's table is left to jk's model. */
    @Test
    void theKeysThePacksTablesTakeAreRead() {
        String text = """
                [java]
                version = 25
                group = "g"
                multi-release = true
                [java.jar]
                exclude = ["x"]
                [java.format]
                [java.test]
                jvm-args = ["-ea"]
                [java.publish]
                url = "u"
                [java.protobuf]
                [workspace.java.dependencies]
                guava = "33"
                """;
        assertThat(ManifestTranslation.toFlat(text, false)).contains("java = 25", "[jar]", "[protobuf]");
        assertThat(ManifestTranslation.toFlat(
                        "[java.plugins]\nacme = { group = \"g\", version = \"1\" }\n[java.acme]\nx = 1\n", false))
                .contains("[acme]");
        assertThat(ManifestTranslation.packKeys())
                .contains("jar", "test", "publish", "format", "dependencies", "spring-boot");
    }

    @Test
    void textThatIsNotTomlIsLeftForJksParser() {
        assertThat(ManifestTranslation.toFlat("name = \n", false)).isEqualTo("name = \n");
    }

    @Test
    void jksModelReadsTheTranslationInDependencyOrder(@TempDir Path dir) throws Exception {
        Path toml = dir.resolve("jk.toml");
        String text = "name = \"app\"\nversion = \"1.0\"\n[java]\nversion = 21\ngroup = \"g\"\n"
                + "[java.dependencies]\nzeta = \"org.z:zeta:1\"\nalpha = \"org.a:alpha:1\"\n";
        JkBuild b = JkBuildParser.parseLocal(ManifestTranslation.toFlat(text, false), toml);
        assertThat(b.project().javaRelease()).isEqualTo(21);
        assertThat(b.project().group()).isEqualTo("g");
        assertThat(b.dependencies().byScope().values().iterator().next())
                .extracting(d -> d.library())
                .containsExactly("zeta", "alpha");
    }

    @Test
    void theEnginesLineScannerReadsTheOverlay(@TempDir Path dir) throws Exception {
        Path toml = dir.resolve("jk.toml");
        Files.writeString(toml, "name = \"w\"\n[workspace]\nmembers = [\"a\"]\n");
        String flat = ManifestTranslation.toFlat(Files.readString(toml), true);
        List<String> listed = ManifestOverlay.reading(Map.of(toml, flat), () -> TomlScan.scan(toml, "workspace.modules")
                .stringArray("workspace.modules"));
        assertThat(listed).containsExactly("a");
        assertThat(TomlScan.scan(toml, "workspace.modules").stringArray("workspace.modules"))
                .isEmpty();
    }
}
