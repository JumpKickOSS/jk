// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.compat.ImportProgress;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * Android is refused by what Gradle would build as Android, not by what mentions its plugin: the
 * scripts decide up front only where an application is certain; Gradle's model decides the rest.
 */
class GradleAndroidTest {

    private static void write(Path f, String text) throws IOException {
        Files.createDirectories(f.getParent());
        Files.writeString(f, text, StandardCharsets.UTF_8);
    }

    private static final String CATALOG = """
            [versions]
            agp = "8.7.3"

            [plugins]
            android-application = { id = "com.android.application", version.ref = "agp" }
            android_library = "com.android.library:8.7.3"
            kotlin-android = { id = "org.jetbrains.kotlin.android", version = "2.2.0" }
            shop-android-application = { id = "shop.android.application" }
            """;

    // ---- not applications ----

    @Test
    void apply_false_in_the_root_plugins_block_is_no_application_kotlin_and_groovy(@TempDir Path dir) throws Exception {
        write(dir.resolve("gradle/libs.versions.toml"), CATALOG);
        write(dir.resolve("settings.gradle.kts"), "include(\":core\")\n");
        write(dir.resolve("build.gradle.kts"), """
                plugins {
                    alias(libs.plugins.android.application) apply false
                    id("com.android.library") version "8.7.3" apply false
                    kotlin("android") version "2.2.0" apply false
                }
                """);
        write(dir.resolve("core/build.gradle"), """
                plugins {
                    id 'com.android.library' version '8.7.3' apply false
                    alias(libs.plugins.kotlin.android) apply(false)
                    id 'java-library'
                }
                """);
        assertThat(GradleAndroid.applied(dir)).isEmpty();
        assertThat(GradleAndroid.appliedRefusal(dir)).isNull();
    }

    @Test
    void a_version_catalog_entry_and_plugin_management_are_no_application(@TempDir Path dir) throws Exception {
        write(dir.resolve("gradle/libs.versions.toml"), CATALOG);
        write(dir.resolve("settings.gradle.kts"), """
                pluginManagement {
                    repositories { google(); gradlePluginPortal() }
                    plugins { id("com.android.application") version "8.7.3" }
                }
                include("core")
                """);
        write(
                dir.resolve("settings.gradle"),
                "pluginManagement { plugins { id 'com.android.library' version '8.7.3' } }\n");
        write(dir.resolve("build.gradle.kts"), """
                buildscript {
                    dependencies { classpath("com.android.tools.build:gradle:8.7.3") }
                }
                """);
        write(dir.resolve("core/build.gradle.kts"), """
                import com.android.build.gradle.internal.tasks.factory.dependsOn
                plugins {
                    `java-library`
                    // id("com.android.library") is for later
                    /* alias(libs.plugins.android.application) */
                }
                plugins.withId("com.android.library") { println("never") }
                """);
        assertThat(GradleAndroid.applied(dir)).isEmpty();
    }

    @Test
    void a_project_included_under_a_condition_is_gradles_to_decide_kotlin(@TempDir Path dir) throws Exception {
        write(dir.resolve("gradle/libs.versions.toml"), CATALOG);
        // mockito's shape: the Android test project only when an SDK is configured.
        write(dir.resolve("settings.gradle.kts"), """
                include("lib-core")
                include(
                    "ext:lib-android",
                    "ext:lib-junit",
                )
                if (providers.environmentVariable("ANDROID_HOME").isPresent || File("local.properties").exists()) {
                    include("tests:android-tests")
                } else {
                    logger.info("Not including android test project due to missing SDK configuration")
                }
                """);
        write(
                dir.resolve("build.gradle.kts"),
                "plugins {\n    alias(libs.plugins.android.application) apply false\n}\n");
        write(dir.resolve("lib-core/build.gradle.kts"), "plugins { `java-library` }\n");
        write(
                dir.resolve("ext/lib-android/build.gradle.kts"),
                "plugins { `java-library` }\ndescription = \"for Android\"\n");
        write(dir.resolve("ext/lib-junit/build.gradle.kts"), "plugins { `java-library` }\n");
        write(dir.resolve("tests/android-tests/build.gradle.kts"), """
                plugins {
                    alias(libs.plugins.android.application)
                    id("kotlin-android")
                }
                android { namespace = "dev.example" }
                """);
        assertThat(GradleAndroid.unconditionalIncludes(Files.readString(dir.resolve("settings.gradle.kts"))))
                .containsOnlyKeys(":lib-core", ":ext:lib-android", ":ext:lib-junit");
        assertThat(GradleAndroid.applied(dir)).isEmpty();
    }

