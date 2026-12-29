// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static java.util.Objects.requireNonNull;
import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.tuple;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.JkBuildRenderer;
import cc.jumpkick.compat.ManagedOverride;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import cc.jumpkick.testing.LoopbackHttp;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.junit.jupiter.api.io.TempDir;

/**
 * What a POM inherits is imported: parents flattened, managed versions applied, BOM imports
 * inlined, properties interpolated. The parent chain is served from a loopback repository, so
 * nothing here reaches the network.
 */
class PomInheritanceImportTest {

    @RegisterExtension
    final LoopbackHttp http = new LoopbackHttp();

    /**
     * A child of a Spring-Boot-shaped chain (starter-parent → dependencies → build, with a BOM
     * imported half-way up) imports with every version resolved and no placeholder left.
     */
    @Test
    void starter_parent_chain_resolves_every_version_offline(@TempDir Path tempDir) throws Exception {
        serveChain();
        Path pom = tempDir.resolve("pom.xml");
        Files.writeString(pom, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <parent>
                    <groupId>org.demo</groupId>
                    <artifactId>demo-starter-parent</artifactId>
                    <version>1.0</version>
                    <relativePath/>
                  </parent>
                  <groupId>com.ex</groupId>
                  <artifactId>app</artifactId>
                  <version>0.1.0</version>
                  <properties>
                    <start-class>com.ex.App</start-class>
                  </properties>
                  <dependencies>
                    <dependency>
                      <groupId>com.google.guava</groupId>
                      <artifactId>guava</artifactId>
                    </dependency>
                    <dependency>
                      <groupId>com.fasterxml.jackson.core</groupId>
                      <artifactId>jackson-databind</artifactId>
                    </dependency>
                    <dependency>
                      <groupId>org.junit.jupiter</groupId>
                      <artifactId>junit-jupiter</artifactId>
                    </dependency>
                  </dependencies>
                </project>
                """);

        PomImporter.Result result = TestImporters.over(tempDir, http.base()).importFrom(pom);
        JkBuild build = result.jkBuild();
        String rendered = JkBuildRenderer.render(build);

        assertThat(rendered).doesNotContain("${").doesNotContain("unresolved");
        assertThat(build.project().java())
                .as("maven.compiler.release=${java.version} from the top parent")
                .isEqualTo(17);
        assertThat(build.applicationOpt()).map(JkBuild.Application::main).contains("com.ex.App");
        assertThat(versions(build.dependencies().of(Scope.MAIN)))
                .as("versions the parent chain supplies stay the platform's; an inherited declaration keeps its own")
                .containsExactly(
                        "com.google.guava:guava=managed",
                        "com.fasterxml.jackson.core:jackson-databind=managed",
                        "org.slf4j:slf4j-api=2.0.16");
        assertThat(versions(build.dependencies().of(Scope.TEST)))
                .as("managed scope applies too, not only the version")
                .containsExactly("org.junit.jupiter:junit-jupiter=managed");
        assertThat(versions(build.dependencies().of(Scope.PLATFORM)))
                .as("the published parent carries the whole inherited dependencyManagement")
                .containsExactly("org.demo:demo-starter-parent=1.0");
        assertThat(rendered)
                .as("a catalog name is the word, any other handle the bare coordinate")
                .contains("guava = \"managed\"\n")
                .contains("jackson2-databind = \"managed\"\n")
                .contains("junit-jupiter = \"managed\"\n");

        List<String> messages = result.report().issues().stream()
                .map(ImportReport.Issue::message)
                .toList();
        assertThat(result.report().hasErrors()).isFalse();
        assertThat(messages)
                .contains(
                        "versions for com.google.guava:guava, org.junit.jupiter:junit-jupiter managed by parent"
                                + " org.demo:demo-dependencies:1.0",
                        "versions for com.fasterxml.jackson.core:jackson-databind managed by parent"
                                + " org.demo:demo-build:1.0",
                        "dependencies org.slf4j:slf4j-api inherited from parent org.demo:demo-starter-parent:1.0")
                .anyMatch(
                        m -> m.startsWith(
                                "<dependencyManagement> from parent org.demo:demo-starter-parent:1.0 written as [java.platform-dependencies]"))
                .noneMatch(m -> m.contains("mvn help:effective-pom"))
                .noneMatch(m -> m.contains("pin was dropped"));
        assertThat(messages)
                .as("a parent's inactive profile is not this POM's to port")
                .noneMatch(m -> m.contains("profile native"));
    }

    /** dependencyManagement declared three parents up pins the version of a versionless dependency. */
    @Test
    void three_level_parent_chain_pins_from_the_top(@TempDir Path tempDir) throws Exception {
        http.serve(TestImporters.pomPath("org.ex", "top", "1"), """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>org.ex</groupId>
                  <artifactId>top</artifactId>
                  <version>1</version>
                  <packaging>pom</packaging>
                  <properties><commons.version>3.17.0</commons.version></properties>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>org.apache.commons</groupId>
                        <artifactId>commons-lang3</artifactId>
                        <version>${commons.version}</version>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);
        http.serve(TestImporters.pomPath("org.ex", "middle", "1"), """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <parent><groupId>org.ex</groupId><artifactId>top</artifactId><version>1</version></parent>
                  <artifactId>middle</artifactId>
                  <packaging>pom</packaging>
                </project>
                """);
        http.serve(TestImporters.pomPath("org.ex", "bottom", "1"), """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <parent><groupId>org.ex</groupId><artifactId>middle</artifactId><version>1</version></parent>
                  <artifactId>bottom</artifactId>
                  <packaging>pom</packaging>
                </project>
                """);
        byte[] child = """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <parent><groupId>org.ex</groupId><artifactId>bottom</artifactId><version>1</version></parent>
                  <artifactId>leaf</artifactId>
                  <dependencies>
                    <dependency>
                      <groupId>org.apache.commons</groupId>
                      <artifactId>commons-lang3</artifactId>
                    </dependency>
                  </dependencies>
                </project>
                """.getBytes(StandardCharsets.UTF_8);

        PomImporter.Result result = TestImporters.over(tempDir, http.base()).importFromBytes(child);
        assertThat(result.jkBuild().project().group()).isEqualTo("org.ex");
        assertThat(result.jkBuild().project().version()).isEqualTo("1");
        assertThat(versions(result.jkBuild().dependencies().of(Scope.MAIN)))
                .as("the parent chain is the [platform] entry, so it keeps the version")
                .containsExactly("org.apache.commons:commons-lang3=managed");
        assertThat(versions(result.jkBuild().dependencies().of(Scope.PLATFORM))).containsExactly("org.ex:bottom=1");
        assertThat(result.report().issues())
                .extracting(ImportReport.Issue::message)
                .contains("versions for org.apache.commons:commons-lang3 managed by parent org.ex:top:1");
    }

