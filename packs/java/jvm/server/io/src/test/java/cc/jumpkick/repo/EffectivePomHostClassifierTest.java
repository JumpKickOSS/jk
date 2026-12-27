// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.repo;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.tuple;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.http.Http;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.testing.LoopbackHttp;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.util.Map;
import java.util.Objects;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.junit.jupiter.api.io.TempDir;

/**
 * A classifier a POM spells with an OS-detected property ({@code ${javafx.platform}}, {@code
 * ${os.detected.classifier}}) reads the running host in the effective model, the way Maven's
 * OS-activated profiles and os-maven-plugin value it, and records its value on every platform; a
 * POM that defines the property itself wins.
 */
class EffectivePomHostClassifierTest {

    @RegisterExtension
    final LoopbackHttp http = new LoopbackHttp();

    @BeforeEach
    void start() {
        EffectivePomBuilder.clearProcessCache();
    }

    @Test
    void a_classifier_spelled_with_a_host_property_takes_the_running_hosts_word(@TempDir Path tempDir)
            throws Exception {
        registerPom("org.openjfx", "javafx-graphics", "25.0.3", """
                <project>
                  <groupId>org.openjfx</groupId>
                  <artifactId>javafx-graphics</artifactId>
                  <version>25.0.3</version>
                  <dependencies>
                    <dependency>
                      <groupId>org.openjfx</groupId>
                      <artifactId>javafx-graphics</artifactId>
                      <version>25.0.3</version>
                      <classifier>${javafx.platform}</classifier>
                    </dependency>
                    <dependency>
                      <groupId>io.grpc</groupId>
                      <artifactId>protoc-gen-grpc-java</artifactId>
                      <version>1.70.0</version>
                      <classifier>${os.detected.classifier}</classifier>
                      <type>exe</type>
                    </dependency>
                  </dependencies>
                </project>
                """);

        EffectivePom pom = newBuilder(tempDir).build(Coordinate.of("org.openjfx", "javafx-graphics", "25.0.3"));

        String javafx = HostClassifiers.properties().get("javafx.platform");
        String detected = HostClassifiers.properties().get("os.detected.classifier");
        assertThat(pom.dependencies())
                .extracting(Pom.Dep::classifier)
                .as("both classifiers are this host's words, not placeholders")
                .containsExactly(javafx, detected);
        assertThat(pom.platformClassified())
                .containsOnlyKeys(
                        "org.openjfx:javafx-graphics:jar:" + javafx, "io.grpc:protoc-gen-grpc-java:exe:" + detected);
        assertThat(pom.platformClassified().get("org.openjfx:javafx-graphics:jar:" + javafx))
                .as("every platform's OpenJFX word; none for Windows on arm64, which OpenJFX does not publish")
                .isEqualTo(new EffectivePom.PlatformClassifier(
                        "${javafx.platform}",
                        Map.of(
                                "linux-amd64", "linux",
                                "linux-arm64", "linux-aarch64",
                                "darwin-amd64", "mac",
                                "darwin-arm64", "mac-aarch64",
                                "windows-amd64", "win")));
        assertThat(Objects.requireNonNull(pom.platformClassified().get("io.grpc:protoc-gen-grpc-java:exe:" + detected))
                        .byPlatform())
                .hasSize(6)
                .containsEntry("darwin-arm64", "osx-aarch_64")
                .containsEntry("windows-arm64", "windows-aarch_64");
    }

