// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static java.util.Objects.requireNonNull;
import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.tuple;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.JkBuildRenderer;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.assertj.core.api.InstanceOfAssertFactories;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A POM's inline {@code <dependencyManagement>} governs transitive versions after import as it
 * does under Maven: the pins no declared dependency uses are written to {@code
 * [java.managed-dependencies]}, a reactor parent's once on the workspace root, an entry's {@code
 * <exclusions>} ride the row as {@code exclude} whether or not a declared dependency uses its
 * version, and the manifest rendered from the same model reads back with the table.
 */
class PomManagedImportTest {

    @Test
    void inline_pins_nothing_declares_are_written_as_managed_dependencies(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>app</artifactId>
                  <version>0.1.0</version>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>commons-io</groupId>
                        <artifactId>commons-io</artifactId>
                        <version>2.16.1</version>
                      </dependency>
                      <dependency>
                        <groupId>com.google.guava</groupId>
                        <artifactId>guava</artifactId>
                        <version>33.4.0-jre</version>
                      </dependency>
                      <dependency>
                        <groupId>org.yaml</groupId>
                        <artifactId>snakeyaml</artifactId>
                        <exclusions>
                          <exclusion><groupId>org.foo</groupId><artifactId>bar</artifactId></exclusion>
                        </exclusions>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                  <dependencies>
                    <dependency>
                      <groupId>com.google.guava</groupId>
                      <artifactId>guava</artifactId>
                    </dependency>
                  </dependencies>
                </project>
                """);
        JkBuild build = result.jkBuild();

        assertThat(build.dependencies().of(Scope.MAIN))
                .extracting(Dependency::module)
                .containsExactly("com.google.guava:guava");
        assertThat(build.dependencies().of(Scope.MANAGED))
                .as("the pin guava's declaration uses is guava's own; commons-io governs a transitive")
                .extracting(
                        Dependency::library,
                        Dependency::module,
                        d -> d.version().raw(),
                        Dependency::exclusions)
                .containsExactly(
                        tuple("commons-io", "commons-io:commons-io", "2.16.1", List.of()),
                        tuple(
                                "snakeyaml",
                                "org.yaml:snakeyaml",
                                "=" + Dependency.PLATFORM_MANAGED_VERSION,
                                List.of("org.foo:bar")));

        List<String> messages = TestImporters.messages(result);
        assertThat(messages)
                .anySatisfy(m -> assertThat(m)
                        .isEqualTo("dependencyManagement in this POM: 1 unused pin moved to [java.managed-dependencies]"
                                + " (commons-io:commons-io)"))
                .anySatisfy(m -> assertThat(m)
                        .isEqualTo("dependencyManagement in this POM: exclusions on 1 module moved to"
                                + " [java.managed-dependencies] (org.yaml:snakeyaml)"))
                .noneMatch(m -> m.contains("declared dependencies only"));

        String rendered = JkBuildRenderer.render(build);
        assertThat(rendered).contains("[java.managed-dependencies]\ncommons-io = ");
        assertThat(JkBuildParser.parse(rendered).dependencies().of(Scope.MANAGED))
                .as("the rendering reads back")
                .extracting(Dependency::module)
                .containsExactly("commons-io:commons-io", "org.yaml:snakeyaml");
    }

    @Test
    void a_managed_entrys_exclusions_are_written_on_its_row_even_when_a_declaration_uses_the_pin(@TempDir Path tempDir)
            throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>app</artifactId>
                  <version>0.1.0</version>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>org.apache.hadoop</groupId>
                        <artifactId>hadoop-common</artifactId>
                        <version>3.4.1</version>
                        <exclusions>
                          <exclusion><groupId>*</groupId><artifactId>*</artifactId></exclusion>
                        </exclusions>
                      </dependency>
                      <dependency>
                        <groupId>junit</groupId>
                        <artifactId>junit</artifactId>
                        <version>4.13.2</version>
                        <exclusions>
                          <exclusion><groupId>org.hamcrest</groupId><artifactId>*</artifactId></exclusion>
                        </exclusions>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                  <dependencies>
                    <dependency>
                      <groupId>org.apache.hadoop</groupId>
                      <artifactId>hadoop-common</artifactId>
                    </dependency>
                  </dependencies>
                </project>
                """);
        JkBuild build = result.jkBuild();