    @Test
    void a_project_included_under_a_condition_is_gradles_to_decide_groovy(@TempDir Path dir) throws Exception {
        write(dir.resolve("settings.gradle"), """
                rootProject.name = 'shop'
                include ':core',
                        ':api'
                if (System.getenv('ANDROID_HOME') != null) {
                    include ':app'
                }
                """);
        write(dir.resolve("app/build.gradle"), "apply plugin: 'com.android.application'\n");
        write(dir.resolve("core/build.gradle"), "apply plugin: 'java'\n");
        assertThat(GradleAndroid.unconditionalIncludes(Files.readString(dir.resolve("settings.gradle"))))
                .containsOnlyKeys(":core", ":api");
        assertThat(GradleAndroid.applied(dir)).isEmpty();
    }

    // ---- applications ----

    @Test
    void a_plugin_applied_in_an_included_project_is_refused_naming_it_kotlin(@TempDir Path dir) throws Exception {
        write(dir.resolve("gradle/libs.versions.toml"), CATALOG);
        write(
                dir.resolve("settings.gradle.kts"),
                "rootProject.name = \"shop\"\ninclude(\":app\", \":feature:news\", \":lib\", \":core\")\n");
        write(
                dir.resolve("build.gradle.kts"),
                "plugins {\n    alias(libs.plugins.android.application) apply false\n}\n");
        write(dir.resolve("app/build.gradle.kts"), """
                plugins {
                    id("com.android.application")
                    kotlin("android")
                }
                """);
        write(dir.resolve("feature/news/build.gradle.kts"), "plugins {\n    alias(libs.plugins.android.library)\n}\n");
        write(dir.resolve("lib/build.gradle.kts"), "plugins { alias(libs.plugins.kotlin.android) }\n");
        // A convention plugin's alias: Gradle's model says what it applies.
        write(dir.resolve("core/build.gradle.kts"), "plugins { alias(libs.plugins.shop.android.application) }\n");

        assertThat(GradleAndroid.applied(dir))
                .containsExactly(
                        ":app (com.android.application, org.jetbrains.kotlin.android, in app/build.gradle.kts)",
                        ":feature:news (com.android.library, in feature/news/build.gradle.kts)",
                        ":lib (org.jetbrains.kotlin.android, in lib/build.gradle.kts)");
        assertThat(GradleAndroid.appliedRefusal(dir))
                .startsWith("jk import: not imported: " + GradleAndroid.NOT_BUILT)
                .contains("Android plugins applied to :app (")
                .contains("app/build.gradle.kts")
                .contains("Gradle and the Android Gradle Plugin meanwhile")
                .contains("docs/roadmap.md, decision 7");
    }

    @Test
    void a_plugin_applied_in_an_included_project_is_refused_naming_it_groovy(@TempDir Path dir) throws Exception {
        write(dir.resolve("gradle/libs.versions.toml"), CATALOG);
        write(dir.resolve("settings.gradle"), "include 'app', 'lib', 'kt'\n");
        write(dir.resolve("app/build.gradle"), "plugins {\n    id 'com.android.application'\n}\n");
        write(dir.resolve("lib/build.gradle"), "plugins {\n    alias libs.plugins.android.library\n}\n");
        write(
                dir.resolve("kt/build.gradle"),
                "plugins {\n    id \"org.jetbrains.kotlin.android\" version \"2.2.0\"\n}\n");
        assertThat(GradleAndroid.applied(dir))
                .containsExactly(
                        ":app (com.android.application, in app/build.gradle)",
                        ":lib (com.android.library, in lib/build.gradle)",
                        ":kt (org.jetbrains.kotlin.android, in kt/build.gradle)");
    }

