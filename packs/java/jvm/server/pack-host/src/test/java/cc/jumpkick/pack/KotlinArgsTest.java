// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.JkBuild;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** What a Kotlin compile is given: the member's arguments beside jk's own. */
class KotlinArgsTest {

    private static final JkBuild MEMBER = JkBuildParser.parse("""
            name = "m"
            version = "1"

            [java]
            group = "g"
            version = 21

            [java.kotlinc]
            args = ["-progressive"]

            [java.kotlinc.test]
            args = ["-opt-in=a.B"]

            [profiles.ci.java]
            kotlinc = ["-Werror"]
            """);

    @Test
    void the_active_profile_s_go_first_and_the_tests_have_their_own() {
        assertThat(KotlinArgs.of(MEMBER, null, Part.MAIN).own()).containsExactly("-progressive");
        assertThat(KotlinArgs.of(MEMBER, null, Part.FIXTURES).own()).containsExactly("-progressive");
        assertThat(KotlinArgs.of(MEMBER, null, Part.TESTS).own()).containsExactly("-opt-in=a.B");
        var ci = MEMBER.profiles().byName().get("ci");
        assertThat(KotlinArgs.of(MEMBER, ci, Part.MAIN).own()).containsExactly("-Werror", "-progressive");
        assertThat(KotlinArgs.of(MEMBER, ci, Part.TESTS).own()).containsExactly("-Werror", "-opt-in=a.B");
    }

    @Test
    void an_older_library_s_api_version_yields_to_the_member_s_and_is_no_error() {
        assertThat(compile(List.of("-Werror"), "2.2.0"))
                .containsExactly("-no-stdlib", "-api-version", "2.2", "-Xsuppress-version-warnings", "-Werror");
        assertThat(compile(List.of(), "2.5.0")).containsExactly("-no-stdlib");
        assertThat(compile(List.of("-api-version=2.3"), "2.2.0")).containsExactly("-no-stdlib", "-api-version=2.3");
        assertThat(compile(List.of("-language-version", "2.2"), "2.3.0"))
                .containsExactly("-no-stdlib", "-language-version", "2.2");
        assertThat(compile(List.of("-Werror"), null)).containsExactly("-no-stdlib", "-Werror");
    }

    @Test
    void a_library_the_compiler_does_not_compile_for_is_named_with_what_to_write(@TempDir Path dir) {
        JkBuild unnamed = JkBuildParser.parse("name = \"m\"\nversion = \"1\"\n[java]\ngroup = \"g\"\nversion = 21\n");
        assertThat(KotlinArgs.libraryProblem(unnamed, dir, "2.5.0", "2.1.21"))
                .isEqualTo("kotlin-stdlib 2.1.21 on the class path is older than 2.2, the oldest library Kotlin 2.5.0"
                        + " compiles for. Add kotlin = \"2.5.0\" to [java] and run jk lock: it takes the library to"
                        + " the compiler's version");
        JkBuild named = JkBuildParser.parse(
                "name = \"m\"\nversion = \"1\"\n[java]\ngroup = \"g\"\nversion = 21\nkotlin = \"2.4.10\"\n");
        assertThat(KotlinArgs.libraryProblem(named, dir, "2.4.10", "1.9.25"))
                .contains("older than 2.0", "compiles for. Run jk lock:");
        assertThat(KotlinArgs.libraryProblem(named, dir, "2.4.10", "2.0.21")).isNull();
        assertThat(KotlinArgs.libraryProblem(unnamed, dir, "2.5.0", "2.2.0")).isNull();
    }

    /** Its classes would compile, against the compiler's own library, and fail in the JVM that runs them. */
    @Test
    void sources_with_no_library_are_named_with_what_to_write(@TempDir Path dir) {
        String member = "name = \"m\"\nversion = \"1\"\n[java]\ngroup = \"g\"\nversion = 21\n";
        assertThat(KotlinArgs.libraryProblem(JkBuildParser.parse(member), dir, "2.5.0", null))
                .isEqualTo("the Kotlin sources have no kotlin-stdlib on the class path. Add kotlin = \"2.5.0\" to"
                        + " [java] and run jk lock: it adds the compiler's library");
        JkBuild named = JkBuildParser.parse(member + "kotlin = \"2.5.0\"\n");
        assertThat(KotlinArgs.libraryProblem(named, dir, "2.5.0", null)).isNull();
        // The platform an IntelliJ plugin compiles against has the IDE's own, which no lock row names.
        JkBuild ide = JkBuildParser.parse(
                member + "[java.intellij]\nversion = \"2026.2\"\n" + "libraries = [\"platform:ide-impl\"]\n");
        assertThat(KotlinArgs.libraryProblem(ide, dir, "2.5.0", null)).isNull();
    }

    @Test
    void the_member_s_own_word_replaces_a_build_plugin_s() {
        assertThat(new KotlinArgs(List.of("-Xjsr305=warn"))
                        .compile("2.5.0", null, List.of("-java-parameters", "-Xjsr305=strict")))
                .containsExactly("-no-stdlib", "-java-parameters", "-Xjsr305=warn");
    }

    private static List<String> compile(List<String> own, String stdlib) {
        return new KotlinArgs(own).compile("2.5.0", stdlib, List.of());
    }
}
