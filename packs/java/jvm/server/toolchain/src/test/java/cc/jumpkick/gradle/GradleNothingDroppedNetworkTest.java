// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.ImportProgress;
import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.Scope;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** What a real Gradle and real plugins hand the init script behind providers and variants, each written or named. */
@Tag("network")
class GradleNothingDroppedNetworkTest {

    private static GradleBuildImport.Result imported(Path tmp, String script, String... files) throws Exception {
        Path root = Files.createDirectories(tmp.resolve("p"));
        write(
                root,
                "gradle/wrapper/gradle-wrapper.properties",
                "distributionUrl=https\\://services.gradle.org/distributions/gradle-" + GradleResolver.DEFAULT_VERSION
                        + "-bin.zip\n");
        write(root, "settings.gradle", "rootProject.name = 'p'\n");
        write(root, "build.gradle", script);
        for (String file : files) write(root, file, "package a\n");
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

    @Test
    void shadow_9s_relocations_and_a_providers_manifest_value_are_read(@TempDir Path tmp) throws Exception {
        GradleBuildImport.Result r = imported(tmp, """
                plugins { id 'application'; id 'com.gradleup.shadow' version '9.2.2' }
                group = 'x'
                version = '1.0'
                repositories { mavenCentral() }
                dependencies { implementation 'com.google.code.gson:gson:2.11.0' }
                application { mainClass = 'a.A' }
                jar { manifest { attributes('Implementation-Version': archiveVersion, 'Built-For': provider { 'x' + 1 }) } }
                shadowJar {
                    relocate 'com.google.gson', 'x.shaded.gson'
                    minimize()
                    transform(com.github.jengelman.gradle.plugins.shadow.transformers.Log4j2PluginsCacheFileTransformer)
                }
                """);

        assertThat(Objects.requireNonNull(r.root().application()).relocate())
                .containsExactly(Map.entry("com.google.gson", "x.shaded.gson"));
        assertThat(r.root().manifest())
                .containsEntry("Implementation-Version", "1.0")
                .containsEntry("Built-For", "x1");
        assertThat(rows(r))
                .filteredOn(m -> m.startsWith("shadowJar"))
                .containsExactlyInAnyOrder(
                        "shadowJar: the transformer Log4j2PluginsCacheFileTransformer: not imported",
                        "shadowJar: minimize(): not imported");
    }

    @Test
    void kotlin_test_is_imported_as_the_variant_gradle_picks(@TempDir Path tmp) throws Exception {
        GradleBuildImport.Result r = imported(tmp, """
                plugins { id 'org.jetbrains.kotlin.jvm' version '2.4.10' }
                repositories { mavenCentral() }
                dependencies { testImplementation 'org.jetbrains.kotlin:kotlin-test' }
                test { useJUnitPlatform() }
                """);

        assertThat(r.root().dependencies().of(Scope.TEST))
                .extracting(Dependency::module)
                .containsExactly("org.jetbrains.kotlin:kotlin-test-junit5");
    }

    /** jqwik's publish task reads a property only its CI has: the rest of the build is read, and the task is said. */
    @Test
    void a_task_that_cannot_be_configured_is_a_row_and_stops_nothing(@TempDir Path tmp) throws Exception {
        GradleBuildImport.Result r = imported(tmp, """
                plugins { id 'java' }
                repositories { mavenCentral() }
                dependencies { implementation 'com.google.code.gson:gson:2.11.0' }
                tasks.register('publishAll') { description = portalToken }
                test { workingDir = 'data'; enableAssertions = false }
                """);

        assertThat(r.root().dependencies().of(Scope.MAIN))
                .extracting(Dependency::module)
                .containsExactly("com.google.code.gson:gson");
        assertThat(rows(r))
                .anySatisfy(m -> assertThat(m)
                        .startsWith("could not read task publishAll (")
                        .contains("'portalToken'"))
                .contains(
                        "the test task's workingDir data; jk runs tests in the project's directory: not imported",
                        "the test task's enableAssertions = false: not imported");
    }

    @Test
    void the_groovy_of_spocks_tests_stays_out_of_the_module(@TempDir Path tmp) throws Exception {
        GradleBuildImport.Result r = imported(tmp, """
                plugins { id 'java'; id 'groovy' }
                repositories { mavenCentral() }
                dependencies { testImplementation 'org.spockframework:spock-core:2.4-groovy-5.0' }
                test { useJUnitPlatform() }
                """, "src/test/groovy/a/ASpec.groovy");

        assertThat(r.root().project().groovy()).isNull();
        assertThat(rows(r)).isEmpty();
    }
}
