// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.http.Http;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.testing.LoopbackHttp;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.util.List;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.function.Consumer;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.RepeatedTest;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.junit.jupiter.api.io.TempDir;

class EffectivePomBuilderTest {

    /**
     * {@code concurrent()} because the default executor runs handlers on the single dispatch
     * thread, so a held response blocks every other request — the concurrent-walker tests below
     * could never get two fetches in flight and silently fell back to serial fetching.
     */
    @RegisterExtension
    final LoopbackHttp http = new LoopbackHttp().concurrent();

    /** When set, invoked with the request path before a registered POM is served (may block). */
    private volatile @Nullable Consumer<String> beforeServe;

    @BeforeEach
    void start() {
        EffectivePomBuilder.clearProcessCache();
        http.beforeServe(path -> {
            Consumer<String> gate = beforeServe;
            if (gate != null) gate.accept(path);
        });
    }

    @Test
    void inherits_group_and_version_from_parent(@TempDir Path tempDir) throws Exception {
        registerPom("org.example", "parent", "1.0", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>parent</artifactId>
                  <version>1.0</version>
                  <packaging>pom</packaging>
                </project>
                """);
        registerPom("org.example", "child", "1.0", """
                <project>
                  <parent>
                    <groupId>org.example</groupId>
                    <artifactId>parent</artifactId>
                    <version>1.0</version>
                  </parent>
                  <artifactId>child</artifactId>
                </project>
                """);

        EffectivePomBuilder builder = newBuilder(tempDir);
        EffectivePom pom = builder.build(Coordinate.of("org.example", "child", "1.0"));
        assertThat(pom.groupId()).isEqualTo("org.example");
        assertThat(pom.version()).isEqualTo("1.0");
    }

    @Test
    void merges_properties_with_child_winning(@TempDir Path tempDir) throws Exception {
        registerPom("org.example", "parent", "1.0", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>parent</artifactId>
                  <version>1.0</version>
                  <properties>
                    <spring.version>6.0.0</spring.version>
                    <jackson.version>2.18.0</jackson.version>
                  </properties>
                </project>
                """);
        registerPom("org.example", "child", "1.0", """
                <project>
                  <parent>
                    <groupId>org.example</groupId>
                    <artifactId>parent</artifactId>
                    <version>1.0</version>
                  </parent>
                  <artifactId>child</artifactId>
                  <packaging>pom</packaging>
                  <properties>
                    <spring.version>6.1.0</spring.version>
                  </properties>
                </project>
                """);

        EffectivePom pom = newBuilder(tempDir).build(Coordinate.of("org.example", "child", "1.0"));
        assertThat(pom.properties()).containsEntry("spring.version", "6.1.0");
        assertThat(pom.properties()).containsEntry("jackson.version", "2.18.0");
    }