    @Test
    void a_pom_that_defines_the_property_itself_keeps_its_own_value(@TempDir Path tempDir) throws Exception {
        registerPom("org.demo", "parent", "1.0", """
                <project>
                  <groupId>org.demo</groupId>
                  <artifactId>parent</artifactId>
                  <version>1.0</version>
                  <packaging>pom</packaging>
                  <properties>
                    <javafx.platform>linux-monocle</javafx.platform>
                  </properties>
                </project>
                """);
        registerPom("org.demo", "app", "1.0", """
                <project>
                  <parent>
                    <groupId>org.demo</groupId>
                    <artifactId>parent</artifactId>
                    <version>1.0</version>
                  </parent>
                  <artifactId>app</artifactId>
                  <dependencies>
                    <dependency>
                      <groupId>org.openjfx</groupId>
                      <artifactId>javafx-base</artifactId>
                      <version>25.0.3</version>
                      <classifier>${javafx.platform}</classifier>
                    </dependency>
                  </dependencies>
                </project>
                """);

        EffectivePom pom = newBuilder(tempDir).build(Coordinate.of("org.demo", "app", "1.0"));

        assertThat(pom.dependencies())
                .singleElement()
                .satisfies(d -> assertThat(d.classifier()).isEqualTo("linux-monocle"));
        assertThat(pom.platformClassified())
                .as("the chain's own value is not the platform's")
                .isEmpty();
    }

    @Test
    void a_dependency_inherited_from_a_parent_keeps_its_host_expression(@TempDir Path tempDir) throws Exception {
        registerPom("org.demo", "parent", "1.0", """
                <project>
                  <groupId>org.demo</groupId>
                  <artifactId>parent</artifactId>
                  <version>1.0</version>
                  <packaging>pom</packaging>
                  <dependencies>
                    <dependency>
                      <groupId>org.openjfx</groupId>
                      <artifactId>javafx-base</artifactId>
                      <version>25.0.3</version>
                      <classifier>${javafx.platform}</classifier>
                    </dependency>
                    <dependency>
                      <groupId>io.grpc</groupId>
                      <artifactId>protoc-gen-grpc-java</artifactId>
                      <version>1.70.0</version>
                      <classifier>${os.detected.classifier}</classifier>
                      <type>exe</type>
                    </dependency>
                  </dependencies>
                </project>
                """);
        registerPom("org.demo", "app", "1.0", """
                <project>
                  <parent>
                    <groupId>org.demo</groupId>
                    <artifactId>parent</artifactId>
                    <version>1.0</version>
                  </parent>
                  <artifactId>app</artifactId>
                  <dependencies>
                    <dependency>
                      <groupId>io.grpc</groupId>
                      <artifactId>protoc-gen-grpc-java</artifactId>
                      <version>1.71.0</version>
                      <classifier>%s</classifier>
                      <type>exe</type>
                    </dependency>
                  </dependencies>
                </project>
                """.formatted(
                        HostClassifiers.properties().get("os.detected.classifier")));

        EffectivePom pom = newBuilder(tempDir).build(Coordinate.of("org.demo", "app", "1.0"));

        assertThat(pom.dependencies())
                .extracting(Pom.Dep::module, Pom.Dep::version)
                .containsExactlyInAnyOrder(
                        tuple("org.openjfx:javafx-base", "25.0.3"), tuple("io.grpc:protoc-gen-grpc-java", "1.71.0"));
        String javafxBase =
                "org.openjfx:javafx-base:jar:" + HostClassifiers.properties().get("javafx.platform");
        assertThat(pom.platformClassified())
                .as("the parent's platform-classified dependency carries its expression; the one the child"
                        + " redeclares with a written classifier does not")
                .containsOnlyKeys(javafxBase);
        assertThat(Objects.requireNonNull(pom.platformClassified().get(javafxBase))
                        .expression())
                .isEqualTo("${javafx.platform}");
    }

    private EffectivePomBuilder newBuilder(Path tempDir) {
        Cas cas = new Cas(tempDir.resolve("cache"));
        return new EffectivePomBuilder(new MavenRepo("local", http.base(), new Http(), cas));
    }

    private void registerPom(String group, String artifact, String version, String body) {
        String path = "/" + group.replace('.', '/') + "/" + artifact + "/" + version + "/" + artifact + "-" + version
                + ".pom";
        http.served().put(path, body.getBytes(StandardCharsets.UTF_8));
    }
}