    @Test
    void the_conventional_alias_counts_without_a_catalog_to_read(@TempDir Path dir) throws Exception {
        write(dir.resolve("build.gradle.kts"), "plugins {\n    alias(libs.plugins.android.application)\n}\n");
        assertThat(GradleAndroid.applied(dir))
                .containsExactly("the root project (com.android.application, in build.gradle.kts)");
    }

    @Test
    void a_legacy_top_level_apply_counts_and_a_nested_one_is_gradles(@TempDir Path dir) throws Exception {
        write(dir.resolve("settings.gradle"), "include ':app'\ninclude ':lib'\ninclude ':kt'\n");
        write(dir.resolve("build.gradle"), """
                buildscript { dependencies { classpath 'com.android.tools.build:gradle:8.7.3' } }
                subprojects {
                    apply plugin: 'com.android.library'
                    plugins.withId('com.android.library') { apply plugin: 'kotlin-android' }
                }
                """);
        write(
                dir.resolve("app/build.gradle"),
                "apply plugin: 'com.android.application'\napply plugin: \"kotlin-android\"\n");
        write(dir.resolve("lib/build.gradle.kts"), "apply(plugin = \"com.android.library\")\n");
        write(dir.resolve("kt/build.gradle.kts"), "pluginManager.apply(\"com.android.test\")\n");
        assertThat(GradleAndroid.applied(dir))
                .containsExactly(
                        ":app (com.android.application, kotlin-android, in app/build.gradle)",
                        ":lib (com.android.library, in lib/build.gradle.kts)",
                        ":kt (com.android.test, in kt/build.gradle.kts)");
    }

    @Test
    void the_catalog_aliases_are_read_as_their_accessors(@TempDir Path dir) throws Exception {
        write(dir.resolve("gradle/libs.versions.toml"), CATALOG);
        assertThat(GradleAndroid.catalogAliases(dir))
                .containsAllEntriesOf(Map.of(
                        "libs.android.application", "com.android.application",
                        "libs.android.library", "com.android.library",
                        "libs.kotlin.android", "org.jetbrains.kotlin.android",
                        "libs.shop.android.application", "shop.android.application"));
    }

    @Test
    void every_mention_is_found_when_gradle_cannot_say_but_never_in_build_output(@TempDir Path dir) throws Exception {
        write(dir.resolve("gradle/libs.versions.toml"), CATALOG);
        write(
                dir.resolve("build.gradle.kts"),
                "plugins {\n    alias(libs.plugins.android.application) apply false\n}\n");
        write(dir.resolve("app/build.gradle"), "plugins { id 'com.android.application' }\n");
        write(dir.resolve("core/build.gradle.kts"), "plugins { `java-library` }\n");
        write(dir.resolve("app/build/tmp/x.gradle"), "id 'com.android.library'\n");
        assertThat(GradleAndroid.mentioned(dir))
                .containsExactly("app/build.gradle", "build.gradle.kts", "gradle/libs.versions.toml");
    }

    // ---- Gradle's model ----

    private static String model(String appClasses, String appPlugins) {
        return """
                {"gradle":"9.5.1","rootName":"shop","settingsRepositories":[],"projects":[
                  {"path":":","projectName":"shop","dir":"","group":"com.acme","version":"1.0","plugins":[],"pluginClasses":[],"pluginVersions":{},"bootBuildInfo":false,"repositories":[],"configurations":[],"tasks":[]},
                  {"path":":core","projectName":"core","dir":"core","group":"com.acme","version":"1.0","plugins":["java","java-library"],"pluginClasses":["com.android.build.gradle.LintPlugin"],"pluginVersions":{},"bootBuildInfo":false,"repositories":[],
                   "sourceSets":[{"name":"main","java":["src/main/java"],"resources":[],"kotlin":[]}],"configurations":[],"tasks":[]},
                  {"path":":app","projectName":"app","dir":"app","group":"com.acme","version":"1.0","plugins":%s,"pluginClasses":%s,"pluginVersions":{},"bootBuildInfo":false,"repositories":[],
                   "sourceSets":[{"name":"main","java":["src/main/java"],"resources":[],"kotlin":[]}],"configurations":[],"tasks":[]}]}
                """.formatted(appPlugins, appClasses);
    }

