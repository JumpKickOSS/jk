// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import static java.util.Objects.requireNonNull;
import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.assertj.core.api.Assertions.tuple;

import org.junit.jupiter.api.Test;

class PomParserTest {

    @Test
    void parses_minimal_pom() {
        Pom pom = PomParser.parse("""
                <project xmlns="http://maven.apache.org/POM/4.0.0">
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.example</groupId>
                  <artifactId>widget</artifactId>
                  <version>1.0</version>
                </project>
                """);

        assertThat(pom.groupId()).isEqualTo("com.example");
        assertThat(pom.artifactId()).isEqualTo("widget");
        assertThat(pom.version()).isEqualTo("1.0");
        assertThat(pom.packaging()).isEqualTo("jar");
        assertThat(pom.parent()).isNull();
        assertThat(pom.dependencies()).isEmpty();
        assertThat(pom.managedDependencies()).isEmpty();
    }

    @Test
    void inherits_group_and_version_from_parent() {
        Pom pom = PomParser.parse("""
                <project>
                  <parent>
                    <groupId>org.springframework.boot</groupId>
                    <artifactId>spring-boot-starter-parent</artifactId>
                    <version>3.2.0</version>
                  </parent>
                  <artifactId>my-service</artifactId>
                </project>
                """);

        assertThat(pom.groupId()).isEqualTo("org.springframework.boot");
        assertThat(pom.version()).isEqualTo("3.2.0");
        assertThat(requireNonNull(pom.parent()).artifactId()).isEqualTo("spring-boot-starter-parent");
    }

    @Test
    void substitutes_project_and_named_properties() {
        Pom pom = PomParser.parse("""
                <project>
                  <groupId>com.example</groupId>
                  <artifactId>widget</artifactId>
                  <version>1.2.3</version>
                  <properties>
                    <spring.version>6.1.0</spring.version>
                  </properties>
                  <dependencies>
                    <dependency>
                      <groupId>org.springframework</groupId>
                      <artifactId>spring-core</artifactId>
                      <version>${spring.version}</version>
                    </dependency>
                    <dependency>
                      <groupId>com.example</groupId>
                      <artifactId>util</artifactId>
                      <version>${project.version}</version>
                    </dependency>
                  </dependencies>
                </project>
                """);

        assertThat(pom.dependencies()).hasSize(2);
        assertThat(pom.dependencies().getFirst().version()).isEqualTo("6.1.0");
        assertThat(pom.dependencies().getLast().version()).isEqualTo("1.2.3");
    }

    @Test
    void unresolved_property_left_intact_for_resolver_diagnostics() {
        Pom pom = PomParser.parse("""
                <project>
                  <groupId>com.example</groupId>
                  <artifactId>widget</artifactId>
                  <version>1.0</version>
                  <dependencies>
                    <dependency>
                      <groupId>com.external</groupId>
                      <artifactId>thing</artifactId>
                      <version>${external.version}</version>
                    </dependency>
                  </dependencies>
                </project>
                """);

        assertThat(pom.dependencies().getFirst().version()).isEqualTo("${external.version}");
    }