    /**
     * A BOM import whose version is a property the effective model left as written (the parent
     * that would value it is unresolvable) is a Tier-3 row naming the property, and no
     * {@code [java.platform-dependencies]} row asks a repository for the version {@code unresolved}.
     */
    @Test
    void bom_import_with_an_unresolved_version_property_is_an_error_row_not_a_platform_pin(@TempDir Path tempDir)
            throws Exception {
        Path pom = tempDir.resolve("pom.xml");
        Files.writeString(pom, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <parent>
                    <groupId>org.nowhere</groupId>
                    <artifactId>gone</artifactId>
                    <version>9</version>
                  </parent>
                  <artifactId>orphan</artifactId>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>io.netty</groupId>
                        <artifactId>netty-bom</artifactId>
                        <version>${netty.version}</version>
                        <type>pom</type>
                        <scope>import</scope>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                  <dependencies>
                    <dependency>
                      <groupId>org.slf4j</groupId>
                      <artifactId>slf4j-api</artifactId>
                      <version>2.0.16</version>
                    </dependency>
                  </dependencies>
                </project>
                """);

        PomImporter.Result result = TestImporters.offline(tempDir).importFrom(pom);
        assertThat(result.jkBuild().dependencies().of(Scope.PLATFORM)).isEmpty();
        assertThat(JkBuildRenderer.render(result.jkBuild())).doesNotContain("unresolved");
        assertThat(result.report().issues())
                .filteredOn(i -> i.severity() == ImportReport.Severity.ERROR)
                .extracting(ImportReport.Issue::message)
                .anyMatch(m -> m.contains("io.netty:netty-bom") && m.contains("netty.version"));
    }

    /**
     * A published parent that declares a repository whose URL is a property nothing values (a
     * snapshot repository behind {@code ${snapshots.url}}) still hands its managed versions down:
     * Maven keeps such a repository until a fetch from it, so it is no reason to refuse the parent.
     */
    @Test
    void a_parents_repository_with_a_placeholder_url_does_not_stop_inheritance(@TempDir Path tempDir) throws Exception {
        http.serve(TestImporters.pomPath("org.ex", "top", "1"), """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>org.ex</groupId>
                  <artifactId>top</artifactId>
                  <version>1</version>
                  <packaging>pom</packaging>
                  <repositories>
                    <repository>
                      <id>snapshots</id>
                      <url>${snapshots.url}</url>
                      <releases><enabled>false</enabled></releases>
                    </repository>
                  </repositories>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>org.apache.commons</groupId>
                        <artifactId>commons-lang3</artifactId>
                        <version>3.17.0</version>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);
        byte[] child = """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <parent><groupId>org.ex</groupId><artifactId>top</artifactId><version>1</version></parent>
                  <artifactId>leaf</artifactId>
                  <dependencies>
                    <dependency>
                      <groupId>org.apache.commons</groupId>
                      <artifactId>commons-lang3</artifactId>
                    </dependency>
                  </dependencies>
                </project>
                """.getBytes(StandardCharsets.UTF_8);

        PomImporter.Result result = TestImporters.over(tempDir, http.base()).importFromBytes(child);

        assertThat(result.report().hasErrors())
                .as(String.join("\n", messages(result)))
                .isFalse();
        assertThat(versions(result.jkBuild().dependencies().of(Scope.MAIN)))
                .containsExactly("org.apache.commons:commons-lang3=managed");
    }

