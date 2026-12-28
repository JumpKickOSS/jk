// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.layout.SourceFilter;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** A source root's Java sources as a compile takes them: the declared includes and excludes. */
class JavaSourcesTest {

    @Test
    void every_java_file_of_a_root_without_globs() {
        assertThat(JavaSources.inputs("source", "src/main/java", SourceFilter.ALL))
                .containsExactly(Map.of("role", "source", "glob", "src/main/java/**/*.java"));
    }

    @Test
    void guava_gwts_excludes_are_the_globs_own_under_its_root() {
        SourceFilter f = new SourceFilter(List.of(), List.of("**/ForceGuavaCompilation*", "**/DummyJavadocClass*"));
        assertThat(JavaSources.inputs("source", "src/", f, List.of("src/module-info.java")))
                .containsExactly(Map.of(
                        "role",
                        "source",
                        "glob",
                        "src/**/*.java",
                        "exclude",
                        List.of("src/module-info.java", "src/**/ForceGuavaCompilation*", "src/**/DummyJavadocClass*")));
        assertThat(f.takes("com/google/common/ForceGuavaCompilationEntryPoint.java"))
                .isFalse();
        assertThat(f.takes("ForceGuavaCompilationEntryPoint.java"))
                .as("**/ at the root too")
                .isFalse();
        assertThat(f.takes("com/google/common/collect/ImmutableList.java")).isTrue();
    }

    @Test
    void includes_narrow_to_the_java_files_they_match() {
        SourceFilter f = new SourceFilter(List.of("com/acme/", "**/*Test*", "only/One.java"), List.of("legacy/"));
        assertThat(JavaSources.inputs("source", "src/test/java", f))
                .extracting(m -> m.get("glob"))
                .containsExactly(
                        "src/test/java/com/acme/**/*.java",
                        "src/test/java/**/*Test*.java",
                        "src/test/java/only/One.java");
        assertThat(JavaSources.inputs("source", "src/test/java", f))
                .allSatisfy(m -> assertThat(m.get("exclude")).isEqualTo(List.of("src/test/java/legacy/**")));
        assertThat(f.takes("com/acme/deep/Thing.java")).isTrue();
        assertThat(f.takes("com/acme/Thing.java"))
                .as("a direct child of an included directory")
                .isTrue();
        assertThat(f.takes("FooTest.java")).isTrue();
        assertThat(f.takes("legacy/OldTest.java"))
                .as("an exclude after the includes")
                .isFalse();
        assertThat(f.takes("other/Thing.java")).isFalse();
    }

    @Test
    void a_glob_that_climbs_out_of_its_root_is_dropped() {
        SourceFilter f = new SourceFilter(List.of(), List.of("../other/**", "/Abs.java"));
        assertThat(JavaSources.inputs("source", "src", f))
                .containsExactly(Map.of("role", "source", "glob", "src/**/*.java", "exclude", List.of("src/Abs.java")));
    }

    @Test
    void globs_that_take_no_source_there_is_are_said(@TempDir Path member) throws Exception {
        Path root = Files.createDirectories(member.resolve("src/main/java/com/acme"));
        SourceFilter none = new SourceFilter(List.of("**/package-info.java"), List.of("**/package-info.java"));
        assertThat(JavaSources.noneTaken(member, List.of("src/main/java"), none, null, false))
                .as("no source at all")
                .isNull();
        Files.writeString(root.resolve("Thing.java"), "package com.acme; class Thing {}");
        assertThat(JavaSources.noneTaken(member, List.of("src/main/java"), none, null, false))
                .isEqualTo("[java.build] include-src = [**/package-info.java], exclude-src = [**/package-info.java]"
                        + " leaves out every Java source in src/main/java: nothing is compiled from them");
        assertThat(JavaSources.noneTaken(member, List.of("src/main/java"), SourceFilter.ALL, null, false))
                .isNull();
        assertThat(JavaSources.noneTaken(
                        member, List.of("src/main/java"), none, "src/main/java/com/acme/Thing.java", false))
                .as("a source another compile takes")
                .isNull();
        Files.createDirectories(member.resolve("extra"));
        Files.writeString(member.resolve("extra/Other.java"), "class Other {}");
        assertThat(JavaSources.noneTaken(
                        member,
                        List.of("src/main/java", "extra"),
                        new SourceFilter(List.of("Other.java"), List.of()),
                        null,
                        true))
                .as("one root of two")
                .isNull();
    }
}
