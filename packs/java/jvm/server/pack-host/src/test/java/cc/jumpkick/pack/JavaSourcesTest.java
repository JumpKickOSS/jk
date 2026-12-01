// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;

/** A source root's Java sources as a compile takes them: the declared includes and excludes. */
class JavaSourcesTest {

    @Test
    void every_java_file_of_a_root_without_globs() {
        assertThat(JavaSources.inputs("source", "src/main/java", JavaSources.Filter.ALL))
                .containsExactly(Map.of("role", "source", "glob", "src/main/java/**/*.java"));
    }

    @Test
    void guava_gwts_excludes_are_the_globs_own_under_its_root() {
        JavaSources.Filter f =
                new JavaSources.Filter(List.of(), List.of("**/ForceGuavaCompilation*", "**/DummyJavadocClass*"));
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
        JavaSources.Filter f =
                new JavaSources.Filter(List.of("com/acme/", "**/*Test*", "only/One.java"), List.of("legacy/"));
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
        JavaSources.Filter f = new JavaSources.Filter(List.of(), List.of("../other/**", "/Abs.java"));
        assertThat(JavaSources.inputs("source", "src", f))
                .containsExactly(Map.of("role", "source", "glob", "src/**/*.java", "exclude", List.of("src/Abs.java")));
    }
}