    /**
     * A version a BOM this POM imports supplies is the BOM's to keep: the dependency is written
     * without one. A version this POM's own {@code dependencyManagement} supplies is written, because
     * that entry is not carried once a dependency uses it.
     */
    @Test
    void a_version_an_imported_bom_supplies_is_written_managed_and_an_inline_one_pinned(@TempDir Path tempDir)
            throws Exception {
        http.serve(TestImporters.pomPath("org.ex", "bom", "1"), """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>org.ex</groupId>
                  <artifactId>bom</artifactId>
                  <version>1</version>
                  <packaging>pom</packaging>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>com.google.guava</groupId>
                        <artifactId>guava</artifactId>
                        <version>33.4.0-jre</version>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);
        byte[] child = """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>org.ex</groupId>
                  <artifactId>leaf</artifactId>
                  <version>1</version>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>org.ex</groupId>
                        <artifactId>bom</artifactId>
                        <version>1</version>
                        <type>pom</type>
                        <scope>import</scope>
                      </dependency>
                      <dependency>
                        <groupId>org.apache.commons</groupId>
                        <artifactId>commons-lang3</artifactId>
                        <version>3.17.0</version>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                  <dependencies>
                    <dependency>
                      <groupId>com.google.guava</groupId>
                      <artifactId>guava</artifactId>
                    </dependency>
                    <dependency>
                      <groupId>org.apache.commons</groupId>
                      <artifactId>commons-lang3</artifactId>
                    </dependency>
                    <dependency>
                      <groupId>org.slf4j</groupId>
                      <artifactId>slf4j-api</artifactId>
                      <version>2.0.16</version>
                    </dependency>
                  </dependencies>
                </project>
                """.getBytes(StandardCharsets.UTF_8);

        PomImporter.Result result = TestImporters.over(tempDir, http.base()).importFromBytes(child);
        JkBuild build = result.jkBuild();

        assertThat(result.report().hasErrors())
                .as(String.join("\n", messages(result)))
                .isFalse();
        assertThat(versions(build.dependencies().of(Scope.PLATFORM))).containsExactly("org.ex:bom=1");
        assertThat(versions(build.dependencies().of(Scope.MAIN)))
                .containsExactly(
                        "com.google.guava:guava=managed",
                        "org.apache.commons:commons-lang3=3.17.0",
                        "org.slf4j:slf4j-api=2.0.16");
        assertThat(build.dependencies().of(Scope.MANAGED))
                .as("an inline pin a declared dependency uses is not a [java.managed-dependencies] row")
                .isEmpty();
        String rendered = JkBuildRenderer.render(build);
        assertThat(rendered).contains("guava = \"managed\"\n").contains("commons-lang3 = \"3.17.0\"\n");
        assertThat(JkBuildParser.parse(rendered).dependencies().of(Scope.MAIN))
                .filteredOn(d -> d.module().equals("com.google.guava:guava"))
                .singleElement()
                .satisfies(d -> assertThat(d.isPlatformManaged()).isTrue());
    }

    /**
     * A parent read off the disk through {@code relativePath} is in no repository, so a version its
     * {@code dependencyManagement} supplies is written as the effective POM resolved it: nothing a
     * lock can read would supply it.
     */
    @Test
    void a_version_a_relative_path_parent_supplies_stays_written(@TempDir Path tempDir) throws Exception {
        Path parent = Files.createDirectories(tempDir.resolve("parent"));
        Files.writeString(parent.resolve("pom.xml"), """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>org.ex</groupId>
                  <artifactId>parent</artifactId>
                  <version>1</version>
                  <packaging>pom</packaging>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>org.apache.commons</groupId>
                        <artifactId>commons-lang3</artifactId>
                        <version>3.17.0</version>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);
        Path child = Files.createDirectories(tempDir.resolve("child"));
        Path pom = child.resolve("pom.xml");
        Files.writeString(pom, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <parent>
                    <groupId>org.ex</groupId><artifactId>parent</artifactId><version>1</version>
                    <relativePath>../parent/pom.xml</relativePath>
                  </parent>
                  <artifactId>child</artifactId>
                  <dependencies>
                    <dependency>
                      <groupId>org.apache.commons</groupId>
                      <artifactId>commons-lang3</artifactId>
                    </dependency>
                  </dependencies>
                </project>
                """);

        PomImporter.Result result = TestImporters.offline(tempDir).importFrom(pom);

        assertThat(versions(result.jkBuild().dependencies().of(Scope.MAIN)))
                .containsExactly("org.apache.commons:commons-lang3=3.17.0");
    }

    /**
     * That parent is no {@code [java.platform-dependencies]} row either: no repository serves its POM,
     * so a lock could not read the row. Its managed versions reach the module through the versions
     * written on the declared dependencies, and a pin of its table nothing declared uses is a
     * {@code [java.managed-dependencies]} row of the module's own, as a reactor parent's is.
     */
    @Test
    void a_relative_path_parent_is_no_platform_row(@TempDir Path tempDir) throws Exception {
        Path parent = Files.createDirectories(tempDir.resolve("parent"));
        Files.writeString(parent.resolve("pom.xml"), """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>org.ex</groupId>
                  <artifactId>parent</artifactId>
                  <version>1</version>
                  <packaging>pom</packaging>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>org.apache.commons</groupId>
                        <artifactId>commons-lang3</artifactId>
                        <version>3.17.0</version>
                      </dependency>
                      <dependency>
                        <groupId>org.jspecify</groupId>
                        <artifactId>jspecify</artifactId>
                        <version>1.0.0</version>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);
        Path child = Files.createDirectories(tempDir.resolve("child"));
        Path pom = child.resolve("pom.xml");
        Files.writeString(pom, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <parent>
                    <groupId>org.ex</groupId><artifactId>parent</artifactId><version>1</version>
                    <relativePath>../parent/pom.xml</relativePath>
                  </parent>
                  <artifactId>child</artifactId>
                  <dependencies>
                    <dependency>
                      <groupId>org.apache.commons</groupId>
                      <artifactId>commons-lang3</artifactId>
                    </dependency>
                  </dependencies>
                </project>
                """);

        PomImporter.Result result = TestImporters.offline(tempDir).importFrom(pom);

        assertThat(result.jkBuild().dependencies().of(Scope.PLATFORM))
                .as("a POM no repository serves is no platform row")
                .isEmpty();
        assertThat(versions(result.jkBuild().dependencies().of(Scope.MAIN)))
                .containsExactly("org.apache.commons:commons-lang3=3.17.0");
        assertThat(versions(result.jkBuild().dependencies().of(Scope.MANAGED)))
                .containsExactly("org.jspecify:jspecify=1.0.0");
        assertThat(result.report().issues())
                .extracting(ImportReport.Issue::message)
                .noneMatch(m -> m.contains("written as [java.platform-dependencies]"));
    }

    /** A parent no repository has is a Tier-3 row; the POM's own declarations still import. */
    @Test
    void missing_parent_is_an_error_row_not_a_crash(@TempDir Path tempDir) throws Exception {
        Path pom = tempDir.resolve("pom.xml");
        Files.writeString(pom, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <parent>
                    <groupId>org.nowhere</groupId>
                    <artifactId>gone</artifactId>
                    <version>9</version>
                  </parent>
                  <artifactId>orphan</artifactId>
                  <dependencies>
                    <dependency>
                      <groupId>com.google.guava</groupId>
                      <artifactId>guava</artifactId>
                    </dependency>
                    <dependency>
                      <groupId>org.slf4j</groupId>
                      <artifactId>slf4j-api</artifactId>
                      <version>2.0.16</version>
                    </dependency>
                  </dependencies>
                </project>
                """);

        PomImporter.Result result = TestImporters.offline(tempDir).importFrom(pom);
        assertThat(result.jkBuild().project().group()).isEqualTo("org.nowhere");
        assertThat(result.jkBuild().project().version()).isEqualTo("9");
        assertThat(versions(result.jkBuild().dependencies().of(Scope.MAIN)))
                .containsExactly("org.slf4j:slf4j-api=2.0.16");
        assertThat(result.report().issues())
                .filteredOn(i -> i.severity() == ImportReport.Severity.ERROR)
                .extracting(ImportReport.Issue::message)
                .anyMatch(m -> m.startsWith("parent org.nowhere:gone:9 not resolved ("))
                .anyMatch(m -> m.startsWith("com.google.guava:guava: no version in the POM"));
        JkBuildParser.parse(JkBuildRenderer.render(result.jkBuild()));
        assertThat(result.report().renderMarkdown("pom.xml")).contains("## Tier 3 — not imported");
    }

