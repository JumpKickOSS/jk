// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** Android is refused for this release, by the Gradle files that apply its plugin and by [android]. */
class AndroidTest {

    private static void write(Path f, String text) throws Exception {
        Files.createDirectories(f.getParent());
        Files.writeString(f, text, StandardCharsets.UTF_8);
    }

    @Test
    void finds_the_android_gradle_plugin_by_id_alias_and_catalog(@TempDir Path dir) throws Exception {
        write(dir.resolve("settings.gradle.kts"), "include(\":app\", \":lib\", \":core\")\n");
        write(dir.resolve("app/build.gradle.kts"), "plugins {\n    id(\"com.android.application\")\n}\n");
        write(dir.resolve("lib/build.gradle"), "plugins {\n    alias libs.plugins.android.library\n}\n");
        write(dir.resolve("core/build.gradle.kts"), "plugins {\n    `java-library`\n}\n");
        write(
                dir.resolve("gradle/libs.versions.toml"),
                "[plugins]\nandroid-application = { id = \"com.android.application\", version = \"9.0.0\" }\n");
        // A build output never counts.
        write(dir.resolve("app/build/tmp/x.gradle"), "id 'com.android.library'\n");

        assertThat(Android.gradleFiles(dir))
                .containsExactly("app/build.gradle.kts", "gradle/libs.versions.toml", "lib/build.gradle");
        String why = Android.importRefusal(Android.gradleFiles(dir));
        assertThat(why)
                .contains(Android.NOT_BUILT)
                .contains("app/build.gradle.kts")
                .contains("Gradle and the Android Gradle Plugin meanwhile")
                .contains("docs/roadmap.md");
    }

    @Test
    void a_plain_jvm_gradle_build_has_none(@TempDir Path dir) throws Exception {
        write(dir.resolve("build.gradle.kts"), "plugins {\n    java\n}\n// android is mentioned in a comment\n");
        assertThat(Android.gradleFiles(dir)).isEmpty();
    }

    @Test
    void an_android_table_is_not_built_with_the_reason_and_what_to_do() {
        Unsupported.Finding f = Unsupported.KEYS.get("android");
        assertThat(f.effect()).isEqualTo(Unsupported.Effect.NOT_BUILT);
        assertThat(f.message()).contains(Android.NOT_BUILT).contains("Android Gradle Plugin meanwhile");
    }

    @Test
    void jk_android_is_a_program_refused_before_anything_is_fetched() throws Exception {
        assertThat(ToolPrograms.described()).contains("mvn", "gradle", "android");
        // No fetch caller: a refusal that reached for the SDK would fail here, not refuse.
        Map<String, Object> out = ToolPrograms.resolve(Map.of("spec", "android"), null);
        assertThat(out).doesNotContainKey("argv");
        assertThat(String.valueOf(out)).contains(Android.NOT_BUILT).contains("Android Gradle Plugin meanwhile");
    }

    @Test
    void the_import_is_refused_before_anything_runs_or_is_written(@TempDir Path dir) throws Exception {
        write(dir.resolve("build.gradle.kts"), "plugins {\n    id(\"com.android.library\")\n}\n");
        // A Projects with no resolutions: refusing must not touch them (nothing resolved or fetched).
        Map<String, Object> out = new Projects(null)
                .importBuild(Map.of("source", dir.resolve("build.gradle.kts").toString()));
        assertThat(out.get("exit")).isEqualTo(1);
        assertThat(String.valueOf(out.get("error"))).contains(Android.NOT_BUILT).contains("build.gradle.kts");
        assertThat((List<?>) out.get("wrote")).isEmpty();
        assertThat(dir.resolve("jk.toml")).doesNotExist();
    }
}
