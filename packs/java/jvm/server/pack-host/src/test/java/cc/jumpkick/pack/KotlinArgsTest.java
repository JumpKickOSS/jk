// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.JkBuild;
import java.util.List;
import org.junit.jupiter.api.Test;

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
        assertThat(compile(List.of(), "2.2.0")).containsExactly("-no-stdlib", "-api-version", "2.2");
        assertThat(compile(List.of("-Werror"), "2.2.0"))
                .containsExactly("-no-stdlib", "-api-version", "2.2", "-Xsuppress-version-warnings", "-Werror");
        assertThat(compile(List.of("-api-version=2.3"), "2.2.0")).containsExactly("-no-stdlib", "-api-version=2.3");
        assertThat(compile(List.of("-language-version", "2.2"), "2.3.0"))
                .containsExactly("-no-stdlib", "-language-version", "2.2");
        assertThat(compile(List.of("-Werror"), null)).containsExactly("-no-stdlib", "-Werror");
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
