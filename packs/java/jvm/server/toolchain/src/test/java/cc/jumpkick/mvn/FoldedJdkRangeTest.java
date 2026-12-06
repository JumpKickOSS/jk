// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static java.util.Objects.requireNonNull;
import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.compat.JkBuildRenderer;
import cc.jumpkick.config.ManifestTranslation;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.TestJdkSpec;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A folded {@code <jdk>} profile holds the imported build's tests to its JDK range:
 * commons-text's {@code java-11-21} brings GraalJS 22.3.5, which finds no script engine on JDK 25,
 * where Maven activates {@code java-22-up} instead.
 */
class FoldedJdkRangeTest {

    private static final int OPEN = TestJdkSpec.OPEN;

    private static FoldedJdkRange.Lines lines(int low, int high) {
        return new FoldedJdkRange.Lines(low, high);
    }

    @Test
    void every_jdk_activation_form_maven_defines_reads_as_the_lines_around_the_imports_jdk() {
        // Ranges, inclusive and exclusive, open at either end.
        assertThat(FoldedJdkRange.around("[11,21]", 17)).isEqualTo(lines(11, 21));
        assertThat(FoldedJdkRange.around("[11,22)", 17)).isEqualTo(lines(11, 21));
        assertThat(FoldedJdkRange.around("(,24)", 17)).isEqualTo(lines(1, 23));
        assertThat(FoldedJdkRange.around("[22,)", 25)).isEqualTo(lines(22, OPEN));
        assertThat(FoldedJdkRange.around("[11,2000)", 17))
                .as("a sentinel bound")
                .isEqualTo(lines(11, OPEN));
        assertThat(FoldedJdkRange.around("[22,)", 17)).as("not active on 17").isNull();
        assertThat(FoldedJdkRange.around("[1.8,11)", 9)).isEqualTo(lines(8, 10));
        assertThat(FoldedJdkRange.around("(11,17]", 17)).isEqualTo(lines(11, 17));
        // A union: the range holding the import's JDK.
        assertThat(FoldedJdkRange.around("[1.8,11),[17,)", 17)).isEqualTo(lines(17, OPEN));
        assertThat(FoldedJdkRange.around("[1.8,11),[17,)", 9)).isEqualTo(lines(8, 10));
        assertThat(FoldedJdkRange.around("[1.8,11),[17,)", 14)).isNull();
        // A prefix is its line.
        assertThat(FoldedJdkRange.around("17", 17)).isEqualTo(lines(17, 17));
        assertThat(FoldedJdkRange.around("1.8", 8)).isEqualTo(lines(8, 8));
        assertThat(FoldedJdkRange.around("1.8", 17)).isNull();
        assertThat(FoldedJdkRange.around("21", 17)).isNull();
        // A negation (Maven negates a prefix): every line but that one, on the import's side of it.
        assertThat(FoldedJdkRange.around("!1.8", 17)).isEqualTo(lines(9, OPEN));
        assertThat(FoldedJdkRange.around("!21", 17)).isEqualTo(lines(1, 20));
        assertThat(FoldedJdkRange.around("!17", 17)).isNull();
        // Nothing a JDK reads as.
        assertThat(FoldedJdkRange.around("", 17)).isNull();
        assertThat(FoldedJdkRange.around("latest", 17)).isNull();
    }