    @Test
    void jar_packaging_retains_only_its_own_properties(@TempDir Path tempDir) throws Exception {
        // The flattened ancestor map is only consumed when a POM serves as parent/BOM
        // (packaging=pom); retaining it on every jar GAV multiplied parent maps across the
        // process memo. Substitution into dep fields happens before the trim.
        registerPom("org.example", "parent", "1.0", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>parent</artifactId>
                  <version>1.0</version>
                  <packaging>pom</packaging>
                  <properties>
                    <spring.version>6.0.0</spring.version>
                  </properties>
                </project>
                """);
        registerPom("org.example", "child", "1.0", """
                <project>
                  <parent>
                    <groupId>org.example</groupId>
                    <artifactId>parent</artifactId>
                    <version>1.0</version>
                  </parent>
                  <artifactId>child</artifactId>
                  <properties>
                    <own.flag>yes</own.flag>
                  </properties>
                  <dependencies>
                    <dependency>
                      <groupId>org.springframework</groupId>
                      <artifactId>spring-core</artifactId>
                      <version>${spring.version}</version>
                    </dependency>
                  </dependencies>
                </project>
                """);

        EffectivePom pom = newBuilder(tempDir).build(Coordinate.of("org.example", "child", "1.0"));
        assertThat(pom.properties()).containsEntry("own.flag", "yes");
        assertThat(pom.properties()).containsEntry("project.artifactId", "child");
        assertThat(pom.properties()).doesNotContainKey("spring.version");
        assertThat(pom.dependencies())
                .as("substitution ran against the full ancestor map before the trim")
                .extracting(Pom.Dep::version)
                .containsExactly("6.0.0");
    }

    @Test
    void fills_dep_version_from_dependency_management(@TempDir Path tempDir) throws Exception {
        registerPom("org.example", "child", "1.0", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>child</artifactId>
                  <version>1.0</version>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>com.fasterxml.jackson.core</groupId>
                        <artifactId>jackson-databind</artifactId>
                        <version>2.18.2</version>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                  <dependencies>
                    <dependency>
                      <groupId>com.fasterxml.jackson.core</groupId>
                      <artifactId>jackson-databind</artifactId>
                    </dependency>
                  </dependencies>
                </project>
                """);

        EffectivePom pom = newBuilder(tempDir).build(Coordinate.of("org.example", "child", "1.0"));
        assertThat(pom.dependencies())
                .singleElement()
                .satisfies(d -> assertThat(d.version()).isEqualTo("2.18.2"));
    }

    @Test
    void inherits_scope_from_dependency_management_not_just_version(@TempDir Path tempDir) throws Exception {
        // A dep declared with neither version NOR scope must inherit both from
        // dependencyManagement — Maven semantics. This is what keeps a
        // test-scoped managed dep (e.g. google-java-format's guava-testlib) off
        // the compile classpath instead of leaking as the default compile scope.
        registerPom("org.example", "child", "1.0", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>child</artifactId>
                  <version>1.0</version>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>com.google.guava</groupId>
                        <artifactId>guava-testlib</artifactId>
                        <version>32.1.3-jre</version>
                        <scope>test</scope>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                  <dependencies>
                    <dependency>
                      <groupId>com.google.guava</groupId>
                      <artifactId>guava-testlib</artifactId>
                    </dependency>
                  </dependencies>
                </project>
                """);

        EffectivePom pom = newBuilder(tempDir).build(Coordinate.of("org.example", "child", "1.0"));
        assertThat(pom.dependencies()).singleElement().satisfies(d -> {
            assertThat(d.version()).isEqualTo("32.1.3-jre");
            assertThat(d.scope()).isEqualTo("test"); // not null/compile
        });
    }

    @Test
    void expands_bom_import_into_managed_deps(@TempDir Path tempDir) throws Exception {
        registerPom("com.fasterxml.jackson", "jackson-bom", "2.18.2", """
                <project>
                  <groupId>com.fasterxml.jackson</groupId>
                  <artifactId>jackson-bom</artifactId>
                  <version>2.18.2</version>
                  <packaging>pom</packaging>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>com.fasterxml.jackson.core</groupId>
                        <artifactId>jackson-databind</artifactId>
                        <version>2.18.2</version>
                      </dependency>
                      <dependency>
                        <groupId>com.fasterxml.jackson.core</groupId>
                        <artifactId>jackson-core</artifactId>
                        <version>2.18.2</version>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);
        // packaging=pom: managed lists are retained drops them on jar packaging).
        registerPom("org.example", "child", "1.0", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>child</artifactId>
                  <version>1.0</version>
                  <packaging>pom</packaging>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>com.fasterxml.jackson</groupId>
                        <artifactId>jackson-bom</artifactId>
                        <version>2.18.2</version>
                        <type>pom</type>
                        <scope>import</scope>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);

        EffectivePom pom = newBuilder(tempDir).build(Coordinate.of("org.example", "child", "1.0"));
        assertThat(pom.managedDependencies())
                .extracting(Pom.Dep::module)
                .containsExactlyInAnyOrder(
                        "com.fasterxml.jackson.core:jackson-databind", "com.fasterxml.jackson.core:jackson-core");
    }