    /**
     * Inside a reactor the root answers a module's {@code <parent>} even when {@code <relativePath/>}
     * is empty (which sends Maven to the network): the root's dependencyManagement pins the module's
     * versions and no repository is asked.
     */
    @Test
    void reactor_parent_resolves_from_the_sibling_pom(@TempDir Path root) throws Exception {
        Files.writeString(root.resolve("pom.xml"), """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>parent</artifactId>
                  <version>1.0.0</version>
                  <packaging>pom</packaging>
                  <modules><module>app</module></modules>
                  <properties><guava.version>33.4.0-jre</guava.version></properties>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>com.google.guava</groupId>
                        <artifactId>guava</artifactId>
                        <version>${guava.version}</version>
                      </dependency>
                      <dependency>
                        <groupId>org.slf4j</groupId>
                        <artifactId>slf4j-api</artifactId>
                        <version>2.0.16</version>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);
        Files.createDirectories(root.resolve("app"));
        Files.writeString(root.resolve("app/pom.xml"), """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <parent>
                    <groupId>com.ex</groupId>
                    <artifactId>parent</artifactId>
                    <version>1.0.0</version>
                    <relativePath/>
                  </parent>
                  <artifactId>app</artifactId>
                  <dependencies>
                    <dependency>
                      <groupId>com.google.guava</groupId>
                      <artifactId>guava</artifactId>
                    </dependency>
                  </dependencies>
                </project>
                """);

        PomImporter.WorkspaceImportResult result = TestImporters.offline(root).importWorkspace(root.resolve("pom.xml"));
        JkBuild app = requireNonNull(result.modules().get("app"));
        assertThat(app.dependencies().of(Scope.MAIN))
                .as("the sibling parent's version is the workspace's")
                .singleElement()
                .satisfies(d -> assertThat(d.isWorkspace()).isTrue());
        assertThat(requireNonNull(result.root().workspace()).dependencies().get("guava"))
                .extracting(
                        ws -> ws.module() + "=" + requireNonNull(ws.version()).raw())
                .isEqualTo("com.google.guava:guava=33.4.0-jre");
        assertThat(app.dependencies().of(Scope.PLATFORM))
                .as("a sibling is not a published BOM")
                .isEmpty();
        assertThat(result.report().hasErrors()).isFalse();
        assertThat(result.report().issues())
                .extracting(ImportReport.Issue::message)
                .contains("app: versions for com.google.guava:guava managed by workspace parent com.ex:parent:1.0.0")
                .contains("parent dependencyManagement: 1 unused pin moved to the root's [java.managed-dependencies]"
                        + " (org.slf4j:slf4j-api)");
        assertThat(result.root().dependencies().of(Scope.MANAGED))
                .as("the sibling parent's pin governs every member's transitives from the root")
                .extracting(d -> d.module() + "=" + d.version().raw())
                .containsExactly("org.slf4j:slf4j-api=2.0.16");
    }

    /**
     * Maven inherits {@code <description>}, but a published parent's describes the framework: the
     * module imports with none, and its own still wins over the parent's.
     */
    @Test
    void a_published_parents_description_is_not_the_modules(@TempDir Path tempDir) throws Exception {
        http.serve(TestImporters.pomPath("org.fw", "fw-parent", "1"), """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>org.fw</groupId>
                  <artifactId>fw-parent</artifactId>
                  <version>1</version>
                  <packaging>pom</packaging>
                  <description>Parent pom for framework applications</description>
                </project>
                """);
        String child = """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <parent>
                    <groupId>org.fw</groupId>
                    <artifactId>fw-parent</artifactId>
                    <version>1</version>
                    <relativePath/>
                  </parent>
                  <groupId>com.ex</groupId>
                  <artifactId>app</artifactId>
                  <version>0.1.0</version>
                  %s
                </project>
                """;
        Path inherits = Files.createDirectories(tempDir.resolve("inherits")).resolve("pom.xml");
        Files.writeString(inherits, child.formatted(""));
        Path declares = Files.createDirectories(tempDir.resolve("declares")).resolve("pom.xml");
        Files.writeString(declares, child.formatted("<description>The quickstart service</description>"));

        JkBuild bare =
                TestImporters.over(tempDir, http.base()).importFrom(inherits).jkBuild();
        assertThat(bare.project().description()).isNull();
        assertThat(JkBuildRenderer.render(bare)).doesNotContain("description");
        JkBuild own =
                TestImporters.over(tempDir, http.base()).importFrom(declares).jkBuild();
        assertThat(own.project().description()).isEqualTo("The quickstart service");
    }

    /** A reactor parent is the same project, so its {@code <description>} reaches a member that declares none. */
    @Test
    void a_reactor_parents_description_reaches_the_member(@TempDir Path root) throws Exception {
        Files.writeString(root.resolve("pom.xml"), """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>parent</artifactId>
                  <version>1.0.0</version>
                  <packaging>pom</packaging>
                  <description>The shop backend</description>
                  <modules><module>app</module></modules>
                </project>
                """);
        Files.createDirectories(root.resolve("app"));
        Files.writeString(root.resolve("app/pom.xml"), """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <parent>
                    <groupId>com.ex</groupId>
                    <artifactId>parent</artifactId>
                    <version>1.0.0</version>
                  </parent>
                  <artifactId>app</artifactId>
                </project>
                """);

        PomImporter.WorkspaceImportResult result = TestImporters.offline(root).importWorkspace(root.resolve("pom.xml"));
        assertThat(requireNonNull(result.modules().get("app")).project().description())
                .isEqualTo("The shop backend");
    }

    /**
     * A member whose versions come from two managers — a published parent chain and a BOM leaf of
     * the reactor — is written with each version where the lock finds it: the published chain's as
     * {@code managed}, since its {@code [java.platform-dependencies]} row carries the whole inherited
     * table; the reactor BOM's as the version the effective POM resolved, since a reactor BOM
     * leaves {@code [platform]} and nothing the lock reads would supply it.
     */
    @Test
    void a_version_a_reactor_bom_leaf_supplies_is_pinned_beside_one_a_published_parent_manages(@TempDir Path root)
            throws Exception {
        JkBuild app = importAppUnder(root, reactorBom("bom", ""));

        assertThat(versions(app.dependencies().of(Scope.PLATFORM)))
                .as("the published parent's row stays; the reactor BOM's row leaves")
                .containsExactly("org.demo:demo-starter-parent=1.0");
        assertThat(versions(app.dependencies().of(Scope.MAIN)))
                .as("the published chain's version is the platform's; the reactor BOM's is written; an inherited"
                        + " declaration keeps its own")
                .containsExactly(
                        "com.google.guava:guava=managed",
                        "org.apache.commons:commons-lang3=3.17.0",
                        "org.slf4j:slf4j-api=2.0.16");
    }

    /**
     * The same when the reactor's BOM is a pom-packaged sibling with a build of its own — a module
     * the workspace builds, whose {@code [platform]} row leaves all the same.
     */
    @Test
    void a_version_a_pom_packaged_sibling_supplies_is_pinned_beside_one_a_published_parent_manages(@TempDir Path root)
            throws Exception {
        JkBuild app = importAppUnder(root, reactorBom("bom", """
                  <build>
                    <plugins>
                      <plugin>
                        <groupId>org.codehaus.mojo</groupId>
                        <artifactId>flatten-maven-plugin</artifactId>
                        <version>1.6.0</version>
                      </plugin>
                    </plugins>
                  </build>
                """));

        assertThat(versions(app.dependencies().of(Scope.PLATFORM))).containsExactly("org.demo:demo-starter-parent=1.0");
        assertThat(versions(app.dependencies().of(Scope.MAIN)))
                .containsExactly(
                        "com.google.guava:guava=managed",
                        "org.apache.commons:commons-lang3=3.17.0",
                        "org.slf4j:slf4j-api=2.0.16");
    }

    /**
     * A reactor under the served starter-parent chain with two modules: {@code bom}, written as
     * {@code bomXml}, and {@code app}, which imports it and declares guava (the chain manages it)
     * and commons-lang3 (the reactor BOM does) without versions. Returns the imported {@code app}.
     */
    private JkBuild importAppUnder(Path root, String bomXml) throws Exception {
        serveChain();
        Files.writeString(root.resolve("pom.xml"), """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <parent>
                    <groupId>org.demo</groupId>
                    <artifactId>demo-starter-parent</artifactId>
                    <version>1.0</version>
                    <relativePath/>
                  </parent>
                  <groupId>com.ex</groupId>
                  <artifactId>parent</artifactId>
                  <version>1.0.0</version>
                  <packaging>pom</packaging>
                  <modules><module>bom</module><module>app</module></modules>
                </project>
                """);
        Files.createDirectories(root.resolve("bom"));
        Files.writeString(root.resolve("bom/pom.xml"), bomXml);
        Files.createDirectories(root.resolve("app"));
        Files.writeString(root.resolve("app/pom.xml"), """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <parent>
                    <groupId>com.ex</groupId>
                    <artifactId>parent</artifactId>
                    <version>1.0.0</version>
                  </parent>
                  <artifactId>app</artifactId>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>com.ex</groupId><artifactId>bom</artifactId><version>1.0.0</version>
                        <type>pom</type><scope>import</scope>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                  <dependencies>
                    <dependency>
                      <groupId>com.google.guava</groupId>
                      <artifactId>guava</artifactId>
                    </dependency>
                    <dependency>
                      <groupId>org.apache.commons</groupId>
                      <artifactId>commons-lang3</artifactId>
                    </dependency>
                  </dependencies>
                </project>
                """);

        PomImporter.WorkspaceImportResult result =
                TestImporters.over(root, http.base()).importWorkspace(root.resolve("pom.xml"));
        assertThat(result.report().hasErrors())
                .as(String.join(
                        "\n",
                        result.report().issues().stream()
                                .map(ImportReport.Issue::message)
                                .toList()))
                .isFalse();
        return requireNonNull(result.modules().get("app"));
    }

    /** A pom-packaged reactor module managing commons-lang3; {@code extra} is a build section or nothing. */
    private static String reactorBom(String artifactId, String extra) {
        return """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <parent>
                    <groupId>com.ex</groupId>
                    <artifactId>parent</artifactId>
                    <version>1.0.0</version>
                  </parent>
                  <artifactId>%s</artifactId>
                  <packaging>pom</packaging>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>org.apache.commons</groupId><artifactId>commons-lang3</artifactId><version>3.17.0</version>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                %s</project>
                """.formatted(artifactId, extra);
    }

    private void serveChain() throws Exception {
        for (String artifact : List.of("demo-build", "demo-bom", "demo-dependencies", "demo-starter-parent")) {
            http.serve(
                    TestImporters.pomPath("org.demo", artifact, "1.0"),
                    TestImporters.fixture("parent-chain", artifact + "-1.0.pom"));
        }
    }

    private static List<String> messages(PomImporter.Result result) {
        return TestImporters.messages(result);
    }

    /** {@code module=version} per dependency; a platform-managed one reads {@code module=managed}. */
    private static List<String> versions(List<Dependency> deps) {
        return deps.stream()
                .map(d -> d.module() + "="
                        + (d.isPlatformManaged()
                                ? Dependency.MANAGED_KEYWORD
                                : d.version().raw()))
                .toList();
    }

    private static String pom(String artifact, String version, String body) {
        return "<project><modelVersion>4.0.0</modelVersion><groupId>org.ex</groupId><artifactId>" + artifact
                + "</artifactId><version>" + version + "</version><packaging>pom</packaging>" + body + "</project>";
    }

    private static String entry(String artifact, String version, String more) {
        return "<dependency><groupId>org.ex</groupId><artifactId>" + artifact + "</artifactId><version>" + version
                + "</version>" + more + "</dependency>";
    }

    private static String managing(String entries) {
        return "<dependencyManagement><dependencies>" + entries + "</dependencies></dependencyManagement>";
    }

    /**
     * Spring Boot's way to another version of what its parent manages ({@code <tomcat.version>},
     * {@code <jackson-bom.version>}), often past a CVE: the parent as a repository has it does not know the
     * property. A BOM moved up is a platform of its own; one held back, which jk's highest would
     * beat, and a single library are managed versions.
     */
    @Test
    void a_property_that_changes_what_the_parent_manages_is_written(@TempDir Path tempDir) throws Exception {
        String imported = "<type>pom</type><scope>import</scope>";
        http.serve(
                TestImporters.pomPath("org.ex", "boot", "1"),
                pom(
                        "boot",
                        "1",
                        "<properties><tomcat.version>10</tomcat.version><up.version>2</up.version>"
                                + "<down.version>5</down.version><same.version>7</same.version></properties>"
                                + managing(entry(
                                                "tomcat",
                                                "${tomcat.version}",
                                                "<exclusions><exclusion><groupId>org.ex</groupId>"
                                                        + "<artifactId>noise</artifactId></exclusion></exclusions>")
                                        + entry("tomcat-el", "${tomcat.version}", "")
                                        + entry("same", "${same.version}", "")
                                        + entry("up-bom", "${up.version}", imported)
                                        + entry("down-bom", "${down.version}", imported))));
        for (String v : List.of("2", "3")) {
            http.serve(
                    TestImporters.pomPath("org.ex", "up-bom", v),
                    pom("up-bom", v, managing(entry("up-core", v, "") + entry("up-bind", v, ""))));
        }
        for (String v : List.of("4", "5")) {
            http.serve(
                    TestImporters.pomPath("org.ex", "down-bom", v),
                    pom("down-bom", v, managing(entry("down-core", v, ""))));
        }
        String child = """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <parent><groupId>org.ex</groupId><artifactId>boot</artifactId><version>1</version></parent>
                  <artifactId>app</artifactId>
                  <properties><tomcat.version>11</tomcat.version><same.version>7</same.version>%s</properties>
                  <dependencies>
                    <dependency><groupId>org.ex</groupId><artifactId>tomcat</artifactId></dependency>
                  </dependencies>
                  <profiles><profile>
                    <id>held</id><activation><activeByDefault>true</activeByDefault></activation>
                    <properties><down.version>4</down.version></properties>
                  </profile></profiles>
                </project>
                """;

        PomImporter.Result moved = TestImporters.over(tempDir, http.base())
                .importFromBytes(child.formatted("<up.version>3</up.version>").getBytes(StandardCharsets.UTF_8));
        assertThat(versions(moved.jkBuild().dependencies().of(Scope.MAIN))).containsExactly("org.ex:tomcat=managed");
        assertThat(versions(moved.jkBuild().dependencies().of(Scope.PLATFORM)))
                .containsExactly("org.ex:boot=1", "org.ex:up-bom=3");
        assertThat(versions(moved.jkBuild().dependencies().of(Scope.MANAGED)))
                .containsExactly("org.ex:down-core=4", "org.ex:tomcat=11", "org.ex:tomcat-el=11");
        assertThat(moved.jkBuild().dependencies().of(Scope.MANAGED).get(1).exclusions())
                .as("the row takes the parent's entry's place, exclusions and all")
                .containsExactly("org.ex:noise");
        assertThat(moved.overrides())
                .extracting(ManagedOverride::module, ManagedOverride::instead)
                .contains(tuple("org.ex:tomcat", "10"), tuple("org.ex:up-bom", ""));
    }
}
