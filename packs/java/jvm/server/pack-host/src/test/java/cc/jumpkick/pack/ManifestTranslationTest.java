// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.config.JkBuildParseException;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.ManifestOverlay;
import cc.jumpkick.config.TomlScan;
import cc.jumpkick.model.JkBuild;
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