    /** Sentinel's core, imported as a BOM: what it manages is its parent's, at the version it says itself. */
    @Test
    void a_library_imported_as_a_bom_manages_what_it_inherits(@TempDir Path tempDir) throws Exception {
        registerPom("org.example", "parent", "1.0", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>parent</artifactId>
                  <version>1.0</version>
                  <packaging>pom</packaging>
                  <properties><guava.version>32.0.0-jre</guava.version></properties>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>com.google.guava</groupId>
                        <artifactId>guava</artifactId>
                        <version>${guava.version}</version>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);
        registerPom("org.example", "core", "1.0", """
                <project>
                  <parent>
                    <groupId>org.example</groupId>
                    <artifactId>parent</artifactId>
                    <version>1.0</version>
                  </parent>
                  <artifactId>core</artifactId>
                  <properties><guava.version>33.0.0-jre</guava.version></properties>
                </project>
                """);
        registerPom("org.example", "app", "1.0", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>app</artifactId>
                  <version>1.0</version>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>org.example</groupId>
                        <artifactId>core</artifactId>
                        <version>1.0</version>
                        <type>pom</type>
                        <scope>import</scope>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                  <dependencies>
                    <dependency><groupId>com.google.guava</groupId><artifactId>guava</artifactId></dependency>
                  </dependencies>
                </project>
                """);

        EffectivePomBuilder builder = newBuilder(tempDir);
        assertThat(builder.build(Coordinate.of("org.example", "app", "1.0")).dependencies())
                .singleElement()
                .satisfies(dep -> assertThat(dep.version()).isEqualTo("33.0.0-jre"));
        assertThat(builder.bom(Coordinate.of("org.example", "core", "1.0")).managedDependencies())
                .extracting(Pom.Dep::version)
                .containsExactly("33.0.0-jre");
        assertThat(builder.build(Coordinate.of("org.example", "core", "1.0")).managedDependencies())
                .as("a library on a class path holds nothing of its parent's table")
                .isEmpty();
    }

    /** The AWS SDK's bom-internal: no {@code <packaging>}, and imported all the same. */
    @Test
    void a_bom_that_leaves_its_packaging_out_manages_what_imports_it(@TempDir Path tempDir) throws Exception {
        registerPom("org.example", "bom-internal", "1.0", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>bom-internal</artifactId>
                  <version>1.0</version>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>org.apache.httpcomponents</groupId>
                        <artifactId>httpclient</artifactId>
                        <version>4.5.13</version>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);
        registerPom("org.example", "apache-client", "1.0", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>apache-client</artifactId>
                  <version>1.0</version>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>org.example</groupId>
                        <artifactId>bom-internal</artifactId>
                        <version>1.0</version>
                        <type>pom</type>
                        <scope>import</scope>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                  <dependencies>
                    <dependency>
                      <groupId>org.apache.httpcomponents</groupId>
                      <artifactId>httpclient</artifactId>
                    </dependency>
                  </dependencies>
                </project>
                """);

        EffectivePom pom = newBuilder(tempDir).build(Coordinate.of("org.example", "apache-client", "1.0"));
        assertThat(pom.dependencies())
                .singleElement()
                .satisfies(dep -> assertThat(dep.version()).isEqualTo("4.5.13"));
    }