    /** commons-text's shape: the profile active on the import's JDK 17 bounds the tests to 17–21. */
    @Test
    void a_folded_jdk_range_profile_holds_the_tests_to_its_range(@TempDir Path tmp) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tmp, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>org.demo</groupId>
                  <artifactId>app</artifactId>
                  <version>1.0.0</version>
                  <properties><maven.compiler.release>8</maven.compiler.release></properties>
                  <dependencies>
                    <dependency>
                      <groupId>org.graalvm.js</groupId>
                      <artifactId>js</artifactId>
                      <version>${graal.version}</version>
                      <scope>test</scope>
                    </dependency>
                  </dependencies>
                  <profiles>
                    <profile>
                      <id>java-11-21</id>
                      <activation><jdk>[11,21]</jdk></activation>
                      <properties><graal.version>22.3.5</graal.version></properties>
                    </profile>
                    <profile>
                      <id>java-22-up</id>
                      <activation><jdk>[22,)</jdk></activation>
                      <properties><graal.version>25.0.1</graal.version></properties>
                    </profile>
                  </profiles>
                </project>
                """);

        JkBuild build = result.jkBuild();
        assertThat(build.build().testJdk()).isEqualTo("17..21");
        String rendered = JkBuildRenderer.render(build);
        assertThat(rendered).contains("[java.test]\njdk = { version = \"17\", through = \"21\", required = true }\n");
        assertThat(ManifestTranslation.parse(rendered).build().testJdk()).isEqualTo("17..21");
        assertThat(TestImporters.messages(result)).anySatisfy(m -> assertThat(m)
                .startsWith("tests held to JDK 17 to 21")
                .contains("profile java-11-21 (jdk [11,21])", "as on JDK 17", "To lift it, delete that line"));
    }

    /** A profile open above whose lower end is at or below the tests' line changes nothing. */
    @Test
    void a_folded_profile_open_above_writes_nothing(@TempDir Path tmp) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tmp, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>org.demo</groupId>
                  <artifactId>app</artifactId>
                  <version>1.0.0</version>
                  <properties><maven.compiler.release>17</maven.compiler.release></properties>
                  <profiles>
                    <profile>
                      <id>java-9-up</id>
                      <activation><jdk>[9,)</jdk></activation>
                      <properties><x>y</x></properties>
                    </profile>
                  </profiles>
                </project>
                """);

        assertThat(result.jkBuild().build().testJdk()).isEmpty();
        assertThat(TestImporters.messages(result)).noneMatch(m -> m.contains("[java.test] jdk"));
    }

    /** Read as on 21 (a .java-version), a {@code [21,)} profile raises the tests' line to 21, softly. */
    @Test
    void a_folded_lower_bound_raises_the_tests_line(@TempDir Path root) throws Exception {
        write(root, ".java-version", "21\n");
        write(root, "pom.xml", """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>org.demo</groupId>
                  <artifactId>app</artifactId>
                  <version>1.0.0</version>
                  <properties><maven.compiler.release>17</maven.compiler.release></properties>
                  <profiles>
                    <profile>
                      <id>java-21-up</id>
                      <activation><jdk>[21,)</jdk></activation>
                      <dependencies><dependency><groupId>org.demo</groupId><artifactId>helper</artifactId><version>1.0</version><scope>test</scope></dependency></dependencies>
                    </profile>
                  </profiles>
                </project>
                """);
        PomImporter.WorkspaceImportResult result = TestImporters.offline(
                        root.resolveSibling(root.getFileName() + "-cache"))
                .importWorkspace(root.resolve("pom.xml"));

        assertThat(result.root().build().testJdk()).isEqualTo("21");
        assertThat(JkBuildRenderer.render(result.root())).contains("[java.test]\njdk = 21\n");
    }

    /** A parent's folded profile holds each module that inherits it, and is named with the parent. */
    @Test
    void an_ancestors_folded_profile_is_named_with_it(@TempDir Path root) throws Exception {
        write(root, "pom.xml", """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>org.demo</groupId>
                  <artifactId>parent</artifactId>
                  <version>1.0.0</version>
                  <packaging>pom</packaging>
                  <properties><maven.compiler.release>11</maven.compiler.release></properties>
                  <modules><module>core</module></modules>
                  <profiles>
                    <profile>
                      <id>pre-24</id>
                      <activation><jdk>(,24)</jdk></activation>
                      <dependencies><dependency><groupId>org.demo</groupId><artifactId>helper</artifactId><version>1.0</version><scope>test</scope></dependency></dependencies>
                    </profile>
                  </profiles>
                </project>
                """);
        write(root, "core/pom.xml", """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <parent>
                    <groupId>org.demo</groupId>
                    <artifactId>parent</artifactId>
                    <version>1.0.0</version>
                  </parent>
                  <artifactId>core</artifactId>
                </project>
                """);
        PomImporter.WorkspaceImportResult result = TestImporters.offline(
                        root.resolveSibling(root.getFileName() + "-cache"))
                .importWorkspace(root.resolve("pom.xml"));

        JkBuild core = requireNonNull(result.modules().get("core"));
        assertThat(core.build().testJdk()).isEqualTo("17..23");
        assertThat(result.report().issues())
                .anySatisfy(i -> assertThat(i.message()).contains("pre-24 (jdk (,24)) of org.demo:parent:1.0.0"));
    }

    /**
     * A folded profile that reaches nothing the tests run on holds them to nothing: commons-parent's
     * {@code [17,20]} sets Checkstyle's version, gson's {@code [,21)} the compiler's arguments.
     */
    @Test
    void a_folded_profile_the_tests_never_see_holds_them_to_nothing(@TempDir Path tmp) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tmp, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>org.demo</groupId>
                  <artifactId>app</artifactId>
                  <version>1.0.0</version>
                  <properties><maven.compiler.release>8</maven.compiler.release></properties>
                  <profiles>
                    <profile>
                      <id>java-17-20</id>
                      <activation><jdk>[17,20]</jdk></activation>
                      <properties><commons.checkstyle.version>12.3.1</commons.checkstyle.version></properties>
                    </profile>
                    <profile>
                      <id>disable-error-prone</id>
                      <activation><jdk>[,21)</jdk></activation>
                      <build><plugins><plugin>
                        <artifactId>maven-compiler-plugin</artifactId>
                        <configuration><compilerArgs><compilerArg>-Xlint:all</compilerArg></compilerArgs></configuration>
                      </plugin></plugins></build>
                    </profile>
                  </profiles>
                </project>
                """);

        assertThat(result.jkBuild().build().testJdk()).isEmpty();
        assertThat(TestImporters.messages(result)).noneMatch(m -> m.contains("tests held to"));
    }

    /** {@code [test] jdk} reads a line softly, and a line or a range as a requirement; a bare range is refused. */
    @Test
    void the_manifest_takes_a_tests_jdk_requirement() {
        assertThat(ManifestTranslation.parse(
                                "name = \"a\"\n[java]\ngroup = \"g\"\nversion = 17\n[java.test]\njdk = 21\n")
                        .build()
                        .testJdk())
                .isEqualTo("21");
        assertThat(ManifestTranslation.parse(
                                "name = \"a\"\n[java]\ngroup = \"g\"\nversion = 17\n[java.test]\njdk = { version = \"21\", required = true }\n")
                        .build()
                        .testJdk())
                .isEqualTo("21..21");
        assertThat(ManifestTranslation.parse(
                                "name = \"a\"\n[java]\ngroup = \"g\"\nversion = 17\n[java.test]\njdk = { version = \"17\", through = \"21\", required = true }\n")
                        .build()
                        .testJdk())
                .isEqualTo("17..21");
        assertThatThrownBy(
                        () -> ManifestTranslation.parse(
                                "name = \"a\"\n[java]\ngroup = \"g\"\nversion = 17\n[java.test]\njdk = { version = \"17\", through = \"21\" }\n"))
                .hasMessageContaining("add required = true");
        assertThatThrownBy(
                        () -> ManifestTranslation.parse(
                                "name = \"a\"\n[java]\ngroup = \"g\"\nversion = 17\n[java.test]\njdk = { version = \"21\", through = \"17\", required = true }\n"))
                .hasMessageContaining("below its version");
        TestJdkSpec range = TestJdkSpec.parse("17..21").orElseThrow();
        assertThat(range.request()).isEqualTo(">=17 <22");
        assertThat(range.admits(17)).isTrue();
        assertThat(range.admits(21)).isTrue();
        assertThat(range.admits(25)).isFalse();
        assertThat(TestJdkSpec.parse("17").orElseThrow().admits(25)).isTrue();
        assertThat(TestJdkSpec.parse("21..21").orElseThrow().toml()).isEqualTo("{ version = \"21\", required = true }");
    }

    private static void write(Path root, String path, String text) throws Exception {
        Path file = root.resolve(path);
        Files.createDirectories(requireNonNull(file.getParent()));
        Files.writeString(file, text);
    }
}