        assertThat(build.dependencies().of(Scope.MAIN))
                .as("the declaration takes the managed exclusions, as Maven's effective model gives them")
                .extracting(Dependency::module, Dependency::exclusions)
                .containsExactly(tuple("org.apache.hadoop:hadoop-common", List.of("*:*")));
        assertThat(build.dependencies().of(Scope.MANAGED))
                .as("both entries carry exclusions, so both are rows: they prune every edge onto the module")
                .extracting(Dependency::module, d -> d.version().raw(), Dependency::exclusions)
                .containsExactly(
                        tuple("org.apache.hadoop:hadoop-common", "3.4.1", List.of("*:*")),
                        tuple("junit:junit", "4.13.2", List.of("org.hamcrest:*")));
        assertThat(TestImporters.messages(result))
                .anySatisfy(m -> assertThat(m)
                        .isEqualTo("dependencyManagement in this POM: exclusions on 2 modules moved to"
                                + " [java.managed-dependencies] (org.apache.hadoop:hadoop-common, junit:junit)"))
                .noneMatch(m -> m.contains("unused pin"));

        String rendered = JkBuildRenderer.render(build);
        assertThat(rendered)
                .contains(
                        "[java.managed-dependencies]\nhadoop-common = { group = \"org.apache.hadoop\", version = \"3.4.1\","
                                + " exclude = [\"*:*\"] }");
        assertThat(JkBuildParser.parse(rendered).dependencies().of(Scope.MANAGED))
                .extracting(Dependency::module, Dependency::exclusions)
                .containsExactly(
                        tuple("org.apache.hadoop:hadoop-common", List.of("*:*")),
                        tuple("junit:junit", List.of("org.hamcrest:*")));
    }

    @Test
    void a_reactor_parents_pins_are_written_once_on_the_root(@TempDir Path root) throws Exception {
        write(root, "pom.xml", """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>parent</artifactId>
                  <version>1.0</version>
                  <packaging>pom</packaging>
                  <modules><module>core</module><module>app</module></modules>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>commons-io</groupId><artifactId>commons-io</artifactId><version>2.16.1</version>
                      </dependency>
                      <dependency>
                        <groupId>com.ex</groupId><artifactId>core</artifactId><version>1.0</version>
                      </dependency>
                      <dependency>
                        <groupId>org.apache.hadoop</groupId><artifactId>hadoop-common</artifactId><version>3.4.1</version>
                        <exclusions><exclusion><groupId>*</groupId><artifactId>*</artifactId></exclusion></exclusions>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);
        write(root, "core/pom.xml", leaf("core", """
                <dependencies>
                  <dependency><groupId>org.apache.hadoop</groupId><artifactId>hadoop-common</artifactId></dependency>
                </dependencies>
                """));
        write(root, "app/pom.xml", leaf("app", """
                <dependencyManagement>
                  <dependencies>
                    <dependency>
                      <groupId>org.yaml</groupId><artifactId>snakeyaml</artifactId><version>2.3</version>
                    </dependency>
                  </dependencies>
                </dependencyManagement>
                """));

        PomImporter.WorkspaceImportResult result = TestImporters.offline(root).importWorkspace(root.resolve("pom.xml"));

        assertThat(result.report().hasErrors()).isFalse();
        assertThat(result.root().dependencies().of(Scope.MANAGED))
                .as("the parent's pin, once; the pin on the sibling `core` is the workspace's to supply; the"
                        + " entry `core` declares is a row for its exclusions")
                .extracting(Dependency::module, d -> d.version().raw(), Dependency::exclusions)
                .containsExactly(
                        tuple("commons-io:commons-io", "2.16.1", List.of()),
                        tuple("org.apache.hadoop:hadoop-common", "3.4.1", List.of("*:*")));
        assertThat(requireNonNull(result.modules().get("core")).dependencies().of(Scope.MANAGED))
                .isEmpty();
        assertThat(requireNonNull(result.modules().get("app")).dependencies().of(Scope.MANAGED))
                .as("a leaf's own table stays on the leaf")
                .extracting(Dependency::module)
                .containsExactly("org.yaml:snakeyaml");
        assertThat(JkBuildRenderer.render(result.root())).contains("[java.managed-dependencies]");
        List<String> rows = result.report().issues().stream()
                .map(ImportReport.Issue::message)
                .filter(m -> m.contains("[java.managed-dependencies]"))
                .toList();
        assertThat(rows)
                .as("the parent's pins are one row at the root; a leaf's own table is the leaf's row")
                .satisfiesExactlyInAnyOrder(
                        m -> assertThat(m)
                                .isEqualTo("parent dependencyManagement: 1 unused pin moved to the root's"
                                        + " [java.managed-dependencies] (commons-io:commons-io)"),
                        m -> assertThat(m)
                                .isEqualTo("parent dependencyManagement: exclusions on 1 module moved to the root's"
                                        + " [java.managed-dependencies] (org.apache.hadoop:hadoop-common)"),
                        m -> assertThat(m).startsWith("app: dependencyManagement in this POM: 1 unused pin"));
    }

    /**
     * A module's own {@code <version>} is that member's pin, and the version a reactor parent's
     * {@code <dependencyManagement>} supplies is the workspace's: the module that inherits it reads
     * it as {@code commons-io.workspace = true} from the root's {@code [workspace.java.dependencies]},
     * and the root's {@code [java.managed-dependencies]} carries it for the members that reach the module
     * without declaring it, as Maven's inherited management governs their transitives.
     */
    @Test
    void a_modules_own_version_is_its_pin_and_the_parents_managed_version_the_workspaces(@TempDir Path root)
            throws Exception {
        write(root, "pom.xml", """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>parent</artifactId>
                  <version>1.0</version>
                  <packaging>pom</packaging>
                  <modules><module>core</module><module>app</module><module>lib</module></modules>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>commons-io</groupId><artifactId>commons-io</artifactId><version>2.16.1</version>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);
        write(root, "core/pom.xml", leaf("core", """
                <dependencies>
                  <dependency><groupId>commons-io</groupId><artifactId>commons-io</artifactId></dependency>
                </dependencies>
                """));
        write(root, "app/pom.xml", leaf("app", """
                <dependencies>
                  <dependency>
                    <groupId>commons-io</groupId><artifactId>commons-io</artifactId><version>2.18.0</version>
                  </dependency>
                </dependencies>
                """));
        write(root, "lib/pom.xml", leaf("lib", ""));

        PomImporter.WorkspaceImportResult result = TestImporters.offline(root).importWorkspace(root.resolve("pom.xml"));

        assertThat(result.report().hasErrors()).isFalse();
        assertThat(requireNonNull(result.modules().get("core")).dependencies().of(Scope.MAIN))
                .singleElement()
                .satisfies(d -> assertThat(d.isWorkspace()).isTrue())
                .extracting(Dependency::library)
                .isEqualTo("commons-io");
        assertThat(requireNonNull(result.root().workspace()).dependencies()).hasEntrySatisfying("commons-io", ws -> {
            assertThat(ws.module()).isEqualTo("commons-io:commons-io");
            assertThat(requireNonNull(ws.version()).raw()).isEqualTo("2.16.1");
        });
        String rendered = JkBuildRenderer.render(result.root());
        assertThat(rendered).contains("[workspace.java.dependencies]\ncommons-io = \"commons-io:commons-io:2.16.1\"\n");
        assertThat(JkBuildParser.parse(rendered).workspace())
                .extracting(w -> requireNonNull(w).dependencies().keySet())
                .asInstanceOf(InstanceOfAssertFactories.collection(String.class))
                .containsExactly("commons-io");
        assertThat(JkBuildRenderer.render(requireNonNull(result.modules().get("core"))))
                .contains("commons-io.workspace = true");
        assertThat(requireNonNull(result.modules().get("app")).dependencies().of(Scope.MAIN))
                .extracting(Dependency::module, d -> d.version().raw())
                .containsExactly(tuple("commons-io:commons-io", "2.18.0"));
        assertThat(requireNonNull(result.modules().get("lib")).dependencies().of(Scope.MAIN))
                .isEmpty();
        assertThat(result.root().dependencies().of(Scope.MANAGED))
                .extracting(Dependency::module, d -> d.version().raw())
                .containsExactly(tuple("commons-io:commons-io", "2.16.1"));
    }

    private static String leaf(String artifactId, String extra) {
        return """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <parent>
                    <groupId>com.ex</groupId><artifactId>parent</artifactId><version>1.0</version>
                  </parent>
                  <artifactId>%s</artifactId>
                  %s
                </project>
                """.formatted(artifactId, extra);
    }

    private static void write(Path root, String rel, String xml) throws Exception {
        Path file = root.resolve(rel);
        Files.createDirectories(requireNonNull(file.getParent()));
        Files.writeString(file, xml);
    }

    @Test
    void a_declaration_with_exclusions_of_its_own_beside_managed_ones_is_a_row(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>app</artifactId>
                  <version>0.1.0</version>
                  <dependencyManagement><dependencies><dependency>
                    <groupId>org.foo</groupId><artifactId>lib</artifactId><version>1</version>
                    <exclusions>
                      <exclusion><groupId>org.foo</groupId><artifactId>managed</artifactId></exclusion>
                    </exclusions>
                  </dependency></dependencies></dependencyManagement>
                  <dependencies><dependency>
                    <groupId>org.foo</groupId><artifactId>lib</artifactId>
                    <exclusions>
                      <exclusion><groupId>org.foo</groupId><artifactId>own</artifactId></exclusion>
                    </exclusions>
                  </dependency></dependencies>
                </project>
                """);

        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.startsWith("org.foo:lib excludes org.foo:managed by its managed entry too"));
    }
}