    @Test
    void own_dependency_management_entry_beats_a_later_bom_import(@TempDir Path tempDir) throws Exception {
        // Maven fills imported entries only where the POM (or its parents) declared nothing, so the
        // POM's own 2.22 wins over the 2.21 the imported BOM carries even though the import is
        // declared after it.
        registerPom("tools.jackson", "jackson-bom", "3.1.6", """
                <project>
                  <groupId>tools.jackson</groupId>
                  <artifactId>jackson-bom</artifactId>
                  <version>3.1.6</version>
                  <packaging>pom</packaging>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>com.fasterxml.jackson.core</groupId>
                        <artifactId>jackson-annotations</artifactId>
                        <version>2.21</version>
                      </dependency>
                      <dependency>
                        <groupId>tools.jackson.core</groupId>
                        <artifactId>jackson-core</artifactId>
                        <version>3.1.6</version>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);
        registerPom("org.example", "platform", "1.0", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>platform</artifactId>
                  <version>1.0</version>
                  <packaging>pom</packaging>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>com.fasterxml.jackson.core</groupId>
                        <artifactId>jackson-annotations</artifactId>
                        <version>2.22</version>
                      </dependency>
                      <dependency>
                        <groupId>tools.jackson</groupId>
                        <artifactId>jackson-bom</artifactId>
                        <version>3.1.6</version>
                        <type>pom</type>
                        <scope>import</scope>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);

        EffectivePom pom = newBuilder(tempDir).build(Coordinate.of("org.example", "platform", "1.0"));
        assertThat(managedVersion(pom, "com.fasterxml.jackson.core:jackson-annotations"))
                .isEqualTo("2.22");
        assertThat(managedVersion(pom, "tools.jackson.core:jackson-core")).isEqualTo("3.1.6");
    }

    @Test
    void first_bom_import_wins_over_a_later_import_of_the_same_module(@TempDir Path tempDir) throws Exception {
        registerPom("org.example", "bom-a", "1.0", bomManaging("bom-a", "com.foo", "widget", "1.0"));
        registerPom("org.example", "bom-b", "1.0", bomManaging("bom-b", "com.foo", "widget", "2.0"));
        registerPom("org.example", "platform", "1.0", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>platform</artifactId>
                  <version>1.0</version>
                  <packaging>pom</packaging>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>org.example</groupId><artifactId>bom-a</artifactId><version>1.0</version>
                        <type>pom</type><scope>import</scope>
                      </dependency>
                      <dependency>
                        <groupId>org.example</groupId><artifactId>bom-b</artifactId><version>1.0</version>
                        <type>pom</type><scope>import</scope>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);

        EffectivePom pom = newBuilder(tempDir).build(Coordinate.of("org.example", "platform", "1.0"));
        assertThat(managedVersion(pom, "com.foo:widget")).isEqualTo("1.0");
    }

    @Test
    void parent_dependency_management_entry_beats_the_child_bom_import(@TempDir Path tempDir) throws Exception {
        // Imports are expanded after inheritance, so an entry inherited from the parent is a
        // declaration the import must not override.
        registerPom("org.example", "the-bom", "1.0", bomManaging("the-bom", "com.foo", "widget", "2.0"));
        registerPom("org.example", "parent", "1.0", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>parent</artifactId>
                  <version>1.0</version>
                  <packaging>pom</packaging>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>com.foo</groupId><artifactId>widget</artifactId><version>1.0</version>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);
        registerPom("org.example", "child", "1.0", """
                <project>
                  <parent>
                    <groupId>org.example</groupId><artifactId>parent</artifactId><version>1.0</version>
                  </parent>
                  <artifactId>child</artifactId>
                  <packaging>pom</packaging>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>org.example</groupId><artifactId>the-bom</artifactId><version>1.0</version>
                        <type>pom</type><scope>import</scope>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);

        EffectivePom pom = newBuilder(tempDir).build(Coordinate.of("org.example", "child", "1.0"));
        assertThat(managedVersion(pom, "com.foo:widget")).isEqualTo("1.0");
    }