    @Test
    void parses_dependency_management() {
        Pom pom = PomParser.parse("""
                <project>
                  <groupId>com.example</groupId>
                  <artifactId>widget</artifactId>
                  <version>1.0</version>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>org.springframework</groupId>
                        <artifactId>spring-core</artifactId>
                        <version>6.1.0</version>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);

        assertThat(pom.managedDependencies()).hasSize(1);
        assertThat(pom.managedDependencies().getFirst().module()).isEqualTo("org.springframework:spring-core");
    }

    @Test
    void parses_scope_optional_classifier_type_exclusions() {
        Pom pom = PomParser.parse("""
                <project>
                  <groupId>com.example</groupId>
                  <artifactId>widget</artifactId>
                  <version>1.0</version>
                  <dependencies>
                    <dependency>
                      <groupId>io.netty</groupId>
                      <artifactId>netty-transport-native-epoll</artifactId>
                      <version>4.1.115</version>
                      <classifier>linux-x86_64</classifier>
                      <type>jar</type>
                      <scope>runtime</scope>
                      <optional>true</optional>
                      <exclusions>
                        <exclusion>
                          <groupId>org.junk</groupId>
                          <artifactId>nope</artifactId>
                        </exclusion>
                      </exclusions>
                    </dependency>
                  </dependencies>
                </project>
                """);

        Pom.Dep dep = pom.dependencies().getFirst();
        assertThat(dep.scope()).isEqualTo("runtime");
        assertThat(dep.optional()).isTrue();
        assertThat(dep.classifier()).isEqualTo("linux-x86_64");
        assertThat(dep.type()).isEqualTo("jar");
        assertThat(dep.exclusions()).singleElement().satisfies(e -> {
            assertThat(e.groupId()).isEqualTo("org.junk");
            assertThat(e.artifactId()).isEqualTo("nope");
        });
    }

    @Test
    void an_exclusion_values_its_properties() {
        Pom pom = PomParser.parse("""
                <project>
                  <groupId>io.netty</groupId>
                  <artifactId>netty-handler</artifactId>
                  <version>4.1.115</version>
                  <properties><excluded>netty-common</excluded></properties>
                  <dependencies>
                    <dependency>
                      <groupId>org.example</groupId>
                      <artifactId>lib</artifactId>
                      <version>1.0</version>
                      <exclusions>
                        <exclusion>
                          <groupId>${project.groupId}</groupId>
                          <artifactId>${excluded}</artifactId>
                        </exclusion>
                      </exclusions>
                    </dependency>
                  </dependencies>
                </project>
                """);

        assertThat(pom.dependencies().getFirst().exclusions()).singleElement().satisfies(e -> {
            assertThat(e.groupId()).isEqualTo("io.netty");
            assertThat(e.artifactId()).isEqualTo("netty-common");
        });
    }

    @Test
    void a_property_chain_of_any_depth_values_completely() {
        StringBuilder props = new StringBuilder();
        for (int i = 0; i < 9; i++) props.append("<p%d>${p%d}</p%d>".formatted(i, i + 1, i));
        props.append("<p9>2.5</p9>");
        Pom pom = PomParser.parse("""
                <project>
                  <groupId>com.example</groupId><artifactId>widget</artifactId><version>1.0</version>
                  <properties>%s</properties>
                  <dependencies>
                    <dependency><groupId>org.example</groupId><artifactId>lib</artifactId><version>${p0}</version></dependency>
                  </dependencies>
                </project>
                """.formatted(props));

        assertThat(pom.dependencies().getFirst().version()).isEqualTo("2.5");
    }

    @Test
    void a_property_cycle_is_left_as_written() {
        Pom pom = PomParser.parse("""
                <project>
                  <groupId>com.example</groupId><artifactId>widget</artifactId><version>1.0</version>
                  <properties><a>${b}</a><b>x${a}</b></properties>
                  <dependencies>
                    <dependency><groupId>org.example</groupId><artifactId>lib</artifactId><version>${a}</version></dependency>
                  </dependencies>
                </project>
                """);

        assertThat(pom.dependencies().getFirst().version()).isEqualTo("x${a}");
    }

    @Test
    void a_property_that_expands_without_bound_is_refused() {
        StringBuilder props = new StringBuilder();
        for (int i = 0; i < 12; i++) {
            props.append("<p%d>%s</p%d>".formatted(i, "${p%d}".formatted(i + 1).repeat(16), i));
        }
        props.append("<p12>x</p12>");
        String xml = """
                <project>
                  <groupId>com.example</groupId><artifactId>widget</artifactId><version>1.0</version>
                  <properties>%s</properties>
                  <dependencies>
                    <dependency><groupId>org.example</groupId><artifactId>lib</artifactId><version>${p0}</version></dependency>
                  </dependencies>
                </project>
                """.formatted(props);

        assertThatThrownBy(() -> PomParser.parse(xml))
                .isInstanceOf(PomParseException.class)
                .hasMessageContaining("${p0}");
    }

    @Test
    void rejects_doctype_declarations() {
        String malicious = """
                <?xml version="1.0"?>
                <!DOCTYPE project [ <!ENTITY xxe SYSTEM "file:///etc/passwd"> ]>
                <project>
                  <groupId>com.example</groupId>
                  <artifactId>widget</artifactId>
                  <version>1.0</version>
                </project>
                """;
        assertThatThrownBy(() -> PomParser.parse(malicious)).isInstanceOf(PomParseException.class);
    }

    @Test
    void rejects_missing_artifact_id() {
        assertThatThrownBy(() -> PomParser.parse("""
                <project>
                  <groupId>com.example</groupId>
                  <version>1.0</version>
                </project>
                """))
                .isInstanceOf(PomParseException.class)
                .hasMessageContaining("artifactId");
    }

    /** The plexus parent's shape: an HTML entity in a developer name, undeclared, as Maven reads it. */
    @Test
    void reads_a_pom_carrying_an_undeclared_html_entity() {
        Pom pom = PomParser.parse("""
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>org.codehaus.plexus</groupId>
                  <artifactId>plexus</artifactId>
                  <version>1.0.4</version>
                  <packaging>pom</packaging>
                  <developers>
                    <developer>
                      <id>trygvis</id>
                      <name>Trygve Laugst&oslash;l</name>
                    </developer>
                  </developers>
                  <properties>
                    <maintainer>Laugst&oslash;l</maintainer>
                  </properties>
                  <dependencies>
                    <dependency>
                      <groupId>junit</groupId>
                      <artifactId>junit</artifactId>
                      <version>3.8.1</version>
                    </dependency>
                  </dependencies>
                </project>
                """);

        assertThat(pom.properties()).containsEntry("maintainer", "Laugst\u00f8l");
        assertThat(pom.dependencies())
                .singleElement()
                .extracting(Pom.Dep::version)
                .isEqualTo("3.8.1");
    }

    /** Maven's older spellings of the implicit properties value the same way as {@code project.*}. */
    @Test
    void substitutes_the_pom_and_parent_spellings_of_the_implicit_properties() {
        Pom pom = PomParser.parse("""
                <project>
                  <parent>
                    <groupId>com.example</groupId>
                    <artifactId>sdk-parent</artifactId>
                    <version>2.4.5</version>
                  </parent>
                  <artifactId>sdk</artifactId>
                  <dependencies>
                    <dependency>
                      <groupId>${pom.groupId}</groupId>
                      <artifactId>sdk-commons</artifactId>
                      <version>${pom.version}</version>
                    </dependency>
                    <dependency>
                      <groupId>${project.parent.groupId}</groupId>
                      <artifactId>${project.parent.artifactId}-tests</artifactId>
                      <version>${pom.parent.version}</version>
                    </dependency>
                  </dependencies>
                </project>
                """);

        assertThat(pom.dependencies())
                .extracting(Pom.Dep::groupId, Pom.Dep::artifactId, Pom.Dep::version)
                .containsExactly(
                        tuple("com.example", "sdk-commons", "2.4.5"),
                        tuple("com.example", "sdk-parent-tests", "2.4.5"));
    }
}
