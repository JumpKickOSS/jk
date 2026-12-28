// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.ImportProgress;
import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Objects;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** The level of each compile, and the version of each dependency, that Gradle itself comes to. */
@Tag("network")
class GradleLevelsAndVersionsNetworkTest {

    private static GradleBuildImport.Result imported(Path tmp, String script, String... sources) throws Exception {
        Path root = Files.createDirectories(tmp.resolve("p"));
        write(
                root,
                "gradle/wrapper/gradle-wrapper.properties",
                "distributionUrl=https\\://services.gradle.org/distributions/gradle-" + GradleResolver.DEFAULT_VERSION
                        + "-bin.zip\n");
        write(root, "settings.gradle", "rootProject.name = 'p'\n");
        write(root, "build.gradle", script);
        for (String file : sources) write(root, file, "class A {}\n");
        GradleBuildImport.Result r = GradleBuildImport.withModel(GradleModelQueryNetworkTest.query(tmp))
                .importBuild(root.resolve("settings.gradle"), ImportProgress.NONE);
        assertThat(r.report().hasErrors()).as(rows(r).toString()).isFalse();
        return r;
    }

    private static void write(Path root, String file, String text) throws Exception {
        Path at = root.resolve(file);
        Files.createDirectories(Objects.requireNonNull(at.getParent()));
        Files.writeString(at, text);
    }

    private static List<String> rows(GradleBuildImport.Result r) {
        return r.report().issues().stream().map(ImportReport.Issue::message).toList();
    }

    private static List<String> versions(JkBuild build, Scope scope) {
        return build.dependencies().of(scope).stream()
                .map((Dependency d) -> d.module() + ":"
                        + (d.isPlatformManaged() ? "managed" : d.version().raw()))
                .toList();
    }

    /** sshj: a library for Java 8 whose tests compile at the toolchain's level. */
    @Test
    void the_release_of_compile_java_is_not_the_tests(@TempDir Path tmp) throws Exception {
        GradleBuildImport.Result r =
                imported(tmp, """
                plugins { id 'java' }
                repositories { mavenCentral() }
                sourceSets { integration }
                compileJava { options.release = 17 }
                compileTestJava { sourceCompatibility = '21'; targetCompatibility = '21' }
                compileIntegrationJava { options.release = 21; options.encoding = 'ISO-8859-1'; options.compilerArgs << '-Xlint:all' }
                """, "src/main/java/A.java", "src/test/java/B.java", "src/integration/java/C.java");
        assertThat(r.root().project().java()).isEqualTo(17);
        assertThat(r.root().build().javac().testRelease(17)).isEqualTo(21);
        assertThat(rows(r))
                .anyMatch(m -> m.startsWith("compileIntegrationJava's encoding ISO-8859-1"))
                .anyMatch(m -> m.startsWith("compileIntegrationJava's javac arguments -Xlint:all"));
    }

    /**
     * sshj: a platform of another library, junit-jupiter's metadata giving the version of what is
     * declared without one, and the platform the version of its own.
     */
    @Test
    void a_version_a_librarys_metadata_gives_is_written(@TempDir Path tmp) throws Exception {
        GradleBuildImport.Result r = imported(tmp, """
                plugins { id 'java' }
                repositories { mavenCentral() }
                dependencies {
                    testImplementation platform('org.testcontainers:testcontainers-bom:1.21.4')
                    testImplementation 'org.testcontainers:testcontainers'
                    testImplementation 'org.junit.jupiter:junit-jupiter:5.12.2'
                    testImplementation 'org.junit.platform:junit-platform-testkit'
                }
                """, "src/test/java/B.java");
        assertThat(versions(r.root(), Scope.TEST))
                .containsExactly(
                        "org.testcontainers:testcontainers:managed",
                        "org.junit.jupiter:junit-jupiter:5.12.2",
                        "org.junit.platform:junit-platform-testkit:1.12.2");
    }

    @Test
    void what_rules_force_and_constraints_do_to_a_version_is_written(@TempDir Path tmp) throws Exception {
        GradleBuildImport.Result r = imported(tmp, """
                plugins { id 'java' }
                repositories { mavenCentral() }
                configurations.all {
                    resolutionStrategy.force 'com.google.code.gson:gson:2.10', 'org.slf4j:slf4j-api:2.0.9'
                    resolutionStrategy.dependencySubstitution {
                        substitute module('commons-logging:commons-logging') using module('org.slf4j:jcl-over-slf4j:2.0.9')
                    }
                }
                dependencies {
                    implementation 'com.google.code.gson:gson:2.11.0'
                    implementation 'ch.qos.logback:logback-classic:1.5.18'
                    implementation 'commons-logging:commons-logging:1.2'
                    implementation('org.apache.commons:commons-lang3') {
                        version { strictly '[3.12, 3.15['; prefer '3.13.0'; reject '3.14.0' }
                    }
                    implementation 'commons-codec:commons-codec'
                    constraints { implementation('commons-codec:commons-codec:1.16.0') }
                    runtimeOnly 'org.apache.commons:commons-compress:1.27.1'
                }
                """, "src/main/java/A.java");
        assertThat(versions(r.root(), Scope.MAIN))
                .containsExactly(
                        "com.google.code.gson:gson:2.10",
                        "ch.qos.logback:logback-classic:1.5.18",
                        "commons-logging:commons-logging:1.2",
                        "org.apache.commons:commons-lang3:3.13.0",
                        "commons-codec:commons-codec:managed");
        assertThat(versions(r.root(), Scope.MANAGED))
                .as("commons-lang3 for commons-compress asks for more than the strict range has")
                .containsExactlyInAnyOrder(
                        "commons-codec:commons-codec:1.17.1",
                        "org.slf4j:slf4j-api:2.0.9",
                        "org.apache.commons:commons-lang3:3.13.0");
        assertThat(rows(r))
                .anyMatch(m -> m.startsWith("com.google.code.gson:gson 2.11.0 resolves to 2.10 in Gradle"))
                .anyMatch(m -> m.contains("commons-logging:commons-logging") && m.contains("org.slf4j:jcl-over-slf4j"))
                .anyMatch(m -> m.contains("org.slf4j:slf4j-api 2.0.9") && m.contains("[java.managed-dependencies]"));
    }
}