    @Test
    void child_bom_import_beats_the_import_the_parent_made(@TempDir Path tempDir) throws Exception {
        // Both are imports; the child's own import is expanded first, so it wins.
        registerPom("org.example", "old-bom", "1.0", bomManaging("old-bom", "com.foo", "widget", "1.0"));
        registerPom("org.example", "new-bom", "1.0", bomManaging("new-bom", "com.foo", "widget", "2.0"));
        registerPom("org.example", "parent", "1.0", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>parent</artifactId>
                  <version>1.0</version>
                  <packaging>pom</packaging>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>org.example</groupId><artifactId>old-bom</artifactId><version>1.0</version>
                        <type>pom</type><scope>import</scope>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);
        registerPom("org.example", "child", "1.0", """
                <project>
                  <parent>
                    <groupId>org.example</groupId><artifactId>parent</artifactId><version>1.0</version>
                  </parent>
                  <artifactId>child</artifactId>
                  <packaging>pom</packaging>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>org.example</groupId><artifactId>new-bom</artifactId><version>1.0</version>
                        <type>pom</type><scope>import</scope>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);

        EffectivePom pom = newBuilder(tempDir).build(Coordinate.of("org.example", "child", "1.0"));
        assertThat(managedVersion(pom, "com.foo:widget")).isEqualTo("2.0");
    }

    private static String managedVersion(EffectivePom pom, String module) {
        return pom.managedDependencies().stream()
                .filter(d -> d.module().equals(module))
                .map(Pom.Dep::version)
                .findFirst()
                .orElseThrow(() -> new AssertionError(module + " is not managed by " + pom.artifactId()));
    }

    private static String bomManaging(String artifact, String group, String managed, String version) {
        return """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>%s</artifactId>
                  <version>1.0</version>
                  <packaging>pom</packaging>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>%s</groupId><artifactId>%s</artifactId><version>%s</version>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """.formatted(artifact, group, managed, version);
    }

    @Test
    void substitutes_chained_property_refs_across_parent(@TempDir Path tempDir) throws Exception {
        registerPom("org.example", "parent", "1.0", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>parent</artifactId>
                  <version>1.0</version>
                  <properties>
                    <jdk>${java.target}</jdk>
                    <java.target>21</java.target>
                  </properties>
                </project>
                """);
        registerPom("org.example", "child", "1.0", """
                <project>
                  <parent>
                    <groupId>org.example</groupId>
                    <artifactId>parent</artifactId>
                    <version>1.0</version>
                  </parent>
                  <artifactId>child</artifactId>
                  <packaging>pom</packaging>
                </project>
                """);

        EffectivePom pom = newBuilder(tempDir).build(Coordinate.of("org.example", "child", "1.0"));
        assertThat(pom.properties()).containsEntry("jdk", "${java.target}");
        // Substitution applies to dep fields, not the properties map itself
        // the resolver only ever reads substituted dep coordinates.
    }

    @Test
    void later_dependency_management_entry_overrides_earlier(@TempDir Path tempDir) throws Exception {
        // Two direct entries for one module in the same POM: the later declaration wins.
        registerPom("org.example", "child", "1.0", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>child</artifactId>
                  <version>1.0</version>
                  <packaging>pom</packaging>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>org.example</groupId>
                        <artifactId>widget</artifactId>
                        <version>1.0</version>
                      </dependency>
                      <dependency>
                        <groupId>org.example</groupId>
                        <artifactId>widget</artifactId>
                        <version>2.0</version>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);

        EffectivePom pom = newBuilder(tempDir).build(Coordinate.of("org.example", "child", "1.0"));
        assertThat(pom.managedDependencies())
                .filteredOn(d -> d.module().equals("org.example:widget"))
                .singleElement()
                .satisfies(d -> assertThat(d.version()).isEqualTo("2.0"));
    }

    @Test
    void jar_packaging_drops_retained_managed_after_apply(@TempDir Path tempDir) throws Exception {
        registerPom("org.example", "parent", "1.0", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>parent</artifactId>
                  <version>1.0</version>
                  <packaging>pom</packaging>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>org.example</groupId>
                        <artifactId>widget</artifactId>
                        <version>1.5</version>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);
        registerPom("org.example", "app", "1.0", """
                <project>
                  <parent>
                    <groupId>org.example</groupId>
                    <artifactId>parent</artifactId>
                    <version>1.0</version>
                  </parent>
                  <artifactId>app</artifactId>
                  <dependencies>
                    <dependency>
                      <groupId>org.example</groupId>
                      <artifactId>widget</artifactId>
                    </dependency>
                  </dependencies>
                </project>
                """);
        EffectivePom pom = newBuilder(tempDir).build(Coordinate.of("org.example", "app", "1.0"));
        assertThat(pom.managedDependencies()).isEmpty();
        assertThat(pom.dependencies())
                .singleElement()
                .satisfies(d -> assertThat(d.version()).isEqualTo("1.5"));
    }