    @Test
    void the_model_names_the_projects_gradle_applies_android_to(@TempDir Path dir) {
        GradleModel android = GradleModel.parse(model(
                "[\"com.android.build.gradle.internal.plugins.AppPlugin\",\"com.android.build.gradle.api.AndroidBasePlugin\","
                        + "\"org.jetbrains.kotlin.gradle.plugin.KotlinAndroidPluginWrapper\"]",
                "[]"));
        assertThat(GradleAndroid.inModel(android))
                .containsExactly(":app (com.android.application, org.jetbrains.kotlin.android)");
        // The lint plugin on a JVM library is not Android.
        assertThat(GradleAndroid.inModel(GradleModel.parse(model("[]", "[\"java\"]"))))
                .isEmpty();
        assertThat(GradleAndroid.inModel(GradleModel.parse(model("[]", "[\"com.android.library\"]"))))
                .containsExactly(":app (com.android.library)");
    }

    @Test
    void an_import_of_mockitos_shape_reads_gradles_model(@TempDir Path dir) throws Exception {
        write(dir.resolve("gradle/libs.versions.toml"), CATALOG);
        write(
                dir.resolve("settings.gradle.kts"),
                "include(\"core\", \"app\")\nif (File(\"local.properties\").exists()) { include(\"android-tests\") }\n");
        write(
                dir.resolve("build.gradle.kts"),
                "plugins {\n    alias(libs.plugins.android.application) apply false\n}\n");
        write(dir.resolve("android-tests/build.gradle.kts"), "plugins { alias(libs.plugins.android.application) }\n");
        assertThat(GradleAndroid.appliedRefusal(dir)).isNull();
        GradleBuildImport gradle = GradleBuildImport.withModel((d, ids, progress) -> model("[]", "[\"java\"]"));

        GradleBuildImport.Result result = gradle.importBuild(dir.resolve("settings.gradle.kts"), ImportProgress.NONE);

        assertThat(result.modules()).containsOnlyKeys("core", "app");
        assertThat(result.pinsResolved()).isTrue();
    }

    @Test
    void an_import_gradle_applies_android_to_is_refused_naming_the_project(@TempDir Path dir) throws Exception {
        write(dir.resolve("settings.gradle.kts"), "include(\"core\", \"app\")\n");
        write(dir.resolve("app/build.gradle.kts"), "plugins { id(\"shop.android.application\") }\n");
        GradleBuildImport gradle = GradleBuildImport.withModel(
                (d, ids, progress) -> model("[\"com.android.build.gradle.internal.plugins.LibraryPlugin\"]", "[]"));

        assertThatThrownBy(() -> gradle.importBuild(dir.resolve("settings.gradle.kts"), ImportProgress.NONE))
                .isInstanceOf(GradleAndroid.Refused.class)
                .hasMessageContaining(GradleAndroid.NOT_BUILT)
                .hasMessageContaining("Gradle applies Android plugins to :app (com.android.library)")
                .hasMessageContaining("Gradle and the Android Gradle Plugin meanwhile");
    }

    @Test
    void an_import_gradle_cannot_evaluate_that_declares_android_is_refused(@TempDir Path dir) throws Exception {
        write(dir.resolve("gradle/libs.versions.toml"), CATALOG);
        write(dir.resolve("settings.gradle.kts"), "include(\"app\")\n");
        write(
                dir.resolve("build.gradle.kts"),
                "plugins {\n    alias(libs.plugins.android.application) apply false\n}\n");
        GradleBuildImport gradle = GradleBuildImport.withModel((d, ids, progress) -> {
            throw new IOException("Gradle exited 1: SDK location not found");
        });

        assertThatThrownBy(() -> gradle.importBuild(dir.resolve("build.gradle.kts"), ImportProgress.NONE))
                .isInstanceOf(GradleAndroid.Refused.class)
                .hasMessageContaining(GradleAndroid.NOT_BUILT)
                .hasMessageContaining("Gradle could not evaluate the build (Gradle exited 1: SDK location not found)")
                .hasMessageContaining("build.gradle.kts, gradle/libs.versions.toml");
    }
}