    @Test
    void detects_parent_cycle(@TempDir Path tempDir) {
        registerPom("org.example", "a", "1.0", """
                <project>
                  <parent>
                    <groupId>org.example</groupId>
                    <artifactId>b</artifactId>
                    <version>1.0</version>
                  </parent>
                  <artifactId>a</artifactId>
                </project>
                """);
        registerPom("org.example", "b", "1.0", """
                <project>
                  <parent>
                    <groupId>org.example</groupId>
                    <artifactId>a</artifactId>
                    <version>1.0</version>
                  </parent>
                  <artifactId>b</artifactId>
                </project>
                """);

        assertThatThrownBy(() -> newBuilder(tempDir).build(Coordinate.of("org.example", "a", "1.0")))
                .isInstanceOf(PomParseException.class)
                .hasMessageContaining("cycle");
    }

    /**
     * Liveness bound for the two cycle walks. A healthy run fails in milliseconds, so this is never
     * approached — it exists only so a genuine stall ends the test instead of hanging the suite. It
     * is deliberately far larger than any plausible scheduling delay, because it must never be the
     * thing that decides whether the test passes.
     */
    private static final int LIVENESS_SECONDS = 120;

    /**
     * Wait for {@code f} to fail, keeping "the cycle was not detected" and "this machine was busy"
     * apart.
     *
     * <p>The deadline is a <em>liveness</em> check and says so when it fires; the correctness
     * claim — that the failure is a {@code PomParseException} naming a cycle — is asserted by the
     * caller on the exception this returns.
     */
    private static ExecutionException awaitFailure(Future<EffectivePom> f) throws InterruptedException {
        try {
            EffectivePom completed = f.get(LIVENESS_SECONDS, TimeUnit.SECONDS);
            throw new AssertionError("the walk completed instead of failing on the cycle: " + completed.groupId() + ":"
                    + completed.artifactId() + ":" + completed.version());
        } catch (TimeoutException stalled) {
            throw new AssertionError(
                    "LIVENESS, not correctness: the walk neither completed nor failed within "
                            + LIVENESS_SECONDS + "s, so it stalled (or this machine was saturated)."
                            + " Cycle detection was never reached, and is asserted separately on the"
                            + " exception this call never got to return.",
                    stalled);
        } catch (ExecutionException failed) {
            return failed;
        }
    }

    @Test
    void concurrent_walkers_on_a_parent_cycle_fail_loudly_instead_of_deadlocking(@TempDir Path tempDir)
            throws Exception {
        // a's parent is b and b's parent is a. Two concurrent builders each claim one half of the
        // cycle in the IN_FLIGHT map, then cross-join the other's flight — before  both
        // parked forever. The waits-for check must degrade one (or both) to an in-line walk whose
        // visiting set throws the loud cycle diagnostic, which then propagates to the joiner too.
        registerPom("org.example", "a", "1.0", """
                <project>
                  <parent>
                    <groupId>org.example</groupId>
                    <artifactId>b</artifactId>
                    <version>1.0</version>
                  </parent>
                  <artifactId>a</artifactId>
                </project>
                """);
        registerPom("org.example", "b", "1.0", """
                <project>
                  <parent>
                    <groupId>org.example</groupId>
                    <artifactId>a</artifactId>
                    <version>1.0</version>
                  </parent>
                  <artifactId>b</artifactId>
                </project>
                """);

        // Hold each top-level POM response until BOTH walkers have their first fetch in flight —
        // by then each owns its own IN_FLIGHT entry, so the cross-join is guaranteed.
        CountDownLatch bothFetching = new CountDownLatch(2);
        AtomicBoolean bothWereFetching = new AtomicBoolean(true);
        beforeServe = path -> {
            bothFetching.countDown();
            try {
                if (!bothFetching.await(20, TimeUnit.SECONDS)) bothWereFetching.set(false);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
        };

        Cas cas = new Cas(tempDir.resolve("cache"));
        MavenRepo repo = new MavenRepo("local", http.base(), new Http(), cas);
        EffectivePomBuilder builder1 = new EffectivePomBuilder(repo);
        EffectivePomBuilder builder2 = new EffectivePomBuilder(repo);
        ExecutorService pool = Executors.newFixedThreadPool(2);
        try {
            long start = System.nanoTime();
            Future<EffectivePom> fa = pool.submit(() -> builder1.build(Coordinate.of("org.example", "a", "1.0")));
            Future<EffectivePom> fb = pool.submit(() -> builder2.build(Coordinate.of("org.example", "b", "1.0")));
            for (Future<EffectivePom> f : List.of(fa, fb)) {
                assertThat(awaitFailure(f))
                        .cause()
                        .isInstanceOf(PomParseException.class)
                        .hasMessageContaining("cycle");
            }
            assertThat(bothWereFetching)
                    .as("the cross-join needs both walkers holding their own IN_FLIGHT entry")
                    .isTrue();
            assertThat(TimeUnit.NANOSECONDS.toSeconds(System.nanoTime() - start))
                    .as("both walks ended on cycle detection, not on the 30 s join-fallback bound")
                    .isLessThan(10);
        } finally {
            beforeServe = null;
            pool.shutdownNow();
        }
    }

    /**
     * Repeated because which walker sees the cross-join first is a scheduling race, and each
     * outcome must end on detection, not on the join-fallback bound: a run that takes anywhere
     * near {@code JOIN_FALLBACK_MS} means a wait the waits-for graph could not see.
     */
    @RepeatedTest(12)
    void bom_import_join_cycle_fails_loudly_instead_of_stalling(@TempDir Path tempDir) throws Exception {
        // builder1 walks `a`, whose TWO bom imports (x, y) expand on pool workers via
        // futures builder1 then joins; builder2 walks `x` directly, and x's parent is `a`. The
        // waits-for graph could not see builder1's future joins, so builder2 parked for the full
        // join-fallback bound instead of detecting the loop and degrading to the in-line walk
        // whose visiting set throws the loud cycle diagnostic. Both sides must fail fast.
        registerPom("org.example", "a", "1.0", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>a</artifactId>
                  <version>1.0</version>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>org.example</groupId>
                        <artifactId>x</artifactId>
                        <version>1.0</version>
                        <type>pom</type>
                        <scope>import</scope>
                      </dependency>
                      <dependency>
                        <groupId>org.example</groupId>
                        <artifactId>y</artifactId>
                        <version>1.0</version>
                        <type>pom</type>
                        <scope>import</scope>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);
        registerPom("org.example", "x", "1.0", """
                <project>
                  <parent>
                    <groupId>org.example</groupId>
                    <artifactId>a</artifactId>
                    <version>1.0</version>
                  </parent>
                  <artifactId>x</artifactId>
                  <packaging>pom</packaging>
                </project>
                """);
        registerPom("org.example", "y", "1.0", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>y</artifactId>
                  <version>1.0</version>
                  <packaging>pom</packaging>
                </project>
                """);

        // Hold a and x until both walkers have their first fetch in flight, so builder1 owns
        // IN_FLIGHT[a] and builder2 owns IN_FLIGHT[x] before either expands.
        CountDownLatch bothFetching = new CountDownLatch(2);
        AtomicBoolean bothWereFetching = new AtomicBoolean(true);
        beforeServe = path -> {
            if (path.contains("/a/") || path.contains("/x/")) {
                bothFetching.countDown();
                try {
                    if (!bothFetching.await(20, TimeUnit.SECONDS)) bothWereFetching.set(false);
                } catch (InterruptedException e) {
                    Thread.currentThread().interrupt();
                }
            }
        };

        Cas cas = new Cas(tempDir.resolve("cache"));
        MavenRepo repo = new MavenRepo("local", http.base(), new Http(), cas);
        EffectivePomBuilder builder1 = new EffectivePomBuilder(repo);
        EffectivePomBuilder builder2 = new EffectivePomBuilder(repo);
        ExecutorService pool = Executors.newFixedThreadPool(2);
        try {
            long start = System.nanoTime();
            Future<EffectivePom> fa = pool.submit(() -> builder1.build(Coordinate.of("org.example", "a", "1.0")));
            Future<EffectivePom> fx = pool.submit(() -> builder2.build(Coordinate.of("org.example", "x", "1.0")));
            for (Future<EffectivePom> f : List.of(fa, fx)) {
                assertThat(awaitFailure(f))
                        .cause()
                        .isInstanceOf(PomParseException.class)
                        .hasMessageContaining("cycle");
            }
            assertThat(bothWereFetching)
                    .as("the cross-join needs both walkers holding their own IN_FLIGHT entry")
                    .isTrue();
            assertThat(TimeUnit.NANOSECONDS.toSeconds(System.nanoTime() - start))
                    .as("both walks ended on cycle detection, not on the 30 s join-fallback bound")
                    .isLessThan(10);
        } finally {
            beforeServe = null;
            pool.shutdownNow();
        }
    }

    @Test
    void test_jar_variant_does_not_shadow_the_real_dependency(@TempDir Path tempDir) throws Exception {
        // The logback shape: the parent manages logback-core twice (jar + test-jar), and the
        // child depends on both (plain compile dep + test-scoped test-jar). Maven's dependency
        // identity is group:artifact:type:classifier — deduping on module alone let the
        // test-jar rows overwrite the real ones and logback-core vanished from every classpath.
        registerPom("org.example", "parent", "1.0", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>parent</artifactId>
                  <version>1.0</version>
                  <packaging>pom</packaging>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>org.example</groupId>
                        <artifactId>core</artifactId>
                        <version>${project.version}</version>
                      </dependency>
                      <dependency>
                        <groupId>org.example</groupId>
                        <artifactId>core</artifactId>
                        <version>${project.version}</version>
                        <type>test-jar</type>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);
        registerPom("org.example", "classic", "1.0", """
                <project>
                  <parent>
                    <groupId>org.example</groupId>
                    <artifactId>parent</artifactId>
                    <version>1.0</version>
                  </parent>
                  <artifactId>classic</artifactId>
                  <dependencies>
                    <dependency>
                      <groupId>org.example</groupId>
                      <artifactId>core</artifactId>
                    </dependency>
                    <dependency>
                      <groupId>org.example</groupId>
                      <artifactId>core</artifactId>
                      <type>test-jar</type>
                      <scope>test</scope>
                    </dependency>
                  </dependencies>
                </project>
                """);

        EffectivePom pom = newBuilder(tempDir).build(Coordinate.of("org.example", "classic", "1.0"));
        // Both variants survive as distinct deps; the plain one keeps its managed jar version
        // and stays scopeless (compile), untouched by the test-jar row.
        assertThat(pom.dependencies())
                .filteredOn(d -> d.module().equals("org.example:core"))
                .hasSize(2);
        assertThat(pom.dependencies())
                .filteredOn(d -> d.module().equals("org.example:core")
                        && (d.type() == null || d.type().isBlank() || d.type().equals("jar")))
                .singleElement()
                .satisfies(d -> {
                    assertThat(d.version()).isEqualTo("1.0");
                    assertThat(d.scope()).isNullOrEmpty();
                });
    }

    // --- helpers -----------------------------------------------------------

    private EffectivePomBuilder newBuilder(Path tempDir) {
        Cas cas = new Cas(tempDir.resolve("cache"));
        return new EffectivePomBuilder(new MavenRepo("local", http.base(), new Http(), cas));
    }

    private void registerPom(String group, String artifact, String version, String body) {
        String path = "/"
                + group.replace('.', '/')
                + "/"
                + artifact
                + "/"
                + version
                + "/"
                + artifact
                + "-"
                + version
                + ".pom";
        http.served().put(path, body.getBytes(StandardCharsets.UTF_8));
    }
}
